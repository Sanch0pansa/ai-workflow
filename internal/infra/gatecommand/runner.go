// Package gatecommand executes command gates in an attempt workspace.
package gatecommand

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"syscall"

	"ai-workflow/internal/app/gates/command"
)

const defaultOutputLimit = 64 * 1024

type Runner struct{ OutputLimit int }

func (r Runner) Run(ctx context.Context, request command.Command) (command.Result, error) {
	dir, err := resolveWorkingDir(request.Workspace, request.WorkingDir)
	if err != nil {
		return command.Result{}, err
	}
	if request.Executable == "" {
		return command.Result{}, errors.New("empty executable")
	}
	runCtx := ctx
	cancel := func() {}
	if request.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, request.Timeout)
	}
	defer cancel()
	cmd := exec.CommandContext(runCtx, request.Executable, request.Args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	limit := r.OutputLimit
	if limit <= 0 {
		limit = defaultOutputLimit
	}
	stdout := &limitedWriter{remaining: limit}
	stderr := &limitedWriter{remaining: limit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	result := command.Result{Stdout: stdout.buffer.String(), Stderr: stderr.buffer.String()}
	if runCtx.Err() != nil {
		return result, runCtx.Err()
	}
	if err == nil {
		return result, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		status, ok := exitErr.Sys().(syscall.WaitStatus)
		if ok && status.Exited() {
			result.ExitCode = status.ExitStatus()
			return result, nil
		}
	}
	return result, fmt.Errorf("execute command: %w", err)
}

func resolveWorkingDir(workspace, dir string) (string, error) {
	if workspace == "" {
		return "", errors.New("workspace is empty")
	}
	if dir == "" {
		dir = "."
	}
	if !filepath.IsLocal(dir) {
		return "", fmt.Errorf("invalid working directory %q", dir)
	}
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", fmt.Errorf("resolve workspace: %w", err)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, dir))
	if err != nil {
		return "", fmt.Errorf("resolve working directory: %w", err)
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("working directory %q escapes workspace", dir)
	}
	return resolved, nil
}

type limitedWriter struct {
	buffer    bytes.Buffer
	remaining int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) > w.remaining {
		p = p[:w.remaining]
	}
	_, _ = w.buffer.Write(p)
	w.remaining -= len(p)
	return n, nil
}
