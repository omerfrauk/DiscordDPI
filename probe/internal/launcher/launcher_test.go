package launcher

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"discorddpi/probe/internal/scan"
	"discorddpi/probe/internal/strategy"
)

type fakeEngine struct {
	port int
	done chan struct{}
	once sync.Once
}

func (e *fakeEngine) Port() int             { return e.port }
func (e *fakeEngine) Done() <-chan struct{} { return e.done }
func (e *fakeEngine) Stop() error           { e.once.Do(func() { close(e.done) }); return nil }

type fakeDiscord struct {
	missing, stubborn bool
	state             atomic.Int32 // read by the launcher at any time
	launches, quits   int
}

func (d *fakeDiscord) Installed() bool        { return !d.missing }
func (d *fakeDiscord) State(int) DiscordState { return DiscordState(d.state.Load()) }
func (d *fakeDiscord) set(s DiscordState)     { d.state.Store(int32(s)) }
func (d *fakeDiscord) Launch(int) error       { d.launches++; d.set(Proxied); return nil }
func (d *fakeDiscord) Quit(context.Context) bool {
	d.quits++
	if !d.stubborn {
		d.set(NotRunning)
	}
	return !d.stubborn
}

type world struct {
	*Launcher
	discord  *fakeDiscord
	engines  []*fakeEngine
	args     []string
	scanned  [][]string
	winner   string
	scanErr  error
	hang     bool
	engErr   error
	redirErr error
	redirect []int // ports
	last     View
	finished bool
}

// start runs a launcher inside a synctest bubble, where time is simulated.
func start(t *testing.T, saved Settings) *world {
	t.Helper()
	w := &world{discord: &fakeDiscord{}, winner: "a"}
	store := Store{Path: filepath.Join(t.TempDir(), "settings.json")}
	if err := store.Save(saved); err != nil {
		t.Fatal(err)
	}
	w.Launcher = New(Deps{
		Strategies: []strategy.Strategy{{ID: "a", Args: []string{"A"}}, {ID: "b", Args: []string{"B"}}},
		Scan: func(ctx context.Context, list []strategy.Strategy) (scan.Report, error) {
			var ids []string
			for _, s := range list {
				ids = append(ids, s.ID)
			}
			w.scanned = append(w.scanned, ids)
			if w.hang {
				<-ctx.Done()
				return scan.Report{}, ctx.Err()
			}
			return scan.Report{Winner: w.winner}, w.scanErr
		},
		StartEngine: func(_ context.Context, args []string, port int) (Engine, error) {
			if w.engErr != nil {
				return nil, w.engErr
			}
			if port == 0 {
				port = 5000
			}
			e := &fakeEngine{port: port, done: make(chan struct{})}
			w.engines, w.args = append(w.engines, e), args
			return e, nil
		},
		Discord: w.discord,
		Redirect: func(_ context.Context, port int) error {
			w.redirect = append(w.redirect, port)
			return w.redirErr
		},
		Store:  store,
		Notify: func(v View) { w.last = v },
	})
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() { w.Run(ctx); w.finished = true }()
	synctest.Wait()
	return w
}

func (w *world) do(c Command) { w.Do(c); synctest.Wait() }

func (w *world) expect(t *testing.T, status Status, launches, quits, engines int) {
	t.Helper()
	if w.last.Status != status || w.discord.launches != launches || w.discord.quits != quits || len(w.engines) != engines {
		t.Fatalf("status %d launches %d quits %d engines %d, want %d %d %d %d", w.last.Status,
			w.discord.launches, w.discord.quits, len(w.engines), status, launches, quits, engines)
	}
}

func bubble(t *testing.T, saved Settings, f func(t *testing.T, w *world)) {
	synctest.Test(t, func(t *testing.T) { f(t, start(t, saved)) })
}

func TestOpenConnectsAndSaves(t *testing.T) {
	bubble(t, Settings{}, func(t *testing.T, w *world) {
		w.do(Open)
		w.expect(t, Connected, 1, 0, 1)
		if got := w.deps.Store.Load(); got != (Settings{"a", 5000}) {
			t.Fatalf("saved %+v", got)
		}
	})
}

func TestSavedStrategyAndPortComeFirst(t *testing.T) {
	bubble(t, Settings{"b", 6000}, func(t *testing.T, w *world) {
		w.winner = "b"
		w.do(Open)
		if !slices.Equal(w.scanned[0], []string{"b", "a"}) || w.engines[0].port != 6000 || w.args[0] != "B" {
			t.Fatalf("scanned %v port %d args %v", w.scanned, w.engines[0].port, w.args)
		}
	})
}

func TestUnproxiedDiscordIsOnlyClosedOnRequest(t *testing.T) {
	bubble(t, Settings{}, func(t *testing.T, w *world) {
		w.discord.set(Unproxied)
		w.do(Open)
		w.expect(t, NeedsRestart, 0, 0, 1)
		w.do(Restart)
		w.expect(t, Connected, 1, 1, 1)
	})
}

func TestFailures(t *testing.T) {
	cases := map[string]struct {
		arrange func(w *world)
		want    Status
	}{
		"missing":  {func(w *world) { w.discord.missing = true }, DiscordMissing},
		"none":     {func(w *world) { w.winner = "" }, NoStrategy},
		"scan":     {func(w *world) { w.scanErr = errors.New("offline") }, ScanFailed},
		"engine":   {func(w *world) { w.engErr = errors.New("blocked") }, EngineFailed},
		"stubborn": {func(w *world) { w.discord.stubborn = true; w.discord.set(Unproxied) }, NeedsRestart},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			bubble(t, Settings{}, func(t *testing.T, w *world) {
				c.arrange(w)
				w.do(Open)
				if w.last.Status != c.want || w.discord.launches != 0 {
					t.Fatalf("status %d, want %d", w.last.Status, c.want)
				}
			})
		})
	}
}

func TestRescanKeepsAWorkingConnection(t *testing.T) {
	bubble(t, Settings{}, func(t *testing.T, w *world) {
		w.do(Open)
		w.do(Rescan)
		w.expect(t, Connected, 1, 0, 1)
		w.winner = ""
		w.do(Rescan)
		w.expect(t, Connected, 1, 0, 1)
		if !w.last.RescanFailed {
			t.Fatal("failed rescan not reported")
		}
		w.winner = "b"
		w.do(Rescan)
		w.expect(t, Connected, 1, 0, 2)
		if w.engines[1].port != 5000 {
			t.Fatalf("port changed to %d", w.engines[1].port)
		}
	})
}

func TestCrashRestartsEngineOnceAndNeverOpensDiscord(t *testing.T) {
	bubble(t, Settings{}, func(t *testing.T, w *world) {
		w.do(Open)
		w.discord.set(NotRunning)
		w.engines[0].Stop()
		synctest.Wait()
		w.expect(t, Ready, 1, 0, 2)
		w.engines[1].Stop()
		synctest.Wait()
		w.expect(t, EngineFailed, 1, 0, 2)
	})
}

func TestRefreshFollowsDiscord(t *testing.T) {
	bubble(t, Settings{}, func(t *testing.T, w *world) {
		w.do(Open)
		time.Sleep(time.Second) // stay clear of the moment the launcher refreshes
		for state, want := range map[DiscordState]Status{Unproxied: NeedsRestart, NotRunning: Ready, Proxied: Connected} {
			w.discord.set(state)
			time.Sleep(refreshInterval)
			synctest.Wait()
			if w.last.Status != want {
				t.Fatalf("status %d, want %d", w.last.Status, want)
			}
		}
	})
}

func TestQuitOvertakesAScan(t *testing.T) {
	bubble(t, Settings{}, func(t *testing.T, w *world) {
		w.do(Open)
		w.hang = true
		w.do(Rescan)
		if w.last.Status != Scanning {
			t.Fatal("not scanning")
		}
		w.do(Quit)
		w.expect(t, Off, 1, 1, 1)
		if !w.finished {
			t.Fatal("Run did not end")
		}
	})
}

func TestRefusedQuitKeepsEverythingRunning(t *testing.T) {
	bubble(t, Settings{}, func(t *testing.T, w *world) {
		w.do(Open)
		w.discord.stubborn = true
		w.do(Quit)
		time.Sleep(refreshInterval + time.Second)
		synctest.Wait()
		w.expect(t, DiscordWontQuit, 1, 1, 1)
		if w.finished || w.engineGone() {
			t.Fatal("engine stopped under a running Discord")
		}
		w.discord.stubborn = false
		w.do(Close)
		w.expect(t, Off, 1, 2, 1)
	})
}

func TestCloseLeavesAnUnrelatedDiscordAlone(t *testing.T) {
	bubble(t, Settings{}, func(t *testing.T, w *world) {
		w.discord.set(Unproxied)
		w.do(Open)
		w.do(Close)
		w.expect(t, Off, 0, 0, 1)
	})
}

func TestDamagedSettingsAreIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	for _, data := range []string{"", "x", `{"port":70000}`, `{"port":-1}`} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := (Store{path}).Load(); got != (Settings{}) {
			t.Fatalf("%q gave %+v", data, got)
		}
	}
}

func TestUpdaterIsRedirectedBeforeDiscordOpens(t *testing.T) {
	cases := map[string]struct {
		err  error
		want Status
	}{
		"refused": {ErrPermission, PermissionDenied},
		"broken":  {errors.New("no"), RedirectFailed},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			bubble(t, Settings{}, func(t *testing.T, w *world) {
				w.redirErr = c.err
				w.do(Open)
				w.expect(t, c.want, 0, 0, 1)
				time.Sleep(3 * refreshInterval)
				synctest.Wait()
				w.expect(t, c.want, 0, 0, 1) // the message stays
				w.redirErr = nil
				w.do(Open)
				w.expect(t, Connected, 1, 0, 2)
				if !slices.Equal(w.redirect, []int{5000, 5000}) {
					t.Fatalf("redirected to %v", w.redirect)
				}
			})
		})
	}
}

func TestFailedRedirectKeepsAConnectedDiscord(t *testing.T) {
	bubble(t, Settings{}, func(t *testing.T, w *world) {
		w.do(Open)
		w.redirErr = ErrPermission
		w.do(Rescan)
		w.expect(t, Connected, 1, 0, 1)
	})
}
