package runstore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

func TestOpenLegacyCommandGateForInspection(t *testing.T) {
	w := &workflow.Workflow{ID: "workflow", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {ID: "doc", Type: artifact.ArtifactTypeMD}},
		StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {ID: "stage", Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}, Gates: map[identity.GateID]workflow.Gate{"test": {ID: "test", Type: workflow.GateTypeCmd, OutputPorts: []identity.PortName{"out"}}}}},
		Outputs:          map[identity.PortName]workflow.PortRef{"out": {StageID: "stage", Port: "out"}}}
	data, err := json.Marshal(snapshot{Workflow: w, Run: &run.WorkflowRun{ID: "run"}, RunID: "run"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenLocalFileRunStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := store.ReadDeclaration("workflow")
	if err != nil {
		t.Fatal(err)
	}
	if restored.StageDefinitions["stage"].Gates["test"].Config.Executable != "" {
		t.Fatal("opening changed saved command")
	}
	if err := restored.Validate(); err == nil {
		t.Fatal("unconfigured command is executable")
	}
	if _, err := run.NewWorkflowRun("new", restored, nil); err == nil {
		t.Fatal("new run accepted unconfigured command")
	}
}

func TestOpenRejectsOtherInvalidCommandConfiguration(t *testing.T) {
	w := &workflow.Workflow{ID: "workflow", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {ID: "doc", Type: artifact.ArtifactTypeMD}}, StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {ID: "stage", Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}, Gates: map[identity.GateID]workflow.Gate{"test": {ID: "test", Type: workflow.GateTypeCmd, OutputPorts: []identity.PortName{"out"}, Config: workflow.GateConfig{Timeout: "invalid"}}}}}, Outputs: map[identity.PortName]workflow.PortRef{"out": {StageID: "stage", Port: "out"}}}
	data, err := json.Marshal(snapshot{Workflow: w, Run: &run.WorkflowRun{ID: "run"}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLocalFileRunStore(dir); err == nil {
		t.Fatal("invalid saved configuration accepted")
	}
}
