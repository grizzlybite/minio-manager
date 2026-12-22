package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"
)

// testOpts are execution limits for tests that call loadConfigs directly.
var testOpts = runOptions{concurrency: 4, parallelTargets: 1, requestTimeout: time.Second}

// setFlags sets viper keys as if passed on the command line and resets viper
// afterwards. viper is global, so tests using it cannot run in parallel.
func setFlags(t *testing.T, kv map[string]any) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	for k, v := range kv {
		viper.Set(k, v)
	}
}

func writeConfig(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A reference in an overridden field must not be resolved: the flag wins and
// the unset variable / unreachable Vault is never consulted.
func TestLoadConfigsFlagSkipsReference(t *testing.T) {
	for _, k := range []string{"VAULT_ADDR", "VAULT_TOKEN", "MM_CLI_UNSET"} {
		t.Setenv(k, "")
	}
	cfgPath := writeConfig(t, "c.yaml", `minio:
  endpoint: "minio:9000"
  access_key: "env://MM_CLI_UNSET"
  secret_key: "vault://secret/s3:secret_key"
vault:
  token: "env://MM_CLI_UNSET"
`)
	setFlags(t, map[string]any{
		"config":           []string{cfgPath},
		"minio-access-key": "flag-ak",
		"minio-secret-key": "flag-sk",
		"vault-token":      "flag-token",
	})

	targets, err := loadConfigs(t.Context(), testOpts, true)
	if err != nil {
		t.Fatalf("loadConfigs: %v", err)
	}
	m, v := targets[0].cfg.Minio, targets[0].cfg.Vault
	if m.AccessKey != "flag-ak" || m.SecretKey != "flag-sk" || v.Token != "flag-token" {
		t.Errorf("got access=%q secret=%q vault.token=%q, want flag values", m.AccessKey, m.SecretKey, v.Token)
	}
}

func TestLoadConfigsFlagValueMayBeReference(t *testing.T) {
	t.Setenv("MM_CLI_SK", "from-env")
	cfgPath := writeConfig(t, "c.yaml", "minio:\n  secret_key: \"cfg-sk\"\n")
	setFlags(t, map[string]any{
		"config":           []string{cfgPath},
		"minio-secret-key": "env://MM_CLI_SK",
	})

	targets, err := loadConfigs(t.Context(), testOpts, true)
	if err != nil {
		t.Fatalf("loadConfigs: %v", err)
	}
	if got := targets[0].cfg.Minio.SecretKey; got != "from-env" {
		t.Errorf("secret_key = %q, want from-env", got)
	}
}

// With several targets, --minio-* overrides are ignored (each cluster keeps its
// own credentials), while --vault-token still applies to every target.
func TestLoadConfigsMultiTargetOverrides(t *testing.T) {
	t.Setenv("VAULT_TOKEN", "")
	a := writeConfig(t, "a.yaml", "minio:\n  secret_key: \"a-sk\"\n")
	b := writeConfig(t, "b.yaml", "minio:\n  secret_key: \"b-sk\"\n")
	setFlags(t, map[string]any{
		"config":           []string{a, b},
		"minio-secret-key": "flag-sk",
		"vault-token":      "flag-token",
	})

	targets, err := loadConfigs(t.Context(), testOpts, true)
	if err != nil {
		t.Fatalf("loadConfigs: %v", err)
	}
	for i, want := range []string{"a-sk", "b-sk"} {
		if got := targets[i].cfg.Minio.SecretKey; got != want {
			t.Errorf("target %d secret_key = %q, want %q", i, got, want)
		}
		if got := targets[i].cfg.Vault.Token; got != "flag-token" {
			t.Errorf("target %d vault.token = %q, want flag-token", i, got)
		}
	}
}

// validate (resolve=false) must not need the referenced variables or Vault.
func TestLoadConfigsWithoutResolve(t *testing.T) {
	t.Setenv("MM_CLI_UNSET", "")
	cfgPath := writeConfig(t, "c.yaml", `minio:
  secret_key: "vault://secret/s3:secret_key"
users:
  - name: alice
    password: "env://MM_CLI_UNSET"
`)
	setFlags(t, map[string]any{"config": []string{cfgPath}})

	targets, err := loadConfigs(t.Context(), testOpts, false)
	if err != nil {
		t.Fatalf("loadConfigs: %v", err)
	}
	if got := targets[0].cfg.Users[0].Password; got != "env://MM_CLI_UNSET" {
		t.Errorf("password = %q, want the unresolved reference", got)
	}
}

// A global MINIO_* variable must not redirect a config that names its own
// cluster (flag > file > ENV); it only fills fields the config leaves empty.
func TestLoadConfigsMinioEnvIsFallbackOnly(t *testing.T) {
	t.Setenv("MINIO_ENDPOINT", "prod:9000")
	t.Setenv("MINIO_ACCESS_KEY", "env-ak")
	t.Setenv("MINIO_SECRET_KEY", "env-sk")
	cfgPath := writeConfig(t, "dev.yaml", "minio:\n  endpoint: \"dev:9000\"\n  access_key: \"dev-ak\"\n")
	setFlags(t, map[string]any{"config": []string{cfgPath}})

	targets, err := loadConfigs(t.Context(), testOpts, true)
	if err != nil {
		t.Fatalf("loadConfigs: %v", err)
	}
	m := targets[0].cfg.Minio
	if m.Endpoint != "dev:9000" || m.AccessKey != "dev-ak" {
		t.Errorf("config values overridden by ENV: endpoint=%q access=%q", m.Endpoint, m.AccessKey)
	}
	if m.SecretKey != "env-sk" {
		t.Errorf("secret_key = %q, want the MINIO_SECRET_KEY fallback", m.SecretKey)
	}
}

// With several clusters the MINIO_* fallback is not applied: each cluster
// must carry its own connection settings.
func TestLoadConfigsMinioEnvIgnoredForMultipleTargets(t *testing.T) {
	t.Setenv("MINIO_SECRET_KEY", "env-sk")
	a := writeConfig(t, "a.yaml", "minio:\n  endpoint: \"a:9000\"\n")
	b := writeConfig(t, "b.yaml", "minio:\n  endpoint: \"b:9000\"\n")
	setFlags(t, map[string]any{"config": []string{a, b}})

	targets, err := loadConfigs(t.Context(), testOpts, true)
	if err != nil {
		t.Fatalf("loadConfigs: %v", err)
	}
	for _, tg := range targets {
		if tg.cfg.Minio.SecretKey != "" {
			t.Errorf("%s: secret_key = %q, want empty", tg.name, tg.cfg.Minio.SecretKey)
		}
	}
}
