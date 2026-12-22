package strategy

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func entry(id, platforms, args string) string {
	return fmt.Sprintf(`{"id":%q,"platforms":[%s],"args":[%s],"udp_fake":{"count":1,"ttl":0,"payload_hex":"0001"}}`,
		id, platforms, args)
}

func load(body, goos string) ([]Strategy, error) {
	return Load(strings.NewReader(body), goos)
}

func TestLoadRejectsListenOverride(t *testing.T) {
	cases := []string{
		`"-i","0.0.0.0"`, `"--ip","0.0.0.0"`, `"-p","1"`, `"--port","1"`,
		`"-i1.2.3.4"`, `"-p80"`, `"--ip=0.0.0.0"`, `"--port=1"`,
		`"--i=0.0.0.0"`, `"--po","1"`, `"--por=1"`,
		`"-Ni0.0.0.0"`, `"-D"`, `"--daemon"`, `"--dae"`, `"-w","x.pid"`,
		`"-wx.pid"`, `"--pidfile=x"`, `"--pid","x"`,
		`"--"`, `"stray"`, `"--split"`,
	}
	for _, args := range cases {
		if _, err := load("["+entry("a", `"darwin"`, args)+"]", "darwin"); err == nil {
			t.Errorf("args %s accepted", args)
		}
	}
}

func TestLoadAcceptsDesyncForms(t *testing.T) {
	args := `"--tlsrec","1+s","--split=1+s","-d1","--fake","-1","--ttl","8","-r","1+s"`

	got, err := load("["+entry("a", `"darwin"`, args)+"]", "darwin")

	if err != nil || len(got) != 1 || len(got[0].Args) != 10 {
		t.Fatalf("got %v, err %v", got, err)
	}
}

func TestLoadFiltersPlatform(t *testing.T) {
	body := "[" + entry("w", `"windows"`, `"-s","1"`) + "," +
		entry("both", `"darwin","windows"`, `"-s","1"`) + "]"

	got, err := load(body, "darwin")

	if err != nil || len(got) != 1 || got[0].ID != "both" {
		t.Fatalf("got %v, err %v", got, err)
	}
	if got[0].UDPFake != (UDPFake{Count: 1, TTL: 0, PayloadHex: "0001"}) {
		t.Fatalf("udp fake = %+v", got[0].UDPFake)
	}
}

func TestLoadRejectsInvalidEntries(t *testing.T) {
	ok := entry("a", `"darwin"`, `"-s","1"`)
	cases := map[string]string{
		"empty id":         "[" + entry("", `"darwin"`, `"-s","1"`) + "]",
		"duplicate id":     "[" + ok + "," + entry("a", `"windows"`, `"-s","1"`) + "]",
		"unknown field":    "[" + strings.Replace(ok, `"id"`, `"extra":1,"id"`, 1) + "]",
		"bad hex":          "[" + strings.Replace(ok, "0001", "zz", 1) + "]",
		"negative count":   "[" + strings.Replace(ok, `"count":1`, `"count":-1`, 1) + "]",
		"negative ttl":     "[" + strings.Replace(ok, `"ttl":0`, `"ttl":-1`, 1) + "]",
		"no platforms":     "[" + entry("a", ``, `"-s","1"`) + "]",
		"unknown platform": "[" + entry("a", `"darwni"`, `"-s","1"`) + "]",
		"no args":          "[" + entry("a", `"darwin"`, ``) + "]",
		"trailing data":    "[" + ok + "] []",
		"not json":         "nope",
	}
	for name, body := range cases {
		if _, err := load(body, "darwin"); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestSharedStrategies(t *testing.T) {
	want := map[string][]string{
		"darwin":  {"tlsrec", "split", "disorder", "disorder-tlsrec"},
		"windows": {"tlsrec", "split", "disorder", "disorder-tlsrec", "fake-ttl", "split-disorder"},
	}
	for goos, ids := range want {
		file, err := os.Open("../../../shared/strategies.json")
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		list, err := Load(file, goos)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range list {
			got = append(got, s.ID)
		}
		if !slices.Equal(got, ids) {
			t.Errorf("%s: got %v, want %v", goos, got, ids)
		}
	}
}
