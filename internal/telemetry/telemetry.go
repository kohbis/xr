package telemetry

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os/exec"
	"path/filepath"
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
// endpoint it returns ctx and a nil Tracer, which every function accepts.
func Setup(ctx context.Context, cfg Config) (context.Context, *Tracer) {
	if cfg.Endpoint == "" {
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
	s.sc.TraceID = parent.TraceID
	if s.sc.TraceID == ([16]byte{}) {
		randomID(s.sc.TraceID[:])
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

// StartProcess starts a span for c, named after its program and first
// non-flag argument ("git fetch"). Call the returned function with the error
// from running c. Without a tracer it does nothing.
func StartProcess(ctx context.Context, c *exec.Cmd) (end func(err error)) {
	t, _ := ctx.Value(tracerKey).(*Tracer)
	if t == nil {
		return func(error) {}
	}
	argv := c.Args
	if len(argv) == 0 {
		argv = []string{c.Path}
	}
	prog := filepath.Base(argv[0])
	name := prog
	for _, a := range argv[1:] {
		if !strings.HasPrefix(a, "-") {
			name += " " + a
			break
		}
	}
	_, span := Start(ctx, name, String("process.executable.name", prog))
	if t.cfg.Details {
		span.SetAttributes(String("process.command_args", strings.Join(argv, " ")))
	}
	return func(err error) {
		var ee *exec.ExitError
		switch {
		case err == nil:
			span.SetAttributes(Int("process.exit.code", 0))
		case errors.As(err, &ee) && ee.ExitCode() >= 0:
			span.SetAttributes(Int("process.exit.code", int64(ee.ExitCode())))
		}
		span.End(err)
	}
}

// Environ returns TRACEPARENT (and TRACESTATE when set) for the current span,
// for child processes. It returns nil when ctx has no trace.
func Environ(ctx context.Context) []string {
	t, _ := ctx.Value(tracerKey).(*Tracer)
	cur, _ := ctx.Value(currentKey).(SpanContext)
	if t == nil || !cur.IsValid() {
		return nil
	}
	env := []string{"TRACEPARENT=00-" + hex.EncodeToString(cur.TraceID[:]) + "-" + hex.EncodeToString(cur.SpanID[:]) + "-01"}
	if t.cfg.TraceState != "" {
		env = append(env, "TRACESTATE="+t.cfg.TraceState)
	}
	return env
}

func randomID(b []byte) {
	for {
		if _, err := rand.Read(b); err != nil {
			// crypto/rand does not fail on supported platforms.
			panic("telemetry: crypto/rand: " + err.Error())
		}
		for _, v := range b {
			if v != 0 {
				return
			}
		}
	}
}
