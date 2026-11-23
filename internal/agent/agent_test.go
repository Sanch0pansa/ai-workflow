package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type memorySessions struct {
	session   Session
	question  *Question
	failState SessionState
	fail      error
}

func (s *memorySessions) LoadSession(context.Context) (Session, *Question, error) {
	return s.session, s.question, nil
}
func (s *memorySessions) SaveSession(_ context.Context, session Session, q *Question) error {
	if session.State == s.failState && s.fail != nil {
		return s.fail
	}
	s.session = session
	if q == nil {
		s.question = nil
	} else {
		copy := *q
		s.question = &copy
	}
	return nil
}

type sessionRunnerFunc func(context.Context, TurnRequest, testHooks) error

type testHooks struct {
	Thread        func(context.Context, string) error
	ToolDelivered func(context.Context, string) error
	AskHuman      func(context.Context, Question) (string, error)
}

func (f sessionRunnerFunc) RunTurn(ctx context.Context, req TurnRequest, hooks ClientHooks) error {
	if len(hooks.Tools) != 1 || hooks.Tools[0].Name != "ask_human" || !json.Valid(hooks.Tools[0].InputSchema) || hooks.InvokeTool == nil {
		return errors.New("ask_human tool was not registered")
	}
	return f(ctx, req, testHooks{Thread: hooks.Thread, ToolDelivered: hooks.ToolDelivered, AskHuman: func(ctx context.Context, q Question) (string, error) {
		args, err := json.Marshal(map[string]any{"question": q.Text, "choices": q.Choices})
		if err != nil {
			return "", err
		}
		return hooks.InvokeTool(ctx, ToolCall{ID: q.CallID, Name: "ask_human", Arguments: args})
	}})
}

func TestAgentSuspendsAndResumesSameQuestion(t *testing.T) {
	store := &memorySessions{session: Session{ID: "attempt", State: SessionNew}}
	answered := false
	questions := QuestionHandlerFunc(func(_ context.Context, q Question) (string, error) {
		if q.ID == "" {
			t.Fatal("question has no stable ID")
		}
		if !answered {
			return "", ErrHumanAnswerPending
		}
		return "CSV", nil
	})
	runner := sessionRunnerFunc(func(ctx context.Context, req TurnRequest, hooks testHooks) error {
		if req.ThreadID == "thread" {
			if !strings.Contains(req.Prompt, "Ответ пользователя: CSV") {
				t.Fatalf("missing answer: %s", req.Prompt)
			}
			return nil
		}
		if err := hooks.Thread(ctx, "thread"); err != nil {
			return err
		}
		_, err := hooks.AskHuman(ctx, Question{CallID: "call", Text: "Format?"})
		return err
	})
	a := New(runner, store, questions)
	if err := a.Run(context.Background(), Request{}, nil); !errors.Is(err, ErrHumanAnswerPending) {
		t.Fatalf("pending: %v", err)
	}
	if store.session.State != SessionSuspended || store.question == nil || store.session.ToolCallID != "call" {
		t.Fatalf("session: %+v question: %+v", store.session, store.question)
	}
	id := store.question.ID
	answered = true
	if err := a.Run(context.Background(), Request{}, nil); err != nil {
		t.Fatal(err)
	}
	if store.question.ID != id || store.session.State != SessionCompleted || store.session.Delivery != AnswerDeliveryUnknown {
		t.Fatalf("resumed: %+v %+v", store.session, store.question)
	}
}

func TestAgentReportsSaveFailureDuringSuspension(t *testing.T) {
	failure := errors.New("storage unavailable")
	store := &memorySessions{session: Session{ID: "attempt", State: SessionNew}, failState: SessionSuspended, fail: failure}
	runner := sessionRunnerFunc(func(ctx context.Context, _ TurnRequest, hooks testHooks) error {
		_, err := hooks.AskHuman(ctx, Question{CallID: "call", Text: "Question"})
		return err
	})
	a := New(runner, store, QuestionHandlerFunc(func(context.Context, Question) (string, error) { return "", ErrHumanAnswerPending }))
	err := a.Run(context.Background(), Request{}, nil)
	if !errors.Is(err, failure) || !errors.Is(err, ErrHumanAnswerPending) || !errors.Is(err, ErrSessionPersistence) {
		t.Fatalf("save error was hidden: %v", err)
	}
	if store.session.State != SessionWaiting || store.question == nil {
		t.Fatalf("persisted question was lost: %+v", store.session)
	}
}

func TestAgentDeliversAnswerDuringTurn(t *testing.T) {
	store := &memorySessions{session: Session{ID: "attempt", State: SessionNew}}
	runner := sessionRunnerFunc(func(ctx context.Context, _ TurnRequest, hooks testHooks) error {
		answer, err := hooks.AskHuman(ctx, Question{CallID: "call", Text: "Format?"})
		if err != nil {
			return err
		}
		if answer != "CSV" || store.session.State != SessionRunning {
			t.Fatalf("answer=%q session=%+v", answer, store.session)
		}
		return hooks.ToolDelivered(ctx, "call")
	})
	a := New(runner, store, QuestionHandlerFunc(func(context.Context, Question) (string, error) { return "CSV", nil }))
	if err := a.Run(context.Background(), Request{}, nil); err != nil {
		t.Fatal(err)
	}
	if store.session.State != SessionCompleted || store.session.Delivery != AnswerDeliveryUnknown {
		t.Fatalf("session=%+v", store.session)
	}
}
