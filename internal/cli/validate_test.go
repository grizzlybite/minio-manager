package cli

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestValidatePrintBucketAccess(t *testing.T) {
	cfgPath := writeConfig(t, "access.yaml", `buckets:
  - name: app-data
    access:
      - policy: upload
        users: [jack]
  - name: app-logs
users:
  - name: jack
    password: env://UNRESOLVED_BUCKET_ACCESS_TEST
    policies: [upload, readonly-app-data, readonly, cross-bucket, deny-data, wildcard]
  - name: bob
    password: vault://secret/minio/bob:password
    policies: [readonly-app-data]
policies:
  - name: upload
    statements:
      - effect: Allow
        actions: [s3:PutObject]
        resources: [arn:aws:s3:::app-data/backups/*]
  - name: readonly-app-data
    statements:
      - effect: Allow
        actions: [s3:ListBucket]
        resources: [arn:aws:s3:::app-data]
      - effect: Allow
        actions: [s3:GetObject]
        resources: [arn:aws:s3:::app-data/*]
  - name: cross-bucket
    statements:
      - effect: Allow
        actions: [s3:GetObject]
        resources: [arn:aws:s3:::app-data/*, arn:aws:s3:::app-logs/*]
  - name: deny-data
    statements:
      - effect: Deny
        actions: [s3:GetObject]
        resources: [arn:aws:s3:::app-data/*]
  - name: wildcard
    statements:
      - effect: Allow
        actions: [s3:GetObject]
        resources: [arn:aws:s3:::app-*/*]
`)
	setFlags(t, nil)
	logger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(logger) })

	cmd := NewRootCommand(BuildInfo{})
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"validate", "--print-bucket-access", "--config", cfgPath})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	const want = `buckets:
  - name: app-data
    access:
      - policy: readonly-app-data
        users: [bob, jack]
      - policy: upload
        users: [jack]
`
	if got := stdout.String(); got != want {
		t.Errorf("stdout =\n%s\nwant:\n%s", got, want)
	}
	for _, reason := range []string{"references multiple buckets", "contains a non-Allow statement", "built-in MinIO policy", "does not name a single S3 bucket"} {
		if !strings.Contains(stderr.String(), reason) {
			t.Errorf("missing %q in stderr:\n%s", reason, stderr.String())
		}
	}
}
