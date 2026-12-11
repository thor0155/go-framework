package errorx

var (
	FailureError         = NewCodeError(ErrorCodeFailure, "failure")
	InvalidRequestError  = NewCodeError(ErrorCodeInvalidRequest, "invalid request")
	UnauthorizedError    = NewCodeError(ErrorCodeUnauthorized, "unauthorized")
	ForbiddenError       = NewCodeError(ErrorCodeForbidden, "forbidden")
	NotFoundError        = NewCodeError(ErrorCodeNotFound, "not found")
	ConflictError        = NewCodeError(ErrorCodeConflict, "conflict")
	TokenExpiredError    = NewCodeError(ErrorCodeTokenExpired, "token expired")
	InvalidTokenError    = NewCodeError(ErrorCodeInvalidToken, "invalid token")
	TooManyRequestsError = NewCodeError(ErrorCodeTooManyRequests, "too many requests")
)

// Errorf creates a code error with a custom, client-safe message.
func Errorf(code ErrorCode, msg string) error {
	return NewCodeError(code, msg)
}
