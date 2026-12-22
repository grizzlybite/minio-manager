package shutdown_test

import (
	"context"
	"testing"

	"github.com/grizzlybite/minio-manager/internal/shutdown"
)

func TestDetach(t *testing.T) {
	t.Parallel()

	hard, hardCancel := context.WithCancel(t.Context())
	defer hardCancel()
	soft, softCancel := context.WithCancel(hard)
	ctx := shutdown.WithHard(soft, hard)

	// A derived context (as errgroup or a run timeout would create) still
	// resolves to the hard context.
	child, childCancel := context.WithCancel(ctx)
	defer childCancel()
	op := shutdown.Detach(child)

	softCancel()
	if err := op.Err(); err != nil {
		t.Fatalf("detached context cancelled by soft shutdown: %v", err)
	}
	hardCancel()
	if op.Err() == nil {
		t.Fatal("detached context not cancelled by hard shutdown")
	}
}

func TestDetachWithoutHard(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	op := shutdown.Detach(ctx)
	cancel()
	if err := op.Err(); err != nil {
		t.Fatalf("detached context cancelled with its parent: %v", err)
	}
}
