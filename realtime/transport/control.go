package transport

import (
	"encoding/binary"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
)

// Control frames carry FlagControl and belong to the framework, not to the
// application: their Type is a ControlType, never handed to handlers.
type ControlType = MessageType

const (
	// ControlClose is the last frame the server writes on the primary stream
	// before it closes the connection. It carries the close code and reason
	// in-band, because a transport's own close signal may not reach the peer
	// intact (Chrome often reports a WebTransport session closed by
	// webtransport-go as "Connection lost", without the code).
	//
	// Payload: | code uint32 (big endian) | reason (UTF-8) |
	ControlClose ControlType = 1
)

// maxCloseReason bounds the reason carried by a close notice.
const maxCloseReason = 256

var ErrInvalidControl = errors.New("transport: invalid control frame")

// IsControl reports whether m is a framework control frame.
func IsControl(m Message) bool {
	return m.Flags&FlagControl != 0
}

// CloseNotice builds the ControlClose frame for code and reason. A reason
// longer than 256 bytes is truncated (at a UTF-8 boundary).
func CloseNotice(code CloseCode, reason string) Message {
	if len(reason) > maxCloseReason {
		reason = reason[:maxCloseReason]
		for !utf8.ValidString(reason) {
			reason = reason[:len(reason)-1]
		}
	}
	payload := make([]byte, 4+len(reason))
	binary.BigEndian.PutUint32(payload, uint32(code))
	copy(payload[4:], reason)
	return Message{Type: ControlClose, Flags: FlagControl, Payload: payload}
}

// DecodeCloseNotice parses a ControlClose frame.
func DecodeCloseNotice(m Message) (CloseCode, string, error) {
	if !IsControl(m) || m.Type != ControlClose || len(m.Payload) < 4 {
		return 0, "", ErrInvalidControl
	}
	return CloseCode(binary.BigEndian.Uint32(m.Payload)), string(m.Payload[4:]), nil
}
