// Package relay passes TLS connections for a few fixed hosts on through a proxy.
// It never decrypts them: only the host name in the first message is read.
package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"slices"
	"time"

	"discorddpi/probe/internal/route"
)

const (
	helloTimeout = 10 * time.Second
	httpsPort    = 443
)

var errHelloRead = errors.New("client hello was read")

// Relay forwards connections. Its fields must not change once Serve runs.
type Relay struct {
	// Hosts are the only destinations.
	Hosts []string
	// Connect must not ask the system resolver, which points back at the relay.
	Connect func(ctx context.Context, host string, port uint16) (net.Conn, error)
}

// Serve accepts connections until listener is closed.
func (r *Relay) Serve(ctx context.Context, listener net.Listener) error {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		go r.handle(ctx, conn)
	}
}

func (r *Relay) handle(ctx context.Context, client net.Conn) {
	defer client.Close()
	client.SetDeadline(time.Now().Add(helloTimeout))
	host, hello := readHello(client)
	if !slices.Contains(r.Hosts, host) {
		return
	}
	client.SetDeadline(time.Time{})
	server, err := r.Connect(ctx, host, httpsPort)
	if err != nil {
		return // Discord's updater sees a closed connection and tries again
	}
	defer server.Close()
	if _, err := server.Write(hello); err != nil {
		return
	}
	route.Join(client, server)
}

// readHello returns the requested host name and every byte read to find it.
func readHello(conn net.Conn) (string, []byte) {
	recorder := &helloReader{Conn: conn}
	var host string
	// The handshake always fails: the callback stops it once the name is known.
	_ = tls.Server(recorder, &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		host = hello.ServerName
		return nil, errHelloRead
	}}).Handshake()
	return host, recorder.seen.Bytes()
}

// helloReader keeps what is read and sends nothing back.
type helloReader struct {
	net.Conn
	seen bytes.Buffer
}

func (h *helloReader) Read(p []byte) (int, error) {
	n, err := h.Conn.Read(p)
	h.seen.Write(p[:n])
	return n, err
}

func (h *helloReader) Write(p []byte) (int, error) { return len(p), nil }
