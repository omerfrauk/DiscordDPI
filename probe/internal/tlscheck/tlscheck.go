// Package tlscheck connects to an address with a chosen SNI and classifies what happens.
package tlscheck

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// Dialer opens the underlying connection; a SOCKS5 dialer also fits.
type Dialer func(ctx context.Context, network, addr string) (net.Conn, error)

// Result classifies one connection attempt.
type Result string

const (
	OK            Result = "ok"
	Reset         Result = "reset"
	Timeout       Result = "timeout"
	BadCert       Result = "bad-cert"
	ConnectFailed Result = "connect-failed"
)

const maxCheckDuration = 5 * time.Second

// Winsock codes; syscall.ECONNRESET does not match them on Windows.
const (
	wsaeConnAborted = syscall.Errno(10053)
	wsaeConnReset   = syscall.Errno(10054)
)

// Check dials ip:port and performs a TLS handshake for sni. A nil roots uses
// the system certificate pool.
func Check(ctx context.Context, d Dialer, ip netip.Addr, port uint16, sni string, roots *x509.CertPool) Result {
	ctx, cancel := context.WithTimeout(ctx, maxCheckDuration)
	defer cancel()

	raw, err := d(ctx, "tcp", netip.AddrPortFrom(ip, port).String())
	if err != nil {
		return ConnectFailed
	}
	conn := tls.Client(raw, &tls.Config{ServerName: sni, RootCAs: roots, MinVersion: tls.VersionTLS12})
	defer conn.Close()

	if err := conn.HandshakeContext(ctx); err != nil {
		return classify(err)
	}
	return OK
}

// classify maps a handshake error. BadCert means the peer replied but did not
// prove it is sni; errors that show no reply count as ConnectFailed.
func classify(err error) Result {
	var netErr net.Error
	switch {
	case isReset(err):
		return Reset
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled),
		errors.As(err, &netErr) && netErr.Timeout():
		return Timeout
	case isBadReply(err):
		return BadCert
	default:
		return ConnectFailed
	}
}

// isBadReply matches certificate verification errors, TLS alerts and non-TLS bytes.
func isBadReply(err error) bool {
	var certErr *tls.CertificateVerificationError
	var headerErr tls.RecordHeaderError
	var opErr *net.OpError
	if errors.As(err, &certErr) || errors.As(err, &headerErr) {
		return true
	}
	// crypto/tls reports received and sent alerts as these two operations.
	return errors.As(err, &opErr) && (opErr.Op == "remote error" || opErr.Op == "local error")
}

// isReset also counts a close during the handshake, another way to cut a connection.
func isReset(err error) bool {
	for _, target := range []error{
		syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE,
		wsaeConnReset, wsaeConnAborted, io.EOF, io.ErrUnexpectedEOF,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}
