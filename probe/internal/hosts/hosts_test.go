package hosts

import (
	"errors"
	"strings"
	"testing"
)

var names = []string{"a.example", "b.example"}

func TestBlock(t *testing.T) {
	want := "# DiscordDPI begin 7\r\n127.0.0.9 a.example\r\n127.0.0.9 b.example\r\n# DiscordDPI end\r\n"
	if got := Block(7, "127.0.0.9", names); got != want {
		t.Fatalf("got %q", got)
	}
}

func TestAddAndRemoveKeepOtherLines(t *testing.T) {
	cases := map[string]struct{ before, after string }{
		"empty":         {"", ""},
		"windows lines": {"# hi\r\n10.0.0.1 nas\r\n", "# hi\r\n10.0.0.1 nas\r\n"},
		"unix lines":    {"10.0.0.1 nas\n\n", "10.0.0.1 nas\n\n"},
		"no last line":  {"10.0.0.1 nas", "10.0.0.1 nas\r\n"},
		"other bytes":   {"# \xfe\xe7\r\n", "# \xfe\xe7\r\n"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			block := Block(7, "127.0.0.9", names)
			added, err := Add([]byte(c.before), block)
			if err != nil || string(added) != c.after+block {
				t.Fatalf("added %q, %v", added, err)
			}
			if got := string(Remove(added)); got != c.after {
				t.Fatalf("removed %q", got)
			}
		})
	}
}

func TestAddReplacesAnOldBlock(t *testing.T) {
	old, _ := Add([]byte("10.0.0.1 nas\r\n"), Block(1, "127.0.0.9", names))
	old = append(old, "10.0.0.2 tv\r\n"...)
	got, err := Add(old, Block(2, "127.0.0.9", names))
	if err != nil || string(got) != "10.0.0.1 nas\r\n10.0.0.2 tv\r\n"+Block(2, "127.0.0.9", names) {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestUnfinishedBlockLosesNothingElse(t *testing.T) {
	if got := string(Remove([]byte("# DiscordDPI begin 1\r\n10.0.0.1 nas\r\n"))); !strings.Contains(got, "nas") {
		t.Fatalf("got %q", got)
	}
}

func TestRefusesUTF16(t *testing.T) {
	if _, err := Add([]byte("\xff\xfe#\x00"), "x"); !errors.Is(err, ErrEncoding) {
		t.Fatalf("got %v", err)
	}
}
