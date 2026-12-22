package cli

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"

	minioc "github.com/grizzlybite/minio-manager/internal/minio"
	"github.com/grizzlybite/minio-manager/internal/state"
	"github.com/spf13/cobra"
)

// changeFlags are the flags shared by plan and apply.
type changeFlags struct {
	prune            bool // include deletions of managed resources absent from config
	adopt            bool // record existing desired resources as managed
	detailedExitCode bool // exit ExitChanges when the plan has changes
	dryRun           bool // apply only: show the plan, change nothing
	showPlan         bool
	rotate           string
	allowEmptyConfig bool
	allowBucketReset bool
}

// addChangeFlags registers the flags shared by plan and apply.
func addChangeFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.String("rotate-password", "", "Explicitly set the password of this declared user")
	f.Bool("prune", false, "Delete resources absent from config that minio-manager created (see state)")
	f.Bool("adopt", false, "Record existing resources declared in config as managed, so --prune may delete them later")
	f.Bool("detailed-exitcode", false, "Exit 0 when there are no changes, 2 when there are changes, 1 on error")
	f.Bool("allow-bucket-reset", false, "Apply explicit zero, false or empty values that clear existing bucket settings")
}

// readChangeFlags reads the flags registered by addChangeFlags (and --dry-run
// when present).
func readChangeFlags(cmd *cobra.Command) changeFlags {
	f := cmd.Flags()
	var c changeFlags
	c.rotate, _ = f.GetString("rotate-password")
	c.showPlan, _ = f.GetBool("show-plan")
	c.prune, _ = f.GetBool("prune")
	c.adopt, _ = f.GetBool("adopt")
	c.detailedExitCode, _ = f.GetBool("detailed-exitcode")
	c.dryRun, _ = f.GetBool("dry-run")
	c.allowEmptyConfig, _ = f.GetBool("allow-empty-config")
	c.allowBucketReset, _ = f.GetBool("allow-bucket-reset")
	return c
}

func newPlanCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Show the changes apply would make (dry-run)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPlan(cmd.Context(), readChangeFlags(cmd))
		},
	}
	addChangeFlags(cmd)
	return cmd
}

// runPlan loads, validates and diffs every configured target against its MinIO
// cluster, printing each plan to stdout without applying any changes. Targets
// are independent; a failure on one is recorded and the rest still run. With
// --detailed-exitcode, a plan with changes on any target exits with ExitChanges
// (errors take precedence and exit with ExitError).
func runPlan(ctx context.Context, flags changeFlags) error {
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

	flags.showPlan = true
	var changed atomic.Bool
	err = forEachTarget(ctx, opts.newStdout(), targets, opts.parallelTargets,
		func(ctx context.Context, t target, out io.Writer, log *slog.Logger) error {
			_, diff, err := planTarget(ctx, t, opts, flags, out, log)
			if err == nil && !diff.Empty() {
				changed.Store(true)
			}
			return err
		})
	if err != nil {
		return err
	}
	if flags.detailedExitCode && changed.Load() {
		return &exitStatus{code: ExitChanges}
	}
	return nil
}

// planTarget validates and diffs a single target, printing its plan to out. It
// returns the reconciler so apply can execute the plan.
func planTarget(ctx context.Context, t target, opts runOptions, flags changeFlags, out io.Writer, log *slog.Logger) (*minioc.Reconciler, state.DiffResult, error) {
	client, err := newMinioClient(t.cfg, opts, log)
	if err != nil {
		return nil, state.DiffResult{}, err
	}

	rec := minioc.NewReconciler(client, minioc.ReconcilerOptions{
		ExistingResources: t.cfg.Management.ExistingResources,
		AllowEmptyConfig:  flags.allowEmptyConfig,
		RotatePassword:    flags.rotate,
		DisableState:      t.cfg.State.Disabled(),
		StateBucket:       t.cfg.State.Bucket,
		StateName:         t.cfg.State.Name,
		StatePath:         t.cfg.State.Path,
		Adopt:             flags.adopt,
		AllowBucketReset:  flags.allowBucketReset,
	})
	diff, err := rec.Plan(ctx, t.cfg.ToDesired(), flags.prune)
	if err != nil {
		return nil, state.DiffResult{}, err
	}
	diff.Warnings = append(diff.Warnings, t.cfg.AccessWarnings()...)
	if flags.showPlan {
		printPlan(out, diff)
	}
	for _, w := range diff.Warnings {
		log.WarnContext(ctx, w.Message, w.Kind, w.Name)
	}
	return rec, diff, nil
}
