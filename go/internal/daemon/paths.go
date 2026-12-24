// Package daemon owns the shared daemon: socket naming, the client-side
// control commands and (later wave) the server itself.
//
// Port of src/daemon/paths.ts and src/daemon/control.ts.
package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/jsre"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

// maxSocketPath mirrors TS MAX_SOCKET_PATH: unix sun_path is ~107 bytes.
const maxSocketPath = 100

// buildFileEnv names the file whose identity is the daemon's build id. The
// spawning client passes its own to the daemon, so both derive the same key.
const buildFileEnv = "CAVE_TOOLS_DAEMON_BUILD_FILE"

// buildFile returns the file that identifies this build: the running binary,
// unless buildFileEnv names another one.
func buildFile() (string, error) {
	if hinted := os.Getenv(buildFileEnv); hinted != "" && isFile(hinted) {
		return hinted, nil
	}
	return os.Executable()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// formatMtimeMs renders a modification time in milliseconds.
func formatMtimeMs(t time.Time) string {
	ms := float64(t.Unix())*1000 + float64(t.Nanosecond())/1e6
	return strconv.FormatFloat(ms, 'f', -1, 64)
}

// BuildID returns a 16-hex-character fingerprint of the binary's path, size and
// mtime. Not memoized: a long-lived client must see a rebuild.
func BuildID() (string, error) {
	file, err := buildFile()
	if err != nil {
		return "", err
	}
	info, err := os.Stat(file)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(file + "\x00" + strconv.FormatInt(info.Size(), 10) + "\x00" + formatMtimeMs(info.ModTime())))
	return hex.EncodeToString(sum[:])[:16], nil
}

// claudeConfigDir mirrors TS claudeConfigDir: raw env value or ~/.claude.
// port of src/daemon/paths.ts:claudeConfigDir
func claudeConfigDir() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// DaemonKey returns the 12-hex-character key covering the build and the
// data/config dirs.
//
// port of src/daemon/paths.ts:daemonKey
func DaemonKey() (string, error) {
	build, err := BuildID()
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256([]byte(build + "\x00" + storage.CaveToolsDataDir() + "\x00" + claudeConfigDir()))
	return hex.EncodeToString(hash[:])[:12], nil
}

// keyOrDefault resolves TS's `key: string = daemonKey()` default parameter.
func keyOrDefault(key []string) (string, error) {
	if len(key) > 0 {
		return key[0], nil
	}
	return DaemonKey()
}

// SocketDir returns the directory holding the daemon socket, falling back to
// the temp dir when the preferred path would exceed sun_path.
//
// port of src/daemon/paths.ts:socketDir
func SocketDir(key ...string) (string, error) {
	k, err := keyOrDefault(key)
	if err != nil {
		return "", err
	}
	runtime := jsre.Trim(os.Getenv("XDG_RUNTIME_DIR"))
	var preferred string
	if runtime != "" {
		preferred = filepath.Join(runtime, "cave-tools")
	} else {
		preferred = filepath.Join(storage.CaveToolsDataDir(), "run")
	}
	if jsLen(filepath.Join(preferred, "daemon-"+k+".sock")) <= maxSocketPath {
		return preferred, nil
	}
	uid := "user"
	if id, ok := currentUID(); ok {
		uid = strconv.Itoa(id)
	}
	dir := nodeTmpDir()
	if jsLen(dir) >= 40 {
		dir = "/tmp"
	}
	return filepath.Join(dir, "cave-tools-"+uid), nil
}

// EnsureSocketDir creates the socket dir 0700 and refuses one we do not own or
// that is a symlink (matters for the shared /tmp fallback).
//
// port of src/daemon/paths.ts:ensureSocketDir
func EnsureSocketDir(key ...string) (string, error) {
	dir, err := SocketDir(key...)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("unsafe socket dir: %s", dir)
	}
	if uid, ok := currentUID(); ok {
		if owner, ok := fileOwnerUID(info); ok && owner != uid {
			return "", fmt.Errorf("socket dir not owned by this user: %s", dir)
		}
	}
	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// SocketPath returns the unix socket path, or the named pipe on Windows.
//
// port of src/daemon/paths.ts:socketPath
func SocketPath(key ...string) (string, error) {
	k, err := keyOrDefault(key)
	if err != nil {
		return "", err
	}
	if pathsPlatform == "win32" {
		return `\\.\pipe\cave-tools-` + k, nil
	}
	dir, err := SocketDir(k)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "daemon-"+k+".sock"), nil
}

// LockPath returns the spawn-lock path next to the socket.
//
// port of src/daemon/paths.ts:lockPath
func LockPath(key ...string) (string, error) {
	k, err := keyOrDefault(key)
	if err != nil {
		return "", err
	}
	dir, err := SocketDir(k)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "daemon-"+k+".lock"), nil
}

// DaemonLogPath returns the shared daemon log file.
//
// port of src/daemon/paths.ts:daemonLogPath
func DaemonLogPath() string {
	return filepath.Join(storage.CaveToolsDataDir(), "daemon.log")
}

// jsLen mirrors JavaScript String.prototype.length (UTF-16 code units).
func jsLen(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}
