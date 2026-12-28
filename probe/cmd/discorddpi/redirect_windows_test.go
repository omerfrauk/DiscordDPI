package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLinesLastAsLongAsTheApp(t *testing.T) {
	const before = "10.0.0.1 nas\r\n"
	path := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	app := exec.Command("ping", "-n", "60", "127.0.0.1") // stands in for the app
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Process.Kill() })
	done := make(chan error, 1)
	go func() { done <- holdLines(path, uint32(app.Process.Pid)) }()

	content := ""
	for range 50 {
		data, _ := os.ReadFile(path)
		if content = string(data); content != before && content != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, line := range []string{"10.0.0.1 nas", relayIP + " updates.discord.com", relayIP + " stable.dl2.discordapp.net"} {
		if !strings.Contains(content, line+"\r\n") {
			t.Fatalf("%q is missing in %q", line, content)
		}
	}
	app.Process.Kill()
	app.Wait()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the helper did not end")
	}
	if data, _ := os.ReadFile(path); string(data) != before {
		t.Fatalf("left %q", data)
	}
}

func TestHelperRefusesOtherArguments(t *testing.T) {
	for _, argument := range []string{"", "x", "-1", "1 2"} {
		if runHelper(argument) == nil {
			t.Fatalf("accepted %q", argument)
		}
	}
}
