// Package shutdown implements two-stage graceful shutdown on top of
// context.Context.
//
// The command context is the "soft" context: it is cancelled on the first
// signal, which stops scheduling new operations. Operations that have already
// started run on a context obtained from Detach, which ignores the soft
// cancellation and is cancelled only by the "hard" context (second signal), so
// a resource is never left half-configured by an ordinary Ctrl+C / SIGTERM.
package shutdown

import "context"

type hardKey struct{}

// WithHard returns soft annotated with hard, the context whose cancellation
// aborts even in-flight operations. hard must be an ancestor of (or unrelated
// to) soft and must outlive it.
func WithHard(soft, hard context.Context) context.Context {
	return context.WithValue(soft, hardKey{}, hard)
}

// Detach returns a context for an operation that must finish once started: it
// is not cancelled with ctx (graceful shutdown, a failed sibling, a run
// timeout), only with the hard context stored by WithHard. Without one, ctx's
// cancellation is simply dropped. Callers should bound the result with their
// own timeout.
func Detach(ctx context.Context) context.Context {
	if hard, ok := ctx.Value(hardKey{}).(context.Context); ok {
		return hard
	}
	return context.WithoutCancel(ctx)
}
