// Package realtime is a transport-agnostic realtime messaging framework.
//
// Layout:
//   - transport/  : network transports (webtransport, websocket) behind one interface
//   - broker/     : cross-node pub/sub (local, redis, nats)
//   - presence/   : cluster-wide online/group membership (local, redis)
//   - this package: Session, Stream, Router/Context, Hub and Server
//
// See README.md (English) and README.zh-TW.md (繁體中文) for an overview.
//
// Hub is usable on its own (e.g. from HTTP handlers or workers) to push
// messages to sessions on any node; Server only hosts connections.
package realtime

import (
	"fmt"

	"github.com/cockroachdb/errors"
	"github.com/thor0155/go-framework/realtime/transport"
)

type (
	MessageType = transport.MessageType
	StreamID    = transport.StreamID
	CloseCode   = transport.CloseCode
)

const PrimaryStream = transport.PrimaryStream

const (
	CloseNormal      = transport.CloseNormal
	CloseMaintenance = transport.CloseMaintenance
	CloseIllegal     = transport.CloseIllegal
)

// Capability describes optional features of a session's transport.
type Capability uint32

const (
	// CapMultiStream: the session can use logical streams other than PrimaryStream.
	CapMultiStream Capability = 1 << iota
	// CapDatagram: the session can exchange unreliable datagrams (SendDatagram, Router.OnDatagram).
	CapDatagram
)

var (
	ErrSessionClosed     = errors.New("realtime: session closed")
	ErrStreamClosed      = errors.New("realtime: stream closed")
	ErrSendQueueFull     = errors.New("realtime: send queue full")
	ErrStreamUnsupported = errors.New("realtime: transport does not support multiple streams")
	ErrStreamNotFound    = errors.New("realtime: stream not found")
	ErrStreamExists      = errors.New("realtime: stream already exists")
	ErrTooManyStreams    = errors.New("realtime: too many streams")
	ErrNotLocalSession   = errors.New("realtime: session is not hosted by this node")

	ErrDatagramUnsupported = errors.New("realtime: transport does not support datagrams")
	// ErrDatagramTooLarge is transport.ErrDatagramTooLarge, so errors.Is matches either.
	ErrDatagramTooLarge = transport.ErrDatagramTooLarge
)

// terminateError marks a handler error that must close the session.
type terminateError struct{ error }

func (e *terminateError) Unwrap() error { return e.error }

func (e *terminateError) Format(s fmt.State, v rune) { errors.FormatError(e, s, v) }

// Terminate wraps err so that returning it from a handler closes the session.
func Terminate(err error) error {
	if err == nil {
		return nil
	}
	return &terminateError{err}
}

// IsTerminate reports whether err was produced by Terminate.
func IsTerminate(err error) bool {
	return errors.HasType(err, (*terminateError)(nil))
}

// DisconnectCause tells why a session ended.
type DisconnectCause uint8

const (
	// DisconnectRemote: the client closed the connection or it was lost.
	DisconnectRemote DisconnectCause = iota + 1
	// DisconnectClosed: the application called Session.Close or CloseWithCode.
	DisconnectClosed
	// DisconnectKicked: Hub.Kick, from any node.
	DisconnectKicked
	// DisconnectTerminated: a handler returned a Terminate error.
	DisconnectTerminated
	// DisconnectRejected: the handshake (OnConnected) failed or timed out.
	DisconnectRejected
	// DisconnectShutdown: the server is shutting down.
	DisconnectShutdown
)

func (c DisconnectCause) String() string {
	switch c {
	case DisconnectRemote:
		return "remote"
	case DisconnectClosed:
		return "closed"
	case DisconnectKicked:
		return "kicked"
	case DisconnectTerminated:
		return "terminated"
	case DisconnectRejected:
		return "rejected"
	case DisconnectShutdown:
		return "shutdown"
	default:
		return fmt.Sprintf("DisconnectCause(%d)", uint8(c))
	}
}

// DisconnectReason describes how a session ended. The first cause wins: a
// kicked session reports DisconnectKicked even though its connection then
// closes.
type DisconnectReason struct {
	Cause DisconnectCause
	// Code is the close code the server sent. It is unset for DisconnectRemote.
	Code CloseCode
	// Message is the close reason text: the Kick reason, the reason passed to
	// Close, or a framework message such as "server shutting down".
	Message string
	// Err is the read error that ended the connection, for DisconnectRemote.
	// It is nil for an orderly close or an expected disconnect.
	Err error
}

// Fallback decides what happens when a hub delivery targets a stream the
// receiving session does not have (e.g. a WebSocket session).
type Fallback uint8

const (
	// FallbackPrimary delivers on PrimaryStream instead.
	FallbackPrimary Fallback = iota
	// FallbackDrop discards the message for that session.
	FallbackDrop
)

var errUnsupported = errors.New("realtime: unsupported driver")
