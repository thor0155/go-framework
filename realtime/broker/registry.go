package broker

import (
	"context"
	"sync"
)

// Registry keeps subject -> handlers and is shared by broker implementations.
// OnFirst / OnLast let a backend subscribe or unsubscribe natively only when
// the first handler of a subject is added or the last one removed.
type Registry struct {
	mu       sync.RWMutex
	seq      uint64
	handlers map[string]map[uint64]Handler
}

func NewRegistry() *Registry {
	return &Registry{handlers: make(map[string]map[uint64]Handler)}
}

// Add registers h and reports whether it is the first handler of subject.
func (r *Registry) Add(subject string, h Handler) (id uint64, first bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	m, ok := r.handlers[subject]
	if !ok {
		m = make(map[uint64]Handler)
		r.handlers[subject] = m
	}
	m[r.seq] = h
	return r.seq, !ok
}

// Remove unregisters a handler and reports whether subject has no handlers left.
func (r *Registry) Remove(subject string, id uint64) (last bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.handlers[subject]
	if !ok {
		return false
	}
	if _, exists := m[id]; !exists {
		return false
	}
	delete(m, id)
	if len(m) == 0 {
		delete(r.handlers, subject)
		return true
	}
	return false
}

// Dispatch calls every handler of subject.
func (r *Registry) Dispatch(subject string, data []byte) {
	r.mu.RLock()
	m := r.handlers[subject]
	hs := make([]Handler, 0, len(m))
	for _, h := range m {
		hs = append(hs, h)
	}
	r.mu.RUnlock()
	for _, h := range hs {
		h(subject, data)
	}
}

// Subjects returns all subjects that currently have handlers.
func (r *Registry) Subjects() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.handlers))
	for s := range r.handlers {
		out = append(out, s)
	}
	return out
}

// Clear removes every handler.
func (r *Registry) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers = make(map[string]map[uint64]Handler)
}

// FuncSubscription adapts a function to Subscription; it runs at most once.
type FuncSubscription struct {
	once sync.Once
	fn   func(ctx context.Context) error
}

func NewFuncSubscription(fn func(ctx context.Context) error) *FuncSubscription {
	return &FuncSubscription{fn: fn}
}

func (s *FuncSubscription) Unsubscribe(ctx context.Context) error {
	var err error
	s.once.Do(func() { err = s.fn(ctx) })
	return err
}
