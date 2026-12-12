package httpx

import (
	"crypto/subtle"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/thor0155/go-framework/authx"
	"github.com/thor0155/go-framework/errorx"
)

const claimsKey = "httpx.claims"

// RequireAuth verifies the bearer token and stores its claims in the context.
func RequireAuth(v *authx.Verifier) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		if !ok || raw == "" {
			Error(c, errorx.UnauthorizedError)
			return
		}
		claims, err := v.Verify(c.Request.Context(), raw)
		if err != nil {
			Error(c, err)
			return
		}
		SetClaims(c, claims)
		c.Next()
	}
}

// SetClaims stores verified claims in the context, for an auth middleware
// other than RequireAuth; Claims, SubjectID and BySubject then read them.
func SetClaims(c *gin.Context, claims *authx.Claims) {
	c.Set(claimsKey, claims)
}

// Claims returns the verified claims set by RequireAuth or SetClaims.
func Claims(c *gin.Context) *authx.Claims {
	v, _ := c.Get(claimsKey)
	claims, _ := v.(*authx.Claims)
	return claims
}

// SubjectID returns the authenticated subject id, or an Unauthorized error.
func SubjectID(c *gin.Context) (uint64, error) {
	claims := Claims(c)
	if claims == nil {
		return 0, errorx.UnauthorizedError
	}
	id, err := claims.SubjectID()
	if err != nil {
		return 0, errorx.InvalidTokenError
	}
	return id, nil
}

// InternalTokenHeader carries the shared secret of service-to-service calls.
const InternalTokenHeader = "X-Internal-Token"

// RequireInternalToken guards /internal routes with a shared secret, compared
// in constant time. An empty configured token rejects every request.
func RequireInternalToken(token string) gin.HandlerFunc {
	want := []byte(token)
	return func(c *gin.Context) {
		got := []byte(c.GetHeader(InternalTokenHeader))
		if len(want) == 0 || subtle.ConstantTimeCompare(got, want) != 1 {
			Error(c, errorx.ForbiddenError)
			return
		}
		c.Next()
	}
}
