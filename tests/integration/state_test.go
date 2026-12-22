//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/grizzlybite/minio-manager/internal/config"
	mm "github.com/grizzlybite/minio-manager/internal/minio"
	"github.com/grizzlybite/minio-manager/internal/state"
	madmin "github.com/minio/madmin-go/v4"
	miniogo "github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/lifecycle"
)

// converge plans and applies cfg, failing the test on error.
func converge(t *testing.T, ctx context.Context, rec *mm.Reconciler, cfg *config.Config, prune bool) state.DiffResult {
	t.Helper()
	diff, err := rec.Plan(ctx, cfg.ToDesired(), prune)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if err := rec.Apply(ctx, diff); err != nil {
		t.Fatalf("apply: %v", err)
	}
	return diff
}

// TestBucketDriftIsDetectedAndApplied: quota and lifecycle changes on an
// existing bucket are planned and applied, lifecycle rules set outside
// minio-manager survive, and immutable attributes only produce warnings.
func TestBucketDriftIsDetectedAndApplied(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	client := newClient(t, endpoint)
	rec := mm.NewReconciler(client, mm.ReconcilerOptions{AllowBucketReset: true})
	converge(t, ctx, rec, &config.Config{Buckets: []config.Bucket{{Name: "drift", QuotaGB: 1, LifecycleDays: 7}}}, false)

	// A rule added by hand, next to the minio-manager one.
	cur, err := client.S3.GetBucketLifecycle(ctx, "drift")
	if err != nil {
		t.Fatalf("get lifecycle: %v", err)
	}
	cur.Rules = append(cur.Rules, lifecycle.Rule{
		ID: "team-archive", Status: "Enabled",
		RuleFilter: lifecycle.Filter{Prefix: "archive/"},
		Expiration: lifecycle.Expiration{Days: 365},
	})
	if err := client.S3.SetBucketLifecycle(ctx, "drift", cur); err != nil {
		t.Fatalf("set foreign lifecycle rule: %v", err)
	}

	changed := &config.Config{Buckets: []config.Bucket{{Name: "drift", QuotaGB: 2, ObjectLocking: true}}}
	diff, err := rec.Plan(ctx, changed.ToDesired(), false)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(diff.BucketsToUpdate) != 1 {
		t.Fatalf("BucketsToUpdate = %+v, want drift", diff.BucketsToUpdate)
	}
	want := []state.Change{{Field: "quota_gb", From: "1", To: "2"}, {Field: "lifecycle_days", From: "7", To: "none"}}
	if got := diff.BucketsToUpdate[0].Changes; !slices.Equal(got, want) {
		t.Errorf("changes = %+v, want %+v", got, want)
	}
	if len(diff.Warnings) != 1 || diff.Warnings[0].Name != "drift" {
		t.Errorf("warnings = %+v, want the object_locking warning", diff.Warnings)
	}
	if err := rec.Apply(ctx, diff); err != nil {
		t.Fatalf("apply: %v", err)
	}

	quota, err := client.Admin.GetBucketQuota(ctx, "drift")
	if err != nil || quota.Size != 2<<30 || quota.Type != madmin.HardQuota {
		t.Errorf("quota = %+v (err %v), want hard 2 GiB", quota, err)
	}
	lc, err := client.S3.GetBucketLifecycle(ctx, "drift")
	if err != nil {
		t.Fatalf("get lifecycle: %v", err)
	}
	if len(lc.Rules) != 1 || lc.Rules[0].ID != "team-archive" {
		t.Errorf("lifecycle rules = %+v, want only the foreign team-archive rule", lc.Rules)
	}

	again, err := rec.Plan(ctx, changed.ToDesired(), false)
	if err != nil {
		t.Fatalf("re-plan: %v", err)
	}
	if !again.Empty() {
		t.Errorf("expected empty plan after drift apply, got: %+v", again)
	}
}

// TestPruneOnlyManaged: --prune deletes what minio-manager created and keeps
// resources made by hand, reporting them as unmanaged.
func TestPruneOnlyManaged(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	client := newClient(t, endpoint)
	if err := client.S3.MakeBucket(ctx, "hand-made", miniogo.MakeBucketOptions{}); err != nil {
		t.Fatalf("make bucket: %v", err)
	}
	if err := client.Admin.AddUser(ctx, "hand-user", "handpassword123"); err != nil {
		t.Fatalf("add user: %v", err)
	}

	rec := mm.NewReconciler(client, mm.ReconcilerOptions{AllowEmptyConfig: true})
	converge(t, ctx, rec, sampleConfig(), false)

	diff := converge(t, ctx, rec, &config.Config{}, true)
	if !slices.Equal(diff.BucketsToDelete, []string{"data-bucket"}) || !slices.Equal(diff.UsersToDelete, []string{"alice"}) {
		t.Errorf("deletions = %v / %v, want only resources created by minio-manager", diff.BucketsToDelete, diff.UsersToDelete)
	}
	if !slices.Equal(diff.Unmanaged.Buckets, []string{"hand-made"}) || !slices.Equal(diff.Unmanaged.Users, []string{"hand-user"}) {
		t.Errorf("unmanaged = %+v, want hand-made / hand-user", diff.Unmanaged)
	}

	cur, err := client.FetchCurrentState(ctx)
	if err != nil {
		t.Fatalf("fetch state: %v", err)
	}
	if !hasBucket(cur.Buckets, "hand-made") || !hasUser(cur.Users, "hand-user") {
		t.Error("prune deleted resources it did not create")
	}
	if hasBucket(cur.Buckets, "data-bucket") || hasUser(cur.Users, "alice") || hasPolicy(cur.Policies, "rw-data-bucket") {
		t.Error("managed resources were not pruned")
	}
	managed, err := client.LoadManaged(ctx, mm.DefaultStateBucket, mm.DefaultStateName+".json")
	if err != nil || managed.Len() != 0 {
		t.Errorf("state after full prune = %+v (err %v), want empty", managed, err)
	}
}

// TestPruneKeepsNonEmptyBucket: a managed bucket that still holds objects is
// not deleted (RemoveBucket would fail mid-prune) and stays managed.
func TestPruneKeepsNonEmptyBucket(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	client := newClient(t, endpoint)
	rec := mm.NewReconciler(client, mm.ReconcilerOptions{})
	converge(t, ctx, rec, &config.Config{Buckets: []config.Bucket{{Name: "full"}}}, false)
	if _, err := client.S3.PutObject(ctx, "full", "obj", bytes.NewReader([]byte("x")), 1, miniogo.PutObjectOptions{}); err != nil {
		t.Fatalf("put object: %v", err)
	}

	diff := converge(t, ctx, rec, &config.Config{}, true)
	if len(diff.BucketsToDelete) != 0 || len(diff.Warnings) != 1 || diff.Warnings[0].Name != "full" {
		t.Errorf("deletions = %v, warnings = %+v; want the non-empty bucket kept with a warning", diff.BucketsToDelete, diff.Warnings)
	}
	exists, err := client.S3.BucketExists(ctx, "full")
	if err != nil || !exists {
		t.Errorf("non-empty bucket deleted (exists=%v, err=%v)", exists, err)
	}
	managed, err := client.LoadManaged(ctx, mm.DefaultStateBucket, mm.DefaultStateName+".json")
	if err != nil || !slices.Equal(managed.Buckets, []string{"full"}) {
		t.Errorf("state = %+v (err %v), want the kept bucket still managed", managed, err)
	}
}

// TestAdoptThenPrune: an existing bucket declared in the config is recorded as
// managed only with --adopt, after which --prune may delete it.
func TestAdoptThenPrune(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	client := newClient(t, endpoint)
	if err := client.S3.MakeBucket(ctx, "legacy", miniogo.MakeBucketOptions{}); err != nil {
		t.Fatalf("make bucket: %v", err)
	}
	cfg := &config.Config{Buckets: []config.Bucket{{Name: "legacy"}}}

	plain, err := mm.NewReconciler(client, mm.ReconcilerOptions{}).Plan(ctx, cfg.ToDesired(), false)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if plain.Adopt.Len() != 0 || !plain.Empty() {
		t.Errorf("without --adopt nothing should be adopted: %+v", plain.Adopt)
	}

	diff := converge(t, ctx, mm.NewReconciler(client, mm.ReconcilerOptions{Adopt: true}), cfg, false)
	if !slices.Equal(diff.Adopt.Buckets, []string{"legacy"}) {
		t.Errorf("Adopt = %+v, want legacy", diff.Adopt)
	}

	pruned := converge(t, ctx, mm.NewReconciler(client, mm.ReconcilerOptions{AllowEmptyConfig: true}), &config.Config{}, true)
	if !slices.Equal(pruned.BucketsToDelete, []string{"legacy"}) {
		t.Errorf("BucketsToDelete = %v, want the adopted bucket", pruned.BucketsToDelete)
	}
	if exists, _ := client.S3.BucketExists(ctx, "legacy"); exists {
		t.Error("adopted bucket was not pruned")
	}
}

func TestStatePathsIsolateConfigs(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	client := newClient(t, endpoint)
	teamA := mm.NewReconciler(client, mm.ReconcilerOptions{StateName: "team-a"})
	const teamBPath = "teams/team-b/prod.json"
	teamB := mm.NewReconciler(client, mm.ReconcilerOptions{AllowEmptyConfig: true, StatePath: teamBPath})

	converge(t, ctx, teamA, &config.Config{Buckets: []config.Bucket{{Name: "bucket-a"}}}, false)
	converge(t, ctx, teamB, &config.Config{Buckets: []config.Bucket{{Name: "bucket-b"}}}, false)
	managed, err := client.LoadManaged(ctx, mm.DefaultStateBucket, teamBPath)
	if err != nil || !slices.Equal(managed.Buckets, []string{"bucket-b"}) {
		t.Fatalf("state at %s: got %+v, %v; want bucket-b", teamBPath, managed, err)
	}
	diff := converge(t, ctx, teamB, &config.Config{}, true)

	if !slices.Equal(diff.BucketsToDelete, []string{"bucket-b"}) || !slices.Contains(diff.Unmanaged.Buckets, "bucket-a") {
		t.Errorf("team-b prune: deletions %v, unmanaged %+v; must not touch team-a's bucket", diff.BucketsToDelete, diff.Unmanaged)
	}
	if exists, _ := client.S3.BucketExists(ctx, "bucket-a"); !exists {
		t.Error("team-b pruned team-a's bucket")
	}
}

func TestApplyWithoutState(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	client := newClient(t, endpoint)
	rec := mm.NewReconciler(client, mm.ReconcilerOptions{DisableState: true})
	cfg := sampleConfig()
	converge(t, ctx, rec, cfg, false)

	if exists, err := client.S3.BucketExists(ctx, mm.DefaultStateBucket); err != nil || exists {
		t.Fatalf("state bucket exists=%v, error=%v; want no state bucket", exists, err)
	}
	oldState := state.Managed{Buckets: []string{"previously-managed"}}
	if err := client.SaveManaged(ctx, mm.DefaultStateBucket, mm.DefaultStateName+".json", oldState); err != nil {
		t.Fatal(err)
	}
	second, err := rec.Plan(ctx, cfg.ToDesired(), false)
	if err != nil || len(second.UsersToUpdate) != 1 || !state.HasChange(second.UsersToUpdate[0].Changes, "password") || second.Managed.Len() > 0 {
		t.Fatalf("second plan = %+v, error=%v; want a password refresh without managed state", second, err)
	}

	if _, err := rec.Plan(ctx, cfg.ToDesired(), true); err == nil {
		t.Fatal("expected prune to require state")
	}
	adopt := mm.NewReconciler(client, mm.ReconcilerOptions{DisableState: true, Adopt: true})
	if _, err := adopt.Plan(ctx, cfg.ToDesired(), false); err == nil {
		t.Fatal("expected adopt to require state")
	}
}

func TestOwnershipAndPasswordLifecycle(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	ctx := t.Context()
	client := newClient(t, endpoint)
	rec := mm.NewReconciler(client, mm.ReconcilerOptions{})
	cfg := sampleConfig()
	converge(t, ctx, rec, cfg, false)
	old := cfg.Users[0].Password
	cfg.Users[0].Password = "new-secret-value"
	cfg.Users[0].Policies = []string{"readonly"}
	other := mm.NewReconciler(client, mm.ReconcilerOptions{StateName: "other"})
	if _, err := other.Plan(ctx, cfg.ToDesired(), false); err == nil {
		t.Fatal("unmanaged update allowed")
	}
	converge(t, ctx, rec, cfg, false)
	check := func(password string) {
		t.Helper()
		user, err := mm.NewClient(mm.Config{Endpoint: endpoint, AccessKey: "alice", SecretKey: password})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := user.S3.ListBuckets(ctx); err != nil {
			t.Fatalf("expected working credentials: %v", err)
		}
	}
	check(old)
	cfg.Users[0].Enabled = false
	converge(t, ctx, rec, cfg, false)
	info, err := client.Admin.GetUserInfo(ctx, "alice")
	if err != nil || info.Status != madmin.AccountDisabled {
		t.Fatal("user was not disabled", err)
	}
	cfg.Users[0].Enabled = true
	converge(t, ctx, rec, cfg, false)
	check(old)
	converge(t, ctx, mm.NewReconciler(client, mm.ReconcilerOptions{RotatePassword: "alice"}), cfg, false)
	check(cfg.Users[0].Password)
	cfg.Users[0].Password = "another-secret-value"
	converge(t, ctx, mm.NewReconciler(client, mm.ReconcilerOptions{DisableState: true}), cfg, false)
	check(cfg.Users[0].Password)
	cfg.Users[0].Policies = nil
	converge(t, ctx, rec, cfg, false)
	info, err = client.Admin.GetUserInfo(ctx, "alice")
	if err != nil || info.PolicyName != "" {
		t.Fatal("direct policies not cleared", err)
	}
}

func TestPartialFailureRetry(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	ctx := t.Context()
	client := newClient(t, endpoint)
	rec := mm.NewReconciler(client, mm.ReconcilerOptions{})
	cfg := sampleConfig()
	d, err := rec.Plan(ctx, cfg.ToDesired(), false)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a failure after MakeBucket, bypassing normal YAML validation.
	d.BucketsToCreate[0].Tags = map[string]string{"bad!": "invalid"}
	stats, err := rec.ApplyWithStats(ctx, d)
	if err == nil || !strings.Contains(err.Error(), "bucket created, setup failed") || stats.Created != 2 || stats.Failed != 1 {
		t.Fatalf("stats %+v error %v", stats, err)
	}
	retry := converge(t, ctx, rec, cfg, false)
	if len(retry.BucketsToUpdate) != 1 || len(retry.UsersToCreate) != 0 {
		t.Fatal("unexpected retry")
	}
	if !converge(t, ctx, rec, cfg, false).Empty() {
		t.Fatal("failed to converge")
	}
}

func TestDisabledAndConflictingPolicies(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	ctx := t.Context()
	client := newClient(t, endpoint)
	rec := mm.NewReconciler(client, mm.ReconcilerOptions{})
	cfg := sampleConfig()
	cfg.Users[0].Enabled = false
	converge(t, ctx, rec, cfg, false)
	info, err := client.Admin.GetUserInfo(ctx, "alice")
	if err != nil || info.Status != madmin.AccountDisabled || info.PolicyName != "rw-data-bucket" {
		t.Fatalf("disabled user status=%v policies=%s err=%v", info.Status, info.PolicyName, err)
	}
	if !converge(t, ctx, rec, cfg, false).Empty() {
		t.Fatal("disabled account did not converge")
	}
	cfg.Users[0].Policies = []string{"readonly"}
	pending := converge(t, ctx, rec, cfg, false)
	if !pending.Empty() || len(pending.Warnings) != 1 {
		t.Fatal("expected deferred association")
	}
	cfg.Users[0].Enabled = true
	converge(t, ctx, rec, cfg, false)
	if !converge(t, ctx, rec, cfg, false).Empty() {
		t.Fatal("deferred policies were not applied")
	}
	cfg.Users[0].Name = "new-user"
	cfg.Users[0].Policies = []string{"rw-data-bucket"}
	cfg.Policies[0].Statements[0].Actions = []string{"s3:GetObject"}
	create := mm.NewReconciler(client, mm.ReconcilerOptions{ExistingResources: state.CreateOnly})
	if _, err := create.Plan(ctx, cfg.ToDesired(), false); err == nil {
		t.Fatal("conflicting grant was allowed")
	}
	empty, err := rec.Plan(ctx, state.DesiredState{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Apply(ctx, empty); err == nil {
		t.Fatal("unconfirmed empty config pruned resources")
	}
	if _, err := client.Admin.GetUserInfo(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleScopeAndStatus(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	ctx := t.Context()
	client := newClient(t, endpoint)
	rec := mm.NewReconciler(client, mm.ReconcilerOptions{})
	cfg := &config.Config{Buckets: []config.Bucket{{Name: "expiration-test", LifecycleDays: 30}}}
	converge(t, ctx, rec, cfg, false)
	lc, err := client.S3.GetBucketLifecycle(ctx, "expiration-test")
	if err != nil {
		t.Fatal(err)
	}
	lc.Rules[0].Status = "Disabled"
	lc.Rules[0].RuleFilter.Prefix = "limited/"
	if err := client.S3.SetBucketLifecycle(ctx, "expiration-test", lc); err != nil {
		t.Fatal(err)
	}
	if len(converge(t, ctx, rec, cfg, false).BucketsToUpdate) != 1 {
		t.Fatal("missed rule drift")
	}
	if !converge(t, ctx, rec, cfg, false).Empty() {
		t.Fatal("rule drift was not corrected")
	}
}
