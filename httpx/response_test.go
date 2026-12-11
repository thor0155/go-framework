package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/thor0155/go-framework/errorx"
)

func run(t *testing.T, h gin.HandlerFunc, header map[string]string) (*httptest.ResponseRecorder, map[string]map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/", h)
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var body map[string]map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w, body
}

func TestErrorMapping(t *testing.T) {
	w, body := run(t, Handle(func(*gin.Context) error { return errorx.NotFoundError }), nil)
	if w.Code != http.StatusNotFound || body["error"]["code"] != "NotFound" {
		t.Fatalf("got %d %v", w.Code, body)
	}
	// wrapped code errors keep their code
	w, body = run(t, Handle(func(*gin.Context) error { return errors.Wrap(errorx.InvalidTokenError, "ctx") }), nil)
	if w.Code != http.StatusUnauthorized || body["error"]["code"] != "InvalidToken" {
		t.Fatalf("got %d %v", w.Code, body)
	}
	// application codes map once registered
	RegisterStatus("TestLocked", http.StatusLocked)
	w, body = run(t, Handle(func(*gin.Context) error { return errorx.Errorf("TestLocked", "locked") }), nil)
	if w.Code != http.StatusLocked || body["error"]["code"] != "TestLocked" {
		t.Fatalf("got %d %v", w.Code, body)
	}
	// internal errors are hidden from the client
	w, body = run(t, Handle(func(*gin.Context) error { return errors.New("db password is hunter2") }), nil)
	if w.Code != http.StatusInternalServerError || body["error"]["message"] != "internal error" {
		t.Fatalf("got %d %v", w.Code, body)
	}
}

func TestRequireInternalToken(t *testing.T) {
	ok := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	chain := func(token string) gin.HandlerFunc {
		mw := RequireInternalToken(token)
		return func(c *gin.Context) {
			mw(c)
			if !c.IsAborted() {
				ok(c)
			}
		}
	}
	if w, _ := run(t, chain("s3cret"), map[string]string{InternalTokenHeader: "s3cret"}); w.Code != http.StatusNoContent {
		t.Errorf("valid token: %d", w.Code)
	}
	if w, _ := run(t, chain("s3cret"), map[string]string{InternalTokenHeader: "nope"}); w.Code != http.StatusForbidden {
		t.Errorf("wrong token: %d", w.Code)
	}
	if w, _ := run(t, chain(""), map[string]string{InternalTokenHeader: ""}); w.Code != http.StatusForbidden {
		t.Errorf("empty configured token must reject: %d", w.Code)
	}
}

func TestPageQueryNormalize(t *testing.T) {
	q := PageQuery{Page: 0, Size: 1000}
	q.Normalize()
	if q.Page != 1 || q.Size != 100 || q.Offset() != 0 {
		t.Fatalf("%+v", q)
	}
	q = PageQuery{Page: 3, Size: 0}
	q.Normalize()
	if q.Size != 20 || q.Offset() != 40 {
		t.Fatalf("%+v", q)
	}
}
