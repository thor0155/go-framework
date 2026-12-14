package obj

import (
	"errors"
	"testing"

	"go.uber.org/zap"
)

func newTestLifecycle(t *testing.T) *Lifecycle {
	t.Helper()
	l, err := NewLifecycle(zap.NewNop(), NewManager(NewWorkTracker(), zap.NewNop(), NewShutdownEmitter()))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestRunReturnsTheShutdownError(t *testing.T) {
	l := newTestLifecycle(t)
	failed := errors.New("command failed")
	l.ShutdownWithError("exit", failed)
	if err := l.Run(); !errors.Is(err, failed) {
		t.Fatalf("Run = %v, want %v", err, failed)
	}
}

func TestRunWithoutAnError(t *testing.T) {
	l := newTestLifecycle(t)
	l.Shutdown("exit")
	if err := l.Run(); err != nil {
		t.Fatalf("Run = %v", err)
	}
}

func TestOnlyTheFirstShutdownCounts(t *testing.T) {
	l := newTestLifecycle(t)
	l.Shutdown("exit")
	l.ShutdownWithError("later", errors.New("ignored"))
	if err := l.Run(); err != nil {
		t.Fatalf("Run = %v", err)
	}
}
