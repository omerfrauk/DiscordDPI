package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"discorddpi/probe/internal/engine"
	"discorddpi/probe/internal/gateway"
	"discorddpi/probe/internal/launcher"
	"discorddpi/probe/internal/route"
)

const (
	// reportFile stays on this computer. It holds Discord's host names and numbers.
	reportFile     = "durum.txt"
	reportInterval = 3 * time.Second
)

var errNoEngine = errors.New("engine is not running")

// connection is the way from Discord through the gateway and ByeDPI.
type connection struct {
	binary, report string
	route          *route.Route
	engine         atomic.Pointer[engine.Engine]
	args           atomic.Pointer[string]
	status         atomic.Int32
}

// guarded is an engine with the gateway in front of it.
type guarded struct {
	*engine.Engine
	gateway *gateway.Gateway
}

func (g guarded) Port() int   { return g.gateway.Port() }
func (g guarded) Stop() error { return errors.Join(g.gateway.Close(), g.Engine.Stop()) }

func (c *connection) start(ctx context.Context, args []string, port int) (launcher.Engine, error) {
	front, err := gateway.Listen(port, c.route.Connect)
	if err != nil {
		return nil, err
	}
	started, err := engine.Start(ctx, c.binary, args)
	if err != nil {
		front.Close()
		return nil, err // not a typed nil inside the interface
	}
	c.engine.Store(started)
	joined := strings.Join(args, " ")
	c.args.Store(&joined)
	return guarded{started, front}, nil
}

func (c *connection) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	running := c.engine.Load()
	if running == nil {
		return nil, errNoEngine
	}
	return running.Dialer()(ctx, network, addr)
}

func systemLookup(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
}

// keepReport writes what happened to the connections, for when Discord gets stuck.
func (c *connection) keepReport() {
	last := ""
	for {
		args := "-"
		if used := c.args.Load(); used != nil {
			args = *used
		}
		text := fmt.Sprintf("DiscordDPI durum: %d\r\nayar: %s\r\n%s", c.status.Load(), args, c.route.Journal())
		if text != last && os.WriteFile(c.report, []byte(text), 0o600) == nil {
			last = text
		}
		time.Sleep(reportInterval)
	}
}
