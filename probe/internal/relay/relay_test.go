package relay

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"discorddpi/probe/internal/route"
)

const host = "example.com" // the name in httptest's certificate

type setup struct {
	client  *http.Client
	lookups atomic.Int32
	dials   atomic.Int32
	failing atomic.Bool
}

// start puts a relay for host in front of a TLS server.
func start(t *testing.T) *setup {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(w, r.Body)
	}))
	t.Cleanup(server.Close)
	s := &setup{}
	relay := &Relay{
		Hosts: []string{host},
		Connect: (&route.Route{Resolve: func(context.Context, string) ([]netip.Addr, error) {
			s.lookups.Add(1)
			return []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")}, nil
		},
			Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
				s.dials.Add(1)
				if addr != "192.0.2.2:443" || s.failing.Load() {
					return nil, errors.New("unreachable")
				}
				return net.Dial("tcp", server.Listener.Addr().String())
			}}).Connect,
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go relay.Serve(t.Context(), listener)
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	transport.DialContext = func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("tcp", listener.Addr().String())
	}
	s.client = &http.Client{Transport: transport, Timeout: 5 * time.Second}
	return s
}

func TestPassesTLSThroughUntouched(t *testing.T) {
	s := start(t)
	const size = 5 << 20
	for range 2 {
		// The client checks the server's own certificate, so nothing was decrypted.
		res, err := s.client.Post("https://"+host, "", io.LimitReader(zeros{}, size))
		if err != nil {
			t.Fatal(err)
		}
		n, err := io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if n != size || err != nil {
			t.Fatalf("got %d bytes, %v", n, err)
		}
	}
	if s.lookups.Load() != 1 {
		t.Fatalf("%d lookups", s.lookups.Load())
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestRefusesOtherHosts(t *testing.T) {
	s := start(t)
	if _, err := s.client.Get("https://other.example"); err == nil {
		t.Fatal("another host was relayed")
	}
	if s.dials.Load() != 0 {
		t.Fatal("the relay dialled for another host")
	}
}

func TestRecoversAfterAFailure(t *testing.T) {
	s := start(t)
	s.failing.Store(true)
	if _, err := s.client.Get("https://" + host); err == nil {
		t.Fatal("expected an error")
	}
	s.failing.Store(false)
	res, err := s.client.Get("https://" + host)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if s.lookups.Load() != 2 {
		t.Fatalf("%d lookups, want a new one after the failure", s.lookups.Load())
	}
}

func TestClosesWhatIsNotTLS(t *testing.T) {
	a, b := net.Pipe()
	done := make(chan struct{})
	go func() { (&Relay{Hosts: []string{host}}).handle(t.Context(), b); close(done) }()
	a.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("still open")
	}
}
