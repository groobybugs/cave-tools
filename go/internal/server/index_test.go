package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/groobybugs/cave-tools/go/internal/statusline"
)

type mcpPipe struct {
	in      *io.PipeWriter
	out     *bufio.Reader
	stderr  *bytes.Buffer
	done    chan error
	cancel  context.CancelFunc
	outPipe *io.PipeWriter
	stopped bool
	lastRaw []byte
}

// packageVersion reads the repo package.json version so the in-process Go
// server reports the same serverInfo.version as the TS dist it is compared to.
func packageVersion(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "package.json"))
	if err != nil {
		t.Fatalf("read package.json: %v", err)
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil || pkg.Version == "" {
		t.Fatalf("package.json version: %v", err)
	}
	return pkg.Version
}

func startMCPPipe(t *testing.T) *mcpPipe {
	t.Helper()
	version := packageVersion(t)
	stdinReader, stdinWriter := io.Pipe()
	stdoutReader, stdoutWriter := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	stderr := &bytes.Buffer{}
	done := make(chan error, 1)
	go func() {
		done <- StartServer(ctx, version, stdinReader, stdoutWriter, stderr)
	}()
	pipe := &mcpPipe{
		in:      stdinWriter,
		out:     bufio.NewReader(stdoutReader),
		stderr:  stderr,
		done:    done,
		cancel:  cancel,
		outPipe: stdoutWriter,
	}
	t.Cleanup(func() {
		_ = stdinWriter.Close()
		cancel()
		if !pipe.stopped {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
		_ = stdoutWriter.Close()
		_ = stdoutReader.Close()
	})
	return pipe
}

func (p *mcpPipe) write(t *testing.T, message map[string]any) {
	t.Helper()
	data, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.in.Write(append(data, '\n')); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func (p *mcpPipe) read(t *testing.T) map[string]any {
	t.Helper()
	line, err := p.out.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read: %v (stderr %q)", err, p.stderr.String())
	}
	p.lastRaw = append(p.lastRaw[:0], line...)
	var message map[string]any
	if err := json.Unmarshal(line, &message); err != nil {
		t.Fatalf("decode line %q: %v", line, err)
	}
	return message
}

func (p *mcpPipe) initialize(t *testing.T) map[string]any {
	t.Helper()
	p.write(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "w4i", "version": "0"},
		},
	})
	response := p.read(t)
	result, ok := response["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize response = %#v", response)
	}
	p.write(t, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return result
}

func (p *mcpPipe) call(t *testing.T, id int, method string, params map[string]any) map[string]any {
	t.Helper()
	p.write(t, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return p.read(t)
}

// waitForSuffix polls for the statusline badge, returning its content and
// whether it appeared before the deadline.
func waitForSuffix(t *testing.T, path string, timeout time.Duration) (string, bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if content, err := os.ReadFile(path); err == nil {
			return string(content), true
		}
		if time.Now().After(deadline) {
			return "", false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestMCPCallWritesStatuslineSuffix proves a tools/call refreshes the badge
// in-process (no `status --emit-statusline` child) and that the bytes match
// what the CLI writes for the same sandboxed data/config dirs. The CLI runs in
// a subprocess, so the comparison cannot be satisfied by the same function
// that wrote the badge.
func TestMCPCallWritesStatuslineSuffix(t *testing.T) {
	dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
	if dataDir == "" {
		t.Fatal("TestMain must pin CAVE_TOOLS_DATA_DIR")
	}
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	t.Setenv("CAVE_TOOLS_ASCII", "1")
	t.Setenv("CAVE_TOOLS_STATUS_RTK", "0")

	pipe := startMCPPipe(t)
	claudeDir := filepath.Join(t.TempDir(), "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	pipe.initialize(t)

	source := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(source, []byte("statusline payload\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	response := pipe.call(t, 2, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": source},
	})
	if response["result"] == nil {
		t.Fatalf("tool call failed: %#v", response)
	}

	path := filepath.Join(claudeDir, statuslineSuffixName)
	mcpContent, ok := waitForSuffix(t, path, 3*time.Second)
	if !ok {
		t.Fatalf("statusline suffix %s was not written", path)
	}
	if mcpContent == "" {
		t.Fatal("statusline suffix is empty")
	}
	if !strings.HasPrefix(mcpContent, "v") || !strings.Contains(mcpContent, "|") {
		t.Fatalf("suffix = %q, want ASCII badge", mcpContent)
	}

	// Same data dir, different config dir: the real CLI writes the reference
	// badge in a fresh process.
	binary := buildCLIBinary(t)
	cliDir := filepath.Join(t.TempDir(), "claude")
	command := exec.Command(binary, "status", "--emit-statusline")
	command.Env = envWithOverrides(map[string]string{
		"CAVE_TOOLS_DATA_DIR":   dataDir,
		"CLAUDE_CONFIG_DIR":     cliDir,
		"CAVE_TOOLS_ASCII":      "1",
		"CAVE_TOOLS_STATUS_RTK": "0",
		"CAVE_TOOLS_DAEMON":     "0",
	})
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("status --emit-statusline: %v\n%s", err, output)
	}
	cliContent, err := os.ReadFile(filepath.Join(cliDir, statuslineSuffixName))
	if err != nil {
		t.Fatalf("read CLI badge: %v", err)
	}
	if string(cliContent) != mcpContent {
		t.Fatalf("suffix = %q, want %q (status --emit-statusline output)", mcpContent, cliContent)
	}
}

const statuslineSuffixName = ".cave-tools-statusline-suffix"

// buildCLIBinary builds the real CLI entry once for the badge comparison.
func buildCLIBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "cave-tools-go")
	if goruntime.GOOS == "windows" {
		binary += ".exe"
	}
	command := exec.Command("go", "build", "-o", binary, "./cmd/cave-tools-go")
	command.Dir = filepath.Join("..", "..")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, output)
	}
	return binary
}

// envWithOverrides returns os.Environ with the given keys replaced, so a
// subprocess cannot see two values for one key.
func envWithOverrides(overrides map[string]string) []string {
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, entry := range os.Environ() {
		key, _, found := strings.Cut(entry, "=")
		if found {
			if _, replaced := overrides[key]; replaced {
				continue
			}
		}
		env = append(env, entry)
	}
	for key, value := range overrides {
		env = append(env, key+"="+value)
	}
	return env
}

// TestMCPCallStatuslineWriteFailureIsSilent proves an unwritable config dir
// cannot change the tool result or crash the server.
func TestMCPCallStatuslineWriteFailureIsSilent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")

	pipe := startMCPPipe(t)
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	// mkdirAll(config dir) now fails: the badge write must stay silent.
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(blocker, "claude"))
	pipe.initialize(t)

	source := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(source, []byte("still works\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	response := pipe.call(t, 2, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": source},
	})
	result, ok := response["result"].(map[string]any)
	if !ok {
		t.Fatalf("tool call returned no result: %#v", response)
	}
	if result["isError"] == true {
		t.Fatalf("tool result marked as error: %#v", result)
	}
	// Let the debounce fire; a panic or failing handler would break later calls.
	time.Sleep(statusline.EmitDebounce + 100*time.Millisecond)
	second := pipe.call(t, 3, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": source},
	})
	if second["result"] == nil {
		t.Fatalf("second tool call failed: %#v", second)
	}
}

func firstText(t *testing.T, result map[string]any) string {
	t.Helper()
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("result content = %#v", result["content"])
	}
	block, ok := content[0].(map[string]any)
	if !ok || block["type"] != "text" {
		t.Fatalf("first block = %#v", content[0])
	}
	text, _ := block["text"].(string)
	return text
}

func TestMCPPipeInitializeListCallError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	pipe := startMCPPipe(t)

	init := pipe.initialize(t)
	if init["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocolVersion = %v", init["protocolVersion"])
	}
	serverInfo := init["serverInfo"].(map[string]any)
	if serverInfo["name"] != "cave-tools" || serverInfo["version"] != packageVersion(t) {
		t.Fatalf("serverInfo = %#v", serverInfo)
	}
	capabilities := init["capabilities"].(map[string]any)
	toolsCap, ok := capabilities["tools"].(map[string]any)
	if !ok || len(toolsCap) != 0 {
		t.Fatalf("capabilities.tools = %#v", capabilities["tools"])
	}

	list := pipe.call(t, 2, "tools/list", map[string]any{})
	tools := list["result"].(map[string]any)["tools"].([]any)
	names := make([]string, len(tools))
	for i, raw := range tools {
		names[i] = raw.(map[string]any)["name"].(string)
	}
	if !reflect.DeepEqual(names, ToolNames) {
		t.Fatalf("MCP tool order = %v", names)
	}

	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("hello wire\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	call := pipe.call(t, 3, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": path},
		"_meta":     map[string]any{"sessionID": "s1"},
	})
	if got := firstText(t, call["result"].(map[string]any)); got != "hello wire\n" {
		t.Fatalf("read text = %q", got)
	}

	unknown := pipe.call(t, 4, "tools/call", map[string]any{
		"name":      "cave__nope",
		"arguments": map[string]any{},
	})
	errObj, ok := unknown["error"].(map[string]any)
	if !ok {
		t.Fatalf("unknown tool response = %#v", unknown)
	}
	if errObj["code"] != float64(-32603) || errObj["message"] != "Unknown tool: cave__nope" {
		t.Fatalf("unknown tool error = %#v", errObj)
	}

	missing := pipe.call(t, 5, "tools/call", map[string]any{"name": "cave__ls", "_meta": map[string]any{"sessionID": nil}})
	errObj, ok = missing["error"].(map[string]any)
	if !ok || errObj["message"] != "Cannot read properties of undefined (reading 'path')" {
		t.Fatalf("missing args error = %#v", missing)
	}

	pipe.write(t, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	_ = pipe.in.Close()
	select {
	case err := <-pipe.done:
		pipe.stopped = true
		if err != nil {
			t.Fatalf("StartServer returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("StartServer did not stop on stdin EOF")
	}
	if got := strings.TrimSpace(pipe.stderr.String()); got != bootLine {
		t.Fatalf("stderr = %q, want %q", got, bootLine)
	}
}

func TestMCPPipeMediaPreserved(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	pipe := startMCPPipe(t)
	pipe.initialize(t)

	imageBytes := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, []byte("w4i-image")...)
	imagePath := filepath.Join(dir, "pixel.png")
	if err := os.WriteFile(imagePath, imageBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	imageCall := pipe.call(t, 2, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": imagePath},
		"_meta":     map[string]any{"sessionID": "image"},
	})
	imageContent := imageCall["result"].(map[string]any)["content"].([]any)[0].(map[string]any)
	if imageContent["type"] != "image" || imageContent["mimeType"] != "image/png" {
		t.Fatalf("image block = %#v", imageContent)
	}
	if imageContent["data"] != base64.StdEncoding.EncodeToString(imageBytes) {
		t.Fatalf("image data was re-encoded: %#v", imageContent["data"])
	}

	pdfBytes := []byte("%PDF-1.4\nw4i pdf\n")
	pdfPath := filepath.Join(dir, "doc.pdf")
	if err := os.WriteFile(pdfPath, pdfBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	pdfCall := pipe.call(t, 3, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": pdfPath},
		"_meta":     map[string]any{"sessionID": "pdf"},
	})
	resource := pdfCall["result"].(map[string]any)["content"].([]any)[0].(map[string]any)
	payload := resource["resource"].(map[string]any)
	if resource["type"] != "resource" || payload["mimeType"] != "application/pdf" {
		t.Fatalf("resource block = %#v", resource)
	}
	if payload["blob"] != base64.StdEncoding.EncodeToString(pdfBytes) {
		t.Fatalf("pdf blob was re-encoded: %#v", payload["blob"])
	}
}

func TestMCPPipeProfileAndSessionMeta(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	pipe := startMCPPipe(t)
	pipe.initialize(t)

	path := filepath.Join(dir, "session.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := pipe.call(t, 2, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": path},
		"_meta":     map[string]any{"sessionID": float64(123)},
	})
	if got := firstText(t, first["result"].(map[string]any)); got != "one\n" {
		t.Fatalf("first read = %q", got)
	}
	second := pipe.call(t, 3, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": path},
		"_meta":     map[string]any{"sessionID": "123"},
	})
	if got := firstText(t, second["result"].(map[string]any)); !strings.Contains(got, "session 123") {
		t.Fatalf("numeric sessionID not coerced to 123: %q", got)
	}
	nullish := pipe.call(t, 4, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": path},
		"_meta":     map[string]any{"sessionID": nil},
	})
	if got := firstText(t, nullish["result"].(map[string]any)); got != "one\n" {
		t.Fatalf("null sessionID should be a fresh default session: %q", got)
	}

	t.Setenv("CAVE_TOOLS_PROFILE", "standard")
	standard := pipe.call(t, 5, "tools/list", map[string]any{})
	standardTools := standard["result"].(map[string]any)["tools"].([]any)
	if len(standardTools) != 14 {
		t.Fatalf("standard profile lists %d tools", len(standardTools))
	}
	for _, raw := range standardTools {
		name := raw.(map[string]any)["name"]
		if name == "cave__configure" || name == "cave__compress" || name == "cave__status" {
			t.Fatalf("standard profile lists hidden %v", name)
		}
	}
}

func TestSessionIDFromMeta(t *testing.T) {
	cases := []struct {
		name string
		meta mcp.Meta
		want string
	}{
		{name: "namespaced only", meta: mcp.Meta{"ai.opencode/sessionID": "namespaced"}, want: "namespaced"},
		{name: "legacy only", meta: mcp.Meta{"sessionID": "legacy"}, want: "legacy"},
		{
			name: "both prefers namespaced",
			meta: mcp.Meta{"ai.opencode/sessionID": "namespaced", "sessionID": "legacy"},
			want: "namespaced",
		},
		{name: "neither", meta: mcp.Meta{}, want: "default"},
		{name: "nil meta", meta: nil, want: "default"},
		{
			name: "null namespaced falls back to legacy",
			meta: mcp.Meta{"ai.opencode/sessionID": nil, "sessionID": "legacy"},
			want: "legacy",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := sessionIDFromMeta(test.meta); got != test.want {
				t.Fatalf("sessionIDFromMeta(%#v) = %q, want %q", test.meta, got, test.want)
			}
		})
	}
}

func TestMCPPipeNamespacedSessionMeta(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	pipe := startMCPPipe(t)
	pipe.initialize(t)

	path := filepath.Join(dir, "session.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	readWith := func(id int, meta map[string]any) string {
		call := pipe.call(t, id, "tools/call", map[string]any{
			"name":      "cave__read",
			"arguments": map[string]any{"file_path": path},
			"_meta":     meta,
		})
		return firstText(t, call["result"].(map[string]any))
	}

	if got := readWith(2, map[string]any{"ai.opencode/sessionID": "ns-1"}); got != "one\n" {
		t.Fatalf("first namespaced read = %q", got)
	}
	if got := readWith(3, map[string]any{"ai.opencode/sessionID": "ns-1"}); !strings.Contains(got, "session ns-1") {
		t.Fatalf("namespaced session did not dedup: %q", got)
	}
	// Both keys present: the namespaced key wins over legacy.
	if got := readWith(4, map[string]any{"ai.opencode/sessionID": "ns-1", "sessionID": "legacy-x"}); !strings.Contains(got, "session ns-1") {
		t.Fatalf("namespaced key did not win over legacy: %q", got)
	}
	// Legacy key alone remains a distinct session and reads fresh.
	if got := readWith(5, map[string]any{"sessionID": "legacy-x"}); got != "one\n" {
		t.Fatalf("legacy session was not separate: %q", got)
	}
}

func TestMCPPipeScriptReadSkipsDedup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	pipe := startMCPPipe(t)
	pipe.initialize(t)

	path := filepath.Join(dir, "script.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(id int, toolUseID string, args map[string]any) string {
		args["file_path"] = path
		call := pipe.call(t, id, "tools/call", map[string]any{
			"name":      "cave__read",
			"arguments": args,
			"_meta":     map[string]any{"claudecode/toolUseId": toolUseID},
		})
		return firstText(t, call["result"].(map[string]any))
	}

	for i, toolUseID := range []string{"toolu_01a", "toolu_cc_5d7e", "repl_f311"} {
		if got := read(2+i, toolUseID, map[string]any{}); got != "one\n" {
			t.Fatalf("%s read = %q, want full text", toolUseID, got)
		}
	}
	if got := read(5, "toolu_cc_5d7e", map[string]any{"force": false}); !strings.Contains(got, "unchanged since read") {
		t.Fatalf("explicit force=false did not win: %q", got)
	}
	if got := read(6, "toolu_01b", map[string]any{}); !strings.Contains(got, "unchanged since read") {
		t.Fatalf("direct call did not dedup: %q", got)
	}
}

func TestMCPPipeNoHTMLEscaping(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	pipe := startMCPPipe(t)
	pipe.initialize(t)

	path := filepath.Join(dir, "html.txt")
	const body = "a <tag> & b\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	response := pipe.call(t, 2, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": path},
		"_meta":     map[string]any{"sessionID": "html"},
	})
	result := response["result"].(map[string]any)
	if got := firstText(t, result); got != body {
		t.Fatalf("text = %q", got)
	}
	if bytes.Contains(pipe.lastRaw, []byte(`\u003c`)) || bytes.Contains(pipe.lastRaw, []byte(`\u0026`)) {
		t.Fatalf("wire escaped HTML: %s", pipe.lastRaw)
	}
	if !bytes.Contains(pipe.lastRaw, []byte("a <tag> & b")) {
		t.Fatalf("wire lost literal HTML: %s", pipe.lastRaw)
	}
}

// TestMCPCallArgumentsNumberOverflow pins tools/call arguments containing a
// JSON number outside float64 range to the TypeScript handler: JSON.parse
// yields Infinity there, so the tool runs with Infinity instead of Go's empty
// arguments object. Node-recorded expectations: read offset Infinity reports
// "Offset Infinity is out of range"; read limit Infinity returns the file.
func TestMCPCallArgumentsNumberOverflow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	pipe := startMCPPipe(t)
	pipe.initialize(t)

	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("a\nb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	quoted := strconv.Quote(path)

	pipe.in.Write([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"cave__read","arguments":{"file_path":` + quoted + `,"offset":1e400}}}` + "\n"))
	response := pipe.read(t)
	result := response["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatalf("offset overflow result = %#v", result)
	}
	if got := firstText(t, result); got != "Offset Infinity is out of range" {
		t.Fatalf("offset overflow text = %q", got)
	}

	pipe.in.Write([]byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"cave__read","arguments":{"file_path":` + quoted + `,"force":true,"limit":1e400}}}` + "\n"))
	response = pipe.read(t)
	result = response["result"].(map[string]any)
	if got := firstText(t, result); got != "a\nb\n" {
		t.Fatalf("limit overflow text = %q", got)
	}
}

// TestDecodeCallArgumentsNumberOverflow checks the decode step directly: the
// raw JSON is decoded with JSON.parse's number semantics, and the value is not
// dropped for the rest of the argument object.
func TestDecodeCallArgumentsNumberOverflow(t *testing.T) {
	args, state, err := decodeCallArguments(json.RawMessage(`{"file_path":"/x","limit":1e400,"nested":{"n":-1e400},"list":[1e400]}`))
	if err != nil {
		t.Fatalf("decodeCallArguments: %v", err)
	}
	if state != argsPresent {
		t.Fatalf("state = %v", state)
	}
	if args["file_path"] != "/x" {
		t.Fatalf("file_path = %#v", args["file_path"])
	}
	if limit, _ := args["limit"].(float64); !math.IsInf(limit, 1) {
		t.Fatalf("limit = %#v, want +Inf", args["limit"])
	}
	nested, _ := args["nested"].(map[string]any)
	if value, _ := nested["n"].(float64); !math.IsInf(value, -1) {
		t.Fatalf("nested = %#v", args["nested"])
	}
	list, _ := args["list"].([]any)
	if value, _ := list[0].(float64); !math.IsInf(value, 1) {
		t.Fatalf("list = %#v", args["list"])
	}

	// Normal numbers keep their exact value.
	normal, _, err := decodeCallArguments(json.RawMessage(`{"limit":2,"offset":1.5}`))
	if err != nil {
		t.Fatalf("decodeCallArguments normal: %v", err)
	}
	if normal["limit"] != float64(2) || normal["offset"] != 1.5 {
		t.Fatalf("normal args = %#v", normal)
	}
}

func TestMCPPipeModernProtocol20260728(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	pipe := startMCPPipe(t)

	modernMeta := map[string]any{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		"sessionID": "modern-1",
	}

	discover := pipe.call(t, 1, "server/discover", map[string]any{"_meta": modernMeta})
	discoverRes, ok := discover["result"].(map[string]any)
	if !ok {
		t.Fatalf("server/discover response = %#v", discover)
	}
	if discoverRes["resultType"] != "complete" {
		t.Fatalf("discover resultType = %#v, want complete", discoverRes["resultType"])
	}

	list := pipe.call(t, 2, "tools/list", map[string]any{"_meta": modernMeta})
	listRes, ok := list["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/list response = %#v", list)
	}
	if listRes["resultType"] != "complete" {
		t.Fatalf("tools/list resultType = %#v, want complete", listRes["resultType"])
	}
	if listRes["ttlMs"] != float64(0) {
		t.Fatalf("tools/list ttlMs = %#v, want 0", listRes["ttlMs"])
	}
	if listRes["cacheScope"] != "public" {
		t.Fatalf("tools/list cacheScope = %#v, want public", listRes["cacheScope"])
	}
	listMeta, _ := listRes["_meta"].(map[string]any)
	if _, ok := listMeta["io.modelcontextprotocol/serverInfo"].(map[string]any); !ok {
		t.Fatalf("tools/list _meta = %#v, want serverInfo", listMeta)
	}
	tools := listRes["tools"].([]any)
	names := make([]string, len(tools))
	for i, raw := range tools {
		names[i] = raw.(map[string]any)["name"].(string)
	}
	if !reflect.DeepEqual(names, ToolNames) {
		t.Fatalf("modern tools/list order = %v", names)
	}

	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("modern wire\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	call := pipe.call(t, 3, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": path},
		"_meta":     modernMeta,
	})
	callRes, ok := call["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/call response = %#v", call)
	}
	if callRes["resultType"] != "complete" {
		t.Fatalf("tools/call resultType = %#v, want complete", callRes["resultType"])
	}
	callMeta, _ := callRes["_meta"].(map[string]any)
	if _, ok := callMeta["io.modelcontextprotocol/serverInfo"].(map[string]any); !ok {
		t.Fatalf("tools/call _meta = %#v, want serverInfo", callMeta)
	}
	if got := firstText(t, callRes); got != "modern wire\n" {
		t.Fatalf("tools/call text = %q", got)
	}
}

func TestMCPPipeLegacyOmitsModernFields(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	pipe := startMCPPipe(t)
	pipe.initialize(t)

	list := pipe.call(t, 2, "tools/list", map[string]any{})
	listRes := list["result"].(map[string]any)
	for _, key := range []string{"resultType", "ttlMs", "cacheScope"} {
		if _, exists := listRes[key]; exists {
			t.Fatalf("legacy tools/list unexpectedly contains %q: %#v", key, listRes)
		}
	}

	path := filepath.Join(dir, "legacy.txt")
	if err := os.WriteFile(path, []byte("legacy wire\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	call := pipe.call(t, 3, "tools/call", map[string]any{
		"name":      "cave__read",
		"arguments": map[string]any{"file_path": path},
	})
	callRes := call["result"].(map[string]any)
	if _, exists := callRes["resultType"]; exists {
		t.Fatalf("legacy tools/call unexpectedly contains resultType: %#v", callRes)
	}
}
