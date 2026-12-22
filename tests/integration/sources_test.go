//go:build integration

package integration_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/grizzlybite/minio-manager/internal/config"
	"github.com/grizzlybite/minio-manager/internal/config/source"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func sourceServer(t *testing.T, req testcontainers.ContainerRequest) string {
	t.Helper()
	ctx := t.Context()
	server, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{ContainerRequest: req, Started: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Terminate(context.WithoutCancel(ctx)) })
	host, err := server.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	port, err := server.MappedPort(ctx, req.ExposedPorts[0])
	if err != nil {
		t.Fatal(err)
	}
	return "http://" + host + ":" + port.Port()
}

func TestConsulConfigWithVaultSecret(t *testing.T) {
	consul := sourceServer(t, testcontainers.ContainerRequest{
		Image:        "hashicorp/consul@sha256:4e75df3d9d5f8f4d3222322907c9a8e323bc313fc7b248943f93b8f9c64565a7",
		ExposedPorts: []string{"8500/tcp"}, Cmd: []string{"agent", "-dev", "-client=0.0.0.0"},
		WaitingFor: wait.ForHTTP("/v1/agent/self").WithPort("8500/tcp"),
	})
	vault := sourceServer(t, testcontainers.ContainerRequest{
		Image:        "hashicorp/vault@sha256:3fd53308acccd9e4e83fde3e6c6cf5b15e0f7fac1ff7510780b8b23f5e4c3de7",
		ExposedPorts: []string{"8200/tcp"}, Cmd: []string{"server", "-dev"},
		Env:        map[string]string{"VAULT_DEV_ROOT_TOKEN_ID": "fixture", "VAULT_DEV_LISTEN_ADDRESS": "0.0.0.0:8200", "SKIP_SETCAP": "1"},
		WaitingFor: wait.ForLog("Development mode should NOT be used in production"),
	})
	for url, body := range map[string]string{
		vault + "/v1/secret/data/mm": `{"data":{"password":"integration-secret"}}`,
		consul + "/v1/kv/config/mm":  fmt.Sprintf("vault: {addr: %q, token: fixture}\nusers: [{name: backend, password: 'vault://secret/mm:password'}]", vault),
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(url, vault+"/") {
			req.Header.Set("X-Vault-Token", "fixture")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatal(url, resp.Status)
		}
	}
	cfg, err := config.NewLoader(&source.ConsulSource{Addr: consul, Key: "config/mm"}).Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Users) != 1 || !cfg.Users[0].Enabled || cfg.Users[0].Password != "integration-secret" {
		t.Fatal("unexpected configuration")
	}
}
