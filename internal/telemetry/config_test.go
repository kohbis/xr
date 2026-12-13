package telemetry

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestConfigFromEnv(t *testing.T) {
	tests := []struct {
		name        string
		env         map[string]string
		enabled     bool
		warnContain string
		check       func(t *testing.T, c Config)
	}{
		{name: "no endpoint", env: map[string]string{}},
		{name: "sdk disabled", env: map[string]string{"OTEL_SDK_DISABLED": "true", "OTEL_EXPORTER_OTLP_ENDPOINT": "http://h:4318"}},
		{name: "exporter none", env: map[string]string{"OTEL_TRACES_EXPORTER": "none", "OTEL_EXPORTER_OTLP_ENDPOINT": "http://h:4318"}},
		{name: "exporter console", env: map[string]string{"OTEL_TRACES_EXPORTER": "console", "OTEL_EXPORTER_OTLP_ENDPOINT": "http://h:4318"}},
		{name: "exporter otlp", enabled: true, env: map[string]string{"OTEL_TRACES_EXPORTER": "otlp", "OTEL_EXPORTER_OTLP_ENDPOINT": "http://h:4318"}},
		{name: "base endpoint joined", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h:4318"},
			check: func(t *testing.T, c Config) { eq(t, c.Endpoint, "http://h:4318/v1/traces") }},
		{name: "base endpoint trailing slash", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h:4318/"},
			check: func(t *testing.T, c Config) { eq(t, c.Endpoint, "http://h:4318/v1/traces") }},
		{name: "traces endpoint verbatim", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://other", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://h/custom/"},
			check: func(t *testing.T, c Config) { eq(t, c.Endpoint, "http://h/custom/") }},
		{name: "grpc without exporter is silent", env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_PROTOCOL": "grpc"}},
		{name: "grpc with exporter warns", warnContain: "gRPC", env: map[string]string{"OTEL_TRACES_EXPORTER": "otlp", "OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_PROTOCOL": "grpc"}},
		{name: "grpc via XR_ exporter warns", warnContain: "gRPC", env: map[string]string{"XR_OTEL_TRACES_EXPORTER": "otlp", "XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "XR_OTEL_EXPORTER_OTLP_PROTOCOL": "grpc"}},
		{name: "grpc warning names the prefix in use", warnContain: "set XR_OTEL_EXPORTER_OTLP_PROTOCOL=", env: map[string]string{"XR_OTEL_TRACES_EXPORTER": "otlp", "XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "XR_OTEL_EXPORTER_OTLP_PROTOCOL": "grpc"}},
		{name: "grpc warning names plain variable", warnContain: "set OTEL_EXPORTER_OTLP_PROTOCOL=", env: map[string]string{"OTEL_TRACES_EXPORTER": "otlp", "OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_PROTOCOL": "grpc"}},
		{name: "traces protocol wins", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_PROTOCOL": "grpc", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL": "http/json"}},
		{name: "http/protobuf sends json", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf"}},
		{name: "unknown protocol without exporter is silent", env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_PROTOCOL": "carrier-pigeon"}},
		{name: "unknown protocol with exporter warns", warnContain: "unknown", env: map[string]string{"OTEL_TRACES_EXPORTER": "otlp", "OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_PROTOCOL": "carrier-pigeon"}},
		{name: "headers decoded", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_HEADERS": " a = b%20c , bad, k2=v2,=x"},
			check: func(t *testing.T, c Config) {
				if want := map[string]string{"a": "b c", "k2": "v2"}; !reflect.DeepEqual(c.Headers, want) {
					t.Errorf("headers = %v, want %v", c.Headers, want)
				}
			}},
		{name: "traces headers win", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_HEADERS": "a=1", "OTEL_EXPORTER_OTLP_TRACES_HEADERS": "b=2"},
			check: func(t *testing.T, c Config) {
				if want := map[string]string{"b": "2"}; !reflect.DeepEqual(c.Headers, want) {
					t.Errorf("headers = %v, want %v", c.Headers, want)
				}
			}},
		{name: "default timeout", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h"},
			check: func(t *testing.T, c Config) { eq(t, c.Timeout, 3*time.Second) }},
		{name: "timeout ms", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_TIMEOUT": "2500"},
			check: func(t *testing.T, c Config) { eq(t, c.Timeout, 2500*time.Millisecond) }},
		{name: "traces timeout wins", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_TIMEOUT": "2500", "OTEL_EXPORTER_OTLP_TRACES_TIMEOUT": "100"},
			check: func(t *testing.T, c Config) { eq(t, c.Timeout, 100*time.Millisecond) }},
		{name: "bad timeout falls back to default", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_TIMEOUT": "soon"},
			check: func(t *testing.T, c Config) { eq(t, c.Timeout, 3*time.Second) }},
		{name: "bad traces timeout falls back to general", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_TIMEOUT": "2500", "OTEL_EXPORTER_OTLP_TRACES_TIMEOUT": "0"},
			check: func(t *testing.T, c Config) { eq(t, c.Timeout, 2500*time.Millisecond) }},
		{name: "XR_ prefix alone enables", enabled: true, env: map[string]string{"XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://x:4318"},
			check: func(t *testing.T, c Config) { eq(t, c.Endpoint, "http://x:4318/v1/traces") }},
		{name: "XR_ setup is read whole", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://plain", "XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://x", "OTEL_SERVICE_NAME": "plain", "XR_OTEL_SERVICE_NAME": "mine",
			"OTEL_EXPORTER_OTLP_TIMEOUT": "100", "XR_OTEL_EXPORTER_OTLP_TIMEOUT": "200", "OTEL_EXPORTER_OTLP_HEADERS": "a=1", "XR_OTEL_EXPORTER_OTLP_HEADERS": "b=2",
			"OTEL_RESOURCE_ATTRIBUTES": "team=plain", "XR_OTEL_RESOURCE_ATTRIBUTES": "team=mine"},
			check: func(t *testing.T, c Config) {
				eq(t, c.Endpoint, "http://x/v1/traces")
				eq(t, c.Timeout, 200*time.Millisecond)
				eq(t, c.Headers["b"], "2")
				eq(t, len(c.Headers), 1)
				if want := []Attr{String("service.name", "mine"), String("service.version", "1.2.3"), String("team", "mine")}; !reflect.DeepEqual(c.Resource, want) {
					t.Errorf("resource = %v, want %v", c.Resource, want)
				}
			}},
		{name: "plain headers do not reach the XR endpoint", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_HEADERS": "Authorization=VENDORKEY", "XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://x"},
			check: func(t *testing.T, c Config) {
				eq(t, c.Endpoint, "http://x/v1/traces")
				eq(t, len(c.Headers), 0)
			}},
		{name: "plain traces endpoint does not beat the XR endpoint", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://vendor/v1/traces", "XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://x"},
			check: func(t *testing.T, c Config) { eq(t, c.Endpoint, "http://x/v1/traces") }},
		{name: "plain endpoint is ignored once XR_ is in use", env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://plain", "XR_OTEL_SERVICE_NAME": "mine"}},
		{name: "plain disable is ignored once XR_ is in use", enabled: true, env: map[string]string{
			"OTEL_SDK_DISABLED": "true", "XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://x"}},
		{name: "empty XR_ value does not switch the prefix", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://plain", "XR_OTEL_EXPORTER_OTLP_ENDPOINT": "  "},
			check: func(t *testing.T, c Config) { eq(t, c.Endpoint, "http://plain/v1/traces") }},
		{name: "XR_OTEL_LOG_DETAILS does not switch the prefix", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://plain", "XR_OTEL_LOG_DETAILS": "1"},
			check: func(t *testing.T, c Config) { eq(t, c.Endpoint, "http://plain/v1/traces") }},
		{name: "plain only", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://t/x", "OTEL_EXPORTER_OTLP_HEADERS": "a=1"},
			check: func(t *testing.T, c Config) { eq(t, c.Endpoint, "http://t/x"); eq(t, c.Headers["a"], "1") }},
		{name: "XR_ sdk disabled", env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "XR_OTEL_SDK_DISABLED": "true"}},
		{name: "XR_ exporter none", env: map[string]string{"XR_OTEL_TRACES_EXPORTER": "none", "XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://h"}},
		{name: "XR_ traces endpoint beats XR_ generic", enabled: true, env: map[string]string{"XR_OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://t/x", "XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://h"},
			check: func(t *testing.T, c Config) { eq(t, c.Endpoint, "http://t/x") }},
		{name: "XR_ protocol", enabled: true, env: map[string]string{"XR_OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_EXPORTER_OTLP_PROTOCOL": "grpc", "XR_OTEL_EXPORTER_OTLP_PROTOCOL": "http/json"}},
		{name: "default resource", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h"},
			check: func(t *testing.T, c Config) {
				if want := []Attr{String("service.name", "xr"), String("service.version", "1.2.3")}; !reflect.DeepEqual(c.Resource, want) {
					t.Errorf("resource = %v, want %v", c.Resource, want)
				}
			}},
		{name: "service name precedence", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_SERVICE_NAME": "env", "OTEL_RESOURCE_ATTRIBUTES": "service.name=attr,team=a%2Cb, junk"},
			check: func(t *testing.T, c Config) {
				if want := []Attr{String("service.name", "env"), String("service.version", "1.2.3"), String("team", "a,b")}; !reflect.DeepEqual(c.Resource, want) {
					t.Errorf("resource = %v, want %v", c.Resource, want)
				}
			}},
		{name: "service name from resource attrs", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "OTEL_RESOURCE_ATTRIBUTES": "service.name=attr"},
			check: func(t *testing.T, c Config) { eq(t, c.Resource[0], String("service.name", "attr")) }},
		{name: "details 1", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "XR_OTEL_LOG_DETAILS": "1"},
			check: func(t *testing.T, c Config) { eq(t, c.Details, true) }},
		{name: "details true", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "XR_OTEL_LOG_DETAILS": "TRUE"},
			check: func(t *testing.T, c Config) { eq(t, c.Details, true) }},
		{name: "details off", enabled: true, env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "XR_OTEL_LOG_DETAILS": "0"},
			check: func(t *testing.T, c Config) { eq(t, c.Details, false) }},
		{name: "parent and state", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "TRACEPARENT": validTP, "TRACESTATE": "a=b"},
			check: func(t *testing.T, c Config) {
				eq(t, c.Parent.IsValid(), true)
				eq(t, c.TraceState, "a=b")
			}},
		{name: "invalid parent ignored", enabled: true, env: map[string]string{
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://h", "TRACEPARENT": "garbage", "TRACESTATE": "a=b"},
			check: func(t *testing.T, c Config) {
				eq(t, c.Parent.IsValid(), false)
				eq(t, c.TraceState, "")
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, enabled, warn := ConfigFromEnv(env(tt.env), "1.2.3")
			if enabled != tt.enabled {
				t.Fatalf("enabled = %v, want %v (warning %q)", enabled, tt.enabled, warn)
			}
			if tt.warnContain == "" && warn != "" {
				t.Errorf("unexpected warning %q", warn)
			}
			if tt.warnContain != "" && !strings.Contains(warn, tt.warnContain) {
				t.Errorf("warning %q lacks %q", warn, tt.warnContain)
			}
			if tt.check != nil {
				tt.check(t, c)
			}
		})
	}
}

const validTP = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"

func TestParseTraceparent(t *testing.T) {
	tests := []struct {
		name string
		in   string
		ok   bool
	}{
		{"valid", validTP, true},
		{"unsampled flag", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-00", true},
		{"empty", "", false},
		{"version ff", "ff-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", false},
		{"future version", "01-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", true},
		{"future version extra fields", "01-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01-extra", true},
		{"future version junk after flags", "01-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01x", false},
		{"version 00 extra fields", validTP + "-extra", false},
		{"version not hex", "0g-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", false},
		{"uppercase", "00-0AF7651916CD43DD8448EB211C80319C-b7ad6b7169203331-01", false},
		{"zero trace", "00-00000000000000000000000000000000-b7ad6b7169203331-01", false},
		{"zero span", "00-0af7651916cd43dd8448eb211c80319c-0000000000000000-01", false},
		{"short trace", "00-0af7651916cd43dd8448eb211c80319-b7ad6b7169203331-01", false},
		{"long span", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b71692033311-01", false},
		{"non hex", "00-0af7651916cd43dd8448eb211c80319g-b7ad6b7169203331-01", false},
		{"bad flags", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-zz", false},
		{"bad separators", "00_0af7651916cd43dd8448eb211c80319c_b7ad6b7169203331_01", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, ok := parseTraceparent(tt.in); ok != tt.ok {
				t.Errorf("ok = %v, want %v", ok, tt.ok)
			}
		})
	}
}

func eq[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}
