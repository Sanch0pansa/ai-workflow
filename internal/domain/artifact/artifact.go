// Package artifact describes expected artifacts and concrete results.
package artifact

import "ai-workflow/internal/domain/identity"

type ArtifactType string

const (
	ArtifactTypeMD   ArtifactType = "md"
	ArtifactTypeDiff ArtifactType = "diff"
	ArtifactTypeJSON ArtifactType = "json"
	ArtifactTypeCode ArtifactType = "code"
)

// ArtifactSpec describes an expected result, not a particular version of it.
type ArtifactSpec struct {
	ID   identity.ArtifactSpecID `json:"id" yaml:"-"`
	Type ArtifactType            `json:"type" yaml:"type"`
}

// Artifact identifies a result. Diff refers to a workspace whose contents can change.
// Producer fields identify the originating run and attempt, when known.
// Imported artifacts can retain the producer fields from a previous run.
type Artifact struct {
	ID                identity.ArtifactID     `json:"id" yaml:"id"`
	ArtifactSpecID    identity.ArtifactSpecID `json:"artifact_spec_id" yaml:"artifact_spec_id"`
	Content           string                  `json:"content" yaml:"content"`
	Diff              *DiffReference          `json:"diff,omitempty" yaml:"diff,omitempty"`
	ProducerRunID     identity.WorkflowRunID  `json:"producer_run_id,omitempty" yaml:"producer_run_id,omitempty"`
	ProducerAttemptID identity.StageAttemptID `json:"producer_attempt_id,omitempty" yaml:"producer_attempt_id,omitempty"`
}

// DiffReference identifies the workspace and commit used to compute a diff on demand.
type DiffReference struct {
	Workspace      string            `json:"workspace" yaml:"workspace"`
	BaselineCommit string            `json:"baseline_commit" yaml:"baseline_commit"`
	Identity       WorkspaceIdentity `json:"identity" yaml:"identity"`
}

// WorkspaceIdentity detects replacement of the referenced local directory.
type WorkspaceIdentity struct {
	Device uint64 `json:"device" yaml:"device"`
	Inode  uint64 `json:"inode" yaml:"inode"`
}
