// Package telemetry records OpenTelemetry traces and exports them over
// OTLP/HTTP JSON using only the standard library. Every entry point is safe to
// call without a tracer: a missing tracer or nil *Span makes it a no-op.
package telemetry

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

// defaultTimeout is short on purpose: a dead collector must not add its
// timeout to every command an agent runs.
const defaultTimeout = 3 * time.Second

// Attr is a span or resource attribute.
type Attr struct {
	Key  string
	kind attrKind
	s    string
	i    int64
	b    bool
}

type attrKind uint8

const (
	kindString attrKind = iota
	kindInt
	kindBool
)

// String returns a string attribute.
func String(k, v string) Attr { return Attr{Key: k, kind: kindString, s: v} }

// Int returns an integer attribute.
func Int(k string, v int64) Attr { return Attr{Key: k, kind: kindInt, i: v} }

// Bool returns a boolean attribute.
func Bool(k string, v bool) Attr { return Attr{Key: k, kind: kindBool, b: v} }

// flagSampled is the W3C trace-flags bit that asks for the trace to be recorded.
const flagSampled = 0x01

// SpanContext identifies a span within a trace. The zero value means none.
// Flags are the W3C trace-flags byte, forwarded unchanged to child processes.
type SpanContext struct {
	TraceID [16]byte
	SpanID  [8]byte
	Flags   byte
}

// IsValid reports whether both ids are non-zero.
func (sc SpanContext) IsValid() bool {
	return sc.TraceID != [16]byte{} && sc.SpanID != [8]byte{}
}

// Config configures a Tracer.
type Config struct {
	Endpoint   string
	Headers    map[string]string
	Timeout    time.Duration
	Resource   []Attr
	Parent     SpanContext // zero: start a new trace
	TraceState string      // forwarded verbatim by Environ
	Details    bool        // record process.command_args
}

// otelSettings lists the OTEL_* variables ConfigFromEnv reads.
var otelSettings = []string{
	"OTEL_SDK_DISABLED", "OTEL_TRACES_EXPORTER", "OTEL_SERVICE_NAME", "OTEL_RESOURCE_ATTRIBUTES",
	"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
	"OTEL_EXPORTER_OTLP_PROTOCOL", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
	"OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_TRACES_HEADERS",
	"OTEL_EXPORTER_OTLP_TIMEOUT", "OTEL_EXPORTER_OTLP_TRACES_TIMEOUT",
}

// ConfigFromEnv builds a Config from OpenTelemetry environment variables.
// getenv is the only source of environment, so the function is pure. If any
// XR_OTEL_* setting is set, every setting is read only from XR_OTEL_* and plain
// OTEL_* is ignored; otherwise only plain OTEL_* is read. So one setup is used
// whole, and credentials meant for another tool's collector never travel to
// xr's. XR_OTEL_* exists because some callers (Claude Code's Bash tool) strip
// OTEL_* from the environment of commands they run but pass other variables
// on. enabled is false when tracing is off; warning, when non-empty, says why an
// explicitly requested setup was turned off.
func ConfigFromEnv(getenv func(string) string, version string) (cfg Config, enabled bool, warning string) {
	prefix := ""
	for _, name := range otelSettings {
		if strings.TrimSpace(getenv("XR_"+name)) != "" {
			prefix = "XR_"
			break
		}
	}
	env := func(name string) string { return strings.TrimSpace(getenv(prefix + name)) }
	if strings.EqualFold(env("OTEL_SDK_DISABLED"), "true") {
		return Config{}, false, ""
	}
	// Tracing is on by an endpoint alone, but a setup that only exists for
	// other tools' sake (no exporter named) is turned off without a word.
	exp := env("OTEL_TRACES_EXPORTER")
	if exp != "" && exp != "otlp" {
		return Config{}, false, ""
	}
	requested := exp == "otlp"

	endpoint := env("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")
	if endpoint == "" {
		base := env("OTEL_EXPORTER_OTLP_ENDPOINT")
		if base == "" {
			return Config{}, false, ""
		}
		endpoint = strings.TrimRight(base, "/") + "/v1/traces"
	}

	protocol := first(env, "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "OTEL_EXPORTER_OTLP_PROTOCOL")
	switch protocol {
	case "", "http/json", "http/protobuf":
	case "grpc":
		if !requested {
			return Config{}, false, ""
		}
		return Config{}, false, "xr: OTLP over gRPC is not supported; set " + prefix + "OTEL_EXPORTER_OTLP_PROTOCOL=http/json to export xr traces"
	default:
		if !requested {
			return Config{}, false, ""
		}
		return Config{}, false, "xr: unknown OTLP protocol " + strconv.Quote(protocol) + "; set " + prefix + "OTEL_EXPORTER_OTLP_PROTOCOL=http/json to export xr traces"
	}

	cfg = Config{
		Endpoint: endpoint,
		Timeout:  defaultTimeout,
		Details:  isTrue(getenv("XR_OTEL_LOG_DETAILS")),
	}
	if h := first(env, "OTEL_EXPORTER_OTLP_TRACES_HEADERS", "OTEL_EXPORTER_OTLP_HEADERS"); h != "" {
		cfg.Headers = map[string]string{}
		for _, kv := range parsePairs(h) {
			cfg.Headers[kv[0]] = kv[1]
		}
	}
	// An invalid value falls through to the next, less specific one.
	for _, k := range []string{"OTEL_EXPORTER_OTLP_TRACES_TIMEOUT", "OTEL_EXPORTER_OTLP_TIMEOUT"} {
		if ms, err := strconv.ParseInt(env(k), 10, 64); err == nil && ms > 0 {
			cfg.Timeout = time.Duration(ms) * time.Millisecond
			break
		}
	}

	name := env("OTEL_SERVICE_NAME")
	var rest []Attr
	for _, kv := range parsePairs(env("OTEL_RESOURCE_ATTRIBUTES")) {
		switch kv[0] {
		case "service.name":
			if name == "" {
				name = kv[1]
			}
		case "service.version":
		default:
			rest = append(rest, String(kv[0], kv[1]))
		}
	}
	if name == "" {
		name = "xr"
	}
	cfg.Resource = append(cfg.Resource, String("service.name", name))
	if version != "" {
		cfg.Resource = append(cfg.Resource, String("service.version", version))
	}
	cfg.Resource = append(cfg.Resource, rest...)

	if sc, ok := parseTraceparent(getenv("TRACEPARENT")); ok {
		cfg.Parent = sc
		cfg.TraceState = getenv("TRACESTATE")
	}
	return cfg, true, ""
}

func first(env func(string) string, keys ...string) string {
	for _, k := range keys {
		if v := env(k); v != "" {
			return v
		}
	}
	return ""
}

func isTrue(v string) bool {
	v = strings.TrimSpace(v)
	return v == "1" || strings.EqualFold(v, "true")
}

// parsePairs splits "k=v,k2=v2", URL-decodes values and skips malformed pairs.
func parsePairs(s string) [][2]string {
	var out [][2]string
	for _, part := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(part, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		dv, err := url.PathUnescape(strings.TrimSpace(v))
		if err != nil {
			continue
		}
		out = append(out, [2]string{k, dv})
	}
	return out
}

// parseTraceparent parses a W3C traceparent header. Version 00 must be exactly
// 55 characters; a later version may carry more fields after the flags, which
// are ignored, as the specification asks for forward compatibility. Version ff
// is invalid.
func parseTraceparent(s string) (SpanContext, bool) {
	var sc SpanContext
	var version [1]byte
	if len(s) < 55 || s[2] != '-' || s[35] != '-' || s[52] != '-' || !decodeHex(version[:], s[:2]) || version[0] == 0xff {
		return sc, false
	}
	if version[0] == 0 && len(s) != 55 || len(s) > 55 && s[55] != '-' {
		return sc, false
	}
	if !decodeHex(sc.TraceID[:], s[3:35]) || !decodeHex(sc.SpanID[:], s[36:52]) {
		return sc, false
	}
	var flags [1]byte
	if !decodeHex(flags[:], s[53:55]) || !sc.IsValid() {
		return SpanContext{}, false
	}
	sc.Flags = flags[0]
	return sc, true
}

// decodeHex decodes lowercase hex only.
func decodeHex(dst []byte, s string) bool {
	if len(s) != len(dst)*2 {
		return false
	}
	for i := range dst {
		hi, ok1 := hexVal(s[2*i])
		lo, ok2 := hexVal(s[2*i+1])
		if !ok1 || !ok2 {
			return false
		}
		dst[i] = hi<<4 | lo
	}
	return true
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	}
	return 0, false
}
