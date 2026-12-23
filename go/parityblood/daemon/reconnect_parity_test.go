//go:build parityblood

package daemonparity

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClientReconnectAfterCleanStopParity(t *testing.T) {
	for _, preDKind := range []string{"go", "blood"} {
		for _, cKind := range []string{"go", "blood"} {
			name := cKind + "-client-initial-" + preDKind + "-daemon"
			t.Run(name, func(t *testing.T) {
				runOnce := func(cLang, dLang string) ([]scenarioStepOut, string) {
					e := newIsolatedEnv(t, "reconn-clean")
					env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
					dp := startDaemonProc(t, dLang, env)
					defer shutdownDaemonPath(dp.SocketPath, 3*time.Second)
					spec := map[string]any{
						"steps": []map[string]any{
							{"op": "new", "name": "c"},
							callStep("c", "cave__fixture_echo", map[string]any{"text": "before-restart"}, map[string]any{"sessionId": "r", "cwd": "/tmp", "env": map[string]any{"CT_MARK": "m"}}),
							{"op": "stop_daemon"},
							{"op": "sleep", "ms": 700},
							callStep("c", "cave__fixture_echo", map[string]any{"text": "after-stop-1"}, map[string]any{"sessionId": "r", "cwd": "/tmp", "env": map[string]any{"CT_MARK": "m"}}),
							callStep("c", "cave__fixture_echo", map[string]any{"text": "after-stop-2"}, map[string]any{"sessionId": "r", "cwd": "/tmp", "env": map[string]any{"CT_MARK": "m"}}),
							{"op": "list", "name": "c"},
							{"op": "stop_daemon"},
							{"op": "sleep", "ms": 500},
						},
					}
					out := runScenarioOneShot(t, cLang, env, spec)
					// Ensure spawned replacement daemon (if any) is stopped and socket removed.
					sock := computeEnvString(t, env, "socket_path", nil)
					shutdownDaemonPath(sock, 2*time.Second)
					waitPathAlive(sock, false, 5*time.Second)
					return out, sock
				}
				refOut, _ := runOnce("go", preDKind)
				out, _ := runOnce(cKind, preDKind)
				compareScenarioOuts(t, "clean stop reconnect "+name, refOut, out, true)
				// After clean stop + 700ms, next call must reconnect and succeed on first attempt.
				if out[4].Failed || !out[4].Sent || stepResultIsError(t, out[4]) || !strings.HasPrefix(stepResultText(t, out[4]), "echo:after-stop-1|") {
					t.Fatalf("first call after clean daemon stop failed to reconnect transparently: %+v res=%s", out[4], string(out[4].Result))
				}
			})
		}
	}
}

func TestClientReconnectAfterSigkillParity(t *testing.T) {
	for _, preDKind := range []string{"go", "blood"} {
		for _, cKind := range []string{"go", "blood"} {
			name := cKind + "-client-initial-" + preDKind + "-daemon"
			t.Run(name, func(t *testing.T) {
				runOnce := func(cLang, dLang string) []scenarioStepOut {
					e := newIsolatedEnv(t, "reconn-sigkill")
					env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
					dp := startDaemonProc(t, dLang, env)
					defer shutdownDaemonPath(dp.SocketPath, 3*time.Second)
					spec := map[string]any{
						"steps": []map[string]any{
							{"op": "new", "name": "c"},
							callStep("c", "cave__fixture_echo", map[string]any{"text": "before-kill"}, map[string]any{"sessionId": "r", "cwd": "/tmp"}),
							{"op": "kill_daemon"},
							{"op": "sleep", "ms": 500},
							callStep("c", "cave__fixture_echo", map[string]any{"text": "after-kill-1"}, map[string]any{"sessionId": "r", "cwd": "/tmp"}),
							{"op": "sleep", "ms": 400},
							callStep("c", "cave__fixture_echo", map[string]any{"text": "after-kill-2"}, map[string]any{"sessionId": "r", "cwd": "/tmp"}),
							{"op": "call", "name": "c", "tool": "cave__fixture_echo", "args": map[string]any{"text": "after-kill-3"}, "call": map[string]any{"sessionId": "r", "cwd": "/tmp"}},
							{"op": "stop_daemon"},
							{"op": "sleep", "ms": 500},
						},
					}
					out := runScenarioOneShot(t, cLang, env, spec)
					sock := computeEnvString(t, env, "socket_path", nil)
					shutdownDaemonPath(sock, 2*time.Second)
					waitPathAlive(sock, false, 5*time.Second)
					return out
				}
				refOut := runOnce("go", preDKind)
				out := runOnce(cKind, preDKind)
				compareScenarioOuts(t, "sigkill reconnect "+name, refOut, out, true)
				t.Logf("SIGKILL_OUT %s: after-kill-1 sent=%v failed=%v errText=%q isErr=%v | after-kill-2 sent=%v isErr=%v | after-kill-3 sent=%v isErr=%v",
					name, out[4].Sent, out[4].Failed, stepResultText(t, out[4]), stepResultIsError(t, out[4]),
					out[6].Sent, stepResultIsError(t, out[6]), out[7].Sent, stepResultIsError(t, out[7]))
				// Must recover on a subsequent call without leaving errors.
				if !out[7].Sent || out[7].Failed || stepResultIsError(t, out[7]) {
					t.Fatalf("client did not recover after daemon SIGKILL: %+v", out[7])
				}
			})
		}
	}
}

func TestBloodClientSpawnExeGoDaemon(t *testing.T) {
	e := newIsolatedEnv(t, "bspawn-go")
	env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
	sock := computeEnvString(t, env, "socket_path", nil)
	t.Cleanup(func() {
		shutdownDaemonPath(sock, 3*time.Second)
		waitPathAlive(sock, false, 5*time.Second)
	})
	goExe, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	spec := map[string]any{
		"spawn_exe": goExe,
		"steps": []map[string]any{
			{"op": "new", "name": "c"},
			callStep("c", "cave__fixture_echo", map[string]any{"text": "mixed-spawn"}, map[string]any{"sessionId": "ms", "cwd": "/tmp", "env": map[string]any{"CT_MARK": "mix"}}),
			{"op": "list", "name": "c"},
		},
	}
	out := runScenarioOneShot(t, "blood", env, spec)
	if out[1].Failed || !out[1].Sent || stepResultIsError(t, out[1]) || !strings.HasPrefix(stepResultText(t, out[1]), "echo:mixed-spawn|") {
		t.Fatalf("Blood client spawning Go daemon failed: %+v res=%s", out[1], string(out[1].Result))
	}
	if out[2].Nil || string(out[2].Tools) == "null" {
		t.Fatal("list from Blood-spawned Go daemon nil")
	}
	// Verify the daemon that answered on socket is indeed our Go test helper binary (not daemon-probe).
	dpid := rawHelloServerPid(t, sock)
	if dpid <= 0 {
		t.Fatal("no server pid from hello")
	}
	b, err := os.ReadFile("/proc/" + itoa(dpid) + "/cmdline")
	if err != nil {
		t.Fatalf("read cmdline of spawned daemon pid %d: %v", dpid, err)
	}
	if !strings.Contains(string(b), "daemon.test") {
		t.Fatalf("expected spawned daemon to be Go test binary, got cmdline %q", string(b))
	}
}

func itoa(n int) string { return fmt.Sprintf("%d", n) }
