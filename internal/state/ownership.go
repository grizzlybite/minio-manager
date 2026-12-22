package state

import (
	"errors"
	"fmt"
	"slices"
)

const (
	ManagedOnly    = "managed-only"
	Allow          = "allow"
	CreateOnly     = "create-only"
	FailOnConflict = "fail-on-conflict"
)

type PolicyConflict struct{ User, Policy string }

func (c *PolicyConflict) Error() string {
	return fmt.Sprintf("user %q: policy %q differs from config, assignment blocked (create-only)", c.User, c.Policy)
}
func CheckMode(mode string, disabled bool) error {
	switch mode {
	case "", Allow, CreateOnly, FailOnConflict:
	case ManagedOnly:
		if disabled {
			return errors.New("managed-only requires state.enabled: true")
		}
	default:
		return errors.New("expected managed-only, allow, create-only or fail-on-conflict")
	}
	return nil
}

// PrepareUpdates applies ownership checks before any operation can be executed.
// A password cannot be compared. Only schedule writes in modes that permit them.
func (d *DiffResult) PrepareUpdates(want DesiredState, have CurrentState, mode string, disabled bool, rotate string) error {
	if err := CheckMode(mode, disabled); err != nil {
		return err
	}
	if mode == "" {
		mode = ManagedOnly
		if disabled {
			mode = Allow
		}
	}
	if rotate != "" && (mode == CreateOnly || mode == FailOnConflict) {
		return errors.New("password rotation requires a mode allowing updates")
	}
	if rotate != "" && !slices.ContainsFunc(want.Users, func(u UserSpec) bool { return u.Name == rotate }) {
		return fmt.Errorf("rotation user %q is not declared", rotate)
	}
	if disabled && mode == Allow || rotate != "" {
		current := make(map[string]UserInfo, len(have.Users))
		for _, u := range have.Users {
			current[u.Name] = u
		}
		index := make(map[string]int, len(d.UsersToUpdate))
		for i, u := range d.UsersToUpdate {
			index[u.Name] = i
		}
		for _, u := range want.Users {
			c, exists := current[u.Name]
			if !exists || (!disabled && u.Name != rotate) {
				continue
			}
			i, ok := index[u.Name]
			if !ok {
				i = len(d.UsersToUpdate)
				d.UsersToUpdate = append(d.UsersToUpdate, UserUpdate{Name: u.Name, Desired: u, Current: c})
			}
			upd := &d.UsersToUpdate[i]
			upd.Changes = append(upd.Changes, Change{"password", "unknown", "***"})
		}
	}
	if mode == CreateOnly {
		conflicts := make(map[string]bool, len(d.PoliciesToUpdate))
		for _, p := range d.PoliciesToUpdate {
			conflicts[p.Name] = true
		}
		var blocked []error
		for _, u := range d.UsersToCreate {
			for _, p := range u.Policies {
				if conflicts[p] {
					blocked = append(blocked, &PolicyConflict{User: u.Name, Policy: p})
				}
			}
		}
		if err := errors.Join(blocked...); err != nil {
			return err
		}
	}
	owned, adopt := d.Managed.Set(), d.Adopt.Set()
	var errs []error
	skip := func(kind, name string, managed bool) bool {
		switch mode {
		case CreateOnly:
			d.Warnings = append(d.Warnings, Warning{kind, name, "existing resource kept (create-only)"})
			return true
		case FailOnConflict:
			errs = append(errs, fmt.Errorf("%s %q differs from config (fail-on-conflict)", kind, name))
		case ManagedOnly:
			if !managed {
				errs = append(errs, fmt.Errorf("%s %q is outside this state; review plan --adopt before taking ownership", kind, name))
			}
		}
		return false
	}
	d.UsersToUpdate = slices.DeleteFunc(d.UsersToUpdate, func(u UserUpdate) bool { return skip("user", u.Name, owned.Users[u.Name] || adopt.Users[u.Name]) })
	d.BucketsToUpdate = slices.DeleteFunc(d.BucketsToUpdate, func(b BucketUpdate) bool {
		return skip("bucket", b.Name, owned.Buckets[b.Name] || adopt.Buckets[b.Name])
	})
	d.PoliciesToUpdate = slices.DeleteFunc(d.PoliciesToUpdate, func(p PolicyUpdate) bool {
		return skip("policy", p.Name, owned.Policies[p.Name] || adopt.Policies[p.Name])
	})
	if err := errors.Join(errs...); err != nil {
		return err
	}
	// MinIO does not allow policy association changes on disabled accounts.
	for i := range d.UsersToUpdate {
		u := &d.UsersToUpdate[i]
		if u.Desired.Enabled || !HasChange(u.Changes, "policies") {
			continue
		}
		d.Warnings = append(d.Warnings, Warning{"user", u.Name, "policy changes deferred until account is enabled"})
		u.Changes = slices.DeleteFunc(u.Changes, func(c Change) bool { return c.Field == "policies" })
	}
	d.UsersToUpdate = slices.DeleteFunc(d.UsersToUpdate, func(u UserUpdate) bool { return len(u.Changes) == 0 })
	return nil
}
