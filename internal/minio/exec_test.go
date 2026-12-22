package minio

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grizzlybite/minio-manager/internal/shutdown"
)

func TestNewLimitsDefaults(t *testing.T) {
	t.Parallel()
	l := newLimits(0, 0)
	if l.concurrency != DefaultConcurrency || l.timeout != DefaultRequestTimeout {
		t.Errorf("newLimits(0, 0) = %+v, want defaults", l)
	}
}

func TestMutateRespectsConcurrency(t *testing.T) {
	t.Parallel()
	const limit, ops = 3, 20
	l := newLimits(limit, time.Second)

	var cur, peak atomic.Int32
	ctx := t.Context()
	batch := l.mutations()
	for range ops {
		batch.run(ctx, func(context.Context) error {
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			cur.Add(-1)
			return nil
		})
	}
	if err := batch.wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if p := peak.Load(); p > limit || p < 2 {
		t.Errorf("peak concurrency = %d, want 2..%d (parallel, but bounded)", p, limit)
	}
}

func TestMutateCollectsFailuresAndContinues(t *testing.T) {
	t.Parallel()
	l := newLimits(1, time.Second)
	batch := l.mutations()
	first, second := errors.New("first"), errors.New("second")
	var finished bool

	batch.run(t.Context(), func(context.Context) error { return first })
	batch.run(t.Context(), func(context.Context) error { return second })
	batch.run(t.Context(), func(context.Context) error { finished = true; return nil })

	if err := batch.wait(t.Context()); !errors.Is(err, first) || !errors.Is(err, second) || !finished {
		t.Fatalf("wait = %v, finished = %v, want both errors and independent success", err, finished)
	}
}

func TestMutateGracefulAndForcedShutdown(t *testing.T) {
	t.Parallel()
	hard, hardCancel := context.WithCancel(t.Context())
	defer hardCancel()
	soft, softCancel := context.WithCancel(hard)
	ctx := shutdown.WithHard(soft, hard)

	l := newLimits(1, time.Second)
	batch := l.mutations()
	started := make(chan struct{})
	result := make(chan error, 1)
	batch.run(ctx, func(opCtx context.Context) error {
		close(started)
		softCancel() // graceful shutdown: must not reach the operation
		if err := opCtx.Err(); err != nil {
			result <- err
			return err
		}
		hardCancel() // forced shutdown: must reach it
		<-opCtx.Done()
		result <- nil
		return opCtx.Err()
	})
	<-started
	if err := <-result; err != nil {
		t.Fatalf("graceful shutdown cancelled the in-flight operation: %v", err)
	}
	if err := batch.wait(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Wait = %v, want context.Canceled from the forced shutdown", err)
	}
}

func TestMutateTimeout(t *testing.T) {
	t.Parallel()
	l := newLimits(1, 20*time.Millisecond)
	ctx := t.Context()
	batch := l.mutations()
	batch.run(ctx, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if err := batch.wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Wait = %v, want context.DeadlineExceeded", err)
	}
}

// An operation skipped by graceful shutdown reports the signal cause, which
// still matches context.Canceled (exit status 130).
func TestMutateNotStartedReportsCause(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(fmt.Errorf("%w: received terminated", context.Canceled))

	l := newLimits(1, time.Second)
	batch := l.mutations()
	batch.run(ctx, func(context.Context) error {
		t.Error("operation started after shutdown")
		return nil
	})
	err := batch.wait(ctx)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "received terminated") {
		t.Errorf("err = %v, want context.Canceled with the signal cause", err)
	}
}
