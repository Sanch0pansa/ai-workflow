package command

import (
	"context"
	"errors"
	"testing"
	"time"

	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

type runnerFunc func(context.Context, Command) (Result, error)

func (f runnerFunc) Run(ctx context.Context, cmd Command) (Result, error) { return f(ctx, cmd) }

func TestExecutorMapsCommandOutcomes(t *testing.T) {
	tests := []struct {
		name   string
		result Result
		err    error
		status run.GateStatus
	}{
		{name: "success", status: run.GateStatusApproved},
		{name: "exit", result: Result{ExitCode: 1}, status: run.GateStatusRejected},
		{name: "timeout", err: context.DeadlineExceeded, status: run.GateStatusError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor := Executor{Runner: runnerFunc(func(_ context.Context, cmd Command) (Result, error) {
				if cmd.Executable != "go" || len(cmd.Args) != 1 || cmd.Args[0] != "test" || cmd.Workspace != "/workspace" || cmd.WorkingDir != "src" || cmd.Timeout != time.Second {
					t.Fatalf("command: %+v", cmd)
				}
				return tt.result, tt.err
			})}
			request := app.GateRequest{Workspace: app.Workspace{Directory: "/workspace"}, Gate: workflow.Gate{Config: workflow.GateConfig{Executable: "go", Args: []string{"test"}, WorkingDir: "src", Timeout: "1s"}}}
			result, err := executor.Execute(context.Background(), request)
			if err != nil || result.Status != tt.status {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}
}

func TestExecutorReturnsCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	executor := Executor{Runner: runnerFunc(func(context.Context, Command) (Result, error) { return Result{}, context.Canceled })}
	_, err := executor.Execute(ctx, app.GateRequest{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
