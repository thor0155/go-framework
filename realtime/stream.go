package realtime

import (
	"sync"
	"time"

	"github.com/thor0155/go-framework/realtime/transport"
	"go.uber.org/zap"
)

// Stream is one logical stream of a session.
type Stream interface {
	ID() StreamID
	// Send queues a message; it fails fast with ErrSendQueueFull instead of blocking.
	Send(t MessageType, payload []byte) error
	// SendSync writes the message immediately, bypassing the queue.
	SendSync(t MessageType, payload []byte) error
	// Close drains queued messages and closes the stream. Closing the primary
	// stream closes the session.
	Close() error
	Done() <-chan struct{}
}

type stream struct {
	id     StreamID
	ms     transport.MessageStream
	sess   *session
	logger *zap.Logger

	mu     sync.RWMutex // guards closed + queue close
	closed bool
	queue  chan transport.Message

	writeMu    sync.Mutex // serialises writes to ms
	writerDone chan struct{}
	done       chan struct{}
	closeOnce  sync.Once
}

var _ Stream = (*stream)(nil)

func newStream(id StreamID, ms transport.MessageStream, s *session, queueSize int) *stream {
	return &stream{
		id:         id,
		ms:         ms,
		sess:       s,
		logger:     s.logger,
		queue:      make(chan transport.Message, queueSize),
		writerDone: make(chan struct{}),
		done:       make(chan struct{}),
	}
}

func (st *stream) ID() StreamID          { return st.id }
func (st *stream) Done() <-chan struct{} { return st.done }

func (st *stream) Send(t MessageType, payload []byte) error {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return ErrStreamClosed
	}
	select {
	case st.queue <- transport.Message{Type: t, Payload: payload}:
		return nil
	default:
		return ErrSendQueueFull
	}
}

func (st *stream) SendSync(t MessageType, payload []byte) error {
	st.mu.RLock()
	closed := st.closed
	st.mu.RUnlock()
	if closed {
		return ErrStreamClosed
	}
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	return st.ms.WriteMessage(transport.Message{Type: t, Payload: payload})
}

func (st *stream) Close() error {
	if st.id == PrimaryStream {
		st.sess.Close("primary stream closed")
		return nil
	}
	st.sess.removeStream(st.id)
	st.close(st.sess.cfg.CloseTimeout, true)
	return nil
}

// writeLoop drains the queue until it is closed.
func (st *stream) writeLoop() {
	defer close(st.writerDone)
	for m := range st.queue {
		st.writeMu.Lock()
		err := st.ms.WriteMessage(m)
		st.writeMu.Unlock()
		if err != nil {
			if !transport.IsClosed(err) {
				st.logger.Warn("stream write failed",
					zap.String("session", st.sess.id), zap.Uint16("stream", st.id),
					zap.Uint8("type", m.Type), zap.Error(err))
			}
			// connection is broken: discard the rest, the read side will end the session
			for range st.queue {
			}
			return
		}
	}
}

// close stops accepting messages, waits up to drain for the queue to flush,
// then closes the underlying stream when closeUnderlying is set (the primary
// stream is closed together with the connection instead, so the close code
// reaches the peer).
func (st *stream) close(drain time.Duration, closeUnderlying bool) {
	st.closeOnce.Do(func() {
		st.mu.Lock()
		st.closed = true
		close(st.queue)
		st.mu.Unlock()

		select {
		case <-st.writerDone:
		case <-time.After(drain):
			st.logger.Debug("stream drain timeout", zap.String("session", st.sess.id), zap.Uint16("stream", st.id))
		}
		if closeUnderlying {
			_ = st.ms.Close()
		}
		close(st.done)
	})
}
