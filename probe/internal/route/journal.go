package route

import (
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// otherHosts stands for every host that is not Discord's, so the journal does not
// tell what else was opened inside Discord.
const otherHosts = "diğer"

var discordDomains = []string{
	"discord.com", "discord.gg", "discord.media", "discordapp.com", "discordapp.net", "discordcdn.com",
}

// journal counts how connections ended, by host.
type journal struct {
	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct{ opened, answered, unresolved, refused atomic.Int32 }

func (j *journal) entry(host string) *entry {
	name := otherHosts
	for _, domain := range discordDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			name = host
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.entries == nil {
		j.entries = map[string]*entry{}
	}
	if j.entries[name] == nil {
		j.entries[name] = &entry{}
	}
	return j.entries[name]
}

// Journal describes all connections so far: Discord's host names and numbers only.
// A blocked host shows connections without answers.
func (r *Route) Journal() string {
	r.journal.mu.Lock()
	defer r.journal.mu.Unlock()
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(r.journal.entries)) {
		e := r.journal.entries[name]
		fmt.Fprintf(&b, "%s: %d bağlantı, %d yanıt, %d adres bulunamadı, %d bağlanamadı\r\n",
			name, e.opened.Load(), e.answered.Load(), e.unresolved.Load(), e.refused.Load())
	}
	return b.String()
}

// counted notes when the first byte arrives.
type counted struct {
	net.Conn
	entry *entry
	once  sync.Once
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.once.Do(func() { c.entry.answered.Add(1) })
	}
	return n, err
}

// CloseWrite passes a half close on, or closes everything if that is impossible.
func (c *counted) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return c.Conn.Close()
}
