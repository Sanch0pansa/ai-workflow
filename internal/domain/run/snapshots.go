package run

import (
	"maps"
	"slices"

	"ai-workflow/internal/domain/workflow"
)

// Snapshot returns a copy that an executor can use independently of the run.
func (a StageAttempt) Snapshot() StageAttempt {
	return cloneAttempt(a)
}

func cloneFeedback(value Feedback) Feedback {
	value.GateResults = slices.Clone(value.GateResults)
	return value
}

func cloneAttempt(value StageAttempt) StageAttempt {
	value.Definition = cloneDefinition(value.Definition)
	value.ArtifactSpecs = maps.Clone(value.ArtifactSpecs)
	value.Inputs = maps.Clone(value.Inputs)
	value.PreviousOutputs = maps.Clone(value.PreviousOutputs)
	value.Outputs = maps.Clone(value.Outputs)
	value.Feedback = cloneFeedback(value.Feedback)
	value.GateWaves = slices.Clone(value.GateWaves)
	for i := range value.GateWaves {
		value.GateWaves[i].Checks = slices.Clone(value.GateWaves[i].Checks)
	}
	value.GateResults = slices.Clone(value.GateResults)
	for i := range value.GateResults {
		value.GateResults[i].ArtifactIDs = slices.Clone(value.GateResults[i].ArtifactIDs)
	}
	return value
}

func cloneDefinition(value workflow.StageDefinition) workflow.StageDefinition {
	value.Inputs = maps.Clone(value.Inputs)
	value.Outputs = maps.Clone(value.Outputs)
	value.OutputPaths = maps.Clone(value.OutputPaths)
	value.AllowedRevisits = slices.Clone(value.AllowedRevisits)
	value.Gates = maps.Clone(value.Gates)
	for id, gate := range value.Gates {
		gate.OutputPorts = slices.Clone(gate.OutputPorts)
		gate.DependsOn = slices.Clone(gate.DependsOn)
		gate.Config.Args = slices.Clone(gate.Config.Args)
		gate.Params = maps.Clone(gate.Params)
		value.Gates[id] = gate
	}
	return value
}
