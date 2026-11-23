package sessionstore

import (
	"context"
	"fmt"
	"sync"

	"ai-workflow/internal/agent"
	"ai-workflow/internal/human"
	"ai-workflow/internal/infra/runstore"
)

// LocalFileSessionStore persists session and question in the same snapshot update.
type LocalFileSessionStore struct {
	mu       sync.Mutex
	store    *runstore.LocalFileRunStore
	active   runstore.ActiveAttempt
	question *human.Question
	provider string
}

var _ agent.SessionStore = (*LocalFileSessionStore)(nil)

func (s *LocalFileSessionStore) LoadSession(context.Context) (agent.Session, *agent.Question, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	question := s.store.QuestionForAttempt(s.active.AttemptID)
	if s.provider == "" {
		return agent.Session{}, nil, fmt.Errorf("agent provider is not configured")
	}
	if s.active.Session.ID == "" {
		s.active.Session = agent.Session{ID: string(s.active.AttemptID), Provider: s.provider, State: agent.SessionNew}
	} else if s.active.Session.Provider != s.provider {
		return agent.Session{}, nil, fmt.Errorf("session provider %q does not match configured provider %q", s.active.Session.Provider, s.provider)
	}
	s.question = question
	if question == nil {
		return s.active.Session, nil, nil
	}
	return s.active.Session, &agent.Question{ID: question.ID, CallID: s.active.Session.ToolCallID, Text: question.Text, Choices: question.Choices}, nil
}

func (s *LocalFileSessionStore) SaveSession(_ context.Context, session agent.Session, question *agent.Question) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.active
	active.Session = session
	active.ThreadID = session.ProviderSessionID
	var savedQuestion *human.Question
	if question != nil {
		savedQuestion = &human.Question{ID: question.ID, AttemptID: string(active.AttemptID), Text: question.Text, Choices: question.Choices}
	}
	status := snapshotStatusForSession(session, savedQuestion)
	if err := s.store.UpdateActive(active, status, savedQuestion); err != nil {
		return err
	}
	s.active, s.question = active, savedQuestion
	return nil
}

func snapshotStatusForSession(session agent.Session, savedQuestion *human.Question) runstore.SnapshotStatus {
	status := runstore.SnapshotStatusRunning
	switch session.State {
	case agent.SessionWaiting:
		status = runstore.SnapshotStatusWaiting
	case agent.SessionSuspended:
		if savedQuestion != nil {
			status = runstore.SnapshotStatusWaiting
		} else {
			status = runstore.SnapshotStatusStopped
		}
	case agent.SessionFailed:
		status = runstore.SnapshotStatusFailed
	}
	return status
}

func (s *LocalFileSessionStore) registerActivity(activity agent.Activity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.active
	active.Activity = append(active.Activity, activity)
	if len(active.Activity) > 30 {
		active.Activity = active.Activity[len(active.Activity)-30:]
	}
	// Activity is best effort; session and question writes are not.
	if s.store.UpdateActive(active, snapshotStatusForSession(active.Session, s.question), s.question) == nil {
		s.active = active
	}
}
