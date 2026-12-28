// Package launcher keeps Discord connected through a local ByeDPI engine.
package launcher

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"discorddpi/probe/internal/scan"
	"discorddpi/probe/internal/strategy"
)

// DiscordState describes Discord as seen from outside.
type DiscordState int

const (
	NotRunning DiscordState = iota
	Proxied                 // running through our engine
	Unproxied               // running without it, for example opened from the desktop
)

// Discord controls the desktop app.
type Discord interface {
	Installed() bool
	State(port int) DiscordState
	Launch(port int) error
	// Quit closes Discord and reports whether it is gone. Ask the user first.
	Quit(ctx context.Context) bool
}

// Engine is a running proxy.
type Engine interface {
	Port() int
	Done() <-chan struct{}
	Stop() error
}

// Status is what the window shows.
type Status int

const (
	Off Status = iota
	Scanning
	Starting
	Stopping
	Ready // the engine runs, Discord is closed
	Connected
	NeedsRestart
	DiscordMissing
	NoStrategy
	ScanFailed
	EngineFailed
	DiscordWontQuit
	LaunchFailed
	PermissionDenied
	RedirectFailed
)

// ErrPermission means the user refused what a redirect needs.
var ErrPermission = errors.New("permission refused")

// View is a snapshot for the window.
type View struct {
	Status Status
	// RescanFailed is set when a search failed but the old connection was kept.
	RescanFailed bool
}

// Busy reports whether an operation is in progress.
func (v View) Busy() bool {
	return v.Status == Scanning || v.Status == Starting || v.Status == Stopping
}

// Command is a request from the user.
type Command int

const (
	Open    Command = iota
	Rescan          // like Open, but does not prefer the saved strategy
	Restart         // closes and reopens Discord
	Close           // closes Discord and stops the engine
	Quit            // like Close, then ends Run; overtakes a running search
)

const (
	refreshInterval = 3 * time.Second
	launchPoll      = 200 * time.Millisecond
	launchTimeout   = 15 * time.Second
	commandBacklog  = 8
)

// Deps are the outside operations, so tests can replace them.
type Deps struct {
	Strategies  []strategy.Strategy
	Scan        func(ctx context.Context, list []strategy.Strategy) (scan.Report, error)
	StartEngine func(ctx context.Context, args []string, port int) (Engine, error)
	Discord     Discord
	// Redirect sends Discord's updater to the engine on port. Nil if not needed.
	// It must be quick when the redirect is up already.
	Redirect func(ctx context.Context, port int) error
	Store    Store
	// Notify receives every change. It must not block.
	Notify func(View)
}

// Launcher runs one command at a time, so commands never interleave.
type Launcher struct {
	deps     Deps
	commands chan Command

	mu       sync.Mutex
	quitting bool
	cancelOp context.CancelFunc

	// Only the goroutine in Run uses the fields below.
	view      View
	engine    Engine
	strategy  string
	restarted bool
}

// New returns a launcher; Run starts it.
func New(deps Deps) *Launcher {
	return &Launcher{deps: deps, commands: make(chan Command, commandBacklog)}
}

// Do queues a command. It is safe to call from any goroutine.
func (l *Launcher) Do(c Command) {
	if c == Quit {
		l.mu.Lock()
		l.quitting = true
		if l.cancelOp != nil {
			l.cancelOp()
		}
		l.mu.Unlock()
	}
	select {
	case l.commands <- c:
	default: // the backlog is full of clicks that say the same
	}
}

// Run handles commands until Quit succeeds or ctx ends, then stops the engine.
func (l *Launcher) Run(ctx context.Context) {
	defer l.stopEngine()
	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()
	l.show(Off)
	for {
		select {
		case <-ctx.Done():
			return
		case c := <-l.commands:
			if l.handle(ctx, c) {
				return
			}
		case <-l.engineDone():
			l.recoverEngine(ctx)
		case <-ticker.C:
			l.refresh()
		}
	}
}

// handle runs one command and reports whether the launcher is finished.
func (l *Launcher) handle(ctx context.Context, c Command) bool {
	if c == Quit {
		if l.closeDiscord(ctx) {
			return true
		}
		l.mu.Lock()
		l.quitting = false
		l.mu.Unlock()
		return false
	}
	op, cancel := context.WithCancel(ctx)
	defer cancel()
	l.mu.Lock()
	if l.quitting {
		l.mu.Unlock()
		return false
	}
	l.cancelOp = cancel
	l.mu.Unlock()

	switch c {
	case Open:
		l.open(ctx, op, l.preferred())
	case Rescan:
		l.open(ctx, op, l.deps.Strategies)
	case Restart:
		l.restart(op)
	case Close:
		l.closeDiscord(op)
	}
	return false
}

// preferred puts the strategy that worked last time first.
func (l *Launcher) preferred() []strategy.Strategy {
	saved := l.deps.Store.Load().Strategy
	list := slices.Clone(l.deps.Strategies)
	slices.SortStableFunc(list, func(a, b strategy.Strategy) int {
		switch saved {
		case a.ID:
			return -1
		case b.ID:
			return 1
		}
		return 0
	})
	return list
}

// open needs both contexts: the engine must outlive the operation.
func (l *Launcher) open(ctx, op context.Context, list []strategy.Strategy) {
	if !l.deps.Discord.Installed() {
		l.show(DiscordMissing)
		return
	}
	l.show(Scanning)
	report, err := l.deps.Scan(op, list)
	if op.Err() != nil {
		return // Quit is next and shows its own status
	}
	i := slices.IndexFunc(list, func(s strategy.Strategy) bool { return s.ID == report.Winner })
	switch {
	case err != nil || (i < 0 && report.ExitCode() != scan.ExitNoStrategy):
		l.scanEnded(ScanFailed)
		return
	case i < 0:
		l.scanEnded(NoStrategy)
		return
	}
	l.show(Starting)
	// Restarting an engine that already runs this strategy would only cut connections.
	if l.engine == nil || l.engineGone() || l.strategy != list[i].ID {
		l.restarted = false
		if !l.startEngine(ctx, list[i]) {
			return
		}
	}
	if !l.redirect(op) {
		return
	}
	if l.deps.Discord.State(l.engine.Port()) == NotRunning {
		l.launch(op)
		return
	}
	l.settle()
}

// redirect reports whether Discord's updater can reach the engine.
func (l *Launcher) redirect(op context.Context) bool {
	if l.deps.Redirect == nil {
		return true
	}
	err := l.deps.Redirect(op, l.engine.Port())
	switch {
	case err == nil:
		return true
	case op.Err() != nil:
		return false // Quit is next and shows its own status
	case errors.Is(err, ErrPermission):
		l.redirectFailed(PermissionDenied)
	default:
		l.redirectFailed(RedirectFailed)
	}
	return false
}

// redirectFailed keeps a Discord that already runs through the engine connected.
func (l *Launcher) redirectFailed(status Status) {
	if l.deps.Discord.State(l.engine.Port()) == Proxied {
		l.settle()
		return
	}
	l.stopEngine() // so the message stays until the user tries again
	l.show(status)
}

// scanEnded keeps a connection that is still up when a search fails.
func (l *Launcher) scanEnded(failure Status) {
	if l.engine == nil || l.engineGone() {
		l.show(failure)
		return
	}
	l.settle()
	l.view.RescanFailed = true
	l.deps.Notify(l.view)
}

func (l *Launcher) startEngine(ctx context.Context, s strategy.Strategy) bool {
	port := l.deps.Store.Load().Port
	if l.engine != nil {
		port = l.engine.Port()
	}
	l.stopEngine()
	started, err := l.deps.StartEngine(ctx, s.Args, port)
	if err != nil {
		l.show(EngineFailed)
		return false
	}
	l.engine, l.strategy = started, s.ID
	// Without the file the next start is only slower.
	_ = l.deps.Store.Save(Settings{Strategy: s.ID, Port: started.Port()})
	return true
}

func (l *Launcher) restart(op context.Context) {
	if l.engine == nil {
		return
	}
	if !l.deps.Discord.Installed() {
		l.show(DiscordMissing)
		return
	}
	l.show(Starting)
	quit := l.deps.Discord.Quit(op)
	if op.Err() != nil {
		return
	}
	if !quit {
		l.show(DiscordWontQuit)
		return
	}
	if !l.redirect(op) {
		return
	}
	l.launch(op)
}

func (l *Launcher) launch(op context.Context) {
	if l.engineGone() {
		l.stopEngine()
		l.show(EngineFailed)
		return
	}
	if err := l.deps.Discord.Launch(l.engine.Port()); err != nil {
		l.show(LaunchFailed)
		return
	}
	// Discord needs a moment to appear, and looks closed until then.
	timeout := time.After(launchTimeout)
	for l.deps.Discord.State(l.engine.Port()) == NotRunning {
		select {
		case <-op.Done():
			return
		case <-timeout:
			l.show(LaunchFailed)
			return
		case <-time.After(launchPoll):
		}
	}
	l.settle()
}

// closeDiscord closes a Discord that depends on the engine, then stops the engine.
func (l *Launcher) closeDiscord(ctx context.Context) bool {
	if l.engine != nil && l.deps.Discord.State(l.engine.Port()) == Proxied {
		l.show(Stopping)
		if !l.deps.Discord.Quit(ctx) {
			l.show(DiscordWontQuit)
			return false
		}
	}
	l.stopEngine()
	l.show(Off)
	return true
}

// recoverEngine restarts a crashed engine once. It never opens Discord, which
// may be closed because the user closed it.
func (l *Launcher) recoverEngine(ctx context.Context) {
	i := slices.IndexFunc(l.deps.Strategies, func(s strategy.Strategy) bool { return s.ID == l.strategy })
	if l.restarted || i < 0 {
		l.stopEngine()
		l.show(EngineFailed)
		return
	}
	l.restarted = true
	if l.startEngine(ctx, l.deps.Strategies[i]) && l.redirect(ctx) {
		l.settle()
	}
}

// refresh follows changes made outside this app.
func (l *Launcher) refresh() {
	if l.engine == nil {
		return
	}
	status := l.runningStatus()
	if status == l.view.Status {
		return
	}
	// Keep the message until Discord is really gone.
	if l.view.Status == DiscordWontQuit && status == Connected {
		return
	}
	l.show(status)
}

func (l *Launcher) settle() { l.show(l.runningStatus()) }

func (l *Launcher) runningStatus() Status {
	switch l.deps.Discord.State(l.engine.Port()) {
	case Proxied:
		return Connected
	case Unproxied:
		return NeedsRestart
	default:
		return Ready
	}
}

func (l *Launcher) show(status Status) {
	l.view = View{Status: status}
	l.deps.Notify(l.view)
}

func (l *Launcher) engineDone() <-chan struct{} {
	if l.engine == nil {
		return nil // blocks forever in a select
	}
	return l.engine.Done()
}

func (l *Launcher) engineGone() bool {
	select {
	case <-l.engineDone():
		return true
	default:
		return false
	}
}

func (l *Launcher) stopEngine() {
	if l.engine == nil {
		return
	}
	// A failed kill leaves nothing to do; the job object ends it with this app.
	_ = l.engine.Stop()
	l.engine = nil
}
