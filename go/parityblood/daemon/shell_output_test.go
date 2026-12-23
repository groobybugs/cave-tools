//go:build parityblood

package daemonparity

import (
	"encoding/json"
	"testing"
	"time"
)

func TestServerShellOutputParity(t *testing.T) {
	shellOutResults = map[string][]map[string]any{}
	for _, dKind := range []string{"go", "blood"} {
		t.Run(dKind, func(t *testing.T) {
			e := newIsolatedEnv(t, "shout-"+dKind)
			env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
			dp := startDaemonProc(t, dKind, env)
			c := dialRaw(t, dp.SocketPath)
			defer c.close()
			c.sendLine(t, `{"id":1,"method":"hello"}`)
			_ = c.readLine(t, 5*time.Second)

			cmds := []string{
				"printf 'hello\\nworld\\n'",
				"printf 'out'; printf 'err' >&2",
				"printf 'x\\n%.0s' {1..2505}",
				"head -c 1024 /dev/zero | tr '\\0' 'a'",
				"head -c 102400 /dev/zero | tr '\\0' 'b'",
				"head -c 5242880 /dev/zero | tr '\\0' 'c'",
				"head -c 5242880 /dev/zero | tr '\\0' '\\303\\244' | head -c 10485760; true",
				"printf 'partial'; exit 3",
				"kill -9 $$",
				"",
			}
			results := make([]map[string]any, len(cmds))
			durs := make([]time.Duration, len(cmds))
			for i, cmd := range cmds {
				req, _ := json.Marshal(map[string]any{
					"id": i + 10, "method": "call", "tool": "cave__fixture_shell",
					"args": map[string]any{"text": cmd}, "ctx": map[string]any{"cwd": e.Work, "env": map[string]any{}},
				})
				t0 := time.Now()
				c.sendLine(t, string(req))
				line := c.readLine(t, 30*time.Second)
				durs[i] = time.Since(t0)
				var m map[string]any
				if err := json.Unmarshal([]byte(line), &m); err != nil {
					t.Fatalf("%s cmd %d bad reply json: %v", dKind, i, err)
				}
				res, _ := m["result"].(map[string]any)
				results[i] = m
				txtLen := len(line)
				_ = res
				t.Logf("SHELLOUT %s cmd %d dur=%v textlen=%d", dKind, i, durs[i], txtLen)
			}
			// Persist for comparison by running in parent below via helper files? Compare via package-level map below.
			shellOutResults[dKind] = results
		})
	}
	for i := range shellOutResults["go"] {
		gb, _ := json.Marshal(shellOutResults["go"][i])
		bb, _ := json.Marshal(shellOutResults["blood"][i])
		if string(gb) != string(bb) {
			// Print lengths and short prefix/suffix diff summary
			t.Errorf("shell cmd %d reply differs:\n go len=%d\n blood len=%d", i, len(gb), len(bb))
		}
	}
}

var shellOutResults = map[string][]map[string]any{}
