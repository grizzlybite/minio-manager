package config

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/grizzlybite/minio-manager/internal/config/source"
	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
	"github.com/grizzlybite/minio-manager/pkg/yamlpos"
	"golang.org/x/sync/errgroup"
	"gopkg.in/yaml.v3"
)

// Source abstracts the origin of the raw configuration bytes (file, Consul KV,
// Vault). It returns the raw data and a human-readable source name used in
// diagnostics (path, "consul://...", "vault://...").
type Source interface {
	Load(ctx context.Context) (data []byte, sourceName string, err error)
}

// VaultResolver resolves a single "vault://<path>:<key>" reference to its
// secret string value. *source.VaultResolver implements this interface.
type VaultResolver interface {
	Resolve(ctx context.Context, ref string) (string, error)
}

// VaultResolverFactory builds a VaultResolver for the given address and token.
type VaultResolverFactory func(addr, token string) (VaultResolver, error)

// Loader reads, parses and post-processes the configuration from a Source.
type Loader struct {
	Source Source
	// NewVaultResolver builds the resolver for vault:// references from the
	// effective vault.addr/vault.token. Nil means source.NewVaultResolver.
	NewVaultResolver VaultResolverFactory
	// Timeout bounds each Vault read of the default resolver (0 = default).
	Timeout time.Duration
}

// NewLoader constructs a Loader that resolves vault:// references with a real
// Vault client.
func NewLoader(src Source) *Loader {
	return &Loader{Source: src}
}

// Load performs the full configuration loading pipeline: Parse followed by
// Resolve. Callers that apply CLI overrides use Parse and Resolve directly.
func (l *Loader) Load(ctx context.Context) (*Config, error) {
	cfg, name, err := l.Parse(ctx)
	if err != nil {
		return nil, err
	}
	if err := l.Resolve(ctx, cfg, name); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Parse reads the raw bytes from the Source, unmarshals the YAML and annotates
// every bucket/user/policy (and the minio block) with its source line number.
// Secret references are left untouched, so Parse never contacts Vault or reads
// the environment (used by the validate command).
//
// Parsing failures are reported as *errors.ConfigError. The returned name is the
// source name used in diagnostics.
func (l *Loader) Parse(ctx context.Context) (*Config, string, error) {
	data, name, err := l.Source.Load(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("load config: %w", err)
	}

	cfg, root, err := decodeConfig(data, name)
	if err != nil {
		return nil, "", err
	}
	annotateLines(cfg, root)
	return cfg, name, nil
}

// annotateLines fills the LineNumber field of the minio/vault/consul blocks and of each
// element of the buckets, users and policies sequences from the YAML source
// positions.
func annotateLines(cfg *Config, root *yaml.Node) {
	cfg.lines = make(map[string]int)
	if root == nil {
		return
	}
	recordFieldLines(cfg.lines, root, "")

	cfg.Minio.LineNumber = yamlpos.LineOfKey(root, "minio")
	cfg.Vault.LineNumber = yamlpos.LineOfKey(root, "vault")
	cfg.Consul.LineNumber = yamlpos.LineOfKey(root, "consul")
	cfg.State.LineNumber = yamlpos.LineOfKey(root, "state")
	for i, ln := range yamlpos.SequenceLines(root, "buckets") {
		if i < len(cfg.Buckets) {
			cfg.Buckets[i].LineNumber = ln
			for j := range cfg.Buckets[i].Access {
				cfg.Buckets[i].Access[j].LineNumber = cmp.Or(
					yamlpos.LineOfKey(root, "buckets", strconv.Itoa(i), "access", strconv.Itoa(j)), ln)
			}
		}
	}
	for i, ln := range yamlpos.SequenceLines(root, "users") {
		if i < len(cfg.Users) {
			cfg.Users[i].LineNumber = ln
			if cfg.lines[fmt.Sprintf("users[%d].enabled", i)] == 0 {
				cfg.Users[i].Enabled = true
			}
		}
	}
	for i, ln := range yamlpos.SequenceLines(root, "policies") {
		if i < len(cfg.Policies) {
			cfg.Policies[i].LineNumber = ln
		}
	}
}

// Resolve replaces env:// and vault:// references in the MinIO credentials and
// user passwords with their values, concurrently; the first failure cancels the
// rest.
//
// Connection settings are resolved lazily, only when the connection is needed:
// vault.addr/vault.token (env:// allowed, then VAULT_ADDR/VAULT_TOKEN as the
// fallback) only if a vault:// reference remains. consul.* is validated but not
// resolved, as nothing reads it yet. So an unset variable in an unused setting
// never fails a run.
//
// CLI flag overrides must be applied to cfg before calling Resolve, so that an
// overridden field's reference is never resolved (flag > file > ENV). Failures
// are *errors.ConfigError; secret values never appear in errors, only references.
func (l *Loader) Resolve(ctx context.Context, cfg *Config, file string) error {
	var envFields, vaultFields []secretField
	for _, sf := range secretFields(cfg) {
		switch {
		case source.IsEnvRef(*sf.value):
			envFields = append(envFields, sf)
		case source.IsVaultRef(*sf.value):
			vaultFields = append(vaultFields, sf)
		}
	}

	var vault VaultResolver
	if len(vaultFields) > 0 {
		var err error
		if vault, err = l.vaultResolver(&cfg.Vault, file, vaultFields[0]); err != nil {
			return err
		}
	}

	g, gctx := errgroup.WithContext(ctx)
	for _, sf := range append(envFields, vaultFields...) {
		g.Go(func() error {
			var val string
			var err error
			if source.IsEnvRef(*sf.value) {
				val, err = source.ResolveEnv(*sf.value)
			} else {
				val, err = vault.Resolve(gctx, *sf.value)
			}
			if err != nil {
				return resolveErr(file, sf, err)
			}
			*sf.value = val
			return nil
		})
	}
	return g.Wait()
}

// vaultResolver makes vc effective (env:// token resolved, empty fields filled
// from VAULT_ADDR/VAULT_TOKEN) and builds the resolver for vault:// references.
// A missing address or token is reported against the first field (user) that
// needs Vault.
func (l *Loader) vaultResolver(vc *VaultConfig, file string, user secretField) (VaultResolver, error) {
	tokenField := secretField{value: &vc.Token, field: "vault.token", line: vc.LineNumber, envOnly: true}
	if source.IsEnvRef(vc.Token) {
		val, err := source.ResolveEnv(vc.Token)
		if err != nil {
			return nil, resolveErr(file, tokenField, err)
		}
		vc.Token = val
	}
	vc.Addr = cmp.Or(vc.Addr, os.Getenv("VAULT_ADDR"))
	vc.Token = cmp.Or(vc.Token, os.Getenv("VAULT_TOKEN"))

	if vc.Addr == "" {
		return nil, resolveErr(file, user, errors.New(
			"vault:// reference requires a Vault address (--vault-addr, vault.addr or VAULT_ADDR)"))
	}
	if vc.Token == "" {
		return nil, resolveErr(file, user, errors.New(
			"vault:// reference requires a Vault token (--vault-token, vault.token or VAULT_TOKEN)"))
	}

	var (
		r   VaultResolver
		err error
	)
	if l.NewVaultResolver != nil {
		r, err = l.NewVaultResolver(vc.Addr, vc.Token)
	} else {
		r, err = newSourceVaultResolver(vc.Addr, vc.Token, l.Timeout)
	}
	if err != nil {
		return nil, resolveErr(file, user, err)
	}
	return r, nil
}

// newSourceVaultResolver wraps source.NewVaultResolver without leaking a
// typed-nil interface on error.
func newSourceVaultResolver(addr, token string, timeout time.Duration) (VaultResolver, error) {
	r, err := source.NewVaultResolver(addr, token, timeout)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// resolveErr wraps a resolution failure of sf into a *errors.ConfigError.
func resolveErr(file string, sf secretField, err error) error {
	return &apperrors.ConfigError{
		File:    file,
		Line:    sf.line,
		Field:   sf.field,
		Message: "cannot resolve secret: " + err.Error(),
		Cause:   err,
	}
}
