package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"discorddpi/probe/internal/engine"
	"discorddpi/probe/internal/scan"
	"discorddpi/probe/internal/strategy"
	"discorddpi/probe/internal/tlscheck"
)

type fakeProxy struct {
	id      string
	stopped *[]string
	dead    bool
	late    bool // the exit shows only to a caller that waits for it
	stopErr error
}

func (p fakeProxy) Dialer() tlscheck.Dialer { return nil }
func (p fakeProxy) ExitedWithin(wait time.Duration) bool {
	return p.dead || p.late && wait >= scan.ExitGrace
}
func (p fakeProxy) Stop() error { *p.stopped = append(*p.stopped, p.id); return p.stopErr }

// fakeScan makes the strategy ID the first argument; verdict decides each check.
type fakeScan struct {
	verdict func(id, sni string) tlscheck.Result
	broken  map[string]bool
	dies    map[string]bool
	late    map[string]bool
	stuck   map[string]bool
	stopped []string
	checks  []string
}

func (f *fakeScan) scanner() scan.Scanner {
	var current string
	return scan.Scanner{
		Resolve: func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{real1}, nil },
		Start: func(_ context.Context, _ string, args []string) (scan.Proxy, error) {
			current = args[0]
			if f.broken[current] {
				return nil, engine.ErrExited
			}
			p := fakeProxy{id: current, stopped: &f.stopped, dead: f.dies[current], late: f.late[current]}
			if f.stuck[current] {
				p.stopErr = engine.ErrStop
			}
			return p, nil
		},
		Check: func(_ context.Context, _ tlscheck.Dialer, _ netip.Addr, sni string) tlscheck.Result {
			f.checks = append(f.checks, current+" "+sni)
			return f.verdict(current, sni)
		},
	}
}

func list(ids ...string) []strategy.Strategy {
	var out []strategy.Strategy
	for _, id := range ids {
		out = append(out, strategy.Strategy{ID: id, Args: []string{id}})
	}
	return out
}

func onlyGood(id, _ string) tlscheck.Result {
	if id == "good" {
		return tlscheck.OK
	}
	return tlscheck.Timeout
}

func TestScanStopsAtFirstWinner(t *testing.T) {
	f := &fakeScan{verdict: onlyGood}

	got, err := f.scanner().Scan(context.Background(), "ciadpi", list("bad", "good", "later"))

	if err != nil || got.Winner != "good" || len(got.Strategies) != 2 || got.ExitCode() != scan.ExitOK {
		t.Fatalf("report %+v err %v", got, err)
	}
	if len(f.checks) != 1+3*len(scan.TargetHosts) || !slices.Equal(f.stopped, []string{"bad", "good"}) {
		t.Fatalf("checks %v stopped %v", f.checks, f.stopped)
	}
	if won := got.Strategies[1]; !won.OK || len(won.Targets) != 4 || len(won.Targets[3].Results) != 3 {
		t.Fatalf("winner report %+v", won)
	}
}

func TestScanFailsFastAndRequiresThreeOfThree(t *testing.T) {
	calls := 0
	f := &fakeScan{verdict: func(string, string) tlscheck.Result {
		if calls++; calls == 6 {
			return tlscheck.Reset
		}
		return tlscheck.OK
	}}

	got, err := f.scanner().Scan(context.Background(), "ciadpi", list("flaky"))

	if err != nil || got.Winner != "" || got.ExitCode() != scan.ExitNoStrategy || calls != 6 {
		t.Fatalf("report %+v err %v calls %d", got, err, calls)
	}
	targets := got.Strategies[0].Targets
	if len(targets) != 2 || !slices.Equal(targets[1].Results, []tlscheck.Result{"ok", "ok", "reset"}) {
		t.Fatalf("targets %+v", targets)
	}
}

func TestScanReportsEngineErrors(t *testing.T) {
	// The crashed engine passes every check, so only its exit can disqualify it.
	f := &fakeScan{
		verdict: func(id, sni string) tlscheck.Result {
			if id == "crash" {
				return tlscheck.OK
			}
			return onlyGood(id, sni)
		},
		broken: map[string]bool{"broken": true},
		dies:   map[string]bool{"crash": true},
	}

	got, err := f.scanner().Scan(context.Background(), "ciadpi", list("broken", "crash", "bad"))

	if err != nil || got.Winner != "" || got.ExitCode() != scan.ExitError {
		t.Fatalf("report %+v err %v", got, err)
	}
	s := got.Strategies
	if len(s) != 3 || s[0].EngineError == "" || s[0].Targets != nil || s[2].EngineError != "" {
		t.Fatalf("strategies %+v", s)
	}
	if s[1].OK || s[1].EngineError != engine.ErrExited.Error() {
		t.Fatalf("crashed %+v", s[1])
	}
}

func TestScanWaitsForExitAfterFailedCheck(t *testing.T) {
	f := &fakeScan{verdict: onlyGood, late: map[string]bool{"slow": true}}

	got, err := f.scanner().Scan(context.Background(), "ciadpi", list("slow"))

	if err != nil || got.ExitCode() != scan.ExitError || got.Strategies[0].EngineError != engine.ErrExited.Error() {
		t.Fatalf("report %+v err %v", got, err)
	}
}

func TestScanStopFailureCannotWin(t *testing.T) {
	f := &fakeScan{verdict: onlyGood, stuck: map[string]bool{"good": true}}

	got, err := f.scanner().Scan(context.Background(), "ciadpi", list("good"))

	if err != nil || got.Winner != "" || got.Strategies[0].OK || got.ExitCode() != scan.ExitError {
		t.Fatalf("report %+v err %v", got, err)
	}
	if got.Strategies[0].EngineError != engine.ErrStop.Error() {
		t.Fatalf("error %q", got.Strategies[0].EngineError)
	}
}

func TestScanKeepsFirstEngineError(t *testing.T) {
	f := &fakeScan{verdict: onlyGood, dies: map[string]bool{"a": true}, stuck: map[string]bool{"a": true}}

	got, err := f.scanner().Scan(context.Background(), "ciadpi", list("a"))

	if err != nil || got.Strategies[0].EngineError != engine.ErrExited.Error() {
		t.Fatalf("report %+v err %v", got, err)
	}
}

func TestRunScanInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakeScan{verdict: func(string, string) tlscheck.Result { return tlscheck.OK }}
	s := f.scanner()
	s.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		cancel()
		return nil, context.Canceled
	}
	args := []string{"scan", "--strategies", writeStrategies(t, "one")}
	var out, errOut bytes.Buffer

	code := run(ctx, args, app{scan: s}, &out, &errOut)

	if code != scan.ExitError || out.Len() != 0 || !strings.Contains(errOut.String(), "interrupted") {
		t.Fatalf("code %d out %q stderr %q", code, out.String(), errOut.String())
	}
}

func TestScanWinnerDespiteEarlierEngineError(t *testing.T) {
	f := &fakeScan{verdict: onlyGood, broken: map[string]bool{"broken": true}}

	got, err := f.scanner().Scan(context.Background(), "ciadpi", list("broken", "good"))

	if err != nil || got.Winner != "good" || got.ExitCode() != scan.ExitOK {
		t.Fatalf("report %+v err %v", got, err)
	}
}

func TestScanNeedsDoHAnswer(t *testing.T) {
	f := &fakeScan{verdict: onlyGood}
	s := f.scanner()
	s.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return nil, errors.New("read 192.168.1.2: reset")
	}

	_, err := s.Scan(context.Background(), "ciadpi", list("good"))

	if err == nil || strings.Contains(err.Error(), "192.168") || len(f.checks) != 0 {
		t.Fatalf("err %v checks %v", err, f.checks)
	}
}

func TestScanStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakeScan{verdict: func(string, string) tlscheck.Result { cancel(); return tlscheck.Timeout }}

	_, err := f.scanner().Scan(ctx, "ciadpi", list("a", "b"))

	if !errors.Is(err, context.Canceled) || len(f.stopped) != 1 {
		t.Fatalf("err %v stopped %v", err, f.stopped)
	}
}

func writeStrategies(t *testing.T, id string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s.json")
	body := `[{"id":"` + id + `","platforms":["darwin","windows"],"args":["--split","1+s"],` +
		`"udp_fake":{"count":1,"ttl":0,"payload_hex":"0001"}}]`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunScan(t *testing.T) {
	f := &fakeScan{verdict: func(string, string) tlscheck.Result { return tlscheck.OK }}
	path := writeStrategies(t, "one")
	var out bytes.Buffer

	code := run(context.Background(), []string{"scan", "--strategies", path}, app{scan: f.scanner()}, &out, &bytes.Buffer{})

	var got scan.Report
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || code != scan.ExitOK || got.Winner != "one" {
		t.Fatalf("code %d err %v out %s", code, err, out.String())
	}
}

func TestRunScanOperationalErrors(t *testing.T) {
	cases := [][]string{
		{"scan", "--strategies", "/nonexistent/s.json"},
		{"scan", "--bogus"},
		{"scan", "extra"},
		{"scan", "--strategies", os.DevNull},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		code := run(context.Background(), args, app{}, &out, &errOut)
		if code != scan.ExitError || errOut.Len() == 0 || out.Len() != 0 {
			t.Errorf("args %v: code %d stderr %q", args, code, errOut.String())
		}
	}
}

func TestRunScanReportsWriteFailure(t *testing.T) {
	f := &fakeScan{verdict: onlyGood}
	args := []string{"scan", "--strategies", writeStrategies(t, "good")}

	code := run(context.Background(), args, app{scan: f.scanner()}, brokenWriter{}, &bytes.Buffer{})

	if code != scan.ExitError {
		t.Fatalf("code %d", code)
	}
}
