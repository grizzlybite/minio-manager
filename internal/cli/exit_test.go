package cli

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestExitCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		err        error
		wantCode   int
		wantReport bool
	}{
		{name: "success", err: nil, wantCode: ExitOK},
		{name: "plan with changes", err: &exitStatus{code: ExitChanges}, wantCode: ExitChanges},
		{name: "failure", err: errors.New("boom"), wantCode: ExitError, wantReport: true},
		{
			name:       "signal",
			err:        fmt.Errorf("apply: %w", fmt.Errorf("%w: received terminated", context.Canceled)),
			wantCode:   ExitInterrupted,
			wantReport: true,
		},
		{name: "run timeout is a failure", err: context.DeadlineExceeded, wantCode: ExitError, wantReport: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			code, report := ExitCode(tt.err)
			if code != tt.wantCode || report != tt.wantReport {
				t.Errorf("ExitCode(%v) = (%d, %v), want (%d, %v)", tt.err, code, report, tt.wantCode, tt.wantReport)
			}
		})
	}
}
