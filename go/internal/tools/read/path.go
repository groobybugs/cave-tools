// Node path semantics (path.extname; dirname and basename live in runtime).
//
// read.ts calls path.extname on every path. Go's filepath.Ext disagrees with
// Node on dotfiles, trailing dots and trailing separators, so the algorithm is
// ported directly. Separator handling is platform-specific (path_unix.go /
// path_windows.go); device roots ("C:", `\\host\share`) come from
// filepath.VolumeName, which is empty on unix.

package read

import (
	"path/filepath"
	"strings"
)

// nodeExtname mirrors path.extname: the extension of the last path component.
// A dotfile (single leading dot, no other dot) has no extension, "." and ".."
// have none, and a trailing dot yields ".".
func nodeExtname(path string) string {
	start := len(filepath.VolumeName(path))
	if start > len(path) {
		start = len(path)
	}

	end := len(path)
	for end > start && pathIsSeparator(path[end-1]) {
		end--
	}
	if end <= start {
		return ""
	}

	segmentStart := start
	for i := end - 1; i >= start; i-- {
		if pathIsSeparator(path[i]) {
			segmentStart = i + 1
			break
		}
	}
	segment := path[segmentStart:end]
	dot := strings.LastIndexByte(segment, '.')
	if dot < 0 {
		return ""
	}
	if dot == 0 && !strings.ContainsRune(segment[1:], '.') {
		// Dotfile: ".bashrc" has no extension.
		return ""
	}
	if allDots(segment) {
		// "." and ".." have no extension; longer dot runs keep the last dot.
		if len(segment) <= 2 {
			return ""
		}
		return "."
	}
	return segment[dot:]
}

// allDots reports whether every byte of segment is '.'.
func allDots(segment string) bool {
	for i := 0; i < len(segment); i++ {
		if segment[i] != '.' {
			return false
		}
	}
	return true
}
