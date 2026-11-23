package workspace

import (
	"context"
	"fmt"

	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
)

func (e *LocalFileWorkspaceManager) PrepareWorkspace(ctx context.Context, attempt run.StageAttempt) (app.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return app.Workspace{}, err
	}
	descriptor, err := e.workspace(attempt)
	return app.Workspace{Directory: descriptor.Directory, Baseline: descriptor.Baseline, Kind: descriptor.Type, Identity: fmt.Sprintf("%d:%d", descriptor.Device, descriptor.Inode)}, err
}

func descriptorFromWorkspace(workspace app.Workspace) (workspaceDescriptor, error) {
	var device, inode uint64
	if _, err := fmt.Sscanf(workspace.Identity, "%d:%d", &device, &inode); err != nil {
		return workspaceDescriptor{}, fmt.Errorf("invalid workspace identity: %w", err)
	}
	return workspaceDescriptor{Directory: workspace.Directory, Baseline: workspace.Baseline, Type: workspace.Kind, Device: device, Inode: inode}, nil
}

func (e *LocalFileWorkspaceManager) MaterializeInputs(ctx context.Context, attempt run.StageAttempt, workspace app.Workspace) (app.MaterializedInputs, error) {
	if err := ctx.Err(); err != nil {
		return app.MaterializedInputs{}, err
	}
	paths, err := prepareWorkspace(workspace.Directory, attempt, e.Store)
	return app.MaterializedInputs{ManifestPath: paths.ManifestPath, Inputs: paths.Inputs, PreviousOutputs: paths.PreviousOutputs, Outputs: paths.Outputs, GateResults: paths.GateResults}, err
}

func (e *LocalFileWorkspaceManager) CollectOutputs(ctx context.Context, attempt run.StageAttempt, workspace app.Workspace, inputs app.MaterializedInputs) (map[identity.PortName]artifact.Artifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	descriptor, err := descriptorFromWorkspace(workspace)
	if err != nil {
		return nil, err
	}
	if err := validateWorkspace(descriptor); err != nil {
		return nil, fmt.Errorf("validate workspace after execution: %w", err)
	}
	paths := manifest{Inputs: inputs.Inputs, PreviousOutputs: inputs.PreviousOutputs, Outputs: inputs.Outputs, GateResults: inputs.GateResults}
	return collectOutputs(workspace.Directory, attempt, paths, workspace.Baseline)
}
