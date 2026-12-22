package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"

	"discorddpi/probe/internal/dns"
	"discorddpi/probe/internal/scan"
	"discorddpi/probe/internal/tlscheck"
)

var (
	real1 = netip.MustParseAddr("162.159.128.233")
	other = netip.MustParseAddr("195.175.254.2")
	local = netip.MustParseAddr("192.168.1.1")
)

func fake(system netip.Addr, check func(netip.Addr, string) tlscheck.Result) measurer {
	return measurer{
		system: func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{system}, nil },
		doh:    func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{real1}, nil },
		check: func(_ context.Context, ip netip.Addr, sni string) tlscheck.Result {
			return check(ip, sni)
		},
	}
}

func always(r tlscheck.Result) func(netip.Addr, string) tlscheck.Result {
	return func(netip.Addr, string) tlscheck.Result { return r }
}

func TestSummaryOffline(t *testing.T) {
	targets := []targetReport{{Host: "discord.com", DNS: dns.Unknown, Status: statusUnknown}}

	if got := summarize(targets, false); got != summaryOffline {
		t.Fatalf("got %q, want offline", got)
	}
}

func TestSummarize(t *testing.T) {
	ok := targetReport{DNS: dns.OK, DoHAddrs: []netip.Addr{real1}, Status: statusOK}
	sni := targetReport{DNS: dns.OK, DoHAddrs: []netip.Addr{real1}, Status: statusSNIBlocked}
	forged := targetReport{DNS: dns.Forged, DoHAddrs: []netip.Addr{real1}, Status: statusOK}
	nx := targetReport{DNS: dns.NXDomain, DoHAddrs: []netip.Addr{real1}, Status: statusOK}
	none := targetReport{DNS: dns.Unknown, Status: statusUnknown}
	cases := []struct {
		name    string
		targets []targetReport
		control bool
		want    string
	}{
		{"all ok", []targetReport{ok, ok}, true, summaryOK},
		{"sni", []targetReport{ok, sni}, true, summaryBlocked},
		{"forged", []targetReport{forged}, true, summaryBlocked},
		{"nxdomain", []targetReport{nx}, true, summaryBlocked},
		{"doh unreachable but online", []targetReport{none}, true, summaryInconclusive},
		{"evidence despite control failure", []targetReport{sni}, false, summaryBlocked},
		{"partial", []targetReport{ok, none}, true, summaryInconclusive},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := summarize(c.targets, c.control); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestTargetStatus(t *testing.T) {
	cases := []struct {
		real, control tlscheck.Result
		want          string
	}{
		{tlscheck.OK, tlscheck.BadCert, statusOK},
		{tlscheck.Reset, tlscheck.BadCert, statusSNIBlocked},
		{tlscheck.Timeout, tlscheck.OK, statusSNIBlocked},
		{tlscheck.Reset, tlscheck.Reset, statusInconclusive},
		{tlscheck.Timeout, tlscheck.ConnectFailed, statusInconclusive},
		{tlscheck.BadCert, tlscheck.OK, statusBadCert},
		{tlscheck.ConnectFailed, tlscheck.ConnectFailed, statusUnreachable},
	}
	for _, c := range cases {
		if got := targetStatus(c.real, c.control); got != c.want {
			t.Errorf("real=%s control=%s: got %q, want %q", c.real, c.control, got, c.want)
		}
	}
}

func TestForgedDowngradedByValidCertificate(t *testing.T) {
	got := fake(other, always(tlscheck.OK)).target(context.Background(), "discord.com")

	if got.DNS != dns.OK {
		t.Fatalf("dns = %q, want ok", got.DNS)
	}
}

func TestForgedKeptWithoutValidCertificate(t *testing.T) {
	m := fake(local, func(ip netip.Addr, _ string) tlscheck.Result {
		if ip == local {
			return tlscheck.BadCert
		}
		return tlscheck.OK
	})

	got := m.target(context.Background(), "discord.com")

	if got.DNS != dns.Forged || len(got.SystemAddrs) != 0 {
		t.Fatalf("dns = %q, system = %v; want forged and no private address", got.DNS, got.SystemAddrs)
	}
}

func TestSystemCheckVerdict(t *testing.T) {
	second := netip.MustParseAddr("195.175.254.3")
	cases := []struct {
		name          string
		first, second tlscheck.Result
		want          dns.Verdict
	}{
		{"valid certificate", tlscheck.OK, tlscheck.OK, dns.OK},
		{"wrong certificate", tlscheck.BadCert, tlscheck.BadCert, dns.Forged},
		{"nothing listening", tlscheck.ConnectFailed, tlscheck.ConnectFailed, dns.Forged},
		{"reset", tlscheck.Reset, tlscheck.Reset, dns.Unknown},
		{"timeout", tlscheck.Timeout, tlscheck.Timeout, dns.Unknown},
		{"bad certificate then reset", tlscheck.BadCert, tlscheck.Reset, dns.Unknown},
		{"timeout then valid", tlscheck.Timeout, tlscheck.OK, dns.OK},
	}
	for _, c := range cases {
		for _, dohResult := range []tlscheck.Result{tlscheck.OK, tlscheck.Reset, tlscheck.Timeout} {
			t.Run(c.name+"/doh "+string(dohResult), func(t *testing.T) {
				m := fake(other, func(ip netip.Addr, _ string) tlscheck.Result {
					switch ip {
					case other:
						return c.first
					case second:
						return c.second
					}
					return dohResult
				})
				m.system = func(context.Context, string) ([]netip.Addr, error) {
					return []netip.Addr{other, second}, nil
				}

				if got := m.target(context.Background(), "discord.com").DNS; got != c.want {
					t.Fatalf("dns = %q, want %q", got, c.want)
				}
			})
		}
	}
}

func TestTargetDetectsSNIBlocking(t *testing.T) {
	m := fake(other, func(ip netip.Addr, sni string) tlscheck.Result {
		switch {
		case ip == real1 && sni == "discord.com":
			return tlscheck.Timeout
		case ip == real1 && sni == "example.com":
			return tlscheck.OK
		}
		t.Errorf("unexpected check of %s with SNI %s", ip, sni)
		return tlscheck.ConnectFailed
	})
	m.system = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{other, real1}, nil
	}

	got := m.target(context.Background(), "discord.com")

	if got.TLS != tlscheck.Timeout || got.ControlSNI != tlscheck.OK || got.Status != statusSNIBlocked {
		t.Fatalf("tls=%q control=%q status=%q", got.TLS, got.ControlSNI, got.Status)
	}
}

func TestMeasureOmitsErrorTextAndLocalAddresses(t *testing.T) {
	raw := errors.New("read tcp 192.168.1.20:5555->1.1.1.1:443: reset")
	fail := func(context.Context, string) ([]netip.Addr, error) {
		return nil, &net.OpError{Op: "read", Err: raw}
	}
	m := measurer{system: fail, doh: fail, check: nil}
	var out bytes.Buffer

	code := run(context.Background(), []string{"measure"}, app{measure: m}, &out, &bytes.Buffer{})

	var got report
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if got.Summary != summaryOffline || len(got.Targets) != 4 || strings.Contains(out.String(), "192.168") {
		t.Fatalf("output: %s", out.String())
	}
}

func TestRunRejectsUnknownCommand(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"measure", "x"}} {
		var errOut bytes.Buffer
		code := run(context.Background(), args, app{}, &bytes.Buffer{}, &errOut)
		if code != 2 || !strings.Contains(errOut.String(), "usage") {
			t.Errorf("args=%v code=%d", args, code)
		}
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestRunReportsWriteFailure(t *testing.T) {
	code := run(context.Background(), []string{"measure"}, app{measure: fake(real1, always(tlscheck.OK))}, brokenWriter{}, &bytes.Buffer{})

	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
}

func TestRunMeasureInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := app{measure: fake(real1, always(tlscheck.Timeout))}
	var out, errOut bytes.Buffer

	code := run(ctx, []string{"measure"}, a, &out, &errOut)

	if code != scan.ExitError || out.Len() != 0 || !strings.Contains(errOut.String(), "interrupted") {
		t.Fatalf("code %d out %q stderr %q", code, out.String(), errOut.String())
	}
}
