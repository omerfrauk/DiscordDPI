package engine

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	helperMode = "PROBE_ENGINE_HELPER"
	helperArgs = "PROBE_ENGINE_HELPER_ARGS"
)

// TestMain lets the test binary stand in for ciadpi.
func TestMain(m *testing.M) {
	switch os.Getenv(helperMode) {
	case "":
		os.Exit(m.Run())
	case "exit":
		os.Exit(3)
	case "hang":
		time.Sleep(time.Minute)
	case "listen":
		serveHelper()
	}
	os.Exit(0)
}

func serveHelper() {
	if path := os.Getenv(helperArgs); path != "" {
		os.WriteFile(path, []byte(strings.Join(os.Args[1:], "\n")), 0o600)
	}
	n := len(os.Args)
	listener, err := net.Listen("tcp", net.JoinHostPort(os.Args[n-3], os.Args[n-1]))
	if err != nil {
		os.Exit(1)
	}
	time.AfterFunc(time.Minute, func() { os.Exit(0) })
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go func() { io.Copy(io.Discard, conn); conn.Close() }()
	}
}

func startHelper(t *testing.T, ctx context.Context, mode string, args []string) (*Engine, error) {
	t.Helper()
	t.Setenv(helperMode, mode)
	e, err := Start(ctx, os.Args[0], args)
	if e != nil {
		t.Cleanup(func() { e.Stop() })
	}
	return e, err
}

func accepts(port int) bool {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func TestStartReportsImmediateExit(t *testing.T) {
	e, err := startHelper(t, context.Background(), "exit", nil)

	if e != nil || !errors.Is(err, ErrExited) {
		t.Fatalf("engine=%v err=%v", e, err)
	}
}

func TestStartReportsMissingBinary(t *testing.T) {
	e, err := Start(context.Background(), "/nonexistent/ciadpi", nil)

	if e != nil || !errors.Is(err, ErrStart) || strings.Contains(err.Error(), "nonexistent") {
		t.Fatalf("engine=%v err=%v", e, err)
	}
}

func TestStartReportsReadinessTimeout(t *testing.T) {
	old := readyTimeout
	readyTimeout = 200 * time.Millisecond
	t.Cleanup(func() { readyTimeout = old })

	e, err := startHelper(t, context.Background(), "hang", nil)

	if e != nil || !errors.Is(err, ErrNotReady) {
		t.Fatalf("engine=%v err=%v", e, err)
	}
}

func TestStartHonoursCancelledContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	e, err := startHelper(t, ctx, "hang", nil)

	if e != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("engine=%v err=%v", e, err)
	}
}

func TestStartBindsLoopback(t *testing.T) {
	path := t.TempDir() + "/args"
	t.Setenv(helperArgs, path)
	input := make([]string, 2, 16)
	copy(input, []string{"--split", "1+s"})

	e, err := startHelper(t, context.Background(), "listen", input)
	if err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(path)
	want := []string{"--split", "1+s", "-i", "127.0.0.1", "-p", strconv.Itoa(e.Port())}
	if err != nil || !slices.Equal(strings.Split(string(got), "\n"), want) {
		t.Fatalf("args %q, err %v", got, err)
	}
	if extra := input[:3]; extra[2] != "" {
		t.Fatalf("input slice was written to: %q", extra)
	}
}

func TestStopKillsAndIsRepeatable(t *testing.T) {
	e, err := startHelper(t, context.Background(), "listen", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Running() {
		t.Fatal("not running after start")
	}

	first, second := e.Stop(), e.Stop()

	if first != nil || second != nil || e.Running() || accepts(e.Port()) {
		t.Fatalf("stop: %v %v running=%v", first, second, e.Running())
	}
}

func TestContextCancelKillsProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	e, err := startHelper(t, ctx, "listen", nil)
	if err != nil {
		t.Fatal(err)
	}

	cancel()

	select {
	case <-e.done:
	case <-time.After(5 * time.Second):
		t.Fatal("process survived cancellation")
	}
}

func TestExitedWithin(t *testing.T) {
	e, err := startHelper(t, context.Background(), "listen", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.ExitedWithin(0) || e.ExitedWithin(20*time.Millisecond) {
		t.Fatal("live process reported as exited")
	}

	// Killed behind the engine's back, so done closes only after Wait returns.
	if err := e.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}

	if !e.ExitedWithin(5 * time.Second) || !e.ExitedWithin(0) {
		t.Fatal("exit not reported")
	}
}
