package minio

import (
	"context"
	"fmt"

	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
	"github.com/grizzlybite/minio-manager/internal/state"
	madmin "github.com/minio/madmin-go/v4"
	miniogo "github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/lifecycle"
	"github.com/minio/minio-go/v7/pkg/tags"
)

// lifecycleRuleID identifies the one lifecycle rule minio-manager owns on a
// bucket; rules with other IDs are left untouched.
const lifecycleRuleID = "minio-manager-expiration"

// CreateBucket creates a bucket and applies all of its declared settings
// (versioning, tags, quota, lifecycle). created reports whether the bucket
// exists afterwards, even if a later setting failed, so it can be recorded as
// managed.
func (c *Client) CreateBucket(ctx context.Context, spec state.BucketSpec) (created bool, err error) {
	err = c.S3.MakeBucket(ctx, spec.Name, miniogo.MakeBucketOptions{
		Region:        spec.Region,
		ObjectLocking: spec.ObjectLocking,
	})
	if err != nil {
		return false, &apperrors.MinioError{Op: "create", Kind: apperrors.ResourceBucket, Resource: spec.Name, Cause: err}
	}
	if err := c.configureNewBucket(ctx, spec); err != nil {
		return true, fmt.Errorf("bucket created, setup failed: %w", err)
	}
	c.log.Info("bucket created", "bucket", spec.Name)
	return true, nil
}

// configureNewBucket applies the declared settings of a just-created bucket.
func (c *Client) configureNewBucket(ctx context.Context, spec state.BucketSpec) error {
	if spec.Versioning || spec.ObjectLocking {
		if err := c.applyVersioning(ctx, spec.Name, true); err != nil {
			return err
		}
	}
	if len(spec.Tags) > 0 {
		if err := c.applyTags(ctx, spec.Name, spec.Tags); err != nil {
			return err
		}
	}
	if spec.QuotaGB > 0 {
		if err := c.applyQuota(ctx, spec.Name, spec.QuotaGB); err != nil {
			return err
		}
	}
	if spec.LifecycleDays > 0 {
		if err := c.applyLifecycle(ctx, spec.Name, spec.LifecycleDays); err != nil {
			return err
		}
	}
	return nil
}

// UpdateBucket applies the changed mutable attributes of an existing bucket.
func (c *Client) UpdateBucket(ctx context.Context, upd state.BucketUpdate) error {
	d := upd.Desired

	if state.HasChange(upd.Changes, "versioning") {
		if err := c.applyVersioning(ctx, upd.Name, d.Versioning); err != nil {
			return err
		}
	}
	if state.HasChange(upd.Changes, "tags") {
		if err := c.applyTags(ctx, upd.Name, d.Tags); err != nil {
			return err
		}
	}
	if state.HasChange(upd.Changes, "quota_gb") {
		if err := c.applyQuota(ctx, upd.Name, d.QuotaGB); err != nil {
			return err
		}
	}
	if state.HasChange(upd.Changes, "lifecycle_days") {
		if err := c.applyLifecycle(ctx, upd.Name, d.LifecycleDays); err != nil {
			return err
		}
	}
	c.log.Info("bucket updated", "bucket", upd.Name)
	return nil
}

// DeleteBucket removes a bucket. The bucket must be empty.
func (c *Client) DeleteBucket(ctx context.Context, name string) error {
	if err := c.S3.RemoveBucket(ctx, name); err != nil {
		return &apperrors.MinioError{Op: "delete", Kind: apperrors.ResourceBucket, Resource: name, Cause: err}
	}
	c.log.Info("bucket deleted", "bucket", name)
	return nil
}

func (c *Client) applyVersioning(ctx context.Context, name string, enabled bool) error {
	status := "Suspended"
	if enabled {
		status = "Enabled"
	}
	err := c.S3.SetBucketVersioning(ctx, name, miniogo.BucketVersioningConfiguration{Status: status})
	if err != nil {
		return &apperrors.MinioError{Op: "set versioning", Kind: apperrors.ResourceBucket, Resource: name, Cause: err}
	}
	return nil
}

// applyTags sets the bucket tags, or removes all tags when the desired set is
// empty.
func (c *Client) applyTags(ctx context.Context, name string, tagMap map[string]string) error {
	if len(tagMap) == 0 {
		if err := c.S3.RemoveBucketTagging(ctx, name); err != nil {
			return &apperrors.MinioError{Op: "remove tags", Kind: apperrors.ResourceBucket, Resource: name, Cause: err}
		}
		return nil
	}

	t, err := tags.NewTags(tagMap, false)
	if err != nil {
		return &apperrors.MinioError{Op: "build tags", Kind: apperrors.ResourceBucket, Resource: name, Cause: err}
	}
	if err := c.S3.SetBucketTagging(ctx, name, t); err != nil {
		return &apperrors.MinioError{Op: "set tags", Kind: apperrors.ResourceBucket, Resource: name, Cause: err}
	}
	return nil
}

// applyQuota sets a hard quota of quotaGB GiB, or clears it when quotaGB is 0.
func (c *Client) applyQuota(ctx context.Context, name string, quotaGB int64) error {
	quota := &madmin.BucketQuota{} // empty quota clears it
	if quotaGB > 0 {
		quota = &madmin.BucketQuota{Size: uint64(quotaGB) * state.BytesPerGB, Type: madmin.HardQuota}
	}
	if err := c.Admin.SetBucketQuota(ctx, name, quota); err != nil {
		return &apperrors.MinioError{Op: "set quota", Kind: apperrors.ResourceBucket, Resource: name, Cause: err}
	}
	return nil
}

// expirationRule is the lifecycle rule expiring every object of the bucket
// after days. It carries an empty <Filter/> (whole bucket): MinIO rejects a rule
// with neither Filter nor Prefix as malformed XML, and minio-go emits the empty
// filter only since v7.4.
func expirationRule(days int) lifecycle.Rule {
	return lifecycle.Rule{
		ID:         lifecycleRuleID,
		Status:     "Enabled",
		Expiration: lifecycle.Expiration{Days: lifecycle.ExpirationDays(days)},
	}
}

// withExpiration returns cfg with the minio-manager rule replaced by an
// expiration after days, or removed when days is 0. Rules with other IDs (set
// outside minio-manager) are kept.
func withExpiration(cfg *lifecycle.Configuration, days int) *lifecycle.Configuration {
	out := &lifecycle.Configuration{}
	if cfg != nil {
		for _, r := range cfg.Rules {
			if r.ID != lifecycleRuleID {
				out.Rules = append(out.Rules, r)
			}
		}
	}
	if days > 0 {
		out.Rules = append(out.Rules, expirationRule(days))
	}
	return out
}

// applyLifecycle converges the minio-manager expiration rule of the bucket to
// days (0 removes it), preserving any other lifecycle rules. An empty result
// deletes the bucket's lifecycle configuration.
func (c *Client) applyLifecycle(ctx context.Context, name string, days int) error {
	cur, err := c.S3.GetBucketLifecycle(ctx, name)
	if err != nil && miniogo.ToErrorResponse(err).Code != "NoSuchLifecycleConfiguration" {
		return &apperrors.MinioError{Op: "get lifecycle", Kind: apperrors.ResourceBucket, Resource: name, Cause: err}
	}
	if err := c.S3.SetBucketLifecycle(ctx, name, withExpiration(cur, days)); err != nil {
		return &apperrors.MinioError{Op: "set lifecycle", Kind: apperrors.ResourceBucket, Resource: name, Cause: err}
	}
	return nil
}
