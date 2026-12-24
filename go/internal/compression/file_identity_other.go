//go:build !linux && !darwin

package compression

import "os"

// Platforms without the dev/inode/ctime stat fields rely on hash fallback.
func platformFileIdentity(info os.FileInfo) FileIdentity {
	return FileIdentity{}
}
