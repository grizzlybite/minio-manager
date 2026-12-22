package config_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/grizzlybite/minio-manager/internal/config"
	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
)

func TestBucketAccessPreservesDesiredState(t *testing.T) {
	t.Parallel()

	bucket, user, policy := validBucket(), validUser(), validPolicy()
	user.Policies = append(user.Policies, "readonly")
	legacy := config.Config{
		Buckets: []config.Bucket{bucket}, Users: []config.User{user}, Policies: []config.Policy{policy},
	}
	bucket.Access = []config.BucketAccess{{Policy: policy.Name, Users: []string{user.Name}}}
	migrated := config.Config{
		Buckets: []config.Bucket{bucket}, Users: []config.User{user}, Policies: []config.Policy{policy},
	}
	// The same grant can appear in both forms during migration.
	if got, want := migrated.ToDesired(), legacy.ToDesired(); !reflect.DeepEqual(got, want) {
		t.Fatal("duplicated assignment changed the desired state")
	}

	legacy.Users[0].Policies = []string{"readonly", policy.Name}
	migrated.Users[0].Policies = []string{"readonly"}
	if err := config.Validate(&migrated, "test.yaml"); err != nil {
		t.Fatal(err)
	}
	if got, want := migrated.ToDesired(), legacy.ToDesired(); !reflect.DeepEqual(got, want) {
		t.Fatal("moving an assignment changed the desired state")
	}
}

func TestBucketAccessValidation(t *testing.T) {
	t.Parallel()

	const fixture = `buckets:
  - name: other-bucket
    access:
      - policy: p1
        users: [alice]
users:
  - name: alice
    password: env://ALICE_PASSWORD
policies:
  - name: p1
    statements:
      - effect: Allow
        actions: [s3:GetObject]
        resources: [arn:aws:s3:::my-bucket/*]
`
	cfg, source, err := config.NewLoader(memSource(fixture)).Parse(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = config.Validate(cfg, source)
	ce, ok := errors.AsType[*apperrors.ConfigError](err)
	if !ok || ce.Line != 4 || ce.Field != "buckets[0].access[0].policy" {
		t.Fatalf("want an error on the grant for the wrong bucket at line 4, got %v", err)
	}

	cfg.Buckets[0].Name = "my-bucket"
	cfg.Buckets[0].Access[0].Users = []string{"unknown"}
	err = config.Validate(cfg, source)
	ce, ok = errors.AsType[*apperrors.ConfigError](err)
	if !ok || ce.Line != 5 || ce.Field != "buckets[0].access[0].users[0]" {
		t.Fatalf("want an error for the unknown user at line 5, got %v", err)
	}
}
