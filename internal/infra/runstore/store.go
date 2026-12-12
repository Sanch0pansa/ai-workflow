package runstore

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"

	"ai-workflow/internal/agent"
	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
	"ai-workflow/internal/human"
)

type LocalFileRunStore struct {
	dir   string
	mu    sync.Mutex
	state snapshot
}

var (
	_ app.RunStore         = (*LocalFileRunStore)(nil)
	_ app.DeclarationStore = (*LocalFileRunStore)(nil)
)

type snapshot struct {
	RunID          identity.WorkflowRunID                 `json:"run_id"`
	WorkflowName   string                                 `json:"workflow_name"`
	Status         SnapshotStatus                         `json:"status"`
	Stages         []stageView                            `json:"stages"`
	Active         *ActiveAttempt                         `json:"active,omitempty"`
	Question       *human.Question                        `json:"question,omitempty"`
	ReviewSessions map[identity.GateCheckID]ReviewSession `json:"review_sessions,omitempty"`
	GateQuestions  []human.Question                       `json:"gate_questions,omitempty"`
	Error          string                                 `json:"error,omitempty"`

	Workflow *workflow.Workflow `json:"workflow"`
	Run      *run.WorkflowRun   `json:"run"`
}

type stageView struct {
	ID     identity.StageID `json:"id"`
	Name   string           `json:"name"`
	Status string           `json:"status"`
}

type ActiveAttempt struct {
	StageID   identity.StageID        `json:"stage_id"`
	AttemptID identity.StageAttemptID `json:"attempt_id"`
	ThreadID  string                  `json:"thread_id,omitempty"`
	Session   agent.Session           `json:"session"`
	Activity  []agent.Activity        `json:"activity,omitempty"`
}

func OpenLocalFileRunStore(dir string) (*LocalFileRunStore, error) {
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return nil, err
	}

	s := &LocalFileRunStore{dir: dir}
	if err := json.Unmarshal(data, &s.state); err != nil {
		return nil, fmt.Errorf("read state.json: %w", err)
	}
	if s.state.Workflow == nil || s.state.Run == nil {
		return nil, fmt.Errorf("state.json is missing the workflow or run")
	}
	if err := s.state.Workflow.ValidateSaved(); err != nil {
		return nil, fmt.Errorf("read saved workflow: %w", err)
	}
	return s, nil
}

func CreateLocalFileRunStore(dir string, w *workflow.Workflow, r *run.WorkflowRun) (*LocalFileRunStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &LocalFileRunStore{dir: dir, state: snapshot{
		RunID: r.ID, WorkflowName: w.Name, Workflow: w,
	}}
	if err := s.SaveRun(r); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *LocalFileRunStore) IDs() (identity.WorkflowID, identity.WorkflowRunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Workflow.ID, s.state.RunID
}

func (s *LocalFileRunStore) PendingQuestion() *human.Question {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Question
}

func (s *LocalFileRunStore) ReadDeclaration(id identity.WorkflowID) (*workflow.Workflow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Workflow.ID != id {
		return nil, fmt.Errorf("unknown workflow %q", id)
	}
	return s.state.Workflow, nil
}

func (s *LocalFileRunStore) ReadRun(id identity.WorkflowRunID) (*run.WorkflowRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.RunID != id {
		return nil, fmt.Errorf("unknown run %q", id)
	}
	// The application mutates its own copy. Progress updates can continue to
	// serialize the last saved aggregate from a different goroutine.
	data, err := json.Marshal(s.state.Run)
	if err != nil {
		return nil, err
	}
	r := new(run.WorkflowRun)
	return r, json.Unmarshal(data, r)
}

func (s *LocalFileRunStore) SaveRun(r *run.WorkflowRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	next := s.state
	next.Run = new(run.WorkflowRun)
	if err := json.Unmarshal(data, next.Run); err != nil {
		return err
	}
	next.GateQuestions = openGateQuestions(next.GateQuestions, r)
	if next.Active != nil {
		stage := r.StageRuns[next.Active.StageID]
		if stage == nil || stage.Status != run.StageStatusRunning || stage.CurrentAttemptID != next.Active.AttemptID {
			next.Active = nil
			next.Question = nil
		}
	}
	if next.Active == nil {
		next.Status = SnapshotStatus(r.Status)
		if r.Status == run.RunStatusRunning {
			for _, stage := range r.StageRuns {
				if stage.Status == run.StageStatusChecking {
					next.Status = SnapshotStatusChecking
					break
				}
			}
		}
	}
	return s.save(next)
}

func (s *LocalFileRunStore) ReadArtifact(id identity.ArtifactID) (*artifact.Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.state.Run.Artifacts[id]
	if !ok {
		return nil, fmt.Errorf("unknown artifact %q", id)
	}
	return &a, nil
}

func (s *LocalFileRunStore) SaveArtifact(a *artifact.Artifact) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	r := *next.Run
	if previous, exists := r.Artifacts[a.ID]; exists {
		if reflect.DeepEqual(previous, *a) {
			return nil
		}
		return fmt.Errorf("artifact %q already exists", a.ID)
	}
	r.Artifacts = maps.Clone(r.Artifacts)
	r.Artifacts[a.ID] = *a
	next.Run = &r
	return s.save(next)
}

func (s *LocalFileRunStore) MarkError(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	next.Error = err.Error()
	next.Status = SnapshotStatusFailed
	return s.save(next)
}

func (s *LocalFileRunStore) AttemptState(a run.StageAttempt) (ActiveAttempt, *human.Question) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	if next.Active == nil || next.Active.AttemptID != a.ID {
		next.Active = &ActiveAttempt{StageID: a.Definition.ID, AttemptID: a.ID}
		next.Question = nil
	}
	return *next.Active, next.Question
}

func (s *LocalFileRunStore) UpdateActive(
	a ActiveAttempt, status SnapshotStatus, question *human.Question,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	next.Active = &a
	next.Error = ""
	next.Status = status
	next.Question = question
	return s.save(next)
}

func (s *LocalFileRunStore) save(next snapshot) error {
	next.Stages = projectStages(next)
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(s.dir, ".state-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(file.Name(), filepath.Join(s.dir, "state.json")); err != nil {
		return err
	}
	s.state = next
	return nil
}

func projectStages(next snapshot) []stageView {
	w := next.Workflow
	ids := w.RequiredStageIDs()
	slices.Sort(ids)
	stages := make([]stageView, 0, len(ids))
	seen := make(map[identity.StageID]bool, len(ids))
	var visit func(identity.StageID)
	visit = func(id identity.StageID) {
		if seen[id] {
			return
		}
		seen[id] = true
		dependencies := w.DependencyStageIDs(id)
		slices.Sort(dependencies)
		for _, dependency := range dependencies {
			visit(dependency)
		}
		stage := next.Run.StageRuns[id]
		status := string(stage.Status)
		if next.Active != nil && next.Active.StageID == id {
			status = string(next.Status)
		}
		stages = append(stages, stageView{ID: id, Name: w.StageDefinitions[id].Name, Status: status})
	}
	for _, id := range ids {
		visit(id)
	}
	return stages
}

// Directory returns the directory containing the run state.
func (s *LocalFileRunStore) Directory() string { return s.dir }

// QuestionForAttempt returns the pending question when it belongs to the attempt.
func (s *LocalFileRunStore) QuestionForAttempt(id identity.StageAttemptID) *human.Question {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Active != nil && s.state.Active.AttemptID == id {
		return s.state.Question
	}
	return nil
}
