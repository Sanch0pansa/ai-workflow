package workspace

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

func gitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func testRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitTest(t, dir, "init", "-q")
	gitTest(t, dir, "config", "user.email", "test@example.test")
	gitTest(t, dir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitTest(t, dir, "add", "tracked.txt")
	gitTest(t, dir, "commit", "-qm", "baseline")
	return dir
}

func workspaceAttempt(kind workflow.WorkspaceType) run.StageAttempt {
	return run.StageAttempt{ID: "attempt", Definition: workflow.StageDefinition{ID: "stage", Workspace: workflow.WorkspaceSpec{Type: kind, Path: "root"}}}
}

func TestWorkspaceModesRestoreAndReuse(t *testing.T) {
	for _, kind := range []workflow.WorkspaceType{workflow.WorkspaceExisting, workflow.WorkspaceTemporary, workflow.WorkspaceGitWorktree} {
		t.Run(string(kind), func(t *testing.T) {
			root, repo := t.TempDir(), testRepo(t)
			attempt := workspaceAttempt(kind)
			bindings := map[string]string{"root": root, "repo": repo}
			if kind == workflow.WorkspaceGitWorktree {
				attempt.Definition.Workspace.Repository = "repo"
			}
			if kind == workflow.WorkspaceExisting {
				bindings["root"] = repo
			}
			e := LocalFileWorkspaceManager{Store: &testWorkspaceStore{dir: t.TempDir()}, Bindings: bindings}
			first, err := e.workspace(attempt)
			if err != nil {
				t.Fatal(err)
			}
			if kind == workflow.WorkspaceExisting && first.Directory != repo {
				t.Fatalf("existing directory = %q", first.Directory)
			}
			restored, err := e.workspace(attempt)
			if err != nil {
				t.Fatal(err)
			}
			if first != restored {
				t.Fatalf("restored = %+v, want %+v", restored, first)
			}
			next := attempt
			next.ID = "next"
			next.PreviousAttemptID = attempt.ID
			reused, err := e.workspace(next)
			if err != nil {
				t.Fatal(err)
			}
			if reused.Directory != first.Directory {
				t.Fatalf("next directory = %q, want %q", reused.Directory, first.Directory)
			}
		})
	}
}

func TestWorkspaceRejectsUnsafeNames(t *testing.T) {
	for _, template := range []string{"../escape", "/absolute", "{unknown}", ".."} {
		t.Run(template, func(t *testing.T) {
			if _, err := workspaceName(template, "run", "stage", "attempt"); err == nil {
				t.Fatal("accepted unsafe template")
			}
		})
	}
	for _, id := range []string{"", "..", "a/b", `a\b`} {
		if _, err := workspaceName("{attempt_id}", "run", "stage", id); err == nil {
			t.Fatalf("accepted unsafe id %q", id)
		}
	}
}

func TestWorkspaceNestedTemplate(t *testing.T) {
	name, err := workspaceName("{run_id}/{stage_id}/{attempt_id}", "run", "stage", "attempt")
	if err != nil || name != filepath.Join("run", "stage", "attempt") {
		t.Fatalf("name = %q, error = %v", name, err)
	}
}

func TestWorkspaceBaselineSurvivesRestore(t *testing.T) {
	repo := testRepo(t)
	attempt := workspaceAttempt(workflow.WorkspaceExisting)
	attempt.Definition.Outputs = map[identity.PortName]identity.ArtifactSpecID{"diff": "changes"}
	attempt.ArtifactSpecs = map[identity.ArtifactSpecID]artifact.ArtifactSpec{"changes": {ID: "changes", Type: artifact.ArtifactTypeDiff}}
	e := LocalFileWorkspaceManager{Store: &testWorkspaceStore{dir: t.TempDir()}, Bindings: map[string]string{"root": repo}}
	first, err := e.workspace(attempt)
	if err != nil {
		t.Fatal(err)
	}
	if first.Baseline != gitTest(t, repo, "rev-parse", "HEAD") {
		t.Fatalf("baseline = %q", first.Baseline)
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "commit", "-qam", "next")
	restored, err := e.workspace(attempt)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Baseline != first.Baseline {
		t.Fatalf("baseline changed: %q", restored.Baseline)
	}
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	if _, err := e.workspace(attempt); err == nil {
		t.Fatal("restored missing workspace")
	}
}

func TestWorkspaceRecoversAfterDescriptorWriteFailure(t *testing.T) {
	for _, kind := range []workflow.WorkspaceType{workflow.WorkspaceTemporary, workflow.WorkspaceGitWorktree} {
		t.Run(string(kind), func(t *testing.T) {
			root, repo := t.TempDir(), testRepo(t)
			attempt := workspaceAttempt(kind)
			if kind == workflow.WorkspaceGitWorktree {
				attempt.Definition.Workspace.Repository = "repo"
				attempt.Definition.Outputs = map[identity.PortName]identity.ArtifactSpecID{"changes": "diff"}
				attempt.ArtifactSpecs = map[identity.ArtifactSpecID]artifact.ArtifactSpec{"diff": {ID: "diff", Type: artifact.ArtifactTypeDiff}}
			}
			e := LocalFileWorkspaceManager{Store: &testWorkspaceStore{dir: t.TempDir()}, Bindings: map[string]string{"root": root, "repo": repo}}
			original, err := e.workspace(attempt)
			if err != nil {
				t.Fatal(err)
			}
			// Intent and ownership marker were durable before publishing the descriptor.
			if err := os.Remove(filepath.Join(e.Store.Directory(), "workspaces", "attempt.json")); err != nil {
				t.Fatal(err)
			}
			restored, err := e.workspace(attempt)
			if err != nil {
				t.Fatal(err)
			}
			if restored != original {
				t.Fatalf("restored = %+v; want %+v", restored, original)
			}
		})
	}
}

func TestWorkspaceRefusesUnownedDirectoryDuringRecovery(t *testing.T) {
	root := t.TempDir()
	e := LocalFileWorkspaceManager{Store: &testWorkspaceStore{dir: t.TempDir()}, Bindings: map[string]string{"root": root}}
	attempt := workspaceAttempt(workflow.WorkspaceTemporary)
	desc, err := e.workspace(attempt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.Store.Directory(), "workspaces", "attempt.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(desc.Directory, workspaceOwnerFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.workspace(attempt); err == nil {
		t.Fatal("accepted directory without marker")
	}
}

func TestWorkspaceRejectsRecoveryWithoutSavedBaseline(t *testing.T) {
	root, repo := t.TempDir(), testRepo(t)
	attempt := workspaceAttempt(workflow.WorkspaceGitWorktree)
	attempt.Definition.Workspace.Repository = "repo"
	attempt.Definition.Outputs = map[identity.PortName]identity.ArtifactSpecID{"changes": "diff"}
	attempt.ArtifactSpecs = map[identity.ArtifactSpecID]artifact.ArtifactSpec{"diff": {ID: "diff", Type: artifact.ArtifactTypeDiff}}
	e := LocalFileWorkspaceManager{Store: &testWorkspaceStore{dir: t.TempDir()}, Bindings: map[string]string{"root": root, "repo": repo}}
	descriptor, err := e.workspace(attempt)
	if err != nil {
		t.Fatal(err)
	}
	descriptorPath := filepath.Join(e.Store.Directory(), "workspaces", "attempt.json")
	intentPath := descriptorPath + ".intent"
	data, err := os.ReadFile(intentPath)
	if err != nil {
		t.Fatal(err)
	}
	var intent workspaceIntent
	if err := json.Unmarshal(data, &intent); err != nil {
		t.Fatal(err)
	}
	intent.Descriptor = nil
	if err := writeWorkspaceIntent(intentPath, intent, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(descriptorPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(descriptor.Directory, "tracked.txt"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitTest(t, descriptor.Directory, "commit", "-qam", "changed")
	if _, err := e.workspace(attempt); err == nil || !strings.Contains(err.Error(), "baseline") {
		t.Fatalf("expected explicit baseline error, got %v", err)
	}
}

func TestDefaultWorkspaceAndLegacyDescriptorRestore(t *testing.T) {
	stateDir := t.TempDir()
	manager := LocalFileWorkspaceManager{Store: &testWorkspaceStore{dir: stateDir}}
	attempt := run.StageAttempt{ID: "attempt"}
	descriptor, err := manager.workspace(attempt)
	if err != nil {
		t.Fatal(err)
	}
	if descriptor.Type != workflow.WorkspaceAttemptDirectory || descriptor.Directory != filepath.Join(stateDir, "attempts", "attempt") {
		t.Fatalf("default workspace = %+v", descriptor)
	}
	// Snapshots produced before the default type was made explicit used "legacy".
	descriptor.Type = "legacy"
	data, err := json.Marshal(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.workspaceDescriptorPath(attempt.ID), data, 0600); err != nil {
		t.Fatal(err)
	}
	restored, err := manager.workspace(attempt)
	if err != nil || restored != descriptor {
		t.Fatalf("restored = %+v, error = %v", restored, err)
	}
	next := run.StageAttempt{ID: "next", PreviousAttemptID: attempt.ID}
	reused, err := manager.workspace(next)
	if err != nil || reused.Directory != descriptor.Directory {
		t.Fatalf("reused = %+v, error = %v", reused, err)
	}
}
