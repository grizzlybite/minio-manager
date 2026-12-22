// Package state models the desired and current states of MinIO resources and
// computes the diff between them. It is independent of the config and MinIO
// client packages: callers map their data into these types.
package state

import (
	"encoding/json"
	"slices"
)

// ---------------------------------------------------------------------------
// Desired state (derived from the YAML config)
// ---------------------------------------------------------------------------

// BucketSpec is the desired specification of a bucket.
type BucketSpec struct {
	Name               string
	Region             string
	Versioning         bool
	ObjectLocking      bool
	QuotaGB            int64
	LifecycleDays      int
	Tags               map[string]string
	Line               int      // source line in the config, for diagnostics
	OmittedResetFields []string // settings that the YAML did not explicitly set
}

// UserSpec is the desired specification of a user. Password is sensitive and
// must never be logged or printed.
type UserSpec struct {
	Name     string
	Password string
	Policies []string
	Enabled  bool
	Line     int
}

// PolicySpec is the desired specification of an IAM policy. Document is the
// canonical IAM policy JSON used to create/update the canned policy.
type PolicySpec struct {
	Name     string
	Document json.RawMessage
	Line     int
}

// DesiredState is the complete desired configuration.
type DesiredState struct {
	Buckets  []BucketSpec
	Users    []UserSpec
	Policies []PolicySpec
}

// ---------------------------------------------------------------------------
// Current state (read from MinIO)
// ---------------------------------------------------------------------------

// BucketInfo is the observed state of a bucket (see internal/minio/state.go).
type BucketInfo struct {
	Name           string
	Region         string // from GetBucketLocation; "" if unknown
	Versioning     bool
	ObjectLocking  bool
	QuotaBytes     uint64 // hard quota; 0 = none
	LifecycleDrift string // unexpected status or scope of the managed rule
	LifecycleDays  int    // expiration of the minio-manager lifecycle rule; 0 = none
	Tags           map[string]string
}

// UserInfo is the observed state of a user.
type UserInfo struct {
	Name     string
	Policies []string
	Enabled  bool
}

// PolicyInfo is the observed state of an IAM policy, with the raw policy
// document as returned by MinIO.
type PolicyInfo struct {
	Name     string
	Document json.RawMessage
}

// CurrentState is the complete observed configuration.
type CurrentState struct {
	Buckets  []BucketInfo
	Users    []UserInfo
	Policies []PolicyInfo
}

// ---------------------------------------------------------------------------
// Diff result
// ---------------------------------------------------------------------------

// Change is one attribute that differs between the current and the desired
// state, with display values for the plan.
type Change struct {
	Field string // config field name, e.g. "quota_gb"
	From  string
	To    string
}

// HasChange reports whether changes contains field.
func HasChange(changes []Change, field string) bool {
	return slices.ContainsFunc(changes, func(c Change) bool { return c.Field == field })
}

// BucketUpdate describes a bucket that exists but whose mutable attributes
// differ from the desired spec.
type BucketUpdate struct {
	Name    string
	Desired BucketSpec
	Current BucketInfo
	Changes []Change
}

// UserUpdate describes a user whose attributes differ from the desired spec.
type UserUpdate struct {
	Name    string
	Desired UserSpec
	Current UserInfo
	Changes []Change
}

// Warning is a difference that apply will not fix, such as an immutable
// attribute, or an action that will be skipped. It is shown in the plan but
// is not a change.
type Warning struct {
	Kind    string // "bucket", "user", "policy"
	Name    string
	Message string
}

// PolicyUpdate describes a policy whose document differs from the desired spec.
type PolicyUpdate struct {
	Name    string
	Desired PolicySpec
	Current PolicyInfo
}

// DiffResult is the set of changes required to converge current state to
// desired state. Delete lists are always computed but are only executed by the
// reconciler when Prune is true.
type DiffResult struct {
	BucketsToCreate []BucketSpec
	BucketsToUpdate []BucketUpdate
	BucketsToDelete []string // only acted upon when --prune

	UsersToCreate []UserSpec
	UsersToUpdate []UserUpdate
	UsersToDelete []string

	PoliciesToCreate []PolicySpec
	PoliciesToUpdate []PolicyUpdate
	PoliciesToDelete []string

	Warnings []Warning

	// Managed is the state loaded from the cluster: resources minio-manager
	// created or adopted. Apply writes it back updated.
	Managed Managed
	// Unmanaged are resources absent from the config that prune keeps because
	// minio-manager did not create them (set by RestrictDeletions).
	Unmanaged Managed
	// Adopt are existing desired resources to record as managed (--adopt).
	Adopt Managed

	EmptyConfig bool // no desired resources of any kind
	Prune       bool
}

// Empty reports whether applying the diff would change anything. Deletions
// count only when Prune is set, since they are not executed otherwise; a
// pending adoption counts because apply records it in the state.
func (d DiffResult) Empty() bool {
	changes := len(d.BucketsToCreate) + len(d.BucketsToUpdate) +
		len(d.UsersToCreate) + len(d.UsersToUpdate) +
		len(d.PoliciesToCreate) + len(d.PoliciesToUpdate)
	if d.Prune {
		changes += len(d.BucketsToDelete) + len(d.UsersToDelete) + len(d.PoliciesToDelete)
	}
	return changes+d.Adopt.Len() == 0
}
