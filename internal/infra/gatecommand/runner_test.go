package gatecommand

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-workflow/internal/app/gates/command"
)

func TestRunnerOutcomesAndOutputLimit(t *testing.T) {
	workspace := t.TempDir()
	runner := Runner{OutputLimit: 3}
	result, err := runner.Run(context.Background(), command.Command{Workspace: workspace, Executable: "sh", Args: []string{"-c", "printf abcdef; printf xyz123 >&2; exit 7"}})
	if err != nil || result.ExitCode != 7 || result.Stdout != "abc" || result.Stderr != "xyz" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	_, err = runner.Run(context.Background(), command.Command{Workspace: workspace, Executable: "missing-gate-executable"})
	if err == nil {
		t.Fatal("expected start error")
	}
	_, err = runner.Run(context.Background(), command.Command{Workspace: workspace, Executable: "sh", Args: []string{"-c", "sleep 10"}, Timeout: 20 * time.Millisecond})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = runner.Run(ctx, command.Command{Workspace: workspace, Executable: "sh"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestRunnerRejectsEscapingWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"../outside", "outside"} {
		_, err := (Runner{}).Run(context.Background(), command.Command{Workspace: root, WorkingDir: dir, Executable: "true"})
		if err == nil || !strings.Contains(err.Error(), "working directory") {
			t.Fatalf("directory %q: %v", dir, err)
		}
	}
}
