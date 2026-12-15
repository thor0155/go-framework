package obj

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func newTestLifecycle(t *testing.T) *Lifecycle {
	t.Helper()
	l, err := NewLifecycle(zap.NewNop(), NewManager(NewWorkTracker(), zap.NewNop(), NewShutdownEmitter()))
	require.NoError(t, err)
	return l
}

func TestRunReturnsTheShutdownError(t *testing.T) {
	l := newTestLifecycle(t)
	failed := errors.New("command failed")
	l.ShutdownWithError("exit", failed)
	assert.ErrorIs(t, l.Run(), failed)
}

func TestRunWithoutAnError(t *testing.T) {
	l := newTestLifecycle(t)
	l.Shutdown("exit")
	assert.NoError(t, l.Run())
}

func TestOnlyTheFirstShutdownCounts(t *testing.T) {
	l := newTestLifecycle(t)
	l.Shutdown("exit")
	l.ShutdownWithError("later", errors.New("ignored"))
	assert.NoError(t, l.Run())
}
