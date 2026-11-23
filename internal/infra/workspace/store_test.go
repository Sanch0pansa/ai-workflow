package workspace

import (
	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"fmt"
)

type testWorkspaceStore struct {
	dir string
	run *run.WorkflowRun
}

func (s *testWorkspaceStore) Directory() string { return s.dir }
func (s *testWorkspaceStore) IDs() (identity.WorkflowID, identity.WorkflowRunID) {
	return "workflow", "run"
}
func (s *testWorkspaceStore) ReadRun(identity.WorkflowRunID) (*run.WorkflowRun, error) {
	return s.run, nil
}
func (s *testWorkspaceStore) ReadArtifact(id identity.ArtifactID) (*artifact.Artifact, error) {
	a, ok := s.run.Artifacts[id]
	if !ok {
		return nil, fmt.Errorf("unknown artifact %q", id)
	}
	return &a, nil
}
