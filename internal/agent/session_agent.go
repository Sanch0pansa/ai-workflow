package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"text/template"
)

var ErrSessionPersistence = errors.New("agent session persistence failed")

// SessionStore saves the session and its open question together atomically.
type SessionStore interface {
	LoadSession(context.Context) (Session, *Question, error)
	SaveSession(context.Context, Session, *Question) error
}

type QuestionHandler interface {
	RequestAnswer(context.Context, Question) (string, error)
}

type QuestionHandlerFunc func(context.Context, Question) (string, error)

func (f QuestionHandlerFunc) RequestAnswer(ctx context.Context, question Question) (string, error) {
	return f(ctx, question)
}

//go:embed templates/continuation.txt
var continuationText string
var continuationTemplate = template.Must(template.New("continuation").Parse(continuationText))

// SessionAgent owns session transitions, durable tool calls and resumption.
type SessionAgent struct {
	Runner    Runner
	Store     SessionStore
	Questions QuestionHandler
}

type sessionRuntime struct {
	mu        sync.Mutex
	store     SessionStore
	questions QuestionHandler
	session   Session
	question  *Question
}

func (a SessionAgent) Run(ctx context.Context, request Request, activity func(Activity)) error {
	session, question, err := a.Store.LoadSession(ctx)
	if err != nil {
		return fmt.Errorf("load agent session: %w", err)
	}
	state := &sessionRuntime{store: a.Store, questions: a.Questions, session: session, question: question}
	if session.State == SessionCompleted {
		return nil
	}
	if session.State == SessionFailed {
		return errors.New("agent session has failed")
	}
	if err := state.recover(); err != nil {
		return err
	}
	if question != nil {
		answer, err := a.Questions.RequestAnswer(ctx, *question)
		if err != nil {
			return err
		}
		var continuation bytes.Buffer
		if err := continuationTemplate.Execute(&continuation, struct{ Question, Answer string }{question.Text, answer}); err != nil {
			return fmt.Errorf("render continuation: %w", err)
		}
		request.Prompt += continuation.String()
		state.session.Delivery = AnswerDeliveryUnknown
	}
	if err := state.transition(SessionConnecting); err != nil {
		return err
	}
	request.ThreadID = state.session.ProviderSessionID
	hooks := Hooks{Thread: state.setThread, Activity: activity, AskHuman: state.askHuman, ToolDelivered: state.toolDelivered}
	if err := state.transition(SessionRunning); err != nil {
		return err
	}
	err = a.Runner.Run(ctx, request, hooks)
	switch {
	case errors.Is(err, ErrHumanAnswerPending):
		if saveErr := state.transition(SessionSuspended); saveErr != nil {
			return errors.Join(err, fmt.Errorf("suspend session: %w", saveErr))
		}
		return err
	case ctx.Err() != nil && errors.Is(err, ctx.Err()):
		if saveErr := state.transition(SessionSuspended); saveErr != nil {
			return errors.Join(err, fmt.Errorf("suspend session: %w", saveErr))
		}
		return err
	case err != nil:
		if saveErr := state.transition(SessionFailed); saveErr != nil {
			return errors.Join(err, fmt.Errorf("record failure: %w", saveErr))
		}
		return err
	default:
		return state.transition(SessionCompleted)
	}
}

func (s *sessionRuntime) recover() error {
	switch s.session.State {
	case SessionNew, SessionSuspended:
		return nil
	case SessionConnecting, SessionRunning, SessionWaiting:
		s.session.State = SessionSuspended
		return s.save()
	default:
		return fmt.Errorf("cannot recover agent session in state %q", s.session.State)
	}
}

func (s *sessionRuntime) save() error {
	if err := s.store.SaveSession(context.Background(), s.session, s.question); err != nil {
		return fmt.Errorf("%w: %w", ErrSessionPersistence, err)
	}
	return nil
}

func (s *sessionRuntime) transition(next SessionState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.session.Transition(next); err != nil {
		return err
	}
	return s.save()
}

func (s *sessionRuntime) setThread(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session.ProviderSessionID = id
	return s.save()
}

func (s *sessionRuntime) askHuman(ctx context.Context, call Question) (string, error) {
	question, err := s.openQuestion(call)
	if err != nil {
		return "", err
	}
	answer, err := s.questions.RequestAnswer(ctx, question)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session.Delivery = AnswerDeliveryUnknown
	if err := s.session.Transition(SessionRunning); err != nil {
		return "", err
	}
	if err := s.save(); err != nil {
		return "", err
	}
	return answer, nil
}

func (s *sessionRuntime) openQuestion(call Question) (Question, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if call.CallID == "" {
		return Question{}, errors.New("tool call ID is empty")
	}
	if s.question != nil && s.session.ToolCallID == call.CallID {
		return *s.question, nil
	}
	if s.session.State == SessionWaiting {
		return Question{}, errors.New("another question is already pending")
	}
	sum := sha256.Sum256([]byte(s.session.ID + "\x00" + call.CallID))
	call.ID = hex.EncodeToString(sum[:])
	if err := s.session.Transition(SessionWaiting); err != nil {
		return Question{}, err
	}
	s.session.ToolCallID, s.session.QuestionID, s.session.Delivery = call.CallID, call.ID, AnswerNotDelivered
	s.question = &call
	if err := s.save(); err != nil {
		return Question{}, err
	}
	return call, nil
}

func (s *sessionRuntime) toolDelivered(_ context.Context, callID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session.ToolCallID != callID {
		return fmt.Errorf("unexpected delivered tool call %q", callID)
	}
	// A write does not prove that the provider consumed the answer.
	s.session.Delivery = AnswerDeliveryUnknown
	return s.save()
}
