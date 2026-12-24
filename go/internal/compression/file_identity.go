package compression

import "os"

// FileIdentity is the metadata captured from a stat before reading bytes.
// A cached entry is trusted only when the current observation has the same
// device, inode, size, nanosecond mtime, and nanosecond ctime. Platforms that
// cannot supply all fields report Available=false, so verification falls back
// to hashing the file.
type FileIdentity struct {
	Available bool
	Dev       uint64
	Ino       uint64
	Size      int64
	MtimeNs   int64
	CtimeNs   int64
}

// FileIdentityFromInfo converts an os.FileInfo stat snapshot into FileIdentity.
func FileIdentityFromInfo(info os.FileInfo) FileIdentity {
	if info == nil {
		return FileIdentity{}
	}
	identity := platformFileIdentity(info)
	identity.Size = info.Size()
	identity.MtimeNs = info.ModTime().UnixNano()
	return identity
}

func (identity FileIdentity) mtimeMs() float64 {
	return float64(identity.MtimeNs) / 1e6
}

func (identity FileIdentity) trustedMatch(previous FileIdentity) bool {
	return identity.Available && previous.Available &&
		identity.Dev == previous.Dev &&
		identity.Ino == previous.Ino &&
		identity.Size == previous.Size &&
		identity.MtimeNs == previous.MtimeNs &&
		identity.CtimeNs == previous.CtimeNs
}
