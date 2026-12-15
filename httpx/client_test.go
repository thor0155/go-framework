package httpx

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	require.NoError(t, c.Do(context.Background(), http.MethodPost, "/internal/v1/x", map[string]any{"amount": 5}, &out))
	assert.Equal(t, "POST", got.method)
	assert.Equal(t, "/internal/v1/x", got.path)
	assert.Equal(t, "s3cret", got.token)
	assert.Equal(t, "application/json", got.ctype)
	assert.Equal(t, map[string]any{"amount": float64(5)}, got.body)
	assert.EqualValues(t, 42, out.Balance)
}

func TestClientWithoutBodyOrOut(t *testing.T) {
	var ctype string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctype = r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	require.NoError(t, NewClient(srv.URL, time.Second).Do(context.Background(), http.MethodGet, "/", nil, nil))
	assert.Empty(t, ctype, "a request without a body sends no Content-Type")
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
	require.True(t, ok, "conflict is a refusal: %v", err)
	assert.Equal(t, 409, r.Status)
	assert.Equal(t, "Conflict", r.Code)
	assert.Equal(t, "already credited", r.Message)
	assert.ErrorContains(t, err, "409 Conflict: already credited")

	r, ok = AsRefused(do("/plain404"))
	require.True(t, ok, "plain 404 is a refusal")
	assert.Empty(t, r.Code)
	assert.Equal(t, "404 page not found", r.Message)

	for path, want := range map[string]string{
		"/bad-gateway": "502 upstream down",
		"/internal":    "500 Failure: internal error",
		"/garbage":     "decode answer",
		"/slow":        "Client.Timeout",
	} {
		err := do(path)
		assert.ErrorContains(t, err, want, path)
		_, refused := AsRefused(err)
		assert.False(t, refused, "%s: an unknown outcome, not a refusal", path)
	}

	srv.Close()
	err = do("/conflict")
	require.Error(t, err, "a connection error")
	_, refused := AsRefused(err)
	assert.False(t, refused, "a connection error is not a refusal")
}
