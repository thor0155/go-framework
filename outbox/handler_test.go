package outbox

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakePub struct {
	sent     []string
	failAt   int // the publish call (1-based) that fails; 0 never
	calls    int
	flushErr error
}

func (p *fakePub) Publish(subject string, _ []byte) error {
	p.calls++
	if p.calls == p.failAt {
		return errors.New("publish down")
	}
	p.sent = append(p.sent, subject)
	return nil
}

func (p *fakePub) FlushTimeout(time.Duration) error { return p.flushErr }

func msgs(topics ...string) []*Message {
	var out []*Message
	for i, t := range topics {
		out = append(out, &Message{ID: uint64(i + 1), Topic: t, Payload: []byte(t)})
	}
	return out
}

func TestNATSHandler(t *testing.T) {
	cases := map[string]struct {
		pub     Publisher
		want    int
		wantErr bool
	}{
		"all sent":             {&fakePub{}, 3, false},
		"second publish fails": {&fakePub{failAt: 2}, 1, true},
		"first publish fails":  {&fakePub{failAt: 1}, 0, true},
		"flush fails":          {&fakePub{flushErr: errors.New("timeout")}, 0, true},
		"not connected":        {nil, 0, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := NATSHandler(func() Publisher { return c.pub }, 0)
			n, err := h.Handle(context.Background(), msgs("a", "b", "c"))
			if n != c.want || (err != nil) != c.wantErr {
				t.Fatalf("n=%d err=%v, want n=%d error=%v", n, err, c.want, c.wantErr)
			}
		})
	}
}
