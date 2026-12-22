package engine

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// fakeSOCKS answers one connection with the two given replies and records input.
func fakeSOCKS(t *testing.T, greeting, reply []byte) (string, <-chan []byte) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	seen := make(chan []byte, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		hello := make([]byte, 3)
		io.ReadFull(conn, hello)
		conn.Write(greeting)
		request := make([]byte, 10)
		n, _ := io.ReadFull(conn, request)
		seen <- append(hello, request[:n]...)
		conn.Write(reply)
		time.Sleep(time.Second)
	}()
	return listener.Addr().String(), seen
}

var success = []byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80}

func TestSOCKSConnect(t *testing.T) {
	proxy, seen := fakeSOCKS(t, []byte{5, 0}, append(success[:10:10], 'h', 'i'))

	conn, err := dialSOCKS(context.Background(), proxy, "tcp", "1.2.3.4:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	want := []byte{5, 1, 0, 5, 1, 0, 1, 1, 2, 3, 4, 1, 187}
	if got := <-seen; !bytes.Equal(got, want) {
		t.Fatalf("sent % x", got)
	}
	data := make([]byte, 2)
	if _, err := io.ReadFull(conn, data); err != nil || string(data) != "hi" {
		t.Fatalf("data %q err %v", data, err)
	}
}

func TestSOCKSFailures(t *testing.T) {
	cases := map[string]struct{ greeting, reply []byte }{
		"auth required":    {[]byte{5, 2}, success},
		"connect refused":  {[]byte{5, 0}, []byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0}},
		"bad address type": {[]byte{5, 0}, []byte{5, 0, 0, 9, 0, 0, 0, 0, 0, 0}},
		"short reply":      {[]byte{5, 0}, []byte{5}},
	}
	for name, c := range cases {
		proxy, _ := fakeSOCKS(t, c.greeting, c.reply)
		if _, err := dialSOCKS(context.Background(), proxy, "tcp", "1.2.3.4:443"); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestSOCKSRejectsNamesAndUDP(t *testing.T) {
	for _, c := range [][2]string{{"tcp", "discord.com:443"}, {"udp", "1.2.3.4:443"}} {
		if _, err := dialSOCKS(context.Background(), "127.0.0.1:1", c[0], c[1]); err == nil {
			t.Errorf("%v accepted", c)
		}
	}
}

func TestSOCKSHonoursCancel(t *testing.T) {
	proxy, _ := fakeSOCKS(t, []byte{5, 0}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()

	_, err := dialSOCKS(ctx, proxy, "tcp", "1.2.3.4:443")

	if err == nil || time.Since(start) > 900*time.Millisecond {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}
