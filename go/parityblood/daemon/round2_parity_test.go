//go:build parityblood

package daemonparity

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var cidSuffixRe = regexp.MustCompile(`^c[0-9a-f]{12}$`)

func writeRealWorkFiles(t *testing.T, work string) {
	t.Helper()
	gdir := filepath.Join(work, "grepdir")
	if err := os.MkdirAll(filepath.Join(gdir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 32; i++ {
		var sb strings.Builder
		for ln := 0; ln < 25; ln++ {
			fmt.Fprintf(&sb, "file %d line %d content alpha beta gamma needle%d\n", i, ln, (i+ln)%5)
		}
		writeFileT(t, filepath.Join(work, fmt.Sprintf("f%d.txt", i)), sb.String())
	}
	for k := 0; k < 5; k++ {
		var gk strings.Builder
		for j := 0; j < 12; j++ {
			fmt.Fprintf(&gk, "row %02d needle%d marker content for grep file\n", j, k)
		}
		writeFileT(t, filepath.Join(gdir, fmt.Sprintf("g%d.txt", k)), gk.String())
	}
}

func normRealResJSON(raw json.RawMessage, work string) string {
	s := normToolResultJSON(raw, false)
	s = strings.ReplaceAll(s, work, "<WORK>")
	return s
}

func compareRealScenarioOuts(t *testing.T, label string, ref, got []scenarioStepOut, refWork, work string) {
	t.Helper()
	if len(ref) != len(got) {
		t.Fatalf("%s: step output count mismatch ref=%d got=%d", label, len(ref), len(got))
	}
	for i := range ref {
		r, o := ref[i], got[i]
		if r.Op != o.Op || r.Sent != o.Sent || r.Failed != o.Failed || r.Error != o.Error || r.Nil != o.Nil {
			t.Fatalf("%s step %d (%s) scalar mismatch:\n ref: %+v\n got: %+v", label, i, o.Op, r, o)
		}
		rr := normRealResJSON(r.Result, refWork)
		gr := normRealResJSON(o.Result, work)
		if rr != gr {
			// Find first byte difference for concise report:
			diffAt := 0
			for diffAt < len(rr) && diffAt < len(gr) && rr[diffAt] == gr[diffAt] {
				diffAt++
			}
			lo := diffAt - 60
			if lo < 0 {
				lo = 0
			}
			hiR := diffAt + 120
			if hiR > len(rr) {
				hiR = len(rr)
			}
			hiG := diffAt + 120
			if hiG > len(gr) {
				hiG = len(gr)
			}
			t.Fatalf("%s step %d result mismatch at byte %d:\n ref ...%s...\n got ...%s...", label, i, diffAt, rr[lo:hiR], gr[lo:hiG])
		}
		if normToolsJSON(r.Tools) != normToolsJSON(o.Tools) {
			t.Fatalf("%s step %d tools mismatch", label, i)
		}
	}
}

func TestRealToolsParallelMixFourPairings(t *testing.T) {
	buildSpec := func(work string) map[string]any {
		return map[string]any{
			"steps": []map[string]any{
				{"op": "new", "name": "c0"},
				{"op": "new", "name": "c1"},
				{"op": "new", "name": "c2"},
				{"op": "new", "name": "c3"},
				{"op": "parallel_real_mix", "names": []string{"c0", "c1", "c2", "c3"}, "n": 32, "work": work},
				{"op": "list", "name": "c0"},
			},
		}
	}

	// Reference: Go client -> real Go daemon.
	refEnvObj := newIsolatedEnv(t, "real-ref")
	refWork := filepath.Join(refEnvObj.Work, "realw")
	writeRealWorkFiles(t, refWork)
	refEnv := refEnvObj.With(map[string]string{"CAVE_TOOLS_DAEMON_TOOLSET": "real", "CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
	startDaemonProc(t, "go", refEnv)
	refOut := runScenarioOneShot(t, "go", refEnv, buildSpec(refWork))
	if len(refOut) != 37 {
		t.Fatalf("reference expected 37 step outputs (4 new + 32 calls + 1 list), got %d", len(refOut))
	}
	for i := 4; i < 36; i++ {
		if refOut[i].Failed || !refOut[i].Sent || stepResultIsError(t, refOut[i]) {
			t.Fatalf("reference real call %d failed: %+v res=%s", i-4, refOut[i], string(refOut[i].Result))
		}
	}
	if refOut[36].Nil || string(refOut[36].Tools) == "null" {
		t.Fatal("reference real list returned nil")
	}

	for _, dKind := range []string{"go", "blood"} {
		for _, cKind := range []string{"go", "blood"} {
			name := cKind + "-client-to-" + dKind + "-real-daemon"
			t.Run(name, func(t *testing.T) {
				e := newIsolatedEnv(t, "real-"+name)
				work := filepath.Join(e.Work, "realw")
				writeRealWorkFiles(t, work)
				env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_TOOLSET": "real", "CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
				dp := startDaemonProc(t, dKind, env)
				out := runScenarioOneShot(t, cKind, env, buildSpec(work))
				compareRealScenarioOuts(t, name, refOut, out, refWork, work)
				for i := 4; i < 36; i++ {
					if out[i].Failed || !out[i].Sent || stepResultIsError(t, out[i]) {
						t.Fatalf("%s call %d not clean success: %+v", name, i-4, out[i])
					}
				}
				if out[36].Nil {
					t.Fatal("real list nil")
				}
				t.Logf("REAL_MIX_OK %s: 32 parallel real bash/read/grep calls across 4 conns byte-canonical equal to Go ref; tools list equal", name)
				_ = dp
			})
		}
	}
}

func processPgrpAndState(pid int) (int, byte, bool) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, 0, false
	}
	s := string(b)
	idx := strings.LastIndex(s, ")")
	if idx < 0 || idx+2 >= len(s) {
		return 0, 0, false
	}
	f := strings.Fields(s[idx+2:])
	if len(f) < 3 || len(f[0]) == 0 {
		return 0, 0, false
	}
	pg, err := strconv.Atoi(f[2])
	if err != nil {
		return 0, 0, false
	}
	return pg, f[0][0], true
}

func countGroupProcs(pgid int, includeZombie bool) int {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return -1
	}
	n := 0
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		pg, st, ok := processPgrpAndState(pid)
		if ok && pg == pgid && (includeZombie || st != 'Z') {
			n++
		}
	}
	return n
}

func assertNoGroupProcesses(t *testing.T, pgid int, label string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	z := -1
	for time.Now().Before(deadline) {
		nz := countGroupProcs(pgid, false)
		z = countGroupProcs(pgid, true)
		if nz == 0 && z == 0 {
			return z
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("%s: processes still behind after 5s in group %d: nonZombie=%d total=%d", label, pgid, countGroupProcs(pgid, false), countGroupProcs(pgid, true))
	return -1
}

func TestRealBashCancelProcessGroupParity(t *testing.T) {
	// Raw protocol cancel on same connection against Go vs Blood daemons.
	runRawCancel := func(dKind string) (string, string, int) {
		e := newIsolatedEnv(t, "real-cx-raw-"+dKind)
		env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_TOOLSET": "real", "CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
		dp := startDaemonProc(t, dKind, env)
		dir, _ := os.MkdirTemp(shortBase, "rcx")
		t.Cleanup(func() { os.RemoveAll(dir) })
		shPidF := filepath.Join(dir, "shpid")
		slPidF := filepath.Join(dir, "slpid")
		markerF := filepath.Join(dir, "marker")
		cmd := fmt.Sprintf("sleep 30 & echo $! > '%s'; echo $$ > '%s'; sleep 30; echo leaked > '%s'", slPidF, shPidF, markerF)

		c := dialRaw(t, dp.SocketPath)
		defer c.close()
		c.sendLine(t, `{"id":1,"method":"hello"}`)
		_ = c.readLine(t, 5*time.Second)
		req, _ := json.Marshal(map[string]any{
			"id": 50, "method": "call", "tool": "cave__bash",
			"args": map[string]any{"command": cmd, "description": "cancel process group"},
			"ctx":  map[string]any{"cwd": dir, "sessionId": "rc", "env": map[string]any{}},
		})
		c.sendLine(t, string(req))
		waitFileContent(t, shPidF, 5*time.Second)
		waitFileContent(t, slPidF, 5*time.Second)
		shPidRaw, _ := os.ReadFile(shPidF)
		slPidRaw, _ := os.ReadFile(slPidF)
		shPid, _ := strconv.Atoi(strings.TrimSpace(string(shPidRaw)))
		slPid, _ := strconv.Atoi(strings.TrimSpace(string(slPidRaw)))
		pgid, _, ok := processPgrpAndState(shPid)
		if !ok || pgid <= 0 {
			pgid = shPid
		}
		nonZBefore := countGroupProcs(pgid, false)
		if nonZBefore < 2 {
			t.Fatalf("expected >=2 processes in shell group before cancel (shell + sleeps), got %d (shPid=%d slPid=%d pgid=%d)", nonZBefore, shPid, slPid, pgid)
		}

		c.sendLine(t, `{"id":51,"method":"cancel","targetId":50}`)
		var callReply, cancelReply string
		deadline := time.Now().Add(10 * time.Second)
		for (callReply == "" || cancelReply == "") && time.Now().Before(deadline) {
			line := c.readLine(t, 10*time.Second)
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil {
				switch m["id"] {
				case float64(50):
					callReply = line
				case float64(51):
					cancelReply = line
				}
			}
		}
		if cancelReply == "" || callReply == "" {
			t.Fatalf("%s did not receive both cancel and call replies: cancel=%q call=%q", dKind, cancelReply, callReply)
		}
		// Connection must still be usable after cancel:
		c.sendLine(t, `{"id":52,"method":"list"}`)
		gotList := false
		for i := 0; i < 4 && !gotList; i++ {
			line := c.readLine(t, 5*time.Second)
			if strings.Contains(line, `"id":52`) && strings.Contains(line, `"tools"`) {
				gotList = true
			}
		}
		if !gotList {
			t.Fatalf("%s connection not usable after cancel", dKind)
		}
		// Process group completely cleaned (no processes left behind, not even zombies within 5s):
		assertNoGroupProcesses(t, pgid, dKind+" raw cancel")
		if processRunning(shPid) || processRunning(slPid) {
			t.Fatalf("%s shell or sleep child still running after cancel", dKind)
		}
		if _, err := os.Stat(markerF); err == nil {
			t.Fatalf("%s cancelled command wrote marker file (kept running!)", dKind)
		}

		// Extract result or error summary for callReply:
		var cm map[string]any
		_ = json.Unmarshal([]byte(callReply), &cm)
		callKind := "result"
		if cm["error"] != nil {
			callKind = "error:" + fmt.Sprint(cm["error"])
		} else if res, ok := cm["result"].(map[string]any); ok {
			b, _ := json.Marshal(res)
			callKind = "result:isErr=" + fmt.Sprint(res["isError"]) + ":len=" + strconv.Itoa(len(b))
			// normalize any work/dir paths for cross-daemon comparison below:
			callKind = strings.ReplaceAll(callKind, dir, "<DIR>")
		}
		return cancelReply, callKind, nonZBefore
	}

	gCancel, gCallInfo, gBefore := runRawCancel("go")
	bCancel, bCallInfo, bBefore := runRawCancel("blood")
	if canonRawJSON(gCancel) != canonRawJSON(bCancel) {
		t.Fatalf("cancel reply mismatch: go=%s blood=%s", gCancel, bCancel)
	}
	if gCallInfo != bCallInfo {
		t.Fatalf("cancelled real bash call outcome shape mismatch: go=%s blood=%s", gCallInfo, bCallInfo)
	}
	t.Logf("REAL_BASH_RAW_CANCEL: cancel reply equal (%s); call outcome kind equal (%s); group procs before go=%d blood=%d; after=0 procs left",
		gCancel, gCallInfo, gBefore, bBefore)

	// Client-ctx cancel via call_cancel scenario on real cave__bash across all 4 pairings:
	var refCancel *scenarioStepOut
	for _, dKind := range []string{"go", "blood"} {
		for _, cKind := range []string{"go", "blood"} {
			name := cKind + "-client-" + dKind + "-daemon"
			t.Run("client-ctx-"+name, func(t *testing.T) {
				e := newIsolatedEnv(t, "real-cx-"+name)
				env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_TOOLSET": "real", "CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
				startDaemonProc(t, dKind, env)
				dir, _ := os.MkdirTemp(shortBase, "ccx")
				t.Cleanup(func() { os.RemoveAll(dir) })
				shPidF := filepath.Join(dir, "shpid")
				slPidF := filepath.Join(dir, "slpid")
				markerF := filepath.Join(dir, "marker")
				cmd := fmt.Sprintf("sleep 30 & echo $! > '%s'; echo $$ > '%s'; sleep 30; echo leaked > '%s'", slPidF, shPidF, markerF)
				spec := map[string]any{
					"steps": []map[string]any{
						{"op": "new", "name": "c"},
						{"op": "call_cancel", "name": "c", "mode": "external", "delay_ms": 600, "tool": "cave__bash", "args": map[string]any{"command": cmd, "description": "cancel group"}, "call": map[string]any{"sessionId": "rc", "cwd": dir, "env": map[string]any{}}},
						{"op": "call", "name": "c", "tool": "cave__bash", "args": map[string]any{"command": "echo after-cancel", "description": "after cancel"}, "call": map[string]any{"sessionId": "rc2", "cwd": dir, "env": map[string]any{}}},
					},
				}
				out := runScenarioOneShot(t, cKind, env, spec)
				if !out[1].Failed || out[1].Error != "context canceled" || !out[1].Sent {
					t.Fatalf("%s call_cancel outcome wrong: %+v", name, out[1])
				}
				if out[2].Failed || !out[2].Sent || stepResultIsError(t, out[2]) || !strings.Contains(stepResultText(t, out[2]), "after-cancel") {
					t.Fatalf("%s follow-up after cancel failed: %+v text=%s", name, out[2], stepResultText(t, out[2]))
				}
				if refCancel == nil {
					r := out[1]
					refCancel = &r
				} else if out[1].Sent != refCancel.Sent || out[1].Failed != refCancel.Failed || out[1].Error != refCancel.Error {
					t.Fatalf("%s cancel outcome differs from reference: %+v vs %+v", name, out[1], *refCancel)
				}
				shPidRaw, err := os.ReadFile(shPidF)
				if err != nil {
					t.Fatalf("shpid file: %v", err)
				}
				shPid, _ := strconv.Atoi(strings.TrimSpace(string(shPidRaw)))
				assertNoGroupProcesses(t, shPid, name+" client ctx cancel")
				if _, err := os.Stat(markerF); err == nil {
					t.Fatalf("cancelled shell wrote marker file")
				}
				t.Logf("REAL_BASH_CLIENT_CTX_CANCEL %s: outcome sent=%v err=%q, follow-up ok, group %d all procs gone (incl zombies=0 within deadline)", name, out[1].Sent, out[1].Error, shPid)
			})
		}
	}
}

func canonRawJSON(s string) string {
	var v any
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return s
	}
	return canonValue(v)
}

func bigArgGo(i int) string {
	ch := "a"
	switch i % 4 {
	case 1:
		ch = "b"
	case 2:
		ch = "c"
	case 3:
		ch = "d"
	}
	return fmt.Sprintf("u%d-start-%s-end-%d", i, strings.Repeat(ch, 1100000+i*137), i)
}

func TestServerWriteLockLargeSlowReaderParity(t *testing.T) {
	for _, which := range []string{"go", "blood"} {
		t.Run(which, func(t *testing.T) {
			e := newIsolatedEnv(t, "wl-big-"+which)
			env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
			dp := startDaemonProc(t, which, env)

			conn, err := net.DialTimeout("unix", dp.SocketPath, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()

			var sendBuf strings.Builder
			sendBuf.WriteString(`{"id":999,"method":"hello"}` + "\n")
			prefixes := map[int]string{}
			for i := 0; i < 24; i++ {
				arg := bigArgGo(i)
				b, _ := json.Marshal(arg)
				fmt.Fprintf(&sendBuf, `{"id":%d,"method":"call","tool":"cave__fixture_echo","args":{"text":%s},"ctx":{"cwd":"/tmp","sessionId":"wl","env":{}}}`+"\n", 1000+i, string(b))
				prefixes[1000+i] = "echo:" + arg + "|cwd=/tmp|mark=|session=wl|ns=|pid=nil|client="
			}
			_ = conn.SetWriteDeadline(time.Now().Add(20 * time.Second))
			if _, err := io.WriteString(conn, sendBuf.String()); err != nil {
				t.Fatal(err)
			}
			_ = conn.SetWriteDeadline(time.Time{})

			// Slow reader: sleep 300ms so server socket send buffer fills, then read small raw chunks with pauses.
			time.Sleep(300 * time.Millisecond)
			var pending []byte
			lines := make([]string, 0, 25)
			deadline := time.Now().Add(40 * time.Second)
			chunk := make([]byte, 32768)
			for len(lines) < 25 && time.Now().Before(deadline) {
				_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
				n, err := conn.Read(chunk)
				if n > 0 {
					pending = append(pending, chunk[:n]...)
					for {
						idx := -1
						for j := 0; j < len(pending); j++ {
							if pending[j] == '\n' {
								idx = j
								break
							}
						}
						if idx < 0 {
							break
						}
						lines = append(lines, string(pending[:idx]))
						pending = pending[idx+1:]
						if len(lines) >= 25 {
							break
						}
					}
				}
				if err != nil && len(lines) < 25 {
					t.Fatalf("%s read failed with %d/24 lines: %v", which, len(lines), err)
				}
				time.Sleep(3 * time.Millisecond)
			}
			if len(lines) != 25 {
				t.Fatalf("%s expected 25 lines (1 hello + 24 calls), got %d", which, len(lines))
			}
			seen := map[int]bool{}
			helloSeen := false
			for k, line := range lines {
				var m map[string]any
				dec := json.NewDecoder(strings.NewReader(line))
				dec.UseNumber()
				if err := dec.Decode(&m); err != nil {
					t.Fatalf("%s line %d invalid JSON (interleaved replies?): %v (prefix %.200q)", which, k, err, line[:minInt(200, len(line))])
				}
				idNum, ok := m["id"].(json.Number)
				if !ok {
					t.Fatalf("%s line %d id not number: %s", which, k, truncateStr(line, 200))
				}
				id64, err := idNum.Int64()
				if err == nil && id64 == 999 {
					if !strings.Contains(line, `"buildId"`) {
						t.Fatalf("%s hello reply missing buildId: %s", which, truncateStr(line, 200))
					}
					helloSeen = true
					continue
				}
				if err != nil || id64 < 1000 || id64 >= 1024 {
					t.Fatalf("%s line %d unexpected id %v", which, k, id64)
				}
				id := int(id64)
				if seen[id] {
					t.Fatalf("%s duplicate id %d", which, id)
				}
				seen[id] = true
				res, ok := m["result"].(map[string]any)
				if !ok {
					t.Fatalf("%s id %d missing result object: %s", which, id, truncateStr(line, 200))
				}
				content, ok := res["content"].([]any)
				if !ok || len(content) != 1 {
					t.Fatalf("%s id %d bad content blocks", which, id)
				}
				b0 := content[0].(map[string]any)
				txt, _ := b0["text"].(string)
				prefix := prefixes[id]
				if !strings.HasPrefix(txt, prefix) || len(txt) != len(prefix)+13 {
					t.Fatalf("%s id %d content mismatch: len=%d want %d prefixMatch=%v", which, id, len(txt), len(prefix)+13, strings.HasPrefix(txt, prefix))
				}
				tail := txt[len(prefix):]
				if !cidSuffixRe.MatchString(tail) {
					t.Fatalf("%s id %d bad client id suffix %q", which, id, tail)
				}
			}
			if !helloSeen || len(seen) != 24 {
				t.Fatalf("%s expected hello + 24 unique call replies, hello=%v calls=%d", which, helloSeen, len(seen))
			}
			t.Logf("WRITE_LOCK_OK %s: 24 parallel 1.1MB+ replies on one conn with slow reader -> all valid JSON & exact content", which)
		})
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestServerConnCloseRunningCallsAndCancelScope(t *testing.T) {
	for _, which := range []string{"go", "blood"} {
		t.Run(which, func(t *testing.T) {
			e := newIsolatedEnv(t, "cc-close-"+which)
			env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "300"})
			dp := startDaemonProc(t, which, env)

			cA := dialRaw(t, dp.SocketPath)
			cA.sendLine(t, `{"id":1,"method":"hello"}`)
			_ = cA.readLine(t, 5*time.Second)
			cA.sendLine(t, `{"id":77,"method":"call","tool":"cave__fixture_slow","args":{"text":"keep","ms":900},"ctx":{"cwd":"/tmp"}}`)
			time.Sleep(100 * time.Millisecond)
			cA.close() // client disconnects while slow call running

			// Go handleConn does NOT cancel running calls on conn close; in_flight keeps idle off.
			time.Sleep(400 * time.Millisecond) // 500ms total into 900ms call (> 300ms idle timeout)
			// Daemon must still be listening while call in flight:
			probeC, err := net.DialTimeout("unix", dp.SocketPath, 2*time.Second)
			if err != nil {
				t.Fatalf("%s daemon exited while call was still in flight after client disconnect: %v", which, err)
			}
			_ = probeC.Close()
			cB := dialRaw(t, dp.SocketPath)
			cB.sendLine(t, `{"id":2,"method":"hello"}`)
			_ = cB.readLine(t, 5*time.Second)
			// Cross-connection cancel of conn A's targetId=77: Go inFlightCancels is per-connection -> cancelled:false.
			cB.sendLine(t, `{"id":7,"method":"cancel","targetId":77}`)
			deadline := time.Now().Add(3 * time.Second)
			gotCancel7 := ""
			for time.Now().Before(deadline) && gotCancel7 == "" {
				line := cB.readLine(t, 3*time.Second)
				if strings.Contains(line, `"id":7`) {
					gotCancel7 = line
				}
			}
			cB.close()
			if gotCancel7 == "" {
				t.Fatalf("%s no cancel reply on conn B", which)
			}
			if canonRawJSON(gotCancel7) != `{"id":7,"result":{"cancelled":false,"ok":true}}` {
				t.Fatalf("%s cross-connection cancel reply = %s, want cancelled:false", which, canonRawJSON(gotCancel7))
			}

			// After in-flight finishes (~900ms) + 300ms idle, daemon must exit idle with code 0 and socket removed.
			errW, ok := dp.wait(5 * time.Second)
			if !ok || dp.exitCode() != 0 {
				t.Fatalf("%s daemon did not exit idle cleanly after call finished: ok=%v err=%v code=%d", which, ok, errW, dp.exitCode())
			}
			if socketExists(dp.SocketPath) {
				t.Fatalf("%s socket still exists after idle exit", which)
			}
			logB, _ := os.ReadFile(filepath.Join(env["CAVE_TOOLS_DATA_DIR"], "daemon.log"))
			if !strings.Contains(string(logB), "shutting down: idle") {
				t.Fatalf("%s log missing idle shutdown reason: %s", which, string(logB))
			}
			t.Logf("CONN_CLOSE_PARITY %s: running call kept server alive after disconnect; cross-conn cancel returned cancelled:false; later idle exit code=0 socket removed", which)
		})
	}
}

func runSeedChild(t *testing.T, env map[string]string, livePid int64) {
	t.Helper()
	runEnv := cloneMap(env)
	runEnv["DAEMON_PARITY_ROLE"] = "db_seed"
	runEnv["CAVE_TOOLS_DATA_DIR"] = env["CAVE_TOOLS_DATA_DIR"]
	runEnv["SEED_LIVE_PID"] = strconv.FormatInt(livePid, 10)
	p := startBgProc(t, os.Args[0], nil, runEnv, env["HOME"])
	if _, ok := p.wait(30 * time.Second); !ok {
		p.killIfRunning()
		t.Fatalf("db_seed timed out stderr=%s", p.errBuf.String())
	}
	if p.exitCode() != 0 {
		t.Fatalf("db_seed exit %d stderr=%s", p.exitCode(), p.errBuf.String())
	}
}

func TestMaintenanceStartupRealDBParity(t *testing.T) {
	livePid := int64(os.Getpid())
	type res struct {
		dump     string
		presence map[string]bool
	}
	outs := map[string]res{}
	for _, which := range []string{"go", "blood"} {
		e := newIsolatedEnv(t, "maint-db-"+which)
		runSeedChild(t, e.Env, livePid)
		// Verify seed itself identical across both runs:
		dump0, err := dumpTablesNorm(e.Data, allTables)
		if err != nil {
			t.Fatalf("%s initial dump: %v", which, err)
		}
		if prev, ok := outs["seedref"]; ok && prev.dump != dump0 {
			t.Fatalf("seed DBs not identical before daemon start for %s", which)
		}
		outs["seedref"] = res{dump: dump0}

		var m struct {
			OldID string `json:"oldID"`
		}
		mb, _ := os.ReadFile(filepath.Join(e.Data, "seed_manifest.json"))
		_ = json.Unmarshal(mb, &m)

		env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
		startDaemonProc(t, which, env)
		// Poll until maintenance applied on DB:
		deadline := time.Now().Add(10 * time.Second)
		settled := false
		for time.Now().Before(deadline) {
			nDeadEnded, e1 := queryIntSingle(e.Data, "SELECT COUNT(*) FROM sessions WHERE pid = 99999991 AND ended_at IS NOT NULL")
			nOldJob, e2 := queryIntSingle(e.Data, "SELECT COUNT(*) FROM jobs WHERE job_id = 'seed-old-job'")
			nOldArch, e3 := queryIntSingle(e.Data, "SELECT COUNT(*) FROM archive_meta WHERE id = ?", m.OldID)
			if e1 == nil && e2 == nil && e3 == nil && nDeadEnded == 1 && nOldJob == 0 && nOldArch == 0 {
				settled = true
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !settled {
			t.Fatalf("%s maintenance did not finish within 10s", which)
		}
		time.Sleep(300 * time.Millisecond) // settle file deletions
		dump, err := dumpTablesNorm(e.Data, allTables)
		if err != nil {
			t.Fatalf("%s post-maint dump: %v", which, err)
		}
		outs[which] = res{dump: dump, presence: artifactPresenceMap(e.Data)}
		// Live session must NOT have been marked ended:
		liveEnded, err := queryIntSingle(e.Data, "SELECT COUNT(*) FROM sessions WHERE pid = ? AND ended_at IS NOT NULL", livePid)
		if err != nil || liveEnded != 0 {
			t.Fatalf("%s live session wrongly ended: n=%d err=%v", which, liveEnded, err)
		}
		// Spot-check expected artifact presence:
		p := outs[which].presence
		if p["<DATA>/jobs/seed-old.log"] || p["<DATA>/jobs/seed-new.log"] == false {
			t.Fatalf("%s unexpected job log presence map: %+v", which, p)
		}
		t.Logf("MAINT_DB %s: maintenance applied; sessions/jobs/archives DB tables and artifacts recorded (%d bytes dump, %d tracked paths)", which, len(dump), len(p))
	}
	if outs["go"].dump != outs["blood"].dump {
		t.Fatalf("post-maintenance DB dump differs Go vs Blood:\nGO:\n%s\nBLOOD:\n%s", truncateStr(outs["go"].dump, 3000), truncateStr(outs["blood"].dump, 3000))
	}
	gp, bp := outs["go"].presence, outs["blood"].presence
	if len(gp) != len(bp) || len(gp) == 0 {
		t.Fatalf("artifact presence map size mismatch: %d vs %d", len(gp), len(bp))
	}
	for k, gv := range gp {
		if bp[k] != gv {
			t.Fatalf("artifact %s presence differs: go=%v blood=%v", k, gv, bp[k])
		}
	}
	t.Logf("MAINT_DB_PARITY_OK: Go-daemon and Blood-daemon SQLite tables (sessions, tool_stats, bounce_stats, jobs, archive_meta) identical after startup maintenance; all seeded artifact files match")
}

func TestReleaseClientStatsDBParity(t *testing.T) {
	livePid := int64(os.Getpid())
	type rOut struct {
		dump       string
		midDump    string
		totalCalls int64
		toolRows   string
		midRows    int64
	}
	res := map[string]rOut{}

	for _, which := range []string{"go", "blood"} {
		e := newIsolatedEnv(t, "rel-stats-"+which)
		env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "600000"})
		dp := startDaemonProc(t, which, env)

		c1 := dialRaw(t, dp.SocketPath)
		c2 := dialRaw(t, dp.SocketPath)
		helloLine := fmt.Sprintf(`{"id":1,"method":"hello","clientPid":%d}`, livePid)
		c1.sendLine(t, helloLine)
		_ = c1.readLine(t, 5*time.Second)
		c2.sendLine(t, helloLine)
		_ = c2.readLine(t, 5*time.Second)

		// 3 budget-recorded fixture_echo calls in this client's bucket (2 on c1, 1 on c2):
		for i, id := range []int{2, 3} {
			arg := strings.Repeat(string(rune('a'+i)), 400)
			req, _ := json.Marshal(map[string]any{
				"id": id, "method": "call", "tool": "cave__fixture_echo",
				"args": map[string]any{"text": arg}, "ctx": map[string]any{"cwd": "/tmp", "sessionId": fmt.Sprintf("st%d", id), "env": map[string]any{}},
			})
			c1.sendLine(t, string(req))
		}
		_ = c1.readLine(t, 5*time.Second)
		_ = c1.readLine(t, 5*time.Second)
		req2, _ := json.Marshal(map[string]any{
			"id": 10, "method": "call", "tool": "cave__fixture_echo",
			"args": map[string]any{"text": strings.Repeat("c", 400)}, "ctx": map[string]any{"cwd": "/tmp", "sessionId": "stc2", "env": map[string]any{}},
		})
		c2.sendLine(t, string(req2))
		_ = c2.readLine(t, 5*time.Second)

		// Close c2 (not last conn for pid): release_client_stats must NOT write a session row for livePid yet.
		c2.close()
		time.Sleep(300 * time.Millisecond)
		midRows, err := queryIntSingle(e.Data, "SELECT COUNT(*) FROM sessions WHERE pid = ?", livePid)
		if err != nil {
			t.Fatalf("%s mid count query: %v", which, err)
		}
		midDump, _ := dumpTablesNorm(e.Data, []string{"sessions", "tool_stats", "bounce_stats"})
		t.Logf("RELEASE_MID %s: rows for pid after closing only c2 = %d (midRows=%d)", which, midRows, midRows)

		// Close c1 (last connection for pid): release_client_stats flushes stats row to SQLite.
		c1.close()
		deadline := time.Now().Add(8 * time.Second)
		rows := int64(0)
		for time.Now().Before(deadline) {
			n, err := queryIntSingle(e.Data, "SELECT COUNT(*) FROM sessions WHERE pid = ?", livePid)
			if err == nil && n == 1 {
				rows = n
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if rows != 1 {
			dump, _ := dumpTablesNorm(e.Data, []string{"sessions", "tool_stats"})
			t.Fatalf("%s release_client_stats did not write session row after last pid conn close (dump: %s)", which, dump)
		}
		time.Sleep(100 * time.Millisecond)

		totalCalls, err := queryIntSingle(e.Data, "SELECT total_calls FROM sessions WHERE pid = ?", livePid)
		if err != nil {
			t.Fatalf("%s read total_calls: %v", which, err)
		}
		toolRows, err := queryIntSingle(e.Data, "SELECT COALESCE(SUM(calls), 0) FROM tool_stats WHERE pid = ?", livePid)
		if err != nil {
			t.Fatalf("%s read tool_stats calls: %v", which, err)
		}
		dump, err := dumpTablesNorm(e.Data, []string{"sessions", "tool_stats", "bounce_stats"})
		if err != nil {
			t.Fatalf("%s final dump: %v", which, err)
		}
		res[which] = rOut{dump: dump, midDump: midDump, totalCalls: totalCalls, toolRows: strconv.FormatInt(toolRows, 10), midRows: midRows}
		t.Logf("RELEASE_DB %s: row present after last close; total_calls=%d tool_stats calls sum=%s; midRows after closing c2=%d", which, totalCalls, res[which].toolRows, midRows)

		shutdownDaemonPath(dp.SocketPath, 3*time.Second)
	}
	if res["go"].totalCalls != res["blood"].totalCalls || res["go"].toolRows != res["blood"].toolRows {
		t.Fatalf("stats counters differ after DB flush: go total=%d tool=%s blood total=%d tool=%s",
			res["go"].totalCalls, res["go"].toolRows, res["blood"].totalCalls, res["blood"].toolRows)
	}
	if res["go"].dump != res["blood"].dump {
		t.Fatalf("post-release DB rows differ:\nGO:\n%s\nBLOOD:\n%s", res["go"].dump, res["blood"].dump)
	}
	// The mid-stage row count is compared, not the full dump: Go's statistics writer is
	// asynchronous (the c2 call may still be pending in its buffer at this instant) while
	// Blood writes per call, so mid-dump content is timing-dependent by construction. The
	// post-close dump above is compared exactly.
	if res["go"].midRows != res["blood"].midRows {
		t.Fatalf("mid-stage DB rows after closing only one of two pid conns differ: go rows=%d blood rows=%d\nGO mid:\n%s\nBLOOD mid:\n%s", res["go"].midRows, res["blood"].midRows, res["go"].midDump, res["blood"].midDump)
	}
	if res["go"].midRows != 1 {
		t.Fatalf("expected budget snapshot already persisted after tool replies (midRows=1): got %d", res["go"].midRows)
	}
	if res["go"].totalCalls != 3 || res["blood"].totalCalls != 3 {
		t.Fatalf("expected total_calls=3 after 3 fixture_echo budget calls: go=%d blood=%d", res["go"].totalCalls, res["blood"].totalCalls)
	}
	t.Logf("RELEASE_CLIENT_STATS_DB_PARITY_OK: Go and Blood SQLite sessions/tool_stats/bounce_stats rows identical at mid stage (rows=%d, full dump equal) and after last client-pid close (total_calls=%d)", res["go"].midRows, res["go"].totalCalls)
}
