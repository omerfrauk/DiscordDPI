// Package scan finds a ByeDPI strategy that gets through to Discord.
package scan

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"discorddpi/probe/internal/dns"
	"discorddpi/probe/internal/engine"
	"discorddpi/probe/internal/strategy"
	"discorddpi/probe/internal/tlscheck"
)

const (
	// AttemptsPerTarget is how often in a row every target must succeed.
	AttemptsPerTarget = 3
	// ExitGrace is how long a failed check waits for a dying engine to exit:
	// its sockets can close before the process has been reaped.
	ExitGrace = 100 * time.Millisecond
)

const (
	ExitOK         = 0
	ExitError      = 1
	ExitNoStrategy = 2
)

// Proxy is the part of engine.Engine that a scan uses.
type Proxy interface {
	Dialer() tlscheck.Dialer
	ExitedWithin(wait time.Duration) bool
	Stop() error
}

// Scanner holds the outside operations, so tests can replace them.
type Scanner struct {
	Resolve LookupFunc
	Start   func(ctx context.Context, binary string, args []string) (Proxy, error)
	Check   func(ctx context.Context, d tlscheck.Dialer, ip netip.Addr, sni string) tlscheck.Result
}

// Report is the printed output of a scan.
type Report struct {
	Winner     string           `json:"winner,omitempty"`
	Strategies []StrategyReport `json:"strategies"`
}

type StrategyReport struct {
	ID          string          `json:"id"`
	Args        []string        `json:"args"`
	OK          bool            `json:"ok"`
	EngineError string          `json:"engine_error,omitempty"`
	Targets     []AttemptReport `json:"targets,omitempty"`
}

type AttemptReport struct {
	Host    string            `json:"host"`
	Results []tlscheck.Result `json:"results"`
}

// LookupFunc resolves a host name.
type LookupFunc func(ctx context.Context, host string) ([]netip.Addr, error)

// TargetHosts must all work for a strategy to win.
var TargetHosts = []string{"discord.com", "gateway.discord.gg", "cdn.discordapp.com", "updates.discord.com"}

var dohEndpoints = []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/resolve"}

// HTTPSPort is the port every check connects to.
const HTTPSPort = 443

// LookupDoH resolves host over HTTPS, past any forged DNS answers.
func LookupDoH(ctx context.Context, host string) ([]netip.Addr, error) {
	return dns.LookupDoH(ctx, dohEndpoints, host)
}

// New returns a scanner that uses the real network and engine.
func New() Scanner {
	return Scanner{
		Resolve: LookupDoH,
		Start: func(ctx context.Context, binary string, args []string) (Proxy, error) {
			running, err := engine.Start(ctx, binary, args)
			if err != nil {
				return nil, err // not a typed nil inside the interface
			}
			return running, nil
		},
		Check: func(ctx context.Context, d tlscheck.Dialer, ip netip.Addr, sni string) tlscheck.Result {
			return tlscheck.Check(ctx, d, ip, HTTPSPort, sni, nil)
		},
	}
}

type hostAddr struct {
	host string
	ip   netip.Addr
}

// ExitCode keeps "no strategy works" apart from "a strategy could not be tried".
func (r Report) ExitCode() int {
	if r.Winner != "" {
		return ExitOK
	}
	for _, s := range r.Strategies {
		if s.EngineError != "" {
			return ExitError
		}
	}
	return ExitNoStrategy
}

// Scan tries the strategies in order and stops at the first that works.
func (s Scanner) Scan(ctx context.Context, binary string, strategies []strategy.Strategy) (Report, error) {
	report := Report{Strategies: []StrategyReport{}}
	targets, err := s.resolveTargets(ctx)
	if err != nil {
		return report, err
	}
	for _, candidate := range strategies {
		result := s.try(ctx, binary, candidate, targets)
		if err := ctx.Err(); err != nil {
			return report, err
		}
		report.Strategies = append(report.Strategies, result)
		if result.OK {
			report.Winner = result.ID
			break
		}
	}
	return report, nil
}

func (s Scanner) resolveTargets(ctx context.Context) ([]hostAddr, error) {
	targets := make([]hostAddr, 0, len(TargetHosts))
	for _, host := range TargetHosts {
		addrs, err := s.Resolve(ctx, host)
		if err != nil || len(addrs) == 0 {
			// The lookup error is dropped: it can contain the local address.
			return nil, fmt.Errorf("no DoH answer for %s", host)
		}
		targets = append(targets, hostAddr{host: host, ip: addrs[0]})
	}
	return targets, nil
}

func (s Scanner) try(ctx context.Context, binary string, candidate strategy.Strategy, targets []hostAddr) StrategyReport {
	report := StrategyReport{ID: candidate.ID, Args: candidate.Args}
	running, err := s.Start(ctx, binary, candidate.Args)
	if err != nil {
		report.EngineError = err.Error()
		return report
	}
	report.Targets, report.OK = s.attempt(ctx, running.Dialer(), targets)
	report.EngineError = finish(running, report.OK)
	// A strategy whose engine misbehaved must never win.
	report.OK = report.OK && report.EngineError == ""
	return report
}

// finish stops the engine and returns the first thing that went wrong with it.
func finish(running Proxy, passed bool) string {
	var wait time.Duration
	if !passed {
		wait = ExitGrace
	}
	// A dead engine makes every check fail, which says nothing about the strategy.
	exited := running.ExitedWithin(wait)
	stopErr := running.Stop()
	switch {
	case exited:
		return engine.ErrExited.Error()
	case stopErr != nil:
		return engine.ErrStop.Error()
	}
	return ""
}

// attempt checks each target repeatedly and gives up at the first failure.
func (s Scanner) attempt(ctx context.Context, d tlscheck.Dialer, targets []hostAddr) ([]AttemptReport, bool) {
	var reports []AttemptReport
	for _, target := range targets {
		report := AttemptReport{Host: target.host}
		for range AttemptsPerTarget {
			result := s.Check(ctx, d, target.ip, target.host)
			report.Results = append(report.Results, result)
			if result != tlscheck.OK {
				return append(reports, report), false
			}
		}
		reports = append(reports, report)
	}
	return reports, true
}
