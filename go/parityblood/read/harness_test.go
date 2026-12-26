//go:build parityblood

// Package readparity compares the Blood port of the read tool against the Go
// reference implementation in go/internal/tools/read.
package readparity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/testenv"
	"github.com/groobybugs/cave-tools/go/internal/tools/read"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

var (
	sharedProbe     *probe
	parityScratch   string
	parityGoWorkDir string
	bloodCompiler   string
	buildEnv        []string
	probeBinPath    string
	nestedGoEnv     []string
)

type probe struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	reader     *bufio.Reader
	stderrPath string
}

type probeReply struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func findBlood() (string, error) {
	if v := os.Getenv("BLOOD_BIN"); v != "" {
		return v, nil
	}
	if v, err := exec.LookPath("blood"); err == nil {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(home, ".local", "blood", "blood")
	if _, err := os.Stat(candidate); err != nil {
		// HOME may have been redirected; also try the original passwd home via SUDO/USER.
		if orig := os.Getenv("ORIGINAL_HOME"); orig != "" {
			c2 := filepath.Join(orig, ".local", "blood", "blood")
			if _, err2 := os.Stat(c2); err2 == nil {
				return c2, nil
			}
		}
		return "", fmt.Errorf("blood compiler not found: %w", err)
	}
	return candidate, nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "blood", "cave", "package.blood")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("repository root not found")
		}
		dir = parent
	}
}

func TestMain(m *testing.M) {
	compiler, err := findBlood()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bloodCompiler = compiler
	scratch, err := os.MkdirTemp("", "read-parity-main-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_ = os.MkdirAll(filepath.Join(scratch, "home"), 0o700)
	_ = os.MkdirAll(filepath.Join(scratch, "data"), 0o700)
	_ = os.MkdirAll(filepath.Join(scratch, "claude"), 0o700)
	_ = os.MkdirAll(filepath.Join(scratch, "data-build"), 0o700)
	_ = os.MkdirAll(filepath.Join(scratch, "claude-build"), 0o700)
	// Compiler needs the real user home to resolve locked official Blood packages
	// from the toolchain cache; never give it real cave-tools data or .claude dirs.
	origBuildEnv := []string{}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "CAVE_TOOLS_DATA_DIR=") || strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			continue
		}
		origBuildEnv = append(origBuildEnv, kv)
	}
	buildEnv = append(testenv.Scrub(origBuildEnv),
		"CAVE_TOOLS_DATA_DIR="+filepath.Join(scratch, "data-build"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(scratch, "claude-build"),
		"CAVE_TOOLS_DAEMON=0",
	)
	_ = os.Setenv("HOME", filepath.Join(scratch, "home"))
	_ = os.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(scratch, "data"))
	_ = os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(scratch, "claude"))
	_ = os.Setenv("CAVE_TOOLS_DAEMON", "0")
	testenv.ScrubProcess()

	code := runParityMain(m, scratch)
	_ = os.RemoveAll(scratch)
	os.Exit(code)
}

func runParityMain(m *testing.M, scratch string) int {
	parityScratch = scratch
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	parityGoWorkDir = cwd

	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	bin := filepath.Join(scratch, "read-probe")
	probeBinPath = bin
	nestedGoEnv = append([]string{}, buildEnv...)
	build := exec.Command(bloodCompiler, "build", "probes/read.blood", "-o", bin)
	build.Dir = filepath.Join(root, "blood", "cave")
	build.Env = buildEnv
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probe: %v\n%s", err, out)
		return 1
	}

	p, err := startProbeAt(bin, filepath.Join(scratch, "shared-probe-stderr.log"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "start probe: %v\n", err)
		return 1
	}
	sharedProbe = p
	code := m.Run()
	p.close()
	return code
}

func startProbeAt(bin, stderrPath string) (*probe, error) {
	errFile, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer errFile.Close()
	cmd := exec.Command(bin)
	cmd.Env = testenv.Environ()
	cmd.Stderr = errFile
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &probe{
		cmd:        cmd,
		stdin:      stdin,
		reader:     bufio.NewReaderSize(stdout, 256*1024),
		stderrPath: stderrPath,
	}, nil
}

func (p *probe) close() {
	if p == nil || p.cmd == nil {
		return
	}
	_ = p.stdin.Close()
	_ = p.cmd.Process.Kill()
	_ = p.cmd.Wait()
}

func (p *probe) stderrTail() string {
	b, err := os.ReadFile(p.stderrPath)
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) > 4096 {
		b = b[len(b)-4096:]
	}
	return string(b)
}

func (p *probe) callRaw(req map[string]any) (probeReply, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return probeReply{}, err
	}
	payload = append(payload, '\n')
	if _, err := p.stdin.Write(payload); err != nil {
		return probeReply{}, fmt.Errorf("probe stdin write: %w (stderr: %s)", err, p.stderrTail())
	}
	line, err := p.reader.ReadBytes('\n')
	if err != nil {
		return probeReply{}, fmt.Errorf("probe stdout read: %w (stderr: %s)", err, p.stderrTail())
	}
	var reply probeReply
	if err := json.Unmarshal(line, &reply); err != nil {
		return probeReply{}, fmt.Errorf("probe reply decode: %v raw=%q", err, string(line[:min(len(line), 400)]))
	}
	return reply, nil
}

func (p *probe) callResult(t testing.TB, req map[string]any) json.RawMessage {
	t.Helper()
	reply, err := p.callRaw(req)
	if err != nil {
		t.Fatal(err)
	}
	if !reply.OK {
		t.Fatalf("probe error for %v: %s", req["fn"], reply.Error)
	}
	return reply.Result
}

// newIsolatedProbe starts a dedicated probe process (fresh codebook and caches)
// for benchmarks or tests that do not share the lockstep codebook sequence.
func newIsolatedProbe(t testing.TB) *probe {
	t.Helper()
	dir := t.TempDir()
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "read-probe")
	build := exec.Command(bloodCompiler, "build", "probes/read.blood", "-o", bin)
	build.Dir = filepath.Join(root, "blood", "cave")
	build.Env = buildEnv
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("blood build probe: %v\n%s", err, out)
	}
	p, err := startProbeAt(bin, filepath.Join(dir, "stderr.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.close)
	return p
}

// buildCallEnv builds the context/env passed identically to Go and Blood.
func buildCallEnv(cs map[string]any) (contextForCall, *rt.CallContext) {
	if cs == nil {
		return contextForCall{hasCall: false}, nil
	}
	if hc, ok := cs["has_call"].(bool); ok && !hc {
		return contextForCall{hasCall: false}, nil
	}
	call := &rt.CallContext{ClientID: "local"}
	if v, ok := cs["cwd"].(string); ok {
		call.Cwd = v
	}
	if v, ok := cs["session_id"].(string); ok {
		call.SessionID = v
	}
	if v, ok := cs["client_id"].(string); ok {
		call.ClientID = v
	}
	env := map[string]string{}
	switch em := cs["env"].(type) {
	case map[string]any:
		for k, val := range em {
			if s, ok := val.(string); ok {
				env[k] = s
			}
		}
	case map[string]string:
		for k, val := range em {
			env[k] = val
		}
	}
	call.Env = env
	switch pv := cs["client_pid"].(type) {
	case int:
		i := pv
		call.ClientPID = &i
	case int64:
		i := int(pv)
		call.ClientPID = &i
	case float64:
		i := int(pv)
		call.ClientPID = &i
	}
	return contextForCall{hasCall: true, call: call}, call
}

type contextForCall struct {
	hasCall bool
	call    *rt.CallContext
}

func (c contextForCall) run(body func(ctx context.Context) struct{}) {
	if c.hasCall {
		rt.RunWithContext(context.Background(), c.call, func(ctx context.Context) struct{} {
			return body(ctx)
		})
	} else {
		body(context.Background())
	}
}

// jsonArgs canonicalizes args through encoding/json so Go receives the same
// concrete value types (float64, []any, map[string]any, nil) as JSON parsers.
func jsonArgs(t testing.TB, args map[string]any) map[string]any {
	t.Helper()
	if args == nil {
		return map[string]any{}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal canonical args: %v", err)
	}
	return out
}

func goHandle(cs map[string]any, args map[string]any) (types.ToolResult, error) {
	cfc, _ := buildCallEnv(cs)
	var res types.ToolResult
	var herr error
	cfc.run(func(ctx context.Context) struct{} {
		res, herr = read.Tool.Handler(ctx, args)
		return struct{}{}
	})
	return res, herr
}

func encodeGoResult(t testing.TB, r types.ToolResult) string {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func firstDiffSnippet(a, b string) string {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	lo := max(0, i-120)
	hiA := min(len(a), i+200)
	hiB := min(len(b), i+200)
	return fmt.Sprintf("first diff at byte %d (len go=%d blood=%d)\n  go:    %q\n  blood: %q",
		i, len(a), len(b), a[lo:hiA], b[lo:hiB])
}

// checkHandle runs the same read call through Go and the shared Blood probe and
// compares the complete ToolResult JSON byte for byte. Returns Go's JSON string.
func checkHandle(t testing.TB, cs map[string]any, args map[string]any) string {
	t.Helper()
	return checkHandleOn(t, sharedProbe, cs, args)
}

func checkHandleOn(t testing.TB, p *probe, cs map[string]any, args map[string]any) string {
	t.Helper()
	canon := jsonArgs(t, args)
	goRes, goErr := goHandle(cs, canon)
	reply, err := p.callRaw(map[string]any{
		"fn":   "handle",
		"args": canon,
		"ctx":  cs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if goErr != nil {
		if reply.OK {
			t.Fatalf("go failed (%v) but blood succeeded: %s", goErr, string(reply.Result))
		}
		if reply.Error != goErr.Error() {
			t.Fatalf("error text differs\ngo:    %q\nblood: %q", goErr.Error(), reply.Error)
		}
		return ""
	}
	if !reply.OK {
		t.Fatalf("go succeeded but blood failed: %s", reply.Error)
	}
	goJSON := encodeGoResult(t, goRes)
	bloodJSON := string(reply.Result)
	if goJSON != bloodJSON {
		// Also decode to give structural context in the failure message.
		var gv, bv any
		_ = json.Unmarshal([]byte(goJSON), &gv)
		_ = json.Unmarshal([]byte(bloodJSON), &bv)
		t.Fatalf("ToolResult differs\ndeepEqual=%v\n%s", reflect.DeepEqual(gv, bv), firstDiffSnippet(goJSON, bloodJSON))
	}
	return goJSON
}

// checkHandleDecoded compares decoded ToolResult values via reflect.DeepEqual
// for inputs involving non-UTF-8 filename bytes (Go strings can hold raw invalid
// bytes which encoding/json writes as \ufffd escapes; Blood str holds U+FFFD).
func checkHandleDecoded(t testing.TB, cs map[string]any, args map[string]any) string {
	t.Helper()
	canon := jsonArgs(t, args)
	goRes, goErr := goHandle(cs, canon)
	reply, err := sharedProbe.callRaw(map[string]any{"fn": "handle", "args": canon, "ctx": cs})
	if err != nil {
		t.Fatal(err)
	}
	if goErr != nil {
		t.Fatalf("go failed: %v", goErr)
	}
	if !reply.OK {
		t.Fatalf("blood failed: %s", reply.Error)
	}
	goJSON := encodeGoResult(t, goRes)
	var gv, bv any
	if err := json.Unmarshal([]byte(goJSON), &gv); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(reply.Result, &bv); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gv, bv) {
		t.Fatalf("decoded ToolResult differs\ngo:    %s\nblood: %s", goJSON, string(reply.Result))
	}
	return goJSON
}

func resetBoth(t testing.TB) {
	t.Helper()
	resetBothOn(t, sharedProbe)
}

func resetBothOn(t testing.TB, p *probe) {
	t.Helper()
	ctx := context.Background()
	compression.ResetCache(ctx)
	compression.ResetStats(ctx)
	compression.ResetSnapshots()
	compression.ResetSubagentContextCache()
	p.callResult(t, map[string]any{"fn": "reset"})
}

func checkStats(t testing.TB, cs map[string]any) {
	t.Helper()
	checkStatsOn(t, sharedProbe, cs)
}

func checkStatsOn(t testing.TB, p *probe, cs map[string]any) {
	t.Helper()
	cfc, call := buildCallEnv(cs)
	var stats map[string]any
	cfc.run(func(ctx context.Context) struct{} {
		diag := compression.GetDedupDiagnostics(ctx)
		csCache := compression.GetCacheStats(ctx)
		ss := compression.GetSavingsStats(ctx)
		bs := compression.GetBounceStats(ctx)
		snapFiles, snapBytes := compression.GetSnapshotStats()
		stats = map[string]any{
			"coldFirst":        diag.ColdFirst,
			"forcedBypassed":   diag.ForcedBypassed,
			"repeatedMiss":     diag.RepeatedMiss,
			"hit":              diag.Hit,
			"cacheHits":        csCache.Hits,
			"cacheMisses":      csCache.Misses,
			"cacheTotal":       csCache.Total,
			"filesTracked":     csCache.FilesTracked,
			"totalCalls":       ss.TotalCalls,
			"rawChars":         ss.RawChars,
			"compressedChars":  ss.CompressedChars,
			"dedupSavedChars":  ss.DedupSavedChars,
			"totalBounces":     bs.TotalBounces,
			"totalWastedChars": bs.TotalWastedChars,
			"snapFiles":        int64(snapFiles),
			"snapBytes":        snapBytes,
		}
		return struct{}{}
	})
	_ = call
	goRaw, err := json.Marshal(stats)
	if err != nil {
		t.Fatal(err)
	}
	var goMap any
	if err := json.Unmarshal(goRaw, &goMap); err != nil {
		t.Fatal(err)
	}
	bloodRaw := p.callResult(t, map[string]any{"fn": "stats", "ctx": cs})
	var bloodMap any
	if err := json.Unmarshal(bloodRaw, &bloodMap); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goMap, bloodMap) {
		t.Fatalf("stats differ\ngo:    %s\nblood: %s", goRaw, string(bloodRaw))
	}
}

func recordEditBoth(t testing.TB, cs map[string]any, path string) {
	t.Helper()
	recordEditBothOn(t, sharedProbe, cs, path)
}

func recordEditBothOn(t testing.TB, p *probe, cs map[string]any, path string) {
	t.Helper()
	cfc, _ := buildCallEnv(cs)
	cfc.run(func(ctx context.Context) struct{} {
		compression.RecordEdit(ctx, path)
		return struct{}{}
	})
	p.callResult(t, map[string]any{"fn": "record_edit", "ctx": cs, "path": path})
}

func recordReadBoth(t testing.TB, cs map[string]any, path string, wasCompressed bool, chars int64) {
	t.Helper()
	recordReadBothOn(t, sharedProbe, cs, path, wasCompressed, chars)
}

func recordReadBothOn(t testing.TB, p *probe, cs map[string]any, path string, wasCompressed bool, chars int64) {
	t.Helper()
	cfc, _ := buildCallEnv(cs)
	cfc.run(func(ctx context.Context) struct{} {
		compression.RecordRead(ctx, path, wasCompressed, chars)
		return struct{}{}
	})
	p.callResult(t, map[string]any{
		"fn": "record_read", "ctx": cs, "path": path, "was_compressed": wasCompressed, "chars_sent": chars,
	})
}

func fixtureRoot(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", dir, err)
	}
	return resolved
}

func mustWriteBytes(t testing.TB, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustWriteText(t testing.TB, path, content string) {
	t.Helper()
	mustWriteBytes(t, path, []byte(content))
}

func resultTextFromJSON(t testing.TB, resultJSON string) string {
	t.Helper()
	var decoded struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal([]byte(resultJSON), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Content) != 1 || decoded.Content[0].Type != "text" {
		t.Fatalf("expected 1 text block, got %s", resultJSON)
	}
	return decoded.Content[0].Text
}
