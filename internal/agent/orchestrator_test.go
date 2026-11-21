package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

type testClient struct {
	run func(context.Context, Request, ClientHooks) error
}

func (c testClient) RunClient(ctx context.Context, request Request, hooks ClientHooks) error {
	return c.run(ctx, request, hooks)
}

func TestAgentRoutesHumanTool(t *testing.T) {
	client := testClient{run: func(ctx context.Context, request Request, hooks ClientHooks) error {
		if len(hooks.Tools) != 1 || hooks.Tools[0].Name != "ask_human" || !json.Valid(hooks.Tools[0].InputSchema) {
			t.Fatalf("invalid tool definitions: %+v", hooks.Tools)
		}
		answer, err := hooks.InvokeTool(ctx, ToolCall{ID: "call-1", Name: "ask_human", Arguments: json.RawMessage(`{"question":" Format? ","choices":["CSV"]}`)})
		if err != nil || answer != "CSV" {
			t.Fatalf("tool result = %q, %v", answer, err)
		}
		return nil
	}}
	err := New(client).Run(context.Background(), Request{}, Hooks{AskHuman: func(_ context.Context, q Question) (string, error) {
		if q.CallID != "call-1" || q.Text != "Format?" || len(q.Choices) != 1 {
			t.Fatalf("question = %+v", q)
		}
		return "CSV", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAgentPropagatesPendingAndDoesNotRegisterUnavailableTools(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		client := testClient{run: func(ctx context.Context, _ Request, hooks ClientHooks) error {
			if !enabled {
				if len(hooks.Tools) != 0 || hooks.InvokeTool != nil {
					t.Fatal("unexpected tools")
				}
				return nil
			}
			_, err := hooks.InvokeTool(ctx, ToolCall{ID: "call", Name: "ask_human", Arguments: json.RawMessage(`{"question":"Continue?"}`)})
			return err
		}}
		hooks := Hooks{}
		if enabled {
			hooks.AskHuman = func(context.Context, Question) (string, error) { return "", ErrHumanAnswerPending }
		}
		err := New(client).Run(context.Background(), Request{}, hooks)
		if enabled && !errors.Is(err, ErrHumanAnswerPending) {
			t.Fatalf("pending error = %v", err)
		}
		if !enabled && err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionTransitions(t *testing.T) {
	session := Session{State: SessionNew}
	for _, next := range []SessionState{SessionConnecting, SessionRunning, SessionWaiting, SessionSuspended, SessionConnecting, SessionRunning, SessionCompleted} {
		if err := session.Transition(next); err != nil {
			t.Fatal(err)
		}
	}
	if err := session.Transition(SessionRunning); err == nil {
		t.Fatal("completed session restarted")
	}
}
