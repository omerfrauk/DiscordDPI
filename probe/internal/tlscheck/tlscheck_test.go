package tlscheck

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"syscall"
	"testing"
	"time"
)

var dial Dialer = (&net.Dialer{}).DialContext

type failingConn struct {
	net.Conn
	err error
}

func (c failingConn) Read([]byte) (int, error) {
	return 0, &net.OpError{Op: "read", Err: os.NewSyscallError("read", c.err)}
}

// unreachable connects, then fails the first read with a routing error.
func unreachable(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := dial(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return failingConn{c, syscall.EHOSTUNREACH}, nil
}

// tcpServer runs handle on every accepted connection.
func tcpServer(t *testing.T, handle func(*net.TCPConn)) netip.AddrPort {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go handle(c.(*net.TCPConn))
		}
	}()
	return netip.MustParseAddrPort(l.Addr().String())
}

func TestCheckClassifies(t *testing.T) {
	s := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(s.Close)
	good := netip.MustParseAddrPort(s.Listener.Addr().String())
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())

	readHello := func(c *net.TCPConn) { _, _ = c.Read(make([]byte, 4096)) }
	reset := tcpServer(t, func(c *net.TCPConn) { readHello(c); _ = c.SetLinger(0); _ = c.Close() })
	closed := tcpServer(t, func(c *net.TCPConn) { readHello(c); _ = c.Close() })
	silent := tcpServer(t, func(c *net.TCPConn) { _, _ = io.Copy(io.Discard, c) })
	plain := tcpServer(t, func(c *net.TCPConn) {
		readHello(c)
		_, _ = c.Write([]byte("HTTP/1.1 403 Forbidden\r\n\r\n"))
		_ = c.Close()
	})
	alerting := httptest.NewUnstartedServer(http.NotFoundHandler())
	alerting.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return nil, errors.New("refused")
	}}
	alerting.Config.ErrorLog = log.New(io.Discard, "", 0)
	alerting.StartTLS()
	t.Cleanup(alerting.Close)
	alert := netip.MustParseAddrPort(alerting.Listener.Addr().String())
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := netip.MustParseAddrPort(l.Addr().String())
	_ = l.Close()

	cases := []struct {
		name string
		addr netip.AddrPort
		sni  string
		want Result
	}{
		{"valid tls", good, "example.com", OK},
		{"rst after hello", reset, "example.com", Reset},
		{"fin after hello", closed, "example.com", Reset},
		{"no reply", silent, "example.com", Timeout},
		{"wrong certificate", good, "discord.com", BadCert},
		{"not tls", plain, "example.com", BadCert},
		{"closed port", dead, "example.com", ConnectFailed},
		{"tls alert", alert, "example.com", BadCert},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			got := Check(ctx, dial, c.addr.Addr(), c.addr.Port(), c.sni, roots)
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
	t.Run("host unreachable", func(t *testing.T) {
		got := Check(context.Background(), unreachable, good.Addr(), good.Port(), "example.com", roots)
		if got != ConnectFailed {
			t.Fatalf("got %q, want %q", got, ConnectFailed)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cancelling := func(c context.Context, network, addr string) (net.Conn, error) {
			defer cancel()
			return dial(c, network, addr)
		}
		got := Check(ctx, cancelling, silent.Addr(), silent.Port(), "example.com", roots)
		if got != Timeout {
			t.Fatalf("got %q, want %q", got, Timeout)
		}
	})
}

func TestClassifyResetOnEveryPlatform(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.ECONNRESET, 10054, 10053} {
		err := &net.OpError{Op: "read", Err: os.NewSyscallError("read", errno)}
		if got := classify(err); got != Reset {
			t.Errorf("errno %d: got %q", errno, got)
		}
	}
	others := map[error]Result{
		&net.OpError{Op: "remote error", Err: errors.New("tls: handshake failure")}: BadCert,
		&tls.CertificateVerificationError{Err: errors.New("unknown authority")}:     BadCert,
		tls.RecordHeaderError{Msg: "not tls"}:                                       BadCert,
		context.DeadlineExceeded:                                                    Timeout,
		context.Canceled:                                                            Timeout,
		&net.OpError{Op: "read", Err: syscall.ENETUNREACH}:                          ConnectFailed,
	}
	for err, want := range others {
		if got := classify(err); got != want {
			t.Errorf("%v: got %q, want %q", err, got, want)
		}
	}
}
