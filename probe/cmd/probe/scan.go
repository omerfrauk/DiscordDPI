package main

import (
	"context"
	"fmt"
	"net/netip"
	"time"

	"discorddpi/probe/internal/engine"
	"discorddpi/probe/internal/strategy"
	"discorddpi/probe/internal/tlscheck"
)

const (
	// attemptsPerTarget is how often in a row every target must succeed.
	attemptsPerTarget = 3
	// exitGrace is how long a failed check waits for a dying engine to exit:
	// its sockets can close before the process has been reaped.
	exitGrace = 100 * time.Millisecond
)

const (
	exitOK         = 0
	exitError      = 1
	exitNoStrategy = 2
)

// proxy is the part of engine.Engine that a scan uses.
type proxy interface {
	Dialer() tlscheck.Dialer
	ExitedWithin(wait time.Duration) bool
	Stop() error
}

// scanner holds the outside operations, so tests can replace them.
type scanner struct {
	resolve lookupFunc
	start   func(ctx context.Context, binary string, args []string) (proxy, error)
	check   func(ctx context.Context, d tlscheck.Dialer, ip netip.Addr, sni string) tlscheck.Result
}

// scanReport is the printed output of a scan.
type scanReport struct {
	Winner     string           `json:"winner,omitempty"`
	Strategies []strategyReport `json:"strategies"`
}

type strategyReport struct {
	ID          string          `json:"id"`
	Args        []string        `json:"args"`
	OK          bool            `json:"ok"`
	EngineError string          `json:"engine_error,omitempty"`
	Targets     []attemptReport `json:"targets,omitempty"`
}

type attemptReport struct {
	Host    string            `json:"host"`
	Results []tlscheck.Result `json:"results"`
}

type hostAddr struct {
	host string
	ip   netip.Addr
}

// exitCode keeps "no strategy works" apart from "a strategy could not be tried".
func (r scanReport) exitCode() int {
	if r.Winner != "" {
		return exitOK
	}
	for _, s := range r.Strategies {
		if s.EngineError != "" {
			return exitError
		}
	}
	return exitNoStrategy
}

// scan tries the strategies in order and stops at the first that works.
func (s scanner) scan(ctx context.Context, binary string, strategies []strategy.Strategy) (scanReport, error) {
	report := scanReport{Strategies: []strategyReport{}}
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

func (s scanner) resolveTargets(ctx context.Context) ([]hostAddr, error) {
	targets := make([]hostAddr, 0, len(targetHosts))
	for _, host := range targetHosts {
		addrs, err := s.resolve(ctx, host)
		if err != nil || len(addrs) == 0 {
			// The lookup error is dropped: it can contain the local address.
			return nil, fmt.Errorf("no DoH answer for %s", host)
		}
		targets = append(targets, hostAddr{host: host, ip: addrs[0]})
	}
	return targets, nil
}

func (s scanner) try(ctx context.Context, binary string, candidate strategy.Strategy, targets []hostAddr) strategyReport {
	report := strategyReport{ID: candidate.ID, Args: candidate.Args}
	running, err := s.start(ctx, binary, candidate.Args)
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
func finish(running proxy, passed bool) string {
	var wait time.Duration
	if !passed {
		wait = exitGrace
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
func (s scanner) attempt(ctx context.Context, d tlscheck.Dialer, targets []hostAddr) ([]attemptReport, bool) {
	var reports []attemptReport
	for _, target := range targets {
		report := attemptReport{Host: target.host}
		for range attemptsPerTarget {
			result := s.check(ctx, d, target.ip, target.host)
			report.Results = append(report.Results, result)
			if result != tlscheck.OK {
				return append(reports, report), false
			}
		}
		reports = append(reports, report)
	}
	return reports, true
}
