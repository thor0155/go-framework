package webtransport

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"net"
	"time"

	"github.com/cockroachdb/errors"
	"go.uber.org/zap"
)

func loadTLS(certFile, keyFile string) (*tls.Config, *x509.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}
	x509Cert, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}}, x509Cert, nil
}

func printTLS(logger *zap.Logger, c tls.Certificate, cert *x509.Certificate) {
	ipAddresses := make([]string, 0, len(cert.IPAddresses))
	for _, ip := range cert.IPAddresses {
		ipAddresses = append(ipAddresses, ip.String())
	}
	extKeyUsage := make([]int, len(cert.ExtKeyUsage))
	for i, k := range cert.ExtKeyUsage {
		extKeyUsage[i] = int(k)
	}
	b := sha256.Sum256(c.Certificate[0])

	logger.Info("TLS certificate loaded",
		zap.Int("cert chain length", len(c.Certificate)),
		zap.Any("SerialNumber", cert.SerialNumber),
		zap.String("Subject", cert.Subject.String()),
		zap.String("Issuer", cert.Issuer.String()),
		zap.Strings("DNSNames", cert.DNSNames),
		zap.Strings("IPAddresses", ipAddresses),
		zap.Int("Keyusage", int(cert.KeyUsage)),
		zap.String("NotBefore", cert.NotBefore.String()),
		zap.String("NotAfter", cert.NotAfter.String()),
		zap.Bool("BasicConstraintsValid", cert.BasicConstraintsValid),
		zap.Ints("ExtKeyUsage", extKeyUsage),
		zap.String("sha256 hash", base64.RawStdEncoding.EncodeToString(b[:])))
}

const selfSignedPrivateKey = "webtransport-example-cert-key-01"

// makeSelfTLS creates a deterministic self-signed certificate for local development.
func makeSelfTLS(logger *zap.Logger) (*tls.Config, *x509.Certificate, error) {
	privateKeyBytes := []byte(selfSignedPrivateKey)
	logger.Info("use self signed certificate")
	certKey, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), privateKeyBytes)
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}

	// The W3C serverCertificateHashes API requires the certificate to be valid now,
	// but for less than two weeks. A weekly window keeps the hash stable across restarts.
	now := time.Now().UTC()
	validFrom := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	validFrom = validFrom.AddDate(0, 0, -int((validFrom.Weekday()+6)%7))
	validUntil := validFrom.Add(13 * 24 * time.Hour)

	certTemplate := x509.Certificate{
		SerialNumber:          big.NewInt(validFrom.Unix()),
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             validFrom,
		NotAfter:              validUntil,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.ParseIP("::1")},
	}
	// Passing nil makes ECDSA signing deterministic according to RFC 6979.
	certDER, err := x509.CreateCertificate(nil, &certTemplate, &certTemplate, &certKey.PublicKey, certKey)
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}

	return &tls.Config{
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{certDER},
			PrivateKey:  certKey,
		}},
	}, &certTemplate, nil
}
