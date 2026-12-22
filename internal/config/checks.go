package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/grizzlybite/minio-manager/internal/state"
	"github.com/minio/minio-go/v7/pkg/tags"
	"github.com/minio/pkg/v3/policy"
)

func validateManagement(c *Config, file string) []error {
	var errs []error
	m := c.Management
	if err := state.CheckMode(m.ExistingResources, c.State.Disabled()); err != nil {
		errs = append(errs, cfgErr(file, 0, "management.existing_resources", err.Error()))
	}
	prefixes := m.AllowedPrefixes
	check := func(kind string, allowed []string, count int, name func(int) string) {
		if allowed == nil {
			return
		}
		path := "management.allowed_prefixes." + kind
		if len(allowed) == 0 {
			errs = append(errs, cfgErr(file, 0, path, "specify at least one prefix"))
			return
		}
		for i, s := range allowed {
			if strings.TrimSpace(s) == "" {
				errs = append(errs, cfgErr(file, 0, fmt.Sprintf("%s[%d]", path, i), "prefix cannot be empty"))
				return
			}
		}
		for i := range count {
			if !slices.ContainsFunc(allowed, func(s string) bool { return strings.HasPrefix(name(i), s) }) {
				errs = append(errs, cfgErr(file, 0, fmt.Sprintf("%s[%d].name", kind, i), "name must start with one of "+strings.Join(allowed, ", ")))
			}
		}
	}
	check("users", prefixes.Users, len(c.Users), func(i int) string { return c.Users[i].Name })
	check("policies", prefixes.Policies, len(c.Policies), func(i int) string { return c.Policies[i].Name })
	check("buckets", prefixes.Buckets, len(c.Buckets), func(i int) string { return c.Buckets[i].Name })
	return errs
}

func validateTags(b Bucket, file, field string) []error {
	var errs []error
	if len(b.Tags) > 50 {
		errs = append(errs, cfgErr(file, b.LineNumber, field, "at most 50 bucket tags allowed"))
	}
	for _, k := range slices.Sorted(maps.Keys(b.Tags)) {
		if _, err := tags.NewTags(map[string]string{k: b.Tags[k]}, false); err != nil {
			errs = append(errs, cfgErr(file, b.LineNumber, field+"."+k, err.Error()))
		}
	}
	return errs
}

func invalidName(name string) bool {
	return strings.TrimSpace(name) != name || strings.ContainsAny(name, ",/\\") || strings.ContainsFunc(name, unicode.IsControl)
}

func validateIAM(st Statement, file, field string, line int) []error {
	var errs []error
	for i, a := range st.Actions {
		set := policy.NewActionStrings(a)
		if a == "" || set.Validate() != nil && set.ValidateAdmin() != nil && set.ValidateSTS() != nil && set.ValidateKMS() != nil {
			errs = append(errs, cfgErr(file, line, fmt.Sprintf("%s.actions[%d]", field, i), fmt.Sprintf("unsupported IAM action %q", a)))
		}
	}
	for i, r := range st.Resources {
		var arn policy.Resource
		raw, _ := json.Marshal(r)
		if json.Unmarshal(raw, &arn) != nil || !arn.IsValid() || r == "arn:aws:s3:::" {
			errs = append(errs, cfgErr(file, line, fmt.Sprintf("%s.resources[%d]", field, i), "invalid resource, expected an ARN or *"))
		}
	}
	return errs
}

// AccessWarnings identifies grants that deserve review without rejecting intentional wildcards.
func (c *Config) AccessWarnings() []state.Warning {
	var out []state.Warning
	for _, p := range c.Policies {
		for _, st := range p.Statements {
			if st.Effect == "Allow" && (slices.Contains(st.Actions, "*") || slices.Contains(st.Actions, "s3:*") || slices.Contains(st.Actions, "admin:*") || slices.Contains(st.Resources, "*") || slices.Contains(st.Resources, "arn:aws:s3:::*")) {
				out = append(out, state.Warning{Kind: "policy", Name: p.Name, Message: "broad wildcard grant, review allowed actions and resources"})
				break
			}
		}
	}
	return out
}
