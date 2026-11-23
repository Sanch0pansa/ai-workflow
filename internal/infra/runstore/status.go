package runstore

// SnapshotStatus describes the status shown in the saved run snapshot.
// It combines run progress with the state of the active agent session.
type SnapshotStatus string

const (
	SnapshotStatusRunning  SnapshotStatus = "running"
	SnapshotStatusWaiting  SnapshotStatus = "waiting"
	SnapshotStatusStopped  SnapshotStatus = "stopped"
	SnapshotStatusFailed   SnapshotStatus = "failed"
	SnapshotStatusChecking SnapshotStatus = "checking"
)
