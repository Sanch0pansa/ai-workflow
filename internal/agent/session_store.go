package agent

import "context"

// SessionStore saves the session and its open question together atomically.
type SessionStore interface {
	LoadSession(context.Context) (Session, *Question, error)
	SaveSession(context.Context, Session, *Question) error
}

type QuestionHandler interface {
	RequestAnswer(context.Context, Question) (string, error)
}

type QuestionHandlerFunc func(context.Context, Question) (string, error)

var _ QuestionHandler = QuestionHandlerFunc(nil)

func (f QuestionHandlerFunc) RequestAnswer(ctx context.Context, question Question) (string, error) {
	return f(ctx, question)
}
