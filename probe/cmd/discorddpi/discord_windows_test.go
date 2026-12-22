package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"discorddpi/probe/internal/launcher"
)

// fakeDiscord installs a program named Discord.exe that only waits.
func fakeDiscord(t *testing.T) discord {
	t.Helper()
	root := filepath.Join(t.TempDir(), "Discord")
	source := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(source, []byte("package main\nimport \"time\"\nfunc main() { time.Sleep(time.Minute) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "app-1.0.10", discordExe)
	if out, err := exec.Command("go", "build", "-o", target, source).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(root, "app-1.0.9"), 0o700); err != nil {
		t.Fatal(err)
	}
	// An older version that must not be chosen.
	if err := os.WriteFile(filepath.Join(root, "app-1.0.9", discordExe), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return discord{root: root}
}

func TestLaunchStateAndQuit(t *testing.T) {
	d := fakeDiscord(t)
	if !d.Installed() || d.State(5000) != launcher.NotRunning {
		t.Fatal("expected an installed, closed Discord")
	}
	if err := d.Launch(5000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Quit(t.Context()) })
	for range 50 {
		if d.State(5000) != launcher.NotRunning {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if d.State(5000) != launcher.Proxied || d.State(500) != launcher.Unproxied {
		t.Fatalf("state %d and %d", d.State(5000), d.State(500))
	}
	if !d.Quit(t.Context()) || d.State(5000) != launcher.NotRunning {
		t.Fatal("Discord did not quit")
	}
}

func TestMissingDiscord(t *testing.T) {
	if (discord{root: t.TempDir()}).Installed() {
		t.Fatal("found a Discord in an empty folder")
	}
}

func TestReadsCommandLine(t *testing.T) {
	if line := commandLine(uint32(os.Getpid())); !strings.Contains(line, "-test.") {
		t.Fatalf("got %q", line)
	}
}
