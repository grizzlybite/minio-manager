package state

import (
	"fmt"
	"slices"
)

// ProtectBucketResets removes clears from the executable plan unless the
// operator authorized resets and the setting was explicitly declared.
func (r *DiffResult) ProtectBucketResets(allow bool) {
	for i := range r.BucketsToUpdate {
		update := &r.BucketsToUpdate[i]
		update.Changes = slices.DeleteFunc(update.Changes, func(change Change) bool {
			if !resetsBucketSetting(update.Desired, change.Field) {
				return false
			}
			if slices.Contains(update.Desired.OmittedResetFields, change.Field) {
				return true
			}
			if allow {
				return false
			}
			r.Warnings = append(r.Warnings, Warning{Kind: "bucket", Name: update.Name,
				Message: fmt.Sprintf("%s: %s → %s requires --allow-bucket-reset; existing setting kept", change.Field, change.From, change.To)})
			return true
		})
	}
	r.BucketsToUpdate = slices.DeleteFunc(r.BucketsToUpdate, func(update BucketUpdate) bool {
		return len(update.Changes) == 0
	})
}

func resetsBucketSetting(bucket BucketSpec, field string) bool {
	switch field {
	case "versioning":
		return !bucket.Versioning
	case "tags":
		return len(bucket.Tags) == 0
	case "quota_gb":
		return bucket.QuotaGB == 0
	case "lifecycle_days":
		return bucket.LifecycleDays == 0
	default:
		return false
	}
}
