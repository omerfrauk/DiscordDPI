package main

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"discorddpi/probe/internal/dns"
	"discorddpi/probe/internal/tlscheck"
)

const (
	controlHost   = "example.com"
	lookupTimeout = 5 * time.Second
	// maxSystemChecks bounds the certificate checks on a suspicious system answer.
	maxSystemChecks = 3
)

var targetHosts = []string{"discord.com", "gateway.discord.gg", "cdn.discordapp.com", "updates.discord.com"}

const (
	statusOK           = "ok"
	statusSNIBlocked   = "sni-blocked"
	statusBadCert      = "bad-cert"
	statusUnreachable  = "unreachable"
	statusInconclusive = "inconclusive"
	statusUnknown      = "unknown"
)

const (
	summaryOK           = "ok"
	summaryBlocked      = "blocked"
	summaryOffline      = "offline"
	summaryInconclusive = "inconclusive"
)

type lookupFunc func(ctx context.Context, host string) ([]netip.Addr, error)

// measurer holds the network operations, so tests can replace them.
type measurer struct {
	system lookupFunc
	doh    lookupFunc
	check  func(ctx context.Context, ip netip.Addr, sni string) tlscheck.Result
}

// report is the printed output. It holds no error text and no private address.
type report struct {
	Summary string         `json:"summary"`
	Control bool           `json:"control_ok"`
	Targets []targetReport `json:"targets"`
}

type targetReport struct {
	Host        string          `json:"host"`
	DNS         dns.Verdict     `json:"dns"`
	SystemAddrs []netip.Addr    `json:"system_addrs,omitempty"`
	DoHAddrs    []netip.Addr    `json:"doh_addrs,omitempty"`
	TLS         tlscheck.Result `json:"tls,omitempty"`
	ControlSNI  tlscheck.Result `json:"control_sni,omitempty"`
	Status      string          `json:"status"`
}

func (m measurer) measure(ctx context.Context) report {
	targets := make([]targetReport, len(targetHosts))
	var control bool
	var wg sync.WaitGroup
	for i, host := range targetHosts {
		wg.Go(func() { targets[i] = m.target(ctx, host) })
	}
	wg.Go(func() { control = m.control(ctx) })
	wg.Wait()
	return report{Summary: summarize(targets, control), Control: control, Targets: targets}
}

// control tells whether an unrelated site works without DoH.
func (m measurer) control(ctx context.Context) bool {
	addrs, err := m.lookup(ctx, m.system, controlHost)
	if err != nil || len(addrs) == 0 {
		return false
	}
	return m.check(ctx, addrs[0], controlHost) == tlscheck.OK
}

func (m measurer) lookup(ctx context.Context, f lookupFunc, host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	return f(ctx, host)
}

func (m measurer) target(ctx context.Context, host string) targetReport {
	system, sysErr := m.lookup(ctx, m.system, host)
	doh, dohErr := m.doh(ctx, host)
	if dohErr != nil {
		doh = nil
	}
	verdict := dns.Compare(system, sysErr, doh)
	if verdict == dns.Forged {
		verdict = m.checkSystem(ctx, system, host)
	}
	result := targetReport{
		Host:        host,
		DNS:         verdict,
		SystemAddrs: publicOnly(system),
		DoHAddrs:    publicOnly(doh),
		Status:      statusUnknown,
	}
	if len(doh) == 0 {
		return result
	}
	result.TLS = m.check(ctx, doh[0], host)
	result.ControlSNI = m.check(ctx, doh[0], controlHost)
	result.Status = targetStatus(result.TLS, result.ControlSNI)
	return result
}

// checkSystem settles a provisional Forged verdict using the system addresses.
// A valid certificate clears it. A reset or timeout does not show who answered,
// possibly because the SNI itself is blocked, so the verdict is then Unknown.
func (m measurer) checkSystem(ctx context.Context, addrs []netip.Addr, host string) dns.Verdict {
	verdict := dns.Forged
	for _, ip := range addrs[:min(len(addrs), maxSystemChecks)] {
		switch m.check(ctx, ip, host) {
		case tlscheck.OK:
			return dns.OK
		case tlscheck.Reset, tlscheck.Timeout:
			verdict = dns.Unknown
		}
	}
	return verdict
}

// targetStatus blames the SNI only if the same address answers the control SNI.
func targetStatus(trueSNI, control tlscheck.Result) string {
	switch trueSNI {
	case tlscheck.OK:
		return statusOK
	case tlscheck.BadCert:
		return statusBadCert
	case tlscheck.ConnectFailed:
		return statusUnreachable
	}
	if control == tlscheck.OK || control == tlscheck.BadCert {
		return statusSNIBlocked
	}
	return statusInconclusive
}

// summarize gives the overall verdict. Offline wins: without any DoH answer and
// without a working control connection there is no evidence of blocking.
func summarize(targets []targetReport, controlOK bool) string {
	var answered, blocked bool
	allOK := true
	for _, t := range targets {
		answered = answered || len(t.DoHAddrs) > 0
		blocked = blocked || t.Status == statusSNIBlocked || t.DNS == dns.Forged || t.DNS == dns.NXDomain
		allOK = allOK && t.Status == statusOK && t.DNS == dns.OK
	}
	switch {
	case !answered && !controlOK:
		return summaryOffline
	case blocked:
		return summaryBlocked
	case allOK:
		return summaryOK
	default:
		return summaryInconclusive
	}
}

// publicOnly keeps addresses that cannot identify the user or their network.
func publicOnly(addrs []netip.Addr) []netip.Addr {
	carrierNAT := netip.MustParsePrefix("100.64.0.0/10")
	var public []netip.Addr
	for _, addr := range addrs {
		a := addr.Unmap()
		if a.IsGlobalUnicast() && !a.IsPrivate() && !carrierNAT.Contains(a) {
			public = append(public, a)
		}
	}
	return public
}
