package sessionstore

import (
	"testing"

	"ai-workflow/internal/agent"
	"ai-workflow/internal/human"
	"ai-workflow/internal/infra/runstore"
)

func TestSnapshotStatusForSession(t *testing.T) {
	tests := []struct {
		state    agent.SessionState
		question *human.Question
		want     runstore.SnapshotStatus
	}{
		{agent.SessionRunning, nil, runstore.SnapshotStatusRunning},
		{agent.SessionWaiting, nil, runstore.SnapshotStatusWaiting},
		{agent.SessionSuspended, &human.Question{}, runstore.SnapshotStatusWaiting},
		{agent.SessionSuspended, nil, runstore.SnapshotStatusStopped},
		{agent.SessionFailed, nil, runstore.SnapshotStatusFailed},
	}
	for _, tt := range tests {
		if got := snapshotStatusForSession(agent.Session{State: tt.state}, tt.question); got != tt.want {
			t.Errorf("state %q, question present %t: got %q, want %q", tt.state, tt.question != nil, got, tt.want)
		}
	}
}
