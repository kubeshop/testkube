// Package webhook delivers Testkube events to webhook subscribers.
//
// # Delivery retries
//
// The listener (listener.go) retries the outbound HttpClient.Do for sendRetryCount attempts with a
// linear sendRetryBaseDelay. Network errors, 5xx and 429 are retried. Any other 4xx
// short-circuits, so a bad URL or an authentication failure is not spammed at the subscriber.
// Delivery is intentionally at-least-once: subscribers own deduplication, as with Stripe, GitHub
// and Slack webhooks.
//
// # Quality Gate verdict changes
//
// The Control Plane decides when a Quality Gate evaluation's verdict changes and sends one event
// per change through the agent event stream (pkg/agent runEventsReaderLoop): resource
// qualitygateevaluation, type become-qualitygate-<verdict> (passed, blocked, pending or held),
// and Event.QualityGateVerdictChange as the data. The event id is the id of the stored outcome,
// the same for every agent that receives it, so subscribers can deduplicate on it. Every connected
// agent with webhooks receives the event, so a webhook without a target fires once per agent, as
// for execution events; a change while no agent is connected is not delivered.
//
// These events are not become events in the sense of IsBecome: the agent does not look up
// execution history for them, and they carry no execution. AllEventTypes includes them, so the
// agent, websocket, dummy and k8s event listeners match them. A webhook selector matches the gate's
// where tags, then the evaluation's subject values (which win on the same key), then the gate's
// name under the reserved label qualitygate (QualityGateVerdictChange.Labels). Templates read
// the change as .QualityGateVerdictChange and the gate's dashboard page as .QualityGateURL.
//
// The publisher is testkube-cloud-api's internal/qualitygates; the payload and the event types
// change in both repositories together.
package webhook
