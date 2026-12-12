// Package httpx holds HTTP handler conventions for gin: the response
// envelope, error-code to status mapping, handler adapter, bearer-token and
// internal-token middleware, path parameters and Redis rate limiting; and
// Client, which calls another service's API that uses the same envelope.
package httpx

import (
	"net/http"

	"github.com/cockroachdb/errors"
	"github.com/gin-contrib/requestid"
	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
	"github.com/thor0155/go-framework/errorx"
)

type Page struct {
	Page  int   `json:"page"`
	Size  int   `json:"size"`
	Total int64 `json:"total"`
}

type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

// OK writes {"data": data} with status 200.
func OK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"data": data})
}

// Status writes {"data": data} with the given status.
func Status(c *gin.Context, status int, data any) {
	c.JSON(status, gin.H{"data": data})
}

// List writes {"data": items, "page": {...}}.
func List(c *gin.Context, items any, page Page) {
	c.JSON(http.StatusOK, gin.H{"data": items, "page": page})
}

var statusByCode = map[errorx.ErrorCode]int{
	errorx.ErrorCodeInvalidRequest:  http.StatusBadRequest,
	errorx.ErrorCodeUnauthorized:    http.StatusUnauthorized,
	errorx.ErrorCodeTokenExpired:    http.StatusUnauthorized,
	errorx.ErrorCodeInvalidToken:    http.StatusUnauthorized,
	errorx.ErrorCodeForbidden:       http.StatusForbidden,
	errorx.ErrorCodeNotFound:        http.StatusNotFound,
	errorx.ErrorCodeConflict:        http.StatusConflict,
	errorx.ErrorCodeTooManyRequests: http.StatusTooManyRequests,
}

// RegisterStatus maps an application error code to an HTTP status. Call it
// from an init function only: the map is not guarded for concurrent use.
// Codes never registered are treated as internal errors (500).
func RegisterStatus(code errorx.ErrorCode, status int) {
	statusByCode[code] = status
}

// Error writes the error envelope. Errors without a code are internal: the
// client gets a generic message and the real error goes to the request log.
func Error(c *gin.Context, err error) {
	var ve validator.ValidationErrors
	if errors.As(err, &ve) {
		err = errorx.Errorf(errorx.ErrorCodeInvalidRequest, validationMessage(ve))
	}

	status, code := StatusOf(c, err)
	msg := err.Error()
	if code == errorx.ErrorCodeFailure {
		msg = "internal error"
	}
	c.AbortWithStatusJSON(status, gin.H{"error": errorBody{
		Code:      code,
		Message:   msg,
		RequestID: requestid.Get(c),
	}})
}

// StatusOf maps err to its HTTP status and error code, for handlers that
// write their own body (e.g. a payment callback). An error without a known
// code is internal: 500 and Failure, and the error goes to the request log.
func StatusOf(c *gin.Context, err error) (int, errorx.ErrorCode) {
	code := errorx.GetCode(err)
	if status, ok := statusByCode[code]; ok {
		return status, code
	}
	_ = c.Error(err) // logged by the request logger with its stack
	return http.StatusInternalServerError, errorx.ErrorCodeFailure
}

func validationMessage(ve validator.ValidationErrors) string {
	if len(ve) == 0 {
		return "invalid request"
	}
	f := ve[0]
	return "invalid field " + f.Field() + " (" + f.Tag() + ")"
}

// Handle adapts a handler that returns an error into a gin.HandlerFunc.
func Handle(fn func(c *gin.Context) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := fn(c); err != nil {
			Error(c, err)
		}
	}
}

// Bind decodes the JSON body into req and runs `binding` validation.
func Bind(c *gin.Context, req any) error {
	if err := c.ShouldBindJSON(req); err != nil {
		var ve validator.ValidationErrors
		if errors.As(err, &ve) {
			return err
		}
		return errorx.InvalidRequestError
	}
	return nil
}

// BindQuery decodes query parameters into req and validates them.
func BindQuery(c *gin.Context, req any) error {
	if err := c.ShouldBindQuery(req); err != nil {
		var ve validator.ValidationErrors
		if errors.As(err, &ve) {
			return err
		}
		return errorx.InvalidRequestError
	}
	return nil
}

// PageQuery is embedded in list requests: ?page=1&size=20.
type PageQuery struct {
	Page int `form:"page"`
	Size int `form:"size"`
}

// Normalize clamps page >= 1 and 1 <= size <= 100 (default 20).
func (q *PageQuery) Normalize() {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.Size < 1 {
		q.Size = 20
	}
	if q.Size > 100 {
		q.Size = 100
	}
}

func (q PageQuery) Offset() int { return (q.Page - 1) * q.Size }
