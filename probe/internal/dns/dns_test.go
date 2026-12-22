package dns

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func serve(t *testing.T, status int, body string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s.URL
}

const answer = `{"Status":0,"Answer":[{"type":5,"data":"cname.example."},{"type":1,"data":"162.159.128.233"}]}`

func TestLookupDoHFallsBackToSecondProvider(t *testing.T) {
	bad := serve(t, http.StatusInternalServerError, "")
	good := serve(t, http.StatusOK, answer)

	got, err := LookupDoH(context.Background(), []string{bad, good}, "discord.com")

	if err != nil {
		t.Fatalf("err = %v", err)
	}
	want := []netip.Addr{netip.MustParseAddr("162.159.128.233")}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestLookupDoHSendsJSONQuery(t *testing.T) {
	var accept, query string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept, query = r.Header.Get("Accept"), r.URL.RawQuery
		_, _ = w.Write([]byte(answer))
	}))
	defer s.Close()

	if _, err := LookupDoH(context.Background(), []string{s.URL}, "discord.com"); err != nil {
		t.Fatal(err)
	}
	if accept != "application/dns-json" || query != "name=discord.com&type=A" {
		t.Fatalf("accept=%q query=%q", accept, query)
	}
}

func TestLookupDoHRejectsBadResponses(t *testing.T) {
	cases := map[string]string{
		"not json":   "<html>",
		"dns error":  `{"Status":2,"Answer":[{"type":1,"data":"1.2.3.4"}]}`,
		"no answer":  `{"Status":0}`,
		"bad record": `{"Status":0,"Answer":[{"type":1,"data":"nope"}]}`,
		"too large":  `{"Status":0,"pad":"` + strings.Repeat("a", maxResponseBytes) + `"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			url := serve(t, http.StatusOK, body)
			_, err := LookupDoH(context.Background(), []string{url}, "discord.com")
			if !errors.Is(err, ErrNoAnswer) {
				t.Fatalf("err = %v, want ErrNoAnswer", err)
			}
		})
	}
}

func TestLookupDoHErrorHidesNetworkDetails(t *testing.T) {
	s := httptest.NewServer(http.NotFoundHandler())
	url := s.URL
	s.Close()

	_, err := LookupDoH(context.Background(), []string{url, "://bad"}, "discord.com")

	if !errors.Is(err, ErrNoAnswer) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("err = %v", err)
	}
}

func TestCompare(t *testing.T) {
	a := netip.MustParseAddr("162.159.128.233")
	b := netip.MustParseAddr("195.175.254.2")
	mapped := netip.MustParseAddr("::ffff:162.159.128.233")
	notFound := &net.DNSError{IsNotFound: true}
	cases := []struct {
		name   string
		system []netip.Addr
		sysErr error
		doh    []netip.Addr
		want   Verdict
	}{
		{"common address", []netip.Addr{b, a}, nil, []netip.Addr{a}, OK},
		{"mapped address", []netip.Addr{mapped}, nil, []netip.Addr{a}, OK},
		{"no common address", []netip.Addr{b}, nil, []netip.Addr{a}, Forged},
		{"nxdomain", nil, notFound, []netip.Addr{a}, NXDomain},
		{"empty doh", []netip.Addr{a}, nil, nil, Unknown},
		{"other system error", nil, errors.New("timeout"), []netip.Addr{a}, Unknown},
		{"empty system", nil, nil, []netip.Addr{a}, Unknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Compare(c.system, c.sysErr, c.doh); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}
