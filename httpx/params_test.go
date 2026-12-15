package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
			assert.EqualValues(t, 42, id)
			c.Status(http.StatusOK)
			return nil
		}))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, want, w.Code, "%s: %s", path, w.Body)
	}
}

func TestSetClaims(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	_, err := SubjectID(c)
	assert.Equal(t, errorx.ErrorCodeUnauthorized, errorx.GetCode(err), "without claims")

	SetClaims(c, &authx.Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: "7"}})
	id, err := SubjectID(c)
	require.NoError(t, err)
	assert.EqualValues(t, 7, id)

	SetClaims(c, &authx.Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: "x"}})
	_, err = SubjectID(c)
	assert.Equal(t, errorx.ErrorCodeInvalidToken, errorx.GetCode(err), "a subject that is not a number")
}
