package workflow

import (
	"ai-workflow/internal/domain/identity"
	"testing"
)

func TestWorkspaceValidation(t *testing.T) {
	tests := []struct {
		name  string
		spec  WorkspaceSpec
		valid bool
	}{
		{"attempt directory", WorkspaceSpec{}, true},
		{"existing", WorkspaceSpec{Type: WorkspaceExisting, Path: "project"}, true},
		{"temporary", WorkspaceSpec{Type: WorkspaceTemporary, Path: "root", Template: "{attempt_id}"}, true},
		{"worktree", WorkspaceSpec{Type: WorkspaceGitWorktree, Path: "root", Repository: "repo"}, true},
		{"missing binding", WorkspaceSpec{Type: WorkspaceExisting}, false},
		{"incompatible binding", WorkspaceSpec{Type: WorkspaceTemporary, Path: "root", Repository: "repo"}, false},
		{"unknown", WorkspaceSpec{Type: "remote"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.spec.validate() == nil; got != tt.valid {
				t.Fatalf("valid = %v, want %v", got, tt.valid)
			}
		})
	}
}

func TestStageFingerprintIncludesExecutionConfiguration(t *testing.T) {
	w := &Workflow{StageDefinitions: map[identity.StageID]StageDefinition{"stage": {}}}
	before := w.StageFingerprint("design")
	// Use any stage in the fixture to avoid depending on its name.
	for id, stage := range w.StageDefinitions {
		before = w.StageFingerprint(id)
		stage.Prompt = "new instructions"
		stage.OutputPaths = map[identity.PortName]string{"result": "out.md"}
		w.StageDefinitions[id] = stage
		if w.StageFingerprint(id) == before {
			t.Fatal("execution configuration did not change fingerprint")
		}
		break
	}
}
