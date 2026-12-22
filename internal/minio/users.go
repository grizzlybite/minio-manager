package minio

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
	"github.com/grizzlybite/minio-manager/internal/state"
	madmin "github.com/minio/madmin-go/v4"
)

// CreateUser creates a user, sets its account status and attaches its policies.
// created reports whether the user exists afterwards, even if a later step
// failed. The password is never logged.
func (c *Client) CreateUser(ctx context.Context, spec state.UserSpec) (created bool, err error) {
	// This server cannot attach policies to disabled accounts. Never expose
	// the configured credential while staging a new disabled account.
	staging := !spec.Enabled && len(spec.Policies) > 0
	password := spec.Password
	if staging {
		if len(password) < 8 || len(password) > 40 {
			return false, &apperrors.MinioError{Op: "create", Kind: apperrors.ResourceUser, Resource: spec.Name, Cause: errors.New("expected a password of 8 to 40 bytes")}
		}
		password = rand.Text()
	}
	if err := c.Admin.SetUser(ctx, spec.Name, password, statusFor(spec.Enabled || staging)); err != nil {
		return false, &apperrors.MinioError{Op: "create", Kind: apperrors.ResourceUser, Resource: spec.Name, Cause: err}
	}
	setupErr := c.reconcileUserPolicies(ctx, spec.Name, spec.Policies, nil)
	if staging {
		// Finalize even if policy assignment failed.
		if err := c.Admin.SetUser(ctx, spec.Name, spec.Password, madmin.AccountDisabled); err != nil {
			if disableErr := c.Admin.SetUserStatus(ctx, spec.Name, madmin.AccountDisabled); disableErr != nil {
				setupErr = errors.Join(setupErr, &apperrors.MinioError{Op: "disable staged account", Kind: apperrors.ResourceUser, Resource: spec.Name, Cause: disableErr})
			}
			setupErr = errors.Join(setupErr, &apperrors.MinioError{Op: "finalize disabled account, verify status and rotate password before use", Kind: apperrors.ResourceUser, Resource: spec.Name, Cause: err})
		}
	}
	if setupErr != nil {
		return true, fmt.Errorf("user created, setup failed: %w", setupErr)
	}
	c.log.Info("user created", "user", spec.Name)
	return true, nil
}

// UpdateUser only sends credentials when the plan explicitly calls for it.
func (c *Client) UpdateUser(ctx context.Context, upd state.UserUpdate) error {
	d := upd.Desired
	var err error
	switch {
	case state.HasChange(upd.Changes, "password"):
		err = c.Admin.SetUser(ctx, d.Name, d.Password, statusFor(d.Enabled))
	case state.HasChange(upd.Changes, "enabled"):
		err = c.Admin.SetUserStatus(ctx, d.Name, statusFor(d.Enabled))
	}
	if err != nil {
		return &apperrors.MinioError{Op: "update", Kind: apperrors.ResourceUser, Resource: d.Name, Cause: err}
	}
	if d.Enabled {
		if err := c.reconcileUserPolicies(ctx, d.Name, d.Policies, upd.Current.Policies); err != nil {
			if !upd.Current.Enabled {
				if disableErr := c.Admin.SetUserStatus(ctx, d.Name, madmin.AccountDisabled); disableErr != nil {
					return errors.Join(err, &apperrors.MinioError{Op: "restore disabled status", Kind: apperrors.ResourceUser, Resource: d.Name, Cause: disableErr})
				}
			}
			return err
		}
	}
	c.log.Info("user updated", "user", d.Name)
	return nil
}

// DeleteUser removes a user.
func (c *Client) DeleteUser(ctx context.Context, name string) error {
	if err := c.Admin.RemoveUser(ctx, name); err != nil {
		return &apperrors.MinioError{Op: "delete", Kind: apperrors.ResourceUser, Resource: name, Cause: err}
	}
	c.log.Info("user deleted", "user", name)
	return nil
}

// reconcileUserPolicies attaches policies present in desired but not current,
// and detaches policies present in current but not desired.
func (c *Client) reconcileUserPolicies(ctx context.Context, user string, desired, current []string) error {
	toAttach := setDifference(desired, current)
	toDetach := setDifference(current, desired)

	if len(toAttach) > 0 {
		_, err := c.Admin.AttachPolicy(ctx, madmin.PolicyAssociationReq{User: user, Policies: toAttach})
		if err != nil {
			return &apperrors.MinioError{Op: "attach policies", Kind: apperrors.ResourceUser, Resource: user, Cause: err}
		}
	}
	if len(toDetach) > 0 {
		_, err := c.Admin.DetachPolicy(ctx, madmin.PolicyAssociationReq{User: user, Policies: toDetach})
		if err != nil {
			return &apperrors.MinioError{Op: "detach policies", Kind: apperrors.ResourceUser, Resource: user, Cause: err}
		}
	}
	return nil
}

// statusFor maps the enabled flag to a MinIO account status.
func statusFor(enabled bool) madmin.AccountStatus {
	if enabled {
		return madmin.AccountEnabled
	}
	return madmin.AccountDisabled
}

// setDifference returns the elements of a that are not present in b.
func setDifference(a, b []string) []string {
	if len(a) == 0 {
		return nil
	}
	inB := make(map[string]bool, len(b))
	for _, s := range b {
		inB[s] = true
	}
	var diff []string
	for _, s := range a {
		if !inB[s] {
			diff = append(diff, s)
		}
	}
	return diff
}
