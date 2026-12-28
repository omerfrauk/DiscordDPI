// Package engine runs ByeDPI (ciadpi) as a SOCKS5 proxy on the loopback interface.
package engine

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"time"

	"discorddpi/probe/internal/tlscheck"
)

// The errors carry no system error text, which can hold paths and addresses.
var (
	ErrStart    = errors.New("engine could not be started")
	ErrExited   = errors.New("engine exited early")
	ErrNotReady = errors.New("engine did not open its port in time")
	ErrStop     = errors.New("engine could not be stopped")
)

const (
	loopback     = "127.0.0.1"
	pollInterval = 20 * time.Millisecond
	// settleTime catches a process that dies although the port answers, as
	// happens when another program took the port first.
	settleTime = 100 * time.Millisecond
)

var readyTimeout = 3 * time.Second

// Engine is a running ciadpi process.
type Engine struct {
	cmd      *exec.Cmd
	port     int
	done     chan struct{} // closed once the process has been reaped
	stopOnce sync.Once
	stopErr  error
}

// Start runs binary with args on a free loopback port and returns once the port
// accepts connections. Cancelling ctx kills the process, also after Start returned.
func Start(ctx context.Context, binary string, args []string) (*Engine, error) {
	port, err := freePort(0)
	if err != nil {
		return nil, ErrStart
	}
	return start(ctx, binary, args, port)
}

// StartHTTP is like Start for an HTTP proxy. It uses port if that is free, so a
// client that is already running can reconnect, and any free port otherwise.
func StartHTTP(ctx context.Context, binary string, args []string, port int) (*Engine, error) {
	free, err := freePort(port)
	if err != nil && port != 0 {
		free, err = freePort(0)
	}
	if err != nil {
		return nil, ErrStart
	}
	return start(ctx, binary, append(slices.Clone(args), "-G"), free)
}

func start(ctx context.Context, binary string, args []string, port int) (*Engine, error) {
	full := append(slices.Clone(args), "-i", loopback, "-p", strconv.Itoa(port))
	e := &Engine{cmd: exec.CommandContext(ctx, binary, full...), port: port, done: make(chan struct{})}
	hideWindow(e.cmd)
	if err := e.cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrStart
	}
	tieToParent(e.cmd.Process)
	go func() {
		e.cmd.Wait() // the exit status adds nothing: any exit before Stop is a failure
		close(e.done)
	}()
	if err := e.waitReady(ctx); err != nil {
		return nil, errors.Join(err, e.Stop())
	}
	return e, nil
}

func freePort(port int) (int, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(loopback, strconv.Itoa(port)))
	if err != nil {
		return 0, err
	}
	bound := listener.Addr().(*net.TCPAddr).Port
	return bound, listener.Close()
}

func (e *Engine) waitReady(ctx context.Context) error {
	deadline := time.After(readyTimeout)
	var dialer net.Dialer
	wait := pollInterval
	listening := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-e.done:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrExited
		case <-deadline:
			return ErrNotReady
		case <-time.After(wait):
		}
		if listening {
			if !e.Running() {
				continue // the next pass reports the exit
			}
			return nil
		}
		conn, err := dialer.DialContext(ctx, "tcp", e.address())
		if err == nil {
			conn.Close()
			listening, wait = true, settleTime
		}
	}
}

func (e *Engine) address() string {
	return net.JoinHostPort(loopback, strconv.Itoa(e.port))
}

// Port is the loopback port the proxy listens on.
func (e *Engine) Port() int { return e.port }

// Done is closed once the process has exited.
func (e *Engine) Done() <-chan struct{} { return e.done }

// Running reports whether the process is still alive.
func (e *Engine) Running() bool {
	select {
	case <-e.done:
		return false
	default:
		return true
	}
}

// ExitedWithin reports whether the process has exited, waiting up to wait for it.
func (e *Engine) ExitedWithin(wait time.Duration) bool {
	if !e.Running() {
		return true
	}
	select {
	case <-e.done:
		return true
	case <-time.After(wait):
		return false
	}
}

// Dialer connects through the proxy. It takes IP addresses only, so that names
// are never resolved outside DoH.
func (e *Engine) Dialer() tlscheck.Dialer { return DialerFor(e.port) }

// DialerFor is Dialer for the engine on port. An HTTP engine speaks SOCKS5 as well.
func DialerFor(port int) tlscheck.Dialer {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dialSOCKS(ctx, net.JoinHostPort(loopback, strconv.Itoa(port)), network, addr)
	}
}

// Stop kills the process and waits for it. It is safe to call more than once.
func (e *Engine) Stop() error {
	e.stopOnce.Do(func() {
		err := e.cmd.Process.Kill()
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			e.stopErr = ErrStop
			return
		}
		<-e.done
	})
	return e.stopErr
}
