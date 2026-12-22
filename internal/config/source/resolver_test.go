package source_test

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grizzlybite/minio-manager/internal/config/source"
)

// newFakeVault serves a single KV v2 secret at secret/my_service/s3 and counts
// the read requests it receives.
func newFakeVault(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/secret/data/my_service/s3", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-Vault-Token") != "test-token" {
			http.Error(w, `{"errors":["permission denied"]}`, http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"data":{"access_key":"AK","secret_key":"SK","port":9000},` +
			`"metadata":{"version":1,"created_time":"2026-01-01T00:00:00Z","deletion_time":"","destroyed":false}}}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestVaultResolver(t *testing.T) {
	t.Parallel()
	srv, hits := newFakeVault(t)

	r, err := source.NewVaultResolver(srv.URL, "test-token", 0)
	if err != nil {
		t.Fatalf("NewVaultResolver: %v", err)
	}
	ctx := t.Context()

	tests := []struct {
		ref     string
		want    string
		wantErr bool
	}{
		{ref: "vault://secret/my_service/s3:secret_key", want: "SK"},
		{ref: "vault://secret/data/my_service/s3:access_key", want: "AK"},
		{ref: "vault://secret/my_service/s3:missing", wantErr: true},
		{ref: "vault://secret/my_service/s3:port", wantErr: true}, // not a string
		{ref: "vault://secret/other:key", wantErr: true},          // 404
	}
	for _, tt := range tests {
		got, err := r.Resolve(ctx, tt.ref)
		if tt.wantErr {
			if err == nil {
				t.Errorf("Resolve(%q): expected error, got %q", tt.ref, got)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("Resolve(%q) = (%q, %v), want %q", tt.ref, got, err, tt.want)
		}
	}

	// Both spellings of secret/my_service/s3 share one cached read.
	if n := hits.Load(); n != 1 {
		t.Errorf("vault reads of secret/my_service/s3: got %d, want 1", n)
	}
}

func TestVaultResolverConcurrent(t *testing.T) {
	t.Parallel()
	srv, hits := newFakeVault(t)

	r, err := source.NewVaultResolver(srv.URL, "test-token", 0)
	if err != nil {
		t.Fatalf("NewVaultResolver: %v", err)
	}

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if got, err := r.Resolve(t.Context(), "vault://secret/my_service/s3:secret_key"); err != nil || got != "SK" {
				t.Errorf("Resolve = (%q, %v), want \"SK\"", got, err)
			}
		})
	}
	wg.Wait()

	if n := hits.Load(); n != 1 {
		t.Errorf("vault reads: got %d, want 1 (shared + cached)", n)
	}
}

func TestVaultResolverBadToken(t *testing.T) {
	t.Parallel()
	srv, _ := newFakeVault(t)

	r, err := source.NewVaultResolver(srv.URL, "wrong", 0)
	if err != nil {
		t.Fatalf("NewVaultResolver: %v", err)
	}
	if _, err := r.Resolve(t.Context(), "vault://secret/my_service/s3:secret_key"); err == nil {
		t.Error("expected permission error")
	}
}

func TestVaultResolverTimeout(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select { // hang until the client gives up or the test ends
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	r, err := source.NewVaultResolver(srv.URL, "test-token", 50*time.Millisecond)
	if err != nil {
		t.Fatalf("NewVaultResolver: %v", err)
	}
	start := time.Now()
	_, err = r.Resolve(t.Context(), "vault://secret/slow:key")
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Resolve took %v, timeout not applied", d)
	}
}

func TestConsulSourceTimeout(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	src := &source.ConsulSource{Addr: srv.URL, Key: "minio/config", Timeout: 50 * time.Millisecond}
	start := time.Now()
	if _, _, err := src.Load(t.Context()); err == nil {
		t.Fatal("expected a timeout error")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Load took %v, timeout not applied", d)
	}
}

func TestConsulSourceLoad(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/kv/minio/config" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Consul-Token") != "acl" {
			http.Error(w, "ACL not found", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// Value is base64("minio: {}\n").
		_, _ = w.Write([]byte(`[{"Key":"minio/config","Value":"bWluaW86IHt9Cg==","Flags":0}]`))
	}))
	t.Cleanup(srv.Close)

	data, name, err := (&source.ConsulSource{Addr: srv.URL, Key: "minio/config", Token: "acl"}).Load(t.Context())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if string(data) != "minio: {}\n" || name != "consul://minio/config" {
		t.Errorf("Load = (%q, %q)", data, name)
	}
	if _, _, err := (&source.ConsulSource{Addr: srv.URL, Key: "minio/config", Token: "bad"}).Load(t.Context()); err == nil {
		t.Error("expected an ACL error with a wrong token")
	}
	if _, _, err := (&source.ConsulSource{Addr: srv.URL, Key: "missing", Token: "acl"}).Load(t.Context()); err == nil {
		t.Error("expected a not-found error")
	}
}
