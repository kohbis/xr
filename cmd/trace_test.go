package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// These tests run the real xr binary, because tracing starts and ends around
// Execute and its os.Exit, which an in-process test cannot cross.

var (
	buildOnce sync.Once
	xrBinary  string
	buildErr  error
	buildDir  string
)

func xrBin(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "xr-trace-test")
		if buildErr != nil {
			return
		}
		xrBinary = filepath.Join(buildDir, "xr")
		if out, err := exec.Command("go", "build", "-o", xrBinary, "..").CombinedOutput(); err != nil {
			buildErr = errors.New(string(out))
		}
	})
	if buildErr != nil {
		t.Fatalf("build xr: %v", buildErr)
	}
	return xrBinary
}

// tracedWorkspace creates two local git repositories linked into a workspace and
// returns the path of its repos.yaml.
func tracedWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cfg := "workspace: ./repos\nrepositories:\n"
	for _, name := range []string{"api", "web"} {
		src := filepath.Join(dir, "src", name)
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		git := func(args ...string) {
			c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
			c.Dir = src
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		git("init", "-q", "-b", "main")
		git("commit", "-q", "--allow-empty", "-m", "init")
		if err := os.MkdirAll(filepath.Join(dir, "repos"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(src, filepath.Join(dir, "repos", name)); err != nil {
			t.Fatal(err)
		}
		cfg += "  - name: " + name + "\n    source: " + src + "\n    type: symlink\n    branch: main\n"
	}
	path := filepath.Join(dir, "repos.yaml")
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

type span struct {
	TraceID      string `json:"traceId"`
	SpanID       string `json:"spanId"`
	ParentSpanID string `json:"parentSpanId"`
	Name         string `json:"name"`
	Attributes   []struct {
		Key   string         `json:"key"`
		Value map[string]any `json:"value"`
	} `json:"attributes"`
	Status *struct {
		Code int `json:"code"`
	} `json:"status"`
}

func (s span) attr(k string) string {
	for _, a := range s.Attributes {
		if a.Key == k {
			for _, v := range a.Value {
				if str, ok := v.(string); ok {
					return str
				}
			}
		}
	}
	return ""
}

// receiver is an OTLP/HTTP endpoint that records the spans it is sent.
type receiver struct {
	*httptest.Server
	mu       sync.Mutex
	requests int
	spans    []span
	auth     []string // Authorization header of each request
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	r := &receiver{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		var payload struct {
			ResourceSpans []struct {
				ScopeSpans []struct {
					Spans []span `json:"spans"`
				} `json:"scopeSpans"`
			} `json:"resourceSpans"`
		}
		_ = json.Unmarshal(body, &payload)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.requests++
		r.auth = append(r.auth, req.Header.Get("Authorization"))
		for _, rs := range payload.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				r.spans = append(r.spans, ss.Spans...)
			}
		}
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) named(name string) []span {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []span
	for _, s := range r.spans {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

type result struct {
	stdout, stderr string
	code           int
}

// runXR runs xr with a clean OTEL environment plus env.
func runXR(t *testing.T, env []string, args ...string) result {
	t.Helper()
	c := exec.Command(xrBin(t), args...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "OTEL_") && !strings.HasPrefix(kv, "TRACE") && !strings.HasPrefix(kv, "XR_") {
			c.Env = append(c.Env, kv)
		}
	}
	c.Env = append(c.Env, env...)
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	err := c.Run()
	res := result{stdout: stdout.String(), stderr: stderr.String()}
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		res.code = ee.ExitCode()
	case err != nil:
		t.Fatalf("run xr: %v", err)
	}
	return res
}

const (
	callerTrace = "0af7651916cd43dd8448eb211c80319c"
	callerSpan  = "b7ad6b7169203331"
)

func TestTraceNestsUnderCallerAndReachesChildren(t *testing.T) {
	cfg := tracedWorkspace(t)
	rcv := newReceiver(t)
	res := runXR(t, []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT=" + rcv.URL,
		"TRACEPARENT=00-" + callerTrace + "-" + callerSpan + "-01",
		"TRACESTATE=stale=1", // the caller's tracestate is forwarded, never a stale one
	}, "--config", cfg, "exec", "-j", "2", "--", "sh", "-c", "echo child=$XR_REPO_NAME $TRACEPARENT state=$TRACESTATE")
	if res.code != 0 {
		t.Fatalf("exit %d\n%s%s", res.code, res.stdout, res.stderr)
	}

	roots := rcv.named("xr exec")
	if len(roots) != 1 {
		t.Fatalf("root spans = %d, want 1", len(roots))
	}
	root := roots[0]
	if root.TraceID != callerTrace || root.ParentSpanID != callerSpan {
		t.Errorf("root trace/parent = %s/%s, want the caller's %s/%s", root.TraceID, root.ParentSpanID, callerTrace, callerSpan)
	}
	if root.attr("xr.command") != "exec" {
		t.Errorf("xr.command = %q", root.attr("xr.command"))
	}

	childTP := regexp.MustCompile(`child=(\w+) 00-(\w{32})-(\w{16})-01 state=(\S*)`).FindAllStringSubmatch(res.stdout, -1)
	if len(childTP) != 2 {
		t.Fatalf("child TRACEPARENT lines = %v\nstdout:\n%s", childTP, res.stdout)
	}
	procs := rcv.named("sh")
	if len(procs) != 2 {
		t.Fatalf("process spans = %d, want 2", len(procs))
	}
	for _, name := range []string{"api", "web"} {
		repos := rcv.named("repo " + name)
		if len(repos) != 1 {
			t.Fatalf("repo %s spans = %d", name, len(repos))
		}
		repo := repos[0]
		if repo.ParentSpanID != root.SpanID || repo.TraceID != callerTrace {
			t.Errorf("repo %s parent = %s, want the root %s", name, repo.ParentSpanID, root.SpanID)
		}
		if repo.attr("xr.repo.name") != name || repo.attr("xr.repo.status") != "ok" {
			t.Errorf("repo %s attrs: name=%q status=%q", name, repo.attr("xr.repo.name"), repo.attr("xr.repo.status"))
		}
		// The command runs under its own process span, which sits under the repository span.
		var proc *span
		for i := range procs {
			if procs[i].ParentSpanID == repo.SpanID {
				proc = &procs[i]
			}
		}
		if proc == nil {
			t.Errorf("repo %s has no process span", name)
			continue
		}
		found := false
		for _, m := range childTP {
			if m[1] == name {
				found = true
				if m[2] != callerTrace || m[3] != proc.SpanID {
					t.Errorf("child of %s saw trace %s span %s, want its process span %s", name, m[2], m[3], proc.SpanID)
				}
				if m[4] != "stale=1" {
					t.Errorf("child of %s saw tracestate %q, want the caller's", name, m[4])
				}
			}
		}
		if !found {
			t.Errorf("no output from %s", name)
		}
	}
}

// Claude Code removes OTEL_* from the commands it runs; XR_OTEL_* still arrives.
func TestXRPrefixedVariablesEnableTracingAndClearStaleTracestate(t *testing.T) {
	cfg := tracedWorkspace(t)
	rcv := newReceiver(t)
	res := runXR(t, []string{
		"XR_OTEL_EXPORTER_OTLP_ENDPOINT=" + rcv.URL,
		"TRACEPARENT=00-" + callerTrace + "-" + callerSpan + "-01",
	}, "--config", cfg, "exec", "--", "sh", "-c", "echo state=[$TRACESTATE]")
	if res.code != 0 {
		t.Fatalf("exit %d\n%s%s", res.code, res.stdout, res.stderr)
	}
	if len(rcv.named("xr exec")) != 1 {
		t.Errorf("no root span exported; stderr: %s", res.stderr)
	}
	if !strings.Contains(res.stdout, "state=[]") {
		t.Errorf("TRACESTATE not cleared: %s", res.stdout)
	}
}

// A vendor's OTEL_* credentials must not travel to the endpoint set through
// XR_OTEL_*: once any XR_OTEL_* variable is set, plain OTEL_* is ignored.
func TestPlainOTelHeadersAreNotSentToXREndpoint(t *testing.T) {
	cfg := tracedWorkspace(t)
	rcv := newReceiver(t)
	res := runXR(t, []string{
		"OTEL_EXPORTER_OTLP_HEADERS=Authorization=VENDORKEY",
		"XR_OTEL_EXPORTER_OTLP_ENDPOINT=" + rcv.URL,
	}, "--config", cfg, "repo", "list")
	if res.code != 0 {
		t.Fatalf("exit %d\n%s%s", res.code, res.stdout, res.stderr)
	}
	if len(rcv.named("xr repo list")) != 1 {
		t.Fatalf("no root span exported; stderr: %s", res.stderr)
	}
	for _, a := range rcv.auth {
		if a != "" {
			t.Errorf("Authorization %q reached the XR endpoint", a)
		}
	}
}

func TestTraceGitProcessSpansUnderRepoSpans(t *testing.T) {
	cfg := tracedWorkspace(t)
	rcv := newReceiver(t)
	res := runXR(t, []string{"OTEL_EXPORTER_OTLP_ENDPOINT=" + rcv.URL}, "--config", cfg, "repo", "sync")
	if res.code != 0 {
		t.Fatalf("exit %d\n%s%s", res.code, res.stdout, res.stderr)
	}
	root := rcv.named("xr repo sync")
	if len(root) != 1 || root[0].ParentSpanID != "" {
		t.Fatalf("want one root span without a parent, got %+v", root)
	}
	repoIDs := map[string]bool{}
	for _, n := range []string{"repo api", "repo web"} {
		for _, s := range rcv.named(n) {
			repoIDs[s.SpanID] = true
		}
	}
	if len(repoIDs) != 2 {
		t.Fatalf("repository spans = %d, want 2", len(repoIDs))
	}
	gits := 0
	for _, s := range rcv.spans {
		if strings.HasPrefix(s.Name, "git") {
			gits++
			if !repoIDs[s.ParentSpanID] {
				t.Errorf("%q is not under a repository span", s.Name)
			}
		}
	}
	if gits == 0 {
		t.Error("no git process spans")
	}
}

func TestNoEndpointMakesNoRequestAndSameStdout(t *testing.T) {
	cfg := tracedWorkspace(t)
	rcv := newReceiver(t)
	args := []string{"--config", cfg, "exec", "--", "sh", "-c", "echo hi"}

	off := runXR(t, nil, args...)
	on := runXR(t, []string{"OTEL_EXPORTER_OTLP_ENDPOINT=" + rcv.URL}, args...)
	if off.stdout != on.stdout || off.code != 0 || on.code != 0 {
		t.Errorf("stdout differs with tracing on\noff: %q\non:  %q", off.stdout, on.stdout)
	}
	if rcv.requests != 1 {
		t.Errorf("requests with endpoint = %d, want 1", rcv.requests)
	}

	// Without an endpoint nothing is exported, and a caller's TRACEPARENT
	// reaches children unchanged.
	before := rcv.requests
	tp := "00-" + callerTrace + "-" + callerSpan + "-01"
	res := runXR(t, []string{"TRACEPARENT=" + tp}, "--config", cfg, "exec", "--", "sh", "-c", "echo $TRACEPARENT")
	if strings.Count(res.stdout, tp) != 2 || rcv.requests != before || res.stderr != "" {
		t.Errorf("tracing off changed behavior: requests %d->%d stderr %q\n%s", before, rcv.requests, res.stderr, res.stdout)
	}
}

func TestJSONStdoutStaysCleanWithTracing(t *testing.T) {
	cfg := tracedWorkspace(t)
	rcv := newReceiver(t)
	res := runXR(t, []string{"OTEL_EXPORTER_OTLP_ENDPOINT=" + rcv.URL}, "--config", cfg, "exec", "--json", "--", "sh", "-c", "echo hi")
	var v map[string]any
	if err := json.Unmarshal([]byte(res.stdout), &v); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, res.stdout)
	}
	if rcv.requests != 1 {
		t.Errorf("requests = %d, want 1", rcv.requests)
	}
}

func TestUnreachableEndpointKeepsExitStatus(t *testing.T) {
	cfg := tracedWorkspace(t)
	dead := newReceiver(t)
	endpoint := dead.URL
	dead.Close()
	env := []string{"OTEL_EXPORTER_OTLP_ENDPOINT=" + endpoint}

	for _, tt := range []struct {
		name   string
		script string
		code   int
	}{{"success", "true", 0}, {"failure", "exit 3", 1}} {
		t.Run(tt.name, func(t *testing.T) {
			args := []string{"--config", cfg, "exec", "--json", "--", "sh", "-c", tt.script}
			res := runXR(t, env, args...)
			if res.code != tt.code {
				t.Errorf("exit = %d, want %d", res.code, tt.code)
			}
			if !strings.Contains(res.stderr, "xr: exporting traces:") {
				t.Errorf("stderr lacks the export warning: %q", res.stderr)
			}
			var v map[string]any
			if err := json.Unmarshal([]byte(res.stdout), &v); err != nil {
				t.Errorf("stdout is not JSON: %v\n%s", err, res.stdout)
			}
		})
	}
}

func TestUnsampledCallerAndCompletionDoNotExport(t *testing.T) {
	cfg := tracedWorkspace(t)
	rcv := newReceiver(t)
	endpoint := "OTEL_EXPORTER_OTLP_ENDPOINT=" + rcv.URL

	runXR(t, []string{endpoint, "TRACEPARENT=00-" + callerTrace + "-" + callerSpan + "-00"},
		"--config", cfg, "exec", "--", "sh", "-c", "true")
	runXR(t, []string{endpoint}, "__complete", "exec", "")
	if rcv.requests != 0 {
		t.Errorf("requests = %d, want none", rcv.requests)
	}
}
