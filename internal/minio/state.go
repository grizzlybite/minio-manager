package minio

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
	"github.com/grizzlybite/minio-manager/internal/state"
	madmin "github.com/minio/madmin-go/v4"
	miniogo "github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/lifecycle"
	"golang.org/x/sync/errgroup"
)

// FetchCurrentState reads the current buckets, users and policies from MinIO.
// The three resource kinds are fetched concurrently; the first failure cancels
// the rest via the shared errgroup context. Every call is bounded by the request
// timeout.
func (c *Client) FetchCurrentState(ctx context.Context) (*state.CurrentState, error) {
	return c.fetchCurrentState(ctx, "", nil)
}

func (c *Client) fetchCurrentState(ctx context.Context, excludedBucket string, wanted map[string]bool) (*state.CurrentState, error) {
	var (
		buckets  []state.BucketInfo
		users    []state.UserInfo
		policies []state.PolicyInfo
	)

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		buckets, err = c.fetchBuckets(gctx, excludedBucket, wanted)
		return err
	})
	g.Go(func() error {
		var err error
		users, err = c.fetchUsers(gctx)
		return err
	})
	g.Go(func() error {
		var err error
		policies, err = c.fetchPolicies(gctx)
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}

	return &state.CurrentState{Buckets: buckets, Users: users, Policies: policies}, nil
}

// fetchBuckets lists buckets and reads each bucket's attributes concurrently,
// at most Config.Concurrency buckets at a time.
func (c *Client) fetchBuckets(ctx context.Context, excludedBucket string, wanted map[string]bool) ([]state.BucketInfo, error) {
	listCtx, cancel := c.limits.read(ctx)
	defer cancel()
	list, err := c.S3.ListBuckets(listCtx)
	if err != nil {
		return nil, &apperrors.MinioError{Op: "list", Kind: apperrors.ResourceBucket, Cause: err}
	}
	list = slices.DeleteFunc(list, func(bucket miniogo.BucketInfo) bool {
		return bucket.Name == excludedBucket
	})

	out := make([]state.BucketInfo, len(list))
	g, gctx := c.limits.group(ctx)
	for i, b := range list {
		// Keep only the name for deletion checks outside the desired set.
		if wanted != nil && !wanted[b.Name] {
			out[i].Name = b.Name
			continue
		}
		g.Go(func() error {
			rctx, cancel := c.limits.read(gctx)
			defer cancel()
			info, err := c.fetchBucket(rctx, b.Name)
			if err != nil {
				return err
			}
			out[i] = info
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}

	slices.SortFunc(out, func(a, b state.BucketInfo) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// fetchBucket reads the attributes of one bucket that minio-manager manages.
// "Not configured" responses map to zero values.
func (c *Client) fetchBucket(ctx context.Context, name string) (state.BucketInfo, error) {
	info := state.BucketInfo{Name: name}
	fail := func(op string, err error) (state.BucketInfo, error) {
		return info, &apperrors.MinioError{Op: op, Kind: apperrors.ResourceBucket, Resource: name, Cause: err}
	}
	notConfigured := func(err error, code string) bool { return miniogo.ToErrorResponse(err).Code == code }

	// ListBuckets leaves the region empty; only GetBucketLocation returns it.
	region, err := c.S3.GetBucketLocation(ctx, name)
	if err != nil {
		return fail("get location", err)
	}
	info.Region = region

	ver, err := c.S3.GetBucketVersioning(ctx, name)
	if err != nil {
		return fail("get versioning", err)
	}
	info.Versioning = ver.Enabled()

	tags, err := c.S3.GetBucketTagging(ctx, name)
	switch {
	case err == nil && tags != nil:
		if m := tags.ToMap(); len(m) > 0 {
			info.Tags = m
		}
	case err != nil && !notConfigured(err, "NoSuchTagSet"):
		return fail("get tagging", err)
	}

	lock, _, _, _, err := c.S3.GetObjectLockConfig(ctx, name)
	switch {
	case err == nil:
		info.ObjectLocking = lock == "Enabled"
	case !notConfigured(err, "ObjectLockConfigurationNotFoundError"):
		return fail("get object lock", err)
	}

	quota, err := c.Admin.GetBucketQuota(ctx, name) // no quota: zero value, no error
	if err != nil {
		return fail("get quota", err)
	}
	info.QuotaBytes = quota.Size

	lc, err := c.S3.GetBucketLifecycle(ctx, name)
	switch {
	case err == nil:
		info.LifecycleDays, info.LifecycleDrift = managedExpiration(lc)
	case !notConfigured(err, "NoSuchLifecycleConfiguration"):
		return fail("get lifecycle", err)
	}

	return info, nil
}

// Only the rule we own should expire all objects without a filter.
func managedExpiration(cfg *lifecycle.Configuration) (int, string) {
	if cfg == nil {
		return 0, ""
	}
	for _, r := range cfg.Rules {
		if r.ID != lifecycleRuleID {
			continue
		}
		var drift []string
		if r.Status != "Enabled" {
			drift = append(drift, "not enabled")
		}
		if r.Prefix != "" || !r.RuleFilter.IsNull() {
			drift = append(drift, "filtered")
		}
		if r.Expiration.Days == 0 {
			drift = append(drift, "missing expiration days")
		}
		// Compare all other actions using the SDK's representation, which
		// normalizes empty XML elements and ignores XML namespace metadata.
		r.Status = "Enabled"
		r.Prefix = ""
		r.RuleFilter = lifecycle.Filter{}
		actual, err := json.Marshal(r)
		expected, wantErr := json.Marshal(expirationRule(int(r.Expiration.Days)))
		if err != nil || wantErr != nil || !bytes.Equal(actual, expected) {
			drift = append(drift, "additional lifecycle settings")
		}
		return int(r.Expiration.Days), strings.Join(drift, ", ")
	}
	return 0, ""
}

// fetchUsers lists users via the admin API and normalizes them into UserInfo.
func (c *Client) fetchUsers(ctx context.Context) ([]state.UserInfo, error) {
	ctx, cancel := c.limits.read(ctx)
	defer cancel()
	m, err := c.Admin.ListUsers(ctx)
	if err != nil {
		return nil, &apperrors.MinioError{Op: "list", Kind: apperrors.ResourceUser, Cause: err}
	}

	out := make([]state.UserInfo, 0, len(m))
	for name, ui := range m {
		out = append(out, state.UserInfo{
			Name:     name,
			Enabled:  ui.Status == madmin.AccountEnabled,
			Policies: splitPolicies(ui.PolicyName),
		})
	}
	slices.SortFunc(out, func(a, b state.UserInfo) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// fetchPolicies lists canned policies with their raw documents.
func (c *Client) fetchPolicies(ctx context.Context) ([]state.PolicyInfo, error) {
	ctx, cancel := c.limits.read(ctx)
	defer cancel()
	m, err := c.Admin.ListCannedPolicies(ctx)
	if err != nil {
		return nil, &apperrors.MinioError{Op: "list", Kind: apperrors.ResourcePolicy, Cause: err}
	}

	out := make([]state.PolicyInfo, 0, len(m))
	for name, doc := range m {
		out = append(out, state.PolicyInfo{Name: name, Document: json.RawMessage(doc)})
	}
	slices.SortFunc(out, func(a, b state.PolicyInfo) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// splitPolicies parses MinIO's comma-separated PolicyName field into a slice,
// dropping empty entries. Returns nil when no policies are attached.
func splitPolicies(policyName string) []string {
	if policyName == "" {
		return nil
	}
	var out []string
	for p := range strings.SplitSeq(policyName, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
