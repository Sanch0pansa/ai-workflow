package artifact

import (
	"encoding/json"
	"testing"
)

func TestArtifactRepresentation(t *testing.T) {
	tests := []struct {
		name  string
		value Artifact
		kind  ArtifactType
		valid bool
	}{
		{"file", Artifact{Content: "hello"}, ArtifactTypeMD, true},
		{"valid JSON", Artifact{Content: `{"ok":true}`}, ArtifactTypeJSON, true},
		{"invalid JSON", Artifact{Content: "no"}, ArtifactTypeJSON, false},
		{"diff", Artifact{Diff: &DiffReference{Workspace: "/work", BaselineCommit: "abc", Identity: WorkspaceIdentity{Device: 1, Inode: 2}}}, ArtifactTypeDiff, true},
		{"diff without baseline", Artifact{Diff: &DiffReference{Workspace: "/work"}}, ArtifactTypeDiff, false},
		{"inline diff", Artifact{Content: "diff"}, ArtifactTypeDiff, false},
		{"reference for file", Artifact{Diff: &DiffReference{Workspace: "/work", BaselineCommit: "abc", Identity: WorkspaceIdentity{Device: 1, Inode: 2}}}, ArtifactTypeMD, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.value.Validate(tt.kind) == nil; got != tt.valid {
				t.Fatalf("valid = %v, want %v", got, tt.valid)
			}
		})
	}
}

func TestDiffIdentityJSONRoundTrip(t *testing.T) {
	value := Artifact{Diff: &DiffReference{Workspace: "/work", BaselineCommit: "abc", Identity: WorkspaceIdentity{Device: 11, Inode: 22}}}
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var restored Artifact
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Diff == nil || *restored.Diff != *value.Diff {
		t.Fatalf("restored = %+v", restored.Diff)
	}
}
