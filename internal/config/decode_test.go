package config_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/grizzlybite/minio-manager/internal/config"
	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
	"github.com/grizzlybite/minio-manager/internal/state"
)

func TestStrictYAML(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, input, message string
		line                 int
	}{
		{"unknown key", "buckets:\n  - name: data\n    lifecyle_days: 15\n", "unknown field", 3},
		{"duplicate key", "state:\n  name: first\n  name: second\n", "duplicate mapping key", 3},
		{"multiple documents", "buckets: []\n---\nusers: []\n", "single YAML document", 2},
		{"wrong type", "users:\n  - name: bob\n    password: {hidden-secret: a}\n", "expected string", 3},
		{"semantic error", "buckets:\n  - name: data\n    lifecycle_days: -4\n", "lifecycle_days must be >= 0", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, name, err := config.NewLoader(memSource(tc.input)).Parse(t.Context())
			if err == nil {
				err = config.Validate(cfg, name)
			}
			diagnostic, ok := errors.AsType[*apperrors.ConfigError](err)
			if !ok || diagnostic.Line != tc.line || !strings.Contains(diagnostic.Error(), tc.message) {
				t.Fatalf("want %q at line %d, got %v", tc.message, tc.line, err)
			}
			if strings.Contains(err.Error(), "hidden-secret") {
				t.Fatalf("diagnostic exposed a secret: %v", err)
			}
		})
	}
}

func TestExplicitBucketResetsRequireOptIn(t *testing.T) {
	t.Parallel()
	const source = `buckets:
  - name: data
    quota_gb: 0
    tags: {}
    versioning: false
`
	cfg, _, err := config.NewLoader(memSource(source)).Parse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	current := state.CurrentState{Buckets: []state.BucketInfo{{
		Name: "data", QuotaBytes: 2 * state.BytesPerGB, Tags: map[string]string{"env": "prod"},
		Versioning: true, LifecycleDays: 30,
	}}}
	diff := state.Diff(cfg.ToDesired(), current)
	diff.ProtectBucketResets(false)
	if len(diff.BucketsToUpdate) != 0 || len(diff.Warnings) != 3 {
		t.Fatalf("expected three blocked explicit resets and no updates, got %+v", diff)
	}

	diff = state.Diff(cfg.ToDesired(), current)
	diff.ProtectBucketResets(true)
	if len(diff.BucketsToUpdate) != 1 {
		t.Fatalf("expected one bucket update with explicit resets, got %+v", diff)
	}
	changes := diff.BucketsToUpdate[0].Changes
	if len(changes) != 3 || state.HasChange(changes, "lifecycle_days") {
		t.Fatalf("expected only the three explicit resets, got %+v", changes)
	}
}

func TestManagementValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		yaml, field string
		line        int
	}{
		{"state: {enabled: false}\nmanagement: {existing_resources: managed-only}", "management.existing_resources", 2},
		{"management: {allowed_prefixes: {users: [svc-]}}\nusers: [{name: backend, password: env://PASSWORD}]", "users[0].name", 2},
		{"buckets:\n- name: data\n  tags: {bad!: x}", "buckets[0].tags.bad!", 3},
		{"buckets:\n- name: data\n  object_locking: true\n  versioning: false", "buckets[0].versioning", 4},
		{"policies: [{name: readonly}]", "policies[0].name", 1},
		{"policies:\n- name: upload\n  statements:\n  - effect: Allow\n    actions: [s3:NotAnAction]\n    resources: [bad]", "policies[0].statements[0].actions[0]", 5},
		{"policies:\n- name: upload\n  statements:\n  - effect: Allow\n    actions: [s3:GetObject]\n    resources: [bad]", "policies[0].statements[0].resources[0]", 6},
	} {
		cfg, name, err := config.NewLoader(memSource(tc.yaml)).Parse(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if diag := findConfigError(t, config.Validate(cfg, name), tc.field); diag.Line != tc.line {
			t.Fatal(diag)
		}
	}
}
func TestEnabledDefaultsAndWildcards(t *testing.T) {
	t.Parallel()
	cfg, name, err := config.NewLoader(memSource(`users:
- {name: backend, password: env://SECRET}
- {name: auditor, password: env://SECRET, enabled: false}
policies:
- name: broad
  statements: [{effect: Allow, actions: ["s3:*"], resources: ["*"]}]
`)).Parse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Validate(cfg, name); err != nil {
		t.Fatal(err)
	}
	if !cfg.Users[0].Enabled || cfg.Users[1].Enabled || len(cfg.AccessWarnings()) != 1 {
		t.Fatal("unexpected defaults or missing warning")
	}
}

func TestRejectExplicitNulls(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		data, field string
		line        int
	}{
		{"users:\n- name: bob\n  password: test-fixture\n  enabled: null", "users[0].enabled", 4},
		{"users: [{name: bob, password: test-fixture, policies: ~}]", "users[0].policies", 1},
		{"buckets:\n- name: data\n  quota_gb:", "buckets[0].quota_gb", 3},
		{"state: {enabled: NULL}", "state.enabled", 1},
		{"users: [null]", "users[0]", 1},
	} {
		_, _, err := config.NewLoader(memSource(tc.data)).Parse(t.Context())
		if d := findConfigError(t, err, tc.field); d.Line != tc.line || !strings.Contains(d.Message, "null") {
			t.Fatal(d)
		}
	}
}
