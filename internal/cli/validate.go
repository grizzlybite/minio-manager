package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/grizzlybite/minio-manager/internal/config"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func newValidateCommand() *cobra.Command {
	var printBucketAccess, online bool
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate config syntax and semantics without contacting MinIO",
		RunE: func(cmd *cobra.Command, args []string) error {
			if online {
				return runOnline(cmd.Context())
			}
			return runValidate(cmd.Context(), cmd, printBucketAccess)
		},
	}
	cmd.Flags().BoolVar(&online, "online", false, "Resolve secrets and check the MinIO plan without applying")
	cmd.Flags().BoolVar(&printBucketAccess, "print-bucket-access", false, "Print a YAML fragment of bucket policy assignments")
	cmd.MarkFlagsMutuallyExclusive("online", "print-bucket-access")
	return cmd
}

func runOnline(ctx context.Context) error {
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
	return forEachTarget(ctx, io.Discard, targets, opts.parallelTargets, func(ctx context.Context, t target, out io.Writer, log *slog.Logger) error {
		_, _, err := planTarget(ctx, t, opts, changeFlags{}, out, log)
		if err == nil {
			log.Info("online checks passed: " + t.name)
		}
		return err
	})
}

// runValidate loads and semantically validates every configured target. Each is
// checked independently; failures are aggregated so all problems are reported in
// one run instead of stopping at the first bad file.
func runValidate(ctx context.Context, cmd *cobra.Command, printBucketAccess bool) error {
	opts, err := getRunOptions()
	if err != nil {
		return err
	}
	ctx, cancel := opts.withRunTimeout(ctx)
	defer cancel()

	targets, err := loadConfigs(ctx, opts, false)
	if err != nil {
		return err
	}

	var errs []error
	for _, t := range targets {
		if err := config.Validate(t.cfg, t.name); err != nil {
			errs = append(errs, err)
			continue
		}
		for _, w := range t.cfg.AccessWarnings() {
			targetLog(t, len(targets) > 1).WarnContext(ctx, w.Message, w.Kind, w.Name)
		}
		if !printBucketAccess {
			targetLog(t, len(targets) > 1).Info("configuration valid: " + t.name)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if printBucketAccess {
		return writeBucketAccess(ctx, cmd, targets)
	}
	return nil
}

func writeBucketAccess(ctx context.Context, cmd *cobra.Command, targets []target) error {
	encoder := yaml.NewEncoder(cmd.OutOrStdout())
	encoder.SetIndent(2)
	for _, t := range targets {
		if err := context.Cause(ctx); err != nil {
			return fmt.Errorf("%s: report bucket access: %w", t.name, err)
		}
		report, skipped := t.cfg.ReportBucketAccess()
		if err := encoder.Encode(report); err != nil {
			return fmt.Errorf("%s: write bucket access: %w", t.name, err)
		}
		for _, reason := range skipped {
			targetLog(t, len(targets) > 1).WarnContext(ctx, fmt.Sprintf("%q: skipped %s", t.name, reason))
		}
	}
	if err := encoder.Close(); err != nil {
		return fmt.Errorf("finish bucket access YAML: %w", err)
	}
	return nil
}
