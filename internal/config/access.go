package config

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/grizzlybite/minio-manager/internal/state"
)

// BucketAccessReport is a YAML fragment containing buckets with assignments.
type BucketAccessReport struct {
	Buckets []BucketAccessEntry `yaml:"buckets"`
}

type BucketAccessEntry struct {
	Name   string         `yaml:"name"`
	Access []BucketAccess `yaml:"access"`
}

func (c *Config) policiesByName() map[string]Policy {
	policies := make(map[string]Policy, len(c.Policies))
	for _, policy := range c.Policies {
		policies[policy.Name] = policy
	}
	return policies
}

// policyBucket identifies policies that can be represented as a grant for one
// bucket. Object patterns are allowed after the literal bucket name.
func policyBucket(name string, statements []Statement) (string, error) {
	if state.IsBuiltinPolicy(name) {
		return "", fmt.Errorf("built-in MinIO policy")
	}

	var bucket string
	for _, statement := range statements {
		if statement.Effect != "Allow" {
			return "", fmt.Errorf("contains a non-Allow statement")
		}
		for _, resource := range statement.Resources {
			name, ok := strings.CutPrefix(resource, "arn:aws:s3:::")
			name, _, _ = strings.Cut(name, "/")
			if !ok || !bucketNameRe.MatchString(name) {
				return "", fmt.Errorf("resource %q does not name a single S3 bucket", resource)
			}
			if bucket != "" && bucket != name {
				return "", fmt.Errorf("references multiple buckets")
			}
			bucket = name
		}
	}
	if bucket == "" {
		return "", fmt.Errorf("has no S3 bucket resources")
	}
	return bucket, nil
}

func validateBucketAccess(c *Config, file string) []error {
	policies := c.policiesByName()
	users := make(map[string]bool, len(c.Users))
	for _, user := range c.Users {
		users[user.Name] = true
	}

	var errs []error
	for i, bucket := range c.Buckets {
		for j, grant := range bucket.Access {
			field := fmt.Sprintf("buckets[%d].access[%d]", i, j)
			line := cmp.Or(grant.LineNumber, bucket.LineNumber)
			policy, declared := policies[grant.Policy]
			switch {
			case grant.Policy == "":
				errs = append(errs, cfgErr(file, line, field+".policy", "policy name is required"))
			case !declared && !state.IsBuiltinPolicy(grant.Policy):
				errs = append(errs, cfgErr(file, line, field+".policy",
					fmt.Sprintf("references undefined policy %q", grant.Policy)))
			default:
				name, err := policyBucket(grant.Policy, policy.Statements)
				if err != nil {
					errs = append(errs, cfgErr(file, line, field+".policy", fmt.Sprintf("policy %q: %v", grant.Policy, err)))
				} else if name != bucket.Name {
					errs = append(errs, cfgErr(file, line, field+".policy",
						fmt.Sprintf("policy %q targets bucket %q, expected %q", grant.Policy, name, bucket.Name)))
				}
			}

			if len(grant.Users) == 0 {
				errs = append(errs, cfgErr(file, line, field+".users", "at least one user is required"))
			}
			for k, user := range grant.Users {
				if user == "" || !users[user] {
					errs = append(errs, cfgErr(file, line, fmt.Sprintf("%s.users[%d]", field, k),
						fmt.Sprintf("references undefined user %q", user)))
				}
			}
		}
	}
	return errs
}

func (c *Config) bucketPoliciesByUser() map[string][]string {
	policies := make(map[string][]string)
	for _, bucket := range c.Buckets {
		for _, grant := range bucket.Access {
			for _, user := range grant.Users {
				policies[user] = append(policies[user], grant.Policy)
			}
		}
	}
	return policies
}

func mergeUserPolicies(direct, fromBuckets []string) []string {
	if len(fromBuckets) == 0 {
		return direct
	}
	merged := make([]string, 0, len(direct)+len(fromBuckets))
	seen := make(map[string]bool, cap(merged))
	for _, group := range [][]string{direct, fromBuckets} {
		for _, policy := range group {
			if !seen[policy] {
				merged = append(merged, policy)
				seen[policy] = true
			}
		}
	}
	return merged
}

// ReportBucketAccess groups assignments in a validated config by their bucket.
// It reports why each assigned policy that cannot be represented was skipped.
func (c *Config) ReportBucketAccess() (BucketAccessReport, []string) {
	bucketPolicies := c.bucketPoliciesByUser()
	usersByPolicy := make(map[string][]string)
	for _, user := range c.Users {
		for _, policy := range mergeUserPolicies(user.Policies, bucketPolicies[user.Name]) {
			usersByPolicy[policy] = append(usersByPolicy[policy], user.Name)
		}
	}

	policies := c.policiesByName()
	access := make(map[string][]BucketAccess, len(c.Buckets))
	for _, bucket := range c.Buckets {
		access[bucket.Name] = nil
	}

	var skipped []string
	for _, name := range slices.Sorted(maps.Keys(usersByPolicy)) {
		bucket, err := policyBucket(name, policies[name].Statements)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("policy %q: %v", name, err))
			continue
		}
		if _, ok := access[bucket]; !ok {
			skipped = append(skipped, fmt.Sprintf("policy %q: bucket %q is not declared", name, bucket))
			continue
		}
		users := usersByPolicy[name]
		slices.Sort(users)
		access[bucket] = append(access[bucket], BucketAccess{Policy: name, Users: slices.Compact(users)})
	}

	var report BucketAccessReport
	for _, bucket := range c.Buckets {
		if grants := access[bucket.Name]; len(grants) > 0 {
			report.Buckets = append(report.Buckets, BucketAccessEntry{Name: bucket.Name, Access: grants})
		}
	}
	return report, skipped
}
