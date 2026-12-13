// Package mq holds message queue connections managed by the lifecycle.
package mq

import (
	"context"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/thor0155/go-framework/obj"
	"go.uber.org/zap"
)

// Phase is the lifecycle phase of message queue components: initialised
// before (and closed after) the components that use them.
const Phase int = 1

type NatsMQ interface {
	obj.Component
	obj.Phaseable
	obj.Closeable
	// Conn returns the connection; nil before Init or when inactive.
	Conn() *nats.Conn
	// JetStream returns the JetStream context of the connection; nil before
	// Init or when inactive.
	JetStream() jetstream.JetStream
}

type natsMQ struct {
	name   string
	cfg    *NatsConfig
	logger *zap.Logger
	conn   *nats.Conn
	js     jetstream.JetStream
}

func NewNatsMQ(cfg *NatsConfig, logger *zap.Logger) NatsMQ {
	name := "nats"
	return &natsMQ{name: name, cfg: cfg, logger: logger.Named(name)}
}

func (n *natsMQ) Name() string     { return n.name }
func (n *natsMQ) Phase() int       { return Phase }
func (n *natsMQ) Active() bool     { return n.cfg.Active }
func (n *natsMQ) Conn() *nats.Conn { return n.conn }

func (n *natsMQ) JetStream() jetstream.JetStream { return n.js }

func (n *natsMQ) Init() error {
	if len(n.cfg.URLs) == 0 {
		return errors.New("nats: urls is empty")
	}
	opts := []nats.Option{
		nats.MaxReconnects(n.cfg.MaxReconnects),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			n.logger.Warn("disconnected", zap.Error(err))
		}),
		nats.ReconnectHandler(func(c *nats.Conn) {
			n.logger.Info("reconnected", zap.String("url", c.ConnectedUrlRedacted()))
		}),
		nats.ErrorHandler(func(_ *nats.Conn, sub *nats.Subscription, err error) {
			subject := ""
			if sub != nil {
				subject = sub.Subject
			}
			n.logger.Error("async error", zap.String("subject", subject), zap.Error(err))
		}),
	}
	if n.cfg.Name != "" {
		opts = append(opts, nats.Name(n.cfg.Name))
	}
	if n.cfg.Username != "" {
		opts = append(opts, nats.UserInfo(n.cfg.Username, n.cfg.Password))
	}
	if n.cfg.Token != "" {
		opts = append(opts, nats.Token(n.cfg.Token))
	}
	if n.cfg.ReconnectWait > 0 {
		opts = append(opts, nats.ReconnectWait(n.cfg.ReconnectWait))
	}
	if n.cfg.ConnectTimeout > 0 {
		opts = append(opts, nats.Timeout(n.cfg.ConnectTimeout))
	}
	if n.cfg.DrainTimeout > 0 {
		opts = append(opts, nats.DrainTimeout(n.cfg.DrainTimeout))
	}

	conn, err := nats.Connect(strings.Join(n.cfg.URLs, ","), opts...)
	if err != nil {
		return errors.WithStack(err)
	}
	js, err := jetstream.New(conn)
	if err != nil {
		conn.Close()
		return errors.WithStack(err)
	}
	if err := n.ensureStreams(js); err != nil {
		conn.Close()
		return err
	}
	n.conn, n.js = conn, js
	n.logger.Info("connected", zap.String("url", conn.ConnectedUrlRedacted()))
	return nil
}

// ensureStreams creates the configured streams, or updates them to the
// configuration. It needs a server with JetStream enabled.
func (n *natsMQ) ensureStreams(js jetstream.JetStream) error {
	for _, sc := range n.cfg.Streams {
		ctx, cancel := context.WithTimeout(context.Background(), n.cfg.ConnectTimeout)
		_, err := js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
			Name:       sc.Name,
			Subjects:   sc.Subjects,
			MaxAge:     sc.MaxAge,
			Duplicates: sc.Duplicates,
			Storage:    jetstream.FileStorage,
		})
		cancel()
		if err != nil {
			return errors.Wrapf(err, "nats: stream %s", sc.Name)
		}
		n.logger.Info("stream ready", zap.String("stream", sc.Name), zap.Strings("subjects", sc.Subjects))
	}
	return nil
}

// Close drains subscriptions and pending publishes, then closes the connection.
func (n *natsMQ) Close(ctx context.Context) error {
	if n.conn == nil {
		return nil
	}
	closed := make(chan struct{})
	n.conn.SetClosedHandler(func(*nats.Conn) { close(closed) })
	if err := n.conn.Drain(); err != nil {
		n.conn.Close()
		return errors.WithStack(err)
	}
	select {
	case <-closed:
	case <-ctx.Done():
		n.conn.Close()
	}
	return nil
}
