package ui

import (
	"os/exec"
	"runtime"
)

// OpenBrowser opens the address in the person's browser. It is a
// convenience: callers print the address too, for a machine without a
// browser, such as one reached over SSH.
func OpenBrowser(address string) {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	_ = exec.Command(name, address).Start()
}
