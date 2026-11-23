// Package agentstage adapts workflow stage attempts to agent sessions.
package agentstage

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"text/template"
	"time"

	"ai-workflow/internal/agent"
	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/human"
)

// SessionProvider supplies the durable session associated with an attempt.
type SessionProvider interface {
	SessionStoreForAttempt(run.StageAttempt, string) (agent.SessionStore, func(agent.Activity))
}

// AgentStageExecutor builds the stage prompt and runs its durable agent session.
type AgentStageExecutor struct {
	Sessions SessionProvider
	Client   agent.Client
	Provider string
	Answers  human.AnswerReader
	Wait     time.Duration
}

var _ app.StageExecutor = (*AgentStageExecutor)(nil)

//go:embed templates/stage.txt
var stageTemplateText string
var stageTemplate = template.Must(template.New("stage").Parse(stageTemplateText))

func (e *AgentStageExecutor) Execute(ctx context.Context, attempt run.StageAttempt, workspace app.Workspace, inputs app.MaterializedInputs) app.StageExecutionResult {
	sessions, registerActivity := e.Sessions.SessionStoreForAttempt(attempt, e.Provider)
	session, _, err := sessions.LoadSession(ctx)
	if err != nil {
		return app.StageExecutionResult{Status: app.StageExecutionInterrupted, Err: fmt.Errorf("load agent session: %w", err)}
	}
	var prompt bytes.Buffer
	if err := stageTemplate.Execute(&prompt, struct {
		Attempt      run.StageAttempt
		Continuing   bool
		ManifestPath string
	}{attempt, session.ProviderSessionID != "", inputs.ManifestPath}); err != nil {
		return app.StageExecutionResult{Status: app.StageExecutionFailed, Err: fmt.Errorf("render stage prompt: %w", err)}
	}
	stageAgent := agent.New(e.Client, sessions, agent.QuestionHandlerFunc(e.requestAnswer))
	err = stageAgent.Run(ctx, agent.Request{Directory: workspace.Directory, Prompt: prompt.String()}, registerActivity)
	return e.handleSessionResult(ctx, err)
}

func (e *AgentStageExecutor) handleSessionResult(ctx context.Context, err error) app.StageExecutionResult {
	switch {
	case err == nil:
		return app.StageExecutionResult{Status: app.StageExecutionCompleted}
	case errors.Is(err, agent.ErrSessionPersistence):
		return app.StageExecutionResult{Status: app.StageExecutionInterrupted, Err: err}
	case errors.Is(err, agent.ErrHumanAnswerPending):
		return app.StageExecutionResult{Status: app.StageExecutionWaiting, Err: err}
	case ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return app.StageExecutionResult{Status: app.StageExecutionCancelled, Err: err}
	default:
		return app.StageExecutionResult{Status: app.StageExecutionFailed, Err: err}
	}
}

func (e *AgentStageExecutor) requestAnswer(ctx context.Context, question agent.Question) (string, error) {
	answer, found, err := human.Wait(ctx, e.Answers, question.ID, e.Wait, 0)
	if err != nil {
		return "", err
	}
	if !found {
		return "", agent.ErrHumanAnswerPending
	}
	return answer.Text, nil
}
