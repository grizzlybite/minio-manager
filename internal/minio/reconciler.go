package minio

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/grizzlybite/minio-manager/internal/shutdown"
	"github.com/grizzlybite/minio-manager/internal/state"
)

// ReconcilerOptions configure where the managed-resources state is kept and
// whether existing resources are adopted.
type ReconcilerOptions struct {
	ExistingResources string
	RotatePassword    string
	DisableState      bool   // reconcile resources without reading or writing managed state
	StateBucket       string // bucket holding the state (default DefaultStateBucket)
	StateName         string // state object name, one per config sharing a cluster (default DefaultStateName)
	StatePath         string // exact object key, when configured in place of StateName
	// Adopt records desired resources that already exist but were not created
	// by minio-manager as managed, so a later --prune may delete them.
	Adopt bool
	// AllowBucketReset permits explicitly requested clears of existing bucket settings.
	AllowBucketReset bool
	// AllowEmptyConfig confirms prune when the desired resource set is empty.
	AllowEmptyConfig bool
}

// Reconciler computes and applies the difference between the desired
// configuration and the current MinIO state.
type Reconciler struct {
	client *Client
	counts *operationCounts
	opts   ReconcilerOptions
}

// NewReconciler returns a Reconciler bound to the given client.
func NewReconciler(client *Client, opts ReconcilerOptions) *Reconciler {
	opts.StateBucket = cmp.Or(opts.StateBucket, DefaultStateBucket)
	opts.StatePath = cmp.Or(opts.StatePath, cmp.Or(opts.StateName, DefaultStateName)+".json")
	return &Reconciler{client: client, opts: opts}
}

// Plan fetches the current MinIO state and the managed-resources state, and
// computes the diff against desired. Deletions are limited to resources
// minio-manager created (the rest go to Unmanaged); with prune, non-empty
// buckets are dropped from the deletions with a warning. The state bucket
// itself is never part of the diff.
func (r *Reconciler) Plan(ctx context.Context, desired state.DesiredState, prune bool) (state.DiffResult, error) {
	if err := r.checkStateMode(prune, r.opts.Adopt); err != nil {
		return state.DiffResult{}, err
	}
	wanted := make(map[string]bool, len(desired.Buckets))
	for _, b := range desired.Buckets {
		wanted[b.Name] = true
	}
	var (
		current *state.CurrentState
		managed state.Managed
	)
	g, gctx := r.client.limits.group(ctx)
	g.Go(func() (err error) {
		current, err = r.client.fetchCurrentState(gctx, r.opts.StateBucket, wanted)
		return err
	})
	if !r.opts.DisableState {
		g.Go(func() (err error) {
			managed, err = r.client.LoadManaged(gctx, r.opts.StateBucket, r.opts.StatePath)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return state.DiffResult{}, fmt.Errorf("fetch current state: %w", err)
	}
	diff := state.Diff(desired, *current)
	diff.ProtectBucketResets(r.opts.AllowBucketReset)
	diff.Prune = prune
	diff.RestrictDeletions(managed)
	if r.opts.Adopt {
		diff.Adopt = state.Adoptable(desired, *current, managed)
	}
	if err := diff.PrepareUpdates(desired, *current, r.opts.ExistingResources, r.opts.DisableState, r.opts.RotatePassword); err != nil {
		return state.DiffResult{}, err
	}
	if prune {
		if err := r.keepNonEmptyBuckets(ctx, &diff); err != nil {
			return state.DiffResult{}, err
		}
	}
	return diff, nil
}

// keepNonEmptyBuckets removes buckets that still hold objects from the
// deletions and warns about them: RemoveBucket would fail on them midway
// through the prune.
func (r *Reconciler) keepNonEmptyBuckets(ctx context.Context, diff *state.DiffResult) error {
	empty := make([]bool, len(diff.BucketsToDelete))
	g, gctx := r.client.limits.group(ctx)
	for i, name := range diff.BucketsToDelete {
		g.Go(func() (err error) {
			empty[i], err = r.client.bucketEmpty(gctx, name)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return fmt.Errorf("check buckets to prune: %w", err)
	}

	var keep []string
	for i, name := range diff.BucketsToDelete {
		if empty[i] {
			keep = append(keep, name)
			continue
		}
		diff.Warnings = append(diff.Warnings, state.Warning{Kind: "bucket", Name: name,
			Message: "not empty, so it is not deleted; empty it (including object versions) to prune it"})
	}
	diff.BucketsToDelete = keep
	return nil
}

// Apply converges MinIO to the desired state in ordered phases:
//
//	Phase 1: create/update policies (users depend on them);
//	Phase 2: create/update buckets and users in parallel;
//	Phase 3: when Prune is set, delete users -> policies -> buckets.
//
// Within each phase independent operations run concurrently, at most
// Config.Concurrency at a time. Independent failures are collected within the
// phase. A failed phase blocks the following phases. Graceful shutdown stops
// new operations from starting and lets started operations finish.
//
// The managed-resources state is updated with what was created, adopted and
// deleted, and saved even when apply fails or is interrupted, so nothing that
// minio-manager created is lost from it.
func (r *Reconciler) Apply(ctx context.Context, diff state.DiffResult) error {
	_, err := r.ApplyWithStats(ctx, diff)
	return err
}

type ApplyStats struct{ Created, Updated, Deleted, Failed int64 }
type operationCounts struct{ created, updated, deleted, failed atomic.Int64 }

func (r *Reconciler) run(ctx context.Context, batch *mutationBatch, counter *atomic.Int64, fn func(context.Context) error) {
	batch.run(ctx, func(ctx context.Context) error {
		if err := fn(ctx); err != nil {
			r.counts.failed.Add(1)
			return err
		}
		counter.Add(1)
		return nil
	})
}

// ApplyWithStats counts completed resource operations, including partial runs.
func (r Reconciler) ApplyWithStats(ctx context.Context, diff state.DiffResult) (ApplyStats, error) {
	c := new(operationCounts)
	r.counts = c
	err := r.apply(ctx, diff)
	return ApplyStats{c.created.Load(), c.updated.Load(), c.deleted.Load(), c.failed.Load()}, err
}
func (r *Reconciler) apply(ctx context.Context, diff state.DiffResult) (err error) {
	if err := r.checkStateMode(diff.Prune, r.opts.Adopt || diff.Adopt.Len() > 0); err != nil {
		return err
	}
	if diff.Prune && diff.EmptyConfig && !r.opts.AllowEmptyConfig && len(diff.UsersToDelete)+len(diff.BucketsToDelete)+len(diff.PoliciesToDelete) > 0 {
		return errors.New("empty configuration would remove managed resources, review plan --prune and confirm with --allow-empty-config")
	}
	var rec *stateRecorder
	if !r.opts.DisableState {
		rec = newStateRecorder(diff.Managed, diff.Adopt)
		defer func() { err = errors.Join(err, r.saveState(ctx, diff.Managed, rec.managed())) }()
	}

	if err := r.applyPolicies(ctx, diff, rec); err != nil {
		return fmt.Errorf("policies apply: %w", err)
	}
	if err := r.applyBucketsAndUsers(ctx, diff, rec); err != nil {
		return fmt.Errorf("resources apply: %w", err)
	}
	if !diff.Prune {
		return nil
	}
	if err := r.prune(ctx, diff, rec); err != nil {
		return fmt.Errorf("prune: %w", err)
	}
	return nil
}

func (r *Reconciler) checkStateMode(prune, adopt bool) error {
	if r.opts.ExistingResources == state.CreateOnly && (prune || adopt) {
		return errors.New("create-only cannot be combined with --prune or --adopt")
	}
	if r.opts.DisableState && (prune || adopt) {
		return errors.New("--prune and --adopt require state. Set state.enabled: true or remove these flags")
	}
	return nil
}

// saveState writes the managed-resources state when it changed. It runs on a
// detached context bounded by the request timeout, so it also completes after
// a failure, a run timeout or a graceful shutdown.
func (r *Reconciler) saveState(ctx context.Context, before, after state.Managed) error {
	if after.Equal(before) {
		return nil
	}
	ctx, cancel := context.WithTimeout(shutdown.Detach(ctx), r.client.limits.timeout)
	defer cancel()
	if err := r.client.SaveManaged(ctx, r.opts.StateBucket, r.opts.StatePath, after); err != nil {
		return fmt.Errorf("save state %s/%s: %w", r.opts.StateBucket, r.opts.StatePath, err)
	}
	return nil
}

// applyPolicies runs phase 1.
func (r *Reconciler) applyPolicies(ctx context.Context, diff state.DiffResult, rec *stateRecorder) error {
	batch := r.client.limits.mutations()
	for _, p := range diff.PoliciesToCreate {
		r.run(ctx, batch, &r.counts.created, func(ctx context.Context) error {
			if err := r.client.CreatePolicy(ctx, p); err != nil {
				return err
			}
			rec.record(func(s state.ResourceSet) { s.Policies[p.Name] = true })
			return nil
		})
	}
	for _, p := range diff.PoliciesToUpdate {
		r.run(ctx, batch, &r.counts.updated, func(ctx context.Context) error { return r.client.UpdatePolicy(ctx, p) })
	}
	return batch.wait(ctx)
}

// applyBucketsAndUsers runs phase 2.
func (r *Reconciler) applyBucketsAndUsers(ctx context.Context, diff state.DiffResult, rec *stateRecorder) error {
	batch := r.client.limits.mutations()
	for _, b := range diff.BucketsToCreate {
		r.run(ctx, batch, &r.counts.created, func(ctx context.Context) error {
			created, err := r.client.CreateBucket(ctx, b)
			if created {
				rec.record(func(s state.ResourceSet) { s.Buckets[b.Name] = true })
			}
			return err
		})
	}
	for _, b := range diff.BucketsToUpdate {
		r.run(ctx, batch, &r.counts.updated, func(ctx context.Context) error { return r.client.UpdateBucket(ctx, b) })
	}
	for _, u := range diff.UsersToCreate {
		r.run(ctx, batch, &r.counts.created, func(ctx context.Context) error {
			created, err := r.client.CreateUser(ctx, u)
			if created {
				rec.record(func(s state.ResourceSet) { s.Users[u.Name] = true })
			}
			return err
		})
	}
	for _, u := range diff.UsersToUpdate {
		r.run(ctx, batch, &r.counts.updated, func(ctx context.Context) error { return r.client.UpdateUser(ctx, u) })
	}
	return batch.wait(ctx)
}

// prune runs phase 3: deletions in dependency-safe order (users first, since
// they reference policies; then policies; then buckets).
func (r *Reconciler) prune(ctx context.Context, diff state.DiffResult, rec *stateRecorder) error {
	steps := []struct {
		names []string
		del   func(context.Context, string) error
		set   func(state.ResourceSet) map[string]bool
	}{
		{diff.UsersToDelete, r.client.DeleteUser, func(s state.ResourceSet) map[string]bool { return s.Users }},
		{diff.PoliciesToDelete, r.client.DeletePolicy, func(s state.ResourceSet) map[string]bool { return s.Policies }},
		{diff.BucketsToDelete, r.client.DeleteBucket, func(s state.ResourceSet) map[string]bool { return s.Buckets }},
	}
	for _, step := range steps {
		if err := r.deleteEach(ctx, step.names, step.del, func(name string) {
			rec.record(func(s state.ResourceSet) { delete(step.set(s), name) })
		}); err != nil {
			return err
		}
	}
	return nil
}

// deleteEach removes each named resource concurrently using del, calling
// deleted for every successful deletion.
func (r *Reconciler) deleteEach(ctx context.Context, names []string, del func(context.Context, string) error, deleted func(string)) error {
	if len(names) == 0 {
		return nil
	}
	batch := r.client.limits.mutations()
	for _, name := range names {
		r.run(ctx, batch, &r.counts.deleted, func(ctx context.Context) error {
			if err := del(ctx, name); err != nil {
				return err
			}
			deleted(name)
			return nil
		})
	}
	return batch.wait(ctx)
}

// stateRecorder accumulates the managed-resources set while apply runs. It is
// safe for concurrent use by the phase goroutines.
type stateRecorder struct {
	mu  sync.Mutex
	set state.ResourceSet
}

func newStateRecorder(managed, adopt state.Managed) *stateRecorder {
	set := managed.Set()
	add := func(dst map[string]bool, names []string) {
		for _, n := range names {
			dst[n] = true
		}
	}
	add(set.Buckets, adopt.Buckets)
	add(set.Users, adopt.Users)
	add(set.Policies, adopt.Policies)
	return &stateRecorder{set: set}
}

// record applies change to the set under the lock.
func (s *stateRecorder) record(change func(state.ResourceSet)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s.set)
}

// managed returns the recorded set as a sorted Managed list.
func (s *stateRecorder) managed() state.Managed {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.set.Managed()
}
