// Command minio-manager is the CLI entry point. It wires signal-based graceful
// shutdown around the cobra command tree.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/grizzlybite/minio-manager/internal/cli"
	"github.com/grizzlybite/minio-manager/internal/shutdown"
)

// Build metadata, injected via -ldflags "-X main.version=... " (see Makefile).
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	// hard aborts everything, soft only stops scheduling new work: in-flight
	// MinIO operations finish (see internal/shutdown).
	// Both carry the signal as the cancellation cause; it wraps context.Canceled
	// so the exit status below still recognizes an interrupted run.
	hard, hardCancel := context.WithCancelCause(context.Background())
	defer hardCancel(nil)
	soft, softCancel := context.WithCancelCause(hard)
	defer softCancel(nil)
	ctx := shutdown.WithHard(soft, hard)

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	go func() {
		select {
		case sig := <-sigCh:
			slog.Warn("finishing in-flight operations")
			softCancel(fmt.Errorf("%w: received %s", context.Canceled, sig))
		case <-hard.Done():
			return
		}
		select {
		case sig := <-sigCh:
			slog.Warn("aborting in-flight operations")
			hardCancel(fmt.Errorf("%w: forced by second %s", context.Canceled, sig))
		case <-hard.Done():
		}
	}()

	root := cli.NewRootCommand(cli.BuildInfo{Version: version, Commit: commit, Date: date})
	err := root.ExecuteContext(ctx)
	code, report := cli.ExitCode(err)
	if report {
		if code == cli.ExitInterrupted {
			cli.ReportErrors(ctx, "interrupted", err)
		} else {
			cli.ReportErrors(ctx, "command failed", err)
		}
	}
	os.Exit(code)
}
