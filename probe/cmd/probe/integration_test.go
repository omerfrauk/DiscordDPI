package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"discorddpi/probe/internal/scan"
	"discorddpi/probe/internal/strategy"
	"discorddpi/probe/internal/tlscheck"
)

func testCertificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     scan.TargetHosts,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IsCA:         true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, roots
}

func serve(t *testing.T, listener net.Listener, handle func(net.Conn)) uint16 {
	t.Helper()
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go handle(conn)
		}
	}()
	return netip.MustParseAddrPort(listener.Addr().String()).Port()
}

// fakeDPI resets a connection whose first read holds "discord.com" in one piece
// and otherwise relays it to backend.
func fakeDPI(backend string) func(net.Conn) {
	return func(client net.Conn) {
		defer client.Close()
		first := make([]byte, 16<<10)
		n, err := client.Read(first)
		if err != nil {
			return
		}
		if bytes.Contains(first[:n], []byte("discord.com")) {
			client.(*net.TCPConn).SetLinger(0)
			return
		}
		server, err := net.Dial("tcp", backend)
		if err != nil {
			return
		}
		defer server.Close()
		server.Write(first[:n])
		go io.Copy(server, client)
		io.Copy(client, server)
	}
}

func TestScanBeatsFakeDPI(t *testing.T) {
	binary := "../../../" + defaultEngine()
	if _, err := os.Stat(binary); err != nil {
		t.Skip("ciadpi is not built; run scripts/build-byedpi.sh")
	}
	cert, roots := testCertificate(t)
	backend, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	serve(t, backend, func(c net.Conn) { c.(*tls.Conn).Handshake(); c.Close() })
	front, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := serve(t, front, fakeDPI(backend.Addr().String()))
	ctx, loopback := context.Background(), netip.MustParseAddr("127.0.0.1")
	var dialer net.Dialer

	if got := tlscheck.Check(ctx, dialer.DialContext, loopback, port, "discord.com", roots); got != tlscheck.Reset {
		t.Fatalf("direct = %q, want reset", got)
	}

	s := scan.New()
	s.Resolve = func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{loopback}, nil }
	// Every check sends the blocked name itself. A split after its first byte
	// cannot hide "discord.com" inside a longer name such as updates.discord.com.
	s.Check = func(ctx context.Context, d tlscheck.Dialer, ip netip.Addr, _ string) tlscheck.Result {
		return tlscheck.Check(ctx, d, ip, port, "discord.com", roots)
	}
	tlsrec := []strategy.Strategy{{ID: "tlsrec", Args: []string{"--tlsrec", "1+s"}}}

	got, err := s.Scan(ctx, binary, tlsrec)

	if err != nil || got.Winner != "tlsrec" {
		t.Fatalf("report %+v err %v", got, err)
	}
}
