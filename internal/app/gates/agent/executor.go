// Package agent implements a review gate using an isolated review session.
package agent

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"text/template"

	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
)

type ReviewRequest struct {
	Prompt, Directory, Continuation string
	AttemptID                       identity.StageAttemptID
}
type ReviewResponse struct {
	Text, Continuation string
	Pending            bool
}
type ReviewSession interface {
	RunOrResume(context.Context, identity.GateCheckID, ReviewRequest) (ReviewResponse, error)
}
type Executor struct {
	Reviews   ReviewSession
	Artifacts app.GateArtifactReader
}

//go:embed templates/review.txt
var reviewText string
var reviewTemplate = template.Must(template.New("review").Parse(reviewText))

type material struct {
	Port    identity.PortName
	Content string
}

func (e Executor) Execute(ctx context.Context, request app.GateRequest) (app.GateExecution, error) {
	if request.Gate.Config.PromptTemplate != "" && request.Gate.Config.PromptTemplate != "code-review" {
		return app.GateExecution{}, fmt.Errorf("unknown review prompt template %q", request.Gate.Config.PromptTemplate)
	}
	if e.Reviews == nil || e.Artifacts == nil {
		return app.GateExecution{}, errors.New("review session and artifact reader are required")
	}
	materials := make([]material, 0, len(request.Outputs))
	for _, output := range request.Outputs {
		data, err := e.Artifacts.ReadGateArtifact(ctx, output.Artifact)
		if err != nil {
			return app.GateExecution{}, fmt.Errorf("read output %q: %w", output.Port, err)
		}
		materials = append(materials, material{Port: output.Port, Content: string(data)})
	}
	var prompt bytes.Buffer
	err := reviewTemplate.Execute(&prompt, struct {
		Instruction string
		Materials   []material
	}{request.Gate.Config.Prompt, materials})
	if err != nil {
		return app.GateExecution{}, fmt.Errorf("render review prompt: %w", err)
	}
	response, err := e.Reviews.RunOrResume(ctx, request.CheckID, ReviewRequest{Prompt: prompt.String(), Directory: request.Workspace.Directory, Continuation: request.Continuation, AttemptID: request.AttemptID})
	if err != nil {
		return app.GateExecution{}, err
	}
	if response.Pending {
		if response.Continuation == "" {
			return app.GateExecution{}, errors.New("pending review has no continuation")
		}
		return app.GateExecution{Status: run.GateStatusPending, Continuation: response.Continuation}, nil
	}
	return parseResponse(response.Text)
}

func parseResponse(text string) (app.GateExecution, error) {
	var response struct {
		Decision string `json:"decision"`
		Comment  string `json:"comment"`
	}
	decoder := json.NewDecoder(bytes.NewBufferString(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&response); err != nil {
		return app.GateExecution{}, fmt.Errorf("invalid review response: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return app.GateExecution{}, errors.New("invalid trailing review response")
	}
	var status run.GateStatus
	switch response.Decision {
	case "approve":
		status = run.GateStatusApproved
	case "reject":
		status = run.GateStatusRejected
	default:
		return app.GateExecution{}, fmt.Errorf("invalid review decision %q", response.Decision)
	}
	return app.GateExecution{Status: status, Content: response.Comment}, nil
}
