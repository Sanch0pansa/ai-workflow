package runstore

import (
	"fmt"
	"reflect"

	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/human"
)

// AddGateQuestion persists a question once; the check must still be current.
func (s *LocalFileRunStore) AddGateQuestion(question human.Question) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !isOpenGateQuestion(question, s.state.Run) {
		return fmt.Errorf("gate question %q is not current", question.ID)
	}
	for _, existing := range s.state.GateQuestions {
		if existing.ID == question.ID {
			if reflect.DeepEqual(existing, question) {
				return nil
			}
			return fmt.Errorf("gate question %q conflicts with existing question", question.ID)
		}
	}
	next := s.state
	next.GateQuestions = append(append([]human.Question(nil), next.GateQuestions...), question)
	return s.save(next)
}

func (s *LocalFileRunStore) IsOpenQuestion(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Question != nil && s.state.Question.ID == id {
		return true
	}
	for _, question := range s.state.GateQuestions {
		if question.ID == id && s.isCurrentReviewQuestion(question) && isOpenGateQuestion(question, s.state.Run) {
			return true
		}
	}
	return false
}

func openGateQuestions(questions []human.Question, workflowRun *run.WorkflowRun) []human.Question {
	var open []human.Question
	for _, question := range questions {
		if isOpenGateQuestion(question, workflowRun) {
			open = append(open, question)
		}
	}
	return open
}

func isOpenGateQuestion(question human.Question, workflowRun *run.WorkflowRun) bool {
	if workflowRun == nil {
		return false
	}
	for _, stage := range workflowRun.StageRuns {
		if stage.Status != run.StageStatusChecking {
			continue
		}
		for _, attempt := range stage.Attempts {
			if string(attempt.ID) != question.AttemptID || stage.CurrentAttemptID != attempt.ID {
				continue
			}
			for _, wave := range attempt.GateWaves {
				if wave.Closed {
					continue
				}
				for index, check := range wave.Checks {
					checkID := question.CheckID
					if checkID == "" {
						checkID = question.ID
					}
					if string(check.ID) != checkID || (check.State != run.GateCheckRunning && check.State != run.GateCheckPending) {
						continue
					}
					current := true
					for _, later := range wave.Checks[index+1:] {
						if later.GateID == check.GateID {
							current = false
							break
						}
					}
					if current {
						return true
					}
				}
			}
		}
	}
	return false
}

func (s *LocalFileRunStore) IsOpenGateQuestion(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, question := range s.state.GateQuestions {
		if question.ID == id && question.CheckID == "" && isOpenGateQuestion(question, s.state.Run) {
			return true
		}
	}
	return false
}

// A review can ask multiple questions over its lifetime; only its current one is open.
func (s *LocalFileRunStore) isCurrentReviewQuestion(question human.Question) bool {
	if question.CheckID == "" {
		return true
	}
	value, exists := s.state.ReviewSessions[identity.GateCheckID(question.CheckID)]
	return exists && value.Question != nil && value.Question.ID == question.ID
}
