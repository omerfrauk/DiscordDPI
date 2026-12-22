// Package strategy loads the ByeDPI settings that the scanner tries.
package strategy

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// UDPFake describes fake datagrams sent before voice traffic. TTL 0 keeps the
// system TTL. It is only stored here; nothing sends it yet.
type UDPFake struct {
	Count      int    `json:"count"`
	TTL        int    `json:"ttl"`
	PayloadHex string `json:"payload_hex"`
}

// Strategy is one ByeDPI configuration.
type Strategy struct {
	ID        string   `json:"id"`
	Platforms []string `json:"platforms"`
	Args      []string `json:"args"`
	UDPFake   UDPFake  `json:"udp_fake"`
}

var knownPlatforms = []string{"darwin", "windows"}

// desyncOptions is an allow list of ciadpi options, all of which take a value.
// An allow list is needed because getopt also accepts abbreviations and bundles,
// which could otherwise move the listener off loopback or daemonize the engine.
var desyncOptions = map[string]string{
	"split": "s", "disorder": "d", "oob": "o", "disoob": "q", "fake": "f",
	"ttl": "t", "tlsrec": "r", "tlsminor": "m", "fake-offset": "O",
	"fake-sni": "n", "fake-tls-mod": "Q", "oob-data": "e", "mod-http": "M",
	"udp-fake": "a", "round": "R", "proto": "K", "auto": "A", "auto-mode": "L",
}

// Load reads and validates every entry, then returns those for goos in file order.
func Load(r io.Reader, goos string) ([]Strategy, error) {
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	var all []Strategy
	if err := decoder.Decode(&all); err != nil {
		return nil, fmt.Errorf("parse strategies: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("parse strategies: data after the list")
	}
	seen := make(map[string]bool)
	var matching []Strategy
	for i, s := range all {
		if err := validate(s); err != nil {
			return nil, fmt.Errorf("strategy %d (%q): %w", i+1, s.ID, err)
		}
		if seen[s.ID] {
			return nil, fmt.Errorf("duplicate strategy id %q", s.ID)
		}
		seen[s.ID] = true
		if slices.Contains(s.Platforms, goos) {
			matching = append(matching, s)
		}
	}
	return matching, nil
}

func validate(s Strategy) error {
	if s.ID == "" {
		return errors.New("empty id")
	}
	if len(s.Platforms) == 0 {
		return errors.New("no platforms")
	}
	for _, p := range s.Platforms {
		if !slices.Contains(knownPlatforms, p) {
			return fmt.Errorf("unknown platform %q", p)
		}
	}
	if s.UDPFake.Count < 0 || s.UDPFake.TTL < 0 {
		return errors.New("negative udp_fake count or ttl")
	}
	if _, err := hex.DecodeString(s.UDPFake.PayloadHex); err != nil {
		return errors.New("payload_hex is not hexadecimal")
	}
	return validateArgs(s.Args)
}

// validateArgs accepts "--name value", "--name=value", "-n value" and "-nvalue".
func validateArgs(args []string) error {
	if len(args) == 0 {
		return errors.New("no args")
	}
	for i := 0; i < len(args); i++ {
		hasValue, ok := parseOption(args[i])
		if !ok {
			return fmt.Errorf("argument %q is not an allowed option", args[i])
		}
		if hasValue {
			continue
		}
		if i++; i == len(args) {
			return fmt.Errorf("option %q has no value", args[i-1])
		}
	}
	return nil
}

// parseOption reports whether arg carries its value and whether it is allowed.
func parseOption(arg string) (hasValue, ok bool) {
	if long, isLong := strings.CutPrefix(arg, "--"); isLong {
		name, _, attached := strings.Cut(long, "=")
		_, known := desyncOptions[name]
		return attached, known
	}
	if len(arg) < 2 || arg[0] != '-' {
		return false, false
	}
	for _, short := range desyncOptions {
		if arg[1:2] == short {
			return len(arg) > 2, true
		}
	}
	return false, false
}
