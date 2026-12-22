package cli

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
	"github.com/grizzlybite/minio-manager/internal/state"
)

func TestErrorDetailsKeepsEveryResourceAndTarget(t *testing.T) {
	t.Parallel()
	err := errors.Join(
		fmt.Errorf("team-a: %w", errors.Join(
			&apperrors.MinioError{Op: "create", Kind: apperrors.ResourceBucket, Resource: "data", Cause: errors.New("access denied")},
			&apperrors.MinioError{Op: "attach policies", Kind: apperrors.ResourceUser, Resource: "alice", Cause: errors.New("request timeout")},
		)),
		fmt.Errorf("team-b: %w", &apperrors.MinioError{Op: "update", Kind: apperrors.ResourcePolicy, Resource: "rw", Cause: errors.New("access denied")}),
	)
	var got []errorDetail
	appendErrorDetails(&got, "", err)
	want := []errorDetail{
		{Message: "team-a: create: access denied", Bucket: "data"},
		{Message: "team-a: attach policies: request timeout", User: "alice"},
		{Message: "team-b: update: access denied", Policy: "rw"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("details = %+v, want %+v", got, want)
	}
}

func TestPartialCreationAndConflictDetails(t *testing.T) {
	t.Parallel()
	err := &targetError{name: "qa", err: errors.Join(
		fmt.Errorf("user created, setup failed: %w", &apperrors.MinioError{Op: "attach policies", Kind: apperrors.ResourceUser, Resource: "backend", Cause: errors.New("access denied")}),
		&state.PolicyConflict{User: "reader", Policy: "data"},
	)}
	var got []errorDetail
	appendErrorDetails(&got, "", err)
	want := []errorDetail{
		{Target: "qa", User: "backend", Message: "user created, setup failed: attach policies: access denied"},
		{Target: "qa", User: "reader", Policy: "data", Message: "policy differs from config, assignment blocked (create-only)"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("details: %+v", got)
	}
}
