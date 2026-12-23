//go:build !windows

package main

import (
	"os"
	"syscall"
)

// reRaiseSignal delivers sig to this process after its handler was reset to
// the OS default, preserving the killed-by-signal exit status.
func reRaiseSignal(sig os.Signal) {
	if unixSig, ok := sig.(syscall.Signal); ok {
		if err := syscall.Kill(os.Getpid(), unixSig); err == nil {
			// Let the kernel deliver the reset signal instead of racing it
			// with os.Exit on another thread.
			select {}
		}
		os.Exit(128 + int(unixSig))
	}
	os.Exit(130)
}
