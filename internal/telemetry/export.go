package telemetry

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const (
	scopeName = "github.com/kohbis/xr"
	// statusCodeError is STATUS_CODE_ERROR in the OTLP protocol.
	statusCodeError = 2
	// spanKindInternal is SPAN_KIND_INTERNAL.
	spanKindInternal = 1
)

type jsonValue struct {
	String *string `json:"stringValue,omitempty"`
	Int    *string `json:"intValue,omitempty"`
	Bool   *bool   `json:"boolValue,omitempty"`
}

type jsonAttr struct {
	Key   string    `json:"key"`
	Value jsonValue `json:"value"`
}

type jsonStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

type jsonSpan struct {
	TraceID      string      `json:"traceId"`
	SpanID       string      `json:"spanId"`
	ParentSpanID string      `json:"parentSpanId,omitempty"`
	Name         string      `json:"name"`
	Kind         int         `json:"kind"`
	Start        string      `json:"startTimeUnixNano"`
	End          string      `json:"endTimeUnixNano"`
	Attributes   []jsonAttr  `json:"attributes,omitempty"`
	Status       *jsonStatus `json:"status,omitempty"`
}

type jsonScope struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type jsonScopeSpans struct {
	Scope jsonScope  `json:"scope"`
	Spans []jsonSpan `json:"spans"`
}

type jsonResourceSpans struct {
	Resource struct {
		Attributes []jsonAttr `json:"attributes"`
	} `json:"resource"`
	ScopeSpans []jsonScopeSpans `json:"scopeSpans"`
}

type jsonRequest struct {
	ResourceSpans []jsonResourceSpans `json:"resourceSpans"`
}

func toJSONAttrs(attrs []Attr) []jsonAttr {
	out := make([]jsonAttr, 0, len(attrs))
	for _, a := range attrs {
		ja := jsonAttr{Key: a.Key}
		switch a.kind {
		case kindInt:
			v := strconv.FormatInt(a.i, 10)
			ja.Value.Int = &v
		case kindBool:
			v := a.b
			ja.Value.Bool = &v
		default:
			v := a.s
			ja.Value.String = &v
		}
		out = append(out, ja)
	}
	return out
}

// noRedirect is the exporter's client. It does not follow redirects: the
// configured headers (often credentials) must not go to another host.
var noRedirect = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Shutdown exports every finished span in one OTLP/HTTP JSON request. It does
// nothing on a nil Tracer or when no span finished.
func (t *Tracer) Shutdown(ctx context.Context) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	spans := t.finished
	t.finished = nil
	t.mu.Unlock()
	if len(spans) == 0 {
		return nil
	}

	js := make([]jsonSpan, 0, len(spans))
	for _, s := range spans {
		j := jsonSpan{
			TraceID:    hex.EncodeToString(s.sc.TraceID[:]),
			SpanID:     hex.EncodeToString(s.sc.SpanID[:]),
			Name:       s.name,
			Kind:       spanKindInternal,
			Start:      strconv.FormatInt(s.start.UnixNano(), 10),
			End:        strconv.FormatInt(s.end.UnixNano(), 10),
			Attributes: toJSONAttrs(s.attrs),
		}
		if s.parent != ([8]byte{}) {
			j.ParentSpanID = hex.EncodeToString(s.parent[:])
		}
		if s.status != "" {
			j.Status = &jsonStatus{Code: statusCodeError, Message: s.status}
		}
		js = append(js, j)
	}
	var rs jsonResourceSpans
	rs.Resource.Attributes = toJSONAttrs(t.cfg.Resource)
	version := ""
	for _, a := range t.cfg.Resource {
		if a.Key == "service.version" {
			version = a.s
		}
	}
	rs.ScopeSpans = []jsonScopeSpans{{Scope: jsonScope{Name: scopeName, Version: version}, Spans: js}}
	body, err := json.Marshal(jsonRequest{ResourceSpans: []jsonResourceSpans{rs}})
	if err != nil {
		return fmt.Errorf("encode spans: %w", err)
	}

	timeout := t.cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.cfg.Endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build trace export request: %w", err)
	}
	for k, v := range t.cfg.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := noRedirect.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(snippet)))
	}
	return nil
}
