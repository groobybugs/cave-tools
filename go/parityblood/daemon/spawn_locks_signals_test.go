//go:build parityblood

package daemonparity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/daemon"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func processRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	// /proc/<pid>/stat state check treats zombies as not running (already exited).
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	s := string(b)
	idx := strings.LastIndex(s, ")")
	if idx >= 0 && idx+2 < len(s) {
		return s[idx+2] != 'Z'
	}
	err = syscall.Kill(pid, 0)
	return err == nil
}

func rawHelloServerPid(t *testing.T, path string) int {
	t.Helper()
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return -1
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = conn.Write([]byte(`{"id":1,"method":"hello"}` + "\n"))
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil || n == 0 {
		return -1
	}
	var m map[string]any
	if json.Unmarshal(buf[:n], &m) != nil {
		return -1
	}
	res, _ := m["result"].(map[string]any)
	if res == nil {
		return -1
	}
	pf, _ := res["pid"].(float64)
	return int(pf)
}

func TestSpawnLockInterleavedCrossLanguage(t *testing.T) {
	e := newIsolatedEnv(t, "locks")
	env := e.Env
	// Point process env at isolated dirs for Go reference calls in-process (non-parallel test).
	for k, v := range env {
		t.Setenv(k, v)
	}
	key := "lockkey1"
	lockPath := computeEnvString(t, env, "lock_path", map[string]any{"has_key": true, "key": key})
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(lockPath)

	bp := newBloodProbe(t, env)
	defer bp.close()
	bloodPid := bp.cmd.Process.Pid

	goAcq := func() bool { return refAcquireLock(key) }
	goRel := func() { refReleaseLock(key) }
	bAcq := func() bool {
		r := bp.call("acquire_lock", map[string]any{"key": key})
		if !r.OK {
			t.Fatalf("blood acquire_lock failed: %s", r.Error)
		}
		var b bool
		_ = json.Unmarshal(r.Result, &b)
		return b
	}
	bRel := func() {
		r := bp.call("release_lock", map[string]any{"key": key})
		if !r.OK {
			t.Fatalf("blood release_lock failed: %s", r.Error)
		}
	}

	// 1. Blood owns lock; Go cannot acquire; Go release must NOT remove Blood's lock.
	if !bAcq() {
		t.Fatal("first blood acquire failed")
	}
	if goAcq() {
		t.Fatal("go acquired while blood holds lock")
	}
	goRel()
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatal("go release removed blood-owned lock")
	}
	// Check lock content owner is Blood pid:
	rawLock, _ := os.ReadFile(lockPath)
	ownerField := strings.Fields(string(rawLock))[0]
	if ownerField != strconv.Itoa(bloodPid) {
		t.Fatalf("lock owner field = %q want blood pid %d", ownerField, bloodPid)
	}
	bRel()
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("blood release did not remove own lock: %v", err)
	}

	// 2. Go owns lock; Blood cannot acquire; Blood release must NOT remove Go's lock.
	if !goAcq() {
		t.Fatal("go acquire failed")
	}
	if bAcq() {
		t.Fatal("blood acquired while go holds fresh lock")
	}
	bRel()
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatal("blood release removed go-owned lock")
	}
	goRel()
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("go release did not remove own lock")
	}

	// 3. Overwrite owner with another pid (999999 0), fresh mtime -> no release, no break; then Chtimes stale -> broken.
	if !bAcq() {
		t.Fatal("blood acquire before overwrite failed")
	}
	writeFileT(t, lockPath, "999999 0")
	bRel()
	goRel()
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatal("release removed other pid's lock")
	}
	if bAcq() || goAcq() {
		t.Fatal("fresh other-pid lock broken without aging")
	}
	stale := time.Now().Add(-(refStaleLockMS*1000 + 5000))
	// Go duration ms: refStaleLockMS is ms (10_000) -> 15s in nanoseconds:
	stale = time.Now().Add(-15 * time.Second)
	if err := os.Chtimes(lockPath, stale, stale); err != nil {
		t.Fatal(err)
	}
	// Go breaks stale first; then test Blood breaks Go-held stale:
	if !goAcq() {
		t.Fatal("go did not break stale lock")
	}
	// Age Go's lock too so blood can break a stale lock held by another pid's stale entry:
	_ = stale
	os.WriteFile(lockPath, []byte("999999 0"), 0o600)
	os.Chtimes(lockPath, stale, stale)
	if !bAcq() {
		t.Fatal("blood did not break stale lock")
	}
	// Now write our own pid and release -> removed:
	os.WriteFile(lockPath, []byte(strconv.Itoa(bloodPid)+" 0"), 0o600)
	bRel()
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("blood release after own-pid lock did not remove")
	}
}

func TestSpawnLockEndToEndClientParity(t *testing.T) {
	t.Run("fresh-other-pid-lock-no-spawn-and-kept", func(t *testing.T) {
		runImpl := func(clientLang string) ([]scenarioStepOut, time.Duration, string, string) {
			e := newIsolatedEnv(t, "freshlock")
			env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
			lockPath := computeEnvString(t, env, "lock_path", map[string]any{"has_key": true, "key": computeEnvString(t, env, "daemon_key", nil)})
			sockPath := computeEnvString(t, env, "socket_path", nil)
			if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
				t.Fatal(err)
			}
			orig := "999999 " + strconv.FormatInt(time.Now().UnixMilli(), 10)
			writeFileT(t, lockPath, orig)
			spec := map[string]any{
				"steps": []map[string]any{
					{"op": "new", "name": "c"},
					callStep("c", "cave__fixture_echo", map[string]any{"text": "x"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
					{"op": "list", "name": "c"},
				},
			}
			t0 := time.Now()
			out := runScenarioOneShot(t, clientLang, env, spec)
			dur := time.Since(t0)
			return out, dur, lockPath, sockPath
		}
		gOut, gDur, gLock, gSock := runImpl("go")
		bOut, bDur, bLock, bSock := runImpl("blood")
		compareScenarioOuts(t, "fresh other lock", gOut, bOut, false)
		if gOut[1].Sent || bOut[1].Sent {
			t.Fatal("client spawned through fresh other-pid lock")
		}

		t.Logf("fresh lock fallback durations: go=%v blood=%v", gDur, bDur)
		for _, lp := range []string{gLock, bLock} {
			raw, err := os.ReadFile(lp)
			if err != nil || !strings.HasPrefix(string(raw), "999999 ") {
				t.Fatalf("other-pid lock removed/modified: %q err=%v", string(raw), err)
			}
		}
		for _, sp := range []string{gSock, bSock} {
			if socketExists(sp) {
				t.Fatalf("socket should not exist after failed spawn")
			}
		}
	})

	t.Run("stale-lock-broken-spawns-daemon", func(t *testing.T) {
		runImpl := func(clientLang string) []scenarioStepOut {
			e := newIsolatedEnv(t, "stalelock")
			env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
			key := computeEnvString(t, env, "daemon_key", nil)
			lockPath := computeEnvString(t, env, "lock_path", map[string]any{"has_key": true, "key": key})
			sockPath := computeEnvString(t, env, "socket_path", nil)
			if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
				t.Fatal(err)
			}
			writeFileT(t, lockPath, "999999 0")
			st := time.Now().Add(-15 * time.Second)
			os.Chtimes(lockPath, st, st)

			defer func() {
				shutdownDaemonPath(sockPath, 3*time.Second)
				waitPathAlive(sockPath, false, 5*time.Second)
			}()
			spec := map[string]any{
				"steps": []map[string]any{
					{"op": "new", "name": "c"},
					callStep("c", "cave__fixture_echo", map[string]any{"text": "stale-lock-ok"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
				},
			}
			out := runScenarioOneShot(t, clientLang, env, spec)
			// Lock must have been released on connectOrSpawn return.
			if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s lock not released after spawn: err=%v", clientLang, err)
			}
			if !strings.HasPrefix(stepResultText(t, out[1]), "echo:stale-lock-ok|") {
				t.Fatalf("%s stale lock call failed: %+v res=%s", clientLang, out[1], string(out[1].Result))
			}
			return out
		}
		gOut := runImpl("go")
		bOut := runImpl("blood")
		compareScenarioOuts(t, "stale lock spawn", gOut, bOut, true)
	})
}

func TestConcurrentSpawnFourClientsParity(t *testing.T) {
	for _, mode := range []string{"all-go", "all-blood", "mixed"} {
		t.Run(mode, func(t *testing.T) {
			e := newIsolatedEnv(t, "spawn4")
			env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
			sockPath := computeEnvString(t, env, "socket_path", nil)
			if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
				t.Fatal(err)
			}
			// Pre-seed stale lock to also exercise stale breaking under race in separate sub-run? Do without stale first:
			scenDir, _ := os.MkdirTemp(shortBase, "sp4")
			defer os.RemoveAll(scenDir)
			spFile := filepath.Join(scenDir, "spec.json")
			spec := map[string]any{
				"steps": []map[string]any{
					{"op": "new", "name": "c"},
					callStep("c", "cave__fixture_echo", map[string]any{"text": "spawn-ok"}, map[string]any{"sessionId": "spawn-test", "cwd": e.Work, "env": map[string]any{}}),
				},
			}
			b, _ := json.Marshal(spec)
			writeFileT(t, spFile, string(b))

			procs := make([]*bgProc, 4)
			for i := 0; i < 4; i++ {
				runEnv := cloneMap(env)
				runEnv["CAVE_TOOLS_DAEMON_SCENARIO_FILE"] = spFile
				delete(runEnv, "DAEMON_PARITY_ROLE")
				which := "go"
				if mode == "all-blood" {
					which = "blood"
				} else if mode == "mixed" {
					if i%2 == 1 {
						which = "blood"
					}
				}
				if which == "go" {
					runEnv["DAEMON_PARITY_ROLE"] = "scenario"
					procs[i] = startBgProc(t, os.Args[0], nil, runEnv, e.Work)
				} else {
					procs[i] = startBgProc(t, bloodProbeBin, nil, runEnv, e.Work)
				}
			}
			for i, p := range procs {
				if _, ok := p.wait(30 * time.Second); !ok {
					p.killIfRunning()
					t.Fatalf("client %d did not finish concurrent spawn", i)
				}
				if code := p.exitCode(); code != 0 {
					t.Fatalf("client %d exit %d stderr: %s", i, code, p.errBuf.String())
				}
				var out []scenarioStepOut
				if err := json.Unmarshal([]byte(p.out.String()), &out); err != nil {
					t.Fatalf("client %d parse out: %v out=%s", i, err, p.out.String())
				}
				if out[1].Failed || !out[1].Sent || !strings.HasPrefix(stepResultText(t, out[1]), "echo:spawn-ok|") {
					t.Fatalf("client %d bad outcome: %+v res=%s", i, out[1], string(out[1].Result))
				}
			}

			logB, _ := os.ReadFile(filepath.Join(env["CAVE_TOOLS_DATA_DIR"], "daemon.log"))
			if n := strings.Count(string(logB), "listening on"); n != 1 {
				t.Fatalf("daemon start count = %d, want 1\nlog:\n%s", n, string(logB))
			}
			dpid := rawHelloServerPid(t, sockPath)
			if !waitPathAlive(sockPath, true, 2*time.Second) {
				t.Fatal("daemon not running after concurrent spawn")
			}
			shutdownDaemonPath(sockPath, 3*time.Second)
			if !waitPathAlive(sockPath, false, 5*time.Second) {
				t.Fatal("daemon socket still alive after shutdown")
			}
			deadline := time.Now().Add(5 * time.Second)
			for processRunning(dpid) && time.Now().Before(deadline) {
				time.Sleep(50 * time.Millisecond)
			}
			if processRunning(dpid) {
				t.Fatalf("spawned daemon pid %d still running after shutdown", dpid)
			}
		})
	}
}

func TestDaemonSignalsParity(t *testing.T) {
	for _, which := range []string{"go", "blood"} {
		for _, sigCase := range []struct {
			sig  syscall.Signal
			name string
		}{{syscall.SIGINT, "SIGINT"}, {syscall.SIGTERM, "SIGTERM"}} {
			t.Run(which+"-"+sigCase.name, func(t *testing.T) {
				e := newIsolatedEnv(t, "sig")
				env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "600000"})
				dp := startDaemonProc(t, which, env)
				pid := dp.cmd.Process.Pid
				if err := syscall.Kill(pid, sigCase.sig); err != nil {
					t.Fatalf("kill signal: %v", err)
				}
				err, ok := dp.wait(5 * time.Second)
				if !ok {
					dp.killIfRunning()
					t.Fatalf("daemon did not exit on %s", sigCase.name)
				}
				if code := dp.exitCode(); code != 0 {
					t.Fatalf("%s exit code = %d want 0 (err %v, stderr %s)", which, code, err, dp.errBuf.String())
				}
				if !waitSocketFile(dp.SocketPath, false, 2*time.Second) {
					t.Fatalf("socket not removed after %s", sigCase.name)
				}
				logB, _ := os.ReadFile(filepath.Join(env["CAVE_TOOLS_DATA_DIR"], "daemon.log"))
				wantReason := "shutting down: " + sigCase.name
				if !strings.Contains(string(logB), wantReason) {
					t.Fatalf("log missing %q:\n%s", wantReason, string(logB))
				}
			})
		}
	}
}

func TestDaemonIdleAndInFlightParity(t *testing.T) {
	t.Run("idle-shutdown-no-conns", func(t *testing.T) {
		for _, which := range []string{"go", "blood"} {
			e := newIsolatedEnv(t, "idle0")
			env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "150"})
			t0 := time.Now()
			dp := startDaemonProc(t, which, env)
			if _, ok := dp.wait(5 * time.Second); !ok {
				dp.killIfRunning()
				t.Fatalf("%s idle daemon did not exit", which)
			}
			elapsed := time.Since(t0)
			if elapsed < 100*time.Millisecond || elapsed > 4*time.Second {
				t.Fatalf("%s idle exit timing odd: %v", which, elapsed)
			}
			if socketExists(dp.SocketPath) {
				t.Fatalf("%s socket not removed on idle exit", which)
			}
			logB, _ := os.ReadFile(filepath.Join(env["CAVE_TOOLS_DATA_DIR"], "daemon.log"))
			if !strings.Contains(string(logB), "shutting down: idle") {
				t.Fatalf("%s log missing idle reason:\n%s", which, string(logB))
			}
		}
	})

	t.Run("idle-shutdown-after-client-close", func(t *testing.T) {
		for _, which := range []string{"go", "blood"} {
			e := newIsolatedEnv(t, "idle1")
			env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "150"})
			dp := startDaemonProc(t, which, env)
			c := dialRaw(t, dp.SocketPath)
			c.sendLine(t, `{"id":1,"method":"hello"}`)
			_ = c.readLine(t, 5*time.Second)
			c.close()
			if !waitSocketFile(dp.SocketPath, false, 5*time.Second) {
				t.Fatalf("%s socket still present after idle client close", which)
			}
			if err, ok := dp.wait(5 * time.Second); !ok || dp.exitCode() != 0 {
				t.Fatalf("%s idle exit code != 0 ok=%v err=%v", which, ok, err)
			}
			logB, _ := os.ReadFile(filepath.Join(env["CAVE_TOOLS_DATA_DIR"], "daemon.log"))
			if !strings.Contains(string(logB), "shutting down: idle") {
				t.Fatalf("%s log missing idle reason", which)
			}
		}
	})

	t.Run("in-flight-keeps-alive", func(t *testing.T) {
		for _, which := range []string{"go", "blood"} {
			e := newIsolatedEnv(t, "inflight")
			env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "150"})
			dp := startDaemonProc(t, which, env)
			c := dialRaw(t, dp.SocketPath)
			c.sendLine(t, `{"id":1,"method":"hello"}`)
			_ = c.readLine(t, 5*time.Second)
			c.sendLine(t, `{"id":2,"method":"call","tool":"cave__fixture_slow","args":{"text":"inflight","ms":700},"ctx":{"cwd":"/tmp"}}`)
			c.close()
			time.Sleep(400 * time.Millisecond)
			conn, err := net.DialTimeout("unix", dp.SocketPath, time.Second)
			if err != nil {
				t.Fatalf("%s daemon exited while a call was in flight: %v", which, err)
			}
			conn.Close()
			if !waitSocketFile(dp.SocketPath, false, 5*time.Second) {
				t.Fatalf("%s daemon did not exit after in-flight finished + idle", which)
			}
			if err, ok := dp.wait(5 * time.Second); !ok || dp.exitCode() != 0 {
				t.Fatalf("%s daemon exit status wrong: ok=%v err=%v code=%d", which, ok, err, dp.exitCode())
			}
		}
	})
}

func TestServerCancelKillsShellAcrossServers(t *testing.T) {
	for _, dKind := range []string{"go", "blood"} {
		for _, cMode := range []string{"raw", "go-client", "blood-client"} {
			t.Run(dKind+"-"+cMode, func(t *testing.T) {
				e := newIsolatedEnv(t, "cancelsh")
				env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
				dp := startDaemonProc(t, dKind, env)
				dir, _ := os.MkdirTemp(shortBase, "cx")
				t.Cleanup(func() { os.RemoveAll(dir) })
				pidFile := filepath.Join(dir, "pid")
				marker := filepath.Join(dir, "survived")
				command := "echo $$ > '" + pidFile + "'; /bin/sleep 30; echo done > '" + marker + "'"

				switch cMode {
				case "raw":
					c := dialRaw(t, dp.SocketPath)
					defer c.close()
					c.sendLine(t, `{"id":1,"method":"hello"}`)
					_ = c.readLine(t, 5*time.Second)
					req, _ := json.Marshal(map[string]any{
						"id": 2, "method": "call", "tool": "cave__fixture_shell",
						"args": map[string]any{"text": command}, "ctx": map[string]any{"cwd": dir},
					})
					c.sendLine(t, string(req))
					waitFileContent(t, pidFile, 5*time.Second)
					c.sendLine(t, `{"id":3,"method":"cancel","targetId":2}`)
					// Collect until we get reply for id 3:
					deadline := time.Now().Add(5 * time.Second)
					gotCancelReply := false
					for time.Now().Before(deadline) && !gotCancelReply {
						line := c.readLine(t, 5*time.Second)
						var m map[string]any
						_ = json.Unmarshal([]byte(line), &m)
						if m["id"] == float64(3) {
							res := m["result"].(map[string]any)
							if res["ok"] != true || res["cancelled"] != true {
								t.Fatalf("cancel reply wrong: %s", line)
							}
							gotCancelReply = true
						}
					}
					if !gotCancelReply {
						t.Fatal("cancel reply not received")
					}
					c.sendLine(t, `{"id":4,"method":"cancel","targetId":999}`)
					for {
						line := c.readLine(t, 5*time.Second)
						if strings.Contains(line, `"id":4`) {
							if !strings.Contains(line, `"cancelled":false`) {
								t.Fatalf("unknown cancel reply wrong: %s", line)
							}
							break
						}
					}
				case "go-client", "blood-client":
					spec := map[string]any{
						"steps": []map[string]any{
							{"op": "new", "name": "c"},
							{"op": "call_cancel", "name": "c", "mode": "external", "delay_ms": 350, "tool": "cave__fixture_shell", "args": map[string]any{"text": command}, "call": map[string]any{"sessionId": "cancel", "cwd": dir, "env": map[string]any{}}},
							callStep("c", "cave__fixture_echo", map[string]any{"text": "after-cancel"}, map[string]any{"sessionId": "cancel", "cwd": dir}),
						},
					}
					impl := "go"
					if cMode == "blood-client" {
						impl = "blood"
					}
					out := runScenarioOneShot(t, impl, env, spec)
					if !out[1].Failed || out[1].Error != "context canceled" || !out[1].Sent {
						t.Fatalf("cancelled Call outcome wrong: %+v", out[1])
					}
					if out[2].Failed || !strings.HasPrefix(stepResultText(t, out[2]), "echo:after-cancel|") {
						t.Fatalf("follow-up call after cancel failed: %+v res=%s", out[2], string(out[2].Result))
					}
				}

				// Verify child process died and marker never created:
				rawPid, err := os.ReadFile(pidFile)
				if err != nil {
					t.Fatalf("pid file missing: %v", err)
				}
				cpid, _ := strconv.Atoi(strings.TrimSpace(string(rawPid)))
				deadline := time.Now().Add(5 * time.Second)
				for processRunning(cpid) && time.Now().Before(deadline) {
					time.Sleep(20 * time.Millisecond)
				}
				if processRunning(cpid) {
					t.Fatalf("cancelled shell child %d still alive", cpid)
				}
				if _, err := os.Stat(marker); err == nil {
					t.Fatal("cancelled shell command wrote marker (kept running)")
				}
			})
		}
	}
}

func waitFileContent(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("file %s never written", path)
}

func TestGoReferenceStatsReleaseIntact(t *testing.T) {
	// Runs Go's TestServerClientStatsRelease flow against real Go StartDaemon + real compression to
	// confirm reference behavior (pid stats released only when last connection reporting pid closes).
	e := newIsolatedEnv(t, "gostats")
	for k, v := range e.Env {
		t.Setenv(k, v)
	}
	t.Setenv("CAVE_TOOLS_DAEMON_IDLE_MS", "600000")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- daemonStartReal(ctx) }()
	path := computeEnvString(t, e.Env, "socket_path", nil)
	if !waitPathAlive(path, true, 5*time.Second) {
		t.Fatal("go reference daemon not alive")
	}
	const pid = 918273
	statsCtx := runtime.RunWithContext(context.Background(), &runtime.CallContext{
		SessionID: "stats", Cwd: "/tmp", Env: map[string]string{}, ClientPID: intPtr(pid),
	}, func(c context.Context) context.Context { return c })
	total := func() int64 { return compression.BuildStats(statsCtx, nil).Savings.TotalCalls }

	c1, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c1.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(c1, `{"id":1,"method":"hello","clientPid":%d}`+"\n", pid)
	bufLineConn(t, c1)
	fmt.Fprintf(c1, `{"id":2,"method":"call","tool":"cave__fixture_stats","args":{},"ctx":{"cwd":"/tmp"}}`+"\n")
	bufLineConn(t, c1)
	if total() < 1 {
		t.Fatalf("fixture stats total calls = %d want >= 1", total())
	}
	c2, _ := net.DialTimeout("unix", path, time.Second)
	c2.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(c2, `{"id":1,"method":"hello","clientPid":%d}`+"\n", pid)
	bufLineConn(t, c2)
	c2.Close()
	time.Sleep(100 * time.Millisecond)
	if total() < 1 {
		t.Fatal("stats released while another connection still reports pid")
	}
	c1.Close()
	deadline := time.Now().Add(2 * time.Second)
	for total() != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if total() != 0 {
		t.Fatalf("stats not released after last pid connection: %d", total())
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("StartDaemon returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("StartDaemon did not return after cancel")
	}
}

func intPtr(v int) *int { return &v }

func bufLineConn(t *testing.T, c net.Conn) {
	b := make([]byte, 4096)
	_, err := c.Read(b)
	if err != nil {
		t.Fatalf("read conn line: %v", err)
	}
}

func daemonStartReal(ctx context.Context) error {
	return daemon.StartDaemon(ctx, fixtureTools(), fixtureCall)
}

func TestBloodStatsReleasePidCounting(t *testing.T) {
	e := newIsolatedEnv(t, "bstats")
	env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
	dp := startDaemonProc(t, "blood", env)
	const pid = 918274

	c1 := dialRaw(t, dp.SocketPath)
	c1.sendLine(t, `{"id":1,"method":"hello","clientPid":918274}`)
	_ = c1.readLine(t, 5*time.Second)
	c1.sendLine(t, `{"id":2,"method":"call","tool":"cave__fixture_echo","args":{"text":"x"},"ctx":{"cwd":"/tmp"}}`)
	_ = c1.readLine(t, 5*time.Second)

	c2 := dialRaw(t, dp.SocketPath)
	c2.sendLine(t, `{"id":1,"method":"hello","clientPid":918274}`)
	_ = c2.readLine(t, 5*time.Second)
	c2.close() // second connection closes while first still open -> NO release!
	time.Sleep(150 * time.Millisecond)

	// Query maint snapshot via fixture_stats on c1 (still open):
	c1.sendLine(t, `{"id":3,"method":"call","tool":"cave__fixture_stats","args":{},"ctx":{"cwd":"/tmp"}}`)
	rBefore := c1.readLine(t, 5*time.Second)
	t.Logf("maint before last close: %s", rBefore)

	c1.close() // last connection for pid closes -> release recorded!

	// Open fresh connection without clientPid to query snapshot:
	c3 := dialRaw(t, dp.SocketPath)
	defer c3.close()
	c3.sendLine(t, `{"id":1,"method":"hello"}`)
	_ = c3.readLine(t, 5*time.Second)
	deadline := time.Now().Add(3 * time.Second)
	released := false
	for time.Now().Before(deadline) && !released {
		c3.sendLine(t, `{"id":2,"method":"call","tool":"cave__fixture_stats","args":{},"ctx":{"cwd":"/tmp"}}`)
		line := c3.readLine(t, 5*time.Second)
		var m map[string]any
		_ = json.Unmarshal([]byte(line), &m)
		res := m["result"].(map[string]any)
		blocks := res["content"].([]any)
		txt := blocks[0].(map[string]any)["text"].(string)
		var snap struct {
			Startup int   `json:"startup"`
			Pids    []int `json:"pids"`
		}
		if err := json.Unmarshal([]byte(txt), &snap); err != nil {
			t.Fatalf("stats tool returned non-json text %q (line %s)", txt, line)
		}
		if len(snap.Pids) > 0 {
			if snap.Startup < 1 || len(snap.Pids) != 1 || snap.Pids[0] != pid {
				t.Fatalf("unexpected maint release snapshot: %+v (before: %s)", snap, rBefore)
			}
			released = true
		} else {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !released {
		t.Fatalf("ReleaseClientStats trigger never recorded on last pid close (before: %s)", rBefore)
	}
}
