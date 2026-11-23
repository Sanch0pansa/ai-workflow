package agent

import (
	"context"
	"encoding/json"
	"testing"
)

func TestAskHumanTool(t *testing.T) {
	answer, err := invokeTool(context.Background(), ToolCall{ID: "call-1", Name: "ask_human", Arguments: json.RawMessage(`{"question":" Format? ","choices":["CSV"]}`)}, func(_ context.Context, q Question) (string, error) {
		if q.CallID != "call-1" || q.Text != "Format?" || len(q.Choices) != 1 {
			t.Fatalf("question = %+v", q)
		}
		return "CSV", nil
	})
	if err != nil || answer != "CSV" {
		t.Fatalf("tool result = %q, %v", answer, err)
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
