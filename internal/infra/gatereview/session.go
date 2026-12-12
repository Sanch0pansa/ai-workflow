// Package gatereview runs each gate review in a separate durable agent session.
package gatereview

import (
	"context"
	"errors"
	"fmt"
	"time"

	"ai-workflow/internal/agent"
	review "ai-workflow/internal/app/gates/agent"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/human"
	"ai-workflow/internal/infra/runstore"
)

type Sessions struct {
	Store    *runstore.LocalFileRunStore
	Client   agent.Client
	Provider string
	Answers  human.AnswerReader
	Wait     time.Duration
}

func (s *Sessions) RunOrResume(ctx context.Context, id identity.GateCheckID, request review.ReviewRequest) (review.ReviewResponse, error) {
	if s.Store == nil || s.Client == nil || s.Answers == nil || s.Provider == "" || id == "" || request.AttemptID == "" {
		return review.ReviewResponse{}, errors.New("review session dependencies and identity are required")
	}
	if request.Continuation != "" && request.Continuation != string(id) {
		return review.ReviewResponse{}, errors.New("review continuation does not match check")
	}
	store := &reviewStore{store: s.Store, id: id, attemptID: request.AttemptID, provider: s.Provider}
	reviewer := agent.New(s.Client, store, agent.QuestionHandlerFunc(func(ctx context.Context, question agent.Question) (string, error) {
		answer, found, err := human.Wait(ctx, s.Answers, question.ID, s.Wait, 0)
		if err != nil {
			return "", err
		}
		if !found {
			return "", agent.ErrHumanAnswerPending
		}
		return answer.Text, nil
	}))
	err := reviewer.Run(ctx, agent.Request{Directory: request.Directory, Prompt: request.Prompt}, nil)
	if errors.Is(err, agent.ErrSessionPersistence) {
		return review.ReviewResponse{}, err
	}
	if errors.Is(err, agent.ErrHumanAnswerPending) {
		return review.ReviewResponse{Pending: true, Continuation: string(id)}, nil
	}
	if err != nil {
		return review.ReviewResponse{}, err
	}
	session, _, err := store.LoadSession(ctx)
	if err != nil {
		return review.ReviewResponse{}, err
	}
	if session.FinalResponse == "" {
		return review.ReviewResponse{}, errors.New("review session completed without a final response")
	}
	return review.ReviewResponse{Text: session.FinalResponse}, nil
}

type reviewStore struct {
	store     *runstore.LocalFileRunStore
	id        identity.GateCheckID
	attemptID identity.StageAttemptID
	provider  string
}

func (s *reviewStore) LoadSession(context.Context) (agent.Session, *agent.Question, error) {
	value, ok := s.store.ReadReviewSession(s.id)
	if !ok {
		return agent.Session{ID: string(s.id), Provider: s.provider, State: agent.SessionNew}, nil, nil
	}
	if value.Session.Provider != s.provider {
		return agent.Session{}, nil, fmt.Errorf("review provider mismatch")
	}
	return value.Session, value.Question, nil
}
func (s *reviewStore) SaveSession(_ context.Context, session agent.Session, question *agent.Question) error {
	return s.store.SaveReviewSession(s.id, s.attemptID, runstore.ReviewSession{Session: session, Question: question})
}
