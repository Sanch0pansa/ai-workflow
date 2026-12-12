package workspace

import (
	"context"
	"fmt"
	"os/exec"

	"ai-workflow/internal/domain/artifact"
)

// GateArtifactReader reads the content represented by an output artifact.
type GateArtifactReader struct{}

func (GateArtifactReader) ReadGateArtifact(ctx context.Context, value artifact.Artifact) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if value.Diff == nil {
		return []byte(value.Content), nil
	}
	if err := validateDiffWorkspace(*value.Diff); err != nil {
		return nil, fmt.Errorf("read diff artifact %q: %w", value.ID, err)
	}
	data, err := exec.CommandContext(ctx, "git", "-C", value.Diff.Workspace, "diff", "--binary", value.Diff.BaselineCommit, "--").Output()
	if err != nil {
		return nil, fmt.Errorf("read diff artifact %q: %w", value.ID, err)
	}
	if err := validateDiffWorkspace(*value.Diff); err != nil {
		return nil, fmt.Errorf("read diff artifact %q: %w", value.ID, err)
	}
	return data, nil
}
