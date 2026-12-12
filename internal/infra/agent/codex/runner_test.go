package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"ai-workflow/internal/agent"
)

func TestRunnerAnswersOrInterruptsAnActiveToolCall(t *testing.T) {
	for _, mode := range []string{"reply", "pause", "resume", "cancel", "eof"} {
		t.Run(mode, func(t *testing.T) {
			binary := fakeCodex(t, mode)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			req := agent.TurnRequest{Directory: t.TempDir(), Prompt: "Write the report."}
			if mode == "resume" {
				req.ThreadID = "thread-1"
			}
			activityReceived := make(chan struct{})
			hookDone := make(chan struct{})
			var activities []agent.Activity
			var thread string
			err := New(binary).RunTurn(ctx, req, agent.ClientHooks{
				Tools: []agent.ToolDefinition{{Type: "function", Name: "ask_human"}},
				Thread: func(_ context.Context, threadID string) error {
					thread = threadID
					return nil
				},
				Activity: func(event agent.Activity) {
					activities = append(activities, event)
					if event.Text == "I need an answer." {
						close(activityReceived)
					}
				},
				InvokeTool: func(ctx context.Context, call agent.ToolCall) (string, error) {
					var args struct {
						Question string   `json:"question"`
						Choices  []string `json:"choices"`
					}
					if err := json.Unmarshal(call.Arguments, &args); err != nil {
						return "", err
					}
					question := agent.Question{CallID: call.ID, Text: args.Question, Choices: args.Choices}
					defer close(hookDone)
					if question.CallID != "call-1" || question.Text != "Format?" ||
						!slices.Equal(question.Choices, []string{"CSV", "JSON"}) {
						return "", fmt.Errorf("unexpected question: %+v", question)
					}
					// App Server writes this event after asking, while it waits for the response.
					select {
					case <-activityReceived:
					case <-ctx.Done():
						return "", ctx.Err()
					}
					if mode == "pause" {
						return "", agent.ErrHumanAnswerPending
					}
					if mode == "cancel" {
						cancel()
						<-ctx.Done()
						time.Sleep(30 * time.Millisecond) // simulate cleanup after cancellation
						return "", ctx.Err()
					}
					return "CSV", nil
				},
			})
			if thread != "thread-1" {
				t.Errorf("thread = %q", thread)
			}
			switch mode {
			case "pause":
				if !errors.Is(err, agent.ErrHumanAnswerPending) {
					t.Fatalf("expected pending answer, got %v", err)
				}
			case "eof":
				if !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("expected unexpected EOF, got %v", err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancellation, got %v", err)
				}
				select {
				case <-hookDone:
				default:
					t.Fatal("Run returned before ask_human finished cleanup")
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
			}
			if len(activities) == 0 || activities[0] != (agent.Activity{Kind: "command", Text: "pwd"}) {
				t.Errorf("early command event lost: %+v", activities)
			}
		})
	}
}

func fakeCodex(t *testing.T, mode string) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AI_WORKFLOW_CODEX_TEST_BINARY", binary)
	t.Setenv("AI_WORKFLOW_CODEX_TEST_MODE", mode)
	path := filepath.Join(t.TempDir(), "fake-codex")
	const script = "#!/bin/sh\nexec \"$AI_WORKFLOW_CODEX_TEST_BINARY\" -test.run '^TestCodexAppServerPeer$'\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCodexAppServerPeer(t *testing.T) {
	mode := os.Getenv("AI_WORKFLOW_CODEX_TEST_MODE")
	if mode == "" {
		return
	}
	input, output := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	read := func(method string) message {
		t.Helper()
		var got message
		if err := input.Decode(&got); err != nil || got.Method != method {
			t.Fatalf("want %q, got %+v (%v)", method, got, err)
		}
		return got
	}
	write := func(m message) {
		t.Helper()
		if err := output.Encode(m); err != nil {
			t.Fatal(err)
		}
	}
	reply := func(request message, payload string) {
		t.Helper()
		write(message{ID: request.ID, Result: json.RawMessage(payload)})
	}

	reply(read("initialize"), "{}")
	read("initialized")
	if mode == "resume" {
		request := read("thread/resume")
		var params struct {
			ThreadID string `json:"threadId"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil || params.ThreadID != "thread-1" {
			t.Fatalf("unexpected resume params %s (%v)", request.Params, err)
		}
		reply(request, `{"thread":{"id":"thread-1"}}`)
	} else {
		request := read("thread/start")
		var params struct {
			Tools []struct {
				Type string `json:"type"`
				Name string `json:"name"`
			} `json:"dynamicTools"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil ||
			len(params.Tools) != 1 || params.Tools[0].Type != "function" || params.Tools[0].Name != "ask_human" {
			t.Fatalf("unexpected start params %s (%v)", request.Params, err)
		}
		reply(request, `{"thread":{"id":"thread-1"}}`)
	}

	request := read("turn/start")
	write(message{Method: "item/started", Params: json.RawMessage(
		`{"threadId":"thread-1","turnId":"turn-1","item":{"id":"item-1","type":"commandExecution","command":"pwd"}}`,
	)})
	reply(request, `{"turn":{"id":"turn-1","status":"inProgress","items":[]}}`)
	if mode == "eof" {
		os.Exit(0)
	}

	status := "completed"
	if mode != "resume" {
		toolRequest := message{Method: "item/tool/call", ID: json.RawMessage(`"ask-1"`), Params: json.RawMessage(
			`{"threadId":"thread-1","turnId":"turn-1","callId":"call-1","tool":"ask_human","arguments":{"question":"Format?","choices":["CSV","JSON"]}}`,
		)}
		write(toolRequest)
		write(message{Method: "item/completed", Params: json.RawMessage(
			`{"threadId":"thread-1","turnId":"turn-1","item":{"id":"item-2","type":"agentMessage","text":"I need an answer."}}`,
		)})

		if mode == "pause" || mode == "cancel" {
			reply(read("turn/interrupt"), "{}")
			status = "interrupted"
		} else {
			answer := read("")
			var result struct {
				Success      bool `json:"success"`
				ContentItems []struct {
					Text string `json:"text"`
				} `json:"contentItems"`
			}
			if err := json.Unmarshal(answer.Result, &result); err != nil ||
				string(answer.ID) != string(toolRequest.ID) || !result.Success ||
				len(result.ContentItems) != 1 || result.ContentItems[0].Text != "CSV" {
				t.Fatalf("unexpected tool response %+v (%v)", answer, err)
			}
		}
	}
	write(message{Method: "turn/completed", Params: json.RawMessage(
		fmt.Sprintf(`{"threadId":"thread-1","turn":{"id":"turn-1","status":%q,"items":[]}}`, status),
	)})
	os.Exit(0)
}

func TestFinalResponseUsesProviderFinalPhase(t *testing.T) {
	turn := turnRef{ThreadID: "thread", TurnID: "turn"}
	var values []string
	hooks := agent.ClientHooks{FinalResponse: func(_ context.Context, text string) error { values = append(values, text); return nil }}
	for _, phase := range []string{"commentary", "final_answer"} {
		params, err := json.Marshal(map[string]any{"threadId": "thread", "turnId": "turn", "item": map[string]any{"type": "agentMessage", "phase": phase, "text": phase}})
		if err != nil {
			t.Fatal(err)
		}
		if err := reportFinalResponse(context.Background(), turn, hooks, message{Method: methodItemCompleted, Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	if len(values) != 1 || values[0] != "final_answer" {
		t.Fatalf("final responses: %v", values)
	}
}
