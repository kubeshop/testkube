package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"text/template"
	"time"

	"github.com/pkg/errors"
	"go.uber.org/zap"

	executorv1 "github.com/kubeshop/testkube/api/executor/v1"
	v1 "github.com/kubeshop/testkube/internal/app/api/metrics"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
	cloudwebhook "github.com/kubeshop/testkube/pkg/cloud/data/webhook"
	"github.com/kubeshop/testkube/pkg/credentials"
	"github.com/kubeshop/testkube/pkg/event/kind/common"
	thttp "github.com/kubeshop/testkube/pkg/http"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/maintenance"
	"github.com/kubeshop/testkube/pkg/repository/testworkflow"
	"github.com/kubeshop/testkube/pkg/secret"
	"github.com/kubeshop/testkube/pkg/utils"
	"github.com/kubeshop/testkube/pkg/utils/text"
)

var _ common.Listener = (*WebhookListener)(nil)

const (
	webhookSendRetryCount     = 5
	webhookSendRetryBaseDelay = 500 * time.Millisecond
)

func NewWebhookListener(
	name, uri, selector string,
	events []testkube.EventType,
	payloadObjectField, payloadTemplate string,
	headers map[string]string,
	disabled bool,
	config map[string]executorv1.WebhookConfigValue,
	parameters []executorv1.WebhookParameterSchema,
	opts ...WebhookListenerOption,
) *WebhookListener {
	wl := &WebhookListener{
		name:               name,
		Uri:                uri,
		Log:                log.DefaultLogger,
		HttpClient:         thttp.NewClient(),
		selector:           selector,
		events:             events,
		payloadObjectField: payloadObjectField,
		payloadTemplate:    payloadTemplate,
		headers:            headers,
		disabled:           disabled,
		config:             config,
		parameters:         parameters,
		sendRetryCount:     webhookSendRetryCount,
		sendRetryBaseDelay: webhookSendRetryBaseDelay,
	}

	for _, opt := range opts {
		opt(wl)
	}

	return wl
}

type WebhookListener struct {
	name string
	// TODO(emil): check if all these fields need to be exported
	Uri                string
	Log                *zap.SugaredLogger
	HttpClient         *http.Client
	selector           string
	events             []testkube.EventType
	payloadObjectField string
	payloadTemplate    string
	headers            map[string]string
	disabled           bool
	config             map[string]executorv1.WebhookConfigValue
	parameters         []executorv1.WebhookParameterSchema

	grpcClient cloud.TestKubeCloudAPIClient
	apiKey     string
	agentID    string
	// maintenance, when it does not allow new work, stops every delivery.
	maintenance maintenance.State

	sendRetryCount     int
	sendRetryBaseDelay time.Duration

	// Optional fields
	testWorkflowResultsRepository testworkflow.Repository
	webhookResultsRepository      cloudwebhook.WebhookRepository
	secretClient                  secret.Getter
	metrics                       v1.Metrics
	envs                          map[string]string
	dashboardURI                  string
	orgID                         string
	envID                         string
}

// WebhookListenerOption is a functional option for WebhookListener
type WebhookListenerOption func(*WebhookListener)

// listenerWithTestWorkflowResultsRepository configures the test workflow results repository for the webhook listener.
func listenerWithTestWorkflowResultsRepository(repo testworkflow.Repository) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.testWorkflowResultsRepository = repo
	}
}

// listenerWithWebhookResultsRepository sets the repository used for collecting webhook results
func listenerWithWebhookResultsRepository(repo cloudwebhook.WebhookRepository) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.webhookResultsRepository = repo
	}
}

// listenerWithSecretClient configures the secret client for the webhook listener.
func listenerWithSecretClient(secretClient secret.Getter) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.secretClient = secretClient
	}
}

// listenerWithMetrics configures the metrics for the webhook listener.
func listenerWithMetrics(metrics v1.Metrics) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.metrics = metrics
	}
}

// listenerWithEnvs sets the agent's environment variables to be used in templates.
func listenerWithEnvs(envs map[string]string) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.envs = envs
	}
}

// ListenerWithDashboardURI sets the dashboard URI for the connection to the
// control plane to be used in templates.
func ListenerWithDashboardURI(dashboardURI string) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.dashboardURI = dashboardURI
	}
}

// ListenerWithOrgID sets the organization ID for the connection to the
// control plane to be used in templates.
func ListenerWithOrgID(orgID string) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.orgID = orgID
	}
}

// ListenerWithEnvID sets the environment ID for the connection to the
// control plane to be used in templates.
func ListenerWithEnvID(envID string) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.envID = envID
	}
}

// ListenerWithGRPCClient sets the gRPC client for Cloud API communication.
// Used by agent to communicate with control plane for credential resolution.
func ListenerWithGRPCClient(client cloud.TestKubeCloudAPIClient) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.grpcClient = client
	}
}

// ListenerWithAPIKey sets the API key for gRPC authentication
func ListenerWithAPIKey(apiKey string) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.apiKey = apiKey
	}
}

// ListenerWithAgentID sets the agent ID for gRPC metadata
func ListenerWithAgentID(agentID string) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.agentID = agentID
	}
}

// ListenerWithMaintenance stops deliveries while state is in cordon or read-only. Events that
// arrive meanwhile are not delivered later.
func ListenerWithMaintenance(state maintenance.State) WebhookListenerOption {
	return func(wl *WebhookListener) {
		wl.maintenance = state
	}
}

func (l *WebhookListener) Name() string {
	return common.ListenerName(l.name)
}

func (l *WebhookListener) Selector() string {
	return l.selector
}

func (l *WebhookListener) Events() []testkube.EventType {
	return l.events
}

func (l *WebhookListener) Metadata() map[string]string {
	return map[string]string{
		"name":               l.Name(),
		"selector":           l.selector,
		"events":             fmt.Sprintf("%v", l.events),
		"payloadObjectField": l.payloadObjectField,
		"disabled":           fmt.Sprint(l.disabled),
	}
}

func (l *WebhookListener) PayloadObjectField() string {
	return l.payloadObjectField
}

func (l *WebhookListener) PayloadTemplate() string {
	return l.payloadTemplate
}

func (l *WebhookListener) Headers() map[string]string {
	return l.headers
}

func (l *WebhookListener) Disabled() bool {
	return l.disabled
}

func (l *WebhookListener) Match(event testkube.Event) bool {
	_, valid := event.Valid(l.Group(), l.Selector(), l.Events())
	if !valid {
		return false
	}
	// Handle disabled Webhooks
	switch {
	case l.disabled:
		l.Log.With(event.Log()...).Debug("webhook listener is disabled")
		return false
	case !maintenance.AllowsNewWork(l.maintenance):
		l.Log.With(event.Log()...).Debugw("webhook listener is paused by maintenance mode", "mode", maintenance.Current(l.maintenance).String())
		return false
	case event.TestExecution != nil && event.TestExecution.DisableWebhooks:
		l.Log.With(event.Log()...).Debug("webhook listener is disabled for test execution")
		return false
	case event.TestSuiteExecution != nil && event.TestSuiteExecution.DisableWebhooks:
		l.Log.With(event.Log()...).Debug("webhook listener is disabled for test suite execution")
		return false
	case event.TestWorkflowExecution != nil && (event.TestWorkflowExecution.DisableWebhooks ||
		(event.TestWorkflowExecution.SilentMode != nil && event.TestWorkflowExecution.SilentMode.Webhooks)):
		l.Log.With(event.Log()...).Debug("webhook listener is disabled for test workflow execution")
		return false
	default:
		return true
	}
}

func (l *WebhookListener) Notify(event testkube.Event) (result testkube.EventResult) {
	var statusCode int
	var err error
	var skippedBecomeEvent bool

	log := l.Log.With(event.Log()...)

	// Log webhook execution start
	eventType := "unknown"
	if event.Type_ != nil {
		eventType = string(*event.Type_)
	}
	log.Infow("webhook execution started",
		"webhook_name", l.name,
		"event_type", eventType,
		"selector", l.selector)

	// load global envs to be able to use them in templates
	event.Envs = l.envs

	defer func() {
		// TODO(emil): using this deferred is a really strange/unreadable
		// pattern to process the results; simply wrap the inside logic to make
		// this more readable

		// Webhook metrics
		var eventType, res string
		if event.Type_ != nil {
			eventType = string(*event.Type_)
		}
		res = "success"
		if result.Error() != "" {
			res = "error"
		}
		// Only increment metrics if webhook actually executed
		if !skippedBecomeEvent {
			l.metrics.IncWebhookEventCount(l.name, eventType, res)
		}

		// Log webhook execution result
		if result.Error() != "" {
			log.Errorw("webhook execution failed",
				"webhook_name", l.name,
				"event_type", eventType,
				"status_code", statusCode,
				"error", result.Error())
		} else if skippedBecomeEvent {
			// Webhook was skipped because become event didn't match criteria
			log.Debugw("webhook execution skipped",
				"webhook_name", l.name,
				"event_type", eventType,
				"reason", result.Result)
		} else {
			log.Infow("webhook execution succeeded",
				"webhook_name", l.name,
				"event_type", eventType,
				"status_code", statusCode)
		}

		// Webhook telemetry
		if l.webhookResultsRepository == nil {
			return
		}
		errorMessage := ""
		if err != nil {
			errorMessage = err.Error()
		}
		// Only collect telemetry if webhook actually executed. A read-only runner writes nothing to
		// the Control Plane, even for a delivery that started before the mode changed.
		if !skippedBecomeEvent && !maintenance.AllowsWrites(l.maintenance) {
			log.Infow("webhook execution result not collected: maintenance mode", "mode", maintenance.Current(l.maintenance).String())
		} else if !skippedBecomeEvent {
			if err = l.webhookResultsRepository.CollectExecutionResult(context.Background(), event, l.name, errorMessage, statusCode); err != nil {
				log.Errorw("webhook collecting execution result error", "error", err)
			}
		}
	}()

	if event.Type_ != nil && event.Type_.IsBecome() {
		// Verify execution is actually finished before checking become state
		finished := (event.TestWorkflowExecution != nil && event.TestWorkflowExecution.Result != nil &&
			event.TestWorkflowExecution.Result.Status != nil && event.TestWorkflowExecution.Result.Status.Finished())
		if !finished {
			skippedBecomeEvent = true
			return testkube.NewSuccessEventResult(event.Id, "test workflow execution is not in finished state")
		}

		became, err := l.hasBecomeState(event)
		if err != nil {
			l.Log.With(event.Log()...).Errorw("could not get previous finished state", "error", err)
		}
		if !became {
			skippedBecomeEvent = true
			return testkube.NewSuccessEventResult(event.Id, "webhook is set to become state only; state has not become")
		}
	}

	body := bytes.NewBuffer([]byte{})

	config, err := l.resolveConfig(event)
	if err != nil {
		log.Errorw("webhook config resolution error", "error", err)
		result = testkube.NewFailedEventResult(event.Id, err)
		return
	}

	var uri []byte
	uri, err = l.processTemplate("uri", l.Uri, event, config)
	if err != nil {
		log.Errorw("uri template processing error", "error", err)
		result = testkube.NewFailedEventResult(event.Id, err)
		return
	}

	if l.payloadTemplate != "" {
		var data []byte
		data, err = l.processTemplate("payload", l.payloadTemplate, event, config)
		if err != nil {
			log.Errorw("payload template processing error", "error", err)
			result = testkube.NewFailedEventResult(event.Id, err)
			return
		}

		_, err = body.Write(data)
	} else {
		// clean envs if not requested explicitly by payload template
		cleanEvent := event
		cleanEvent.Envs = nil
		err = json.NewEncoder(body).Encode(cleanEvent)
		if err == nil && l.payloadObjectField != "" {
			data := map[string]string{l.payloadObjectField: body.String()}
			body.Reset()
			err = json.NewEncoder(body).Encode(data)
		}
	}

	if err != nil {
		err = errors.Wrap(err, "webhook send encode error")
		log.Errorw("webhook send encode error", "error", err)
		result = testkube.NewFailedEventResult(event.Id, err)
		return
	}

	bodyBytes := body.Bytes()

	// Webhook delivery is at-least-once by design: on network errors, 5xx, and 429 the
	// same payload may reach the subscriber more than once. This matches the industry
	// convention (Stripe, GitHub, Slack) where dedupe is the subscriber's responsibility.
	processedHeaders := make(map[string]string, len(l.headers))
	for key, value := range l.headers {
		values := []*string{&key, &value}
		for i := range values {
			data, err := l.processTemplate("header", *values[i], event, config)
			if err != nil {
				log.Errorw("header template processing error", "error", err)
				result = testkube.NewFailedEventResult(event.Id, err)
				return
			}

			*values[i] = string(data)
		}

		processedHeaders[key] = value
	}

	var respBody []byte
	var sendErr error
	for attempt := 0; attempt < l.sendRetryCount; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * l.sendRetryBaseDelay)
		}
		// Cordon and read-only send no webhooks. Match only stops deliveries that have not started,
		// and the mode can change after it or during a retry delay, so check before every attempt.
		// The check comes before the reset below, so a stopped retry keeps the subscriber's last
		// response for the logs and the delivery result.
		if mode := maintenance.Current(l.maintenance); !mode.AllowsNewWork() {
			sendErr = fmt.Errorf("%w: the runner is in %s mode and sends no webhook", maintenance.ErrMaintenance, mode)
			log.Infow("webhook delivery stopped: maintenance mode", "attempt", attempt, "mode", mode.String())
			break
		}

		// Reset per-attempt state so a later transport failure does not pair with
		// the previous attempt's response body or status code in logs and telemetry.
		respBody = nil
		statusCode = 0

		var req *http.Request
		req, err = http.NewRequestWithContext(context.Background(), http.MethodPost, string(uri), bytes.NewReader(bodyBytes))
		if err != nil {
			log.Errorw("webhook request creating error", "error", err)
			result = testkube.NewFailedEventResult(event.Id, err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range processedHeaders {
			req.Header.Set(k, v)
		}

		var resp *http.Response
		resp, sendErr = l.HttpClient.Do(req)
		if sendErr != nil {
			if attempt < l.sendRetryCount-1 {
				log.Warnw("webhook send transient error, retrying", "attempt", attempt, "error", sendErr)
			}
			continue
		}

		respBody, sendErr = io.ReadAll(resp.Body)
		resp.Body.Close()
		if sendErr != nil {
			if attempt < l.sendRetryCount-1 {
				log.Warnw("webhook read response transient error, retrying", "attempt", attempt, "error", sendErr)
			}
			continue
		}

		statusCode = resp.StatusCode
		if statusCode >= 500 || statusCode == http.StatusTooManyRequests {
			sendErr = fmt.Errorf("webhook response with retryable status code: %d", statusCode)
			if attempt < l.sendRetryCount-1 {
				log.Warnw("webhook returned retryable status, retrying", "attempt", attempt, "status", statusCode)
			}
			continue
		}

		sendErr = nil
		break
	}

	responseStr := string(respBody)
	if sendErr != nil {
		err = sendErr
		log.Errorw("webhook send error after retries", "error", err, "status", statusCode, "response", responseStr)
		result = testkube.NewFailedEventResult(event.Id, err).WithResult(responseStr)
		return
	}

	if statusCode >= 400 {
		err = fmt.Errorf("webhook response with bad status code: %d", statusCode)
		log.Errorw("webhook send error", "error", err, "status", statusCode, "response", responseStr)
		result = testkube.NewFailedEventResult(event.Id, err).WithResult(responseStr)
		return
	}

	result = testkube.NewSuccessEventResult(event.Id, responseStr)
	return
}

func (l *WebhookListener) Kind() string {
	return "webhook"
}

func (l *WebhookListener) Group() string {
	if l.envID != "" {
		return l.envID
	}
	return ""
}

// credentialPattern matches {{credential("name")}} or {{credential('name')}} patterns
var credentialPattern = regexp.MustCompile(`\{\{credential\(["']([^"']+)["']\)\}\}`)

func (l *WebhookListener) processTemplate(field, body string, event testkube.Event, config map[string]string) ([]byte, error) {
	log := l.Log.With(event.Log()...)

	// Pre-process template to convert function call syntax to Go template syntax
	// Convert {{credential("name")}} to {{credential "name"}}
	body = credentialPattern.ReplaceAllString(body, `{{credential "$1"}}`)

	// Setup credential repository for template functions
	var repo credentials.CredentialRepository
	if l.grpcClient != nil {
		repo = newGRPCCredentialAdapter(l.grpcClient, l.envID, "", l.apiKey, l.orgID, l.agentID)
	}

	// Process with Go templates - credentials are resolved as template functions
	var tmpl *template.Template
	funcMap := template.FuncMap{
		"tostr":                            text.ToStr,
		"executionstatustostring":          testkube.ExecutionStatusString,
		"testsuiteexecutionstatustostring": testkube.TestSuiteExecutionStatusString,
		"testworkflowstatustostring":       testkube.TestWorkflowStatusString,
		"credential": func(name string) (string, error) {
			if repo == nil {
				return "", fmt.Errorf("credential %q cannot be resolved: gRPC client is not configured", name)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			value, err := repo.Get(ctx, name)
			if err != nil {
				log.Errorw("failed to resolve credential",
					"credential_name", name,
					"error", err)
				return "", err
			}

			log.Infow("resolved credential",
				"credential_name", name)

			return string(value), nil
		},
	}

	tmpl, err := utils.NewTemplate(field).Funcs(funcMap).Parse(body)
	if err != nil {
		log.Errorw(fmt.Sprintf("creating webhook %s error", field), "error", err)
		return nil, err
	}

	var buffer bytes.Buffer
	if err = tmpl.ExecuteTemplate(&buffer, field, NewTemplateVars(event, l.dashboardURI, l.orgID, l.envID, config)); err != nil {
		log.Errorw(fmt.Sprintf("executing webhook %s error", field), "error", err)
		return nil, err
	}

	return buffer.Bytes(), nil
}

// resolveConfig builds the config values of the webhook once for a notification. It reads each secret
// reference once, so a notification does not read a secret again for each templated field.
func (l *WebhookListener) resolveConfig(event testkube.Event) (map[string]string, error) {
	log := l.Log.With(event.Log()...)

	config := make(map[string]string)
	for key, val := range l.config {
		var data string
		if val.Value != nil {
			data = *val.Value
		}

		if val.Secret != nil {
			if l.secretClient == nil {
				log.Errorw("secret references are unsupported in webhooks", "name", val.Secret.Name)
				return nil, errors.New("secret references are unsupported in webhooks")
			}
			var ns []string
			if val.Secret.Namespace != "" {
				ns = append(ns, val.Secret.Namespace)
			}

			elements, err := l.secretClient.Get(val.Secret.Name, ns...)
			if err != nil {
				log.Errorw("error secret loading", "error", err, "name", val.Secret.Name)
				return nil, err
			}

			if element, ok := elements[val.Secret.Key]; ok {
				data = element
			} else {
				log.Errorw("error secret key finding loading", "name", val.Secret.Name, "key", val.Secret.Key)
				return nil, errors.New("error secret key finding loading")
			}
		}

		config[key] = data
	}

	for _, parameter := range l.parameters {
		if _, ok := config[parameter.Name]; !ok {
			if parameter.Default_ != nil {
				config[parameter.Name] = *parameter.Default_
			} else if parameter.Required {
				log.Errorw("error missing required parameter", "name", parameter.Name)
				return nil, errors.New("error missing required parameter")
			}
		}

		if parameter.Pattern != "" {
			re, err := regexp.Compile(parameter.Pattern)
			if err != nil {
				log.Errorw("error compiling pattern", "error", err, "name", parameter.Name, "pattern", parameter.Pattern)
				return nil, err
			}

			if data, ok := config[parameter.Name]; ok && !re.MatchString(data) {
				log.Errorw("error matching pattern", "error", err, "name", parameter.Name, "pattern", parameter.Pattern)
				return nil, errors.New("error matching pattern")
			}
		}
	}
	return config, nil
}

func (l *WebhookListener) hasBecomeState(event testkube.Event) (bool, error) {
	log := l.Log.With(event.Log()...)

	if event.TestExecution != nil && event.Type_ != nil {
		log.Warn("unable to determine become state, test execution results queries not supported")
		return false, nil
	}

	if event.TestSuiteExecution != nil && event.TestSuiteExecution.TestSuite != nil && event.Type_ != nil {
		log.Warn("unable to determine become state, testsuite execution results queries not supported")
		return false, nil
	}

	if event.TestWorkflowExecution != nil && event.TestWorkflowExecution.Workflow != nil && event.Type_ != nil {
		if l.testWorkflowResultsRepository == nil {
			log.Warn("unable to determine become state, testworkflow execution results queries not supported")
			return false, nil
		}
		prevStatus, err := l.testWorkflowResultsRepository.GetPreviousFinishedState(context.Background(), event.TestWorkflowExecution.Workflow.Name, event.TestWorkflowExecution.StatusAt, testworkflow.GetPreviousFinishedStateOptions{
			SkipSilentWebhookExecutions: true,
		})
		if err != nil {
			return false, err
		}

		if prevStatus == "" {
			log.Debugw(fmt.Sprintf("no previous finished state for test workflow %s", event.TestWorkflowExecution.Workflow.Name))
			return true, nil
		}

		return event.Type_.IsBecomeTestWorkflowExecutionStatus(prevStatus), nil
	}

	return false, nil
}
