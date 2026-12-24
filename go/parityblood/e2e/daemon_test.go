//go:build parityblood

// Cross-implementation daemon integration: Go CLI/MCP clients driving the
// Blood daemon and Blood CLI/MCP clients driving the Go daemon, plus daemon
// control commands and session/cache isolation.
package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// daemonHarness owns one hermetic data/runtime/config tree.
type daemonHarness struct {
	root        string
	data        string
	run         string
	home        string
	claude      string
	work        string
	goBinary    string
	bloodBinary string
}

func newDaemonHarness(t *testing.T) *daemonHarness {
	t.Helper()
	base := t.TempDir()
	h := &daemonHarness{
		root:        repoRootDir,
		data:        filepath.Join(base, "data"),
		run:         shortRuntimeDir(t),
		home:        filepath.Join(base, "home"),
		claude:      filepath.Join(base, "claude"),
		work:        filepath.Join(base, "work"),
		goBinary:    goBin,
		bloodBinary: bloodBin,
	}
	for _, dir := range []string{h.data, h.home, h.claude, h.work} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	return h
}

func shortRuntimeDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "e2e-run-")
	if err != nil {
		t.Fatalf("short runtime dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func (h *daemonHarness) baseEnv() map[string]string {
	return map[string]string{
		"CAVE_TOOLS_DATA_DIR":          h.data,
		"CLAUDE_CONFIG_DIR":            h.claude,
		"XDG_RUNTIME_DIR":              h.run,
		"HOME":                         h.home,
		"CAVE_TOOLS_DAEMON":            "0",
		"CAVE_TOOLS_DAEMON_IDLE_MS":    "60000",
		"CAVE_TOOLS_DAEMON_BUILD_FILE": fakeBuildFile,
		"CAVE_TOOLS_STATUS_RTK":        "0",
	}
}

func (h *daemonHarness) clientEnv(extra map[string]string) map[string]string {
	env := h.baseEnv()
	env["CAVE_TOOLS_DAEMON"] = "1"
	for key, value := range extra {
		env[key] = value
	}
	return env
}

type daemonProcess struct {
	cmd    *exec.Cmd
	done   chan error
	out    *bytes.Buffer
	exited bool
}

func (h *daemonHarness) startDaemon(t *testing.T, binary string) *daemonProcess {
	t.Helper()
	process := &daemonProcess{out: &bytes.Buffer{}}
	process.cmd = exec.Command(binary, "daemon", "start")
	process.cmd.Dir = h.root
	process.cmd.Env = flattenEnv(cleanEnv(h.baseEnv()))
	process.cmd.Stdout = process.out
	process.cmd.Stderr = process.out
	if err := process.cmd.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	process.done = make(chan error, 1)
	go func() { process.done <- process.cmd.Wait() }()
	t.Cleanup(func() { h.stop(t, process) })
	h.waitReady(t, process)
	return process
}

func (h *daemonHarness) startGoDaemon(t *testing.T) *daemonProcess {
	return h.startDaemon(t, h.goBinary)
}

func (h *daemonHarness) startBloodDaemon(t *testing.T) *daemonProcess {
	return h.startDaemon(t, h.bloodBinary)
}

func (h *daemonHarness) waitReady(t *testing.T, process *daemonProcess) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		result := runCommandOutcome(t, h.goBinary, nil, h.work, h.baseEnv(), "", "daemon", "status")
		if result.code == 0 {
			return
		}
		select {
		case err := <-process.done:
			process.exited = true
			t.Fatalf("daemon exited before ready: %v\n%s", err, process.out.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon never became ready: status=%q stderr=%q\n%s", result.stdout, result.stderr, process.out.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (h *daemonHarness) stop(t *testing.T, process *daemonProcess) {
	t.Helper()
	if process == nil || process.done == nil || process.exited {
		return
	}
	select {
	case <-process.done:
		process.exited = true
		return
	default:
	}
	_ = runCommandOutcome(t, h.goBinary, nil, h.work, h.baseEnv(), "", "daemon", "stop")
	select {
	case <-process.done:
		process.exited = true
	case <-time.After(10 * time.Second):
		_ = process.cmd.Process.Kill()
		<-process.done
		process.exited = true
	}
}

func (h *daemonHarness) stopDaemonAndWait(t *testing.T, process *daemonProcess) {
	t.Helper()
	if process == nil || process.exited {
		return
	}
	_ = runCommandOutcome(t, h.goBinary, nil, h.work, h.baseEnv(), "", "daemon", "stop")
	select {
	case <-process.done:
		process.exited = true
	case <-time.After(10 * time.Second):
		_ = process.cmd.Process.Kill()
		<-process.done
		process.exited = true
	}
}

func (h *daemonHarness) runGo(t *testing.T, cwd string, env map[string]string, args ...string) outcome {
	t.Helper()
	return runCommandOutcome(t, h.goBinary, nil, cwd, h.clientEnv(env), "", args...)
}

func (h *daemonHarness) runBlood(t *testing.T, cwd string, env map[string]string, args ...string) outcome {
	t.Helper()
	return runCommandOutcome(t, h.bloodBinary, nil, cwd, h.clientEnv(env), "", args...)
}

func (h *daemonHarness) writeWorkFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(h.work, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func (h *daemonHarness) waitSessionRows(t *testing.T, want int) []sessionRowsDB {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(h.data, "cave-tools.db")); err == nil {
			state := readSessionsDB(t, h.data)
			if len(state) >= want || time.Now().After(deadline) {
				return state
			}
		}
		if time.Now().After(deadline) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func assertDistinctClientRows(t *testing.T, state []sessionRowsDB, wantRows int) {
	t.Helper()
	if len(state) < wantRows {
		t.Fatalf("got %d session rows, want at least %d: %+v", len(state), wantRows, state)
	}
	seen := map[int64]bool{}
	var bashCalls int64
	var hits, misses int64
	for _, row := range state {
		if seen[row.Pid] {
			t.Fatalf("duplicate stats row for pid %d: %+v", row.Pid, state)
		}
		seen[row.Pid] = true
		bashCalls += row.ByTool["bash"].Calls
		hits += row.CacheHits
		misses += row.CacheMisses
	}
	if bashCalls != 1 {
		t.Fatalf("accounted %d bash calls, want 1: %+v", bashCalls, state)
	}
	if misses < 2 || hits < 1 {
		t.Fatalf("explicit-session cache stats = %d hits / %d misses, want >=1/>=2: %+v", hits, misses, state)
	}
}

// TestDaemonGoClientFullLifecycle runs the complete parity lifecycle against
// the Blood daemon, including stop and restart cache reset.
func TestDaemonGoClientFullLifecycle(t *testing.T) {
	runCase(t, "daemon/go-client-blood-daemon-lifecycle", func(t *testing.T) {
		h := newDaemonHarness(t)
		daemon := h.startBloodDaemon(t)
		h.writeWorkFile(t, "note.txt", "session content\n")

		bash := h.runGo(t, h.work, map[string]string{"CT_MARK": "go-env"}, "bash", `printf '%s|%s' "$PWD" "$CT_MARK"`)
		if bash.code != 0 || bash.stdout != h.work+"|go-env\n" || bash.stderr != "" {
			t.Fatalf("daemon bash cwd/env = code %d stdout %q stderr %q", bash.code, bash.stdout, bash.stderr)
		}
		first := h.runGo(t, h.work, nil, "read", "note.txt", "--session", "shared")
		if first.code != 0 || !strings.HasPrefix(first.stdout, "session content") {
			t.Fatalf("first explicit-session read = code %d stdout %q stderr %q", first.code, first.stdout, first.stderr)
		}
		second := h.runGo(t, h.work, nil, "read", "note.txt", "--session", "shared")
		if second.code != 0 || !strings.Contains(second.stdout, "<file unchanged since read #1 (session cli:shared)") {
			t.Fatalf("second explicit-session read = code %d stdout %q stderr %q", second.code, second.stdout, second.stderr)
		}
		other := h.runGo(t, h.work, nil, "read", "note.txt", "--session", "other")
		if other.code != 0 || !strings.HasPrefix(other.stdout, "session content") {
			t.Fatalf("other explicit-session read = code %d stdout %q stderr %q", other.code, other.stdout, other.stderr)
		}
		configured := h.runGo(t, h.work, nil, "configure", "--action", "set_budget", "--tool_name", "read", "--max_lines", "17", "--max_chars", "123")
		if configured.code != 0 {
			t.Fatalf("daemon configure = code %d stdout %q stderr %q", configured.code, configured.stdout, configured.stderr)
		}
		state := h.waitSessionRows(t, 5)
		assertDistinctClientRows(t, state, 5)

		h.stopDaemonAndWait(t, daemon)
		status := runCommandOutcome(t, h.goBinary, nil, h.work, cleanEnv(h.baseEnv()), "", "status", "--verbose")
		if status.code != 0 {
			t.Fatalf("status after daemon stop = code %d stdout %q stderr %q", status.code, status.stdout, status.stderr)
		}
		if !strings.Contains(status.stdout, "calls") {
			t.Fatalf("status lost persisted calls: %q", status.stdout)
		}
		persisted := readSessionsDB(t, h.data)
		if !hasBudget(persisted, "read", 17, 123) {
			t.Fatalf("daemon-configured read budget was not persisted: %+v", persisted)
		}
		h.startBloodDaemon(t)
		fresh := h.runGo(t, h.work, nil, "read", "note.txt", "--session", "shared")
		if fresh.code != 0 || !strings.HasPrefix(fresh.stdout, "session content") {
			t.Fatalf("post-restart read = code %d stdout %q stderr %q", fresh.code, fresh.stdout, fresh.stderr)
		}
	})
}

// TestDaemonCLIClientRoundTrip checks daemon-served media, exit metadata and
// soft errors against direct execution for both client implementations.
func TestDaemonCLIClientRoundTrip(t *testing.T) {
	for _, testCase := range []struct {
		name   string
		daemon string
		client string
	}{
		{name: "go-client-blood-daemon", daemon: "blood", client: "go"},
		{name: "blood-client-go-daemon", daemon: "go", client: "blood"},
	} {
		testCase := testCase
		runCase(t, groupPrefix("daemon", "cli-roundtrip."+testCase.name), func(t *testing.T) {
			h := newDaemonHarness(t)
			if testCase.daemon == "go" {
				h.startGoDaemon(t)
			} else {
				h.startBloodDaemon(t)
			}
			png := []byte{0x89, 'P', 'N', 'G', 13, 10, 26, 10, 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
			if err := os.WriteFile(filepath.Join(h.work, "image.png"), png, 0o600); err != nil {
				t.Fatal(err)
			}
			daemonRun := func(extra map[string]string, args ...string) outcome {
				if testCase.client == "go" {
					return h.runGo(t, h.work, extra, args...)
				}
				return h.runBlood(t, h.work, extra, args...)
			}
			directRun := func(extra map[string]string, args ...string) outcome {
				env := h.baseEnv()
				for key, value := range extra {
					env[key] = value
				}
				if testCase.client == "go" {
					return runCommandOutcome(t, goBin, nil, h.work, env, "", args...)
				}
				return runCommandOutcome(t, bloodBin, nil, h.work, env, "", args...)
			}
			bashDaemon := daemonRun(nil, "bash", "echo daemon-ok")
			if bashDaemon.code != 0 || bashDaemon.stdout != "daemon-ok\n" {
				t.Fatalf("daemon bash = %#v", bashDaemon)
			}
			image := daemonRun(nil, "read", "image.png")
			directImage := directRun(nil, "read", "image.png")
			if image != directImage || image.code != 0 || !strings.Contains(image.stdout, "[image image/png 16 B]") {
				t.Fatalf("daemon image = %#v, direct = %#v", image, directImage)
			}
			failure := daemonRun(nil, "bash", "printf cli-out; printf cli-err >&2; exit 3")
			directFailure := directRun(nil, "bash", "printf cli-out; printf cli-err >&2; exit 3")
			if failure != directFailure || failure.code != 3 {
				t.Fatalf("daemon bash exit metadata = %#v, direct = %#v", failure, directFailure)
			}
			missingPath := filepath.Join(h.work, "missing.txt")
			missing := daemonRun(nil, "read", missingPath)
			directMissing := directRun(nil, "read", missingPath)
			if missing != directMissing || missing.code != 1 || !strings.Contains(missing.stderr, "missing.txt") {
				t.Fatalf("daemon soft error = %#v, direct = %#v", missing, directMissing)
			}
		})
	}
}

// TestDaemonBloodClientToGoDaemon mirrors the previous test with Blood CLI
// processes driving the Go daemon.
func TestDaemonBloodClientToGoDaemon(t *testing.T) {
	runCase(t, "daemon/blood-client-go-daemon", func(t *testing.T) {
		h := newDaemonHarness(t)
		daemon := h.startGoDaemon(t)
		h.writeWorkFile(t, "note.txt", "session content\n")

		bash := h.runBlood(t, h.work, map[string]string{"CT_MARK": "blood-env"}, "bash", `printf '%s|%s' "$PWD" "$CT_MARK"`)
		if bash.code != 0 || bash.stdout != h.work+"|blood-env\n" || bash.stderr != "" {
			t.Fatalf("Blood daemon client bash = code %d stdout %q stderr %q", bash.code, bash.stdout, bash.stderr)
		}
		first := h.runBlood(t, h.work, nil, "read", "note.txt", "--session", "shared")
		if first.code != 0 || !strings.HasPrefix(first.stdout, "session content") {
			t.Fatalf("Blood first explicit-session read = code %d stdout %q stderr %q", first.code, first.stdout, first.stderr)
		}
		second := h.runBlood(t, h.work, nil, "read", "note.txt", "--session", "shared")
		if second.code != 0 || !strings.Contains(second.stdout, "<file unchanged since read #1 (session cli:shared)") {
			t.Fatalf("Blood second explicit-session read = code %d stdout %q stderr %q", second.code, second.stdout, second.stderr)
		}
		other := h.runBlood(t, h.work, nil, "read", "note.txt", "--session", "other")
		if other.code != 0 || !strings.HasPrefix(other.stdout, "session content") {
			t.Fatalf("Blood other explicit-session read = code %d stdout %q stderr %q", other.code, other.stdout, other.stderr)
		}
		configured := h.runBlood(t, h.work, nil, "configure", "--action", "set_budget", "--tool_name", "bash", "--max_lines", "19", "--max_chars", "321")
		if configured.code != 0 {
			t.Fatalf("Blood daemon configure = code %d stdout %q stderr %q", configured.code, configured.stdout, configured.stderr)
		}
		state := h.waitSessionRows(t, 5)
		assertDistinctClientRows(t, state, 5)

		h.stopDaemonAndWait(t, daemon)
		status := runCommandOutcome(t, h.goBinary, nil, h.work, cleanEnv(h.baseEnv()), "", "status", "--verbose")
		if status.code != 0 {
			t.Fatalf("status after daemon stop = code %d stdout %q stderr %q", status.code, status.stdout, status.stderr)
		}
		persisted := readSessionsDB(t, h.data)
		if !hasBudget(persisted, "bash", 19, 321) {
			t.Fatalf("daemon-configured bash budget was not persisted: %+v", persisted)
		}
		h.startGoDaemon(t)
		fresh := h.runBlood(t, h.work, nil, "read", "note.txt", "--session", "shared")
		if fresh.code != 0 || !strings.HasPrefix(fresh.stdout, "session content") {
			t.Fatalf("post-restart Blood read = code %d stdout %q stderr %q", fresh.code, fresh.stdout, fresh.stderr)
		}
	})
}

// TestDaemonReadSessionIsolation exercises each daemon/client pair that uses
// Blood on at least one side (so an empty Blood binary can never pass).
func TestDaemonReadSessionIsolation(t *testing.T) {
	cases := []struct {
		name   string
		daemon string
		client string
	}{
		{name: "blood-daemon-go-client", daemon: "blood", client: "go"},
		{name: "blood-daemon-blood-client", daemon: "blood", client: "blood"},
		{name: "go-daemon-blood-client", daemon: "go", client: "blood"},
	}
	for _, testCase := range cases {
		testCase := testCase
		runCase(t, groupPrefix("daemon", "read-session-isolation."+testCase.name), func(t *testing.T) {
			h := newDaemonHarness(t)
			if testCase.daemon == "go" {
				h.startGoDaemon(t)
			} else {
				h.startBloodDaemon(t)
			}
			h.writeWorkFile(t, "note.txt", "session content\n")
			run := func(args ...string) outcome {
				if testCase.client == "go" {
					return h.runGo(t, h.work, nil, args...)
				}
				return h.runBlood(t, h.work, nil, args...)
			}
			firstA := run("read", "note.txt", "--session", "A")
			if !strings.HasPrefix(firstA.stdout, "session content") {
				t.Fatalf("first session A = %#v", firstA)
			}
			firstB := run("read", "note.txt", "--session", "B")
			if !strings.HasPrefix(firstB.stdout, "session content") {
				t.Fatalf("fresh session B was not a full read: %#v", firstB)
			}
			secondA := run("read", "note.txt", "--session", "A")
			if !strings.Contains(secondA.stdout, "<file unchanged since read #1 (session cli:A)") {
				t.Fatalf("second session A = %#v", secondA)
			}
		})
	}
}

// TestDaemonSeparateSocketsSameDataKeepCachesIndependent proves read dedup is
// per-daemon in-memory state, not a shared data-dir cache.
func TestDaemonSeparateSocketsSameDataKeepCachesIndependent(t *testing.T) {
	runCase(t, "daemon/separate-sockets-independent-cache", func(t *testing.T) {
		h := newDaemonHarness(t)
		h.startBloodDaemon(t)
		second := *h
		second.run = shortRuntimeDir(t)
		second.startGoDaemon(t)
		h.writeWorkFile(t, "note.txt", "session content\n")

		bloodFirst := h.runBlood(t, h.work, nil, "read", "note.txt", "--session", "A")
		if !strings.HasPrefix(bloodFirst.stdout, "session content") {
			t.Fatalf("Blood daemon first read = %#v", bloodFirst)
		}
		goFirst := second.runGo(t, h.work, nil, "read", "note.txt", "--session", "A")
		if !strings.HasPrefix(goFirst.stdout, "session content") {
			t.Fatalf("Go daemon reused Blood daemon cache: %#v", goFirst)
		}
		bloodSecond := h.runBlood(t, h.work, nil, "read", "note.txt", "--session", "A")
		if !strings.Contains(bloodSecond.stdout, "(session cli:A)") {
			t.Fatalf("Blood daemon second read = %#v", bloodSecond)
		}
		goSecond := second.runGo(t, h.work, nil, "read", "note.txt", "--session", "A")
		if !strings.Contains(goSecond.stdout, "(session cli:A)") {
			t.Fatalf("Go daemon second read = %#v", goSecond)
		}
	})
}

// TestDaemonSharedSocketSessionNamespace covers a shared Blood daemon with
// Go and Blood clients: explicit sessions stay isolated, same explicit session
// is shared via cli:<id>.
func TestDaemonSharedSocketSessionNamespace(t *testing.T) {
	runCase(t, "daemon/shared-socket-session-namespace", func(t *testing.T) {
		h := newDaemonHarness(t)
		h.startBloodDaemon(t)
		h.writeWorkFile(t, "note.txt", "session content\n")

		goA := h.runGo(t, h.work, nil, "read", "note.txt", "--session", "A")
		if !strings.HasPrefix(goA.stdout, "session content") {
			t.Fatalf("Go session A first read = %#v", goA)
		}
		bloodB := h.runBlood(t, h.work, nil, "read", "note.txt", "--session", "B")
		if !strings.HasPrefix(bloodB.stdout, "session content") {
			t.Fatalf("Blood fresh session B got a stub from session A: %#v", bloodB)
		}
		bloodA := h.runBlood(t, h.work, nil, "read", "note.txt", "--session", "A")
		if !strings.Contains(bloodA.stdout, "(session cli:A)") {
			t.Fatalf("Blood session A did not share the Go session: %#v", bloodA)
		}
		goB := h.runGo(t, h.work, nil, "read", "note.txt", "--session", "B")
		if !strings.Contains(goB.stdout, "(session cli:B)") {
			t.Fatalf("Go session B did not share the Blood session: %#v", goB)
		}
		goC := h.runGo(t, h.work, nil, "read", "note.txt", "--session", "C")
		if !strings.HasPrefix(goC.stdout, "session content") {
			t.Fatalf("Go fresh session C = %#v", goC)
		}
		bloodC := h.runBlood(t, h.work, nil, "read", "note.txt", "--session", "C")
		if !strings.Contains(bloodC.stdout, "(session cli:C)") {
			t.Fatalf("Blood session C did not share the Go session: %#v", bloodC)
		}
	})
}

// TestMCPDaemonCross runs a Go MCP server against the Blood daemon and a
// Blood MCP server against the Go daemon, exercising list/call/session hops.
func TestMCPDaemonCross(t *testing.T) {
	runCase(t, "daemon/go-mcp-blood-daemon", func(t *testing.T) {
		h := newDaemonHarness(t)
		h.startBloodDaemon(t)
		h.writeWorkFile(t, "note.txt", "cross mcp content\n")
		process := startMCP(t, h.goBinary, nil, h.work, h.clientEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"}))
		exerciseDaemonMCP(t, h, process, "cross")
	})
	runCase(t, "daemon/blood-mcp-go-daemon", func(t *testing.T) {
		h := newDaemonHarness(t)
		h.startGoDaemon(t)
		h.writeWorkFile(t, "note.txt", "cross mcp content\n")
		process := startMCP(t, h.bloodBinary, nil, h.work, h.clientEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"}))
		exerciseDaemonMCP(t, h, process, "cross")
	})
}

func exerciseDaemonMCP(t *testing.T, h *daemonHarness, process *mcpProcess, session string) {
	t.Helper()
	initLine := process.exchangeRaw(t, initializeFrame())
	initMsg := decodeMCPLine(t, initLine)
	if initMsg["result"] == nil {
		t.Fatalf("initialize through daemon failed: %s", initLine)
	}
	process.write(t, initializedNotification())

	listLine := process.exchangeRaw(t, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{}})
	listMsg := decodeMCPLine(t, listLine)
	result, _ := listMsg["result"].(map[string]any)
	tools, _ := result["tools"].([]any)
	if len(tools) != 17 {
		t.Fatalf("daemon tools/list returned %d tools: %s", len(tools), listLine)
	}

	bashLine := process.exchangeRaw(t, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{
		"name": "cave__bash", "arguments": map[string]any{"command": "printf daemon-mcp-ok"},
	}})
	if got := mcpResultText(t, bashLine); got != "daemon-mcp-ok" {
		t.Fatalf("daemon MCP bash = %q (%s)", got, bashLine)
	}
	read := func(id int) string {
		line := process.exchangeRaw(t, map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{
			"name":      "cave__read",
			"arguments": map[string]any{"file_path": "note.txt"},
			"_meta":     map[string]any{"sessionID": session},
		}})
		if decodeMCPLine(t, line)["error"] != nil {
			t.Fatalf("daemon MCP read error: %s", line)
		}
		return mcpResultText(t, line)
	}
	if got := read(4); !strings.HasPrefix(got, "cross mcp content") {
		t.Fatalf("daemon MCP read = %q", got)
	}
	if got := read(5); !strings.Contains(got, "<file unchanged since read #1") {
		t.Fatalf("daemon MCP session did not dedup: %q", got)
	}
	// Stop the daemon first so the MCP client sees EOF on its idle socket,
	// then close stdin and verify the process exits cleanly.
	_ = runCommandOutcome(t, h.goBinary, nil, h.work, h.baseEnv(), "", "daemon", "stop")
	deadline := time.Now().Add(10 * time.Second)
	for {
		status := runCommandOutcome(t, h.goBinary, nil, h.work, h.baseEnv(), "", "daemon", "status")
		if status.code != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon did not stop")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := process.stop(t, 5*time.Second); err != nil {
		t.Fatalf("MCP server exited with %v", err)
	}
	if got := process.stderr.String(); got != mcpBootLine+"\n" {
		t.Fatalf("MCP stderr = %q", got)
	}
}

// TestDaemonControlOutputs compares Go and Blood `daemon status` and
// `daemon stop` output against one running Go daemon.
func TestDaemonControlOutputs(t *testing.T) {
	runCase(t, "daemon/control-status-stop-outputs", func(t *testing.T) {
		h := newDaemonHarness(t)
		daemon := h.startGoDaemon(t)
		goStatus := runCommandOutcome(t, h.goBinary, nil, h.work, h.baseEnv(), "", "daemon", "status")
		bloodStatus := runCommandOutcome(t, h.bloodBinary, nil, h.work, h.baseEnv(), "", "daemon", "status")
		if bloodStatus != goStatus {
			t.Fatalf("daemon status differs\n go: %#v\n blood: %#v", goStatus, bloodStatus)
		}
		if goStatus.code != 0 || !strings.Contains(goStatus.stdout, "running pid ") {
			t.Fatalf("daemon status = %#v", goStatus)
		}
		bloodStop := runCommandOutcome(t, h.bloodBinary, nil, h.work, h.baseEnv(), "", "daemon", "stop")
		if bloodStop.code != 0 || bloodStop.stdout != "stopped\n" || bloodStop.stderr != "" {
			t.Fatalf("Blood daemon stop = %#v", bloodStop)
		}
		goAfter := runCommandOutcome(t, h.goBinary, nil, h.work, h.baseEnv(), "", "daemon", "status")
		if goAfter.code != 1 || !strings.Contains(goAfter.stdout, "not running (socket ") {
			t.Fatalf("daemon status after stop = %#v", goAfter)
		}
		select {
		case <-daemon.done:
			daemon.exited = true
		case <-time.After(10 * time.Second):
			t.Fatal("Go daemon did not exit after Blood stop")
		}
	})
}

// TestDaemonResultSidecarHelper exercises the durable result sidecar on a
// Go-started job adopted by the Blood CLI through the shared DB helper.
func TestDaemonResultSidecarHelper(t *testing.T) {
	// This case exercises the durable result sidecar on a Blood-started job
	// through the shared DB helper (covered again in state interop).
	runCase(t, "daemon/result-sidecar-decode", func(t *testing.T) {
		h := newDaemonHarness(t)
		h.writeWorkFile(t, "note.txt", "sidecar content\n")
		started := runCommandOutcome(t, goBin, nil, h.work, h.baseEnv(), "", "bash_start", "printf sidecar-out; exit 6")
		if started.code != 0 {
			t.Fatalf("go bash_start = %#v", started)
		}
		jobID := jobIDFromStart(t, started)
		waited := runCommandOutcome(t, bloodBin, nil, h.work, h.baseEnv(), "", "bash_status", jobID, "--wait", "60", "--tail_lines", "0")
		if !strings.Contains(waited.stdout+waited.stderr, jobID) {
			t.Fatalf("Blood bash_status while adopting Go job = %#v", waited)
		}
		raw, err := os.ReadFile(resultSidecarPath(h.data, jobID))
		if err != nil {
			t.Fatalf("read result sidecar: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode result sidecar %q: %v", raw, err)
		}
		if decoded["jobId"] != jobID || decoded["exitCode"] != float64(6) {
			t.Fatalf("result sidecar = %#v", decoded)
		}
	})
}
