// Package gateway is the HTTP proxy that Discord is given. It stands in front of
// ByeDPI, which asks the system's DNS server and refuses bursts of connections.
package gateway

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"time"

	"discorddpi/probe/internal/route"
)

const (
	loopback      = "127.0.0.1"
	headerTimeout = 10 * time.Second
	established   = "HTTP/1.1 200 Connection established\r\n\r\n"
)

// Connect opens the connection to a requested host.
type Connect func(ctx context.Context, host string, port uint16) (net.Conn, error)

// Gateway is a running proxy. Only CONNECT is supported.
type Gateway struct {
	server *http.Server
	port   int
}

// Listen starts a gateway on port if that is free and on any free port otherwise.
func Listen(port int, connect Connect) (*Gateway, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(loopback, strconv.Itoa(port)))
	if err != nil && port != 0 {
		listener, err = net.Listen("tcp", net.JoinHostPort(loopback, "0"))
	}
	if err != nil {
		return nil, err
	}
	g := &Gateway{
		port:   listener.Addr().(*net.TCPAddr).Port,
		server: &http.Server{Handler: handler(connect), ReadHeaderTimeout: headerTimeout},
	}
	go g.server.Serve(listener) // ends with Close
	return g, nil
}

// Port is the loopback port the gateway listens on.
func (g *Gateway) Port() int { return g.port }

// Close stops listening. Open tunnels end with the engine behind them.
func (g *Gateway) Close() error { return g.server.Close() }

func handler(connect Connect) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only CONNECT is supported", http.StatusMethodNotAllowed)
			return
		}
		host, portText, err := net.SplitHostPort(r.Host)
		port, portErr := strconv.ParseUint(portText, 10, 16)
		if err != nil || portErr != nil || host == "" {
			http.Error(w, "bad target", http.StatusBadRequest)
			return
		}
		server, err := connect(r.Context(), host, uint16(port))
		if err != nil {
			http.Error(w, "target unreachable", http.StatusBadGateway)
			return
		}
		tunnel(w, server)
	}
}

func tunnel(w http.ResponseWriter, server net.Conn) {
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		server.Close()
		return
	}
	client.SetDeadline(time.Time{})
	if _, err := client.Write([]byte(established)); err != nil {
		client.Close()
		server.Close()
		return
	}
	// A client that did not wait for the answer has sent its first bytes already.
	early, _ := buffered.Reader.Peek(buffered.Reader.Buffered())
	if _, err := server.Write(early); err != nil {
		client.Close()
		server.Close()
		return
	}
	route.Join(client, server)
}
