package git

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kohbis/xr/internal/telemetry"
)

// A probe that answers by exit status must not mark its span as failed, while
// a real failure still does, and both record the exit code.
func TestProbeExitCodeIsNotATraceError(t *testing.T) {
	repo := setupTrackedRepo(t)
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	t.Cleanup(srv.Close)

	ctx, tr := telemetry.Setup(context.Background(), telemetry.Config{Endpoint: srv.URL})
	if ok, err := RefExists(ctx, repo, "refs/heads/no-such-branch"); err != nil || ok {
		t.Fatalf("RefExists = %v, %v", ok, err)
	}
	if err := Run(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/no-such-branch"); err == nil {
		t.Fatal("want exit 1")
	}
	if err := tr.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Two "git rev-parse" spans: the probe has no status, the plain Run has one.
	if n := strings.Count(body, `"name":"git rev-parse"`); n != 2 {
		t.Fatalf("spans = %d in %s", n, body)
	}
	if n := strings.Count(body, `"status"`); n != 1 {
		t.Errorf("error statuses = %d, want 1 (only the unexpected exit): %s", n, body)
	}
	if n := strings.Count(body, `"key":"process.exit.code","value":{"intValue":"1"}`); n != 2 {
		t.Errorf("exit code 1 recorded %d times, want 2: %s", n, body)
	}
}

// A repository without origin is a finding for the caller, not a failed process.
func TestRemoteURLMissingOriginIsNotATraceError(t *testing.T) {
	repo := t.TempDir()
	if err := Run(context.Background(), repo, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	t.Cleanup(srv.Close)

	ctx, tr := telemetry.Setup(context.Background(), telemetry.Config{Endpoint: srv.URL})
	if _, err := RemoteURL(ctx, repo); err == nil {
		t.Fatal("want an error for a missing origin")
	}
	if err := tr.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `"name":"git remote"`) || strings.Contains(body, `"status"`) {
		t.Errorf("want a git remote span without error status: %s", body)
	}
}
