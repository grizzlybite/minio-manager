package state_test

import (
	"slices"
	"testing"

	"github.com/grizzlybite/minio-manager/internal/state"
)

func TestRestrictDeletionsOnlyManaged(t *testing.T) {
	t.Parallel()

	d := state.DiffResult{
		BucketsToDelete:  []string{"created-by-tool", "made-by-hand"},
		UsersToDelete:    []string{"old-svc", "admin-bob"},
		PoliciesToDelete: []string{"legacy"},
	}
	managed := state.Managed{Buckets: []string{"created-by-tool"}, Users: []string{"old-svc"}}
	d.RestrictDeletions(managed)

	if !slices.Equal(d.BucketsToDelete, []string{"created-by-tool"}) || !slices.Equal(d.UsersToDelete, []string{"old-svc"}) ||
		len(d.PoliciesToDelete) != 0 {
		t.Errorf("deletions = %v / %v / %v, want only managed resources", d.BucketsToDelete, d.UsersToDelete, d.PoliciesToDelete)
	}
	want := state.Managed{Buckets: []string{"made-by-hand"}, Users: []string{"admin-bob"}, Policies: []string{"legacy"}}
	if !d.Unmanaged.Equal(want) {
		t.Errorf("Unmanaged = %+v, want %+v", d.Unmanaged, want)
	}
	if !d.Managed.Equal(managed) {
		t.Errorf("Managed = %+v, want %+v", d.Managed, managed)
	}
}

func TestAdoptable(t *testing.T) {
	t.Parallel()

	desired := state.DesiredState{
		Buckets: []state.BucketSpec{{Name: "existing"}, {Name: "managed"}, {Name: "new"}},
		Users:   []state.UserSpec{{Name: "alice"}},
	}
	current := state.CurrentState{
		Buckets: []state.BucketInfo{{Name: "existing"}, {Name: "managed"}, {Name: "not-in-config"}},
		Users:   []state.UserInfo{{Name: "alice"}},
	}
	got := state.Adoptable(desired, current, state.Managed{Buckets: []string{"managed"}})

	want := state.Managed{Buckets: []string{"existing"}, Users: []string{"alice"}}
	if !got.Equal(want) {
		t.Errorf("Adoptable = %+v, want %+v (existing, declared, not yet managed)", got, want)
	}
}

func TestEmptyCountsPendingAdoption(t *testing.T) {
	t.Parallel()

	d := state.DiffResult{Adopt: state.Managed{Buckets: []string{"b"}}}
	if d.Empty() {
		t.Error("a pending adoption must make the diff non-empty (apply records it)")
	}
}

func TestManagedSetRoundTrip(t *testing.T) {
	t.Parallel()

	m := state.Managed{Buckets: []string{"a", "b"}, Users: []string{"u"}, Policies: []string{"p"}}
	set := m.Set()
	set.Buckets["c"] = true
	delete(set.Users, "u")
	got := set.Managed()

	want := state.Managed{Buckets: []string{"a", "b", "c"}, Users: []string{}, Policies: []string{"p"}}
	if !got.Equal(want) {
		t.Errorf("round trip = %+v, want %+v", got, want)
	}
}
