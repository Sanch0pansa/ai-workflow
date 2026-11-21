package artifact

import (
	"encoding/json"
	"fmt"
)

const MaxContentBytes = 16 << 20

// Validate checks the representation against the declared artifact type.
func (a Artifact) Validate(kind ArtifactType) error {
	if len(a.Content) > MaxContentBytes {
		return fmt.Errorf("artifact content exceeds %d bytes", MaxContentBytes)
	}
	if kind == ArtifactTypeDiff {
		if a.Diff == nil || a.Diff.Workspace == "" || a.Diff.BaselineCommit == "" || a.Diff.Identity.Inode == 0 || a.Content != "" {
			return fmt.Errorf("diff requires workspace, identity and baseline commit without inline content")
		}
		return nil
	}
	if a.Diff != nil {
		return fmt.Errorf("non-diff artifact cannot contain a diff reference")
	}
	if kind == ArtifactTypeJSON && !json.Valid([]byte(a.Content)) {
		return fmt.Errorf("artifact content is not valid JSON")
	}
	return nil
}
