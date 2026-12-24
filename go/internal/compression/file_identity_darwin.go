//go:build darwin

package compression

import (
	"os"
	"syscall"
)

func platformFileIdentity(info os.FileInfo) FileIdentity {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return FileIdentity{}
	}
	ino := stat.Ino
	ctimeNs := stat.Ctimespec.Nano()
	if ino == 0 || ctimeNs == 0 {
		return FileIdentity{}
	}
	return FileIdentity{
		Available: true,
		Dev:       uint64(stat.Dev),
		Ino:       ino,
		CtimeNs:   ctimeNs,
	}
}
