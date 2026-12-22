package state

import (
	"fmt"
	"strings"
	"testing"
)

func TestUpdateModes(t *testing.T) {
	want := DesiredState{Buckets: []BucketSpec{{Name: "data", QuotaGB: 1}}, Users: []UserSpec{{Name: "backend", Enabled: true, Password: "must-stay-private"}}, Policies: []PolicySpec{{Name: "upload", Document: []byte(`{"Version":"1"}`)}}}
	have := CurrentState{Buckets: []BucketInfo{{Name: "data"}}, Users: []UserInfo{{Name: "backend"}}, Policies: []PolicyInfo{{Name: "upload"}}}
	for _, tc := range []struct {
		mode                                  string
		disabled, adopt, fail, skip, password bool
	}{
		{"", false, false, true, false, false},
		{"", false, true, false, false, false},
		{"", true, false, false, false, true},
		{Allow, false, false, false, false, false},
		{CreateOnly, true, false, false, true, false},
		{FailOnConflict, true, false, true, false, false},
		{ManagedOnly, true, false, true, false, false},
	} {
		d := Diff(want, have)
		if tc.adopt {
			d.Adopt = Adoptable(want, have, Managed{})
		}
		err := d.PrepareUpdates(want, have, tc.mode, tc.disabled, "")
		if (err != nil) != tc.fail {
			t.Fatalf("%+v: %v", tc, err)
		}
		if tc.fail {
			if err != nil && strings.Contains(err.Error(), "must-stay-private") {
				t.Fatal("secret leaked")
			}
			continue
		}
		if tc.skip {
			if !d.Empty() || len(d.Warnings) != 3 {
				t.Fatal("create-only must skip all updates")
			}
			continue
		}
		if len(d.PoliciesToUpdate) != 1 || len(d.BucketsToUpdate) != 1 || len(d.UsersToUpdate) != 1 || HasChange(d.UsersToUpdate[0].Changes, "password") != tc.password {
			t.Fatalf("incorrect changes for %+v", tc)
		}
	}
}

func BenchmarkManagedPlan(b *testing.B) {
	var desired DesiredState
	var current CurrentState
	for i := range 10000 {
		name := fmt.Sprintf("bucket-%d", i)
		current.Buckets = append(current.Buckets, BucketInfo{Name: name})
		if i < 2 {
			desired.Buckets = append(desired.Buckets, BucketSpec{Name: name})
		}
	}
	for b.Loop() {
		d := Diff(desired, current)
		d.RestrictDeletions(Managed{})
	}
}
