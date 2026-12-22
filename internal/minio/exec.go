package minio

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/grizzlybite/minio-manager/internal/shutdown"
	"golang.org/x/sync/errgroup"
)

// Defaults used when Config leaves the limits unset.
const (
	DefaultConcurrency    = 10
	DefaultRequestTimeout = 30 * time.Second
)

// limits is the concurrency and timeout policy for calls to MinIO.
type limits struct {
	concurrency int           // max operations in flight per errgroup
	timeout     time.Duration // per read call / per mutating operation
}

func newLimits(concurrency int, timeout time.Duration) limits {
	if concurrency < 1 {
		concurrency = DefaultConcurrency
	}
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	return limits{concurrency: concurrency, timeout: timeout}
}

// group returns an errgroup that runs at most l.concurrency goroutines at once;
// further Go calls block until a slot frees up.
func (l limits) group(ctx context.Context) (*errgroup.Group, context.Context) {
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(l.concurrency)
	return g, gctx
}

// read bounds a read-only call by the request timeout. Reads follow ctx's
// cancellation: aborting them never leaves MinIO in a partial state.
func (l limits) read(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, l.timeout)
}

// mutationBatch collects every failure in one phase, in scheduling order.
// Only the coordinator schedules operations or waits for the batch.
type mutationBatch struct {
	limits limits
	group  errgroup.Group
	errs   []*error
}

func (l limits) mutations() *mutationBatch {
	batch := &mutationBatch{limits: l}
	batch.group.SetLimit(l.concurrency)
	return batch
}

// run schedules a mutation that follows graceful shutdown before it starts.
// Once started, it has its own request timeout and follows forced shutdown.
func (b *mutationBatch) run(ctx context.Context, op func(context.Context) error) {
	result := new(error)
	b.errs = append(b.errs, result)
	b.group.Go(func() error {
		if ctx.Err() != nil {
			return nil
		}
		opCtx, cancel := context.WithTimeout(shutdown.Detach(ctx), b.limits.timeout)
		defer cancel()
		*result = op(opCtx)
		return nil
	})
}

func (b *mutationBatch) wait(ctx context.Context) error {
	_ = b.group.Wait() // operations report failures through their own slots
	var errs []error
	for _, result := range b.errs {
		if *result != nil {
			errs = append(errs, *result)
		}
	}
	if cause := context.Cause(ctx); cause != nil &&
		!slices.ContainsFunc(errs, func(err error) bool { return errors.Is(err, cause) }) {
		errs = append(errs, cause)
	}
	return errors.Join(errs...)
}
