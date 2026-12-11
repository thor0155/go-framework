package ticker

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestTicksUntilClosed(t *testing.T) {
	var n atomic.Int32
	l := New("test", 5*time.Millisecond, func(context.Context) { n.Add(1) })
	if l.Name() != "test" {
		t.Fatalf("name %q", l.Name())
	}
	done := make(chan struct{})
	go func() { l.Start(); close(done) }()

	deadline := time.Now().Add(2 * time.Second)
	for n.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("only %d ticks", n.Load())
		}
		time.Sleep(time.Millisecond)
	}
	if err := l.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Start did not return after Close")
	}
	after := n.Load()
	time.Sleep(20 * time.Millisecond)
	if n.Load() != after {
		t.Fatal("ticked after Close")
	}
	// Close is idempotent
	if err := l.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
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
	if err := l.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !cancelled.Load() {
		t.Fatal("Close returned before the tick finished")
	}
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
	if err := l.Close(ctx); err == nil {
		t.Fatal("want a timeout error while the tick is stuck")
	}
	close(block)
}
