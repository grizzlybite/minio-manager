package config_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/grizzlybite/minio-manager/internal/config"
	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
)

// memSource is an in-memory config.Source.
type memSource string

func (s memSource) Load(context.Context) ([]byte, string, error) {
	return []byte(s), "mem.yaml", nil
}

// fakeVault resolves vault:// refs from a fixed map and records the address
// and token it was built with.
type fakeVault struct {
	addr, token string
	secrets     map[string]string
}

func (f *fakeVault) Resolve(_ context.Context, ref string) (string, error) {
	if v, ok := f.secrets[ref]; ok {
		return v, nil
	}
	return "", errors.New("not found")
}

// newTestLoader returns a loader over yaml whose Vault factory yields fv.
func newTestLoader(yaml string, fv *fakeVault) *config.Loader {
	l := config.NewLoader(memSource(yaml))
	l.NewVaultResolver = func(addr, token string) (config.VaultResolver, error) {
		fv.addr, fv.token = addr, token
		return fv, nil
	}
	return l
}

func newFakeVault() *fakeVault {
	return &fakeVault{secrets: map[string]string{"vault://secret/my_service/s3:secret_key": "vault-sk"}}
}

// clearConnEnv unsets the Vault/Consul fallback variables for the test.
func clearConnEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"VAULT_ADDR", "VAULT_TOKEN", "CONSUL_HTTP_ADDR", "CONSUL_HTTP_TOKEN", "CONSUL_TOKEN"} {
		t.Setenv(k, "")
	}
}

const secretsYAML = `minio:
  endpoint: "minio:9000"
  access_key: "env://MM_LOADER_ACCESS"
  secret_key: "vault://secret/my_service/s3:secret_key"
vault:
  addr: "https://vault.example:8200"
  token: "env://MM_LOADER_VAULT_TOKEN"
users:
  - name: alice
    password: "env://MM_LOADER_ALICE"
  - name: bob
    password: "plain"
`

// The tests below use t.Setenv and therefore cannot run in parallel.

func TestLoaderResolvesSecrets(t *testing.T) {
	clearConnEnv(t)
	t.Setenv("MM_LOADER_ACCESS", "admin")
	t.Setenv("MM_LOADER_ALICE", "alice-pw")
	t.Setenv("MM_LOADER_VAULT_TOKEN", "cfg-token")

	fv := newFakeVault()
	cfg, err := newTestLoader(secretsYAML, fv).Load(t.Context())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	checks := map[string][2]string{
		"minio.access_key":  {cfg.Minio.AccessKey, "admin"},
		"minio.secret_key":  {cfg.Minio.SecretKey, "vault-sk"},
		"users[0].password": {cfg.Users[0].Password, "alice-pw"},
		"users[1].password": {cfg.Users[1].Password, "plain"},
		"vault.token":       {cfg.Vault.Token, "cfg-token"},
		"vault client addr": {fv.addr, "https://vault.example:8200"},
		"vault client tok":  {fv.token, "cfg-token"},
	}
	for field, c := range checks {
		if c[0] != c[1] {
			t.Errorf("%s = %q, want %q", field, c[0], c[1])
		}
	}
}

func TestLoaderConnectionPriority(t *testing.T) {
	const noVaultBlock = `minio:
  secret_key: "vault://secret/my_service/s3:secret_key"
consul:
  token: "cfg-consul"
`
	tests := []struct {
		name                string
		yaml                string
		env                 map[string]string
		wantAddr, wantToken string
		wantConsulTok       string
	}{
		{
			name:     "config beats ENV",
			yaml:     strings.Replace(secretsYAML, "env://MM_LOADER_VAULT_TOKEN", "cfg-token", 1),
			env:      map[string]string{"VAULT_ADDR": "https://env:8200", "VAULT_TOKEN": "env-token", "MM_LOADER_ACCESS": "a", "MM_LOADER_ALICE": "b"},
			wantAddr: "https://vault.example:8200", wantToken: "cfg-token",
		},
		{
			name:     "ENV fallback when config is empty",
			yaml:     noVaultBlock,
			env:      map[string]string{"VAULT_ADDR": "https://env:8200", "VAULT_TOKEN": "env-token", "CONSUL_TOKEN": "env-consul"},
			wantAddr: "https://env:8200", wantToken: "env-token", wantConsulTok: "cfg-consul",
		},
		{
			// Neither the vault token nor the consul token is needed: no vault://
			// refs remain, so their unset variables must not fail the load.
			name: "unused connection settings are not resolved",
			yaml: `minio:
  secret_key: "plain"
vault:
  token: "env://MM_UNSET_VAULT_TOKEN"
consul:
  token: "env://MM_UNSET_CONSUL_TOKEN"
`,
			wantConsulTok: "env://MM_UNSET_CONSUL_TOKEN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearConnEnv(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			fv := newFakeVault()
			cfg, err := newTestLoader(tt.yaml, fv).Load(t.Context())
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if fv.addr != tt.wantAddr || fv.token != tt.wantToken {
				t.Errorf("vault client built with (%q, %q), want (%q, %q)", fv.addr, fv.token, tt.wantAddr, tt.wantToken)
			}
			if tt.wantConsulTok != "" && cfg.Consul.Token != tt.wantConsulTok {
				t.Errorf("consul.token = %q, want %q", cfg.Consul.Token, tt.wantConsulTok)
			}
		})
	}
}

func TestLoaderErrors(t *testing.T) {
	tests := []struct {
		name      string
		yaml      string
		env       map[string]string
		wantField string
		wantLine  int
		wantMsg   string
	}{
		{
			name:      "unset env var",
			yaml:      secretsYAML,
			env:       map[string]string{"MM_LOADER_ACCESS": "a", "MM_LOADER_VAULT_TOKEN": "t"},
			wantField: "users[0].password", wantLine: 9, wantMsg: "MM_LOADER_ALICE",
		},
		{
			name:      "unset vault token env",
			yaml:      secretsYAML,
			env:       map[string]string{"MM_LOADER_ACCESS": "a", "MM_LOADER_ALICE": "b"},
			wantField: "vault.token", wantLine: 6, wantMsg: "MM_LOADER_VAULT_TOKEN",
		},
		{
			name:      "vault ref without vault address",
			yaml:      "minio:\n  secret_key: \"vault://secret/s3:secret_key\"\n",
			wantField: "minio.secret_key", wantLine: 2, wantMsg: "Vault address",
		},
		{
			name:      "vault ref without vault token",
			yaml:      "minio:\n  secret_key: \"vault://secret/s3:secret_key\"\nvault:\n  addr: \"https://v:8200\"\n",
			wantField: "minio.secret_key", wantLine: 2, wantMsg: "Vault token",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearConnEnv(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			_, err := newTestLoader(tt.yaml, newFakeVault()).Load(t.Context())

			ce, ok := errors.AsType[*apperrors.ConfigError](err)
			if !ok {
				t.Fatalf("expected *ConfigError, got %T: %v", err, err)
			}
			if ce.Field != tt.wantField || ce.Line != tt.wantLine {
				t.Errorf("ConfigError at %s line %d, want %s line %d (%v)", ce.Field, ce.Line, tt.wantField, tt.wantLine, err)
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tt.wantMsg)
			}
		})
	}
}

func TestLoaderParseKeepsRefs(t *testing.T) {
	t.Parallel()

	// No env vars and no Vault: Parse must not try to resolve anything.
	cfg, name, err := config.NewLoader(memSource(secretsYAML)).Parse(t.Context())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if name != "mem.yaml" {
		t.Errorf("source name = %q, want mem.yaml", name)
	}
	if cfg.Users[0].Password != "env://MM_LOADER_ALICE" ||
		cfg.Minio.SecretKey != "vault://secret/my_service/s3:secret_key" ||
		cfg.Vault.Token != "env://MM_LOADER_VAULT_TOKEN" {
		t.Errorf("Parse resolved references: %+v", cfg)
	}
	if cfg.Vault.LineNumber != 6 { // first line of the block's content, as for minio
		t.Errorf("vault.LineNumber = %d, want 6", cfg.Vault.LineNumber)
	}
	if err := config.Validate(cfg, name); err != nil {
		t.Errorf("Validate of well-formed refs: %v", err)
	}
}
