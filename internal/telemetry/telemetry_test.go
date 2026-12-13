package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type decodedSpan struct {
	TraceID      string `json:"traceId"`
	SpanID       string `json:"spanId"`
	ParentSpanID string `json:"parentSpanId"`
	Name         string `json:"name"`
	Kind         int    `json:"kind"`
	Start        string `json:"startTimeUnixNano"`
	End          string `json:"endTimeUnixNano"`
	Attributes   []struct {
		Key   string         `json:"key"`
		Value map[string]any `json:"value"`
	} `json:"attributes"`
	Status *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"status"`
}

func (s decodedSpan) attr(k string) (any, bool) {
	for _, a := range s.Attributes {
		if a.Key == k {
			for _, v := range a.Value {
				return v, true
			}
		}
	}
	return nil, false
}

type capture struct {
	header http.Header
	spans  []decodedSpan
	scope  map[string]string
	res    map[string]any
	calls  int32
}

func newServer(t *testing.T, status int, c *capture) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&c.calls, 1)
		c.header = r.Header.Clone()
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ResourceSpans []struct {
				Resource struct {
					Attributes []struct {
						Key   string         `json:"key"`
						Value map[string]any `json:"value"`
					} `json:"attributes"`
				} `json:"resource"`
				ScopeSpans []struct {
					Scope map[string]string `json:"scope"`
					Spans []decodedSpan     `json:"spans"`
				} `json:"scopeSpans"`
			} `json:"resourceSpans"`
		}
		if err := json.Unmarshal(body, &req); err == nil && len(req.ResourceSpans) == 1 {
			rs := req.ResourceSpans[0]
			c.res = map[string]any{}
			for _, a := range rs.Resource.Attributes {
				c.res[a.Key] = a.Value["stringValue"]
			}
			c.scope = rs.ScopeSpans[0].Scope
			c.spans = rs.ScopeSpans[0].Spans
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte("response body"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func byName(t *testing.T, spans []decodedSpan, name string) decodedSpan {
	t.Helper()
	for _, s := range spans {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no span %q in %+v", name, spans)
	return decodedSpan{}
}

func TestExportSpanTree(t *testing.T) {
	var c capture
	srv := newServer(t, 200, &c)
	parent, ok := parseTraceparent(validTP)
	if !ok {
		t.Fatal("bad fixture")
	}
	ctx, tr := Setup(context.Background(), Config{
		Endpoint: srv.URL, Headers: map[string]string{"Authorization": "Bearer x"}, Timeout: time.Second,
		Resource: []Attr{String("service.name", "xr"), String("service.version", "9.9")}, Parent: parent,
	})
	ctx, root := Start(ctx, "xr sync", String("k", "v"))
	rctx, repo := Start(ctx, "repo api", Int("n", 42), Bool("ok", true))
	_, leaf := Start(rctx, "git fetch")
	leaf.End(nil)
	repo.SetAttributes(String("late", "yes"))
	repo.End(errors.New("boom"))
	root.End(nil)
	root.End(errors.New("ignored")) // idempotent
	_, never := Start(ctx, "never ended")
	_ = never

	if err := tr.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.calls != 1 {
		t.Fatalf("calls = %d, want 1", c.calls)
	}
	eq(t, c.header.Get("Content-Type"), "application/json")
	eq(t, c.header.Get("Authorization"), "Bearer x")
	eq(t, c.scope["name"], "github.com/kohbis/xr")
	eq(t, c.scope["version"], "9.9")
	eq(t, c.res["service.name"], any("xr"))
	if len(c.spans) != 3 {
		t.Fatalf("got %d spans, want 3 (unended excluded)", len(c.spans))
	}
	hex32, hex16 := regexp.MustCompile(`^[0-9a-f]{32}$`), regexp.MustCompile(`^[0-9a-f]{16}$`)
	rs, ps, ls := byName(t, c.spans, "xr sync"), byName(t, c.spans, "repo api"), byName(t, c.spans, "git fetch")
	for _, s := range c.spans {
		if !hex32.MatchString(s.TraceID) || !hex16.MatchString(s.SpanID) {
			t.Errorf("ids not lowercase hex: %+v", s)
		}
		eq(t, s.TraceID, "0af7651916cd43dd8448eb211c80319c")
		eq(t, s.Kind, 1)
		if !regexp.MustCompile(`^\d+$`).MatchString(s.Start) || s.End < s.Start && len(s.End) == len(s.Start) {
			t.Errorf("bad times %q %q", s.Start, s.End)
		}
	}
	eq(t, rs.ParentSpanID, "b7ad6b7169203331")
	eq(t, ps.ParentSpanID, rs.SpanID)
	eq(t, ls.ParentSpanID, ps.SpanID)
	if rs.Status != nil || ls.Status != nil {
		t.Errorf("successful spans must have no status: %+v %+v", rs.Status, ls.Status)
	}
	if ps.Status == nil || ps.Status.Code != 2 || ps.Status.Message != "boom" {
		t.Errorf("status = %+v, want ERROR boom", ps.Status)
	}
	if v, _ := ps.attr("n"); v != "42" {
		t.Errorf("int attr = %v (%T), want string \"42\"", v, v)
	}
	if v, _ := ps.attr("ok"); v != true {
		t.Errorf("bool attr = %v", v)
	}
	if v, _ := ps.attr("late"); v != "yes" {
		t.Errorf("late attr = %v", v)
	}
}

func TestRootWithoutParentGeneratesTrace(t *testing.T) {
	var c capture
	srv := newServer(t, 200, &c)
	ctx, tr := Setup(context.Background(), Config{Endpoint: srv.URL})
	ctx, a := Start(ctx, "a")
	_, b := Start(ctx, "b")
	b.End(nil)
	a.End(nil)
	if err := tr.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	sa, sb := byName(t, c.spans, "a"), byName(t, c.spans, "b")
	if sa.ParentSpanID != "" || sa.TraceID == "" || sa.TraceID == strings.Repeat("0", 32) || sb.TraceID != sa.TraceID {
		t.Errorf("unexpected tree: %+v %+v", sa, sb)
	}
}

func TestNoTracerIsNoop(t *testing.T) {
	ctx := context.Background()
	ctx2, span := Start(ctx, "x", String("a", "b"))
	if span != nil || ctx2 != ctx {
		t.Fatal("Start without tracer must return ctx, nil")
	}
	span.SetAttributes(Int("a", 1))
	span.End(errors.New("x"))
	StartProcess(ctx, exec.Command("true"))(nil)
	if Environ(ctx) != nil {
		t.Error("Environ without tracer must be nil")
	}
	var tr *Tracer
	if err := tr.Shutdown(ctx); err != nil {
		t.Error(err)
	}
	ctx3, tr2 := Setup(ctx, Config{})
	if tr2 != nil || ctx3 != ctx {
		t.Error("Setup without endpoint must be a no-op")
	}
}

func TestShutdownWithoutSpansMakesNoRequest(t *testing.T) {
	var c capture
	srv := newServer(t, 200, &c)
	ctx, tr := Setup(context.Background(), Config{Endpoint: srv.URL})
	_, s := Start(ctx, "unfinished")
	_ = s
	if err := tr.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.calls != 0 {
		t.Errorf("calls = %d, want 0", c.calls)
	}
}

func TestShutdownErrors(t *testing.T) {
	var c capture
	srv := newServer(t, 503, &c)
	ctx, tr := Setup(context.Background(), Config{Endpoint: srv.URL})
	_, s := Start(ctx, "a")
	s.End(nil)
	err := tr.Shutdown(context.Background())
	if err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "response body") {
		t.Errorf("err = %v, want status and body snippet", err)
	}

	ctx, tr = Setup(context.Background(), Config{Endpoint: "http://127.0.0.1:1/v1/traces", Timeout: time.Second})
	_, s = Start(ctx, "a")
	s.End(nil)
	if err := tr.Shutdown(context.Background()); err == nil {
		t.Error("unreachable endpoint must return an error")
	}
}

func TestShutdownDoesNotFollowRedirects(t *testing.T) {
	var hits int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&hits, 1) }))
	t.Cleanup(other.Close)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirector.Close)
	ctx, tr := Setup(context.Background(), Config{Endpoint: redirector.URL, Headers: map[string]string{"Authorization": "secret"}})
	_, s := Start(ctx, "a")
	s.End(nil)
	if err := tr.Shutdown(context.Background()); err == nil {
		t.Error("a redirect must be an export error")
	}
	if atomic.LoadInt32(&hits) != 0 {
		t.Error("exporter followed a redirect and would forward its headers")
	}
}

func TestStartProcess(t *testing.T) {
	tests := []struct {
		name     string
		cmd      *exec.Cmd
		details  bool
		wantName string
		wantExit string // "" = unset
		wantErr  bool
	}{
		{"exit 3", exec.Command("sh", "-c", "exit 3"), false, "sh exit 3", "3", true},
		{"success", exec.Command("git", "--version"), false, "git", "0", false},
		{"subcommand skips flags", exec.Command("git", "-c", "x.y=z", "version"), true, "git x.y=z", "0", false},
		{"never started", exec.Command("/nonexistent/xr-binary", "go"), false, "xr-binary go", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var c capture
			srv := newServer(t, 200, &c)
			ctx, tr := Setup(context.Background(), Config{Endpoint: srv.URL, Details: tt.details})
			end := StartProcess(ctx, tt.cmd)
			err := tt.cmd.Run()
			if (err != nil) != tt.wantErr {
				t.Fatalf("run err = %v", err)
			}
			end(err)
			if e := tr.Shutdown(context.Background()); e != nil {
				t.Fatal(e)
			}
			s := byName(t, c.spans, tt.wantName)
			code, has := s.attr("process.exit.code")
			if tt.wantExit == "" && has || tt.wantExit != "" && code != tt.wantExit {
				t.Errorf("exit code = %v (set=%v), want %q", code, has, tt.wantExit)
			}
			if tt.wantErr != (s.Status != nil) {
				t.Errorf("status = %+v, wantErr %v", s.Status, tt.wantErr)
			}
			if _, ok := s.attr("process.executable.name"); !ok {
				t.Error("missing process.executable.name")
			}
			if _, ok := s.attr("process.command_args"); ok != tt.details {
				t.Errorf("command_args present = %v, want %v", ok, tt.details)
			}
		})
	}
}

func TestEnviron(t *testing.T) {
	parent, _ := parseTraceparent(validTP)
	re := regexp.MustCompile(`^TRACEPARENT=00-0af7651916cd43dd8448eb211c80319c-[0-9a-f]{16}-01$`)

	ctx, _ := Setup(context.Background(), Config{Endpoint: "http://h", Parent: parent, TraceState: "a=b"})
	got := Environ(ctx)
	if len(got) != 2 || got[0] != "TRACEPARENT="+validTP || got[1] != "TRACESTATE=a=b" {
		t.Errorf("remote parent environ = %v", got)
	}

	ctx, span := Start(ctx, "x")
	got = Environ(ctx)
	if len(got) != 2 || !re.MatchString(got[0]) || got[0] == "TRACEPARENT="+validTP {
		t.Errorf("span environ = %v", got)
	}
	span.End(nil)

	ctx, _ = Setup(context.Background(), Config{Endpoint: "http://h"})
	if Environ(ctx) != nil {
		t.Error("no trace yet: want nil")
	}
	ctx, _ = Start(ctx, "x")
	if got := Environ(ctx); len(got) != 1 {
		t.Errorf("no tracestate: %v", got)
	}
}

func TestConcurrentSpans(t *testing.T) {
	var c capture
	srv := newServer(t, 200, &c)
	ctx, tr := Setup(context.Background(), Config{Endpoint: srv.URL})
	ctx, root := Start(ctx, "root")
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, s := Start(ctx, "repo")
			for j := 0; j < 10; j++ {
				_, g := Start(cctx, "git")
				g.SetAttributes(Int("j", int64(j)))
				g.End(nil)
			}
			s.End(nil)
			_ = Environ(cctx)
		}()
	}
	wg.Wait()
	root.End(nil)
	if err := tr.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := 1 + 32 + 320; len(c.spans) != want {
		t.Errorf("spans = %d, want %d", len(c.spans), want)
	}
}
