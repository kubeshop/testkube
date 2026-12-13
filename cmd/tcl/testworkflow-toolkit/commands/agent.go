// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/data"
	toolkitcommon "github.com/kubeshop/testkube/cmd/testworkflow-toolkit/common"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/env"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/env/config"
	"github.com/kubeshop/testkube/pkg/capabilities"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/controlplaneclient"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/grpcutils"
	"github.com/kubeshop/testkube/pkg/tcl/expressionstcl"
	"github.com/kubeshop/testkube/pkg/tcl/testworkflowstcl/agentfiles"
	"github.com/kubeshop/testkube/pkg/tcl/testworkflowstcl/agentoutputs"
)

// agentSubject names the agent step in an error of its definition.
const agentSubject = "The agent step"

const (
	agentPollInterval = 2 * time.Second
	// agentCallTimeout limits one call, so a connection that hangs counts as a failed call.
	agentCallTimeout = time.Minute
	// agentCancelTimeout limits the cancel call. The process has little time after a stop
	// signal, and the control plane also cancels a turn that nobody reads.
	agentCancelTimeout = 5 * time.Second
	// agentPollFailureLimit is the number of failed reads in sequence that the step accepts.
	// A restart of the control plane must not fail a turn that still runs there.
	agentPollFailureLimit = 10
)

// agentResponseFile is the file in the results folder of the step that holds the answer. The
// answer is not a step output, because a step output has a size limit and an answer has none.
// A later step gets its path from step.<id>.agent.responseFile.
const agentResponseFile = data.StepAgentResponseName

// instructionStart is the first byte of an instruction for the init process and for the Runner.
const instructionStart = "\x01"

// plainText removes each instruction start byte from text that an AI Agent or a tool wrote.
//
// A log line that starts with this byte and the byte 0x05 is an instruction, and an instruction
// can set the result or an output of a different step. Removing only the pair is not sufficient,
// because the text around a removed pair can join into a new pair.
func plainText(s string) string {
	return strings.ReplaceAll(s, instructionStart, "")
}

// agentCapabilityError returns an error when the control plane cannot run the agent step as the
// spec asks. A control plane with no support for the settings of a step ignores them, and the turn
// then runs with the settings of the AI Agent. So the step fails before it starts the turn.
func agentCapabilityError(published []*cloud.Capability, spec testworkflowsv1.StepAgent) error {
	if !capabilities.Enabled(published, capabilities.CapabilityAgentStep) {
		return fmt.Errorf("this control plane cannot run the agent step: it does not publish the %q capability. "+
			"Upgrade the control plane to a version that has AI Agent steps, and enable them",
			string(capabilities.CapabilityAgentStep))
	}
	hasSettings := spec.Model != "" || spec.Thinking != "" || len(spec.AutoApprove) > 0
	if hasSettings && !capabilities.Enabled(published, capabilities.CapabilityAgentStepSettings) {
		return fmt.Errorf("this control plane cannot apply model, thinking or autoApprove of an agent step: it does not publish the %q capability. "+
			"Remove these settings from the step, or upgrade the control plane",
			string(capabilities.CapabilityAgentStepSettings))
	}
	return nil
}

// agentMachine returns the values that the spec of the step can read. These are the values of the
// workflow and its steps, and the data of the executions that an earlier step started. The init
// process resolves the same set for a step that it does not hide.
func agentMachine(executions expressions.Machine) expressions.Machine {
	return expressions.CombinedMachines(data.GetBaseTestWorkflowMachine(), data.ExecutionMachine(), executions)
}

// resolveAgentSpec resolves the expressions in the spec of the step. The processor hides the spec
// from the init process, so this is the only place that resolves them.
func resolveAgentSpec(spec testworkflowsv1.StepAgent, machines ...expressions.Machine) (testworkflowsv1.StepAgent, error) {
	if err := expressions.Finalize(&spec, machines...); err != nil {
		return spec, &DefinitionError{Subject: agentSubject, Err: err}
	}
	if spec.Name == "" {
		return spec, &DefinitionError{Subject: agentSubject, Err: errors.New("the name of the AI Agent is empty")}
	}
	return spec, nil
}

// agentStep runs one turn of an AI Agent and gives its answer to the next steps.
type agentStep struct {
	// connect returns the client of the control plane. The step calls it after it writes the
	// default outputs, so a step that cannot reach the control plane also leaves them.
	connect         func() (controlplaneclient.AgentTurnClient, error)
	client          controlplaneclient.AgentTurnClient
	capabilities    []*cloud.Capability
	capabilitiesErr error
	out             io.Writer
	// requestID identifies this attempt of the step. Each start call of the process sends it, so
	// a retry of the call returns the turn that the first call started.
	requestID string
	stepRef   string
	// outputsDir is the directory that the init process reads the step outputs from.
	outputsDir string
	// resultsDir is the results directory of the step. It is empty when the step has no ID. It
	// holds the answer and the files of the AI Agent.
	resultsDir   string
	pollInterval time.Duration
	// lastText is the last text of the AI Agent that the step printed.
	lastText string
}

// run runs the turn and gives the declared outputs a value. When the turn gives no valid
// outputs, each output that has a default takes it, so a later condition reads a known value.
func (s *agentStep) run(ctx context.Context, spec testworkflowsv1.StepAgent) error {
	if err := s.runTurn(ctx, spec); err != nil {
		return s.failWithDefaults(spec.Outputs, err)
	}
	return nil
}

// failWithDefaults writes the default of each output after the step failed, and returns the
// failure.
func (s *agentStep) failWithDefaults(schemas map[string]testworkflowsv1.ParameterSchema, err error) error {
	defaults := agentOutputDefaults(schemas)
	if writeErr := s.writeOutputs(defaults); writeErr != nil {
		s.printf("warn: cannot write the default outputs: %s\n", writeErr.Error())
	} else if len(defaults) > 0 {
		// A default here is not a value from the AI Agent, and a later step acts on it. The
		// log says so, because the value looks the same as a real one in an expression.
		names := make([]string, 0, len(defaults))
		for _, name := range agentoutputs.Names(schemas) {
			if value, ok := defaults[name]; ok {
				names = append(names, name+"="+value)
			}
		}
		s.printf("warn: the step failed (%s), so it uses the defaults of its outputs: %s\n", err.Error(), strings.Join(names, ", "))
	}
	return err
}

// runTurn starts the turn and follows it to its end. It returns an error for each end that is
// not a completed turn with valid outputs.
func (s *agentStep) runTurn(ctx context.Context, spec testworkflowsv1.StepAgent) error {
	// The answer is a file in the results directory. The processor gives each step an ID. A turn
	// costs time and tokens, so the step starts no turn when it has no place for the answer.
	if s.resultsDir == "" {
		return &DefinitionError{Subject: agentSubject, Err: errors.New("the step has no results directory for the answer, because it has no id. Set an id on the step")}
	}
	results, err := s.openResults()
	if err != nil {
		return err
	}
	defer results.Close()
	if err := s.removeTurnFiles(results); err != nil {
		return err
	}
	// The init process kills the step at its timeout, and a killed step writes nothing more. A
	// condition on an output that does not exist aborts the execution. So the step writes the
	// defaults before the turn, and the values of the AI Agent replace them at the end.
	if err := s.writeOutputs(agentOutputDefaults(spec.Outputs)); err != nil {
		return err
	}
	// A failed read is not a control plane with no support for the step, so the error does not
	// tell the author to upgrade it.
	if s.capabilitiesErr != nil {
		return fmt.Errorf("cannot read the capabilities of the control plane, so the step cannot check that it runs AI Agent steps: %w", s.capabilitiesErr)
	}
	if err := agentCapabilityError(s.capabilities, spec); err != nil {
		return err
	}
	schema, err := agentoutputs.SchemaJSON(spec.Outputs)
	if err != nil {
		return &DefinitionError{Subject: agentSubject, Err: err}
	}
	prompt := spec.Prompt
	if !s.toolOutputs() {
		prompt += agentOutputsContract(spec.Outputs)
	}
	client, err := s.connect()
	if err != nil {
		return fmt.Errorf("cannot reach the control plane: %w", err)
	}
	s.client = client
	turn, err := s.call(ctx, func(ctx context.Context) (*cloud.AgentTurn, error) {
		return s.client.StartAgentTurn(ctx, &cloud.StartAgentTurnRequest{
			RequestId:     s.requestID,
			StepRef:       s.stepRef,
			AgentName:     spec.Name,
			Prompt:        prompt,
			OutputsSchema: schema,
			// This toolkit writes the files of a completed turn. A control plane that does not
			// know the field ignores it and returns no files.
			AcceptsFiles: true,
			Model:        spec.Model,
			Thinking:     spec.Thinking,
			AutoApprove:  spec.AutoApprove,
		})
	})
	if err != nil {
		return fmt.Errorf("cannot start the AI Agent %q: %w", spec.Name, err)
	}
	turnID := turn.GetId()
	s.printf("AI Agent %q started. Session: %s\n", spec.Name, plainText(turn.GetSessionId()))

	for {
		s.printEvents(turn.GetEvents())

		switch turn.GetState() {
		case cloud.AgentTurnState_AGENT_TURN_STATE_COMPLETED:
			return s.writeAnswer(results, turn, spec.Outputs)
		case cloud.AgentTurnState_AGENT_TURN_STATE_FAILED:
			return fmt.Errorf("the AI Agent failed: %s", plainText(turn.GetMessage()))
		case cloud.AgentTurnState_AGENT_TURN_STATE_CANCELED:
			return fmt.Errorf("the turn of the AI Agent was canceled: %s", plainText(turn.GetMessage()))
		case cloud.AgentTurnState_AGENT_TURN_STATE_WORKING:
		default:
			// A state that this toolkit does not know can be a state that waits for input. The
			// step cannot give input, so it must not wait for the end of such a turn.
			s.cancel(turnID)
			return fmt.Errorf("the control plane returned the turn state %q, which this Runner does not know. Upgrade the Runner", turn.GetState().String())
		}

		turn, err = s.poll(ctx, turnID, turn.GetNext())
		if err != nil {
			// The step ends here, and the turn can still run in the control plane.
			s.cancel(turnID)
			return err
		}
	}
}

// poll waits one poll interval and reads the turn. After a transient error it waits and reads
// again, up to the failure limit.
func (s *agentStep) poll(ctx context.Context, turnID string, after uint32) (*cloud.AgentTurn, error) {
	for failures := 0; ; {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the step stopped before the AI Agent gave its answer: %w", context.Cause(ctx))
		case <-time.After(s.pollInterval):
		}

		turn, err := s.call(ctx, func(ctx context.Context) (*cloud.AgentTurn, error) {
			return s.client.GetAgentTurn(ctx, turnID, after)
		})
		if err == nil {
			return turn, nil
		}
		if ctx.Err() != nil {
			continue
		}
		failures++
		if !isTransientCallError(err) || failures >= agentPollFailureLimit {
			return nil, fmt.Errorf("cannot read the turn of the AI Agent: %w", err)
		}
	}
}

// call runs one call to the control plane with the call timeout.
func (s *agentStep) call(ctx context.Context, fn func(ctx context.Context) (*cloud.AgentTurn, error)) (*cloud.AgentTurn, error) {
	ctx, cancel := context.WithTimeout(ctx, agentCallTimeout)
	defer cancel()
	return fn(ctx)
}

// isTransientCallError reports whether a later call can succeed after this error.
func isTransientCallError(err error) bool {
	return grpcutils.IsTransient(err) || errors.Is(err, context.DeadlineExceeded)
}

// cancel asks the control plane to stop the turn. It runs when the step ends before the turn
// does, so the context of the step can be done already and the call uses its own.
func (s *agentStep) cancel(turnID string) {
	ctx, cancel := context.WithTimeout(context.Background(), agentCancelTimeout)
	defer cancel()
	if _, err := s.client.CancelAgentTurn(ctx, turnID); err != nil {
		s.printf("warn: cannot cancel the turn of the AI Agent: %s\n", err.Error())
	}
}

func (s *agentStep) printEvents(events []*cloud.AgentTurnEvent) {
	for _, event := range events {
		text := plainText(event.GetText())
		switch event.GetKind() {
		case cloud.AgentTurnEventKind_AGENT_TURN_EVENT_KIND_TOOL_CALL:
			line := "Tool call: " + plainText(event.GetTool())
			if text != "" {
				line += " " + text
			}
			s.printf("%s\n", line)
		default:
			s.printText(text)
		}
	}
}

// printText prints a text of the AI Agent and keeps it, so the step does not print the answer
// a second time.
func (s *agentStep) printText(text string) {
	if text = strings.TrimSpace(text); text != "" {
		s.printf("%s\n", text)
		s.lastText = text
	}
}

// writeAnswer writes the file with the answer, then the files of the AI Agent, and then the
// declared outputs, all in the results folder of the step. The answer comes first, so a person
// reads it also when the files or the outputs are not valid. The step checks the outputs before
// it writes a file, so a turn that fails for its outputs leaves no file of the AI Agent.
func (s *agentStep) writeAnswer(results *os.Root, turn *cloud.AgentTurn, outputs map[string]testworkflowsv1.ParameterSchema) error {
	answer := plainText(turn.GetAnswer())
	trimmed := strings.TrimSpace(answer)
	// A turn can end on the outputs tool with no text. It then has no answer file, so
	// step.<id>.agent.responseFile has no value, and a later step does not read an empty file.
	if trimmed != "" {
		if _, err := createFile(results, agentResponseFile, answer); err != nil {
			return fmt.Errorf("cannot write the answer of the AI Agent: %w", err)
		}
	}
	// The log shows what the AI Agent returned. The answer is the last text of the turn, so the
	// events print it, but a turn whose events the control plane cannot read has only the answer.
	if trimmed != s.lastText {
		s.printText(trimmed)
	}
	var values map[string]string
	if len(outputs) > 0 {
		fields, err := agentOutputFields(s.toolOutputs(), turn.GetOutputs(), answer)
		if err == nil {
			values, err = resolveAgentOutputs(outputs, fields)
		}
		if err != nil {
			return fmt.Errorf("the answer of the AI Agent does not give the outputs of the step: %w", err)
		}
	}
	if err := s.writeFiles(results, turn.GetFiles()); err != nil {
		return err
	}
	return s.writeOutputs(values)
}

// openResults opens the results folder of the step as a root. An earlier step can write in the
// data folder and in the folder of all results, so it can replace either folder with a symbolic
// link. The step then refuses the folder, because through the link it would empty and write a
// folder that a later step runs, such as the repository. The data folder is a volume of the pod,
// so the step trusts it.
func (s *agentStep) openResults() (*os.Root, error) {
	baseDir := filepath.Dir(s.resultsDir)
	data, err := os.OpenRoot(filepath.Dir(baseDir))
	if err != nil {
		return nil, fmt.Errorf("cannot open the folder of the step results: %w", err)
	}
	defer data.Close()
	base, err := openFolder(data, filepath.Base(baseDir))
	if err != nil {
		return nil, err
	}
	defer base.Close()
	return openFolder(base, filepath.Base(s.resultsDir))
}

// openFolder opens the folder name in parent as a root, and refuses a symbolic link. The init
// process makes the folders before the step starts. The step makes a folder when it does not
// exist, so it does not depend on that order.
func openFolder(parent *os.Root, name string) (*os.Root, error) {
	if err := parent.Mkdir(name, 0o777); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("cannot make the results folder %q: %w", name, err)
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("cannot read the results folder %q: %w", name, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("the results folder %q is not a folder, or it is a symbolic link: the step writes no file through it", name)
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, fmt.Errorf("cannot open the results folder %q: %w", name, err)
	}
	// A link can replace the folder after the check, so the step compares the folder that it
	// opened with the folder that it checked.
	opened, err := root.Stat(".")
	if err == nil && !os.SameFile(info, opened) {
		err = errors.New("the folder changed while the step opened it")
	}
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("cannot open the results folder %q: %w", name, err)
	}
	return root, nil
}

// writeFiles writes the files of the AI Agent to the results folder of the step, where a later
// step reads them at step.<id>.results, as it reads the files of any step. The AI Agent reads
// text that an attacker can control, so it writes only there: it cannot change a file of the
// repository or of an earlier step, which a later step can run. The step checks all files before
// it writes one, and it removes the files that it wrote when a later write fails, so a failed
// step leaves no part of the files. It prints the name of each file.
func (s *agentStep) writeFiles(root *os.Root, files []*cloud.AgentTurnFile) error {
	if len(files) == 0 {
		return nil
	}
	if err := agentfiles.Check(files); err != nil {
		return fmt.Errorf("the AI Agent wrote files that the step cannot write: %w", err)
	}
	if err := checkReservedNames(files); err != nil {
		return fmt.Errorf("the AI Agent wrote files that the step cannot write: %w", err)
	}
	// The root keeps each write in the folder, also when a symbolic link changes after CheckLinks.
	if err := agentfiles.CheckLinks(root, files); err != nil {
		return fmt.Errorf("the AI Agent wrote files that the step cannot write: %w", err)
	}
	written, err := writeAgentFiles(root, files)
	if err != nil {
		// A part of the files can make a later step act on a set that the AI Agent did not give.
		for _, name := range written {
			if removeErr := root.Remove(name); removeErr != nil {
				s.printf("warn: cannot remove the file %q of the AI Agent: %s\n", filepath.ToSlash(name), removeErr.Error())
			}
		}
		return err
	}
	for _, file := range files {
		s.printf("File: %s (%s)\n", file.GetName(), byteCount(len(file.GetContent())))
	}
	return nil
}

// checkReservedNames returns an error for a file of the AI Agent with the name of the answer
// file, or in a folder with that name. Without it, a turn with no answer text gives a file of the
// AI Agent as the answer to step.<id>.agent.responseFile, and a later step that reads the answer
// file directly gets a folder of the AI Agent. The comparison ignores case, because on a file
// system that ignores case, such as the default one of macOS, a name in other case is the same
// file.
func checkReservedNames(files []*cloud.AgentTurnFile) error {
	for _, file := range files {
		first, _, _ := strings.Cut(file.GetName(), "/")
		if strings.EqualFold(first, agentResponseFile) {
			return fmt.Errorf("the file name %q is kept for the answer of the AI Agent, which the step writes to %s: give the file a different name", file.GetName(), agentResponseFile)
		}
	}
	return nil
}

// writeAgentFiles writes the files in the root. It creates each file and replaces none. It
// returns the names of the files that it wrote, also when a write fails.
func writeAgentFiles(root *os.Root, files []*cloud.AgentTurnFile) ([]string, error) {
	written := make([]string, 0, len(files))
	for _, file := range files {
		name := filepath.FromSlash(file.GetName())
		// A later step can run as another user, so the modes are the same as in writeStepFile.
		err := root.MkdirAll(filepath.Dir(name), 0o777)
		created := false
		if err == nil {
			created, err = createFile(root, name, file.GetContent())
		}
		if created {
			// The cleanup also removes a file whose write fails half-way.
			written = append(written, name)
		}
		if errors.Is(err, fs.ErrExist) {
			return written, fmt.Errorf("cannot write the file %q of the AI Agent: a file with this name exists, and the step replaces no file", file.GetName())
		}
		if err != nil {
			return written, fmt.Errorf("cannot write the file %q of the AI Agent: %w", file.GetName(), err)
		}
	}
	return written, nil
}

// createFile creates the file in the root and writes the content. It replaces no file and does
// not follow a symbolic link with the name, because O_EXCL fails for each entry that exists. It
// reports whether it created the file, so the caller can remove a file whose write failed.
func createFile(root *os.Root, name, content string) (bool, error) {
	// A later step can run as another user, so the modes are the same as in writeStepFile.
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return false, err
	}
	_, err = f.WriteString(content)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return true, err
}

func byteCount(n int) string {
	if n == 1 {
		return "1 byte"
	}
	return fmt.Sprintf("%d bytes", n)
}

// removeTurnFiles removes the answer and the files of the turn of an earlier attempt. A retry of
// the step uses the same folder, and the init process clears only the step outputs. Without
// this, a later step reads the answer or the files of the attempt that failed. Only this step
// writes in its results folder, so the step empties it. RemoveAll in the root removes a
// symbolic link and not its target.
func (s *agentStep) removeTurnFiles(results *os.Root) error {
	dir, err := results.Open(".")
	if err != nil {
		return fmt.Errorf("cannot read the files of an earlier attempt: %w", err)
	}
	names, err := dir.Readdirnames(-1)
	dir.Close()
	if err != nil {
		return fmt.Errorf("cannot read the files of an earlier attempt: %w", err)
	}
	for _, name := range names {
		if err := results.RemoveAll(name); err != nil {
			return fmt.Errorf("cannot remove the files of an earlier attempt: %w", err)
		}
	}
	return nil
}

func (s *agentStep) writeOutputs(values map[string]string) error {
	for name, value := range values {
		if err := writeStepFile(filepath.Join(s.outputsDir, name), value); err != nil {
			return fmt.Errorf("cannot write the %q output: %w", name, err)
		}
	}
	return nil
}

// toolOutputs reports whether the control plane gives the AI Agent a tool for the declared
// outputs. Without it the prompt asks for them as a block in the answer.
func (s *agentStep) toolOutputs() bool {
	return capabilities.Enabled(s.capabilities, capabilities.CapabilityAgentStepOutputs)
}

func (s *agentStep) printf(format string, args ...any) {
	fmt.Fprintf(s.out, format, args...)
}

// writeStepFile writes a file that the next steps read. They can run as a different user.
func writeStepFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0777); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0666)
}

func NewAgentCmd() *cobra.Command {
	var base64Encoded bool

	cmd := &cobra.Command{
		Use:   "agent <spec>",
		Short: "Run an AI Agent",
		Args:  cobra.ExactArgs(1),

		Run: func(cmd *cobra.Command, args []string) {
			if !base64Encoded {
				toolkitcommon.Fail(&DefinitionError{Subject: agentSubject, Err: errors.New("the spec must be base64 encoded")})
			}
			var spec testworkflowsv1.StepAgent
			if err := expressionstcl.DecodeBase64JSON(args[0], &spec); err != nil {
				toolkitcommon.Fail(&DefinitionError{Subject: agentSubject, Err: err})
			}

			if err := agentoutputs.CheckSchemas(spec.Outputs); err != nil {
				toolkitcommon.Fail(&DefinitionError{Subject: agentSubject, Err: err})
			}

			machine := agentMachine(data.ExecutionDataMachine())
			published, capabilitiesErr := env.ReadCapabilities()
			// The expression has no value for a step with no ID.
			resultsDir, _ := expressions.EvalExpression("step.results", machine)
			step := &agentStep{
				connect: func() (controlplaneclient.AgentTurnClient, error) {
					return env.Cloud()
				},
				out:             os.Stdout,
				requestID:       uuid.NewString(),
				stepRef:         config.Ref(),
				outputsDir:      data.GetOutputsDir(),
				pollInterval:    agentPollInterval,
				capabilities:    published,
				capabilitiesErr: capabilitiesErr,
			}
			if resultsDir != nil {
				step.resultsDir, _ = resultsDir.StringValue()
			}

			// The defaults are literals, so the step writes them also when its spec does not resolve.
			resolved, err := resolveAgentSpec(spec, machine)
			if err != nil {
				toolkitcommon.Fail(step.failWithDefaults(spec.Outputs, err))
			}
			if err := step.run(cmd.Context(), resolved); err != nil {
				toolkitcommon.Fail(err)
			}
		},
	}

	cmd.Flags().BoolVar(&base64Encoded, "base64", false, "spec is base64 encoded")

	return cmd
}
