package state

import (
	"maps"
	"slices"
)

// Managed lists the resources minio-manager created (or adopted) on a cluster
// under one state name. Only these are ever deleted by --prune; resources
// created by hand or by other tools are left alone.
type Managed struct {
	Buckets  []string `json:"buckets"`
	Users    []string `json:"users"`
	Policies []string `json:"policies"`
}

// ResourceSet is a set of resource names per kind, used while building a new
// Managed list.
type ResourceSet struct {
	Buckets, Users, Policies map[string]bool
}

// Set returns m as a mutable set.
func (m Managed) Set() ResourceSet {
	toSet := func(names []string) map[string]bool {
		s := make(map[string]bool, len(names))
		for _, n := range names {
			s[n] = true
		}
		return s
	}
	return ResourceSet{Buckets: toSet(m.Buckets), Users: toSet(m.Users), Policies: toSet(m.Policies)}
}

// Managed returns the set as a sorted Managed list.
func (s ResourceSet) Managed() Managed {
	sorted := func(m map[string]bool) []string {
		return append([]string{}, slices.Sorted(maps.Keys(m))...) // [] rather than null in JSON
	}
	return Managed{Buckets: sorted(s.Buckets), Users: sorted(s.Users), Policies: sorted(s.Policies)}
}

// Equal reports whether m and o list the same resources.
func (m Managed) Equal(o Managed) bool {
	return slices.Equal(m.Buckets, o.Buckets) && slices.Equal(m.Users, o.Users) &&
		slices.Equal(m.Policies, o.Policies)
}

// Len returns the total number of resources in m.
func (m Managed) Len() int { return len(m.Buckets) + len(m.Users) + len(m.Policies) }

// RestrictDeletions limits the delete lists of d to resources in managed; the
// others move to d.Unmanaged, so prune never touches what minio-manager did
// not create. d.Managed is set to managed.
func (d *DiffResult) RestrictDeletions(managed Managed) {
	d.Managed = managed
	set := managed.Set()
	split := func(names []string, owned map[string]bool) (keep, skip []string) {
		for _, n := range names {
			if owned[n] {
				keep = append(keep, n)
			} else {
				skip = append(skip, n)
			}
		}
		return keep, skip
	}
	d.BucketsToDelete, d.Unmanaged.Buckets = split(d.BucketsToDelete, set.Buckets)
	d.UsersToDelete, d.Unmanaged.Users = split(d.UsersToDelete, set.Users)
	d.PoliciesToDelete, d.Unmanaged.Policies = split(d.PoliciesToDelete, set.Policies)
}

// Adoptable returns the desired resources that already exist on the cluster
// but are not in managed: --adopt records them as managed.
func Adoptable(desired DesiredState, current CurrentState, managed Managed) Managed {
	set := managed.Set()
	pick := func(want []string, have []string, owned map[string]bool) []string {
		exists := make(map[string]bool, len(have))
		for _, n := range have {
			exists[n] = true
		}
		var out []string
		for _, n := range want {
			if exists[n] && !owned[n] {
				out = append(out, n)
			}
		}
		slices.Sort(out)
		return out
	}
	return Managed{
		Buckets:  pick(names(desired.Buckets, BucketSpec.name), names(current.Buckets, BucketInfo.name), set.Buckets),
		Users:    pick(names(desired.Users, UserSpec.name), names(current.Users, UserInfo.name), set.Users),
		Policies: pick(names(desired.Policies, PolicySpec.name), names(current.Policies, PolicyInfo.name), set.Policies),
	}
}

func (b BucketSpec) name() string { return b.Name }
func (b BucketInfo) name() string { return b.Name }
func (u UserSpec) name() string   { return u.Name }
func (u UserInfo) name() string   { return u.Name }
func (p PolicySpec) name() string { return p.Name }
func (p PolicyInfo) name() string { return p.Name }

func names[T any](items []T, name func(T) string) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = name(it)
	}
	return out
}
