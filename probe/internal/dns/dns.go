// Package dns looks up addresses over DoH and compares them with the system resolver.
package dns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"time"
)

// Verdict says how the system DNS answer relates to the DoH answer.
type Verdict string

const (
	OK       Verdict = "ok"
	Forged   Verdict = "forged"
	NXDomain Verdict = "nxdomain"
	Unknown  Verdict = "unknown"
)

// ErrNoAnswer means no DoH provider returned an address. It deliberately carries
// no network error text, which can contain the user's local address.
var ErrNoAnswer = errors.New("no DoH provider answered")

const (
	providerTimeout  = 5 * time.Second
	maxResponseBytes = 64 << 10
	typeA            = 1
)

type response struct {
	Status int `json:"Status"`
	Answer []struct {
		Type int    `json:"type"`
		Data string `json:"data"`
	} `json:"Answer"`
}

// LookupDoH returns the IPv4 addresses of host from the first endpoint that answers.
func LookupDoH(ctx context.Context, endpoints []string, host string) ([]netip.Addr, error) {
	for _, endpoint := range endpoints {
		if addrs, err := query(ctx, endpoint, host); err == nil {
			return addrs, nil
		}
	}
	return nil, fmt.Errorf("%w (%d tried)", ErrNoAnswer, len(endpoints))
}

func query(ctx context.Context, endpoint, host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()

	params := url.Values{"name": {host}, "type": {"A"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-json")

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http status %d", res.StatusCode)
	}
	return parse(io.LimitReader(res.Body, maxResponseBytes))
}

func parse(r io.Reader) ([]netip.Addr, error) {
	var body response
	if err := json.NewDecoder(r).Decode(&body); err != nil {
		return nil, err
	}
	if body.Status != 0 {
		return nil, fmt.Errorf("dns status %d", body.Status)
	}
	var addrs []netip.Addr
	for _, record := range body.Answer {
		if record.Type != typeA {
			continue
		}
		if addr, err := netip.ParseAddr(record.Data); err == nil && addr.Is4() {
			addrs = append(addrs, addr)
		}
	}
	if len(addrs) == 0 {
		return nil, errors.New("no address records")
	}
	return addrs, nil
}

// Compare judges the system resolver's answer against the DoH answer. Forged is
// provisional: a CDN may give each resolver different but genuine addresses.
func Compare(system []netip.Addr, sysErr error, doh []netip.Addr) Verdict {
	if len(doh) == 0 {
		return Unknown
	}
	var dnsErr *net.DNSError
	if errors.As(sysErr, &dnsErr) && dnsErr.IsNotFound {
		return NXDomain
	}
	if sysErr != nil || len(system) == 0 {
		return Unknown
	}
	for _, addr := range system {
		if slices.Contains(doh, addr.Unmap()) {
			return OK
		}
	}
	return Forged
}
