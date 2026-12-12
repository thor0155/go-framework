package httpx

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
)

func TestClientSendsJSONAndDecodesData(t *testing.T) {
	var got struct {
		method, path, token, ctype string
		body                       map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path = r.Method, r.URL.Path
		got.token, got.ctype = r.Header.Get(InternalTokenHeader), r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&got.body)
		_, _ = w.Write([]byte(`{"data":{"balance":42}}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/", time.Second, WithInternalToken("s3cret"))
	var out struct{ Balance int64 }
	if err := c.Do(context.Background(), http.MethodPost, "/internal/v1/x", map[string]any{"amount": 5}, &out); err != nil {
		t.Fatal(err)
	}
	if got.method != "POST" || got.path != "/internal/v1/x" || got.token != "s3cret" || got.ctype != "application/json" {
		t.Fatalf("request %+v", got)
	}
	if got.body["amount"] != float64(5) || out.Balance != 42 {
		t.Fatalf("body %v, out %+v", got.body, out)
	}
}

func TestClientWithoutBodyOrOut(t *testing.T) {
	var ctype string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctype = r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := NewClient(srv.URL, time.Second).Do(context.Background(), http.MethodGet, "/", nil, nil); err != nil {
		t.Fatal(err)
	}
	if ctype != "" {
		t.Fatalf("a request without a body sent Content-Type %q", ctype)
	}
}

func TestClientErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/conflict":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"Conflict","message":"already credited"}}`))
		case "/plain404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("404 page not found"))
		case "/bad-gateway":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream down"))
		case "/internal":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":"Failure","message":"internal error"}}`))
		case "/garbage":
			_, _ = w.Write([]byte("not json"))
		default:
			time.Sleep(200 * time.Millisecond)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, 50*time.Millisecond)
	do := func(path string) error {
		var out map[string]any
		return c.Do(context.Background(), http.MethodPost, path, map[string]any{}, &out)
	}

	err := do("/conflict")
	r, ok := AsRefused(errors.Wrap(err, "wrapped"))
	if !ok || r.Status != 409 || r.Code != "Conflict" || r.Message != "already credited" {
		t.Fatalf("conflict: %v", err)
	}
	if !strings.Contains(err.Error(), "409 Conflict: already credited") {
		t.Fatalf("conflict message: %v", err)
	}

	err = do("/plain404")
	if r, ok := AsRefused(err); !ok || r.Code != "" || r.Message != "404 page not found" {
		t.Fatalf("plain 404: %v", err)
	}

	for path, want := range map[string]string{
		"/bad-gateway": "502 upstream down",
		"/internal":    "500 Failure: internal error",
		"/garbage":     "decode answer",
		"/slow":        "Client.Timeout",
	} {
		err := do(path)
		if _, refused := AsRefused(err); err == nil || refused || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v, want an unknown outcome containing %q", path, err, want)
		}
	}

	srv.Close()
	if err := do("/conflict"); err == nil {
		t.Fatal("want a connection error")
	} else if _, refused := AsRefused(err); refused {
		t.Fatalf("a connection error is not a refusal: %v", err)
	}
}
