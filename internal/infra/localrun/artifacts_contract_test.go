package localrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

func TestMaterializeManifestAndConflict(t *testing.T) {
	dir := t.TempDir()
	a := artifact.Artifact{ID: "input", ArtifactSpecID: "doc", Content: "input contents"}
	store := &Store{dir: t.TempDir(), state: snapshot{Run: &run.WorkflowRun{Artifacts: map[identity.ArtifactID]artifact.Artifact{a.ID: a}}}}
	attempt := run.StageAttempt{ID: "attempt", Inputs: map[identity.PortName]identity.ArtifactID{"task": a.ID}, ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {ID: "doc", Type: artifact.ArtifactTypeMD}}, Definition: workflow.StageDefinition{InputDir: "inbox"}}
	paths, err := prepareWorkspace(dir, attempt, store)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, paths.Inputs["task"]))
	if err != nil || string(data) != a.Content {
		t.Fatalf("input = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "inbox", "attempt", "manifest.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareWorkspace(dir, attempt, store); err != nil {
		t.Fatalf("idempotent restore: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, paths.Inputs["task"]), []byte("user data"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareWorkspace(dir, attempt, store); err == nil {
		t.Fatal("overwrote input")
	}
	data, _ = os.ReadFile(filepath.Join(dir, paths.Inputs["task"]))
	if string(data) != "user data" {
		t.Fatal("changed user data")
	}
}

func TestCollectOutputsFirstMatchAndJSON(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"a.json": `{"first":true}`, "b.json": `{"second":true}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	attempt := run.StageAttempt{Definition: workflow.StageDefinition{Outputs: map[identity.PortName]identity.ArtifactSpecID{"result": "json"}, OutputPaths: map[identity.PortName]string{"result": "*.json"}}, ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"json": {ID: "json", Type: artifact.ArtifactTypeJSON}}}
	paths := manifest{Outputs: map[identity.PortName]string{"result": "*.json"}}
	outputs, err := collectOutputs(dir, attempt, paths, "")
	if err != nil {
		t.Fatal(err)
	}
	if outputs["result"].Content != `{"first":true}` {
		t.Fatalf("selected %q", outputs["result"].Content)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := collectOutputs(dir, attempt, paths, ""); err == nil {
		t.Fatal("accepted invalid JSON")
	}
	attempt.Definition.OutputPaths["result"] = "missing*.json"
	if _, err := collectOutputs(dir, attempt, paths, ""); err == nil {
		t.Fatal("accepted missing output")
	}
}

func TestDiffArtifactIncludesTrackedChanges(t *testing.T) {
	repo := testRepo(t)
	baseline := gitTest(t, repo, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("committed change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "commit", "-qam", "change")
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("unstaged change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "staged.txt"), []byte("staged change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitTest(t, repo, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("not included\n"), 0600); err != nil {
		t.Fatal(err)
	}
	workspaceIdentity, err := identifyDiffWorkspace(repo)
	if err != nil {
		t.Fatal(err)
	}
	a := artifact.Artifact{ID: "diff", ArtifactSpecID: "changes", Diff: &artifact.DiffReference{Workspace: repo, BaselineCommit: baseline, Identity: workspaceIdentity}}
	store := &Store{dir: t.TempDir(), state: snapshot{Run: &run.WorkflowRun{Artifacts: map[identity.ArtifactID]artifact.Artifact{a.ID: a}}}}
	attempt := run.StageAttempt{ID: "attempt", Inputs: map[identity.PortName]identity.ArtifactID{"changes": a.ID}, ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"changes": {ID: "changes", Type: artifact.ArtifactTypeDiff}}}
	target := t.TempDir()
	paths, err := prepareWorkspace(target, attempt, store)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(target, paths.Inputs["changes"]))
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"unstaged change", "staged change"} {
		if !strings.Contains(string(data), expected) {
			t.Fatalf("diff lacks %q: %s", expected, data)
		}
	}
	if strings.Contains(string(data), "untracked.txt") {
		t.Fatalf("diff contains untracked file: %s", data)
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("later change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	resumed, err := prepareWorkspace(target, attempt, store)
	if err != nil {
		t.Fatalf("resume after source changed: %v", err)
	}
	resumedData, err := os.ReadFile(filepath.Join(target, resumed.Inputs["changes"]))
	if err != nil || string(resumedData) != string(data) {
		t.Fatalf("materialized input changed: %q, %v", resumedData, err)
	}
}

func TestDiffRejectsReplacedWorkspace(t *testing.T) {
	repo := testRepo(t)
	baseline := gitTest(t, repo, "rev-parse", "HEAD")
	identity, err := identifyDiffWorkspace(repo)
	if err != nil {
		t.Fatal(err)
	}
	ref := artifact.DiffReference{Workspace: repo, BaselineCommit: baseline, Identity: identity}
	moved := repo + "-original"
	if err := os.Rename(repo, moved); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Rename(moved, repo) })
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	if err := validateDiffWorkspace(ref); err == nil {
		t.Fatal("accepted replaced workspace")
	}
}
