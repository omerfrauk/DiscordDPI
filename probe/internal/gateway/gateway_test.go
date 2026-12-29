package gateway

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func start(t *testing.T, connect Connect) *Gateway {
	t.Helper()
	g, err := Listen(0, connect)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	return g
}

func TestTunnelsABurstOfConnections(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(w, r.Body) }))
	defer server.Close()
	g := start(t, func(_ context.Context, host string, port uint16) (net.Conn, error) {
		if host != "example.com" || port != 443 {
			return nil, errors.New("wrong target")
		}
		return net.Dial("tcp", server.Listener.Addr().String())
	})
	proxy, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", g.Port()))
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.DialContext, transport.Proxy, transport.DisableKeepAlives = nil, http.ProxyURL(proxy), true
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
	var failed atomic.Int32
	var all sync.WaitGroup
	for range 100 {
		all.Go(func() {
			res, err := client.Get("https://example.com")
			if err != nil {
				failed.Add(1)
				return
			}
			res.Body.Close()
		})
	}
	all.Wait()
	if failed.Load() != 0 {
		t.Fatalf("%d of 100 failed", failed.Load())
	}
}

func TestReportsFailures(t *testing.T) {
	g := start(t, func(context.Context, string, uint16) (net.Conn, error) { return nil, errors.New("no") })
	for request, want := range map[string]int{
		"CONNECT discord.com:443 HTTP/1.1\r\nHost: discord.com:443\r\n\r\n": http.StatusBadGateway,
		"CONNECT discord.com HTTP/1.1\r\nHost: discord.com\r\n\r\n":         http.StatusBadRequest,
		"GET http://discord.com/ HTTP/1.1\r\nHost: discord.com\r\n\r\n":     http.StatusMethodNotAllowed,
	} {
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", g.Port()))
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(conn, request)
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil || res.StatusCode != want {
			t.Errorf("%q: %v, %v", request, res, err)
		}
		conn.Close()
	}
}

func TestKeepsThePortWhenItIsFree(t *testing.T) {
	first := start(t, nil)
	second, err := Listen(first.Port(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.Port() == first.Port() {
		t.Fatal("took a port that is in use")
	}
	port := second.Port()
	second.Close()
	if third := start(t, nil); third == nil {
		t.Fatal()
	}
	again, err := Listen(port, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.Port() != port {
		t.Fatalf("port %d, want %d", again.Port(), port)
	}
}
