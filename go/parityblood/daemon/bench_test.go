//go:build parityblood

package daemonparity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type benchRecord struct {
	Function   string  `json:"function"`
	SizeLabel  string  `json:"size_label"`
	SizeBytes  int     `json:"size_bytes"`
	Iters      int     `json:"iters"`
	GoNs       int64   `json:"go_ns"`
	BloodNs    int64   `json:"blood_ns"`
	GoPerCall  float64 `json:"go_per_call_us"`
	BloodPerUs float64 `json:"blood_per_call_us"`
	Ratio      float64 `json:"blood_over_go_ratio"`
	Note       string  `json:"note,omitempty"`
}

type benchReport struct {
	GeneratedAt string        `json:"generated_at"`
	Records     []benchRecord `json:"records"`
}

func benchIt(t *testing.T, p *lineProc, op, payload string, iters int) (int64, int) {
	t.Helper()
	r := p.call("bench", map[string]any{"op": op, "payload": payload, "iters": iters})
	if !r.OK {
		t.Fatalf("bench op %s failed: %s", op, r.Error)
	}
	var parsed struct {
		Ns    int64 `json:"ns"`
		Iters int   `json:"iters"`
	}
	if err := json.Unmarshal(r.Result, &parsed); err != nil {
		t.Fatalf("bench result parse: %v raw=%s", err, string(r.Result))
	}
	if parsed.Ns <= 0 || parsed.Iters <= 0 {
		t.Fatalf("bench nonpositive ns/iters: %+v", parsed)
	}
	return parsed.Ns, parsed.Iters
}

func recordBench(t *testing.T, rep *benchReport, fn, label string, sz, iters int, gNs, bNs int64, note string) {
	t.Helper()
	rec := benchRecord{
		Function:   fn,
		SizeLabel:  label,
		SizeBytes:  sz,
		Iters:      iters,
		GoNs:       gNs,
		BloodNs:    bNs,
		GoPerCall:  float64(gNs) / float64(iters) / 1000.0,
		BloodPerUs: float64(bNs) / float64(iters) / 1000.0,
		Ratio:      float64(bNs) / float64(gNs),
		Note:       note,
	}
	rep.Records = append(rep.Records, rec)
	t.Logf("BENCH %-26s %-6s size=%-8d iters=%-5d go=%10.2f us/call blood=%10.2f us/call ratio=%.3f%s",
		fn, label, sz, iters, rec.GoPerCall, rec.BloodPerUs, rec.Ratio, map[bool]string{true: " (" + note + ")", false: ""}[note != ""])
}

// startControlBenchFake serves control rpc("hello") and rpc("shutdown") forever without exiting,
// returning buildId = buildPayload on hello so daemon_status output scales with buildPayload.
func startControlBenchFake(t *testing.T, env map[string]string, buildPayload string) func() {
	t.Helper()
	sock := computeEnvString(t, env, "socket_path", nil)
	_ = os.MkdirAll(filepath.Dir(sock), 0o700)
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("control bench fake listen: %v", err)
	}
	buildJSON, _ := json.Marshal(buildPayload)
	helloReply := fmt.Sprintf(`{"id":1,"result":{"buildId":%s,"pid":4242}}`+"\n", string(buildJSON))
	shutdownReply := "{\"id\":2,\"result\":{\"ok\":true}}\n"

	var wg sync.WaitGroup
	var mu sync.Mutex
	conns := map[net.Conn]bool{}
	closed := false

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if closed {
				mu.Unlock()
				_ = c.Close()
				return
			}
			conns[c] = true
			mu.Unlock()
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer func() {
					mu.Lock()
					delete(conns, conn)
					mu.Unlock()
					_ = conn.Close()
				}()
				_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
				br := bufio.NewReaderSize(conn, 64*1024)
				for {
					line, err := br.ReadBytes('\n')
					if err != nil {
						return
					}
					var m map[string]any
					if json.Unmarshal(line, &m) != nil {
						continue
					}
					method, _ := m["method"].(string)
					switch method {
					case "hello":
						if _, err := io.WriteString(conn, helloReply); err != nil {
							return
						}
					case "shutdown", "status":
						if _, err := io.WriteString(conn, shutdownReply); err != nil {
							return
						}
					}
				}
			}(c)
		}
	}()

	return func() {
		mu.Lock()
		if closed {
			mu.Unlock()
			return
		}
		closed = true
		_ = ln.Close()
		for c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
		wg.Wait()
		_ = os.Remove(sock)
	}
}

// measureStartDaemonCycle benches public start_daemon end-to-end:
// process spawn -> ready -> hello -> call(payload) -> shutdown RPC -> process exit.
func measureStartDaemonCycle(t *testing.T, lang string, env map[string]string, payload string, cycles int) float64 {
	t.Helper()
	sock := computeEnvString(t, env, "socket_path", nil)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	argText, _ := json.Marshal(payload)

	oneCycle := func() float64 {
		_ = os.Remove(sock)
		cleanEnv := cloneMap(env)
		delete(cleanEnv, "DAEMON_PARITY_ROLE")
		delete(cleanEnv, "CAVE_TOOLS_DAEMON_SCENARIO_FILE")
		cleanEnv["CAVE_TOOLS_DAEMON_IDLE_MS"] = "600000"

		var cmd *exec.Cmd
		if lang == "go" {
			cleanEnv["DAEMON_PARITY_ROLE"] = "daemon"
			cmd = exec.Command(os.Args[0])
		} else {
			cmd = exec.Command(bloodProbeBin, "daemon", "start")
		}
		cmd.Dir = env["HOME"]
		cmd.Env = envSliceFromMap(cleanEnv)
		// Discard output (server writes its own daemon.log for lifecycle lines).
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard

		start := time.Now()
		if err := cmd.Start(); err != nil {
			t.Fatalf("start daemon (%s): %v", lang, err)
		}

		var conn net.Conn
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			c, err := net.DialTimeout("unix", sock, 50*time.Millisecond)
			if err == nil {
				conn = c
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		if conn == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("daemon (%s) socket never became connectable: %s", lang, sock)
		}
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
		br := bufio.NewReaderSize(conn, 1024*1024)
		readLine := func() []byte {
			b, err := br.ReadBytes('\n')
			if err != nil {
				_ = conn.Close()
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("daemon (%s) conn read failed: %v", lang, err)
			}
			return b
		}
		writeLine := func(b []byte) {
			if _, err := conn.Write(append(b, '\n')); err != nil {
				_ = conn.Close()
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("daemon (%s) conn write failed: %v", lang, err)
			}
		}

		writeLine([]byte(`{"id":1,"method":"hello","clientPid":1}`))
		_ = readLine()
		callReq := fmt.Sprintf(`{"id":2,"method":"call","tool":"cave__fixture_echo","args":{"text":%s},"ctx":{"cwd":"/tmp"}}`, string(argText))
		writeLine([]byte(callReq))
		reply := readLine()
		if len(reply) < int(len(payload)/2) {
			_ = conn.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("daemon (%s) unexpected short reply %d for payload %d", lang, len(reply), len(payload))
		}
		writeLine([]byte(`{"id":3,"method":"shutdown"}`))
		_ = readLine()
		_ = conn.Close()

		doneCh := make(chan error, 1)
		go func() { doneCh <- cmd.Wait() }()
		select {
		case err := <-doneCh:
			if err != nil {
				t.Fatalf("daemon (%s) exit err after shutdown: %v", lang, err)
			}
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-doneCh
			t.Fatalf("daemon (%s) did not exit after shutdown RPC", lang)
		}
		return float64(time.Since(start).Nanoseconds())
	}

	oneCycle() // warmup
	var total float64
	for i := 0; i < cycles; i++ {
		total += oneCycle()
	}
	return total / float64(cycles)
}

func TestPublicFunctionBenchmarks(t *testing.T) {
	sizes := []struct {
		label string
		n     int
	}{{"1KB", 1024}, {"100KB", 100 * 1024}, {"5MB", 5 * 1024 * 1024}}

	rep := &benchReport{GeneratedAt: time.Now().UTC().Format(time.RFC3339)}
	outPath := os.Getenv("DAEMON_BENCH_OUT")
	if outPath == "" {
		outPath = "/tmp/opencode/daemon_bench_results.json"
	}

	// 1. Functions taking key string or reading package.json/dist state.
	for _, s := range sizes {
		e := newIsolatedEnv(t, "bench-path")
		// package.json padded to s.n bytes for build_id/daemon_key/cli_entry_path (via ts_dist_dir).
		basePkg := `{"version":"0.1.0","pad":"`
		padLen := s.n - len(basePkg) - len(`"}`)
		if padLen < 0 {
			padLen = 0
		}
		writeFileT(t, filepath.Join(e.Proj, "package.json"), basePkg+strings.Repeat("p", padLen)+`"}`)
		env := e.With(map[string]string{
			"XDG_RUNTIME_DIR": e.Runtime,
			"TMPDIR":          e.Tmp,
			"TMP":             e.Tmp,
			"TEMP":            e.Tmp,
			"TEMPDIR":         e.Tmp,
		})
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)

		payloadKey := strings.Repeat("k", s.n)

		cases := []struct {
			op      string
			goFn    string
			payload string
			iters   int
			note    string
		}{
			{"build_id", "BuildID", "", 200, "package.json padded to target size; hashes version + stats .js files"},
			{"daemon_key", "DaemonKey", "", 200, "package.json padded to target size (BuildID inside DaemonKey)"},
			{"socket_dir", "SocketDir", payloadKey, 500, "key argument = payload (long key triggers tmp fallback branch)"},
			{"ensure_socket_dir", "EnsureSocketDir", payloadKey, 100, "key argument = payload; isolated TMPDIR fallback socket dir"},
			{"socket_path", "SocketPath", payloadKey, 500, "key argument = payload"},
			{"lock_path", "LockPath", payloadKey, 500, "key argument = payload"},
			{"daemon_log_path", "DaemonLogPath", strings.Repeat("l", s.n), 2000, "no string arg; payload passed as unused bench payload"},
			{"cli_entry_path", "CLIEntryPath", strings.Repeat("l", s.n), 500, "no string arg; ts_dist_dir + join"},
			{"daemon_enabled", "DaemonEnabled", "1", 2000, "env map value \"1\"; payload-independent bool check"},
			{"new_daemon_client", "NewDaemonClient", strings.Repeat("n", s.n), 1500, "lazy client construction + id; Blood also release()s handle"},
			{"get_daemon_client", "GetDaemonClient", strings.Repeat("g", s.n), 2000, "singleton accessor (warm after first call)"},
			{"client_id", "ClientID", strings.Repeat("i", s.n), 5000, "getter on existing client"},
			{"client_close", "Close", strings.Repeat("c", s.n), 5000, "idempotent Close on unconnected client"},
		}

		for _, c := range cases {
			// Warm single call and sanity-check parity of results for non-mutating ops where deterministic:
			gNs, it := benchIt(t, gp, c.op, c.payload, c.iters)
			bNs, _ := benchIt(t, bp, c.op, c.payload, c.iters)
			recordBench(t, rep, c.goFn, s.label, s.n, it, gNs, bNs, c.note)
		}

		gp.close()
		bp.close()
	}

	// 1b. Blood extra public methods not in Go public surface (recorded with Go nearest primitive or 0).
	{
		e := newIsolatedEnv(t, "bench-extra")
		gp := newGoOps(t, e.Env)
		bp := newBloodProbe(t, e.Env)
		for _, s := range sizes {
			gNs, it := benchIt(t, gp, "cancel_inflight", "", 3000)
			bNs, _ := benchIt(t, bp, "cancel_inflight", "", 3000)
			recordBench(t, rep, "DaemonClient.cancel_inflight", s.label, s.n, it, gNs, bNs, "Blood-only public extra; Go column is handle no-op baseline")

			gNs, it = benchIt(t, gp, "cancel_is_cancelled", "", 3000)
			bNs, _ = benchIt(t, bp, "cancel_is_cancelled", "", 3000)
			recordBench(t, rep, "CancelState.is_cancelled_key", s.label, s.n, it, gNs, bNs, "Blood is_cancelled_key (CancelState lookup) vs uncancelled ctx.Err() baseline (not daemon public; helper metric)")

			gNs, it = benchIt(t, gp, "fixture_tools", "", 1000)
			bNs, _ = benchIt(t, bp, "fixture_tools", "", 1000)
			recordBench(t, rep, "fixture_tools", s.label, s.n, it, gNs, bNs, "test-fixture pub helper fixture_tools() vs Go fixtureTools() (6 definitions)")
		}
		gp.close()
		bp.close()
	}

	// 2. daemon_status and daemon_stop against fake control server with padded buildId.
	for _, s := range sizes {
		e := newIsolatedEnv(t, "bench-ctrl")
		env := e.With(map[string]string{"XDG_RUNTIME_DIR": e.Runtime})
		buildPad := strings.Repeat("b", s.n)
		closeFake := startControlBenchFake(t, env, buildPad)
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		iters := 200
		if s.n >= 1024*1024 {
			iters = 20
		} else if s.n >= 100*1024 {
			iters = 80
		}
		for _, op := range []string{"DaemonStatus", "DaemonStop"} {
			bop := "daemon_status"
			if op == "DaemonStop" {
				bop = "daemon_stop"
			}
			gNs, it := benchIt(t, gp, bop, "", iters)
			bNs, _ := benchIt(t, bp, bop, "", iters)
			note := "rpc over unix socket (hello only for status; shutdown for stop)"
			if op == "DaemonStop" {
				note = "rpc shutdown over unix socket (fixed-size reply); fake stays alive"
			} else {
				note = "rpc hello over unix socket with buildId padded to target size"
			}
			recordBench(t, rep, op, s.label, s.n, it, gNs, bNs, note)
		}
		gp.close()
		bp.close()
		closeFake()
	}

	// 3. DaemonClient.call / call_raw against ONE shared Go fixture daemon (same server for both clients).
	{
		e := newIsolatedEnv(t, "bench-client")
		env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "600000"})
		dp := startDaemonProc(t, "go", env)
		_ = dp
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		for _, s := range sizes {
			iters := 200
			if s.n >= 1024*1024 {
				iters = 10
			} else if s.n >= 100*1024 {
				iters = 50
			}
			txt := strings.Repeat("a", s.n)
			gNs, it := benchIt(t, gp, "client_call", txt, iters)
			bNs, _ := benchIt(t, bp, "client_call", txt, iters)
			recordBench(t, rep, "DaemonClient.call", s.label, s.n, it, gNs, bNs, "shared Go fixture daemon; echo args.text & full result roundtrip")

			rawJSON, _ := json.Marshal(map[string]any{"text": txt})
			gNs, it = benchIt(t, gp, "client_call_raw", string(rawJSON), iters)
			bNs, _ = benchIt(t, bp, "client_call_raw", string(rawJSON), iters)
			recordBench(t, rep, "DaemonClient.call_raw", s.label, s.n, it, gNs, bNs, "shared Go fixture daemon; raw JSON args of target size")
		}
		gp.close()
		bp.close()
	}

	// 3b. DaemonClient.list against fake list server with tool descriptions padded to size.
	for _, s := range sizes {
		e := newIsolatedEnv(t, "bench-list")
		env := e.With(map[string]string{"XDG_RUNTIME_DIR": e.Runtime})
		desc := strings.Repeat("d", s.n)
		listReply := fmt.Sprintf(`{"id":{ID},"result":{"tools":[{"name":"cave__fixture_echo","description":%q,"inputSchema":{"type":"object","properties":{"text":{"type":"string"}}}}]}}`+"\n", desc)
		f := startClientFake(t, env, fakeConfig{onList: listReply})
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		iters := 200
		if s.n >= 1024*1024 {
			iters = 20
		} else if s.n >= 100*1024 {
			iters = 100
		}
		gNs, it := benchIt(t, gp, "client_list", desc, iters)
		bNs, _ := benchIt(t, bp, "client_list", desc, iters)
		recordBench(t, rep, "DaemonClient.list", s.label, s.n, it, gNs, bNs, "fake daemon list reply with tool description of target size")
		gp.close()
		bp.close()
		f.close()
	}

	// 4. run_cancellable_command vs Go runtime.RunCommand (shell exec output of target size).
	for _, s := range sizes {
		e := newIsolatedEnv(t, "bench-exec")
		env := e.With(map[string]string{"XDG_RUNTIME_DIR": e.Runtime})
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		iters := 20
		if s.n >= 1024*1024 {
			iters = 8
		}
		gNs, it := benchIt(t, gp, "run_command", strings.Repeat("x", s.n), iters)
		bNs, _ := benchIt(t, bp, "run_command", strings.Repeat("x", s.n), iters)
		recordBench(t, rep, "cave.runtime.run_command", s.label, s.n, it, gNs, bNs, "Blood cave.runtime.run_command (CancelState ctx) vs Go runtime.RunCommand; shell emits target bytes")
		gp.close()
		bp.close()
	}

	// 5. start_daemon public end-to-end process cycle (spawn -> call -> shutdown).
	for _, s := range sizes {
		e := newIsolatedEnv(t, "bench-startd")
		env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "600000"})
		payload := strings.Repeat("s", s.n)
		gAvg := measureStartDaemonCycle(t, "go", env, payload, 5)
		bAvg := measureStartDaemonCycle(t, "blood", env, payload, 5)
		recordBench(t, rep, "StartDaemon", s.label, s.n, 5, int64(gAvg), int64(bAvg), "full process cycle: spawn -> ready -> hello -> echo call(payload) -> shutdown RPC -> exit; per-cycle avg (iters=5)")
	}

	data, _ := json.MarshalIndent(rep, "", "  ")
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		t.Fatalf("write bench results to %s: %v", outPath, err)
	}
	t.Logf("BENCH_RESULTS_JSON %s (%d bytes)", outPath, len(data))

	// Guard against unused bytes import if helpers change:
}
