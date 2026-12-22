package config

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"

	"github.com/grizzlybite/minio-manager/internal/state"
	"gopkg.in/yaml.v3"
)

// ImportOptions tune FromState.
type ImportOptions struct {
	IncludeBuiltinPolicies bool   // also export MinIO's built-in policies
	StateBucket            string // minio-manager state bucket to skip (default "minio-manager-state")
}

// FromState builds a Config from observed MinIO state — the inverse of the
// apply pipeline, used by the `import` command to bootstrap a config from a
// running cluster.
//
// User secret keys cannot be read back from MinIO, so every user's Password is
// left empty and must be filled in (or replaced with a vault:// reference)
// before the config is applied. Built-in MinIO policies are skipped unless
// opts.IncludeBuiltinPolicies is set; user references to them remain valid because the
// validator recognizes built-in policy names.
func FromState(cur state.CurrentState, opts ImportOptions) (Config, error) {
	cfg := Config{}
	stateBucket := cmp.Or(opts.StateBucket, defaultStateBucket)

	for _, b := range cur.Buckets {
		if b.Name == stateBucket {
			continue // minio-manager's own state, never part of a config
		}
		cfg.Buckets = append(cfg.Buckets, Bucket{
			Name:          b.Name,
			Region:        b.Region,
			Versioning:    b.Versioning,
			ObjectLocking: b.ObjectLocking,
			// A quota that is not a whole number of GiB cannot be expressed in
			// quota_gb; it is rounded up so the bucket is never shrunk.
			QuotaGB:       int64((b.QuotaBytes + state.BytesPerGB - 1) / state.BytesPerGB),
			LifecycleDays: b.LifecycleDays,
			Tags:          b.Tags,
		})
	}

	for _, u := range cur.Users {
		cfg.Users = append(cfg.Users, User{
			Name:     u.Name,
			Password: "", // secret keys are never returned by MinIO
			Policies: u.Policies,
			Enabled:  u.Enabled,
		})
	}

	for _, p := range cur.Policies {
		if !opts.IncludeBuiltinPolicies && state.IsBuiltinPolicy(p.Name) {
			continue
		}
		stmts, err := parseIAMDocument(p.Document)
		if err != nil {
			return Config{}, fmt.Errorf("policy %q: %w", p.Name, err)
		}
		cfg.Policies = append(cfg.Policies, Policy{Name: p.Name, Statements: stmts})
	}

	return cfg, nil
}

// Marshal renders the config as YAML matching the configs/example.yaml schema.
func Marshal(c Config) ([]byte, error) {
	b, err := yaml.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}
	return b, nil
}

// stringOrSlice unmarshals an IAM "Action"/"Resource" field that may be encoded
// either as a single string or as an array of strings.
type stringOrSlice []string

func (s *stringOrSlice) UnmarshalJSON(data []byte) error {
	var arr []string
	if err := json.Unmarshal(data, &arr); err == nil {
		*s = arr
		return nil
	}
	var single string
	if err := json.Unmarshal(data, &single); err != nil {
		return fmt.Errorf("expected string or array of strings: %w", err)
	}
	*s = []string{single}
	return nil
}

// iamDocumentIn mirrors the canonical IAM policy document for decoding.
type iamDocumentIn struct {
	Version   string `json:"Version"`
	Statement []struct {
		Effect    string                     `json:"Effect"`
		Action    stringOrSlice              `json:"Action"`
		Resource  stringOrSlice              `json:"Resource"`
		Sid       string                     `json:"Sid"`
		Condition map[string]json.RawMessage `json:"Condition"`
	} `json:"Statement"`
}

// parseIAMDocument decodes an IAM policy document into config statements. It is
// the inverse of buildIAMDocument and tolerates the string-or-array shapes that
// MinIO may return.
func parseIAMDocument(doc json.RawMessage) ([]Statement, error) {
	if len(doc) == 0 {
		return nil, nil
	}
	var in iamDocumentIn
	decoder := json.NewDecoder(bytes.NewReader(doc))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		return nil, fmt.Errorf("decode IAM document: %w", err)
	}
	if in.Version != "" && in.Version != "2012-10-17" {
		return nil, fmt.Errorf("unsupported IAM policy version %q", in.Version)
	}

	stmts := make([]Statement, 0, len(in.Statement))
	for i, s := range in.Statement {
		if len(s.Condition) > 0 {
			return nil, fmt.Errorf("statement %d uses Condition, which the YAML policy schema cannot represent", i+1)
		}
		stmts = append(stmts, Statement{
			Effect:    s.Effect,
			Actions:   s.Action,
			Resources: s.Resource,
		})
	}
	return stmts, nil
}
