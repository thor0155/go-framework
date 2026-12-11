// Package ticker runs a function periodically as a lifecycle server
// (obj.Server): Start blocks until Close.
package ticker

import (
	"context"
	"sync"
	"time"
)

type Loop struct {
	name     string
	interval time.Duration
	tick     func(ctx context.Context)

	ctx     context.Context
	cancel  context.CancelFunc
	once    sync.Once
	stopped chan struct{}
}

// New runs tick every interval. tick receives a context cancelled on Close.
func New(name string, interval time.Duration, tick func(ctx context.Context)) *Loop {
	ctx, cancel := context.WithCancel(context.Background())
	return &Loop{name: name, interval: interval, tick: tick, ctx: ctx, cancel: cancel, stopped: make(chan struct{})}
}

func (l *Loop) Name() string { return l.name }

func (l *Loop) Start() {
	defer close(l.stopped)
	t := time.NewTicker(l.interval)
	defer t.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-t.C:
			l.tick(l.ctx)
		}
	}
}

// Close stops the loop and waits for a running tick to finish.
func (l *Loop) Close(ctx context.Context) error {
	l.once.Do(l.cancel)
	select {
	case <-l.stopped:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
