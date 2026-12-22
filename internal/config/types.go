// Package config defines the configuration data model for minio-manager and
// (in later steps) loads, resolves and validates it.
//
// The YAML config is the single source of truth: it declares the desired set of
// buckets, users and IAM policies that the reconciler applies to MinIO.
package config

// Config is the root structure of the configuration document.
type Config struct {
	Management ManagementConfig `yaml:"management,omitempty"`
	Minio      MinioConfig      `yaml:"minio"`
	Vault      VaultConfig      `yaml:"vault,omitempty"`
	Consul     ConsulConfig     `yaml:"consul,omitempty"`
	State      StateConfig      `yaml:"state,omitempty"`
	Buckets    []Bucket         `yaml:"buckets"`
	Users      []User           `yaml:"users"`
	Policies   []Policy         `yaml:"policies"`

	lines map[string]int // YAML field positions, populated by Loader.Parse
}

// ManagementConfig controls updates to resources that already exist.
type ManagementConfig struct {
	ExistingResources string `yaml:"existing_resources,omitempty"`
	AllowedPrefixes   struct {
		Buckets  []string `yaml:"buckets,omitempty"`
		Users    []string `yaml:"users,omitempty"`
		Policies []string `yaml:"policies,omitempty"`
	} `yaml:"allowed_prefixes,omitempty"`
}

// MinioConfig holds connection settings for the MinIO server. Any field may be
// overridden by a CLI flag or environment variable (flags > this file > ENV).
// AccessKey and SecretKey accept plain values or env:// / vault:// references.
type MinioConfig struct {
	Endpoint   string `yaml:"endpoint"`
	AccessKey  string `yaml:"access_key"`
	SecretKey  string `yaml:"secret_key"`
	TLS        bool   `yaml:"tls"`
	LineNumber int    `yaml:"-"` // source line of the minio block, filled by the loader
}

// VaultConfig holds the Vault connection used to resolve vault:// references.
// Priority per field: CLI flag > this file > ENV (VAULT_ADDR / VAULT_TOKEN).
// Token accepts a plain value or an env:// reference.
type VaultConfig struct {
	Addr       string `yaml:"addr,omitempty"`
	Token      string `yaml:"token,omitempty"`
	LineNumber int    `yaml:"-"` // source line of the vault block, filled by the loader
}

// ConsulConfig holds Consul connection settings: CLI flags override them, and
// CONSUL_HTTP_ADDR / CONSUL_HTTP_TOKEN, CONSUL_TOKEN are the intended fallback.
// Token accepts a plain value or an env:// reference.
//
// The section is validated but not used yet: loading the config itself from
// Consul (--consul-key) needs the token before any config exists, so that path
// takes it from --consul-token or ENV. It is reserved for features that read
// additional data from Consul.
type ConsulConfig struct {
	Addr       string `yaml:"addr,omitempty"`
	Token      string `yaml:"token,omitempty"`
	LineNumber int    `yaml:"-"` // source line of the consul block, filled by the loader
}

// StateConfig selects where minio-manager records the resources it created,
// which are the only ones --prune may delete. Configs that manage the same
// cluster must use different names, or one would prune the other's resources.
type StateConfig struct {
	Enabled    *bool  `yaml:"enabled,omitempty"` // defaults to true
	Name       string `yaml:"name,omitempty"`    // state object <name>.json; default "default"
	Path       string `yaml:"path,omitempty"`    // exact object key within Bucket, including any prefix
	Bucket     string `yaml:"bucket,omitempty"`  // default "minio-manager-state"
	LineNumber int    `yaml:"-"`                 // source line of the state block, filled by the loader
}

// Disabled reports whether state tracking was explicitly turned off.
func (s StateConfig) Disabled() bool {
	return s.Enabled != nil && !*s.Enabled
}

// Bucket is the desired specification of a single S3 bucket.
type Bucket struct {
	Name          string            `yaml:"name"`
	Description   string            `yaml:"description,omitempty"` // optional, documentation only
	Region        string            `yaml:"region"`
	Versioning    bool              `yaml:"versioning"`
	ObjectLocking bool              `yaml:"object_locking"`
	QuotaGB       int64             `yaml:"quota_gb"`       // 0 = no quota
	LifecycleDays int               `yaml:"lifecycle_days"` // 0 = no lifecycle rule
	Tags          map[string]string `yaml:"tags"`
	Access        []BucketAccess    `yaml:"access,omitempty"`
	LineNumber    int               `yaml:"-"` // source line, filled by the loader
}

// BucketAccess assigns a declared policy for this bucket to declared users.
type BucketAccess struct {
	Policy     string   `yaml:"policy"`
	Users      []string `yaml:"users,flow"`
	LineNumber int      `yaml:"-"`
}

// User is the desired specification of a MinIO user.
type User struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description,omitempty"` // optional, documentation only
	Password    string   `yaml:"password"`              // plain value, env://VAR or vault://path:key
	Policies    []string `yaml:"policies"`
	Enabled     bool     `yaml:"enabled"`
	LineNumber  int      `yaml:"-"` // source line, filled by the loader
}

// Policy is the desired specification of a named IAM (canned) policy.
type Policy struct {
	Name        string      `yaml:"name"`
	Description string      `yaml:"description,omitempty"` // optional, documentation only
	Statements  []Statement `yaml:"statements"`
	LineNumber  int         `yaml:"-"` // source line, filled by the loader
}

// Statement is a single IAM policy statement.
type Statement struct {
	Effect    string   `yaml:"effect"`
	Actions   []string `yaml:"actions"`
	Resources []string `yaml:"resources"`
}
