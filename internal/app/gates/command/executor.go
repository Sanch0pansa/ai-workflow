package command

import (
	"context"
	"fmt"
	"time"

	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/run"
)

// Command describes an executable invocation in the attempt workspace.
type Command struct {
	Executable string
	Args       []string
	Workspace  string
	WorkingDir string
	Timeout    time.Duration
}

type Result struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

type CommandRunner interface {
	Run(context.Context, Command) (Result, error)
}

type Executor struct{ Runner CommandRunner }

func (e Executor) Execute(ctx context.Context, request app.GateRequest) (app.GateExecution, error) {
	if e.Runner == nil {
		return app.GateExecution{}, fmt.Errorf("command runner is not configured")
	}
	config := request.Gate.Config
	var timeout time.Duration
	var err error
	if config.Timeout != "" {
		timeout, err = time.ParseDuration(config.Timeout)
		if err != nil || timeout <= 0 {
			return app.GateExecution{}, fmt.Errorf("invalid command timeout %q", config.Timeout)
		}
	}
	result, err := e.Runner.Run(ctx, Command{Executable: config.Executable, Args: append([]string(nil), config.Args...), Workspace: request.Workspace.Directory, WorkingDir: config.WorkingDir, Timeout: timeout})
	if ctx.Err() != nil {
		return app.GateExecution{}, ctx.Err()
	}
	if err != nil {
		return app.GateExecution{Status: run.GateStatusError, Content: err.Error()}, nil
	}
	status := run.GateStatusApproved
	if result.ExitCode != 0 {
		status = run.GateStatusRejected
	}
	return app.GateExecution{Status: status, Content: formatOutput(result)}, nil
}

func formatOutput(result Result) string {
	return fmt.Sprintf("exit code: %d\nstdout:\n%s\nstderr:\n%s", result.ExitCode, result.Stdout, result.Stderr)
}
