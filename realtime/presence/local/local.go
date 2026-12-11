// Package local is an in-memory presence store for single-node deployments and tests.
package local

import (
	"context"
	"sync"

	"github.com/thor0155/go-framework/realtime/presence"
)

const Name = "local"

type Presence struct {
	mu     sync.RWMutex
	groups map[string]map[string]presence.Member
	users  map[string]map[string]presence.Member
}

var _ presence.Presence = (*Presence)(nil)

func New() *Presence {
	return &Presence{
		groups: make(map[string]map[string]presence.Member),
		users:  make(map[string]map[string]presence.Member),
	}
}

func (p *Presence) Name() string { return Name }

func (p *Presence) Start(context.Context, string) error { return nil }

func (p *Presence) Open(context.Context) error { return nil }

func (p *Presence) JoinGroup(_ context.Context, group string, m presence.Member) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	put(p.groups, group, m)
	return nil
}

func (p *Presence) LeaveGroup(_ context.Context, group string, sessionID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	del(p.groups, group, sessionID)
	return nil
}

func (p *Presence) GroupMembers(_ context.Context, group string) ([]presence.Member, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return list(p.groups[group]), nil
}

func (p *Presence) Bind(_ context.Context, m presence.Member) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	put(p.users, m.Identity, m)
	return nil
}

func (p *Presence) Unbind(_ context.Context, identity string, sessionID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	del(p.users, identity, sessionID)
	return nil
}

func (p *Presence) Sessions(_ context.Context, identity string) ([]presence.Member, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return list(p.users[identity]), nil
}

func (p *Presence) Close(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	clear(p.groups)
	clear(p.users)
	return nil
}

func put(m map[string]map[string]presence.Member, key string, v presence.Member) {
	inner, ok := m[key]
	if !ok {
		inner = make(map[string]presence.Member)
		m[key] = inner
	}
	inner[v.SessionID] = v
}

func del(m map[string]map[string]presence.Member, key, sessionID string) {
	if inner, ok := m[key]; ok {
		delete(inner, sessionID)
		if len(inner) == 0 {
			delete(m, key)
		}
	}
}

func list(inner map[string]presence.Member) []presence.Member {
	out := make([]presence.Member, 0, len(inner))
	for _, v := range inner {
		out = append(out, v)
	}
	return out
}
