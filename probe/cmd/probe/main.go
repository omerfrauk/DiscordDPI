// Command probe diagnoses how an ISP blocks Discord and finds a way through.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"discorddpi/probe/internal/dns"
	"discorddpi/probe/internal/engine"
	"discorddpi/probe/internal/strategy"
	"discorddpi/probe/internal/tlscheck"
)

const httpsPort = 443

const usage = "usage: probe measure | probe scan [--engine path] [--strategies path]"

// Defaults are relative to the repository root.
const (
	defaultStrategies = "shared/strategies.json"
	engineBase        = "third_party/byedpi/ciadpi"
)

var dohEndpoints = []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/resolve"}

// app holds what the commands need.
type app struct {
	measure measurer
	scan    scanner
}

func defaultEngine() string {
	if runtime.GOOS == "windows" {
		return engineBase + ".exe"
	}
	return engineBase
}

func lookupDoH(ctx context.Context, host string) ([]netip.Addr, error) {
	return dns.LookupDoH(ctx, dohEndpoints, host)
}

func newMeasurer() measurer {
	var dialer net.Dialer
	return measurer{
		system: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		},
		doh: lookupDoH,
		check: func(ctx context.Context, ip netip.Addr, sni string) tlscheck.Result {
			return tlscheck.Check(ctx, dialer.DialContext, ip, httpsPort, sni, nil)
		},
	}
}

func newScanner() scanner {
	return scanner{
		resolve: lookupDoH,
		start: func(ctx context.Context, binary string, args []string) (proxy, error) {
			running, err := engine.Start(ctx, binary, args)
			if err != nil {
				return nil, err // not a typed nil inside the interface
			}
			return running, nil
		},
		check: func(ctx context.Context, d tlscheck.Dialer, ip netip.Addr, sni string) tlscheck.Result {
			return tlscheck.Check(ctx, d, ip, httpsPort, sni, nil)
		},
	}
}

// run executes one command and returns the process exit code.
func run(ctx context.Context, args []string, a app, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "measure":
		report := a.measure.measure(ctx)
		// Cancelled checks look like timeouts, so the report would be false.
		if ctx.Err() != nil {
			return interrupted(stderr)
		}
		return printJSON(report, exitOK, stdout, stderr)
	case len(args) >= 1 && args[0] == "scan":
		return runScan(ctx, args[1:], a.scan, stdout, stderr)
	}
	fmt.Fprintln(stderr, usage)
	return 2
}

func runScan(ctx context.Context, args []string, s scanner, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("scan", flag.ContinueOnError)
	flags.SetOutput(stderr)
	binary := flags.String("engine", defaultEngine(), "path to ciadpi")
	path := flags.String("strategies", defaultStrategies, "path to the strategy list")
	if err := flags.Parse(args); err != nil {
		return exitError
	}
	if flags.NArg() > 0 {
		fmt.Fprintln(stderr, usage)
		return exitError
	}
	strategies, err := loadStrategies(*path)
	if err != nil {
		fmt.Fprintln(stderr, "probe:", err)
		return exitError
	}
	report, err := s.scan(ctx, *binary, strategies)
	if ctx.Err() != nil {
		return interrupted(stderr)
	}
	if err != nil {
		fmt.Fprintln(stderr, "probe:", err)
		return exitError
	}
	return printJSON(report, report.exitCode(), stdout, stderr)
}

func interrupted(stderr io.Writer) int {
	fmt.Fprintln(stderr, "probe: interrupted, no result")
	return exitError
}

func loadStrategies(path string) ([]strategy.Strategy, error) {
	file, err := os.Open(path)
	if err != nil {
		// The system error would repeat the path, which can name the user.
		return nil, fmt.Errorf("cannot open the strategy list")
	}
	defer file.Close()
	list, err := strategy.Load(file, runtime.GOOS)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("no strategy for %s", runtime.GOOS)
	}
	return list, nil
}

func printJSON(value any, code int, stdout, stderr io.Writer) int {
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		fmt.Fprintln(stderr, "probe: cannot write report")
		return exitError
	}
	return code
}

func main() {
	// Cancelling on a signal lets a running engine be killed before exit.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	a := app{measure: newMeasurer(), scan: newScanner()}
	code := run(ctx, os.Args[1:], a, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
