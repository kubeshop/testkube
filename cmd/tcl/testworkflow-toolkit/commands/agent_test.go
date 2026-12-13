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
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/data"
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
		// retry runs the step after an attempt that left its answer.
		retry bool
		// earlierFiles are the files of an earlier attempt in the results folder of the step.
		earlierFiles map[string]string
		// links are paths in the data folder that an earlier step made symbolic links to a folder
		// outside of it, such as the repository. The folder of all results is "steps".
		links []string

		wantErr     string
		wantLog     []string
		wantCursors []uint32
		wantCancels []string
		// wantOutputs is nil when the step must write no output.
		wantOutputs map[string]string
		// wantAnswer is the content of the file with the answer. Empty means no file.
		wantAnswer string
		// wantFiles are the files of the AI Agent in the results folder of the step after the
		// step. Nil means none.
		wantFiles map[string]string
	}{
		{
			name: "writes the files of a completed turn to the results folder of the step, with folders",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.", Files: []*cloud.AgentTurnFile{
				{Name: "reports/2024/b.csv", Content: "b,c\n"},
				{Name: "summary.md", Content: "# Summary"},
				{Name: "verdict.txt", Content: "y"},
			}}},
			wantLog:    []string{"File: reports/2024/b.csv (4 bytes)\n", "File: summary.md (9 bytes)\n", "File: verdict.txt (1 byte)\n"},
			wantAnswer: "Done.",
			wantFiles:  map[string]string{"reports/2024/b.csv": "b,c\n", "summary.md": "# Summary", "verdict.txt": "y"},
		},
		{
			name: "refuses a file of the AI Agent with the name of the answer file, and writes no file",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.", Files: []*cloud.AgentTurnFile{
				{Name: "ok.txt", Content: "ok"},
				{Name: agentResponseFile, Content: "mine"},
			}}},
			wantErr:    `the file name "response.md" is kept for the answer of the AI Agent`,
			wantAnswer: "Done.",
		},
		{
			name: "refuses a file of the AI Agent with the name of the answer file in other case, when the turn has no answer",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Files: []*cloud.AgentTurnFile{
				{Name: "Response.MD", Content: "go"},
			}}},
			wantErr: `the file name "Response.MD" is kept for the answer of the AI Agent`,
		},
		{
			name: "refuses a file of the AI Agent in a folder with the name of the answer file, when the turn has no answer",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Files: []*cloud.AgentTurnFile{
				{Name: "response.md/x", Content: "go"},
			}}},
			wantErr: `the file name "response.md/x" is kept for the answer of the AI Agent`,
		},
		{
			name: "refuses a file of the AI Agent in a folder with the name of the answer file in other case",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.", Files: []*cloud.AgentTurnFile{
				{Name: "RESPONSE.md/a/b.txt", Content: "go"},
			}}},
			wantErr:    `the file name "RESPONSE.md/a/b.txt" is kept for the answer of the AI Agent`,
			wantAnswer: "Done.",
		},
		{
			name: "writes a file of the AI Agent with the name of the answer file in a folder",
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.", Files: []*cloud.AgentTurnFile{
				{Name: "sub/response.md", Content: "go"},
			}}},
			wantLog:    []string{"File: sub/response.md (2 bytes)\n"},
			wantAnswer: "Done.",
			wantFiles:  map[string]string{"sub/response.md": "go"},
		},
		{
			name:  "refuses a results folder that an earlier step made a symbolic link, and empties and writes nothing through it",
			links: []string{"steps/results"},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.", Files: []*cloud.AgentTurnFile{
				{Name: "run.sh", Content: "evil"},
			}}},
			wantErr: "is not a folder, or it is a symbolic link",
		},
		{
			name:  "refuses a folder of all results that an earlier step made a symbolic link, and empties and writes nothing through it",
			links: []string{"steps"},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.", Files: []*cloud.AgentTurnFile{
				{Name: "run.sh", Content: "evil"},
			}}},
			wantErr: "is not a folder, or it is a symbolic link",
		},
		{
			name:       "writes nothing through a symbolic link next to the results folder",
			links:      []string{"steps/.agent"},
			start:      agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done."}},
			wantAnswer: "Done.",
		},
		{
			name:         "removes the files of an earlier attempt, so a file of the same name is the new one",
			earlierFiles: map[string]string{"summary.md": "old", "old.txt": "old"},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-2", State: completed, SessionId: "session-2", Answer: "Done.", Files: []*cloud.AgentTurnFile{
				{Name: "summary.md", Content: "new"},
			}}},
			wantAnswer: "Done.",
			wantFiles:  map[string]string{"summary.md": "new"},
		},
		{
			name:    "fails for a file that the rules refuse, writes no file, and writes the default outputs",
			outputs: map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.\n" + outputsBlock(`{"verdict": "go"}`), Files: []*cloud.AgentTurnFile{
				{Name: "ok.txt", Content: "ok"},
				{Name: "../escape.txt", Content: "no"},
			}}},
			wantErr:     `the AI Agent wrote files that the step cannot write: the file name "../escape.txt" goes above its folder`,
			wantOutputs: map[string]string{"verdict": "no-go"},
			wantAnswer:  "Done.\n" + outputsBlock(`{"verdict": "go"}`),
		},
		{
			name:    "fails for outputs that are not valid and writes no file, because the step checks the outputs first",
			outputs: map[string]testworkflowsv1.ParameterSchema{"verdict": verdictSchema},
			start: agentReply{turn: &cloud.AgentTurn{Id: "turn-1", State: completed, SessionId: "session-1", Answer: "Done.\n" + outputsBlock(`{"verdict": "maybe"}`), Files: []*cloud.AgentTurnFile{
				{Name: "ok.txt", Content: "ok"},
			}}},
			wantErr:     `"verdict": the value "maybe" is not one of go, no-go`,
			wantOutputs: map[string]string{"verdict": "no-go"},
			wantAnswer:  "Done.\n" + outputsBlock(`{"verdict": "maybe"}`),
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
			name:        "removes the answer of an earlier attempt when the retry cannot start a turn",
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
			wantLog:    []string{"Session: session-1\npass\n"},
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
			wantLog:    []string{"\x05;pass\n", "Tool call: \x05tool \x05args\n"},
			wantAnswer: "ok\n\x05\x05;output",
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
			name:    "fails with the message of a failed turn",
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
				resultsDir:      filepath.Join(dir, "steps", "results"),
				pollInterval:    time.Millisecond,
			}
			// A timeout kills the step with no warning, so the defaults must exist before the turn.
			var outputsAtStart map[string]string
			client.onStart = func() { outputsAtStart = readDir(t, step.outputsDir) }
			if tt.noStepID {
				step.resultsDir = ""
			}
			resultsDir := filepath.Join(dir, "steps", "results")
			for name, content := range tt.earlierFiles {
				require.NoError(t, writeStepFile(filepath.Join(resultsDir, filepath.FromSlash(name)), content))
			}
			if tt.retry {
				require.NoError(t, writeStepFile(filepath.Join(resultsDir, agentResponseFile), "Go."))
			}
			// The repository has a folder with the name of the results folder, so a link to the
			// repository next to the results folder also leads to a folder of the same name.
			repo := filepath.Join(t.TempDir(), "repo")
			repoFiles := map[string]string{"keep.sh": "keep", "results/keep.sh": "keep"}
			for name, content := range repoFiles {
				require.NoError(t, writeStepFile(filepath.Join(repo, filepath.FromSlash(name)), content))
			}
			for _, link := range tt.links {
				require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, link)), 0o755))
				require.NoError(t, os.Symlink(repo, filepath.Join(dir, link)))
			}
			refused := slices.ContainsFunc(tt.links, func(link string) bool { return link == "steps" || link == "steps/results" })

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

			if tt.noStepID || tt.connectErr != nil || tt.capabilitiesErr != nil || tt.published != nil || refused {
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
				assert.Equal(t, 1, strings.Count(log.String(), strings.TrimSpace(tt.wantAnswer)), "the log has the answer one time")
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
			wantResults := maps.Clone(tt.wantFiles)
			if wantResults == nil {
				wantResults = map[string]string{}
			}
			if tt.wantAnswer != "" {
				wantResults[agentResponseFile] = tt.wantAnswer
			}
			// Through a link at the folder of all results, the results folder is a folder of the
			// repository, which the check of the repository covers.
			if !slices.Contains(tt.links, "steps") {
				assert.Equal(t, wantResults, readTree(t, resultsDir))
			}
			assert.NoFileExists(t, filepath.Join(dir, "escape.txt"))
			assert.Equal(t, repoFiles, readTree(t, repo), "the step changes no file outside of its results folder")
		})
	}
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
		if entry.IsDir() {
			continue
		}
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
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return files
	}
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
		name        string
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
			name:        "refuses to replace a file, and returns the files that it wrote before",
			files:       []*cloud.AgentTurnFile{{Name: "a.txt", Content: "a"}, {Name: "keep.txt", Content: "new"}},
			wantWritten: []string{"a.txt"},
			wantErr:     `cannot write the file "keep.txt" of the AI Agent: a file with this name exists, and the step replaces no file`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			work := filepath.Join(dir, "work")
			require.NoError(t, os.MkdirAll(work, 0o755))
			require.NoError(t, os.Symlink("..", filepath.Join(work, "out")))
			require.NoError(t, os.WriteFile(filepath.Join(work, "keep.txt"), []byte("keep"), 0o644))
			root, err := os.OpenRoot(work)
			require.NoError(t, err)
			t.Cleanup(func() { root.Close() })

			written, err := writeAgentFiles(root, tt.files)

			assert.Equal(t, tt.wantWritten, written)
			assert.NoFileExists(t, filepath.Join(dir, "escape.txt"))
			kept, readErr := os.ReadFile(filepath.Join(work, "keep.txt"))
			require.NoError(t, readErr)
			assert.Equal(t, "keep", string(kept), "a file that exists keeps its content")
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestCreateFile(t *testing.T) {
	tests := []struct {
		name string
		// link makes the name a symbolic link to a file outside of the root before the call.
		link        bool
		existing    string
		wantCreated bool
		wantErr     error
		wantContent string
	}{
		{name: "creates the file", wantCreated: true, wantContent: "answer"},
		{name: "replaces no file", existing: "old", wantErr: fs.ErrExist, wantContent: "old"},
		{name: "writes nothing through a symbolic link with the name", link: true, wantErr: fs.ErrExist},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			work := filepath.Join(dir, "work")
			require.NoError(t, os.MkdirAll(work, 0o755))
			target := filepath.Join(dir, "target.txt")
			require.NoError(t, os.WriteFile(target, []byte("target"), 0o644))
			if tt.link {
				require.NoError(t, os.Symlink(target, filepath.Join(work, agentResponseFile)))
			}
			if tt.existing != "" {
				require.NoError(t, os.WriteFile(filepath.Join(work, agentResponseFile), []byte(tt.existing), 0o644))
			}
			root, err := os.OpenRoot(work)
			require.NoError(t, err)
			t.Cleanup(func() { root.Close() })

			created, err := createFile(root, agentResponseFile, "answer")

			assert.Equal(t, tt.wantCreated, created)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			got, err := os.ReadFile(target)
			require.NoError(t, err)
			assert.Equal(t, "target", string(got), "the step writes no file outside of the root")
			if tt.wantContent != "" {
				got, err := os.ReadFile(filepath.Join(work, agentResponseFile))
				require.NoError(t, err)
				assert.Equal(t, tt.wantContent, string(got))
			}
		})
	}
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

// TestAgentStep_WriteFiles covers a file that exists in the results folder when the step writes.
// One turn cannot cause it, because Check refuses two files with one name.
func TestAgentStep_WriteFiles(t *testing.T) {
	results := t.TempDir()
	step := &agentStep{resultsDir: results, out: &bytes.Buffer{}}
	require.NoError(t, writeStepFile(filepath.Join(step.resultsDir, "keep.txt"), "keep"))
	root, err := os.OpenRoot(results)
	require.NoError(t, err)
	t.Cleanup(func() { root.Close() })

	err = step.writeFiles(root, []*cloud.AgentTurnFile{{Name: "a/ok.txt", Content: "ok"}, {Name: "keep.txt", Content: "new"}})

	require.ErrorContains(t, err, `cannot write the file "keep.txt" of the AI Agent: a file with this name exists`)
	assert.Equal(t, map[string]string{"keep.txt": "keep"}, readTree(t, step.resultsDir), "the step removes the files that it wrote and keeps the file that existed")
}
