package config

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"regexp"
	"strings"
	"unicode"

	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
	"github.com/grizzlybite/minio-manager/internal/state"
)

// bucketNameRe enforces S3/MinIO bucket naming: 3-63 chars, lowercase letters,
// digits, dots and hyphens, starting and ending with an alphanumeric character.
var ipv4Name = regexp.MustCompile(`^[0-9]+(\.[0-9]+){3}$`)
var bucketNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.\-]{1,61}[a-z0-9]$`)

// validEffects are the only accepted IAM statement effects.
var validEffects = map[string]bool{"Allow": true, "Deny": true}

// Validate performs semantic validation of the configuration without contacting
// MinIO. All discovered problems are reported together as a joined error; each
// individual problem is an *errors.ConfigError carrying the source file, line
// and field path. It returns nil when the configuration is valid.
//
// The file argument is the source name returned by the Source (used only for
// diagnostics).
func Validate(cfg *Config, file string) error {
	var errs []error
	errs = append(errs, validatePolicies(cfg, file)...)
	errs = append(errs, validateBuckets(cfg, file)...)
	errs = append(errs, validateUsers(cfg, file)...)
	errs = append(errs, validateBucketAccess(cfg, file)...)
	errs = append(errs, validateSecretRefs(cfg, file)...)
	errs = append(errs, validateState(cfg, file)...)
	errs = append(errs, validateManagement(cfg, file)...)
	for _, err := range errs {
		if diagnostic, ok := errors.AsType[*apperrors.ConfigError](err); ok {
			diagnostic.Line = cmp.Or(cfg.lines[diagnostic.Field], diagnostic.Line)
		}
	}
	return errors.Join(errs...)
}

// stateNameRe limits state names to safe object-name characters.
var stateNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// validateState checks the state block and that no declared bucket collides
// with the state bucket, which minio-manager reserves for itself.
func validateState(cfg *Config, file string) []error {
	var errs []error
	st := cfg.State
	if st.Name != "" && !stateNameRe.MatchString(st.Name) {
		errs = append(errs, cfgErr(file, st.LineNumber, "state.name",
			fmt.Sprintf("invalid state name %q: 1-64 chars of letters, digits, '.', '_' or '-'", st.Name)))
	}
	if st.Path != "" {
		if st.Name != "" {
			errs = append(errs, cfgErr(file, st.LineNumber, "state.path", "choose either state.path or state.name"))
		}
		if !fs.ValidPath(st.Path) || st.Path == "." || len(st.Path) > 1024 ||
			strings.Contains(st.Path, "\\") || strings.ContainsFunc(st.Path, unicode.IsControl) {
			errs = append(errs, cfgErr(file, st.LineNumber, "state.path",
				"use a relative object key of up to 1024 bytes, for example teams/backend/state.json"))
		}
	}
	if st.Bucket != "" && !bucketNameRe.MatchString(st.Bucket) {
		errs = append(errs, cfgErr(file, st.LineNumber, "state.bucket",
			fmt.Sprintf("invalid state bucket name %q", st.Bucket)))
	}
	stateBucket := cmp.Or(st.Bucket, defaultStateBucket)
	for i, b := range cfg.Buckets {
		if b.Name == stateBucket {
			errs = append(errs, cfgErr(file, b.LineNumber, fmt.Sprintf("buckets[%d].name", i),
				fmt.Sprintf("bucket %q is reserved for the minio-manager state (see state.bucket)", b.Name)))
		}
	}
	return errs
}

// defaultStateBucket mirrors minio.DefaultStateBucket; config must not import
// the MinIO client package.
const defaultStateBucket = "minio-manager-state"

// validateSecretRefs checks the syntax of env:// and vault:// references in all
// secret fields. It does not resolve them, so it needs neither Vault nor the
// referenced environment variables.
func validateSecretRefs(cfg *Config, file string) []error {
	var errs []error
	for _, sf := range append(tokenFields(cfg), secretFields(cfg)...) {
		if err := sf.check(); err != nil {
			errs = append(errs, cfgErr(file, sf.line, sf.field, err.Error()))
		}
	}
	return errs
}

func validateBuckets(cfg *Config, file string) []error {
	var errs []error
	seen := make(map[string]bool, len(cfg.Buckets))

	for i, b := range cfg.Buckets {
		field := fmt.Sprintf("buckets[%d]", i)
		switch {
		case b.Name == "":
			errs = append(errs, cfgErr(file, b.LineNumber, field+".name", "bucket name is required"))
		case !bucketNameRe.MatchString(b.Name) || strings.Contains(b.Name, "..") || ipv4Name.MatchString(b.Name):
			errs = append(errs, cfgErr(file, b.LineNumber, field+".name",
				fmt.Sprintf("invalid bucket name %q: must be 3-63 chars, lowercase alphanumeric, '.' or '-'", b.Name)))
		case seen[b.Name]:
			errs = append(errs, cfgErr(file, b.LineNumber, field+".name",
				fmt.Sprintf("duplicate bucket name %q", b.Name)))
		default:
			seen[b.Name] = true
		}

		errs = append(errs, validateTags(b, file, field+".tags")...)
		if b.ObjectLocking && !b.Versioning && cfg.lines[field+".versioning"] != 0 {
			errs = append(errs, cfgErr(file, b.LineNumber, field+".versioning", "object_locking requires versioning"))
		}
		if b.QuotaGB < 0 {
			errs = append(errs, cfgErr(file, b.LineNumber, field+".quota_gb", "quota_gb must be >= 0"))
		} else if b.QuotaGB > math.MaxUint64/state.BytesPerGB {
			errs = append(errs, cfgErr(file, b.LineNumber, field+".quota_gb", "quota_gb is too large to represent in bytes"))
		}
		if b.LifecycleDays < 0 {
			errs = append(errs, cfgErr(file, b.LineNumber, field+".lifecycle_days", "lifecycle_days must be >= 0"))
		}
	}
	return errs
}

func validateUsers(cfg *Config, file string) []error {
	var errs []error
	defined := definedPolicyNames(cfg)
	seen := make(map[string]bool, len(cfg.Users))

	for i, u := range cfg.Users {
		field := fmt.Sprintf("users[%d]", i)
		switch {
		case u.Name == "":
			errs = append(errs, cfgErr(file, u.LineNumber, field+".name", "user name is required"))
		case len(u.Name) < 3 || invalidName(u.Name):
			errs = append(errs, cfgErr(file, u.LineNumber, field+".name", "invalid user name, expected at least 3 bytes without surrounding spaces, control characters, commas or slashes"))
		case seen[u.Name]:
			errs = append(errs, cfgErr(file, u.LineNumber, field+".name",
				fmt.Sprintf("duplicate user name %q", u.Name)))
		default:
			seen[u.Name] = true
		}

		if u.Password == "" {
			errs = append(errs, cfgErr(file, u.LineNumber, field+".password", "password is required (plain value, env://VAR or vault://path:key)"))
		}

		for j, p := range u.Policies {
			if p == "" {
				errs = append(errs, cfgErr(file, u.LineNumber, fmt.Sprintf("%s.policies[%d]", field, j), "policy name is empty"))
				continue
			}
			// References to MinIO built-in policies are valid without a declaration.
			if !defined[p] && !state.IsBuiltinPolicy(p) {
				errs = append(errs, cfgErr(file, u.LineNumber, fmt.Sprintf("%s.policies[%d]", field, j),
					fmt.Sprintf("references undefined policy %q", p)))
			}
		}
	}
	return errs
}

func validatePolicies(cfg *Config, file string) []error {
	var errs []error
	seen := make(map[string]bool, len(cfg.Policies))

	for i, p := range cfg.Policies {
		field := fmt.Sprintf("policies[%d]", i)
		switch {
		case p.Name == "":
			errs = append(errs, cfgErr(file, p.LineNumber, field+".name", "policy name is required"))
		case state.IsBuiltinPolicy(p.Name):
			errs = append(errs, cfgErr(file, p.LineNumber, field+".name", "built-in policy cannot be redefined, reference it in users[].policies"))
		case invalidName(p.Name):
			errs = append(errs, cfgErr(file, p.LineNumber, field+".name", "invalid policy name, remove surrounding spaces, control characters, commas or slashes"))
		case seen[p.Name]:
			errs = append(errs, cfgErr(file, p.LineNumber, field+".name",
				fmt.Sprintf("duplicate policy name %q", p.Name)))
		default:
			seen[p.Name] = true
		}

		if len(p.Statements) == 0 {
			errs = append(errs, cfgErr(file, p.LineNumber, field+".statements", "policy must have at least one statement"))
		}
		for j, st := range p.Statements {
			sf := fmt.Sprintf("%s.statements[%d]", field, j)
			errs = append(errs, validateIAM(st, file, sf, p.LineNumber)...)
			if !validEffects[st.Effect] {
				errs = append(errs, cfgErr(file, p.LineNumber, sf+".effect",
					fmt.Sprintf("effect must be \"Allow\" or \"Deny\", got %q", st.Effect)))
			}
			if len(st.Actions) == 0 {
				errs = append(errs, cfgErr(file, p.LineNumber, sf+".actions", "at least one action is required"))
			}
			if len(st.Resources) == 0 {
				errs = append(errs, cfgErr(file, p.LineNumber, sf+".resources", "at least one resource is required"))
			}
		}
	}
	return errs
}

// definedPolicyNames returns the set of policy names declared in the config.
func definedPolicyNames(cfg *Config) map[string]bool {
	names := make(map[string]bool, len(cfg.Policies))
	for _, p := range cfg.Policies {
		if p.Name != "" {
			names[p.Name] = true
		}
	}
	return names
}

// cfgErr builds a *errors.ConfigError. Message is trimmed for consistency.
func cfgErr(file string, line int, field, msg string) error {
	return &apperrors.ConfigError{
		File:    file,
		Line:    line,
		Field:   field,
		Message: strings.TrimSpace(msg),
	}
}
