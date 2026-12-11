// Package transport defines the contract between the realtime framework and a
// concrete network transport (WebTransport, WebSocket, ...).
//
// It is a leaf package: it must never import the realtime package, so that
// transport implementations can be added without import cycles.
package transport

import (
	"context"
	"net"

	"github.com/cockroachdb/errors"
)

// MessageType identifies the kind of payload carried by a message.
type MessageType = byte

// StreamID is a logical stream identifier. It is not the native stream id of
// the underlying protocol (e.g. QUIC assigns its own ids); each transport maps
// logical ids onto native streams.
type StreamID = uint16

// PrimaryStream is the stream every transport provides. It is established
// together with the connection, and closing it closes the whole connection.
const PrimaryStream StreamID = 0

// CloseCode is a transport-neutral application close code. Transports map it
// onto their own code space (WebTransport session error code, WebSocket 4000+).
type CloseCode uint32

const (
	CloseNormal CloseCode = iota
	CloseMaintenance
	CloseIllegal
)

var (
	// ErrClosed is returned (wrapped) by read/write when the peer or the local
	// side closed the stream in an expected way. Callers treat it as a normal end.
	ErrClosed = errors.New("transport: closed")
	// ErrStreamRejected is returned (wrapped) by AcceptStream when one incoming
	// stream was malformed; the connection itself is still usable.
	ErrStreamRejected = errors.New("transport: stream rejected")
)

// IsClosed reports whether err represents an expected close.
func IsClosed(err error) bool {
	return errors.Is(err, ErrClosed)
}

// Message is one complete application message.
type Message struct {
	Type    MessageType
	Flags   FrameFlags
	Payload []byte
}

// MessageStream reads and writes whole messages. Implementations do not need
// to be safe for concurrent writers; the framework serialises writes.
type MessageStream interface {
	ReadMessage() (Message, error)
	WriteMessage(m Message) error
	Close() error
}

// Conn is a connection with at least the primary stream.
type Conn interface {
	Primary() MessageStream
	Close(code CloseCode, reason string) error
	RemoteAddr() net.Addr
}

// MultiStreamConn is implemented by connections that support additional
// logical streams besides the primary one.
type MultiStreamConn interface {
	Conn
	// AcceptStream blocks until the peer opens a new stream and returns its logical id.
	AcceptStream(ctx context.Context) (StreamID, MessageStream, error)
	// OpenStream opens a new stream towards the peer with the given logical id.
	OpenStream(ctx context.Context, id StreamID) (MessageStream, error)
}

// DatagramConn is implemented by connections that can exchange unreliable,
// unordered datagrams alongside their streams (on the same connection).
type DatagramConn interface {
	Conn
	// SendDatagram sends one message as a datagram. It may block briefly when
	// the transport's own send queue is full; delivery is never guaranteed.
	SendDatagram(m Message) error
	// ReceiveDatagram blocks until a datagram arrives. Malformed or oversized
	// datagrams are dropped by the transport and never returned.
	ReceiveDatagram(ctx context.Context) (Message, error)
	// MaxDatagramPayload is the largest payload accepted by SendDatagram.
	MaxDatagramPayload() int
}

// ConnHandler is invoked for every accepted connection. It runs on its own
// goroutine and the connection is owned by the handler until it returns.
type ConnHandler func(ctx context.Context, conn Conn)

// Transport accepts connections.
type Transport interface {
	Name() string
	// Serve listens and blocks until Close is called or listening fails.
	Serve(handler ConnHandler) error
	// Close stops accepting new connections. Established connections are
	// closed by the framework.
	Close(ctx context.Context) error
}

// CertHashProvider is implemented by transports that can expose the SHA-256
// hash of their certificate (used by browsers for WebTransport cert pinning).
type CertHashProvider interface {
	CertHash() string
}
