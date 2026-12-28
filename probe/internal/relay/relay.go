// Package relay passes TLS connections for a few fixed hosts on through a proxy.
// It never decrypts them: only the host name in the first message is read.
package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

const (
	helloTimeout = 10 * time.Second
	dialTimeout  = 20 * time.Second
	httpsPort    = 443
)

var errHelloRead = errors.New("client hello was read")

// Relay forwards connections. Its fields must not change once Serve runs.
type Relay struct {
	// Hosts are the only destinations.
	Hosts []string
	// Resolve must not use the system resolver, which points back at the relay.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	Dial    func(ctx context.Context, network, addr string) (net.Conn, error)

	mu    sync.Mutex
	known map[string][]netip.Addr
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
	server, err := r.connect(ctx, host)
	if err != nil {
		return // Discord's updater sees a closed connection and tries again
	}
	defer server.Close()
	if _, err := server.Write(hello); err != nil {
		return
	}
	var both sync.WaitGroup
	both.Go(func() { pipe(server, client) })
	both.Go(func() { pipe(client, server) })
	both.Wait()
}

func (r *Relay) connect(ctx context.Context, host string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	addrs, err := r.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, addr := range addrs {
		var conn net.Conn
		conn, err = r.Dial(ctx, "tcp", netip.AddrPortFrom(addr, httpsPort).String())
		if err == nil {
			return conn, nil
		}
	}
	r.mu.Lock()
	delete(r.known, host) // the addresses may have changed
	r.mu.Unlock()
	return nil, err
}

func (r *Relay) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	addrs := r.known[host]
	r.mu.Unlock()
	if len(addrs) > 0 {
		return addrs, nil
	}
	addrs, err := r.Resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, errors.New("no address")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.known == nil {
		r.known = map[string][]netip.Addr{}
	}
	r.known[host] = addrs
	return addrs, nil
}

// pipe copies until from ends, then tells to that nothing more follows.
func pipe(to, from net.Conn) {
	_, err := io.Copy(to, from)
	if half, ok := to.(interface{ CloseWrite() error }); ok && err == nil {
		half.CloseWrite()
		return
	}
	to.Close()
	from.Close()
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
