package telemetry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type ctxKey int

const (
	tracerKey ctxKey = iota
	currentKey
)

// Tracer collects finished spans until Shutdown exports them.
type Tracer struct {
	cfg      Config
	mu       sync.Mutex
	finished []*Span
}

// Span is one timed operation. A Span belongs to the goroutine that started
// it; only End hands it to the shared Tracer. A nil *Span is a no-op.
type Span struct {
	tracer *Tracer
	sc     SpanContext
	parent [8]byte
	name   string
	start  time.Time
	end    time.Time
	attrs  []Attr
	status string
	ended  bool
}

// Setup returns a context carrying a tracer and cfg's remote parent. With no
// endpoint, or with a parent the caller did not sample, it returns ctx and a
// nil Tracer, which every function accepts.
func Setup(ctx context.Context, cfg Config) (context.Context, *Tracer) {
	if cfg.Endpoint == "" || cfg.Parent.IsValid() && cfg.Parent.Flags&flagSampled == 0 {
		return ctx, nil
	}
	t := &Tracer{cfg: cfg}
	ctx = context.WithValue(ctx, tracerKey, t)
	return context.WithValue(ctx, currentKey, cfg.Parent), t
}

// Start begins a span as a child of the span in ctx (or of the remote parent).
// Without a tracer in ctx it returns ctx and a nil Span.
func Start(ctx context.Context, name string, attrs ...Attr) (context.Context, *Span) {
	t, _ := ctx.Value(tracerKey).(*Tracer)
	if t == nil {
		return ctx, nil
	}
	parent, _ := ctx.Value(currentKey).(SpanContext)
	s := &Span{
		tracer: t,
		parent: parent.SpanID,
		name:   name,
		start:  time.Now(),
		attrs:  append([]Attr(nil), attrs...),
	}
	s.sc.TraceID, s.sc.Flags = parent.TraceID, parent.Flags
	if s.sc.TraceID == ([16]byte{}) {
		randomID(s.sc.TraceID[:])
		s.sc.Flags = flagSampled
	}
	randomID(s.sc.SpanID[:])
	return context.WithValue(ctx, currentKey, s.sc), s
}

// SetAttributes adds attributes to the span.
func (s *Span) SetAttributes(attrs ...Attr) {
	if s == nil || s.ended {
		return
	}
	s.attrs = append(s.attrs, attrs...)
}

// End finishes the span; a non-nil err marks it as failed. Later calls do nothing.
func (s *Span) End(err error) {
	if s == nil || s.ended {
		return
	}
	s.ended = true
	s.end = time.Now()
	if err != nil {
		s.status = err.Error()
	}
	s.tracer.mu.Lock()
	s.tracer.finished = append(s.tracer.finished, s)
	s.tracer.mu.Unlock()
}

// StartProcess starts a span for c and returns the context a child of c
// belongs to (pass it to Environ), and a function to call with the error from
// running c. Without a tracer it returns ctx and does nothing.
//
// The span is named after the program, plus the subcommand for git and gh
// ("git fetch", "gh pr"). Nothing else of argv is in the name: arguments can
// hold patterns, headers or tokens. They are recorded only when Details is on.
//
// The real exit code is always recorded. A non-zero exit is an error unless its
// code is in okCodes, for programs that answer by exit status (diff 1, git merge-base --is-ancestor 1).
func StartProcess(ctx context.Context, c *exec.Cmd, okCodes ...int) (context.Context, func(err error)) {
	t, _ := ctx.Value(tracerKey).(*Tracer)
	if t == nil {
		return ctx, func(error) {}
	}
	argv := c.Args
	if len(argv) == 0 {
		argv = []string{c.Path}
	}
	prog := filepath.Base(argv[0])
	name := prog
	if sub := subcommand(prog, argv[1:]); sub != "" {
		name += " " + sub
	}
	pctx, span := Start(ctx, name, String("process.executable.name", prog))
	if t.cfg.Details {
		span.SetAttributes(String("process.command_args", strings.Join(argv, " ")))
	}
	return pctx, func(err error) {
		var ee *exec.ExitError
		switch {
		case err == nil:
			span.SetAttributes(Int("process.exit.code", 0))
		case errors.As(err, &ee) && ee.ExitCode() >= 0:
			code := ee.ExitCode()
			span.SetAttributes(Int("process.exit.code", int64(code)))
			if slices.Contains(okCodes, code) {
				err = nil
			}
		}
		span.End(err)
	}
}

// optionsWithValue lists, per program, the global options whose next argument
// is their value rather than the subcommand.
var optionsWithValue = map[string][]string{
	"git": {"-c", "-C", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--config-env", "--attr-source"},
	"gh":  {"-R", "--repo"},
}

// subcommand returns the first argument that is not an option or an option's
// value, for the programs in optionsWithValue, and "" for any other program.
func subcommand(prog string, args []string) string {
	withValue, ok := optionsWithValue[prog]
	if !ok {
		return ""
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case slices.Contains(withValue, a):
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return a
		}
	}
	return ""
}

// Environ returns TRACEPARENT and TRACESTATE for the current span, for child
// processes. TRACESTATE is always set, to the caller's tracestate or empty, so
// a stale inherited one never pairs with xr's TRACEPARENT. It returns nil when
// ctx has no trace.
func Environ(ctx context.Context) []string {
	t, _ := ctx.Value(tracerKey).(*Tracer)
	cur, _ := ctx.Value(currentKey).(SpanContext)
	if t == nil || !cur.IsValid() {
		return nil
	}
	return []string{
		"TRACEPARENT=00-" + hex.EncodeToString(cur.TraceID[:]) + "-" + hex.EncodeToString(cur.SpanID[:]) + "-" + hex.EncodeToString([]byte{cur.Flags}),
		"TRACESTATE=" + t.cfg.TraceState,
	}
}

// randomID fills b with a non-zero random id. rand.Read never fails.
func randomID(b []byte) {
	for {
		_, _ = rand.Read(b)
		if !bytes.Equal(b, make([]byte, len(b))) {
			return
		}
	}
}

// StartRepo starts the span of the work done in one repository. Pair it with
// EndRepo, so every command reports repositories the same way.
func StartRepo(ctx context.Context, name string) (context.Context, *Span) {
	return Start(ctx, "repo "+name, String("xr.repo.name", name))
}

// EndRepo records the repository's status (the one its --json entry carries)
// and ends the span; a non-nil err marks it as failed.
func (s *Span) EndRepo(status string, err error) {
	s.SetAttributes(String("xr.repo.status", status))
	s.End(err)
}
