// Package websocket implements transport.Transport on top of WebSocket.
//
// WebSocket has no native streams, so only the primary stream is available.
// Each binary WebSocket message carries exactly one frame (same header as the
// other transports), so clients can share one codec.
//
// TLS is normally terminated by the gateway; set cert-file/key-file to serve TLS directly.
package websocket

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/coder/websocket"
	"github.com/thor0155/go-framework/realtime/transport"
	"github.com/thor0155/go-framework/utils"
	"go.uber.org/zap"
)

const Name = "websocket"

type Config struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Path     string `mapstructure:"path"`
	CertFile string `mapstructure:"cert-file"`
	KeyFile  string `mapstructure:"key-file"`
	// AllowedOrigins are host patterns (see websocket.AcceptOptions.OriginPatterns).
	// "*" disables origin verification.
	AllowedOrigins []string `mapstructure:"allowed-origins"`
	// MaxMessageSize is the maximum payload size of one frame (bytes).
	MaxMessageSize int `mapstructure:"max-message-size"`
}

const (
	defaultPath           = "/ws"
	defaultPort           = 8081
	defaultMaxMessageSize = 1 << 20
	readHeaderTimeout     = 10 * time.Second
)

// ApplyDefaults fills zero fields. New calls it too, so a Config built by
// hand works without it.
func (c *Config) ApplyDefaults() {
	if c.Path == "" {
		c.Path = defaultPath
	}
	if c.Port == 0 {
		c.Port = defaultPort
	}
	if c.MaxMessageSize <= 0 {
		c.MaxMessageSize = defaultMaxMessageSize
	}
}

type Transport struct {
	cfg     Config
	logger  *zap.Logger
	srv     *http.Server
	handler atomic.Pointer[transport.ConnHandler]
	baseCtx context.Context
	cancel  context.CancelFunc
}

var _ transport.Transport = (*Transport)(nil)

func New(cfg Config, logger *zap.Logger) (*Transport, error) {
	cfg.ApplyDefaults()
	logger = logger.Named(Name)

	addr := fmt.Sprintf(":%d", cfg.Port)
	if cfg.Host != "" {
		addr = fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	}

	t := &Transport{cfg: cfg, logger: logger}
	t.baseCtx, t.cancel = context.WithCancel(context.Background())

	mux := http.NewServeMux()
	mux.HandleFunc(cfg.Path, t.serveHTTP)
	t.srv = &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
		BaseContext:       func(net.Listener) context.Context { return t.baseCtx },
	}

	logger.Info("transport configured", utils.ObjectToZapFields(cfg)...)
	return t, nil
}

func (t *Transport) Name() string { return Name }

func (t *Transport) Serve(handler transport.ConnHandler) error {
	t.handler.Store(&handler)
	t.logger.Info("listening", zap.String("addr", t.srv.Addr), zap.String("path", t.cfg.Path))

	var err error
	if t.cfg.CertFile != "" {
		err = t.srv.ListenAndServeTLS(t.cfg.CertFile, t.cfg.KeyFile)
	} else {
		err = t.srv.ListenAndServe()
	}
	if err == nil || errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return errors.WithStack(err)
}

// Close stops the listener. Hijacked WebSocket connections are not tracked by
// http.Server, so they are released by cancelling the base context.
func (t *Transport) Close(ctx context.Context) error {
	err := t.srv.Shutdown(ctx)
	t.cancel()
	return errors.WithStack(err)
}

func (t *Transport) serveHTTP(w http.ResponseWriter, r *http.Request) {
	h := t.handler.Load()
	if h == nil {
		http.Error(w, "not serving", http.StatusServiceUnavailable)
		return
	}

	opts := &websocket.AcceptOptions{}
	if slices.Contains(t.cfg.AllowedOrigins, "*") {
		opts.InsecureSkipVerify = true
	} else {
		opts.OriginPatterns = t.cfg.AllowedOrigins
	}

	ws, err := websocket.Accept(w, r, opts)
	if err != nil {
		t.logger.Warn("accept failed", zap.Error(err))
		return
	}
	ws.SetReadLimit(int64(t.cfg.MaxMessageSize + transport.HeaderSize))

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	c := &conn{
		ws:         ws,
		ctx:        ctx,
		remoteAddr: remoteAddr(r.RemoteAddr),
		maxPayload: t.cfg.MaxMessageSize,
	}
	(*h)(ctx, c)
	_ = ws.CloseNow()
}

type addr string

func (a addr) Network() string { return "tcp" }
func (a addr) String() string  { return string(a) }

func remoteAddr(s string) net.Addr { return addr(s) }
