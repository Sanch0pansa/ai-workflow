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

//go:embed templates/continuation.txt
var continuationText string
var continuationTemplate = template.Must(template.New("continuation").Parse(continuationText))

type sessionRuntime struct {
	mu        sync.Mutex
	store     SessionStore
	questions QuestionHandler
	session   Session
	question  *Question
}

func loadSession(ctx context.Context, store SessionStore, questions QuestionHandler) (*sessionRuntime, error) {
	session, question, err := store.LoadSession(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: load agent session: %w", ErrSessionPersistence, err)
	}
	return &sessionRuntime{store: store, questions: questions, session: session, question: question}, nil
}

func (s *sessionRuntime) prepareContinuation(ctx context.Context, request *Request) error {
	if s.question == nil {
		return nil
	}
	answer, err := s.questions.RequestAnswer(ctx, *s.question)
	if err != nil {
		return err
	}
	var continuation bytes.Buffer
	if err := continuationTemplate.Execute(&continuation, struct{ Question, Answer string }{s.question.Text, answer}); err != nil {
		return fmt.Errorf("render continuation: %w", err)
	}
	request.Prompt += continuation.String()
	s.session.Delivery = AnswerDeliveryUnknown
	return nil
}

func (s *sessionRuntime) finish(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, ErrHumanAnswerPending), ctx.Err() != nil && errors.Is(err, ctx.Err()):
		if saveErr := s.transition(SessionSuspended); saveErr != nil {
			return errors.Join(err, fmt.Errorf("suspend session: %w", saveErr))
		}
		return err
	case err != nil:
		if saveErr := s.transition(SessionFailed); saveErr != nil {
			return errors.Join(err, fmt.Errorf("record failure: %w", saveErr))
		}
		return err
	default:
		return s.transition(SessionCompleted)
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

func (s *sessionRuntime) setFinalResponse(_ context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session.FinalResponse = text
	return s.save()
}

func (s *sessionRuntime) clearFinalResponse() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session.FinalResponse == "" {
		return nil
	}
	s.session.FinalResponse = ""
	return s.save()
}
