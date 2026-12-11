package transport

import (
	"github.com/cockroachdb/errors"
)

// DatagramHeaderSize is the size of the datagram header: the message type.
//
// Datagram layout:
//
//	+--------+----------------+
//	| type:1 | payload:N      |
//	+--------+----------------+
//
// A datagram is self-delimiting (one datagram = one message), so unlike a
// stream frame it carries no magic, version or length.
const DatagramHeaderSize = 1

// MaxDatagramPayload is the largest datagram payload in bytes, without the
// header. It is a protocol constant, not a setting: a datagram must fit in one
// QUIC packet, and the internet only guarantees a 1200-byte UDP payload. After
// the QUIC header, AEAD tag, DATAGRAM frame and WebTransport session id, about
// 1150 bytes remain, so 1024 fits on every path. Raising it would make sends
// fail on paths with a smaller MTU.
const MaxDatagramPayload = 1024

var (
	// ErrDatagramTooLarge is returned when a datagram exceeds the transport limit.
	ErrDatagramTooLarge = errors.New("transport: datagram too large")
	// ErrDatagramMalformed is returned for a datagram without a header.
	ErrDatagramMalformed = errors.New("transport: malformed datagram")
)

// EncodeDatagram serialises a message into one datagram.
func EncodeDatagram(m Message) []byte {
	buf := make([]byte, DatagramHeaderSize+len(m.Payload))
	buf[0] = m.Type
	copy(buf[DatagramHeaderSize:], m.Payload)
	return buf
}

// DecodeDatagram parses one datagram. maxPayload <= 0 disables the size check.
func DecodeDatagram(b []byte, maxPayload int) (Message, error) {
	if len(b) < DatagramHeaderSize {
		return Message{}, ErrDatagramMalformed
	}
	payload := b[DatagramHeaderSize:]
	if maxPayload > 0 && len(payload) > maxPayload {
		return Message{}, ErrDatagramTooLarge
	}
	return Message{Type: b[0], Payload: payload}, nil
}
