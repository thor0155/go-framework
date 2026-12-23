package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/tracing"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// Client calls another service's JSON API whose answers use this package's
// envelope: {"data": ...} on success, {"error": {"code", "message"}} otherwise.
//
// An error from Do is either a *Refused (the server answered 4xx: it did not
// apply the call, and retrying the same call gets the same answer) or an
// unknown outcome (network error, timeout, 5xx): the call may or may not have
// been applied, so the caller retries it idempotently or compensates.
//
// Each call is a client span named "<METHOD> <URL path>" that carries the
// caller's trace to the server in a traceparent header (package tracing).
type Client struct {
	baseURL string
	header  http.Header
	http    *http.Client
}

type ClientOption func(*Client)

// WithHeader sends the header with every request.
func WithHeader(key, value string) ClientOption {
	return func(c *Client) { c.header.Set(key, value) }
}

// WithInternalToken sends the shared secret RequireInternalToken checks.
func WithInternalToken(token string) ClientOption {
	return WithHeader(InternalTokenHeader, token)
}

// WithHTTPClient replaces the http.Client (its Timeout replaces the timeout
// given to NewClient). NewClient uses a copy whose transport also records
// the spans.
func WithHTTPClient(h *http.Client) ClientOption {
	return func(c *Client) { c.http = h }
}

// NewClient calls the API at baseURL; timeout bounds each call.
func NewClient(baseURL string, timeout time.Duration, opts ...ClientOption) *Client {
	c := &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		header:  http.Header{},
		http:    &http.Client{Timeout: timeout},
	}
	for _, o := range opts {
		o(c)
	}
	traced := *c.http
	base := traced.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	traced.Transport = gatedTransport{base: base, traced: otelhttp.NewTransport(base,
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string { return r.Method + " " + r.URL.Path }))}
	c.http = &traced
	return c
}

// gatedTransport sends through OpenTelemetry's transport, a client span per
// call carrying the trace to the server, when the process traces (package
// tracing), else straight through base. Clients are made before tracing is
// initialized, so the choice is made per call.
type gatedTransport struct{ base, traced http.RoundTripper }

func (t gatedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if tracing.Enabled() {
		return t.traced.RoundTrip(r)
	}
	return t.base.RoundTrip(r)
}

// Refused is a 4xx answer: the server did not apply the call.
type Refused struct {
	Status  int
	Code    string // the envelope's error code, e.g. NotFound; empty without an envelope
	Message string // the envelope's message, or the start of the body without one
}

func (e *Refused) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("refused: %d %s", e.Status, e.Message)
	}
	return fmt.Sprintf("refused: %d %s: %s", e.Status, e.Code, e.Message)
}

// AsRefused returns the refusal err carries, if it is one.
func AsRefused(err error) (*Refused, bool) {
	var r *Refused
	ok := errors.As(err, &r)
	return r, ok
}

// maxBody caps how much of an answer is read.
const maxBody = 1 << 20

// Do sends body (when not nil) as JSON to path and, on a 2xx answer, decodes
// the envelope's data into out (when not nil).
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return errors.WithStack(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rd)
	if err != nil {
		return errors.WithStack(err)
	}
	for k, v := range c.header {
		req.Header[k] = v
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return errors.Wrapf(err, "%s %s", method, path)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return errors.Wrapf(err, "%s %s: read answer", method, path)
	}
	var env struct {
		Data  json.RawMessage `json:"data"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	envErr := json.Unmarshal(raw, &env)
	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		if out == nil {
			return nil
		}
		if envErr != nil {
			return errors.Wrapf(envErr, "%s %s: decode answer", method, path)
		}
		return errors.Wrapf(json.Unmarshal(env.Data, out), "%s %s: decode data", method, path)
	case res.StatusCode >= 400 && res.StatusCode < 500:
		if envErr == nil && env.Error != nil {
			return &Refused{Status: res.StatusCode, Code: env.Error.Code, Message: env.Error.Message}
		}
		return &Refused{Status: res.StatusCode, Message: snippet(raw)}
	default:
		if envErr == nil && env.Error != nil {
			return errors.Newf("%s %s: %d %s: %s", method, path, res.StatusCode, env.Error.Code, env.Error.Message)
		}
		return errors.Newf("%s %s: %d %s", method, path, res.StatusCode, snippet(raw))
	}
}

func snippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}
