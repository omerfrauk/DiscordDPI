//go:build !windows

package engine

import (
	"os"
	"os/exec"
)

func hideWindow(*exec.Cmd) {}

// tieToParent does nothing here: the callers on this system stop the engine themselves.
func tieToParent(*os.Process) {}
