// Package hosts edits this app's own block in the text of a hosts file.
package hosts

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
)

const (
	beginMark = "# DiscordDPI begin"
	endMark   = "# DiscordDPI end"
	newline   = "\r\n"
)

// ErrEncoding means the file is not plain text that lines can be added to.
var ErrEncoding = errors.New("hosts file is not plain text")

// Block is the text that points names at ip. Owner tells apart two copies of the app.
func Block(owner int, ip string, names []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d%s", beginMark, owner, newline)
	for _, name := range names {
		b.WriteString(ip + " " + name + newline)
	}
	b.WriteString(endMark + newline)
	return b.String()
}

// Add returns content with block at the end, in place of any older block.
func Add(content []byte, block string) ([]byte, error) {
	if bytes.IndexByte(content, 0) >= 0 {
		return nil, ErrEncoding // UTF-16
	}
	rest := Remove(content)
	if len(rest) > 0 && !bytes.HasSuffix(rest, []byte("\n")) {
		rest = append(rest, newline...)
	}
	return append(rest, block...), nil
}

// Remove returns a copy of content without this app's blocks. All other bytes stay.
// A block whose end is missing loses only its first line, so nothing else is lost.
func Remove(content []byte) []byte {
	lines := bytes.SplitAfter(content, []byte("\n"))
	kept := make([]byte, 0, len(content))
	for i := 0; i < len(lines); i++ {
		if !bytes.HasPrefix(lines[i], []byte(beginMark)) {
			kept = append(kept, lines[i]...)
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if bytes.HasPrefix(lines[j], []byte(endMark)) {
				i = j
				break
			}
		}
	}
	return kept
}
