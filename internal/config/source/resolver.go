package source

import (
	"context"
	"fmt"
	"sync"
	"time"

	vaultapi "github.com/hashicorp/vault/api"
	"golang.org/x/sync/singleflight"
)

// VaultResolver resolves "vault://<path>:<key>" references to their secret
// values. Each KV path is fetched at most once per run: successful reads are
// cached and concurrent requests for the same path share one Vault call, so the
// resolver may be shared across goroutines.
type VaultResolver struct {
	client  *vaultapi.Client
	timeout time.Duration // per Vault read; 0 = DefaultTimeout

	group singleflight.Group
	mu    sync.Mutex
	cache map[string]map[string]any // normalized "mount/path" -> secret data
}

// NewVaultResolver builds a resolver with its own Vault client. Addr/Token
// override the env-derived defaults only when non-empty. timeout bounds each
// Vault read (0 = DefaultTimeout).
func NewVaultResolver(addr, token string, timeout time.Duration) (*VaultResolver, error) {
	client, err := newVaultClient(addr, token)
	if err != nil {
		return nil, err
	}
	return &VaultResolver{client: client, timeout: timeout, cache: make(map[string]map[string]any)}, nil
}

// Resolve fetches the value referenced by ref. The key is read from the KV v2
// secret at <path> and must be a string.
func (r *VaultResolver) Resolve(ctx context.Context, ref string) (string, error) {
	path, key, err := ParseVaultRef(ref)
	if err != nil {
		return "", err
	}

	data, err := r.secretData(ctx, path)
	if err != nil {
		return "", err
	}

	raw, found := data[key]
	if !found {
		return "", fmt.Errorf("vault ref %q: key %q not found at path %q", ref, key, path)
	}
	val, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("vault ref %q: key %q is not a string", ref, key)
	}
	return val, nil
}

// secretData returns the data map of the KV v2 secret at path, from cache when
// available. The cache key is the normalized mount/path, so "secret/data/x" and
// "secret/x" share one entry. Errors are not cached, so a later call may retry.
func (r *VaultResolver) secretData(ctx context.Context, path string) (map[string]any, error) {
	mount, secretPath := splitVaultPath(path)
	cacheKey := mount + "/" + secretPath

	r.mu.Lock()
	data, ok := r.cache[cacheKey]
	r.mu.Unlock()
	if ok {
		return data, nil
	}

	v, err, _ := r.group.Do(cacheKey, func() (any, error) {
		ctx, cancel := withTimeout(ctx, r.timeout)
		defer cancel()
		secret, err := r.client.KVv2(mount).Get(ctx, secretPath)
		if err != nil {
			return nil, fmt.Errorf("vault: get %q: %w", path, err)
		}
		if secret == nil || secret.Data == nil {
			return nil, fmt.Errorf("vault: path %q: no data", path)
		}
		r.mu.Lock()
		r.cache[cacheKey] = secret.Data
		r.mu.Unlock()
		return secret.Data, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}
