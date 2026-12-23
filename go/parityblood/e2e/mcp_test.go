//go:build parityblood

// Black-box MCP stdio differential: Go server is the reference, Blood server
// is the candidate. Each JSON-RPC response line is compared byte-for-byte
// after the documented path/time/job-id normalizations.
package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

const mcpBootLine = "Cave Tools MCP server running on stdio"

// mcpProcess is a newline-delimited JSON-RPC client for one server process.
type mcpProcess struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr *bytes.Buffer
	done   chan error
	waited bool
	err    error
}

// startMCP launches binary (with prefix) as an MCP stdio server.
func startMCP(t *testing.T, binary string, prefix []string, cwd string, env map[string]string) *mcpProcess {
	t.Helper()
	full := append(append([]string{}, prefix...), "mcp")
	cmd := exec.Command(binary, full...)
	cmd.Dir = cwd
	cmd.Env = flattenEnv(cleanEnv(env))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start MCP server: %v", err)
	}
	process := &mcpProcess{cmd: cmd, in: stdin, out: bufio.NewReader(stdout), stderr: stderr, done: make(chan error, 1)}
	go func() { process.done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = stdin.Close()
		process.stop(t, 5*time.Second)
	})
	return process
}

// startMCPArgs launches a server with explicit argv instead of appending mcp.
func startMCPArgs(t *testing.T, binary string, args []string, cwd string, env map[string]string) *mcpProcess {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Dir = cwd
	cmd.Env = flattenEnv(cleanEnv(env))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start MCP server: %v", err)
	}
	process := &mcpProcess{cmd: cmd, in: stdin, out: bufio.NewReader(stdout), stderr: stderr, done: make(chan error, 1)}
	go func() { process.done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = stdin.Close()
		process.stop(t, 5*time.Second)
	})
	return process
}

// stop closes stdin and waits once.
func (p *mcpProcess) stop(t *testing.T, timeout time.Duration) error {
	t.Helper()
	if p.waited {
		return p.err
	}
	_ = p.in.Close()
	select {
	case err := <-p.done:
		p.waited = true
		p.err = err
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill()
		p.err = <-p.done
		p.waited = true
	}
	return p.err
}

// write sends one JSON-RPC message.
func (p *mcpProcess) write(t *testing.T, message map[string]any) {
	t.Helper()
	data, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.in.Write(append(data, '\n')); err != nil {
		t.Fatalf("write frame: %v (stderr %q)", err, p.stderr.String())
	}
}

// readRaw reads one JSON-RPC response line and verifies stdout stayed clean.
func (p *mcpProcess) readRaw(t *testing.T) string {
	t.Helper()
	line, err := p.out.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read frame: %v (stderr %q)", err, p.stderr.String())
	}
	if trimmed := strings.TrimSpace(string(line)); trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		t.Fatalf("stdout is not clean JSON-RPC: %q", line)
	}
	var message map[string]any
	if err := json.Unmarshal(line, &message); err != nil {
		t.Fatalf("decode %q: %v", line, err)
	}
	return string(line)
}

// exchange writes a request and returns the raw response line.
func (p *mcpProcess) exchangeRaw(t *testing.T, message map[string]any) string {
	t.Helper()
	p.write(t, message)
	return p.readRaw(t)
}

// mcpPair is both servers with isolated side dirs and identical fixtures.
type mcpPair struct {
	ref      *mcpProcess
	cand     *mcpProcess
	refSide  *side
	candSide *side
}

// startMCPPair starts both servers for identical fixture trees and return
// their sides. extraEnv is merged into both environments.
func startMCPPair(t *testing.T, fixture fixtureSpec, profile string, extraEnv map[string]string) *mcpPair {
	t.Helper()
	refSide := newSide(t, "go", goBin, nil, fixture)
	candSide := newSide(t, "blood", bloodBin, nil, fixture)
	env := func(s *side) map[string]string {
		merged := map[string]string{
			"CAVE_TOOLS_PROFILE": profile,
		}
		for key, value := range extraEnv {
			merged[key] = value
		}
		return s.baseEnv(merged)
	}
	pair := &mcpPair{
		ref:      startMCP(t, goBin, nil, refSide.root, env(refSide)),
		cand:     startMCP(t, bloodBin, nil, candSide.root, env(candSide)),
		refSide:  refSide,
		candSide: candSide,
	}
	t.Cleanup(func() {
		_ = pair.ref.stop(t, 2*time.Second)
		_ = pair.cand.stop(t, 2*time.Second)
	})
	return pair
}

// normalizeMCPLine applies the permitted side path and time/job normalizers.
func normalizeMCPLine(s *side, raw string, normalize func(string) string) string {
	text := s.normalize(raw)
	if normalize != nil {
		text = normalize(text)
	}
	return text
}

// exchangeBoth sends one frame to both servers and compares normalized raw
// response bytes. It returns the reference response line.
func exchangeBoth(t *testing.T, pair *mcpPair, message map[string]any, normalize func(string) string) string {
	t.Helper()
	return exchangeBothWithCand(t, pair, message, normalize, nil)
}

// exchangeBothWithCand is exchangeBoth with an extra candidate-only normalizer.
func exchangeBothWithCand(t *testing.T, pair *mcpPair, message map[string]any, normalize func(string) string, candNormalize func(string) string) string {
	t.Helper()
	refLine := pair.ref.exchangeRaw(t, message)
	pair.cand.write(t, message)
	candLine := pair.cand.readRaw(t)
	refNorm := normalizeMCPLine(pair.refSide, refLine, normalize)
	candNorm := normalizeMCPLine(pair.candSide, candLine, normalize)
	if candNormalize != nil {
		candNorm = candNormalize(candNorm)
	}
	if refNorm != candNorm {
		t.Fatalf("response differs for %v\n--- go ---\n%s\n--- blood ---\n%s", message["method"], refNorm, candNorm)
	}
	return refLine
}

// exchangeOwn sends side-specific frames (for generated job ids) and compares
// normalized responses.
func exchangeOwn(t *testing.T, pair *mcpPair, refMessage, candMessage map[string]any, normalize func(string) string) (string, string) {
	t.Helper()
	refLine := pair.ref.exchangeRaw(t, refMessage)
	candLine := pair.cand.exchangeRaw(t, candMessage)
	refNorm := normalizeMCPLine(pair.refSide, refLine, normalize)
	candNorm := normalizeMCPLine(pair.candSide, candLine, normalize)
	if refNorm != candNorm {
		t.Fatalf("response differs\n--- go ---\n%s\n--- blood ---\n%s", refNorm, candNorm)
	}
	return refLine, candLine
}

// initializeFrame is the shared handshake request.
func initializeFrame() map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "e2e-blackbox", "version": "0"},
		},
	}
}

// initializedNotification acknowledges the handshake.
func initializedNotification() map[string]any {
	return map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}
}

// handshake compares initialize bytes and sends the initialized notification.
func handshake(t *testing.T, pair *mcpPair) string {
	t.Helper()
	line := exchangeBoth(t, pair, initializeFrame(), nil)
	pair.ref.write(t, initializedNotification())
	pair.cand.write(t, initializedNotification())
	return line
}

// closePair closes both and asserts the boot stderr line.
func closePair(t *testing.T, pair *mcpPair) {
	t.Helper()
	if err := pair.ref.stop(t, 5*time.Second); err != nil {
		t.Fatalf("Go MCP exited with %v", err)
	}
	if err := pair.cand.stop(t, 5*time.Second); err != nil {
		t.Fatalf("Blood MCP exited with %v", err)
	}
	if got := pair.ref.stderr.String(); got != mcpBootLine+"\n" {
		t.Fatalf("go stderr = %q, want %q", got, mcpBootLine+"\n")
	}
	if got := pair.cand.stderr.String(); got != mcpBootLine+"\n" {
		t.Fatalf("blood stderr = %q, want %q", got, mcpBootLine+"\n")
	}
}

// callFrame builds one tools/call frame.
func callFrame(id int, name string, arguments any, meta map[string]any) map[string]any {
	params := map[string]any{"name": name}
	if arguments != nil {
		params["arguments"] = arguments
	}
	if meta != nil {
		params["_meta"] = meta
	}
	return map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params}
}

// decodeMCPLine decodes one wire line.
func decodeMCPLine(t *testing.T, line string) map[string]any {
	t.Helper()
	var message map[string]any
	if err := json.Unmarshal([]byte(line), &message); err != nil {
		t.Fatalf("decode %q: %v", line, err)
	}
	return message
}

// mcpResultText extracts the first text block from a tools/call result line.
func mcpResultText(t *testing.T, line string) string {
	t.Helper()
	message := decodeMCPLine(t, line)
	result, _ := message["result"].(map[string]any)
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("no content in %s", line)
	}
	block, _ := content[0].(map[string]any)
	text, _ := block["text"].(string)
	return text
}

var jobIDLineRE = regexp.MustCompile(`jobId: (\S+)`)

// TestMCPToolsListDifferential compares tools/list bytes for every profile.
func TestMCPToolsListDifferential(t *testing.T) {
	profiles := []struct {
		name  string
		value string
		want  int
	}{
		{name: "full", value: "full", want: 17},
		{name: "standard", value: "standard", want: 14},
		{name: "weird", value: "weird", want: 14},
		{name: "empty", value: "", want: 14},
	}
	for _, profile := range profiles {
		profile := profile
		runCase(t, groupPrefix("mcp", "tools-list."+profile.name), func(t *testing.T) {
			pair := startMCPPair(t, baseFixture(), profile.value, nil)
			handshake(t, pair)
			frame := map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{}}
			line := exchangeBoth(t, pair, frame, nil)
			message := decodeMCPLine(t, line)
			tools := message["result"].(map[string]any)["tools"].([]any)
			if len(tools) != profile.want {
				t.Fatalf("profile %q listed %d tools, want %d", profile.name, len(tools), profile.want)
			}
			if profile.want == 17 {
				var names []string
				for _, raw := range tools {
					names = append(names, raw.(map[string]any)["name"].(string))
				}
				if !reflect.DeepEqual(names, allToolNames) {
					t.Fatalf("full tool order = %v, want %v", names, allToolNames)
				}
			} else {
				for _, hidden := range []string{"cave__configure", "cave__compress", "cave__status"} {
					for _, raw := range tools {
						if raw.(map[string]any)["name"] == hidden {
							t.Fatalf("profile %q unexpectedly listed %s", profile.name, hidden)
						}
					}
				}
			}
			closePair(t, pair)
		})
	}
}

// TestMCPDefaultMode proves no-argument invocation serves the same MCP tool.
func TestMCPDefaultMode(t *testing.T) {
	runCase(t, "mcp/default-mode", func(t *testing.T) {
		refSide := newSide(t, "go", goBin, nil, baseFixture())
		candSide := newSide(t, "blood", bloodBin, nil, baseFixture())
		pair := &mcpPair{
			ref:      startMCPArgs(t, goBin, nil, refSide.root, refSide.baseEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"})),
			cand:     startMCPArgs(t, bloodBin, nil, candSide.root, candSide.baseEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"})),
			refSide:  refSide,
			candSide: candSide,
		}
		t.Cleanup(func() {
			_ = pair.ref.stop(t, 2*time.Second)
			_ = pair.cand.stop(t, 2*time.Second)
		})
		handshake(t, pair)
		frame := map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{}}
		exchangeBoth(t, pair, frame, nil)
		closePair(t, pair)
	})
}

// TestMCPCallCommonTools exercises tools/call byte parity across the file,
// shell, edit, compress, status and configure tools.
func TestMCPCallCommonTools(t *testing.T) {
	runCase(t, "mcp/tools-call.common", func(t *testing.T) {
		pair := startMCPPair(t, baseFixture(), "full", nil)
		handshake(t, pair)

		// All read modes and media/error shapes.
		steps := []struct {
			name             string
			args             map[string]any
			meta             map[string]any
			normalize        func(string) string
			acceptSearchLine bool
		}{
			{name: "read text", args: map[string]any{"file_path": "note.txt"}, meta: map[string]any{"sessionID": "wire"}},
			{name: "read stub", args: map[string]any{"file_path": "note.txt"}, meta: map[string]any{"sessionID": "wire"}},
			{name: "read image", args: map[string]any{"file_path": "img.png"}, meta: map[string]any{"sessionID": "wire-img"}},
			{name: "read pdf", args: map[string]any{"file_path": "doc.pdf"}, meta: map[string]any{"sessionID": "wire-pdf"}},
			{name: "read missing", args: map[string]any{"file_path": "emptydir/nope.txt"}},
			{name: "read line numbers", args: map[string]any{"file_path": "lines.txt", "offset": 2, "limit": 2, "line_numbers": true}},
			{name: "read directory", args: map[string]any{"file_path": "sub"}},
			{name: "read binary", args: map[string]any{"file_path": "binary.bin"}},
			{name: "bash combined", args: map[string]any{"command": "printf 'mcp-out'; printf 'mcp-err' >&2; exit 3"}},
			{name: "bash cli meta", args: map[string]any{"command": "printf 'cli-out'; printf 'cli-err' >&2; exit 3", "__cli": true}},
			{name: "bash empty", args: map[string]any{"command": ""}},
			{name: "grep", args: map[string]any{"pattern": "needle", "path": ".", "glob": "*.txt", "context": 1}},
			{name: "find", args: map[string]any{"pattern": "*.md", "path": "."}},
			{name: "ls", args: map[string]any{"path": ".", "limit": 5}},
			{name: "ls file", args: map[string]any{"path": "note.txt"}},
			{name: "write", args: map[string]any{"file_path": "mcp-new.txt", "content": "written by mcp\n"}},
			{name: "invalidate", args: map[string]any{"file_paths": []any{"note.txt", "missing.txt"}}},
			{name: "edit replace", args: map[string]any{"file_path": "note.txt", "old_string": "alpha", "new_string": "ALPHA"}},
			{name: "edit batch", args: map[string]any{"edits": []any{
				map[string]any{"file_path": "note.txt", "old_string": "beta", "new_string": "BETA"},
				map[string]any{"file_path": "sub/a.txt", "old_string": "needle", "new_string": "NEEDLE", "replace_all": true},
			}}},
			{name: "apply_patch add", args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: mcp-patch.txt\n+patched\n*** End Patch"}},
			{name: "apply_patch update", args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: note.txt\n@@\n-ALPHA\n+ALPHA2\n*** End Patch"}},
			{name: "compress text", args: map[string]any{"text": "a a a a b b c", "tool_name": "bash"}},
			{name: "compress json", args: map[string]any{"text": `{"a":1,"b":[1,2,3]}`, "structured": true}},
			{name: "configure set budget", args: map[string]any{"action": "set_budget", "tool_name": "read", "max_lines": 17.5, "max_chars": 321}},
			{name: "configure reset cache", args: map[string]any{"action": "reset_cache"}},
			{name: "configure reset stats", args: map[string]any{"action": "reset_stats"}},
			{name: "configure unknown", args: map[string]any{"action": "nope"}},
			{name: "status", args: map[string]any{}, normalize: normalizeStatusClock, acceptSearchLine: true},
		}
		for index, step := range steps {
			tool := strings.SplitN(step.name, " ", 2)[0]
			frame := callFrame(10+index, "cave__"+tool, step.args, step.meta)
			if step.acceptSearchLine {
				exchangeBothWithCand(t, pair, frame, step.normalize, func(text string) string {
					return acceptBuiltinStatusLine(t, text)
				})
			} else {
				exchangeBoth(t, pair, frame, step.normalize)
			}
		}
		closePair(t, pair)
	})
}

// TestMCPCallJobsTools exercises bash_start/status/stop over MCP.
func TestMCPCallJobsTools(t *testing.T) {
	runCase(t, "mcp/tools-call.jobs", func(t *testing.T) {
		pair := startMCPPair(t, baseFixture(), "full", nil)
		handshake(t, pair)
		startFrame := callFrame(20, "cave__bash_start", map[string]any{
			"command":     "printf 'mcp-job-out\\n'; printf 'mcp-job-err\\n' >&2; exit 4",
			"description": "MCP durable job",
		}, nil)
		refLine := pair.ref.exchangeRaw(t, startFrame)
		pair.cand.write(t, startFrame)
		candLine := pair.cand.readRaw(t)
		refNorm := normalizeMCPLine(pair.refSide, refLine, normalizeLiveJobFields)
		candNorm := normalizeMCPLine(pair.candSide, candLine, normalizeLiveJobFields)
		if refNorm != candNorm {
			t.Fatalf("bash_start differs\n--- go ---\n%s\n--- blood ---\n%s", refNorm, candNorm)
		}
		refID := jobIDLineRE.FindStringSubmatch(mcpResultText(t, refLine))
		candID := jobIDLineRE.FindStringSubmatch(mcpResultText(t, candLine))
		if len(refID) < 2 || len(candID) < 2 {
			t.Fatalf("bash_start missing jobId: go=%q blood=%q", refLine, candLine)
		}

		// Wait for completion before listing so the session list cannot race
		// the running->exited transition between the two sequential server runs.
		statusRefFrame := callFrame(21, "cave__bash_status", map[string]any{"jobId": refID[1], "wait": 10, "tail_lines": 5}, nil)
		statusCandFrame := callFrame(21, "cave__bash_status", map[string]any{"jobId": candID[1], "wait": 10, "tail_lines": 5}, nil)
		exchangeOwn(t, pair, statusRefFrame, statusCandFrame, normalizeLiveJobFields)

		// List session jobs (no jobId): both jobs are now terminal and stable.
		statusList := callFrame(22, "cave__bash_status", map[string]any{"tail_lines": 0}, map[string]any{"sessionID": "default"})
		exchangeBoth(t, pair, statusList, normalizeLiveJobFields)

		stopRefFrame := callFrame(23, "cave__bash_stop", map[string]any{"jobId": refID[1]}, nil)
		stopCandFrame := callFrame(23, "cave__bash_stop", map[string]any{"jobId": candID[1]}, nil)
		exchangeOwn(t, pair, stopRefFrame, stopCandFrame, normalizeLiveJobFields)

		// Unknown job and unsupported signal errors are deterministic.
		exchangeBoth(t, pair, callFrame(24, "cave__bash_stop", map[string]any{"jobId": "nope"}, nil), nil)
		exchangeBoth(t, pair, callFrame(25, "cave__bash_stop", map[string]any{"jobId": "nope", "signal": "SIGBOGUS"}, nil), nil)
		closePair(t, pair)
	})
}

// TestMCPErrors exercises argument/session error handling over the wire.
func TestMCPErrors(t *testing.T) {
	runCase(t, "mcp/errors.arguments", func(t *testing.T) {
		pair := startMCPPair(t, baseFixture(), "full", nil)
		handshake(t, pair)
		frames := []map[string]any{
			callFrame(30, "cave__nope", map[string]any{}, nil),
			callFrame(31, "cave__ls", nil, nil),
			callFrame(32, "cave__ls", nil, map[string]any{"sessionID": 42}),
			callFrame(33, "cave__read", map[string]any{"file_path": "code.ts", "limit": 1}, map[string]any{"sessionID": map[string]any{"a": 1}}),
			callFrame(34, "cave__read", map[string]any{"file_path": "nonl.txt"}, map[string]any{"sessionID": nil}),
			callFrame(35, "cave__read", []any{"note.txt"}, nil),
			callFrame(36, "cave__read", map[string]any{}, nil),
		}
		for _, frame := range frames {
			exchangeBoth(t, pair, frame, nil)
		}
		closePair(t, pair)
	})
}

// TestMCPPrivacyDisable proves CAVE_TOOLS_ERROR_LOG=0 suppresses persisted
// unknown-tool records while the default records them, on both sides.
func TestMCPPrivacyDisable(t *testing.T) {
	for _, enabled := range []string{"1", "0"} {
		enabled := enabled
		runCase(t, "mcp/privacy.log="+enabled, func(t *testing.T) {
			pair := startMCPPair(t, baseFixture(), "full", map[string]string{"CAVE_TOOLS_ERROR_LOG": enabled})
			handshake(t, pair)
			// Let server-start housekeeping settle before measuring the error
			// logger's DB growth, and never open SQLite while the server's
			// flush (busy_timeout 0) is running: only stat files.
			refBase := waitDBSizesStable(t, pair.refSide.data, 5*time.Second)
			candBase := waitDBSizesStable(t, pair.candSide.data, 5*time.Second)
			frame := callFrame(40, "cave__nope", map[string]any{}, nil)
			exchangeBoth(t, pair, frame, nil)
			want := int64(1)
			if enabled == "0" {
				want = 0
			}
			if want > 0 {
				if !waitDBSizesChangedStable(t, pair.refSide.data, refBase, 5*time.Second) {
					t.Fatal("go error log DB never grew after unknown tool")
				}
				if !waitDBSizesChangedStable(t, pair.candSide.data, candBase, 5*time.Second) {
					t.Fatal("blood error log DB never grew after unknown tool")
				}
			} else {
				// Give a wrongly-enabled candidate logger time to persist.
				time.Sleep(300 * time.Millisecond)
			}
			closePair(t, pair)
			for label, dataDir := range map[string]string{"go": pair.refSide.data, "blood": pair.candSide.data} {
				count := countToolErrorRows(t, dataDir)
				if count != want {
					t.Fatalf("%s recorded %d tool errors, want %d", label, count, want)
				}
			}
		})
	}
}

// dbSizes captures the main DB and WAL file sizes without opening SQLite.
func dbSizes(dataDir string) [2]int64 {
	sizes := [2]int64{-1, -1}
	path := filepath.Join(dataDir, "cave-tools.db")
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		sizes[0] = info.Size()
	}
	if info, err := os.Stat(path + "-wal"); err == nil && info.Mode().IsRegular() {
		sizes[1] = info.Size()
	}
	return sizes
}

// waitDBSizesStable waits for the housekeeping-created main DB/WAL to exist
// and stop changing for three consecutive checks.
func waitDBSizesStable(t *testing.T, dataDir string, timeout time.Duration) [2]int64 {
	t.Helper()
	deadline := time.Now().Add(timeout)
	prev := [2]int64{-2, -2}
	stable := 0
	for {
		sizes := dbSizes(dataDir)
		if sizes[0] >= 0 && sizes[1] > 0 && sizes == prev {
			stable++
		} else {
			stable = 0
		}
		if stable >= 3 {
			return sizes
		}
		if time.Now().After(deadline) {
			t.Fatalf("DB files never stabilized in %s (sizes %v)", dataDir, sizes)
		}
		prev = sizes
		time.Sleep(20 * time.Millisecond)
	}
}

// waitDBSizesChangedStable waits until sizes differ from baseline and then
// stop changing for three consecutive checks.
func waitDBSizesChangedStable(t *testing.T, dataDir string, baseline [2]int64, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	prev := [2]int64{-2, -2}
	stable := 0
	for {
		sizes := dbSizes(dataDir)
		if sizes != baseline && sizes[0] >= 0 && sizes[1] > 0 && sizes == prev {
			stable++
		} else {
			stable = 0
		}
		if stable >= 3 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		prev = sizes
		time.Sleep(20 * time.Millisecond)
	}
}

// TestMCPQuietStderr checks stderr carries only the boot line (no logs) and
// stdout stays protocol-clean across a session.
func TestMCPQuietStderr(t *testing.T) {
	runCase(t, "mcp/stdout-clean", func(t *testing.T) {
		pair := startMCPPair(t, baseFixture(), "full", nil)
		handshake(t, pair)
		exchangeBoth(t, pair, callFrame(50, "cave__ls", map[string]any{"path": "."}, nil), nil)
		closePair(t, pair)
		for label, process := range map[string]*mcpProcess{"go": pair.ref, "blood": pair.cand} {
			if got := process.stderr.String(); got != mcpBootLine+"\n" {
				t.Fatalf("%s stderr = %q", label, got)
			}
		}
	})
}

// TestMCPWebTools exercises cave__webfetch and cave__websearch over MCP
// against the local httptest servers.
func TestMCPWebTools(t *testing.T) {
	runCase(t, "mcp/tools-call.web", func(t *testing.T) {
		web := newWebFixture(t)
		pair := startMCPPair(t, baseFixture(), "full", web.env())
		handshake(t, pair)
		frames := []map[string]any{
			callFrame(60, "cave__webfetch", map[string]any{"url": web.textURL}, nil),
			callFrame(61, "cave__webfetch", map[string]any{"url": web.htmlURL, "format": "markdown"}, nil),
			callFrame(62, "cave__webfetch", map[string]any{"url": web.htmlURL, "format": "html"}, nil),
			callFrame(63, "cave__websearch", map[string]any{"query": "cave parity", "provider": "exa", "numResults": 2}, nil),
			callFrame(64, "cave__websearch", map[string]any{"query": "cave parity", "provider": "parallel", "timeout": 5}, nil),
		}
		for _, frame := range frames {
			exchangeBoth(t, pair, frame, nil)
		}
		closePair(t, pair)
	})
}
