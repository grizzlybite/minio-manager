package state

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// Diff computes the changes required to converge current state to desired
// state. Create and update lists follow the desired ordering; delete lists are
// sorted for determinism. The returned DiffResult has Prune=false; the caller
// sets it to authorize deletions.
func Diff(desired DesiredState, current CurrentState) DiffResult {
	r := DiffResult{EmptyConfig: len(desired.Users)+len(desired.Buckets)+len(desired.Policies) == 0}
	diffPolicies(&r, desired.Policies, current.Policies)
	diffBuckets(&r, desired.Buckets, current.Buckets)
	diffUsers(&r, desired.Users, current.Users)
	return r
}

func diffPolicies(r *DiffResult, desired []PolicySpec, current []PolicyInfo) {
	cur := make(map[string]PolicyInfo, len(current))
	for _, p := range current {
		cur[p.Name] = p
	}
	desiredNames := make(map[string]bool, len(desired))

	for _, d := range desired {
		desiredNames[d.Name] = true
		c, ok := cur[d.Name]
		switch {
		case !ok:
			r.PoliciesToCreate = append(r.PoliciesToCreate, d)
		case !policyEqual(d.Document, c.Document):
			r.PoliciesToUpdate = append(r.PoliciesToUpdate, PolicyUpdate{Name: d.Name, Desired: d, Current: c})
		}
	}
	for _, c := range current {
		// Built-in policies cannot be deleted; never schedule them.
		if !desiredNames[c.Name] && !IsBuiltinPolicy(c.Name) {
			r.PoliciesToDelete = append(r.PoliciesToDelete, c.Name)
		}
	}
	slices.Sort(r.PoliciesToDelete)
}

func diffBuckets(r *DiffResult, desired []BucketSpec, current []BucketInfo) {
	cur := make(map[string]BucketInfo, len(current))
	for _, b := range current {
		cur[b.Name] = b
	}
	desiredNames := make(map[string]bool, len(desired))

	for _, d := range desired {
		desiredNames[d.Name] = true
		c, ok := cur[d.Name]
		if !ok {
			r.BucketsToCreate = append(r.BucketsToCreate, d)
			continue
		}

		var changes []Change
		if d.Versioning != c.Versioning {
			changes = append(changes, Change{"versioning", fmtBool(c.Versioning), fmtBool(d.Versioning)})
		}
		if !maps.Equal(d.Tags, c.Tags) {
			changes = append(changes, Change{"tags", fmtTags(c.Tags), fmtTags(d.Tags)})
		}
		if want := quotaBytes(d.QuotaGB); want != c.QuotaBytes {
			changes = append(changes, Change{"quota_gb", fmtQuota(c.QuotaBytes), fmtQuota(want)})
		}
		if d.LifecycleDays != c.LifecycleDays || c.LifecycleDrift != "" {
			from := fmtDays(c.LifecycleDays)
			if c.LifecycleDrift != "" {
				from += " (" + c.LifecycleDrift + ")"
			}
			changes = append(changes, Change{"lifecycle_days", from, fmtDays(d.LifecycleDays)})
		}
		if len(changes) > 0 {
			r.BucketsToUpdate = append(r.BucketsToUpdate, BucketUpdate{Name: d.Name, Desired: d, Current: c, Changes: changes})
		}

		// Immutable after creation: report, never change.
		if d.ObjectLocking != c.ObjectLocking {
			r.Warnings = append(r.Warnings, Warning{"bucket", d.Name, fmt.Sprintf(
				"object_locking is %s in config but %s on the bucket; it can only be set when the bucket is created",
				fmtBool(d.ObjectLocking), fmtBool(c.ObjectLocking))})
		}
		if d.Region != "" && c.Region != "" && d.Region != c.Region {
			r.Warnings = append(r.Warnings, Warning{"bucket", d.Name, fmt.Sprintf(
				"region is %q in config but %q on the bucket; it can only be set when the bucket is created",
				d.Region, c.Region)})
		}
	}
	for _, c := range current {
		if !desiredNames[c.Name] {
			r.BucketsToDelete = append(r.BucketsToDelete, c.Name)
		}
	}
	slices.Sort(r.BucketsToDelete)
}

func diffUsers(r *DiffResult, desired []UserSpec, current []UserInfo) {
	cur := make(map[string]UserInfo, len(current))
	for _, u := range current {
		cur[u.Name] = u
	}
	desiredNames := make(map[string]bool, len(desired))

	for _, d := range desired {
		desiredNames[d.Name] = true
		c, ok := cur[d.Name]
		if !ok {
			r.UsersToCreate = append(r.UsersToCreate, d)
			continue
		}
		// The user secret cannot be read back, so password changes are not
		// detectable here; only status and policy attachments are diffed.
		var changes []Change
		if d.Enabled != c.Enabled {
			changes = append(changes, Change{"enabled", fmtBool(c.Enabled), fmtBool(d.Enabled)})
		}
		if !stringSetEqual(d.Policies, c.Policies) {
			changes = append(changes, Change{"policies", fmtList(c.Policies), fmtList(d.Policies)})
		}
		if len(changes) > 0 {
			r.UsersToUpdate = append(r.UsersToUpdate, UserUpdate{Name: d.Name, Desired: d, Current: c, Changes: changes})
		}
	}
	for _, c := range current {
		if !desiredNames[c.Name] {
			r.UsersToDelete = append(r.UsersToDelete, c.Name)
		}
	}
	slices.Sort(r.UsersToDelete)
}

// jsonEqual reports whether two JSON documents are semantically equal,
// independent of key order and insignificant whitespace.
func jsonEqual(a, b []byte) bool {
	na, errA := normalizeJSON(a)
	nb, errB := normalizeJSON(b)
	if errA != nil || errB != nil {
		// Fall back to a raw byte comparison if either side is not valid JSON.
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	return bytes.Equal(na, nb)
}

// normalizeJSON re-encodes JSON into a canonical form (object keys sorted by the
// standard library's map marshaling) for stable comparison.
func normalizeJSON(data []byte) ([]byte, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []byte("null"), nil
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("normalize json: %w", err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("normalize json: %w", err)
	}
	return b, nil
}

// stringSetEqual compares two string slices as sets (order-insensitive,
// duplicates ignored).
func stringSetEqual(a, b []string) bool {
	sa := make(map[string]bool, len(a))
	for _, s := range a {
		sa[s] = true
	}
	sb := make(map[string]bool, len(b))
	for _, s := range b {
		sb[s] = true
	}
	if len(sa) != len(sb) {
		return false
	}
	for s := range sa {
		if !sb[s] {
			return false
		}
	}
	return true
}
