package realtime

import (
	"encoding/base64"

	"github.com/cockroachdb/errors"
	"github.com/vmihailenco/msgpack/v5"
)

type envelopeOp uint8

const (
	opDeliver envelopeOp = iota
	opKick
)

// envelope is what travels through the broker between nodes.
type envelope struct {
	Op       envelopeOp  `msgpack:"o"`
	Type     MessageType `msgpack:"t"`
	Stream   StreamID    `msgpack:"s"`
	Fallback Fallback    `msgpack:"f"`
	Exclude  []string    `msgpack:"x,omitempty"`
	Reason   string      `msgpack:"r,omitempty"`
	Payload  []byte      `msgpack:"p"`
}

func newEnvelope(t MessageType, payload []byte, opts []SendOption) *envelope {
	var o sendOptions
	for _, opt := range opts {
		opt(&o)
	}
	return &envelope{
		Op:       opDeliver,
		Type:     t,
		Stream:   o.stream,
		Fallback: o.fallback,
		Exclude:  o.exclude,
		Payload:  payload,
	}
}

func (e *envelope) excluded(sessionID string) bool {
	for _, id := range e.Exclude {
		if id == sessionID {
			return true
		}
	}
	return false
}

func encodeEnvelope(e *envelope) ([]byte, error) {
	b, err := msgpack.Marshal(e)
	return b, errors.WithStack(err)
}

func decodeEnvelope(b []byte) (*envelope, error) {
	var e envelope
	if err := msgpack.Unmarshal(b, &e); err != nil {
		return nil, errors.WithStack(err)
	}
	return &e, nil
}

// subjects builds broker subjects. Keys are base64url encoded so arbitrary
// group names / ids are safe for every broker backend.
type subjects struct{ prefix string }

func (s subjects) all() string              { return s.prefix + ".all" }
func (s subjects) group(name string) string { return s.prefix + ".group." + enc(name) }
func (s subjects) user(id string) string    { return s.prefix + ".user." + enc(id) }
func (s subjects) session(id string) string { return s.prefix + ".session." + enc(id) }

func enc(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
