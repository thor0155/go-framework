package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/thor0155/go-framework/authx"
	"github.com/thor0155/go-framework/errorx"
)

func TestPathUint64(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for path, want := range map[string]int{"/items/42": 200, "/items/x": 400, "/items/-1": 400} {
		r := gin.New()
		r.GET("/items/:id", Handle(func(c *gin.Context) error {
			id, err := PathUint64(c, "id")
			if err != nil {
				return err
			}
			if id != 42 {
				t.Errorf("id = %d", id)
			}
			c.Status(http.StatusOK)
			return nil
		}))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != want {
			t.Errorf("%s: %d, want %d (%s)", path, w.Code, want, w.Body)
		}
	}
}

func TestSetClaims(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	if _, err := SubjectID(c); errorx.GetCode(err) != errorx.ErrorCodeUnauthorized {
		t.Fatalf("without claims: %v", err)
	}
	SetClaims(c, &authx.Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: "7"}})
	if id, err := SubjectID(c); err != nil || id != 7 {
		t.Fatalf("id=%d err=%v", id, err)
	}
	SetClaims(c, &authx.Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: "x"}})
	if _, err := SubjectID(c); errorx.GetCode(err) != errorx.ErrorCodeInvalidToken {
		t.Fatalf("bad subject: %v", err)
	}
}
