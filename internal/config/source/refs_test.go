package source_test

import (
	"testing"

	"github.com/grizzlybite/minio-manager/internal/config/source"
)

func TestParseVaultRef(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		ref      string
		wantPath string
		wantKey  string
		wantErr  bool
	}{
		{name: "path and key", ref: "vault://secret/my_service/s3:secret_key", wantPath: "secret/my_service/s3", wantKey: "secret_key"},
		{name: "explicit data segment", ref: "vault://secret/data/minio:password", wantPath: "secret/data/minio", wantKey: "password"},
		{name: "last colon separates key", ref: "vault://secret/a:b:key", wantPath: "secret/a:b", wantKey: "key"},
		{name: "surrounding slashes trimmed", ref: "vault:///secret/minio/:pw", wantPath: "secret/minio", wantKey: "pw"},
		{name: "missing key separator", ref: "vault://secret/minio", wantErr: true},
		{name: "legacy hash separator", ref: "vault://secret/minio#password", wantErr: true},
		{name: "empty key", ref: "vault://secret/minio:", wantErr: true},
		{name: "empty path", ref: "vault://:password", wantErr: true},
		{name: "wrong prefix", ref: "env://X", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path, key, err := source.ParseVaultRef(tt.ref)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseVaultRef(%q): expected error, got path=%q key=%q", tt.ref, path, key)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseVaultRef(%q): unexpected error: %v", tt.ref, err)
			}
			if path != tt.wantPath || key != tt.wantKey {
				t.Errorf("ParseVaultRef(%q) = (%q, %q), want (%q, %q)", tt.ref, path, key, tt.wantPath, tt.wantKey)
			}
		})
	}
}

func TestCheckRef(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{name: "plain value", value: "s3cr3t"},
		{name: "empty value", value: ""},
		{name: "env ref", value: "env://MINIO_ALICE_PASSWORD"},
		{name: "env ref underscore start", value: "env://_X1"},
		{name: "env ref empty name", value: "env://", wantErr: true},
		{name: "env ref bad name", value: "env://1BAD-NAME", wantErr: true},
		{name: "vault ref", value: "vault://secret/my_service/s3:secret_key"},
		{name: "vault ref without key", value: "vault://secret/my_service/s3", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := source.CheckRef(tt.value)
			if (err != nil) != tt.wantErr {
				t.Errorf("CheckRef(%q) error = %v, wantErr %v", tt.value, err, tt.wantErr)
			}
		})
	}
}

// TestResolveEnv uses t.Setenv and therefore cannot run in parallel.
func TestResolveEnv(t *testing.T) {
	t.Setenv("MM_TEST_SECRET", "from-env")
	t.Setenv("MM_TEST_EMPTY", "")

	got, err := source.ResolveEnv("env://MM_TEST_SECRET")
	if err != nil || got != "from-env" {
		t.Fatalf("ResolveEnv set var = (%q, %v), want (\"from-env\", nil)", got, err)
	}
	if _, err := source.ResolveEnv("env://MM_TEST_EMPTY"); err == nil {
		t.Error("ResolveEnv empty var: expected error")
	}
	if _, err := source.ResolveEnv("env://MM_TEST_SURELY_UNSET_VAR"); err == nil {
		t.Error("ResolveEnv unset var: expected error")
	}
}
