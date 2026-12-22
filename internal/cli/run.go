package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/viper"
	"golang.org/x/sync/errgroup"
)

// runOptions are the execution settings shared by the commands.
type runOptions struct {
	color           string        // auto | always | never
	concurrency     int           // MinIO operations in flight per cluster
	parallelTargets int           // clusters processed at once
	requestTimeout  time.Duration // per MinIO operation / Vault / Consul request
	timeout         time.Duration // whole run; 0 = no limit
}

// getRunOptions reads and validates the execution flags.
func getRunOptions() (runOptions, error) {
	o := runOptions{
		concurrency:     viper.GetInt("concurrency"),
		parallelTargets: viper.GetInt("parallel-targets"),
		requestTimeout:  viper.GetDuration("request-timeout"),
		timeout:         viper.GetDuration("timeout"),
		color:           strings.ToLower(viper.GetString("color")),
	}
	switch {
	case o.color != "auto" && o.color != "always" && o.color != "never":
		return o, fmt.Errorf("--color must be auto, always or never, got %q", o.color)
	case o.concurrency < 1:
		return o, fmt.Errorf("--concurrency must be >= 1, got %d", o.concurrency)
	case o.parallelTargets < 1:
		return o, fmt.Errorf("--parallel-targets must be >= 1, got %d", o.parallelTargets)
	case o.requestTimeout <= 0:
		return o, fmt.Errorf("--request-timeout must be > 0, got %s", o.requestTimeout)
	case o.timeout < 0:
		return o, fmt.Errorf("--timeout must be >= 0, got %s", o.timeout)
	}
	return o, nil
}

// newStdout returns the writer for command output. Plans are rendered with full
// ANSI styling; the writer adapts it to the terminal (auto: detected profile,
// honouring NO_COLOR, plain when stdout is not a TTY), forces 256 colors
// (always, e.g. GitLab CI logs) or strips all styling (never).
func (o runOptions) newStdout() io.Writer {
	return newOutput(os.Stdout, o.color)
}

func newOutput(file *os.File, color string) io.Writer {
	w := colorprofile.NewWriter(file, os.Environ())
	switch color {
	case "never":
		w.Profile = colorprofile.NoTTY
	case "always":
		w.Profile = max(w.Profile, colorprofile.ANSI256)
	}
	return w
}

// withRunTimeout bounds the whole command by --timeout (0 = no limit). On
// expiry no new operation starts; in-flight MinIO operations still finish. The
// cancellation cause names the flag, so the error says why the run stopped.
func (o runOptions) withRunTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if o.timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeoutCause(ctx, o.timeout,
		fmt.Errorf("%w: run timeout %s exceeded (--timeout)", context.DeadlineExceeded, o.timeout))
}

// targetFunc processes one target, writing its command output (the plan) to out
// and its logs to log.
type targetFunc func(ctx context.Context, t target, out io.Writer, log *slog.Logger) error

func targetLog(t target, multiple bool) *slog.Logger {
	if multiple {
		return slog.Default().With("target", t.name)
	}
	return slog.Default()
}

// forEachTarget runs fn for every target, at most parallel at a time. A failure
// of one target does not stop the others; errors are joined in target order.
//
// A single target writes straight to w. With several targets each one's output
// is buffered and printed as one block under a "=== name ===" header when the
// target finishes, so concurrent plans never interleave.
func forEachTarget(ctx context.Context, w io.Writer, targets []target, parallel int, fn targetFunc) error {
	if len(targets) == 1 {
		t := targets[0]
		if err := fn(ctx, t, w, slog.Default()); err != nil {
			return fmt.Errorf("%s: %w", t.name, err)
		}
		return nil
	}

	var (
		mu   sync.Mutex // serializes writes to w
		errs = make([]error, len(targets))
		g    errgroup.Group
	)
	g.SetLimit(parallel)
	for i, t := range targets {
		g.Go(func() error {
			var buf bytes.Buffer
			var err error
			if ctx.Err() != nil {
				err = context.Cause(ctx) // signal or --timeout, not a bare "context canceled"
			} else {
				err = fn(ctx, t, &buf, targetLog(t, true))
			}
			if err != nil {
				errs[i] = &targetError{name: t.name, err: err}
			}

			if buf.Len() == 0 {
				return nil
			}
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(w, "\n=== %s ===\n", t.name)
			_, _ = buf.WriteTo(w)
			return nil // keep processing the other targets
		})
	}
	_ = g.Wait()
	return errors.Join(errs...)
}
