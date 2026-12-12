package agent

import "fmt"

// Session contains only the information needed to resume a provider session.
type Session struct {
	ID                string         `json:"id"`
	Provider          string         `json:"provider"`
	FinalResponse     string         `json:"final_response,omitempty"`
	ProviderSessionID string         `json:"provider_session_id,omitempty"`
	State             SessionState   `json:"state"`
	ToolCallID        string         `json:"tool_call_id,omitempty"`
	QuestionID        string         `json:"question_id,omitempty"`
	Delivery          AnswerDelivery `json:"answer_delivery,omitempty"`
}

type SessionState string

const (
	SessionNew        SessionState = "new"
	SessionConnecting SessionState = "connecting"
	SessionRunning    SessionState = "running"
	SessionWaiting    SessionState = "waiting_for_human"
	SessionSuspended  SessionState = "suspended"
	SessionCompleted  SessionState = "completed"
	SessionFailed     SessionState = "failed"
)

type AnswerDelivery string

const (
	AnswerNotDelivered    AnswerDelivery = "not_delivered"
	AnswerDeliveryUnknown AnswerDelivery = "unknown"
	AnswerDelivered       AnswerDelivery = "delivered"
)

// Transition checks the lifecycle before updating it.
func (s *Session) Transition(next SessionState) error {
	allowed := false
	switch s.State {
	case "", SessionNew:
		allowed = next == SessionConnecting
	case SessionConnecting:
		allowed = next == SessionRunning || next == SessionSuspended || next == SessionFailed
	case SessionRunning:
		allowed = next == SessionWaiting || next == SessionCompleted || next == SessionSuspended || next == SessionFailed
	case SessionWaiting:
		allowed = next == SessionRunning || next == SessionSuspended || next == SessionFailed
	case SessionSuspended:
		allowed = next == SessionConnecting
	}
	if !allowed {
		return fmt.Errorf("invalid agent session transition %q -> %q", s.State, next)
	}
	s.State = next
	return nil
}
