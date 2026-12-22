package state_test

import (
	"encoding/json"
	"testing"

	"github.com/grizzlybite/minio-manager/internal/state"
)

// TestDiffPolicySemanticEquality covers documents MinIO returns in a different
// but equivalent form: the plan must stay empty (apply is idempotent).
func TestDiffPolicySemanticEquality(t *testing.T) {
	t.Parallel()

	const desired = `{"Version":"2012-10-17","Statement":[` +
		`{"Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:ListBucket"],"Resource":["arn:aws:s3:::b","arn:aws:s3:::b/*"]},` +
		`{"Effect":"Deny","Action":["s3:DeleteObject"],"Resource":["arn:aws:s3:::b/*"]}]}`

	tests := []struct {
		name    string
		current string
		update  bool
	}{
		{name: "identical", current: desired},
		{
			name: "actions and resources reordered (as returned by MinIO)",
			current: `{"Version":"2012-10-17","Statement":[` +
				`{"Effect":"Allow","Action":["s3:PutObject","s3:ListBucket","s3:GetObject"],"Resource":["arn:aws:s3:::b/*","arn:aws:s3:::b"]},` +
				`{"Effect":"Deny","Action":["s3:DeleteObject"],"Resource":["arn:aws:s3:::b/*"]}]}`,
		},
		{
			name: "statements reordered, string instead of one-element array, empty Sid/Condition",
			current: `{"Statement":[` +
				`{"Sid":"","Effect":"Deny","Action":"s3:DeleteObject","Resource":"arn:aws:s3:::b/*","Condition":{}},` +
				`{"Effect":"Allow","Resource":["arn:aws:s3:::b","arn:aws:s3:::b/*"],"Action":["s3:ListBucket","s3:GetObject","s3:PutObject"]}],` +
				`"Version":"2012-10-17"}`,
		},
		{
			name: "missing action is a real change",
			current: `{"Version":"2012-10-17","Statement":[` +
				`{"Effect":"Allow","Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::b","arn:aws:s3:::b/*"]},` +
				`{"Effect":"Deny","Action":["s3:DeleteObject"],"Resource":["arn:aws:s3:::b/*"]}]}`,
			update: true,
		},
		{
			name: "effect changed is a real change",
			current: `{"Version":"2012-10-17","Statement":[` +
				`{"Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:ListBucket"],"Resource":["arn:aws:s3:::b","arn:aws:s3:::b/*"]},` +
				`{"Effect":"Allow","Action":["s3:DeleteObject"],"Resource":["arn:aws:s3:::b/*"]}]}`,
			update: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := state.Diff(
				state.DesiredState{Policies: []state.PolicySpec{{Name: "p", Document: json.RawMessage(desired)}}},
				state.CurrentState{Policies: []state.PolicyInfo{{Name: "p", Document: json.RawMessage(tt.current)}}},
			)
			if gotUpdate := len(got.PoliciesToUpdate) == 1; gotUpdate != tt.update {
				t.Errorf("policy update = %v, want %v", gotUpdate, tt.update)
			}
		})
	}
}

func TestDiffNeverDeletesBuiltinPolicies(t *testing.T) {
	t.Parallel()

	var current []state.PolicyInfo
	for _, n := range []string{"readwrite", "readonly", "writeonly", "diagnostics", "consoleAdmin", "stale-custom"} {
		current = append(current, state.PolicyInfo{Name: n, Document: json.RawMessage(`{}`)})
	}
	got := state.Diff(state.DesiredState{}, state.CurrentState{Policies: current})
	if len(got.PoliciesToDelete) != 1 || got.PoliciesToDelete[0] != "stale-custom" {
		t.Errorf("PoliciesToDelete = %v, want only [stale-custom]", got.PoliciesToDelete)
	}
}

func TestEmptyIgnoresDeletionsWithoutPrune(t *testing.T) {
	t.Parallel()

	d := state.DiffResult{BucketsToDelete: []string{"old"}, UsersToDelete: []string{"bob"}}
	if !d.Empty() {
		t.Error("diff with only deletions must be Empty without Prune")
	}
	d.Prune = true
	if d.Empty() {
		t.Error("diff with deletions must not be Empty with Prune")
	}
}
