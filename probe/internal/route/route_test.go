package route

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func pipeDial(calls *[]string, fail int) func(context.Context, string, string) (net.Conn, error) {
	return func(_ context.Context, _, addr string) (net.Conn, error) {
		*calls = append(*calls, addr)
		if len(*calls) <= fail {
			return nil, errors.New("refused")
		}
		near, far := net.Pipe()
		go func() { far.Write([]byte("x")); far.Close() }()
		return near, nil
	}
}

func addresses(list ...string) Resolver {
	return func(context.Context, string) ([]netip.Addr, error) {
		var addrs []netip.Addr
		for _, a := range list {
			addrs = append(addrs, netip.MustParseAddr(a))
		}
		return addrs, nil
	}
}

func failing(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no answer") }

func TestTriesARefusedConnectionAgain(t *testing.T) {
	var calls []string
	r := &Route{Resolve: addresses("192.0.2.1"), Dial: pipeDial(&calls, 2)}
	conn, err := r.Connect(t.Context(), "discord.com", 443)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if len(calls) != 3 || calls[0] != "192.0.2.1:443" {
		t.Fatalf("dialled %v", calls)
	}
}

func TestUsesTheFallbackOnlyWithoutAnAnswer(t *testing.T) {
	var calls []string
	r := &Route{Resolve: failing, Fallback: addresses("127.68.80.73", "192.0.2.9"), Dial: pipeDial(&calls, 0)}
	conn, err := r.Connect(t.Context(), "discord.com", 443)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	// The loopback address is this app's own hosts line and would lead back here.
	if len(calls) != 1 || calls[0] != "192.0.2.9:443" {
		t.Fatalf("dialled %v", calls)
	}
	calls = nil
	r = &Route{Resolve: addresses("192.0.2.1"), Fallback: addresses("192.0.2.9"), Dial: pipeDial(&calls, 0)}
	conn, err = r.Connect(t.Context(), "discord.com", 443)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if calls[0] != "192.0.2.1:443" {
		t.Fatalf("dialled %v", calls)
	}
}

func TestJournalNamesOnlyDiscordHosts(t *testing.T) {
	var calls []string
	r := &Route{Resolve: addresses("192.0.2.1"), Dial: pipeDial(&calls, 0)}
	for _, host := range []string{"discord.com", "gateway.discord.gg", "private.example", "notdiscord.com"} {
		conn, err := r.Connect(t.Context(), host, 443)
		if err != nil {
			t.Fatal(err)
		}
		if host != "gateway.discord.gg" {
			conn.Read(make([]byte, 1))
		}
		conn.Close()
	}
	r.Resolve = failing
	r.known = nil
	r.Connect(t.Context(), "discord.com", 443)
	got := r.Journal()
	for _, want := range []string{
		"discord.com: 2 bağlantı, 1 yanıt, 1 adres bulunamadı, 0 bağlanamadı",
		"gateway.discord.gg: 1 bağlantı, 0 yanıt, 0 adres bulunamadı, 0 bağlanamadı",
		"diğer: 2 bağlantı, 2 yanıt, 0 adres bulunamadı, 0 bağlanamadı",
	} {
		if !strings.Contains(got, want+"\r\n") {
			t.Errorf("%q is missing in\n%s", want, got)
		}
	}
	if strings.Contains(got, "example") || strings.Contains(got, "192.0.2") {
		t.Errorf("too much in\n%s", got)
	}
}
