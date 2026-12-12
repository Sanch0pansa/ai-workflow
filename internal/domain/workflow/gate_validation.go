package workflow

import (
	"fmt"
	"strings"
	"time"

	"ai-workflow/internal/domain/identity"
)

func (g Gate) validate(outputs map[identity.PortName]identity.ArtifactSpecID) error {
	if err := g.validateType(); err != nil {
		return err
	}
	if err := g.validateConfig(); err != nil {
		return err
	}
	return g.validateOutputPorts(outputs)
}

func (g Gate) validateType() error {
	switch g.Type {
	case GateTypeCmd, GateTypeHuman, GateTypeAgent:
		return nil
	default:
		return fmt.Errorf("unknown gate type %q", g.Type)
	}
}

func (g Gate) validateOutputPorts(outputs map[identity.PortName]identity.ArtifactSpecID) error {
	if len(g.OutputPorts) == 0 {
		return fmt.Errorf("at least one output port is required")
	}
	seen := map[identity.PortName]bool{}
	for _, port := range g.OutputPorts {
		_, exists := outputs[port]
		if !exists {
			return fmt.Errorf("unknown output port %q", port)
		}
		if seen[port] {
			return fmt.Errorf("duplicate output port %q", port)
		}
		seen[port] = true
	}
	return nil
}

func (g Gate) validateConfig() error {
	c := g.Config
	if c.Timeout != "" {
		timeout, err := time.ParseDuration(c.Timeout)
		if err != nil || timeout <= 0 {
			return fmt.Errorf("timeout must be a positive duration")
		}
	}
	if c.WorkingDir != "" {
		if err := validateRelativePath(c.WorkingDir); err != nil {
			return fmt.Errorf("working directory: %w", err)
		}
	}
	switch g.Type {
	case GateTypeCmd:
		if strings.TrimSpace(c.Executable) == "" {
			return fmt.Errorf("command executable is required")
		}
		if c.Prompt != "" || c.PromptTemplate != "" {
			return fmt.Errorf("command gate forbids prompt fields")
		}
	case GateTypeHuman:
		if c.Executable != "" || len(c.Args) > 0 || c.WorkingDir != "" || c.Timeout != "" || c.PromptTemplate != "" {
			return fmt.Errorf("human gate forbids command and template fields")
		}
	case GateTypeAgent:
		if c.Executable != "" || len(c.Args) > 0 || c.WorkingDir != "" || c.Timeout != "" {
			return fmt.Errorf("agent gate forbids command fields")
		}
		if c.Prompt != "" && c.PromptTemplate != "" {
			return fmt.Errorf("agent gate cannot specify both prompt and prompt template")
		}
	}
	return nil
}
