package grpcx_test

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/errorx"
	"github.com/thor0155/go-framework/grpcx"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestToStatusError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code codes.Code
		ok   bool
	}{
		{"errorx code", errorx.NotFoundError, codes.NotFound, true},
		{"wrapped errorx code", errors.Wrap(errorx.ConflictError, "settle"), codes.FailedPrecondition, true},
		{"status passes through", status.Error(codes.Unavailable, "later"), codes.Unavailable, true},
		{"unregistered code", errorx.Errorf("Unknown", "x"), codes.Internal, false},
		{"plain error", errors.New("db"), codes.Internal, false},
		{"deadline", context.DeadlineExceeded, codes.DeadlineExceeded, true},
		{"wrapped deadline", errors.Wrap(context.DeadlineExceeded, "query"), codes.DeadlineExceeded, true},
		{"canceled", context.Canceled, codes.Canceled, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, ok := grpcx.ToStatusError(tc.err)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.code, status.Code(st))
		})
	}
	st, ok := grpcx.ToStatusError(nil)
	assert.NoError(t, st)
	assert.True(t, ok)
}

func TestFromStatusErrorRoundTrip(t *testing.T) {
	st, _ := grpcx.ToStatusError(errorx.Errorf(errorx.ErrorCodeInvalidRequest, "amount must be positive"))
	err := grpcx.FromStatusError("/svc/Call", st)
	r, ok := grpcx.AsRefused(err)
	require.True(t, ok)
	assert.Equal(t, codes.InvalidArgument, r.Status)
	assert.Equal(t, errorx.ErrorCodeInvalidRequest, r.ErrorCode)
	assert.Equal(t, "amount must be positive", r.Message)
}

func TestFromStatusErrorWithoutErrorInfo(t *testing.T) {
	r, ok := grpcx.AsRefused(grpcx.FromStatusError("/svc/Call", status.Error(codes.AlreadyExists, "dup")))
	require.True(t, ok)
	assert.Equal(t, errorx.ErrorCodeConflict, r.ErrorCode)
}

func TestFromStatusErrorUnknownOutcome(t *testing.T) {
	for _, c := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.Internal, codes.Unknown, codes.Canceled} {
		err := grpcx.FromStatusError("/svc/Call", status.Error(c, "x"))
		_, refused := grpcx.AsRefused(err)
		assert.False(t, refused, c.String())
		assert.Equal(t, c, status.Code(err), "the status is still readable")
		assert.Contains(t, err.Error(), "/svc/Call")
	}
	assert.NoError(t, grpcx.FromStatusError("/svc/Call", nil))
}
