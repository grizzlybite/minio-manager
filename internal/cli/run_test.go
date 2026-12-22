package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func namedTargets(names ...string) []target {
	ts := make([]target, len(names))
	for i, n := range names {
		ts[i] = target{name: n}
	}
	return ts
}

func TestForEachTargetParallelOutputNotInterleaved(t *testing.T) {
	t.Parallel()

	var cur, peak atomic.Int32
	var out bytes.Buffer
	err := forEachTarget(t.Context(), &out, namedTargets("a", "b", "c", "d"), 2,
		func(_ context.Context, tg target, w io.Writer, _ *slog.Logger) error {
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			defer cur.Add(-1)
			// Write in several chunks with pauses: unbuffered output would interleave.
			for i := range 3 {
				fmt.Fprintf(w, "%s-%d\n", tg.name, i)
				time.Sleep(5 * time.Millisecond)
			}
			return nil
		})
	if err != nil {
		t.Fatalf("forEachTarget: %v", err)
	}
	if p := peak.Load(); p != 2 {
		t.Errorf("peak parallel targets = %d, want 2", p)
	}
	for _, n := range []string{"a", "b", "c", "d"} {
		block := fmt.Sprintf("=== %s ===\n%s-0\n%s-1\n%s-2\n", n, n, n, n)
		if !strings.Contains(out.String(), block) {
			t.Errorf("output lacks a contiguous block for %s:\n%s", n, out.String())
		}
	}
}

func TestForEachTargetSequentialKeepsOrderAndContinuesOnError(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	var out bytes.Buffer
	err := forEachTarget(t.Context(), &out, namedTargets("dev", "qa", "prod"), 1,
		func(_ context.Context, tg target, w io.Writer, _ *slog.Logger) error {
			fmt.Fprintln(w, tg.name)
			if tg.name == "qa" {
				return boom
			}
			return nil
		})

	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "qa: boom") {
		t.Errorf("err = %v, want qa: boom", err)
	}
	want := "\n=== dev ===\ndev\n\n=== qa ===\nqa\n\n=== prod ===\nprod\n"
	if out.String() != want {
		t.Errorf("output = %q, want %q (prod must still run after qa failed)", out.String(), want)
	}
}

func TestForEachTargetCancelledSkipsRemaining(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	var ran atomic.Int32
	err := forEachTarget(ctx, io.Discard, namedTargets("a", "b", "c"), 1,
		func(context.Context, target, io.Writer, *slog.Logger) error {
			ran.Add(1)
			cancel() // e.g. SIGTERM while the first cluster is applied
			return nil
		})
	if n := ran.Load(); n != 1 {
		t.Errorf("targets run = %d, want 1", n)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestGetRunOptionsValidation(t *testing.T) {
	tests := []struct {
		name    string
		flags   map[string]any
		wantErr string
	}{
		{name: "valid", flags: map[string]any{"color": "auto", "concurrency": 5, "parallel-targets": 2, "request-timeout": "10s", "timeout": "5m"}},
		{name: "zero concurrency", flags: map[string]any{"color": "auto", "concurrency": 0, "parallel-targets": 1, "request-timeout": "10s"}, wantErr: "--concurrency"},
		{name: "zero parallel targets", flags: map[string]any{"color": "auto", "concurrency": 1, "parallel-targets": 0, "request-timeout": "10s"}, wantErr: "--parallel-targets"},
		{name: "zero request timeout", flags: map[string]any{"color": "auto", "concurrency": 1, "parallel-targets": 1, "request-timeout": "0s"}, wantErr: "--request-timeout"},
		{name: "bad color", flags: map[string]any{"color": "rainbow", "concurrency": 1, "parallel-targets": 1, "request-timeout": "1s"}, wantErr: "--color"},
		{name: "negative timeout", flags: map[string]any{"color": "auto", "concurrency": 1, "parallel-targets": 1, "request-timeout": "1s", "timeout": "-1s"}, wantErr: "--timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setFlags(t, tt.flags)
			_, err := getRunOptions()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want mention of %s", err, tt.wantErr)
			}
		})
	}
}

// The run timeout surfaces as a descriptive cause that still matches
// context.DeadlineExceeded.
func TestRunTimeoutCause(t *testing.T) {
	t.Parallel()

	ctx, cancel := runOptions{timeout: time.Millisecond}.withRunTimeout(t.Context())
	defer cancel()
	<-ctx.Done()

	err := forEachTarget(ctx, io.Discard, namedTargets("a", "b"), 1,
		func(context.Context, target, io.Writer, *slog.Logger) error {
			t.Error("target started after the run timeout")
			return nil
		})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "--timeout") {
		t.Errorf("err = %v, want a DeadlineExceeded mentioning --timeout", err)
	}
}

func TestMultiTargetLogs(t *testing.T) {
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	run := func(_ context.Context, tg target, _ io.Writer, log *slog.Logger) error {
		log.Info("apply complete")
		return errors.New("test error")
	}
	err := forEachTarget(t.Context(), io.Discard, namedTargets("dev", "qa"), 2, run)
	var details []errorDetail
	appendErrorDetails(&details, "", err)
	if len(details) != 2 || details[0].Target != "dev" || details[1].Target != "qa" {
		t.Fatal(details)
	}
	for _, name := range []string{"dev", "qa"} {
		if !strings.Contains(logs.String(), `"target":"`+name+`"`) {
			t.Fatal(logs.String())
		}
	}
	logs.Reset()
	_ = forEachTarget(t.Context(), io.Discard, namedTargets("dev"), 1, run)
	if strings.Contains(logs.String(), `"target"`) {
		t.Fatal("unexpected target for single config")
	}
}
