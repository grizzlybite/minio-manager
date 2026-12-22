package cli

import (
	"context"
	"errors"
	"fmt"
)

// Process exit statuses. ExitChanges is returned only with --detailed-exitcode,
// so plain `plan` stays safe under `set -e`.
const (
	ExitOK          = 0
	ExitError       = 1   // configuration, connection or apply failure
	ExitChanges     = 2   // --detailed-exitcode: the plan contains changes
	ExitInterrupted = 130 // stopped by SIGINT/SIGTERM (128 + SIGINT)
)

// exitStatus is returned by a command that completed normally but must exit
// with a status other than 0 (for example ExitChanges). It is not logged as an
// error.
type exitStatus struct{ code int }

func (e *exitStatus) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// ExitCode maps the error returned by the root command to a process exit
// status, and reports whether the error should be logged.
func ExitCode(err error) (code int, report bool) {
	if err == nil {
		return ExitOK, false
	}
	if s, ok := errors.AsType[*exitStatus](err); ok {
		return s.code, false
	}
	if errors.Is(err, context.Canceled) {
		return ExitInterrupted, true
	}
	return ExitError, true
}
