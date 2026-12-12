package workflow

import (
	"ai-workflow/internal/domain/identity"
	"fmt"
)

func (s StageDefinition) validateGateGraph() error {
	for id, gate := range s.Gates {
		seen := map[identity.GateID]bool{}
		for _, dependency := range gate.DependsOn {
			if dependency == "" {
				return fmt.Errorf("gate %q: dependency must not be empty", id)
			}
			if dependency == id {
				return fmt.Errorf("gate %q: self dependency", id)
			}
			if seen[dependency] {
				return fmt.Errorf("gate %q: duplicate dependency %q", id, dependency)
			}
			if _, exists := s.Gates[dependency]; !exists {
				return fmt.Errorf("gate %q: unknown dependency %q", id, dependency)
			}
			seen[dependency] = true
		}
	}
	visiting, visited := map[identity.GateID]bool{}, map[identity.GateID]bool{}
	for id := range s.Gates {
		if err := s.checkGateCycles(id, visiting, visited); err != nil {
			return err
		}
	}
	return nil
}

func (s StageDefinition) checkGateCycles(id identity.GateID, visiting, visited map[identity.GateID]bool) error {
	if visiting[id] {
		return fmt.Errorf("gate dependency cycle at %q", id)
	}
	if visited[id] {
		return nil
	}
	visiting[id] = true
	for _, dependency := range s.Gates[id].DependsOn {
		if err := s.checkGateCycles(dependency, visiting, visited); err != nil {
			return err
		}
	}
	delete(visiting, id)
	visited[id] = true
	return nil
}
