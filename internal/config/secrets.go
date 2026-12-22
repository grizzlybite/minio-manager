package config

import (
	"errors"
	"fmt"

	"github.com/grizzlybite/minio-manager/internal/config/source"
)

// secretField addresses one config field that may hold a secret reference
// (env://VAR or vault://path:key) instead of a plain value.
type secretField struct {
	value   *string
	field   string // path for diagnostics, e.g. "users[0].password"
	line    int
	envOnly bool // connection tokens: vault:// is not allowed (Vault is not configured yet)
}

// check validates the syntax of the field's reference without resolving it.
func (f secretField) check() error {
	if f.envOnly && source.IsVaultRef(*f.value) {
		return errors.New("only a plain value or an env:// reference is allowed here")
	}
	return source.CheckRef(*f.value)
}

// tokenFields lists the connection tokens, whose reference syntax is validated
// up front. They are resolved lazily, only when the connection is needed.
func tokenFields(cfg *Config) []secretField {
	return []secretField{
		{value: &cfg.Vault.Token, field: "vault.token", line: cfg.Vault.LineNumber, envOnly: true},
		{value: &cfg.Consul.Token, field: "consul.token", line: cfg.Consul.LineNumber, envOnly: true},
	}
}

// secretFields lists the fields that accept env:// and vault:// references: the
// MinIO admin credentials and each user's password. Pointers allow the loader to
// replace references with resolved values in place.
func secretFields(cfg *Config) []secretField {
	fields := []secretField{
		{value: &cfg.Minio.AccessKey, field: "minio.access_key", line: cfg.Minio.LineNumber},
		{value: &cfg.Minio.SecretKey, field: "minio.secret_key", line: cfg.Minio.LineNumber},
	}
	for i := range cfg.Users {
		fields = append(fields, secretField{
			value: &cfg.Users[i].Password,
			field: fmt.Sprintf("users[%d].password", i),
			line:  cfg.Users[i].LineNumber,
		})
	}
	return fields
}
