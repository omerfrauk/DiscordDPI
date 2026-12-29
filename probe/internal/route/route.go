// Package route opens connections to host names without the system's DNS server,
// which some providers use to block Discord.
package route

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"
)

const (
	dialTimeout = 20 * time.Second
	cacheTime   = 5 * time.Minute
	// ByeDPI keeps only ten connections waiting and refuses the rest of a burst.
	attempts   = 6
	retryPause = 40 * time.Millisecond
)

var errNoAddress = errors.New("no address")

// Resolver returns the addresses of host.
type Resolver func(ctx context.Context, host string) ([]netip.Addr, error)

// Route connects to hosts. Its fields must not change once it is used.
type Route struct {
	// Resolve must not use the system resolver, which can be forged.
	Resolve Resolver
	// Fallback is asked if Resolve has no answer. It may be nil.
	Fallback Resolver
	Dial     func(ctx context.Context, network, addr string) (net.Conn, error)

	mu      sync.Mutex
	known   map[string]answer
	journal journal
}

type answer struct {
	addrs []netip.Addr
	until time.Time
}

// Connect opens a connection to host, which is a name or an IP address.
func (r *Route) Connect(ctx context.Context, host string, port uint16) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	entry := r.journal.entry(host)
	entry.opened.Add(1)
	addrs, err := r.lookup(ctx, host)
	if err != nil {
		entry.unresolved.Add(1)
		return nil, err
	}
	for attempt := range attempts {
		var conn net.Conn
		addr := addrs[attempt%len(addrs)]
		conn, err = r.Dial(ctx, "tcp", netip.AddrPortFrom(addr, port).String())
		if err == nil {
			return &counted{Conn: conn, entry: entry}, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryPause << attempt):
			continue
		}
		break
	}
	entry.refused.Add(1)
	r.mu.Lock()
	delete(r.known, host) // the addresses may have changed
	r.mu.Unlock()
	return nil, err
}

func (r *Route) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr}, nil
	}
	r.mu.Lock()
	saved := r.known[host]
	r.mu.Unlock()
	if time.Now().Before(saved.until) {
		return saved.addrs, nil
	}
	addrs, err := r.Resolve(ctx, host)
	if err != nil || len(addrs) == 0 {
		if len(saved.addrs) > 0 {
			return saved.addrs, nil // old addresses usually still work
		}
		return r.fallback(ctx, host)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.known == nil {
		r.known = map[string]answer{}
	}
	r.known[host] = answer{addrs: addrs, until: time.Now().Add(cacheTime)}
	return addrs, nil
}

func (r *Route) fallback(ctx context.Context, host string) ([]netip.Addr, error) {
	if r.Fallback == nil {
		return nil, errNoAddress
	}
	found, err := r.Fallback(ctx, host)
	if err != nil {
		return nil, errNoAddress // the error text can hold addresses
	}
	var addrs []netip.Addr
	for _, addr := range found {
		// The app's own hosts lines point at loopback and would lead back here.
		if !addr.IsLoopback() && !addr.IsUnspecified() {
			addrs = append(addrs, addr)
		}
	}
	if len(addrs) == 0 {
		return nil, errNoAddress
	}
	return addrs, nil
}

// Join copies in both directions until both sides have ended, then closes them.
func Join(a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	var both sync.WaitGroup
	both.Go(func() { pipe(a, b) })
	both.Go(func() { pipe(b, a) })
	both.Wait()
}

// pipe copies until from ends, then tells to that nothing more follows.
func pipe(to, from net.Conn) {
	_, err := io.Copy(to, from)
	if half, ok := to.(interface{ CloseWrite() error }); ok && err == nil {
		half.CloseWrite()
		return
	}
	to.Close()
	from.Close()
}
