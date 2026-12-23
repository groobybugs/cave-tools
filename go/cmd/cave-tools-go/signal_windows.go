//go:build windows

package main

import "os"

// reRaiseSignal has no POSIX signal status on Windows; keep a non-zero exit.
func reRaiseSignal(sig os.Signal) {
	if sig == os.Interrupt {
		os.Exit(130)
	}
	os.Exit(143)
}
