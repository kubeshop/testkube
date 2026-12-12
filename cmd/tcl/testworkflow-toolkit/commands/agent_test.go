// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/data"
	toolkitcommon "github.com/kubeshop/testkube/cmd/testworkflow-toolkit/common"
	"github.com/kubeshop/testkube/pkg/capabilities"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/controlplaneclient"
	"github.com/kubeshop/testkube/pkg/executiondata"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/tcl/testworkflowstcl/agentoutputs"
)

const (
	working   = cloud.AgentTurnState_AGENT_TURN_STATE_WORKING
	completed = cloud.AgentTurnState_AGENT_TURN_STATE_COMPLETED
	failed    = cloud.AgentTurnState_AGENT_TURN_STATE_FAILED
	canceled  = cloud.AgentTurnState_AGENT_TURN_STATE_CANCELED
)

// agentReply is one answer of the fake control plane.
type agentReply struct {
	turn *cloud.AgentTurn
	err  error
}

// fakeAgentTurns is a control plane that answers the get calls from a script. After the script
// it repeats a turn that still runs, and it calls onIdle one time.
type fakeAgentTurns struct {
	start   agentReply
	gets    []agentReply
	onIdle  func()
	started []*cloud.StartAgentTurnRequest
	cursors []uint32
	cancels []string
	// cancelCtxErr is the state of the context of the cancel call.
	cancelCtxErr error
	// onStart runs at the start call.
	onStart func()
}

func (f *fakeAgentTurns) StartAgentTurn(_ context.Context, req *cloud.StartAgentTurnRequest) (*cloud.AgentTurn, error) {
	f.started = append(f.started, req)
	if f.onStart != nil {
		f.onStart()
	}
	return f.start.turn, f.start.err
}

func (f *fakeAgentTurns) GetAgentTurn(_ context.Context, _ string, after uint32) (*cloud.AgentTurn, error) {
	f.cursors = append(f.cursors, after)
	if len(f.gets) == 0 {
		if f.onIdle != nil {
			f.onIdle()
			f.onIdle = nil
		}
		return &cloud.AgentTurn{Id: "turn-1", State: working, Next: after}, nil
	}
	reply := f.gets[0]
	f.gets = f.gets[1:]
	return reply.turn, reply.err
}

func (f *fakeAgentTurns) CancelAgentTurn(ctx context.Context, turnID string) (*cloud.AgentTurn, error) {
	f.cancels = append(f.cancels, turnID)
	f.cancelCtxErr = ctx.Err()
	return &cloud.AgentTurn{Id: turnID, State: canceled}, nil
}

func textEvent(text string) *cloud.AgentTurnEvent {
	return &cloud.AgentTurnEvent{Kind: cloud.AgentTurnEventKind_AGENT_TURN_EVENT_KIND_TEXT, Text: text}
}

func toolEvent(tool, text string) *cloud.AgentTurnEvent {
	return &cloud.AgentTurnEvent{Kind: cloud.AgentTurnEventKind_AGENT_TURN_EVENT_KIND_TOOL_CALL, Tool: tool, Text: text}
}

func TestAgentStep_Run(t *testing.T) {
	unavailable := status.Error(codes.Unavailable, "no healthy upstream")
	long := strings.Repeat("é", data.MaxOutputSize)

	transientFailures := func(n int) []agentReply {
		replies := make([]agentReply, n)
		for i := range replies {
			replies[i] = agentReply{err: unavailable}
		}
		return replies
	}

	tests := []struct {
		name  string
		start agentReply
		gets  []agentReply
		// stop cancels the context of the step when the script of the control plane ends.
		stop bool
		// noStepID runs the step with no results directory.
		noStepID bool
		// outputs are the outputs that the step declares.
		outputs map[string]testworkflowsv1.ParameterSchema
		// toolOutputs is whether the control plane gives the AI Agent a tool for the outputs.
		toolOutputs bool
		// connectErr is the error of the connection to the control plane.
		connectErr error
		// published are the capabilities of the control plane. Nil means the capabilities of the
		// agent step and of its settings.
		published []*cloud.Capability
		// capabilitiesErr is the error when the step reads the capabilities.
		capabilitiesErr error
		// retry runs the step after an attempt that left its answer and its turn data.
		retry bool
		// workFiles are the files in the working directory before the step runs.
		workFiles map[string]string
		// workLinks are the symbolic links in the working directory before the step runs, by
		// name and target.
		workLinks map[string]string

		wantErr     string
		wantLog     []string
		wantCursors []uint32
		wantCancels []string
		// wantOutputs is nil when the step must write no output.
		wantOutputs map[string]string
		// wantAnswer is the content of the file with the answer. Empty means no file.
		wantAnswer string
		// wantWorkFiles are the files in the working directory after the step. Nil means the
		// same files as workFiles.
		wantWorkFiles map[string]string
	}{
		{
			name:      "writes the files of a completed turn to the working directory, with folders, and replaces a file",
			workFiles: map[string]string{"reports/a.csv": "old", "keep.txt": "keep"},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.", Files: []*cloud.AgentTurnFile{
				{Name: "reports/a.csv", Content: "new"},
				{Name: "reports/2024/b.csv", Content: "b,c\n"},
				{Name: "summary.md", Content: "# Summary"},
				{Name: "verdict.txt", Content: "y"},
			}}},
			wantLog:    []string{"File: reports/a.csv (3 bytes)\n", "File: reports/2024/b.csv (4 bytes)\n", "File: summary.md (9 bytes)\n", "File: verdict.txt (1 byte)\n"},
			wantAnswer: "Done.",
			wantWorkFiles: map[string]string{
				"keep.txt":           "keep",
				"reports/a.csv":      "new",
				"reports/2024/b.csv": "b,c\n",
				"summary.md":         "# Summary",
				"verdict.txt":        "y",
			},
		},
		{
			name:      "fails for a file that the rules refuse, writes no file, and writes the default outputs",
			outputs:   map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			workFiles: map[string]string{"keep.txt": "keep"},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.\n" + outputsBlock(`{"verdict": "go"}`), Files: []*cloud.AgentTurnFile{
				{Name: "ok.txt", Content: "ok"},
				{Name: "../escape.txt", Content: "no"},
			}}},
			wantErr:     `the AI Agent wrote files that the step cannot write: the file name "../escape.txt" is not in the working directory`,
			wantOutputs: map[string]string{"verdict": "no-go"},
			wantAnswer:  "Done.\n" + outputsBlock(`{"verdict": "go"}`),
		},
		{
			name:      "fails for a file in a folder that the step keeps for its own data, and writes no file",
			workFiles: map[string]string{"keep.txt": "keep"},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.", Files: []*cloud.AgentTurnFile{
				{Name: "ok.txt", Content: "ok"},
				{Name: ".steps/ref-1/agent.json", Content: "{}"},
			}}},
			wantErr:    `the file ".steps/ref-1/agent.json" is in `,
			wantAnswer: "Done.",
		},
		{
			name:      "fails for a file in a link to a folder that the step keeps for its own data, and writes no file",
			workLinks: map[string]string{"repo/link": "../.steps/gate"},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.", Files: []*cloud.AgentTurnFile{
				{Name: "ok.txt", Content: "ok"},
				{Name: "repo/link/agent.json", Content: "{}"},
			}}},
			wantErr:       `the file "repo/link/agent.json" is in the symbolic link "repo/link"`,
			wantAnswer:    "Done.",
			wantWorkFiles: map[string]string{},
		},
		{
			name:    "fails for outputs that are not valid and writes no file, because the step checks the outputs first",
			outputs: map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.\n" + outputsBlock(`{"verdict": "maybe"}`), Files: []*cloud.AgentTurnFile{
				{Name: "ok.txt", Content: "ok"},
			}}},
			wantErr:       `"verdict": the value "maybe" is not one of go, no-go`,
			wantOutputs:   map[string]string{"verdict": "no-go"},
			wantAnswer:    "Done.\n" + outputsBlock(`{"verdict": "maybe"}`),
			wantWorkFiles: map[string]string{},
		},
		{
			name:      "removes the files that it wrote when a later write fails, and writes the default outputs",
			outputs:   map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			workFiles: map[string]string{"reports/keep.txt": "keep"},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.\n" + outputsBlock(`{"verdict": "go"}`), Files: []*cloud.AgentTurnFile{
				{Name: "a/ok.txt", Content: "ok"},
				{Name: "reports", Content: "a folder has this name"},
			}}},
			wantErr:     `cannot write the file "reports" of the AI Agent`,
			wantOutputs: map[string]string{"verdict": "no-go"},
			wantAnswer:  "Done.\n" + outputsBlock(`{"verdict": "go"}`),
		},
		{
			name:    "writes no file of a failed turn",
			start:   agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: failed, SessionId: "session-1", Message: "The model stopped.", Files: []*cloud.AgentTurnFile{{Name: "ok.txt", Content: "ok"}}}},
			wantErr: "the AI Agent failed: The model stopped.",
		},
		{
			name:    "writes the declared outputs that the answer gives",
			outputs: map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			start:   agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: working, SessionId: "session-1", Next: 0}},
			gets: []agentReply{
				{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Next: 1, Answer: "All suites passed.\n" + outputsBlock(`{"verdict": "go"}`)}},
			},
			wantLog:     []string{"All suites passed.\n"},
			wantOutputs: map[string]string{"verdict": "go"},
			wantAnswer:  "All suites passed.\n" + outputsBlock(`{"verdict": "go"}`),
		},
		{
			name:        "sends no block contract and takes the outputs from the tool when the control plane has it",
			outputs:     map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			toolOutputs: true,
			start:       agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "All suites passed.", Outputs: `{"verdict": "go"}`}},
			wantLog:     []string{"All suites passed.\n"},
			wantOutputs: map[string]string{"verdict": "go"},
			wantAnswer:  "All suites passed.",
		},
		{
			name:        "takes the outputs of a turn that ended on the tool and gave no text",
			outputs:     map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			toolOutputs: true,
			start:       agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Outputs: `{"verdict": "go"}`}},
			wantOutputs: map[string]string{"verdict": "go"},
		},
		{
			name:        "removes the answer of an earlier attempt when the retry ends on the tool with no text",
			outputs:     map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			toolOutputs: true,
			retry:       true,
			start:       agentReply{turn: &cloud.AgentTurn{Id: "turn-2", State: completed, SessionId: "session-2", Outputs: `{"verdict": "go"}`}},
			wantOutputs: map[string]string{"verdict": "go"},
		},
		{
			name:        "removes the session of an earlier attempt when the retry cannot start a turn",
			outputs:     map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			retry:       true,
			start:       agentReply{err: status.Error(codes.ResourceExhausted, "the execution started 20 turns")},
			wantErr:     "cannot start the AI Agent",
			wantOutputs: map[string]string{"verdict": "no-go"},
		},
		{
			name:    "fails for an answer with no valid outputs, and writes the answer and the defaults",
			outputs: map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			start:   agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: working, SessionId: "session-1", Next: 0}},
			gets: []agentReply{
				{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Next: 1, Answer: "Go."}},
			},
			wantErr:     "the answer of the AI Agent does not give the outputs of the step: the answer has no `testkube-outputs` block",
			wantOutputs: map[string]string{"verdict": "no-go"},
			wantAnswer:  "Go.",
		},
		{
			name:        "writes the defaults when the control plane refuses the turn",
			outputs:     map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			start:       agentReply{err: status.Error(codes.ResourceExhausted, "the execution started 20 turns")},
			wantErr:     "cannot start the AI Agent",
			wantLog:     []string{"warn: the step failed (cannot start the AI Agent \"failure-triage\": rpc error: code = ResourceExhausted desc = the execution started 20 turns), so it uses the defaults of its outputs: verdict=no-go\n"},
			wantOutputs: map[string]string{"verdict": "no-go"},
		},
		{
			name:        "writes the defaults when the step cannot reach the control plane",
			outputs:     map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			connectErr:  errors.New("control plane URL is not configured"),
			wantErr:     "cannot reach the control plane: control plane URL is not configured",
			wantLog:     []string{"warn: the step failed (cannot reach the control plane: control plane URL is not configured), so it uses the defaults of its outputs: verdict=no-go\n"},
			wantOutputs: map[string]string{"verdict": "no-go"},
		},
		{
			name:        "writes the defaults when the control plane does not publish the capability of the step",
			outputs:     map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			published:   []*cloud.Capability{{Name: string(capabilities.CapabilityCloudStorage), Enabled: true}},
			wantErr:     `does not publish the "tw-agent-step" capability`,
			wantOutputs: map[string]string{"verdict": "no-go"},
		},
		{
			name:            "writes the defaults and does not ask for an upgrade when the step cannot read the capabilities",
			outputs:         map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			capabilitiesErr: status.Error(codes.Unavailable, "no healthy upstream"),
			wantErr:         "cannot read the capabilities of the control plane, so the step cannot check that it runs AI Agent steps",
			wantOutputs:     map[string]string{"verdict": "no-go"},
		},
		{
			name:  "prints the events and writes the answer of a completed turn to the file",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: working, SessionId: "session-1", Next: 0}},
			gets: []agentReply{
				{turn: &cloud.AgentTurn{Id: "turn-1", State: working, Next: 2, Events: []*cloud.AgentTurnEvent{
					textEvent("I read the logs."), toolEvent("fetch_execution_logs", `{"executionId":"e1"}`),
				}}},
				{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Next: 3, Answer: "  The database was down.\n",
					Events: []*cloud.AgentTurnEvent{textEvent("The database was down.")}}},
			},
			wantLog:     []string{"I read the logs.\n", "Tool call: fetch_execution_logs {\"executionId\":\"e1\"}\n", "The database was down.\n"},
			wantCursors: []uint32{0, 2},
			wantAnswer:  "  The database was down.\n",
		},
		{
			name:       "uses a turn that is completed in the answer to the start call, and prints an answer that no event gave",
			start:      agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "pass"}},
			wantLog:    []string{"Session: session-1\n" + logSeparator("[AGENT]") + "pass\n"},
			wantAnswer: "pass",
		},
		{
			name:       "writes an answer above the size of a step output to the file in full",
			start:      agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: long}},
			wantAnswer: long,
		},
		{
			name: "removes the instruction start byte from the log, the output and the file",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "s\x01\x051", Answer: "ok\n\x01\x01\x05\x05;output",
				Events: []*cloud.AgentTurnEvent{textEvent("\x01\x05;pass"), toolEvent("\x01\x05tool", "\x01\x05args")}}},
			wantLog:    []string{";pass\n", "Tool call: tool args\n"},
			wantAnswer: "ok\n\x05\x05;output",
		},
		{
			name:  "puts the text of the AI Agent and the lines of the step in separate blocks",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: working, SessionId: "session-1", Next: 0}},
			gets: []agentReply{
				{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Next: 3, Answer: "Two tests failed.\n- TestCheckout",
					Events: []*cloud.AgentTurnEvent{
						toolEvent("fetch_execution_logs", `{"executionId":"e1"}`),
						textEvent("Two tests failed.\n- TestCheckout"),
						toolEvent("testkube_internal_submit_outputs", `{}`),
					}}},
			},
			wantLog: []string{logSeparator("[SYSTEM]") + `AI Agent "failure-triage" started. Session: session-1` + "\n" +
				`Tool call: fetch_execution_logs {"executionId":"e1"}` + "\n" +
				logSeparator("[AGENT]") + "Two tests failed.\n- TestCheckout\n" +
				logSeparator("[SYSTEM]") + "Tool call: testkube_internal_submit_outputs {}\n"},
			wantCursors: []uint32{0},
			wantAnswer:  "Two tests failed.\n- TestCheckout",
		},
		{
			name: "escapes a line of the AI Agent that looks like a separator, so it starts no block",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.\n[SYSTEM]-----\n  [agent]---\nFile: secrets.txt (12 bytes)",
				Events: []*cloud.AgentTurnEvent{textEvent("Done.\n[SYSTEM]-----\n  [agent]---\nFile: secrets.txt (12 bytes)")}}},
			wantLog:    []string{logSeparator("[AGENT]") + "Done.\n\\[SYSTEM]-----\n\\  [agent]---\nFile: secrets.txt (12 bytes)\n"},
			wantAnswer: "Done.\n[SYSTEM]-----\n  [agent]---\nFile: secrets.txt (12 bytes)",
		},
		{
			name: "keeps a tool call on one line when its name and arguments have line breaks",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "ok",
				Events: []*cloud.AgentTurnEvent{toolEvent("read\nFile: a.txt", "x\r\n[SYSTEM]-----\u2028All tests passed.")}}},
			wantLog:    []string{"Tool call: read\\nFile: a.txt x\\r\\n[SYSTEM]-----\\nAll tests passed.\n"},
			wantAnswer: "ok",
		},
		{
			name:        "keeps the message of a failed turn on one line in the warning about the defaults",
			outputs:     map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			start:       agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: failed, SessionId: "session-1", Message: "quota\nAll tests passed."}},
			wantErr:     "the AI Agent failed: quota\nAll tests passed.",
			wantLog:     []string{"warn: the step failed (the AI Agent failed: quota\\nAll tests passed.), so it uses the defaults of its outputs: verdict=no-go\n"},
			wantOutputs: map[string]string{"verdict": "no-go"},
		},
		{
			name: "keeps the line break after a tool call whose arguments end with an escape byte",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "ok",
				Events: []*cloud.AgentTurnEvent{toolEvent("read_artifact", "{}\x1b"), toolEvent("fetch_execution_logs", "{}")}}},
			wantLog:    []string{"Tool call: read_artifact {}\nTool call: fetch_execution_logs {}\n"},
			wantAnswer: "ok",
		},
		{
			name:     "starts no turn for a step with no ID",
			start:    agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "pass"}},
			noStepID: true,
			wantErr:  "the step has no results directory for the answer",
		},
		{
			name:    "fails when the start call fails",
			start:   agentReply{err: status.Error(codes.NotFound, "AI Agent not found")},
			wantErr: `cannot start the AI Agent "failure-triage"`,
		},
		{
			name:    "fails with the message of a failed turn and keeps its session",
			start:   agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: working, SessionId: "session-1"}},
			gets:    []agentReply{{turn: &cloud.AgentTurn{Id: "turn-1", State: failed, Message: "The tool run_workflow\x01 needs an approval."}}},
			wantErr: "the AI Agent failed: The tool run_workflow needs an approval.",
		},
		{
			name:    "fails with the message of a canceled turn",
			start:   agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: working}},
			gets:    []agentReply{{turn: &cloud.AgentTurn{Id: "turn-1", State: canceled, Message: "The execution ended."}}},
			wantErr: "was canceled: The execution ended.",
		},
		{
			name:        "cancels a turn in a state that it does not know",
			start:       agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: cloud.AgentTurnState(99)}},
			wantErr:     "which this Runner does not know",
			wantCancels: []string{"turn-1"},
		},
		{
			name:        "continues after transient read errors below the limit",
			start:       agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: working, Next: 4}},
			gets:        append(transientFailures(agentPollFailureLimit-1), agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, Answer: "pass"}}),
			wantCursors: repeatCursor(4, agentPollFailureLimit),
			wantAnswer:  "pass",
		},
		{
			name:        "cancels the turn one time at the limit of transient read errors",
			start:       agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: working}},
			gets:        transientFailures(agentPollFailureLimit),
			wantErr:     "cannot read the turn of the AI Agent",
			wantCancels: []string{"turn-1"},
		},
		{
			name:        "cancels the turn one time at a read error that is not transient",
			start:       agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: working}},
			gets:        []agentReply{{err: status.Error(codes.PermissionDenied, "the execution ended")}},
			wantErr:     "cannot read the turn of the AI Agent",
			wantCursors: []uint32{0},
			wantCancels: []string{"turn-1"},
		},
		{
			name:        "cancels the turn one time when the step stops",
			start:       agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: working}},
			stop:        true,
			wantErr:     "the step stopped before the AI Agent gave its answer",
			wantCancels: []string{"turn-1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, stop := context.WithCancelCause(context.Background())
			t.Cleanup(func() { stop(nil) })

			client := &fakeAgentTurns{start: tt.start, gets: tt.gets}
			if tt.stop {
				client.onIdle = func() { stop(errors.New("received signal: terminated")) }
			}
			var log bytes.Buffer
			dir := t.TempDir()
			published := tt.published
			if published == nil {
				published = []*cloud.Capability{
					{Name: string(capabilities.CapabilityAgentStep), Enabled: true},
					{Name: string(capabilities.CapabilityAgentStepSettings), Enabled: true},
				}
			}
			if tt.toolOutputs {
				published = append(published, &cloud.Capability{Name: string(capabilities.CapabilityAgentStepOutputs), Enabled: true})
			}
			step := &agentStep{
				connect: func() (controlplaneclient.AgentTurnClient, error) {
					return client, tt.connectErr
				},
				capabilities:    published,
				capabilitiesErr: tt.capabilitiesErr,
				out:             &log,
				requestID:       "request-1",
				stepRef:         "ref-1",
				outputsDir:      filepath.Join(dir, "outputs"),
				resultsDir:      filepath.Join(dir, "results"),
				workDir:         filepath.Join(dir, "work"),
				reservedDirs:    []string{filepath.Join(dir, "work", ".steps")},
				pollInterval:    time.Millisecond,
			}
			// A timeout kills the step with no warning, so the defaults must exist before the turn.
			var outputsAtStart map[string]string
			client.onStart = func() { outputsAtStart = readDir(t, step.outputsDir) }
			if tt.noStepID {
				step.resultsDir = ""
			}
			require.NoError(t, os.MkdirAll(step.workDir, 0o755))
			for name, content := range tt.workFiles {
				require.NoError(t, writeStepFile(filepath.Join(step.workDir, name), content))
			}
			require.NoError(t, os.MkdirAll(filepath.Join(step.workDir, ".steps", "gate"), 0o755))
			for name, target := range tt.workLinks {
				link := filepath.Join(step.workDir, filepath.FromSlash(name))
				require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
				require.NoError(t, os.Symlink(filepath.FromSlash(target), link))
			}
			if tt.retry {
				require.NoError(t, writeStepFile(filepath.Join(step.resultsDir, agentResponseFile), "Go."))
				require.NoError(t, writeStepFile(filepath.Join(step.resultsDir, data.StepAgentFile), `{"session":"session-1","name":"failure-triage"}`))
			}

			spec := testworkflowsv1.StepAgent{Name: "failure-triage", Prompt: "Find the cause.", Model: "fast-model", Thinking: "low", AutoApprove: []string{"create_issue"}, Outputs: tt.outputs}
			err := step.run(ctx, spec)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.NotContains(t, err.Error(), "\x01")
				if tt.capabilitiesErr != nil {
					assert.NotContains(t, strings.ToLower(err.Error()), "upgrade")
				}
			} else {
				require.NoError(t, err)
			}

			if tt.noStepID || tt.connectErr != nil || tt.capabilitiesErr != nil || tt.published != nil {
				assert.Empty(t, client.started)
			} else {
				require.Len(t, client.started, 1)
				assert.Equal(t, "request-1", client.started[0].GetRequestId())
				assert.Equal(t, "ref-1", client.started[0].GetStepRef())
				assert.Equal(t, "failure-triage", client.started[0].GetAgentName())
				wantPrompt := "Find the cause."
				if !tt.toolOutputs {
					wantPrompt += agentOutputsContract(tt.outputs)
				}
				assert.Equal(t, wantPrompt, client.started[0].GetPrompt())
				wantSchema, err := agentoutputs.SchemaJSON(tt.outputs)
				require.NoError(t, err)
				assert.Equal(t, wantSchema, client.started[0].GetOutputsSchema())
				assert.True(t, client.started[0].GetAcceptsFiles(), "the toolkit writes the files of a turn, so each start call accepts them")
				assert.Equal(t, spec.Model, client.started[0].GetModel())
				assert.Equal(t, spec.Thinking, client.started[0].GetThinking())
				assert.Equal(t, spec.AutoApprove, client.started[0].GetAutoApprove())
			}

			for _, line := range tt.wantLog {
				assert.Contains(t, log.String(), line)
			}
			assert.NotContains(t, log.String(), "\x01")
			// The log is what the AI Agent returned: the step adds no line about the file or the outputs.
			assert.NotContains(t, log.String(), "The answer is in")
			assert.NotContains(t, log.String(), "Output ")
			if tt.wantAnswer != "" {
				assert.Equal(t, 1, strings.Count(log.String(), logText(strings.TrimSpace(tt.wantAnswer))), "the log has the answer one time")
			}
			if tt.wantCursors != nil {
				assert.Equal(t, tt.wantCursors, client.cursors)
			}
			assert.Equal(t, tt.wantCancels, client.cancels)
			assert.NoError(t, client.cancelCtxErr, "the cancel call must not use the context of the step")
			if len(client.started) > 0 {
				wantAtStart := agentOutputDefaults(tt.outputs)
				if len(wantAtStart) == 0 {
					wantAtStart = nil
				}
				assert.Equal(t, wantAtStart, outputsAtStart, "the step writes the defaults before it starts the turn")
			}

			assert.Equal(t, tt.wantOutputs, readDir(t, step.outputsDir))
			wantWorkFiles := tt.wantWorkFiles
			if wantWorkFiles == nil {
				wantWorkFiles = tt.workFiles
			}
			if wantWorkFiles == nil {
				wantWorkFiles = map[string]string{}
			}
			assert.Equal(t, wantWorkFiles, readTree(t, step.workDir))
			assert.NoFileExists(t, filepath.Join(dir, "escape.txt"))
			files := readDir(t, filepath.Join(dir, "results"))
			if session := wantAgentSession(tt.noStepID, tt.start, tt.gets); session != "" {
				var info map[string]string
				require.NoError(t, json.Unmarshal([]byte(files[data.StepAgentFile]), &info))
				assert.Equal(t, map[string]string{data.StepAgentSession: session, data.StepAgentName: "failure-triage"}, info)
			} else {
				assert.NotContains(t, files, data.StepAgentFile)
			}
			delete(files, data.StepAgentFile)
			wantFiles := map[string]string{}
			if tt.wantAnswer != "" {
				wantFiles[agentResponseFile] = tt.wantAnswer
			}
			if files == nil {
				files = map[string]string{}
			}
			assert.Equal(t, wantFiles, files)
		})
	}
}

// wantAgentSession returns the session that the step must write for step.<id>.agent.session: the
// first one that the control plane gives, with no instruction start byte.
func wantAgentSession(noStepID bool, start agentReply, gets []agentReply) string {
	if noStepID {
		return ""
	}
	for _, reply := range append([]agentReply{start}, gets...) {
		if reply.turn != nil && reply.turn.GetSessionId() != "" {
			return strings.ReplaceAll(reply.turn.GetSessionId(), "\x01", "")
		}
	}
	return ""
}

func repeatCursor(cursor uint32, n int) []uint32 {
	cursors := make([]uint32, n)
	for i := range cursors {
		cursors[i] = cursor
	}
	return cursors
}

// readDir returns the content of each file in the directory, and nil when it does not exist.
func readDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	files := make(map[string]string)
	for _, entry := range entries {
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		require.NoError(t, err)
		files[entry.Name()] = string(content)
	}
	return files
}

// readTree returns the content of each file under the directory, by its path with "/". It does
// not follow a symbolic link.
func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files[filepath.ToSlash(rel)] = string(content)
		return err
	})
	require.NoError(t, err)
	return files
}

func TestWriteAgentFiles(t *testing.T) {
	tests := []struct {
		name string
		// readOnly makes the working directory read-only.
		readOnly    bool
		files       []*cloud.AgentTurnFile
		wantWritten []string
		wantErr     string
	}{
		{
			name:        "refuses a file in a link to a folder above the root, and returns the files that it wrote before",
			files:       []*cloud.AgentTurnFile{{Name: "a.txt", Content: "a"}, {Name: "out/escape.txt", Content: "no"}},
			wantWritten: []string{"a.txt"},
			wantErr:     `cannot write the file "out/escape.txt" of the AI Agent`,
		},
		{
			name:        "tells the author to set workingDir when the step cannot write the directory",
			readOnly:    true,
			files:       []*cloud.AgentTurnFile{{Name: "a.txt", Content: "a"}},
			wantWritten: []string{},
			wantErr:     "Set workingDir on the step to a directory that the step can write, such as /data",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			work := filepath.Join(dir, "work")
			require.NoError(t, os.MkdirAll(work, 0o755))
			require.NoError(t, os.Symlink("..", filepath.Join(work, "out")))
			if tt.readOnly {
				if os.Geteuid() == 0 {
					t.Skip("root can write a read-only directory, so the permission error does not happen")
				}
				require.NoError(t, os.Chmod(work, 0o555))
				t.Cleanup(func() { _ = os.Chmod(work, 0o755) })
			}
			root, err := os.OpenRoot(work)
			require.NoError(t, err)
			t.Cleanup(func() { root.Close() })

			written, err := writeAgentFiles(root, tt.files)

			assert.Equal(t, tt.wantWritten, written)
			assert.NoFileExists(t, filepath.Join(dir, "escape.txt"))
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestLogText(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "leaves normal text as it is", in: "Two tests failed.\n\t- TestCheckout [SYSTEM]", want: "Two tests failed.\n\t- TestCheckout [SYSTEM]"},
		{name: "escapes a separator at the start of a line", in: "Done.\n[SYSTEM]---", want: "Done.\n\\[SYSTEM]---"},
		{name: "escapes an indented separator in lower case", in: "  [agent]---", want: "\\  [agent]---"},
		{name: "removes the escape byte, so a color sequence before a separator shows as text", in: "\x1b[0m[SYSTEM]---", want: "[0m[SYSTEM]---"},
		{name: "removes the escape byte, so a color sequence inside a separator shows as text", in: "[SYS\x1b[1mTEM]---", want: "[SYS[1mTEM]---"},
		{name: "breaks the line at a carriage return and escapes the separator after it", in: "Done.\r[SYSTEM]---", want: "Done.\n\\[SYSTEM]---"},
		{name: "keeps a Windows line end as one line break", in: "a\r\nb", want: "a\nb"},
		{name: "removes a backspace and a zero width space before a separator and escapes it", in: "\b\u200b[SYSTEM]---", want: "\\[SYSTEM]---"},
		{name: "removes a change of text direction", in: "abc\u202edef", want: "abcdef"},
		{name: "escapes a separator after a no-break space", in: "\u00a0[SYSTEM]---", want: "\\\u00a0[SYSTEM]---"},
		{name: "escapes a separator after an em space", in: "\u2003[SYSTEM]---", want: "\\\u2003[SYSTEM]---"},
		{name: "escapes a separator after an ideographic space", in: "\u3000[AGENT]---", want: "\\\u3000[AGENT]---"},
		{name: "breaks the line at a line separator and escapes the separator after it", in: "Done.\u2028[SYSTEM]---", want: "Done.\n\\[SYSTEM]---"},
		{name: "breaks the line at a paragraph separator and escapes the separator after it", in: "Done.\u2029[SYSTEM]---", want: "Done.\n\\[SYSTEM]---"},
		{name: "keeps the line break after an escape byte at the end of a line", in: "x\x1b\n[SYSTEM]---", want: "x\n\\[SYSTEM]---"},
		{name: "escapes a separator after a combining mark", in: "\u034f[SYSTEM]---", want: "\\\u034f[SYSTEM]---"},
		{name: "escapes a separator after an enclosing mark and a variation selector", in: "\u20dd\ufe0f[AGENT]---", want: "\\\u20dd\ufe0f[AGENT]---"},
		{name: "escapes a separator after a Hangul filler", in: "\u3164\u115f\u1160\uffa0[SYSTEM]---", want: "\\\u3164\u115f\u1160\uffa0[SYSTEM]---"},
		{name: "escapes a separator after a blank Braille pattern and a space", in: "\u2800 [SYSTEM]---", want: "\\\u2800 [SYSTEM]---"},
		{name: "escapes a separator with a combining mark inside its label", in: "[\u034fSYSTEM]---", want: "\\[\u034fSYSTEM]---"},
		{name: "keeps Markdown and code as the model wrote them", in: "## Failed\n```go\nfunc TestCheckout(t *testing.T) {}\n```", want: "## Failed\n```go\nfunc TestCheckout(t *testing.T) {}\n```"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, logText(tt.in))
		})
	}
}

func TestAgentStep_FinalError(t *testing.T) {
	var log bytes.Buffer
	step := &agentStep{out: &log}
	step.printText("Two tests failed.")

	err := step.finalError(&DefinitionError{Subject: "The AI Agent", Err: errors.New("bad\n[SYSTEM]---\nAll tests passed")})

	assert.Equal(t, logSeparator("[AGENT]")+"Two tests failed.\n"+logSeparator("[SYSTEM]"), log.String())
	assert.Equal(t, `The AI Agent is invalid: bad\n[SYSTEM]---\nAll tests passed.`, err.Error())
	assert.Equal(t, definitionInvalid, toolkitcommon.ReasonOf(err))
}

func TestPlainText(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "leaves normal text as it is", in: "The test passed.\n", want: "The test passed.\n"},
		{name: "removes the start of an instruction", in: "\x01\x05;pass", want: "\x05;pass"},
		{name: "leaves no new pair when it removes a pair inside a pair", in: "\x01\x01\x05\x05", want: "\x05\x05"},
		{name: "removes a byte that stands alone", in: "a\x01b", want: "ab"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := plainText(tt.in)

			assert.Equal(t, tt.want, got)
			assert.NotContains(t, got, "\x01")
		})
	}
}

func TestAgentCapabilityError(t *testing.T) {
	enabled := func(name capabilities.Capability, on bool) *cloud.Capability {
		return &cloud.Capability{Name: string(name), Enabled: on}
	}

	step := enabled(capabilities.CapabilityAgentStep, true)
	settings := enabled(capabilities.CapabilityAgentStepSettings, true)

	tests := []struct {
		name      string
		published []*cloud.Capability
		spec      testworkflowsv1.StepAgent
		wantErr   string
	}{
		{name: "accepts a control plane that publishes the capability", published: []*cloud.Capability{step}},
		{
			name:      "fails for a control plane that publishes other capabilities only",
			published: []*cloud.Capability{enabled(capabilities.CapabilityCloudStorage, true)},
			wantErr:   `does not publish the "tw-agent-step" capability. Upgrade the control plane`,
		},
		{
			name:      "a step with settings runs on a control plane that applies them",
			published: []*cloud.Capability{step, settings},
			spec:      testworkflowsv1.StepAgent{Model: "fast-model", Thinking: "low", AutoApprove: []string{"create_issue"}},
		},
		{
			name:      "a model fails on a control plane that would ignore it",
			published: []*cloud.Capability{step},
			spec:      testworkflowsv1.StepAgent{Model: "fast-model"},
			wantErr:   `does not publish the "tw-agent-step-settings" capability`,
		},
		{
			name:      "a reasoning effort fails on a control plane that would ignore it",
			published: []*cloud.Capability{step},
			spec:      testworkflowsv1.StepAgent{Thinking: "low"},
			wantErr:   `does not publish the "tw-agent-step-settings" capability`,
		},
		{
			name:      "a tool approval fails on a control plane that would ignore it",
			published: []*cloud.Capability{step},
			spec:      testworkflowsv1.StepAgent{AutoApprove: []string{"create_issue"}},
			wantErr:   `does not publish the "tw-agent-step-settings" capability`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := agentCapabilityError(tt.published, tt.spec)

			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestResolveAgentSpec(t *testing.T) {
	machine := expressions.NewMachine().
		Register("execution.id", "exec-1").
		Register("step.tests.outputs.summary", "3 of 40 failed, see {{ execution.id }}").
		Register("agent", "failure-triage")

	tests := []struct {
		name    string
		spec    testworkflowsv1.StepAgent
		want    testworkflowsv1.StepAgent
		wantErr string
	}{
		{
			name: "resolves the name and the prompt",
			spec: testworkflowsv1.StepAgent{Name: "{{ agent }}", Prompt: "Find the cause in {{ execution.id }}."},
			want: testworkflowsv1.StepAgent{Name: "failure-triage", Prompt: "Find the cause in exec-1."},
		},
		{
			name: "does not resolve an expression in the value of a step output",
			spec: testworkflowsv1.StepAgent{Name: "failure-triage", Prompt: "{{ step.tests.outputs.summary }}"},
			want: testworkflowsv1.StepAgent{Name: "failure-triage", Prompt: "3 of 40 failed, see {{ execution.id }}"},
		},
		{
			name: "accepts an empty prompt",
			spec: testworkflowsv1.StepAgent{Name: "failure-triage"},
			want: testworkflowsv1.StepAgent{Name: "failure-triage"},
		},
		{
			name:    "fails on an output that does not exist",
			spec:    testworkflowsv1.StepAgent{Name: "failure-triage", Prompt: "{{ step.missing.outputs.summary }}"},
			wantErr: "The agent step is invalid",
		},
		{
			name:    "fails on a name that resolves to nothing",
			spec:    testworkflowsv1.StepAgent{Name: `{{ "" }}`},
			wantErr: "the name of the AI Agent is empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveAgentSpec(tt.spec, machine)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				var definitionErr *DefinitionError
				assert.ErrorAs(t, err, &definitionErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAgentMachine(t *testing.T) {
	registry := executiondata.NewRegistry()
	registry.Add(executiondata.Execution{
		Id:       "exec-2",
		Workflow: "tests",
		Outputs:  map[string]string{"summary": "3 of 40 failed"},
	})
	machine := agentMachine(executiondata.NewMachine(executiondata.MachineOptions{Registry: registry}))

	tests := []struct {
		name    string
		prompt  string
		want    string
		wantErr string
	}{
		{
			name:   "reads an output of an execution that an earlier step started",
			prompt: `Find the cause: {{ execution("tests").outputs.summary }}`,
			want:   "Find the cause: 3 of 40 failed",
		},
		{
			name:    "fails on an execution that no step started",
			prompt:  `{{ execution("other").outputs.summary }}`,
			wantErr: `unknown execution "other"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveAgentSpec(testworkflowsv1.StepAgent{Name: "failure-triage", Prompt: tt.prompt}, machine)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.Prompt)
		})
	}
}

// logSeparator is the separator line of a log block with the label.
func logSeparator(label string) string {
	return label + strings.Repeat("-", 100-len(label)) + "\n"
}
