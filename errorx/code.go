package errorx

type ErrorCode = string

// Generic error codes. Clients branch on the code, never on the message.
// Applications add their own codes as plain ErrorCode constants (and map
// them to an HTTP status with httpx.RegisterStatus).
const (
	ErrorCodeFailure         ErrorCode = "Failure"
	ErrorCodeInvalidRequest  ErrorCode = "InvalidRequest"
	ErrorCodeUnauthorized    ErrorCode = "Unauthorized"
	ErrorCodeForbidden       ErrorCode = "Forbidden"
	ErrorCodeNotFound        ErrorCode = "NotFound"
	ErrorCodeConflict        ErrorCode = "Conflict"
	ErrorCodeTokenExpired    ErrorCode = "TokenExpired"
	ErrorCodeInvalidToken    ErrorCode = "InvalidToken"
	ErrorCodeTooManyRequests ErrorCode = "TooManyRequests"
)
