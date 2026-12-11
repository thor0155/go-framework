package transport

import (
	"encoding/binary"
	"io"

	"github.com/cockroachdb/errors"
)

// Frame layout (big endian), shared by every transport so clients can reuse one codec:
//
//	| magic uint16 | version uint8 | type uint8 | flags uint8 | length uint32 | payload |
const (
	HeaderSize        = 9
	Magic      uint16 = 0x5754
	Version    uint8  = 1
)

type FrameFlags = byte

const (
	FlagNone       FrameFlags = 0
	FlagCompressed FrameFlags = 1 << (iota - 1)
	FlagEncrypted
	FlagFragment
	// FlagControl marks a framework control frame (see ControlType).
	FlagControl
)

var (
	ErrInvalidHeader  = errors.New("transport: invalid frame header")
	ErrFrameTooLarge  = errors.New("transport: frame too large")
	ErrInvalidVersion = errors.New("transport: unsupported frame version")
)

type Header struct {
	Magic   uint16
	Version byte
	Type    MessageType
	Flags   FrameFlags
	Length  uint32
}

func (h *Header) put(buf []byte) {
	binary.BigEndian.PutUint16(buf[0:2], h.Magic)
	buf[2] = h.Version
	buf[3] = h.Type
	buf[4] = h.Flags
	binary.BigEndian.PutUint32(buf[5:9], h.Length)
}

func DecodeHeader(buf []byte) (Header, error) {
	if len(buf) < HeaderSize {
		return Header{}, ErrInvalidHeader
	}
	h := Header{
		Magic:   binary.BigEndian.Uint16(buf[0:2]),
		Version: buf[2],
		Type:    buf[3],
		Flags:   buf[4],
		Length:  binary.BigEndian.Uint32(buf[5:9]),
	}
	if h.Magic != Magic {
		return Header{}, ErrInvalidHeader
	}
	if h.Version != Version {
		return Header{}, ErrInvalidVersion
	}
	return h, nil
}

// EncodeFrame returns header+payload in a single buffer.
func EncodeFrame(m Message) []byte {
	buf := make([]byte, HeaderSize+len(m.Payload))
	h := Header{Magic: Magic, Version: Version, Type: m.Type, Flags: m.Flags, Length: uint32(len(m.Payload))}
	h.put(buf)
	copy(buf[HeaderSize:], m.Payload)
	return buf
}

// DecodeFrame parses a complete frame held in one buffer (message-oriented transports).
func DecodeFrame(buf []byte, maxPayload int) (Message, error) {
	h, err := DecodeHeader(buf)
	if err != nil {
		return Message{}, err
	}
	if maxPayload > 0 && int(h.Length) > maxPayload {
		return Message{}, ErrFrameTooLarge
	}
	if int(h.Length) != len(buf)-HeaderSize {
		return Message{}, errors.Wrapf(ErrInvalidHeader, "length %d mismatch body %d", h.Length, len(buf)-HeaderSize)
	}
	var payload []byte
	if h.Length > 0 {
		payload = buf[HeaderSize:]
	}
	return Message{Type: h.Type, Flags: h.Flags, Payload: payload}, nil
}

// WriteFrame writes one frame to a byte stream with a single Write call.
func WriteFrame(w io.Writer, m Message) error {
	_, err := w.Write(EncodeFrame(m))
	return err
}

// ReadFrame reads one frame from a byte stream (stream-oriented transports).
func ReadFrame(r io.Reader, maxPayload int) (Message, error) {
	var hb [HeaderSize]byte
	if _, err := io.ReadFull(r, hb[:]); err != nil {
		return Message{}, err
	}
	h, err := DecodeHeader(hb[:])
	if err != nil {
		return Message{}, err
	}
	if maxPayload > 0 && int(h.Length) > maxPayload {
		return Message{}, ErrFrameTooLarge
	}
	m := Message{Type: h.Type, Flags: h.Flags}
	if h.Length > 0 {
		m.Payload = make([]byte, h.Length)
		if _, err := io.ReadFull(r, m.Payload); err != nil {
			return Message{}, err
		}
	}
	return m, nil
}
