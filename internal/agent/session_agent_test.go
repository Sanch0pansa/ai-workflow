package agent

import (
	"context"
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

type sessionRunnerFunc func(context.Context, Request, Hooks) error

func (f sessionRunnerFunc) Run(ctx context.Context, req Request, hooks Hooks) error {
	return f(ctx, req, hooks)
}

func TestSessionAgentSuspendsAndResumesSameQuestion(t *testing.T) {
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
	runner := sessionRunnerFunc(func(ctx context.Context, req Request, hooks Hooks) error {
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
	a := SessionAgent{Runner: runner, Store: store, Questions: questions}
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

func TestSessionAgentReportsSaveFailureDuringSuspension(t *testing.T) {
	failure := errors.New("storage unavailable")
	store := &memorySessions{session: Session{ID: "attempt", State: SessionNew}, failState: SessionSuspended, fail: failure}
	runner := sessionRunnerFunc(func(ctx context.Context, _ Request, hooks Hooks) error {
		_, err := hooks.AskHuman(ctx, Question{CallID: "call", Text: "Question"})
		return err
	})
	a := SessionAgent{Runner: runner, Store: store, Questions: QuestionHandlerFunc(func(context.Context, Question) (string, error) { return "", ErrHumanAnswerPending })}
	err := a.Run(context.Background(), Request{}, nil)
	if !errors.Is(err, failure) || !errors.Is(err, ErrHumanAnswerPending) || !errors.Is(err, ErrSessionPersistence) {
		t.Fatalf("save error was hidden: %v", err)
	}
	if store.session.State != SessionWaiting || store.question == nil {
		t.Fatalf("persisted question was lost: %+v", store.session)
	}
}

func TestSessionAgentDeliversAnswerDuringTurn(t *testing.T) {
	store := &memorySessions{session: Session{ID: "attempt", State: SessionNew}}
	runner := sessionRunnerFunc(func(ctx context.Context, _ Request, hooks Hooks) error {
		answer, err := hooks.AskHuman(ctx, Question{CallID: "call", Text: "Format?"})
		if err != nil {
			return err
		}
		if answer != "CSV" || store.session.State != SessionRunning {
			t.Fatalf("answer=%q session=%+v", answer, store.session)
		}
		return hooks.ToolDelivered(ctx, "call")
	})
	a := SessionAgent{Runner: runner, Store: store, Questions: QuestionHandlerFunc(func(context.Context, Question) (string, error) { return "CSV", nil })}
	if err := a.Run(context.Background(), Request{}, nil); err != nil {
		t.Fatal(err)
	}
	if store.session.State != SessionCompleted || store.session.Delivery != AnswerDeliveryUnknown {
		t.Fatalf("session=%+v", store.session)
	}
}
