// Package human implements a gate whose verdict comes from a person.
package human

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
)

type Output struct {
	Port    identity.PortName
	Content string
}
type Question struct {
	CheckID   identity.GateCheckID
	RunID     identity.WorkflowRunID
	StageID   identity.StageID
	AttemptID identity.StageAttemptID
	GateID    identity.GateID
	Prompt    string
	Outputs   []Output
	Choices   []string
}
type Answer struct {
	Decision string
	Comment  string
}

// QuestionService must create a question idempotently for its check ID.
type QuestionService interface {
	Ask(context.Context, Question) (string, error)
	Wait(context.Context, string, time.Duration) (Answer, bool, error)
}
type Executor struct {
	Questions QuestionService
	Artifacts app.GateArtifactReader
	Wait      time.Duration
}

func (e Executor) Execute(ctx context.Context, request app.GateRequest) (app.GateExecution, error) {
	if e.Questions == nil || e.Artifacts == nil {
		return app.GateExecution{}, errors.New("question service and artifact reader are required")
	}
	id := request.Continuation
	if id == "" {
		question := Question{CheckID: request.CheckID, RunID: request.RunID, StageID: request.StageID, AttemptID: request.AttemptID, GateID: request.Gate.ID, Prompt: request.Gate.Config.Prompt, Choices: []string{"approve", "reject"}}
		for _, output := range request.Outputs {
			data, err := e.Artifacts.ReadGateArtifact(ctx, output.Artifact)
			if err != nil {
				return app.GateExecution{}, fmt.Errorf("read output %q: %w", output.Port, err)
			}
			question.Outputs = append(question.Outputs, Output{Port: output.Port, Content: string(data)})
		}
		var err error
		id, err = e.Questions.Ask(ctx, question)
		if err != nil {
			return app.GateExecution{}, err
		}
		if strings.TrimSpace(id) == "" {
			return app.GateExecution{}, errors.New("question ID is empty")
		}
	}
	answer, found, err := e.Questions.Wait(ctx, id, e.Wait)
	if err != nil {
		return app.GateExecution{}, err
	}
	if !found {
		return app.GateExecution{Status: run.GateStatusPending, Continuation: id}, nil
	}
	var status run.GateStatus
	switch answer.Decision {
	case "approve":
		status = run.GateStatusApproved
	case "reject":
		status = run.GateStatusRejected
	default:
		return app.GateExecution{}, fmt.Errorf("invalid human decision %q", answer.Decision)
	}
	return app.GateExecution{Status: status, Content: answer.Comment}, nil
}
