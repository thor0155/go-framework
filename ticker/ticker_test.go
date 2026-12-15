package ticker

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTicksUntilClosed(t *testing.T) {
	var n atomic.Int32
	l := New("test", 5*time.Millisecond, func(context.Context) { n.Add(1) })
	assert.Equal(t, "test", l.Name())
	done := make(chan struct{})
	go func() { l.Start(); close(done) }()

	require.Eventually(t, func() bool { return n.Load() >= 3 }, 2*time.Second, time.Millisecond, "three ticks")
	require.NoError(t, l.Close(context.Background()))
	require.Eventually(t, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}, time.Second, time.Millisecond, "Start returns after Close")
	after := n.Load()
	assert.Never(t, func() bool { return n.Load() != after }, 20*time.Millisecond, time.Millisecond, "no tick after Close")
	assert.NoError(t, l.Close(context.Background()), "Close is idempotent")
}

// Close waits for a running tick, whose context is cancelled.
func TestCloseWaitsForRunningTick(t *testing.T) {
	started := make(chan struct{})
	var cancelled atomic.Bool
	l := New("test", time.Millisecond, func(ctx context.Context) {
		select {
		case started <- struct{}{}:
		default:
			return
		}
		<-ctx.Done()
		time.Sleep(20 * time.Millisecond) // finishing up after cancel
		cancelled.Store(true)
	})
	go l.Start()
	<-started
	require.NoError(t, l.Close(context.Background()))
	assert.True(t, cancelled.Load(), "Close returns once the tick finished")
}

func TestCloseHonoursContext(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	l := New("test", time.Millisecond, func(context.Context) {
		select {
		case started <- struct{}{}:
			<-block // ignores cancellation
		default:
		}
	})
	go l.Start()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	assert.Error(t, l.Close(ctx), "a timeout while the tick is stuck")
	close(block)
}
