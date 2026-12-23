//go:build parityblood

package daemonparity

import (
	"regexp"
	"testing"
)

var fdInodeRe = regexp.MustCompile(`\[[0-9]+\]`)

// TestDaemonChildInheritedFds runs a shell through the daemon and compares the
// file descriptors the child inherited. Go opens everything close-on-exec, so
// the daemon's wake pipe, listener and client socket must not be there.
func TestDaemonChildInheritedFds(t *testing.T) {
	command := `for f in /proc/self/fd/*; do readlink $f; done | sed -E 's/\[[0-9]+\]/[N]/' | sort`
	run := func(kind string) string {
		e := newIsolatedEnv(t, "fd-"+kind)
		env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
		startDaemonProc(t, kind, env)
		spec := map[string]any{"steps": []map[string]any{
			{"op": "new", "name": "c0"},
			{"op": "call", "name": "c0", "tool": "cave__fixture_shell", "args": map[string]any{"text": command}},
			{"op": "close", "name": "c0"},
		}}
		out := runScenarioOneShot(t, "go", env, spec)
		if len(out) != 3 {
			t.Fatalf("%s scenario returned %d steps", kind, len(out))
		}
		if out[1].Failed {
			t.Fatalf("%s shell call failed: %s", kind, out[1].Error)
		}
		return fdInodeRe.ReplaceAllString(string(out[1].Result), "[N]")
	}
	goOut := run("go")
	bloodOut := run("blood")
	if goOut != bloodOut {
		t.Fatalf("inherited fd sets differ:\nGO:    %s\nBLOOD: %s", goOut, bloodOut)
	}
	t.Logf("FD_PARITY inherited fds equal: %s", goOut)
}
