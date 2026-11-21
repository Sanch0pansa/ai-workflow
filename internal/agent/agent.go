// Package agent defines the operations a stage needs from an agent backend.
package agent

import (
	"context"
	"errors"
)

var ErrHumanAnswerPending = errors.New("waiting for a human answer")

type Runner interface {
	Run(context.Context, Request, Hooks) error
}

type Request struct {
	Directory string
	Prompt    string
	ThreadID  string
}

type Hooks struct {
	Thread        func(context.Context, string) error
	Activity      func(Activity)
	ToolDelivered func(context.Context, string) error
	AskHuman      func(context.Context, Question) (string, error)
}

type Activity struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type Question struct {
	ID      string `json:"id"`
	CallID  string
	Text    string
	Choices []string
}
