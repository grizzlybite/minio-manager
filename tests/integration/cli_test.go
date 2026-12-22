//go:build integration && !windows

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/grizzlybite/minio-manager/internal/cli"
)

func TestCLIApply(t *testing.T) {
	endpoint, cleanup := startMinIO(t)
	defer cleanup()
	upstream, err := url.Parse("http://" + endpoint)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	var unrelated, failSave atomic.Bool
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/other-data") {
			unrelated.Store(true)
		}
		if r.Method == "PUT" && r.URL.Path == "/minio-manager-state/default.json" && failSave.Load() {
			http.Error(w, "state write failed", http.StatusForbidden)
			return
		}
		if r.Method == "PUT" && strings.TrimSuffix(r.URL.Path, "/") == "/signal-test" {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-time.After(10 * time.Second):
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	defer server.Close()
	dir := t.TempDir()
	bin := filepath.Join(dir, "manager")
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	if data, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "../../cmd/minio-manager").CombinedOutput(); err != nil {
		t.Fatalf("build: %s %v", data, err)
	}
	file := filepath.Join(dir, "config.yaml")
	configure := func(yaml string) {
		t.Helper()
		data := fmt.Sprintf("minio: {endpoint: %q, access_key: %s, secret_key: env://MM_TEST_SECRET}\n%s", server.URL, rootUser, yaml)
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MM_TEST_SECRET", rootPass)
	run := func(code int, plan bool, expected string, args ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, bin, append(args, "--config", file)...)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code || strings.Contains(stdout.String(), "Plan:") != plan || !strings.Contains(stderr.String(), expected) || strings.Contains(stdout.String()+stderr.String(), rootPass) {
			t.Fatalf("unexpected result %v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
		for line := range strings.SplitSeq(strings.TrimSpace(stderr.String()), "\n") {
			if line != "" && !json.Valid([]byte(line)) {
				t.Fatal("invalid log", line)
			}
		}
	}
	configure("buckets: [{name: other-data}]")
	run(0, false, "1 created", "apply")
	unrelated.Store(false)
	configure("buckets: [{name: app-data, quota_gb: 1}]")
	run(0, false, "online checks passed", "validate", "--online")
	run(0, true, "", "plan")
	run(0, true, "", "apply", "--dry-run")
	run(0, true, "1 created", "apply", "--show-plan")
	run(0, false, "no changes", "apply")
	configure("buckets: [{name: app-data, quota_gb: 0}]")
	run(0, false, `"level":"WARN"`, "apply")
	if unrelated.Load() {
		t.Fatal("read unrelated bucket attributes")
	}
	failSave.Store(true)
	configure("buckets: [{name: save-failure}]")
	run(1, false, "save state", "apply")
	failSave.Store(false)
	configure("buckets: [{name: signal-test}]")
	cmd := exec.CommandContext(ctx, bin, "apply", "--config", file)
	var output bytes.Buffer
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		close(release)
	case <-ctx.Done():
		_ = cmd.Wait()
		t.Fatal("mutation never started", output.String())
	}
	if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != cli.ExitInterrupted {
		t.Fatalf("signal exit %v %s", err, output.String())
	}
	configure("buckets: [{name: signal-test, quota_gb: 1}]")
	run(0, false, "1 updated", "apply")
	configure("buckets: []")
	run(0, true, "", "plan", "--prune")
	run(1, false, "--allow-empty-config", "apply", "--prune")
	run(0, false, "3 deleted", "apply", "--prune", "--allow-empty-config")
}
