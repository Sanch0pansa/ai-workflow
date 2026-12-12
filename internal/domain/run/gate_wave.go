package run

import "ai-workflow/internal/domain/identity"

type GateCheckState string

const (
	GateCheckQueued      GateCheckState = "queued"
	GateCheckRunning     GateCheckState = "running"
	GateCheckPending     GateCheckState = "pending"
	GateCheckFinished    GateCheckState = "finished"
	GateCheckInterrupted GateCheckState = "interrupted"
)

type GateCheck struct {
	ID           identity.GateCheckID `json:"id"`
	GateID       identity.GateID      `json:"gate_id"`
	State        GateCheckState       `json:"state"`
	Continuation string               `json:"continuation,omitempty"`
}

type GateWave struct {
	ID     identity.GateWaveID `json:"id"`
	Checks []GateCheck         `json:"checks"`
	Closed bool                `json:"closed"`
}

func (w *GateWave) latestChecks() map[identity.GateID]*GateCheck {
	checks := make(map[identity.GateID]*GateCheck)
	for i := range w.Checks {
		checks[w.Checks[i].GateID] = &w.Checks[i]
	}
	return checks
}

func (a *StageAttempt) openGateWave() *GateWave {
	for i := range a.GateWaves {
		if !a.GateWaves[i].Closed {
			return &a.GateWaves[i]
		}
	}
	return nil
}

func (a *StageAttempt) resultForCheck(id identity.GateCheckID) *GateResult {
	for i := len(a.GateResults) - 1; i >= 0; i-- {
		if a.GateResults[i].CheckID == id && a.GateResults[i].Status != GateStatusPending {
			return &a.GateResults[i]
		}
	}
	return nil
}
