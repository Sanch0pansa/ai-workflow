package localrun

import (
	"context"
	"sync"

	"ai-workflow/internal/agent"
	"ai-workflow/internal/human"
)

// sessionStore persists session and question in the same snapshot update.
type sessionStore struct {
	mu       sync.Mutex
	store    *Store
	active   activeAttempt
	question *human.Question
}

func (s *sessionStore) LoadSession(context.Context) (agent.Session, *agent.Question, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.store.mu.Lock()
	var question *human.Question
	if s.store.state.Active != nil && s.store.state.Active.AttemptID == s.active.AttemptID {
		question = s.store.state.Question
	}
	s.store.mu.Unlock()
	if s.active.Session.ID == "" {
		s.active.Session = agent.Session{ID: string(s.active.AttemptID), Provider: "codex", State: agent.SessionNew}
	}
	s.question = question
	if question == nil {
		return s.active.Session, nil, nil
	}
	return s.active.Session, &agent.Question{ID: question.ID, CallID: s.active.Session.ToolCallID, Text: question.Text, Choices: question.Choices}, nil
}

func (s *sessionStore) SaveSession(_ context.Context, session agent.Session, question *agent.Question) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.active
	active.Session = session
	active.ThreadID = session.ProviderSessionID
	var savedQuestion *human.Question
	if question != nil {
		savedQuestion = &human.Question{ID: question.ID, AttemptID: string(active.AttemptID), Text: question.Text, Choices: question.Choices}
	}
	status := sessionStatus(session, savedQuestion)
	if err := s.store.updateActive(active, status, savedQuestion); err != nil {
		return err
	}
	s.active, s.question = active, savedQuestion
	return nil
}

func sessionStatus(session agent.Session, savedQuestion *human.Question) string {
	status := "running"
	switch session.State {
	case agent.SessionWaiting:
		status = "waiting"
	case agent.SessionSuspended:
		if savedQuestion != nil {
			status = "waiting"
		} else {
			status = "stopped"
		}
	case agent.SessionFailed:
		status = "failed"
	}
	return status
}

func (s *sessionStore) recordActivity(activity agent.Activity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.active
	active.Activity = append(active.Activity, activity)
	if len(active.Activity) > 30 {
		active.Activity = active.Activity[len(active.Activity)-30:]
	}
	// Activity is best effort; session and question writes are not.
	if s.store.updateActive(active, sessionStatus(active.Session, s.question), s.question) == nil {
		s.active = active
	}
}
