package workflow_test

import (
	"reflect"
	"testing"

	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/workflow"
	"gopkg.in/yaml.v3"
)

func TestGateGraphValidation(t *testing.T) {
	cases := map[string][]identity.GateID{
		"empty": {""}, "unknown": {"missing"}, "self": {"review"}, "duplicate": {"other", "other"},
	}
	for name, dependencies := range cases {
		t.Run(name, func(t *testing.T) {
			w := definition()
			gates := w.StageDefinitions["second"].Gates
			gates["other"] = workflow.Gate{ID: "other", Type: workflow.GateTypeHuman, OutputPorts: []identity.PortName{"result"}}
			gate := gates["review"]
			gate.DependsOn = dependencies
			gates["review"] = gate
			if err := w.Validate(); err == nil {
				t.Fatal("invalid dependency accepted")
			}
		})
	}
	w := definition()
	gates := w.StageDefinitions["second"].Gates
	gates["other"] = workflow.Gate{ID: "other", Type: workflow.GateTypeHuman, OutputPorts: []identity.PortName{"result"}, DependsOn: []identity.GateID{"review"}}
	gate := gates["review"]
	gate.DependsOn = []identity.GateID{"other"}
	gates["review"] = gate
	if err := w.Validate(); err == nil {
		t.Fatal("cycle accepted")
	}
}

func TestGateFingerprintNormalizesDependencies(t *testing.T) {
	w := definition()
	gates := w.StageDefinitions["second"].Gates
	gate := gates["review"]
	gate.DependsOn = []identity.GateID{"b", "a"}
	gates["review"] = gate
	first := w.StageFingerprint("second")
	if !reflect.DeepEqual(gates["review"].DependsOn, []identity.GateID{"b", "a"}) {
		t.Fatal("fingerprint mutated dependencies")
	}
	gate.DependsOn = []identity.GateID{"a", "b"}
	gates["review"] = gate
	if first != w.StageFingerprint("second") {
		t.Fatal("dependency order affected fingerprint")
	}
}

func TestGateConfigYAML(t *testing.T) {
	var gate workflow.Gate
	if err := yaml.Unmarshal([]byte("type: cmd\noutput_ports: [result]\ndepends_on: [lint]\nconfig:\n  executable: go\n  args: [test, ./...]\n  timeout: 2m\n"), &gate); err != nil {
		t.Fatal(err)
	}
	if gate.Config.Executable != "go" || !reflect.DeepEqual(gate.Config.Args, []string{"test", "./..."}) || !reflect.DeepEqual(gate.DependsOn, []identity.GateID{"lint"}) {
		t.Fatalf("unexpected gate: %+v", gate)
	}
}

func TestInvalidGateConfigs(t *testing.T) {
	cases := []workflow.GateConfig{{}, {Executable: "go", Timeout: "0s"}, {Executable: "go", WorkingDir: "../outside"}, {Executable: "go", Prompt: "review"}}
	for _, config := range cases {
		w := definition()
		gate := w.StageDefinitions["second"].Gates["review"]
		gate.Type = workflow.GateTypeCmd
		gate.Config = config
		w.StageDefinitions["second"].Gates["review"] = gate
		if err := w.Validate(); err == nil {
			t.Errorf("invalid config accepted: %+v", config)
		}
	}
}
