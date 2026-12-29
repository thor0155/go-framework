package grpcx

import (
	"context"
	"fmt"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/errorx"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrorDomain is the ErrorInfo domain of statuses that carry an errorx code.
const ErrorDomain = "errorx"

var grpcByCode = map[errorx.ErrorCode]codes.Code{
	errorx.ErrorCodeInvalidRequest:  codes.InvalidArgument,
	errorx.ErrorCodeUnauthorized:    codes.Unauthenticated,
	errorx.ErrorCodeTokenExpired:    codes.Unauthenticated,
	errorx.ErrorCodeInvalidToken:    codes.Unauthenticated,
	errorx.ErrorCodeForbidden:       codes.PermissionDenied,
	errorx.ErrorCodeNotFound:        codes.NotFound,
	errorx.ErrorCodeConflict:        codes.FailedPrecondition,
	errorx.ErrorCodeTooManyRequests: codes.ResourceExhausted,
}

// RegisterCode maps an application error code to a gRPC code, as
// httpx.RegisterStatus does to an HTTP status. Call it from an init function
// only: the map is not guarded for concurrent use. Codes never registered
// are treated as internal errors.
func RegisterCode(code errorx.ErrorCode, c codes.Code) {
	grpcByCode[code] = c
}

// ToStatusError turns err into a status error. An error that already is a status
// passes through; an error with a registered errorx code becomes that code's
// gRPC code, with the errorx code in an ErrorInfo detail (reason) and the
// error's message; any other error is internal (ok is false): the caller
// gets codes.Internal and "internal error", and the caller of ToStatusError logs
// err. A context's error (the call's deadline passed, or the caller went away)
// becomes DeadlineExceeded or Canceled: nothing went wrong in the server.
func ToStatusError(err error) (st error, ok bool) {
	if err == nil {
		return nil, true
	}
	if s, isStatus := status.FromError(err); isStatus && s.Code() != codes.Unknown {
		return s.Err(), true
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return status.FromContextError(err).Err(), true
	}
	code := errorx.GetCode(err)
	c, known := grpcByCode[code]
	if !known {
		return status.Error(codes.Internal, "internal error"), false
	}
	s, derr := status.New(c, err.Error()).WithDetails(&errdetails.ErrorInfo{Reason: code, Domain: ErrorDomain})
	if derr != nil {
		return status.Error(c, err.Error()), true
	}
	return s.Err(), true
}

// Refused is a status that says the server did not apply the call: retrying
// the same call gets the same answer. It is an errorx.CodeError, so
// errorx.GetCode reads the server's errorx code.
type Refused struct {
	Status    codes.Code
	ErrorCode errorx.ErrorCode // the server's errorx code, or one derived from Status
	Message   string
}

var _ errorx.CodeError = (*Refused)(nil)

func (e *Refused) Error() string {
	return fmt.Sprintf("refused: %s %s: %s", e.Status, e.ErrorCode, e.Message)
}

// Code implements errorx.CodeError.
func (e *Refused) Code() errorx.ErrorCode { return e.ErrorCode }

// GRPCStatus lets a server pass a refusal it got on to its own caller.
func (e *Refused) GRPCStatus() *status.Status {
	s, err := status.New(e.Status, e.Message).WithDetails(&errdetails.ErrorInfo{Reason: e.ErrorCode, Domain: ErrorDomain})
	if err != nil {
		return status.New(e.Status, e.Message)
	}
	return s
}

// AsRefused returns the refusal err carries, if it is one.
func AsRefused(err error) (*Refused, bool) {
	var r *Refused
	ok := errors.As(err, &r)
	return r, ok
}

// refusedCodes are the codes of an answer the server gave without applying
// the call. Any other code (Unavailable, DeadlineExceeded, Internal, Unknown,
// Canceled, ...) leaves the outcome unknown.
var refusedCodes = map[codes.Code]errorx.ErrorCode{
	codes.InvalidArgument:    errorx.ErrorCodeInvalidRequest,
	codes.OutOfRange:         errorx.ErrorCodeInvalidRequest,
	codes.Unauthenticated:    errorx.ErrorCodeUnauthorized,
	codes.PermissionDenied:   errorx.ErrorCodeForbidden,
	codes.NotFound:           errorx.ErrorCodeNotFound,
	codes.AlreadyExists:      errorx.ErrorCodeConflict,
	codes.FailedPrecondition: errorx.ErrorCodeConflict,
	codes.Aborted:            errorx.ErrorCodeConflict,
	codes.ResourceExhausted:  errorx.ErrorCodeTooManyRequests,
	codes.Unimplemented:      errorx.ErrorCodeFailure,
}

// FromStatusError turns a call's error into a *Refused when the server refused
// the call, keeping the errorx code of its ErrorInfo (or one derived from
// the gRPC code); any other error is an unknown outcome: the call may or may
// not have been applied, so the caller retries it idempotently or
// compensates. It is returned wrapped with the method, and status.FromError
// still reads it.
func FromStatusError(method string, err error) error {
	if err == nil {
		return nil
	}
	s, ok := status.FromError(err)
	if !ok {
		return errors.Wrap(err, method)
	}
	derived, refused := refusedCodes[s.Code()]
	if !refused {
		return errors.Wrap(err, method)
	}
	r := &Refused{Status: s.Code(), ErrorCode: derived, Message: s.Message()}
	for _, d := range s.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok && info.GetDomain() == ErrorDomain && info.GetReason() != "" {
			r.ErrorCode = info.GetReason()
			break
		}
	}
	return r
}
