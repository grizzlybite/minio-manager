// Package cli wires the cobra command tree, viper flag/env binding and the
// orchestration of load -> validate -> plan -> apply.
package cli

import (
	"io"
	"log/slog"
	"strings"

	minioc "github.com/grizzlybite/minio-manager/internal/minio"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// BuildInfo carries version metadata injected at build time (see Makefile
// ldflags) and surfaced by the version command.
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

// NewRootCommand builds the root command with all global flags, env bindings
// and subcommands.
func NewRootCommand(build BuildInfo) *cobra.Command {
	root := &cobra.Command{
		Use:           "minio-manager",
		Short:         "Declarative MinIO resource manager",
		SilenceUsage:  true, // do not print usage on errors in CI
		SilenceErrors: true, // main logs the error once and sets the exit status
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			setupLogger(cmd.ErrOrStderr())
			return nil
		},
	}

	pf := root.PersistentFlags()
	pf.StringSlice("config", nil, "Path to a YAML config file; repeatable, each file is a separate MinIO cluster")
	pf.String("config-dir", "", "Directory of *.yaml/*.yml config files; each file is a separate MinIO cluster")
	pf.String("log-level", "info", "Log level: debug|info|warn|error")
	pf.String("log-format", "json", "Log format: json|text")
	pf.String("minio-endpoint", "", "MinIO endpoint (overrides minio.endpoint; fallback MINIO_ENDPOINT)")
	pf.String("minio-access-key", "", "MinIO access key (overrides minio.access_key; fallback MINIO_ACCESS_KEY)")
	pf.String("minio-secret-key", "", "MinIO secret key (overrides minio.secret_key; fallback MINIO_SECRET_KEY)")
	pf.String("consul-addr", "", "Consul agent address (overrides consul.addr; fallback CONSUL_HTTP_ADDR)")
	pf.String("consul-token", "", "Consul ACL token (overrides consul.token; fallback CONSUL_HTTP_TOKEN/CONSUL_TOKEN). "+
		"Visible in the process list - prefer ENV in CI")
	pf.String("consul-key", "", "Consul KV key with config YAML")
	pf.String("vault-addr", "", "Vault address (overrides vault.addr; fallback VAULT_ADDR)")
	pf.String("vault-token", "", "Vault token (overrides vault.token; fallback VAULT_TOKEN). "+
		"Visible in the process list - prefer ENV in CI")
	pf.String("vault-path", "", "Vault KV path with config YAML")
	pf.String("vault-field", "config", "Field in Vault secret containing YAML")
	pf.Int("concurrency", minioc.DefaultConcurrency, "Max MinIO operations in flight per cluster (1 = sequential)")
	pf.Int("parallel-targets", 1, "Max clusters processed at once with several configs (1 = one by one, in order)")
	pf.Duration("request-timeout", minioc.DefaultRequestTimeout,
		"Timeout of each MinIO operation and each Vault/Consul request")
	pf.String("color", "auto", "Colored plans and config diagnostics: auto|always|never (auto honours NO_COLOR and non-TTY output)")
	pf.Duration("timeout", 0, "Timeout of the whole run, e.g. 10m (0 = none); in-flight MinIO operations still finish")

	// Bind to ENV via viper (priority: CLI flag > ENV > default) for tool
	// settings only. Connection settings (minio-*, vault-*, consul-*) are not
	// bound: for them the config file sits between the flag and ENV
	// (flag > file > ENV), so a stray global MINIO_ENDPOINT can never redirect a
	// config to another cluster. The ENV fallback is applied by loadConfigs.
	bindFlag(root, "config", "MINIO_MANAGER_CONFIG")
	bindFlag(root, "config-dir", "MINIO_MANAGER_CONFIG_DIR")
	bindFlag(root, "log-level", "LOG_LEVEL")
	bindFlag(root, "log-format", "")
	bindFlag(root, "minio-endpoint", "")
	bindFlag(root, "minio-access-key", "")
	bindFlag(root, "minio-secret-key", "")
	bindFlag(root, "consul-addr", "")
	bindFlag(root, "consul-token", "")
	bindFlag(root, "consul-key", "")
	bindFlag(root, "vault-addr", "")
	bindFlag(root, "vault-token", "")
	bindFlag(root, "vault-path", "")
	bindFlag(root, "vault-field", "")
	bindFlag(root, "concurrency", "MINIO_MANAGER_CONCURRENCY")
	bindFlag(root, "parallel-targets", "MINIO_MANAGER_PARALLEL_TARGETS")
	bindFlag(root, "request-timeout", "MINIO_MANAGER_REQUEST_TIMEOUT")
	bindFlag(root, "timeout", "MINIO_MANAGER_TIMEOUT")
	bindFlag(root, "color", "MINIO_MANAGER_COLOR")

	root.AddCommand(
		newValidateCommand(),
		newPlanCommand(),
		newApplyCommand(),
		newImportCommand(),
		newVersionCommand(build),
	)
	return root
}

// bindFlag binds a persistent flag to viper and, when env is non-empty, to the
// given environment variable.
func bindFlag(cmd *cobra.Command, flag, env string) {
	_ = viper.BindPFlag(flag, cmd.PersistentFlags().Lookup(flag))
	if env != "" {
		_ = viper.BindEnv(flag, env)
	}
}

// setupLogger configures the default slog logger from the log-level/log-format
// flags. Logs go to stderr so that stdout carries only command output (plans).
func setupLogger(w io.Writer) {
	level := slog.LevelInfo
	switch strings.ToLower(viper.GetString("log-level")) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}

	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler
	if strings.EqualFold(viper.GetString("log-format"), "text") {
		h = slog.NewTextHandler(w, opts)
	} else {
		h = slog.NewJSONHandler(w, opts)
	}
	slog.SetDefault(slog.New(h))
}
