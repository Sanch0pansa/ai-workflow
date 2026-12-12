package runstore

import (
	"fmt"
	"maps"

	"ai-workflow/internal/agent"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/human"
)

type ReviewSession struct {
	Session  agent.Session   `json:"session"`
	Question *agent.Question `json:"question,omitempty"`
}

func (s *LocalFileRunStore) ReadReviewSession(id identity.GateCheckID) (ReviewSession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.state.ReviewSessions[id]
	return value, ok
}

// SaveReviewSession persists the review session and its question in one snapshot.
func (s *LocalFileRunStore) SaveReviewSession(id identity.GateCheckID, attemptID identity.StageAttemptID, value ReviewSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	next.ReviewSessions = maps.Clone(next.ReviewSessions)
	if next.ReviewSessions == nil {
		next.ReviewSessions = make(map[identity.GateCheckID]ReviewSession)
	}
	next.ReviewSessions[id] = value
	if value.Question != nil {
		q := human.Question{ID: value.Question.ID, AttemptID: string(attemptID), CheckID: string(id), Text: value.Question.Text, Choices: value.Question.Choices}
		if !isOpenGateQuestion(q, s.state.Run) {
			return fmt.Errorf("review question %q is not current", q.ID)
		}
		next.GateQuestions = append([]human.Question(nil), next.GateQuestions...)
		found := false
		for _, old := range next.GateQuestions {
			if old.ID == q.ID {
				found = true
				break
			}
		}
		if !found {
			next.GateQuestions = append(next.GateQuestions, q)
		}
	}
	return s.save(next)
}
