package workflow

import "maps"

// ValidateSaved permits inspection of definitions saved before command gates
// acquired structured configuration. Normal validation still prevents their
// execution until an executable is configured.
func (w *Workflow) ValidateSaved() error {
	if w == nil {
		return w.Validate()
	}
	saved := *w
	saved.StageDefinitions = maps.Clone(w.StageDefinitions)
	for stageID, stage := range saved.StageDefinitions {
		stage.Gates = maps.Clone(stage.Gates)
		for gateID, gate := range stage.Gates {
			if gate.Type == GateTypeCmd && gate.Config.Executable == "" && len(gate.Config.Args) == 0 && gate.Config.WorkingDir == "" && gate.Config.Timeout == "" && gate.Config.Prompt == "" && gate.Config.PromptTemplate == "" {
				gate.Config.Executable = "legacy-unconfigured"
				stage.Gates[gateID] = gate
			}
		}
		saved.StageDefinitions[stageID] = stage
	}
	return saved.Validate()
}
