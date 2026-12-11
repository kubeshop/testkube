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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	initconstants "github.com/kubeshop/testkube/cmd/testworkflow-init/constants"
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

// The log of an agent step has blocks, so a reader sees which lines the model wrote. A block
// starts with a separator line that names its source, and the step prints a separator only when
// the source changes.
const (
	// agentLogSystem marks the lines that the step writes: the start, the tool calls, the files
	// and the warnings.
	agentLogSystem = "SYSTEM"
	// agentLogAgent marks the text of the AI Agent, as the model wrote it.
	agentLogAgent = "AGENT"
	// agentLogSeparatorWidth is the width of a separator line, the source included.
	agentLogSeparatorWidth = 100
)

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

// agentResponseFile is the file in the step results directory that holds the answer. The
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
	// resultsDir is the results directory of the step. It is empty when the step has no ID.
	resultsDir string
	// workDir is the working directory of the step, where the step writes the files of the AI
	// Agent. The artifacts of the step resolve their paths from the same directory.
	workDir string
	// reservedDirs are the folders where the workflow processes keep their own data. The step
	// writes no file of the AI Agent in them.
	reservedDirs []string
	pollInterval time.Duration
	// lastText is the last text of the AI Agent that the step printed.
	lastText string
	// logSource is the source of the current block of the log. It is empty before the first block.
	logSource string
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
	if err := s.removeTurnFiles(); err != nil {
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

	infoWritten := false
	for {
		s.printEvents(turn.GetEvents())
		// A turn that fails later still has a session, and a person finds the cause there.
		if session := plainText(turn.GetSessionId()); session != "" && !infoWritten {
			if err := s.writeInfo(map[string]string{data.StepAgentSession: session, data.StepAgentName: spec.Name}); err != nil {
				return err
			}
			infoWritten = true
		}

		switch turn.GetState() {
		case cloud.AgentTurnState_AGENT_TURN_STATE_COMPLETED:
			return s.writeAnswer(turn, spec.Outputs)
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

// printText prints a text of the AI Agent in an AGENT block and keeps it, so the step does not
// print the answer a second time.
func (s *agentStep) printText(text string) {
	if text = strings.TrimSpace(text); text != "" {
		s.startLogBlock(agentLogAgent)
		fmt.Fprintf(s.out, "%s\n", logText(text))
		s.lastText = text
	}
}

// writeAnswer writes the file with the answer, then the files of the AI Agent, and then the
// declared outputs. The answer comes first, so a person reads it also when the files or the
// outputs are not valid. The step checks the outputs before it writes a file, so a turn that
// fails for its outputs leaves no file.
func (s *agentStep) writeAnswer(turn *cloud.AgentTurn, outputs map[string]testworkflowsv1.ParameterSchema) error {
	answer := plainText(turn.GetAnswer())
	trimmed := strings.TrimSpace(answer)
	// A turn can end on the outputs tool with no text. It then has no answer file, so
	// step.<id>.agent.responseFile has no value, and a later step does not read an empty file.
	if trimmed != "" {
		if err := writeStepFile(filepath.Join(s.resultsDir, agentResponseFile), answer); err != nil {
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
	if err := s.writeFiles(turn.GetFiles()); err != nil {
		return err
	}
	return s.writeOutputs(values)
}

// writeFiles writes the files of the AI Agent to the working directory of the step. It checks
// all files before it writes one, and it removes the files that it wrote when a later write
// fails, so a failed step leaves no part of the files. It prints the name of each file, because
// the author matches the names in the artifact paths of the step.
func (s *agentStep) writeFiles(files []*cloud.AgentTurnFile) error {
	if len(files) == 0 {
		return nil
	}
	workDir, err := filepath.Abs(s.workDir)
	if err != nil {
		return fmt.Errorf("cannot find the working directory of the step: %w", err)
	}
	err = agentfiles.Check(files)
	if err == nil {
		err = agentfiles.CheckReserved(workDir, files, s.reservedDirs)
	}
	if err != nil {
		return fmt.Errorf("the AI Agent wrote files that the step cannot write: %w", err)
	}
	// The root keeps each write in the working directory, also when a symbolic link changes
	// after CheckLinks.
	root, err := os.OpenRoot(s.workDir)
	if err != nil {
		return fmt.Errorf("cannot open the working directory of the step: %w", err)
	}
	defer root.Close()
	if err := agentfiles.CheckLinks(root, files); err != nil {
		return fmt.Errorf("the AI Agent wrote files that the step cannot write: %w", err)
	}
	written, err := writeAgentFiles(root, files)
	if err != nil {
		// A file that a write replaced is lost too, but a part of the files can make a later
		// step act on a set that the AI Agent did not give.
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

// writeAgentFiles writes the files in the root. It returns the names of the files that it wrote,
// also when a write fails.
func writeAgentFiles(root *os.Root, files []*cloud.AgentTurnFile) ([]string, error) {
	written := make([]string, 0, len(files))
	for _, file := range files {
		name := filepath.FromSlash(file.GetName())
		// A later step can run as another user, so the modes are the same as in writeStepFile.
		err := root.MkdirAll(filepath.Dir(name), 0o777)
		var f *os.File
		if err == nil {
			f, err = root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
		}
		if err == nil {
			// The open creates or empties the file, so the cleanup also removes a file whose write
			// fails half-way.
			written = append(written, name)
			_, err = f.WriteString(file.GetContent())
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
		}
		if errors.Is(err, fs.ErrPermission) {
			// With no workingDir the step runs in the default directory of the container image,
			// and the user of the step often cannot write there.
			err = fmt.Errorf("%w. Set workingDir on the step to a directory that the step can write, such as /data", err)
		}
		if err != nil {
			return written, fmt.Errorf("cannot write the file %q of the AI Agent: %w", file.GetName(), err)
		}
	}
	return written, nil
}

func byteCount(n int) string {
	if n == 1 {
		return "1 byte"
	}
	return fmt.Sprintf("%d bytes", n)
}

// removeTurnFiles removes the answer and the data of the turn of an earlier attempt. A retry of
// the step uses the same results directory, and the init process clears only the step outputs.
// Without this, a later step reads the answer or the session of the attempt that failed.
func (s *agentStep) removeTurnFiles() error {
	for _, name := range []string{agentResponseFile, data.StepAgentFile} {
		if err := os.Remove(filepath.Join(s.resultsDir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("cannot remove the %s file of an earlier attempt: %w", name, err)
		}
	}
	return nil
}

// writeInfo writes the file that the init process reads for step.<id>.agent.<key>.
func (s *agentStep) writeInfo(info map[string]string) error {
	content, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("cannot encode the data of the turn: %w", err)
	}
	if err := writeStepFile(filepath.Join(s.resultsDir, data.StepAgentFile), string(content)); err != nil {
		return fmt.Errorf("cannot write the data of the turn: %w", err)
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

// printf prints a line of the step in a SYSTEM block. The arguments can hold text of the model,
// such as the arguments of a tool call or the message of a failed turn, so the line goes through
// logText too.
func (s *agentStep) printf(format string, args ...any) {
	s.startLogBlock(agentLogSystem)
	fmt.Fprint(s.out, logText(fmt.Sprintf(format, args...)))
}

// finalError starts a SYSTEM block for the error that ends the step, because the error comes after
// the last block and can follow text of the model. The text of the error can hold text of the
// model, so it goes through logText. The error keeps its chain, so its stop reason stays.
func (s *agentStep) finalError(err error) error {
	s.startLogBlock(agentLogSystem)
	return &logSafeError{err: err}
}

type logSafeError struct{ err error }

func (e *logSafeError) Error() string { return logText(e.err.Error()) }
func (e *logSafeError) Unwrap() error { return e.err }

// startLogBlock prints the separator of a block when the source changes.
func (s *agentStep) startLogBlock(source string) {
	if s.logSource == source {
		return
	}
	s.logSource = source
	label := "[" + source + "]"
	fmt.Fprintf(s.out, "%s%s\n", label, strings.Repeat("-", agentLogSeparatorWidth-len(label)))
}

// logText makes text safe for the log of the step. The model can read text from an attacker, and
// that text must not start a block that looks like a SYSTEM block. A terminal hides the escape
// sequences and the control bytes, and some of them move the cursor over a line, so logText
// removes them first. A carriage return, a line separator and a paragraph separator become a line
// break, because a viewer of the log can start a new line at each, so their lines get the check
// too. Then each line that starts like a separator, after any space, gets a backslash.
func logText(text string) string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n").Replace(text)
	lines := strings.Split(visibleText(text), "\n")
	for i, line := range lines {
		// A terminal shows a space such as U+00A0 or U+3000 the same as an ASCII space.
		start := strings.ToUpper(strings.TrimLeftFunc(line, unicode.IsSpace))
		if strings.HasPrefix(start, "["+agentLogSystem+"]") || strings.HasPrefix(start, "["+agentLogAgent+"]") {
			lines[i] = "\\" + line
		}
	}
	return strings.Join(lines, "\n")
}

// visibleText removes the escape sequences, the control characters other than a line break and a
// tab, and the format characters, such as a zero width space or a change of text direction.
func visibleText(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		if text[i] == 0x1b {
			i = skipEscapeSequence(text, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		i += size
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// skipEscapeSequence returns the index after the escape sequence at i: a CSI sequence ends with a
// byte from 0x40 to 0x7e, an OSC sequence ends with BEL or ESC \, and another sequence is two bytes.
// A sequence also ends before a line break and does not remove it. Otherwise text with no end of
// the sequence joins the next line to its own, and that line does not get the separator check.
func skipEscapeSequence(text string, i int) int {
	i++
	if i >= len(text) || text[i] == '\n' {
		return i
	}
	switch text[i] {
	case '[':
		for i++; i < len(text) && text[i] != '\n'; i++ {
			if text[i] >= 0x40 && text[i] <= 0x7e {
				return i + 1
			}
		}
		return i
	case ']':
		for i++; i < len(text) && text[i] != '\n'; i++ {
			if text[i] == 0x07 {
				return i + 1
			}
			if text[i] == 0x1b && i+1 < len(text) && text[i+1] == '\\' {
				return i + 2
			}
		}
		return i
	default:
		return i + 1
	}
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
				workDir:         ".",
				reservedDirs:    []string{initconstants.InternalPath, data.GetOutputsDir(), data.GetStepResultsBase()},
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
				toolkitcommon.Fail(step.finalError(err))
			}
		},
	}

	cmd.Flags().BoolVar(&base64Encoded, "base64", false, "spec is base64 encoded")

	return cmd
}
