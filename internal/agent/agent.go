// Package agent runs tasks through a provider and manages their sessions.
package agent

import (
	"context"
	"errors"
)

var ErrHumanAnswerPending = errors.New("waiting for a human answer")

type Request struct {
	Directory string
	Prompt    string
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

type Agent struct {
	client    Client
	store     SessionStore
	questions QuestionHandler
}

func New(client Client, store SessionStore, questions QuestionHandler) *Agent {
	return &Agent{client: client, store: store, questions: questions}
}

func (a *Agent) Run(ctx context.Context, request Request, registerActivity func(Activity)) error {
	state, err := loadSession(ctx, a.store, a.questions)
	if err != nil {
		return err
	}
	if state.session.State == SessionCompleted {
		return nil
	}
	if state.session.State == SessionFailed {
		return errors.New("agent session has failed")
	}
	if err := state.recover(); err != nil {
		return err
	}
	if err := state.prepareContinuation(ctx, &request); err != nil {
		return err
	}
	if err := state.clearFinalResponse(); err != nil {
		return err
	}
	if err := state.transition(SessionConnecting); err != nil {
		return err
	}
	if err := state.transition(SessionRunning); err != nil {
		return err
	}
	hooks, err := prepareClientHooks(state, registerActivity)
	if err != nil {
		return state.finish(ctx, err)
	}
	turn := TurnRequest{Directory: request.Directory, Prompt: request.Prompt, ThreadID: state.session.ProviderSessionID}
	err = a.client.RunTurn(ctx, turn, hooks)
	return state.finish(ctx, err)
}
