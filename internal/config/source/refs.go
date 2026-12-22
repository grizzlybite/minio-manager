package source

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Secret reference prefixes. A secret field (user password, minio access/secret
// key) holds either a plain value or one of these references:
//
//	env://MINIO_ALICE_PASSWORD           - value of an environment variable
//	vault://secret/my_service/s3:secret_key - key of a Vault KV v2 secret
const (
	EnvRefPrefix   = "env://"
	VaultRefPrefix = "vault://"
)

// envNameRe matches a portable environment variable name.
var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// IsEnvRef reports whether s is an env:// reference.
func IsEnvRef(s string) bool { return strings.HasPrefix(s, EnvRefPrefix) }

// IsVaultRef reports whether s is a vault:// reference.
func IsVaultRef(s string) bool { return strings.HasPrefix(s, VaultRefPrefix) }

// ParseEnvRef extracts the variable name from "env://<NAME>".
func ParseEnvRef(ref string) (string, error) {
	name, ok := strings.CutPrefix(ref, EnvRefPrefix)
	if !ok {
		return "", fmt.Errorf("env ref %q: missing %q prefix", ref, EnvRefPrefix)
	}
	if !envNameRe.MatchString(name) {
		return "", fmt.Errorf("env ref %q: invalid variable name %q (expected [A-Za-z_][A-Za-z0-9_]*)", ref, name)
	}
	return name, nil
}

// ParseVaultRef splits "vault://<path>:<key>" into the KV path and the key
// inside the secret's JSON data. The last ':' is the separator.
func ParseVaultRef(ref string) (path, key string, err error) {
	body, ok := strings.CutPrefix(ref, VaultRefPrefix)
	if !ok {
		return "", "", fmt.Errorf("vault ref %q: missing %q prefix", ref, VaultRefPrefix)
	}
	i := strings.LastIndex(body, ":")
	if i < 0 {
		if strings.Contains(body, "#") {
			return "", "", fmt.Errorf("vault ref %q: '#' separator is not supported, use vault://<path>:<key>", ref)
		}
		return "", "", fmt.Errorf("vault ref %q: missing ':key' (expected vault://<path>:<key>)", ref)
	}
	path, key = strings.Trim(body[:i], "/"), body[i+1:]
	if path == "" {
		return "", "", fmt.Errorf("vault ref %q: empty path", ref)
	}
	if key == "" {
		return "", "", fmt.Errorf("vault ref %q: empty key", ref)
	}
	return path, key, nil
}

// CheckRef validates the syntax of a secret reference without resolving it.
// Plain values (no known prefix) are always valid.
func CheckRef(s string) error {
	switch {
	case IsEnvRef(s):
		_, err := ParseEnvRef(s)
		return err
	case IsVaultRef(s):
		_, _, err := ParseVaultRef(s)
		return err
	}
	return nil
}

// ResolveEnv returns the value of the variable referenced by "env://<NAME>".
// An unset or empty variable is an error: a blank secret is never intended.
func ResolveEnv(ref string) (string, error) {
	name, err := ParseEnvRef(ref)
	if err != nil {
		return "", err
	}
	val, ok := os.LookupEnv(name)
	if !ok {
		return "", fmt.Errorf("env ref %q: variable %s is not set", ref, name)
	}
	if val == "" {
		return "", fmt.Errorf("env ref %q: variable %s is empty", ref, name)
	}
	return val, nil
}
