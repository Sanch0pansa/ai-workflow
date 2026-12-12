package workflow

import (
	"ai-workflow/internal/domain/identity"
)

type GateType string

const (
	GateTypeCmd   GateType = "cmd"
	GateTypeHuman GateType = "human"
	GateTypeAgent GateType = "agent"
)

// Gate checks selected output ports. Every declared gate is required.
type Gate struct {
	ID          identity.GateID     `json:"id" yaml:"-"`
	Type        GateType            `json:"type" yaml:"type"`
	Name        string              `json:"name" yaml:"name"`
	OutputPorts []identity.PortName `json:"output_ports" yaml:"output_ports"`
	DependsOn   []identity.GateID   `json:"depends_on,omitempty" yaml:"depends_on,omitempty"`
	Config      GateConfig          `json:"config,omitzero" yaml:"config,omitempty"`
	Params      map[string]string   `json:"params,omitempty" yaml:"params,omitempty"`
}

// GateConfig contains the configuration shared by the supported gate types.
type GateConfig struct {
	Executable     string   `json:"executable,omitempty" yaml:"executable,omitempty"`
	Args           []string `json:"args,omitempty" yaml:"args,omitempty"`
	WorkingDir     string   `json:"working_dir,omitempty" yaml:"working_dir,omitempty"`
	Timeout        string   `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	Prompt         string   `json:"prompt,omitempty" yaml:"prompt,omitempty"`
	PromptTemplate string   `json:"prompt_template,omitempty" yaml:"prompt_template,omitempty"`
}
