package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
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
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "NotFound", body["error"]["code"])

	// wrapped code errors keep their code
	w, body = run(t, Handle(func(*gin.Context) error { return errors.Wrap(errorx.InvalidTokenError, "ctx") }), nil)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Equal(t, "InvalidToken", body["error"]["code"])

	// application codes map once registered
	RegisterStatus("TestLocked", http.StatusLocked)
	w, body = run(t, Handle(func(*gin.Context) error { return errorx.Errorf("TestLocked", "locked") }), nil)
	assert.Equal(t, http.StatusLocked, w.Code)
	assert.Equal(t, "TestLocked", body["error"]["code"])

	// internal errors are hidden from the client
	w, body = run(t, Handle(func(*gin.Context) error { return errors.New("db password is hunter2") }), nil)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Equal(t, "internal error", body["error"]["message"])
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
	w, _ := run(t, chain("s3cret"), map[string]string{InternalTokenHeader: "s3cret"})
	assert.Equal(t, http.StatusNoContent, w.Code, "valid token")
	w, _ = run(t, chain("s3cret"), map[string]string{InternalTokenHeader: "nope"})
	assert.Equal(t, http.StatusForbidden, w.Code, "wrong token")
	w, _ = run(t, chain(""), map[string]string{InternalTokenHeader: ""})
	assert.Equal(t, http.StatusForbidden, w.Code, "an empty configured token rejects")
}

func TestPageQueryNormalize(t *testing.T) {
	q := PageQuery{Page: 0, Size: 1000}
	q.Normalize()
	assert.Equal(t, PageQuery{Page: 1, Size: 100}, q)
	assert.Equal(t, 0, q.Offset())

	q = PageQuery{Page: 3, Size: 0}
	q.Normalize()
	assert.Equal(t, 20, q.Size)
	assert.Equal(t, 40, q.Offset())
}
