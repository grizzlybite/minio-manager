package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"log/slog"
	"time"

	"github.com/grizzlybite/minio-manager/internal/config"
	"github.com/grizzlybite/minio-manager/internal/config/source"
	minioc "github.com/grizzlybite/minio-manager/internal/minio"
	"github.com/spf13/viper"
	"golang.org/x/sync/errgroup"
)

// target is a single loaded configuration together with its display name. Each
// target maps to one MinIO cluster: multiple config files (dev/qa/prod) each
// carry their own minio: block and their own buckets/users/policies.
type target struct {
	cfg  *config.Config
	name string
}

// loadConfigs resolves every configured source into a list of targets and loads
// each one. File sources expand to one target per file (repeatable --config plus
// --config-dir); Consul and Vault sources yield a single target.
//
// CLI overrides are written into each config before secret resolution, so a
// reference in an overridden field is never resolved (flag > file > ENV):
// --vault-*/--consul-* apply to every target, --minio-* and the MINIO_* ENV
// fallback only to a single target. When resolve is false, env:// and vault://
// references are left unresolved (validate only checks their syntax). A
// --minio-endpoint override with several targets is rejected because one
// endpoint cannot apply to several distinct clusters.
func loadConfigs(ctx context.Context, opts runOptions, resolve bool) ([]target, error) {
	srcs, err := buildSources(opts.requestTimeout)
	if err != nil {
		return nil, err
	}
	single := len(srcs) == 1
	if !single && viper.GetString("minio-endpoint") != "" {
		return nil, fmt.Errorf("--minio-endpoint cannot be used with multiple config targets; " +
			"set the endpoint inside each config's minio: block")
	}

	ov := readOverrides()
	load := func(s namedSource) (target, error) {
		loader := config.NewLoader(s.src)
		loader.Timeout = opts.requestTimeout
		cfg, name, err := loader.Parse(ctx)
		if err != nil {
			return target{}, err
		}
		ov.apply(cfg, single)
		if resolve {
			if err := config.Validate(cfg, name); err != nil {
				return target{}, err
			}
			if err := loader.Resolve(ctx, cfg, name); err != nil {
				return target{}, err
			}
		}
		return target{cfg: cfg, name: s.name}, nil
	}

	// Targets are loaded concurrently (each may read Vault/Consul); the result
	// keeps the source order, including failures.
	targets := make([]target, len(srcs))
	errs := make([]error, len(srcs))
	var g errgroup.Group
	g.SetLimit(opts.concurrency)
	for i, s := range srcs {
		g.Go(func() error {
			targets[i], errs[i] = load(s)
			return nil
		})
	}
	_ = g.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return targets, nil
}

// overrides holds the CLI flag values, which take precedence over the config,
// and the MINIO_* ENV values, which only fill fields the config leaves empty.
type overrides struct {
	vaultAddr, vaultToken                   string
	consulAddr, consulToken                 string
	minioEndpoint, minioAccess, minioSecret string // flags
	envEndpoint, envAccess, envSecret       string // MINIO_* fallback
}

// readOverrides snapshots the flags and ENV once, so targets can be loaded
// concurrently without touching viper.
func readOverrides() overrides {
	return overrides{
		vaultAddr:     viper.GetString("vault-addr"),
		vaultToken:    viper.GetString("vault-token"),
		consulAddr:    viper.GetString("consul-addr"),
		consulToken:   viper.GetString("consul-token"),
		minioEndpoint: viper.GetString("minio-endpoint"),
		minioAccess:   viper.GetString("minio-access-key"),
		minioSecret:   viper.GetString("minio-secret-key"),
		envEndpoint:   os.Getenv("MINIO_ENDPOINT"),
		envAccess:     os.Getenv("MINIO_ACCESS_KEY"),
		envSecret:     os.Getenv("MINIO_SECRET_KEY"),
	}
}

// apply resolves the MinIO and Vault/Consul connection settings of cfg with the
// priority flag > file > ENV. Vault/Consul ENV fallbacks are applied lazily by
// the loader; the MinIO ones are applied here. MinIO settings come from flags
// or ENV only for a single target, since each cluster in a multi-target run
// has its own.
func (o overrides) apply(cfg *config.Config, single bool) {
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	fallback := func(dst *string, v string) { *dst = cmp.Or(*dst, v) }

	set(&cfg.Vault.Addr, o.vaultAddr)
	set(&cfg.Vault.Token, o.vaultToken)
	set(&cfg.Consul.Addr, o.consulAddr)
	set(&cfg.Consul.Token, o.consulToken)
	if single {
		set(&cfg.Minio.Endpoint, o.minioEndpoint)
		set(&cfg.Minio.AccessKey, o.minioAccess)
		set(&cfg.Minio.SecretKey, o.minioSecret)
		fallback(&cfg.Minio.Endpoint, o.envEndpoint)
		fallback(&cfg.Minio.AccessKey, o.envAccess)
		fallback(&cfg.Minio.SecretKey, o.envSecret)
	}
}

// namedSource pairs a config.Source with its human-readable name for diagnostics.
type namedSource struct {
	src  config.Source
	name string
}

// buildSources selects and expands the configured sources. Exactly one origin
// kind must be set: --vault-path, --consul-key, or file input (--config and/or
// --config-dir). Vault/Consul sources are reached before any config exists, so
// their address and token come from the flag or, if unset, from ENV. timeout
// bounds each Vault/Consul request.
func buildSources(timeout time.Duration) ([]namedSource, error) {
	files := viper.GetStringSlice("config")
	configDir := viper.GetString("config-dir")

	switch {
	case viper.GetString("vault-path") != "":
		path := viper.GetString("vault-path")
		src := &source.VaultSource{
			Addr:    cmp.Or(viper.GetString("vault-addr"), os.Getenv("VAULT_ADDR")),
			Token:   cmp.Or(viper.GetString("vault-token"), os.Getenv("VAULT_TOKEN")),
			Path:    path,
			Field:   viper.GetString("vault-field"),
			Timeout: timeout,
		}
		return []namedSource{{src: src, name: "vault://" + path}}, nil

	case viper.GetString("consul-key") != "":
		key := viper.GetString("consul-key")
		src := &source.ConsulSource{
			Addr: cmp.Or(viper.GetString("consul-addr"), os.Getenv("CONSUL_HTTP_ADDR")),
			Token: cmp.Or(viper.GetString("consul-token"),
				os.Getenv("CONSUL_HTTP_TOKEN"), os.Getenv("CONSUL_TOKEN")),
			Key:     key,
			Timeout: timeout,
		}
		return []namedSource{{src: src, name: "consul://" + key}}, nil

	case len(files) > 0 || configDir != "":
		paths, err := collectConfigPaths(files, configDir)
		if err != nil {
			return nil, err
		}
		srcs := make([]namedSource, 0, len(paths))
		for _, p := range paths {
			srcs = append(srcs, namedSource{src: &source.FileSource{Path: p}, name: p})
		}
		return srcs, nil

	default:
		return nil, fmt.Errorf("no config source: set one of --config, --config-dir, --consul-key, --vault-path")
	}
}

// collectConfigPaths builds the ordered, de-duplicated list of config file
// paths: explicit --config files first in the given order, then *.yaml/*.yml
// files from --config-dir sorted alphabetically. It errors if --config-dir
// contains no config files, so a typo does not silently yield nothing.
func collectConfigPaths(files []string, dir string) ([]string, error) {
	seen := make(map[string]bool)
	var paths []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	for _, f := range files {
		add(f)
	}

	if dir != "" {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, fmt.Errorf("read config dir %q: %w", dir, err)
		}
		var found []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext == ".yaml" || ext == ".yml" {
				found = append(found, filepath.Join(dir, e.Name()))
			}
		}
		if len(found) == 0 {
			return nil, fmt.Errorf("config dir %q contains no .yaml/.yml files", dir)
		}
		slices.Sort(found)
		for _, f := range found {
			add(f)
		}
	}

	return paths, nil
}

// newMinioClient builds a MinIO client for one target from its effective
// config (CLI overrides are already applied by loadConfigs).
func newMinioClient(cfg *config.Config, opts runOptions, log *slog.Logger) (*minioc.Client, error) {
	host, schemeTLS := normalizeEndpoint(cfg.Minio.Endpoint)
	return minioc.NewClient(minioc.Config{
		Endpoint:       host,
		AccessKey:      cfg.Minio.AccessKey,
		SecretKey:      cfg.Minio.SecretKey,
		TLS:            cfg.Minio.TLS || schemeTLS,
		Concurrency:    opts.concurrency,
		RequestTimeout: opts.requestTimeout,
		Logger:         log,
	})
}

// normalizeEndpoint strips a leading http://|https:// scheme and a trailing
// slash from an endpoint, returning the bare host[:port] and whether the scheme
// implied TLS (https). The MinIO/madmin clients require a scheme-less endpoint.
func normalizeEndpoint(ep string) (host string, secure bool) {
	if rest, ok := strings.CutPrefix(ep, "https://"); ok {
		return strings.TrimSuffix(rest, "/"), true
	}
	if rest, ok := strings.CutPrefix(ep, "http://"); ok {
		return strings.TrimSuffix(rest, "/"), false
	}
	return strings.TrimSuffix(ep, "/"), false
}
