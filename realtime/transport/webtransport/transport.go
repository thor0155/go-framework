// Package webtransport implements transport.Transport on top of WebTransport (HTTP/3).
//
// Stream mapping:
//   - The first bidirectional stream opened by the client is the primary stream
//     (logical id 0). No prefix is sent on it, so existing clients keep working.
//   - Every additional stream (opened by either side) starts with a 2-byte big
//     endian logical stream id, followed by regular frames.
package webtransport

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net/http"
	"sync/atomic"

	"github.com/cockroachdb/errors"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/quic-go/webtransport-go"
	"github.com/thor0155/go-framework/realtime/transport"
	"github.com/thor0155/go-framework/utils"
	"go.uber.org/zap"
)

const Name = "webtransport"

type Transport struct {
	cfg     Config
	logger  *zap.Logger
	wt      *webtransport.Server
	cert    tls.Certificate
	handler atomic.Pointer[transport.ConnHandler]
}

var (
	_ transport.Transport        = (*Transport)(nil)
	_ transport.CertHashProvider = (*Transport)(nil)
)

func New(cfg Config, logger *zap.Logger) (*Transport, error) {
	cfg.ApplyDefaults()
	logger = logger.Named(Name)

	var (
		tlsConfig *tls.Config
		x509Cert  *x509.Certificate
		err       error
	)
	if cfg.UseSelfCert {
		tlsConfig, x509Cert, err = makeSelfTLS(logger)
	} else {
		tlsConfig, x509Cert, err = loadTLS(cfg.CertFile, cfg.KeyFile)
	}
	if err != nil {
		return nil, err
	}
	if len(tlsConfig.Certificates) == 0 {
		return nil, errors.New("webtransport: missing TLS certificate")
	}
	printTLS(logger, tlsConfig.Certificates[0], x509Cert)

	addr := fmt.Sprintf(":%d", cfg.Port)
	if cfg.Host != "" {
		addr = fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	}

	t := &Transport{
		cfg:    cfg,
		logger: logger,
		cert:   tlsConfig.Certificates[0],
	}
	t.wt = &webtransport.Server{
		// Origin checking is delegated to the gateway / handshake layer.
		CheckOrigin: func(r *http.Request) bool { return true },
		H3: &http3.Server{
			Addr:      addr,
			TLSConfig: http3.ConfigureTLSConfig(tlsConfig),
			QUICConfig: &quic.Config{
				MaxIncomingStreams: cfg.MaxIncomingStreams,
			},
		},
	}
	webtransport.ConfigureHTTP3Server(t.wt.H3)

	mux := http.NewServeMux()
	mux.HandleFunc("/readyz", readyz)
	mux.HandleFunc(cfg.Path, t.serveHTTP)
	t.wt.H3.Handler = mux

	logger.Info("transport configured", utils.ObjectToZapFields(cfg)...)
	return t, nil
}

func (t *Transport) Name() string { return Name }

// CertHash returns the base64 SHA-256 hash of the leaf certificate.
func (t *Transport) CertHash() string {
	hash := sha256.Sum256(t.cert.Certificate[0])
	return base64.RawStdEncoding.EncodeToString(hash[:])
}

func (t *Transport) Serve(handler transport.ConnHandler) error {
	t.handler.Store(&handler)
	t.logger.Info("listening", zap.String("addr", t.wt.H3.Addr), zap.String("path", t.cfg.Path))
	err := t.wt.ListenAndServe()
	if err == nil || errors.Is(err, http.ErrServerClosed) || errors.Is(err, quic.ErrServerClosed) || errors.Is(err, context.Canceled) {
		return nil
	}
	return errors.WithStack(err)
}

func (t *Transport) Close(_ context.Context) error {
	return errors.WithStack(t.wt.Close())
}

func (t *Transport) serveHTTP(w http.ResponseWriter, r *http.Request) {
	h := t.handler.Load()
	if h == nil {
		http.Error(w, "not serving", http.StatusServiceUnavailable)
		return
	}

	sess, err := t.wt.Upgrade(w, r)
	if err != nil {
		t.logger.Warn("upgrade failed", zap.Error(err))
		return
	}

	acceptCtx, cancel := context.WithTimeout(r.Context(), t.cfg.AcceptTimeout)
	primary, err := sess.AcceptStream(acceptCtx)
	cancel()
	if err != nil {
		_ = sess.CloseWithError(webtransport.SessionErrorCode(transport.CloseIllegal), "primary stream not opened")
		t.logger.Debug("accept primary stream failed", zap.Error(err))
		return
	}

	c := &conn{
		sess:    sess,
		cfg:     &t.cfg,
		primary: &stream{str: primary, maxPayload: t.cfg.MaxMessageSize},
	}
	(*h)(sess.Context(), c)
}

func readyz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ready"))
}
