package state_test

import (
	"strings"
	"testing"

	"github.com/grizzlybite/minio-manager/internal/state"
)

func TestDiffBucketDrift(t *testing.T) {
	t.Parallel()

	const gib = state.BytesPerGB
	base := state.BucketInfo{Name: "b", Region: "us-east-1", QuotaBytes: 10 * gib, LifecycleDays: 30}

	tests := []struct {
		name        string
		desired     state.BucketSpec
		current     state.BucketInfo
		wantChanges []state.Change
		wantWarn    string // substring of the single expected warning; "" = none
	}{
		{
			name:    "in sync",
			desired: state.BucketSpec{Name: "b", QuotaGB: 10, LifecycleDays: 30},
			current: base,
		},
		{
			name:        "quota raised",
			desired:     state.BucketSpec{Name: "b", QuotaGB: 20, LifecycleDays: 30},
			current:     base,
			wantChanges: []state.Change{{Field: "quota_gb", From: "10", To: "20"}},
		},
		{
			name:        "quota and lifecycle removed",
			desired:     state.BucketSpec{Name: "b"},
			current:     base,
			wantChanges: []state.Change{{Field: "quota_gb", From: "10", To: "none"}, {Field: "lifecycle_days", From: "30", To: "none"}},
		},
		{
			name:        "quota set outside minio-manager in bytes",
			desired:     state.BucketSpec{Name: "b", QuotaGB: 1, LifecycleDays: 30},
			current:     state.BucketInfo{Name: "b", QuotaBytes: 500 << 20, LifecycleDays: 30},
			wantChanges: []state.Change{{Field: "quota_gb", From: "524288000 bytes", To: "1"}},
		},
		{
			name:     "object locking cannot be enabled later",
			desired:  state.BucketSpec{Name: "b", QuotaGB: 10, LifecycleDays: 30, ObjectLocking: true},
			current:  base,
			wantWarn: "object_locking is true in config but false",
		},
		{
			name:     "region is immutable",
			desired:  state.BucketSpec{Name: "b", QuotaGB: 10, LifecycleDays: 30, Region: "eu-west-1"},
			current:  base,
			wantWarn: `region is "eu-west-1" in config but "us-east-1"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := state.Diff(
				state.DesiredState{Buckets: []state.BucketSpec{tt.desired}},
				state.CurrentState{Buckets: []state.BucketInfo{tt.current}},
			)

			var changes []state.Change
			if len(got.BucketsToUpdate) == 1 {
				changes = got.BucketsToUpdate[0].Changes
			}
			if len(changes) != len(tt.wantChanges) {
				t.Fatalf("changes = %+v, want %+v", changes, tt.wantChanges)
			}
			for i := range changes {
				if changes[i] != tt.wantChanges[i] {
					t.Errorf("change[%d] = %+v, want %+v", i, changes[i], tt.wantChanges[i])
				}
			}

			switch {
			case tt.wantWarn == "" && len(got.Warnings) > 0:
				t.Errorf("unexpected warnings: %+v", got.Warnings)
			case tt.wantWarn != "" && (len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0].Message, tt.wantWarn)):
				t.Errorf("warnings = %+v, want one containing %q", got.Warnings, tt.wantWarn)
			}
			if tt.wantWarn != "" && !got.Empty() {
				t.Error("a warning alone must not count as a change")
			}
		})
	}
}
