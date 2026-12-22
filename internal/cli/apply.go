package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/spf13/cobra"
)

func newApplyCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Apply the configuration to MinIO",
		RunE: func(cmd *cobra.Command, args []string) error {
			flags := readChangeFlags(cmd)
			if flags.dryRun {
				return runPlan(cmd.Context(), flags)
			}
			if flags.detailedExitCode {
				return fmt.Errorf("--detailed-exitcode requires --dry-run (or use plan)")
			}
			return runApply(cmd.Context(), flags)
		},
	}
	addChangeFlags(cmd)
	cmd.Flags().Bool("allow-empty-config", false, "Confirm deletion with --prune when no resources are declared")
	cmd.Flags().Bool("show-plan", false, "Print the plan to stdout before applying")
	cmd.Flags().Bool("dry-run", false, "Only show what would be done (same as plan)")
	return cmd
}

// runApply loads, validates, diffs and applies every configured target to its
// MinIO cluster. Each target (config file) is processed independently, by
// default one after another in config order (--parallel-targets to overlap
// them); a failure on one cluster is recorded but does not stop the others, and
// the aggregated error is returned at the end so exit status reflects any
// failure.
func runApply(ctx context.Context, flags changeFlags) error {
	opts, err := getRunOptions()
	if err != nil {
		return err
	}
	ctx, cancel := opts.withRunTimeout(ctx)
	defer cancel()

	targets, err := loadConfigs(ctx, opts, true)
	if err != nil {
		return err
	}
	return forEachTarget(ctx, opts.newStdout(), targets, opts.parallelTargets,
		func(ctx context.Context, t target, out io.Writer, log *slog.Logger) error {
			return applyTarget(ctx, t, opts, flags, out, log)
		})
}

// applyTarget validates, plans and applies a single target against its cluster.
func applyTarget(ctx context.Context, t target, opts runOptions, flags changeFlags, out io.Writer, log *slog.Logger) error {
	started := time.Now()
	elapsed := func() string { return time.Since(started).Round(time.Millisecond).String() }
	rec, diff, err := planTarget(ctx, t, opts, flags, out, log)
	if err != nil {
		return err
	}
	if diff.Empty() {
		if len(diff.Warnings) == 0 {
			log.Info("no changes in " + elapsed())
		} else {
			log.Info(fmt.Sprintf("no changes applied, warnings=%d in %s", len(diff.Warnings), elapsed()))
		}
		return nil
	}

	stats, err := rec.ApplyWithStats(ctx, diff)
	summary := fmt.Sprintf("%d created, %d updated, %d deleted, %d failed, %d warnings", stats.Created, stats.Updated, stats.Deleted, stats.Failed, len(diff.Warnings))
	if err != nil {
		return &applyFailure{summary: t.name + " (" + summary + " in " + elapsed() + ")", err: err}
	}
	if diff.Adopt.Len() > 0 {
		summary += fmt.Sprintf(", %d adopted", diff.Adopt.Len())
	}
	log.Info("apply complete: " + summary + " in " + elapsed())
	return nil
}
