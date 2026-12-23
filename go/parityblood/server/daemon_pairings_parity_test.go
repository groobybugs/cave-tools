//go:build parityblood

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type daemonPairing struct {
	name         string
	serverLabel  string
	daemonLabel  string
	serverBinary string
	daemonBinary string
}

func daemonPairings() []daemonPairing {
	return []daemonPairing{
		{"go-server_go-daemon", "go", "go", goBin, goBin},
		{"go-server_blood-daemon", "go", "blood", goBin, bloodBin},
		{"blood-server_go-daemon", "blood", "go", bloodBin, goBin},
		{"blood-server_blood-daemon", "blood", "blood", bloodBin, bloodBin},
	}
}

func prepareDaemonDist(t *testing.T, s *side) string {
	t.Helper()
	proj := filepath.Join(s.root, "proj")
	dist := filepath.Join(proj, "dist")
	if err := os.MkdirAll(filepath.Join(dist, "sub"), 0o700); err != nil {
		t.Fatalf("mkdir daemon dist: %v", err)
	}
	files := map[string]string{
		filepath.Join(proj, "package.json"): `{"version":"0.7.0"}` + "\n",
		filepath.Join(dist, "cli.js"):       "console.log('cli')\n",
		filepath.Join(dist, "sub", "a.js"):  "console.log(1)\n",
	}
	fixed := time.Unix(1700000000, 123456789)
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write daemon fixture %s: %v", path, err)
		}
		if err := os.Chtimes(path, fixed, fixed); err != nil {
			t.Fatalf("chtimes daemon fixture %s: %v", path, err)
		}
	}
	return dist
}

func daemonTestEnv(s *side, dist string, enabled bool) map[string]string {
	daemon := "0"
	if enabled {
		daemon = "1"
	}
	return map[string]string{
		"CAVE_TOOLS_DAEMON":         daemon,
		"CAVE_TOOLS_DAEMON_IDLE_MS": "600000",
		"CAVE_TOOLS_GO_DIST_DIR":    dist,
	}
}

func daemonControl(t *testing.T, s *side, binary, dist, sub string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	env := s.baseEnv(daemonTestEnv(s, dist, false))
	cmd := exec.CommandContext(ctx, binary, "daemon", sub)
	cmd.Dir = s.cwd
	cmd.Env = flattenEnv(env)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func waitDaemonReady(t *testing.T, s *side, binary, dist string, cmd *exec.Cmd, done <-chan struct{}, errBuf *syncBuf) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case <-done:
			t.Fatalf("daemon exited before ready: %v stderr=%q", cmd.ProcessState, errBuf.String())
		default:
		}
		if out, err := daemonControl(t, s, binary, dist, "status"); err == nil && strings.Contains(out, "running") {
			return
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("daemon did not become ready; stderr=%q", errBuf.String())
		}
		time.Sleep(15 * time.Millisecond)
	}
}

type daemonProc struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func startDaemonProcess(t *testing.T, s *side, binary, dist string) *daemonProc {
	t.Helper()
	env := s.baseEnv(daemonTestEnv(s, dist, false))
	cmd := exec.Command(binary, "daemon", "start")
	cmd.Dir = s.cwd
	cmd.Env = flattenEnv(env)
	errBuf := &syncBuf{}
	cmd.Stdout = errBuf
	cmd.Stderr = errBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start daemon %s: %v", binary, err)
	}
	done := make(chan struct{})
	dp := &daemonProc{cmd: cmd, done: done}
	go func() {
		dp.err = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		// Stop whichever daemon currently owns this side's socket (including a
		// replacement auto-spawned after a killed-daemon case).
		_, _ = daemonControl(t, s, binary, dist, "stop")
		_, _ = daemonControl(t, s, goBin, dist, "stop")
		_, _ = daemonControl(t, s, bloodBin, dist, "stop")
		select {
		case <-done:
		default:
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-done:
			case <-time.After(1500 * time.Millisecond):
				_ = cmd.Process.Kill()
				<-done
			}
		}
		// Wait briefly for the socket owner to finish shutting down.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := daemonControl(t, s, binary, dist, "status"); err != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	waitDaemonReady(t, s, binary, dist, cmd, done, errBuf)
	return dp
}

func daemonStatusPid(t *testing.T, s *side, binary, dist string) (int, error) {
	t.Helper()
	out, err := daemonControl(t, s, binary, dist, "status")
	if err != nil {
		return 0, fmt.Errorf("daemon status: %v output=%q", err, out)
	}
	re := regexp.MustCompile(`pid ([0-9]+)`)
	match := re.FindStringSubmatch(out)
	if len(match) < 2 {
		return 0, fmt.Errorf("daemon status has no pid: %q", out)
	}
	pid, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, err
	}
	return pid, nil
}

func daemonSocketCount(pid int) int {
	entries, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return 0
	}
	count := 0
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join(fmt.Sprintf("/proc/%d/fd", pid), entry.Name()))
		if err == nil && strings.HasPrefix(target, "socket:") {
			count++
		}
	}
	return count
}

func waitDaemonSocketCount(t *testing.T, pid, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := daemonSocketCount(pid)
		if got >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon pid %d has %d sockets, want >= %d", pid, got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (p *serverProc) requestJSON(t *testing.T, req map[string]any, timeout time.Duration) string {
	t.Helper()
	p.sendJSON(t, req)
	return p.recvLine(t, timeout)
}

func toolCallReq(id int, sessionID, tool string, args map[string]any) map[string]any {
	params := map[string]any{"name": tool, "arguments": args}
	if sessionID != "" {
		params["_meta"] = map[string]any{"sessionID": sessionID}
	}
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params":  params,
	}
}

func decodeResponseID(t *testing.T, line string) int {
	t.Helper()
	var msg map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("parse response %q: %v", line, err)
	}
	raw, ok := msg["id"]
	if !ok {
		t.Fatalf("response has no id: %s", line)
	}
	var id int
	if err := json.Unmarshal(raw, &id); err != nil {
		t.Fatalf("response id %s: %v", raw, err)
	}
	return id
}

func resultText(t *testing.T, line string) string {
	t.Helper()
	var msg map[string]any
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("parse response %q: %v", line, err)
	}
	result, ok := msg["result"].(map[string]any)
	if !ok {
		t.Fatalf("response has no result: %s", line)
	}
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("response has no content: %s", line)
	}
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	return text
}

func listToolNames(t *testing.T, line string) []string {
	t.Helper()
	var msg map[string]any
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("parse list response %q: %v", line, err)
	}
	result, ok := msg["result"].(map[string]any)
	if !ok {
		t.Fatalf("list response has no result: %s", line)
	}
	tools, _ := result["tools"].([]any)
	names := make([]string, 0, len(tools))
	for _, entry := range tools {
		tool, _ := entry.(map[string]any)
		name, _ := tool["name"].(string)
		names = append(names, name)
	}
	return names
}

func waitPathGone(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("path %s still exists", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func processGroupAlive(pgid int) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		text := string(raw)
		closeParen := strings.LastIndex(text, ")")
		if closeParen < 0 || closeParen+2 >= len(text) {
			continue
		}
		fields := strings.Fields(text[closeParen+2:])
		if len(fields) < 3 {
			continue
		}
		state := fields[0]
		pgrp, err := strconv.Atoi(fields[2])
		if err != nil || pgrp != pgid {
			continue
		}
		if state != "Z" && state != "X" && state != "x" {
			return true
		}
	}
	return false
}

type pairingObservation struct {
	listLine      string
	callLines     []string
	parallelLines []string
	cancelLine    string
	afterKillLine string
	sessionLines  []string
}

var (
	reObservedPidWord = regexp.MustCompile(`pid [0-9]+`)
	reObservedPGWord  = regexp.MustCompile(`process group [0-9]+`)
	reObservedElapsed = regexp.MustCompile(`\([0-9]+s elapsed,`)
)

func normalizeObserved(s *side, text string) string {
	out := normalizeText(s, text)
	out = reObservedPidWord.ReplaceAllString(out, "pid <PID>")
	out = reObservedPGWord.ReplaceAllString(out, "process group <PID>")
	out = reObservedElapsed.ReplaceAllString(out, "(<ELAPSED>,")
	return out
}

func runDaemonPairing(t *testing.T, pair daemonPairing) pairingObservation {
	t.Helper()
	s := newSide(t, pair.serverLabel, pair.serverBinary)
	dist := prepareDaemonDist(t, s)
	s.writeCWD("note.txt", "alpha\nbeta\n")
	s.writeCWD("second.txt", "gamma\n")
	daemon := startDaemonProcess(t, s, pair.daemonBinary, dist)
	envExtra := daemonTestEnv(s, dist, true)
	const envMark = "daemon-env-mark"
	envExtra["CAVE_PAIR_MARK"] = envMark

	p := startServer(t, s, []string{"mcp"}, envExtra)
	initLine := p.initialize(t)
	if !strings.Contains(initLine, `"serverInfo"`) {
		t.Fatalf("initialize failed: %s", initLine)
	}
	var obs pairingObservation

	t.Run(pair.name+"/list", func(t *testing.T) {
		line := p.requestJSON(t, map[string]any{"jsonrpc": "2.0", "id": 10, "method": "tools/list", "params": map[string]any{}}, 10*time.Second)
		names := listToolNames(t, line)
		want := []string{
			"cave__read", "cave__bash", "cave__bash_start", "cave__bash_status",
			"cave__bash_stop", "cave__grep", "cave__find", "cave__ls",
			"cave__write", "cave__invalidate", "cave__edit", "cave__apply_patch",
			"cave__websearch", "cave__webfetch",
		}
		if strings.Join(names, ",") != strings.Join(want, ",") {
			t.Fatalf("tools/list names = %v, want %v", names, want)
		}
		waitDaemonSocketCount(t, daemon.cmd.Process.Pid, 2)
		obs.listLine = normalizeObserved(s, line)
	})

	t.Run(pair.name+"/calls", func(t *testing.T) {
		readLine := p.requestJSON(t, toolCallReq(11, "sess-list", "cave__read", map[string]any{"file_path": filepath.Join(s.cwd, "note.txt")}), 10*time.Second)
		if got := resultText(t, readLine); !strings.Contains(got, "alpha") || !strings.Contains(got, "beta") {
			t.Fatalf("read result = %q", got)
		}
		bashLine := p.requestJSON(t, toolCallReq(12, "sess-list", "cave__bash", map[string]any{"command": "printf '%s|%s|%s' \"$CAVE_PAIR_MARK\" \"$(pwd)\" \"$CAVE_TOOLS_DATA_DIR\""}), 10*time.Second)
		want := envMark + "|" + s.cwd + "|" + s.data
		if got := resultText(t, bashLine); got != want {
			t.Fatalf("bash result = %q, want %q", got, want)
		}
		obs.callLines = []string{normalizeObserved(s, readLine), normalizeObserved(s, bashLine)}
	})

	t.Run(pair.name+"/16_parallel_calls", func(t *testing.T) {
		const n = 16
		var buf strings.Builder
		for i := 0; i < n; i++ {
			req := toolCallReq(100+i, "sess-parallel", "cave__bash", map[string]any{
				"command": fmt.Sprintf("sleep 0.05; printf 'parallel-%02d' %d", i, i),
			})
			raw, err := json.Marshal(req)
			if err != nil {
				t.Fatalf("marshal parallel request: %v", err)
			}
			buf.Write(raw)
			buf.WriteByte('\n')
		}
		if err := p.writeRaw([]byte(buf.String())); err != nil {
			t.Fatalf("write parallel requests: %v", err)
		}
		got := make(map[int]string)
		lines := make([]string, 0, n)
		for i := 0; i < n; i++ {
			line := p.recvLine(t, 20*time.Second)
			id := decodeResponseID(t, line)
			got[id] = resultText(t, line)
			lines = append(lines, normalizeObserved(s, line))
		}
		sort.Strings(lines)
		obs.parallelLines = lines
		for i := 0; i < n; i++ {
			id := 100 + i
			want := fmt.Sprintf("parallel-%02d", i)
			if got[id] != want {
				t.Fatalf("parallel call id %d = %q, want %q", id, got[id], want)
			}
		}
	})

	t.Run(pair.name+"/cancelled_bash", func(t *testing.T) {
		pidFile := filepath.Join(s.root, "cancel-shell.pid")
		command := fmt.Sprintf("echo $$ > %s; sleep 30", pidFile)
		p.sendJSON(t, toolCallReq(200, "sess-cancel", "cave__bash", map[string]any{"command": command}))
		deadline := time.Now().Add(5 * time.Second)
		var shellPID int
		for {
			raw, err := os.ReadFile(pidFile)
			if err == nil {
				shellPID, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
				if shellPID > 0 {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("bash call did not spawn shell (pid file %s): %v", pidFile, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		waitDaemonSocketCount(t, daemon.cmd.Process.Pid, 2)
		p.sendJSON(t, map[string]any{
			"jsonrpc": "2.0",
			"method":  "notifications/cancelled",
			"params":  map[string]any{"requestId": 200, "reason": "test"},
		})
		line := p.recvLine(t, 10*time.Second)
		if decodeResponseID(t, line) != 200 || !strings.Contains(line, `"code":-32603`) || !strings.Contains(line, `"context canceled"`) {
			t.Fatalf("cancelled bash response = %s", line)
		}
		deadline = time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(fmt.Sprintf("/proc/%d", shellPID)); os.IsNotExist(err) && !processGroupAlive(shellPID) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("cancelled bash left process group %d alive", shellPID)
			}
			time.Sleep(20 * time.Millisecond)
		}
		follow := p.requestJSON(t, toolCallReq(201, "sess-cancel", "cave__bash", map[string]any{"command": "printf after-cancel"}), 10*time.Second)
		if got := resultText(t, follow); got != "after-cancel" {
			t.Fatalf("call after cancellation = %q", got)
		}
		obs.cancelLine = normalizeObserved(s, line)
	})

	t.Run(pair.name+"/two_sessions_share_one_daemon", func(t *testing.T) {
		s2Value := *s
		s2 := &s2Value
		s2.cwd = filepath.Join(s.root, "cwd2")
		s2.label = pair.serverLabel + "-second"
		if err := os.MkdirAll(s2.cwd, 0o755); err != nil {
			t.Fatalf("mkdir second cwd: %v", err)
		}
		if err := os.WriteFile(filepath.Join(s2.cwd, "note.txt"), []byte("second-session\n"), 0o644); err != nil {
			t.Fatalf("write second note: %v", err)
		}
		p2 := startServer(t, s2, []string{"mcp"}, envExtra)
		if initLine := p2.initialize(t); !strings.Contains(initLine, `"serverInfo"`) {
			t.Fatalf("second initialize failed: %s", initLine)
		}
		lineA := p.requestJSON(t, toolCallReq(300, "sess-A", "cave__bash", map[string]any{"command": "pwd"}), 10*time.Second)
		lineB := p2.requestJSON(t, toolCallReq(301, "sess-B", "cave__bash", map[string]any{"command": "pwd"}), 10*time.Second)
		cwdA := strings.TrimSpace(resultText(t, lineA))
		cwdB := strings.TrimSpace(resultText(t, lineB))
		if cwdA != s.cwd || cwdB != s2.cwd {
			t.Fatalf("session cwd mismatch: A=%q want %q, B=%q want %q", cwdA, s.cwd, cwdB, s2.cwd)
		}
		waitDaemonSocketCount(t, daemon.cmd.Process.Pid, 3)
		startLine := p.requestJSON(t, toolCallReq(310, "sess-A", "cave__bash_start", map[string]any{"command": "sleep 30", "description": "share daemon job"}), 10*time.Second)
		startText := resultText(t, startLine)
		jobID := ""
		var jobPID int
		for _, line := range strings.Split(startText, "\n") {
			if strings.HasPrefix(line, "jobId: ") {
				jobID = strings.TrimSpace(strings.TrimPrefix(line, "jobId: "))
			}
			if strings.HasPrefix(line, "pid: ") {
				jobPID, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "pid: ")))
			}
		}
		if jobID == "" || jobPID <= 0 {
			t.Fatalf("bash_start response missing jobId/pid: %q", startText)
		}
		listA := p.requestJSON(t, toolCallReq(311, "sess-A", "cave__bash_status", map[string]any{"tail_lines": 0}), 10*time.Second)
		listB := p2.requestJSON(t, toolCallReq(312, "sess-B", "cave__bash_status", map[string]any{"tail_lines": 0}), 10*time.Second)
		textA := resultText(t, listA)
		textB := resultText(t, listB)
		if !strings.Contains(textA, jobID) {
			t.Fatalf("session A job list missing %s: %q", jobID, textA)
		}
		if !strings.Contains(textB, "No background jobs for this session") {
			t.Fatalf("session B saw session A job: %q", textB)
		}
		stopLine := p.requestJSON(t, toolCallReq(313, "sess-A", "cave__bash_stop", map[string]any{"jobId": jobID}), 10*time.Second)
		if !strings.Contains(resultText(t, stopLine), "killed") {
			t.Fatalf("bash_stop result = %q", resultText(t, stopLine))
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(fmt.Sprintf("/proc/%d", jobPID)); os.IsNotExist(err) && !processGroupAlive(jobPID) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("stopped session job process group %d still alive", jobPID)
			}
			time.Sleep(20 * time.Millisecond)
		}
		obs.sessionLines = []string{
			normalizeObserved(s, lineA),
			normalizeObserved(s, lineB),
			normalizeObserved(s, listA),
			normalizeObserved(s, listB),
		}
		_ = p2.closeStdin()
		statusB := p2.waitExit(t, 5*time.Second)
		if statusB.ExitCode != 0 || statusB.Signaled {
			t.Fatalf("second server status = %s", statusB)
		}
		_ = s2
	})

	t.Run(pair.name+"/killed_daemon_between_calls", func(t *testing.T) {
		before := p.requestJSON(t, toolCallReq(400, "sess-kill", "cave__bash", map[string]any{"command": "printf before-kill"}), 10*time.Second)
		if got := resultText(t, before); got != "before-kill" {
			t.Fatalf("before kill = %q", got)
		}
		oldPid := daemon.cmd.Process.Pid
		_ = daemon.cmd.Process.Kill()
		<-daemon.done
		time.Sleep(500 * time.Millisecond)
		after := p.requestJSON(t, toolCallReq(401, "sess-kill", "cave__bash", map[string]any{"command": "printf after-kill"}), 20*time.Second)
		if got := resultText(t, after); got != "after-kill" {
			t.Fatalf("after kill = %q", got)
		}
		newPid, err := daemonStatusPid(t, s, pair.daemonBinary, dist)
		if err != nil {
			t.Fatalf("status after reconnect: %v", err)
		}
		if newPid == oldPid {
			t.Fatalf("daemon pid did not change after kill: %d", newPid)
		}
		waitDaemonSocketCount(t, newPid, 2)
		obs.afterKillLine = normalizeObserved(s, after)
	})

	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	if status.ExitCode != 0 || status.Signaled {
		t.Fatalf("server status = %s stderr=%q", status, p.stderr())
	}
	return obs
}

func TestDaemonServerPairingsParity(t *testing.T) {
	observations := make(map[string]pairingObservation)
	var order []string
	for _, pair := range daemonPairings() {
		pair := pair
		t.Run(pair.name, func(t *testing.T) {
			observations[pair.name] = runDaemonPairing(t, pair)
		})
		order = append(order, pair.name)
	}
	reference, ok := observations["go-server_go-daemon"]
	if !ok {
		t.Fatalf("missing go/go reference observation")
	}
	for _, name := range order {
		if name == "go-server_go-daemon" {
			continue
		}
		obs := observations[name]
		if obs.listLine != reference.listLine {
			t.Errorf("%s tools/list differs\n--- go/go ---\n%s\n--- %s ---\n%s", name, reference.listLine, name, obs.listLine)
		}
		if strings.Join(obs.callLines, "\n") != strings.Join(reference.callLines, "\n") {
			t.Errorf("%s calls differ\n--- go/go ---\n%s\n--- %s ---\n%s", name, strings.Join(reference.callLines, "\n"), name, strings.Join(obs.callLines, "\n"))
		}
		if strings.Join(obs.parallelLines, "\n") != strings.Join(reference.parallelLines, "\n") {
			t.Errorf("%s parallel calls differ", name)
		}
		if obs.cancelLine != reference.cancelLine {
			t.Errorf("%s cancel differs\n--- go/go ---\n%s\n--- %s ---\n%s", name, reference.cancelLine, name, obs.cancelLine)
		}
		if obs.afterKillLine != reference.afterKillLine {
			t.Errorf("%s after-kill call differs\n--- go/go ---\n%s\n--- %s ---\n%s", name, reference.afterKillLine, name, obs.afterKillLine)
		}
		if strings.Join(obs.sessionLines, "\n") != strings.Join(reference.sessionLines, "\n") {
			t.Errorf("%s two-session calls differ\n--- go/go ---\n%s\n--- %s ---\n%s", name, strings.Join(reference.sessionLines, "\n"), name, strings.Join(obs.sessionLines, "\n"))
		}
	}
}
