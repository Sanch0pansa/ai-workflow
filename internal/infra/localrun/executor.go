package localrun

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
	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/human"
)

type StageExecutor struct {
	Store    *Store
	Runner   agent.Runner
	Answers  human.AnswerReader
	Wait     time.Duration
	Bindings map[string]string
}

//go:embed templates/stage.txt
var stageTemplateText string
var stageTemplate = template.Must(template.New("stage").Parse(stageTemplateText))

func (e *StageExecutor) Execute(ctx context.Context, attempt run.StageAttempt) (map[identity.PortName]artifact.Artifact, error) {
	workspace, err := e.PrepareWorkspace(ctx, attempt)
	if err != nil {
		return nil, err
	}
	inputs, err := e.MaterializeInputs(ctx, attempt, workspace)
	if err != nil {
		return nil, err
	}
	if err := e.ExecutePrepared(ctx, attempt, workspace); err != nil {
		return nil, err
	}
	return e.CollectOutputs(ctx, attempt, workspace, inputs)
}

func (e *StageExecutor) ExecutePrepared(ctx context.Context, attempt run.StageAttempt, workspace app.Workspace) error {
	active, _ := e.Store.attemptState(attempt)
	var prompt bytes.Buffer
	if err := stageTemplate.Execute(&prompt, struct {
		Attempt    run.StageAttempt
		Continuing bool
	}{attempt, active.ThreadID != ""}); err != nil {
		return fmt.Errorf("render stage prompt: %w", err)
	}
	sessions := &sessionStore{store: e.Store, active: active}
	runner := agent.SessionAgent{Runner: e.Runner, Store: sessions, Questions: agent.QuestionHandlerFunc(e.requestAnswer)}
	err := runner.Run(ctx, agent.Request{Directory: workspace.Directory, Prompt: prompt.String()}, sessions.recordActivity)
	if errors.Is(err, agent.ErrSessionPersistence) {
		return err
	}
	if errors.Is(err, agent.ErrHumanAnswerPending) {
		return errors.Join(app.ErrStageWaiting, err)
	}
	return err
}

func (e *StageExecutor) requestAnswer(ctx context.Context, question agent.Question) (string, error) {
	answer, found, err := human.Wait(ctx, e.Answers, question.ID, e.Wait, 0)
	if err != nil {
		return "", err
	}
	if !found {
		return "", agent.ErrHumanAnswerPending
	}
	return answer.Text, nil
}
