//go:build parityblood

package adminparity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/storage"
	"github.com/groobybugs/cave-tools/go/internal/tools/compress"
	"github.com/groobybugs/cave-tools/go/internal/tools/configure"
	"github.com/groobybugs/cave-tools/go/internal/tools/status"
)

var (
	repoRoot  string
	probeBin  string
	buildRoot string
)

func findBloodTool() string {
	if v := os.Getenv("BLOOD_BIN"); v != "" {
		return v
	}
	if v, err := exec.LookPath("blood"); err == nil {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "blood", "blood")
}

func copyDir(dst, src string) error {
	return os.CopyFS(dst, os.DirFS(src))
}

func TestMain(m *testing.M) {
	if os.Getenv("CAVE_TOOLS_ADMIN_HELPER") != "" {
		os.Exit(m.Run())
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "getwd:", err)
		os.Exit(1)
	}
	repoRoot = filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	caveDir := filepath.Join(repoRoot, "blood", "cave")
	bloodTool := findBloodTool()

	buildRoot, err = os.MkdirTemp("", "blood-admin-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdtemp:", err)
		os.Exit(1)
	}
	cleanup := func() { _ = os.RemoveAll(buildRoot) }

	pkgDir := filepath.Join(buildRoot, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir pkg:", err)
		cleanup()
		os.Exit(1)
	}
	if err := copyDir(filepath.Join(pkgDir, "src"), filepath.Join(caveDir, "src")); err != nil {
		fmt.Fprintln(os.Stderr, "copy src:", err)
		cleanup()
		os.Exit(1)
	}
	for _, name := range []string{"package.lock", "package.blood"} {
		data, err := os.ReadFile(filepath.Join(caveDir, name))
		if err != nil {
			fmt.Fprintln(os.Stderr, "read "+name+":", err)
			cleanup()
			os.Exit(1)
		}
		if err := os.WriteFile(filepath.Join(pkgDir, name), data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "write "+name+":", err)
			cleanup()
			os.Exit(1)
		}
	}
	if err := copyDir(filepath.Join(pkgDir, "probes"), filepath.Join(caveDir, "probes")); err != nil {
		fmt.Fprintln(os.Stderr, "copy probes:", err)
		cleanup()
		os.Exit(1)
	}

	probeBin = filepath.Join(buildRoot, "probe-bin")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	fetch := exec.CommandContext(ctx, bloodTool, "pkg", "fetch")
	fetch.Dir = pkgDir
	if fetchOut, fetchErr := fetch.CombinedOutput(); fetchErr != nil {
		cancel()
		fmt.Fprintf(os.Stderr, "blood pkg fetch failed: %v\n%s\n", fetchErr, fetchOut)
		cleanup()
		os.Exit(1)
	}
	cmd := exec.CommandContext(ctx, bloodTool, "build", "probes/admin.blood", "-o", probeBin)
	cmd.Dir = pkgDir
	out, buildErr := cmd.CombinedOutput()
	cancel()
	if buildErr != nil {
		fmt.Fprintf(os.Stderr, "blood build probe failed: %v\n%s\n", buildErr, out)
		cleanup()
		os.Exit(1)
	}

	// Keep the parent test process away from the developer's real data dirs.
	parentRoot := filepath.Join(buildRoot, "parent")
	for _, dir := range []string{
		filepath.Join(parentRoot, "home"),
		filepath.Join(parentRoot, "data"),
		filepath.Join(parentRoot, "claude"),
		filepath.Join(parentRoot, "emptybin"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "mkdir parent state:", err)
			cleanup()
			os.Exit(1)
		}
	}
	_ = os.Setenv("HOME", filepath.Join(parentRoot, "home"))
	_ = os.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(parentRoot, "data"))
	_ = os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(parentRoot, "claude"))
	_ = os.Setenv("CAVE_TOOLS_DAEMON", "0")
	_ = os.Setenv("PATH", filepath.Join(parentRoot, "emptybin"))

	code := m.Run()
	cleanup()
	os.Exit(code)
}

const fakeRtkScript = `#!/bin/sh
if [ "$1" = "--version" ]; then printf 'rtk-fake 0\n'; exit 0; fi
if [ "$1" = "rewrite" ]; then
  shift
  cmd="$*"
  if [ "$FAKE_RTK_EMPTY" = "1" ]; then exit 1; fi
  if [ "$FAKE_RTK_IDENTICAL" = "1" ]; then printf '%s' "$cmd"; exit 0; fi
  if [ -n "$cmd" ]; then printf 'rtk %s' "$cmd"; fi
  exit 0
fi
exit 1
`

type probeRequest struct {
	Fn   string         `json:"fn"`
	Args map[string]any `json:"args"`
}

type probeReply struct {
	OK    bool            `json:"ok"`
	Value json.RawMessage `json:"value,omitempty"`
	Error string          `json:"error,omitempty"`
}

type scenarioEnv struct {
	root      string
	bloodRoot string
	goRoot    string
	envBlood  []string
	envGo     []string
	sharedBin string
}

func newScenarioEnv(t *testing.T, fakeRtk bool, extraEnv map[string]string) *scenarioEnv {
	t.Helper()
	root := t.TempDir()
	se := &scenarioEnv{root: root, sharedBin: filepath.Join(root, "bin")}
	if err := os.MkdirAll(se.sharedBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if fakeRtk {
		if err := os.WriteFile(filepath.Join(se.sharedBin, "rtk"), []byte(fakeRtkScript), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	makeEnv := func(kind string) []string {
		base := filepath.Join(root, kind)
		home := filepath.Join(base, "home")
		data := filepath.Join(base, "data")
		cfg := filepath.Join(base, "claude")
		work := filepath.Join(base, "work")
		for _, d := range []string{home, data, cfg, work} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		env := make([]string, 0, len(os.Environ())+12)
		for _, kv := range os.Environ() {
			key := kv
			if i := strings.IndexByte(kv, '='); i >= 0 {
				key = kv[:i]
			}
			switch key {
			case "HOME", "CAVE_TOOLS_DATA_DIR", "CLAUDE_CONFIG_DIR", "CAVE_TOOLS_DAEMON", "PATH", "FAKE_RTK_EMPTY", "FAKE_RTK_IDENTICAL":
				continue
			}
			env = append(env, kv)
		}
		env = append(env,
			"HOME="+home,
			"CAVE_TOOLS_DATA_DIR="+data,
			"CLAUDE_CONFIG_DIR="+cfg,
			"CAVE_TOOLS_DAEMON=0",
			"PATH="+se.sharedBin,
		)
		for k, v := range extraEnv {
			env = append(env, k+"="+v)
		}
		return env
	}
	se.bloodRoot = filepath.Join(root, "blood")
	se.goRoot = filepath.Join(root, "go")
	se.envBlood = makeEnv("blood")
	se.envGo = makeEnv("go")
	return se
}

func (se *scenarioEnv) bloodWork() string { return filepath.Join(se.bloodRoot, "work") }
func (se *scenarioEnv) goWork() string    { return filepath.Join(se.goRoot, "work") }

func runBloodProbe(t *testing.T, se *scenarioEnv, reqs []probeRequest) []probeReply {
	t.Helper()
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	enc.SetEscapeHTML(false)
	for _, r := range reqs {
		if r.Args == nil {
			r.Args = map[string]any{}
		}
		if err := enc.Encode(r); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	cmd := exec.Command(probeBin)
	cmd.Dir = se.bloodWork()
	cmd.Env = se.envBlood
	cmd.Stdin = bytes.NewReader(in.Bytes())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run probe: %v\nstderr:\n%s", err, stderr.String())
	}
	if len(reqs) == 0 {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != len(reqs) {
		t.Fatalf("probe returned %d lines, want %d\nstderr:\n%s", len(lines), len(reqs), stderr.String())
	}
	replies := make([]probeReply, len(lines))
	for i, line := range lines {
		if err := json.Unmarshal([]byte(line), &replies[i]); err != nil {
			t.Fatalf("decode probe reply %d: %v (%s)", i, err, line)
		}
	}
	return replies
}

func runGoHelper(t *testing.T, se *scenarioEnv, reqs []probeRequest) []probeReply {
	t.Helper()
	reqPath := filepath.Join(se.root, "requests.jsonl")
	outPath := filepath.Join(se.root, "replies.jsonl")
	var buf bytes.Buffer
	for _, r := range reqs {
		if r.Args == nil {
			r.Args = map[string]any{}
		}
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(reqPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAdminGoHelperProcess$")
	cmd.Dir = se.goWork()
	cmd.Env = append(append([]string{}, se.envGo...), "CAVE_TOOLS_ADMIN_HELPER=1", "ADMIN_REQ="+reqPath, "ADMIN_OUT="+outPath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if len(reqs) == 0 {
		return nil
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read helper output: %v\nstderr:\n%s", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != len(reqs) {
		t.Fatalf("go helper returned %d lines, want %d", len(lines), len(reqs))
	}
	replies := make([]probeReply, len(lines))
	for i, line := range lines {
		if err := json.Unmarshal([]byte(line), &replies[i]); err != nil {
			t.Fatalf("decode go reply %d: %v (%s)", i, err, line)
		}
	}
	return replies
}

func decodeAny(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode value %s: %v", raw, err)
	}
	return v
}

func assertReplyParity(t *testing.T, label string, want, got probeReply) {
	t.Helper()
	if want.OK != got.OK {
		t.Fatalf("%s: ok mismatch Go=%v Blood=%v (Go error=%q Blood error=%q, Go value=%s, Blood value=%s)", label, want.OK, got.OK, want.Error, got.Error, want.Value, got.Value)
	}
	if !want.OK {
		if want.Error != got.Error {
			t.Fatalf("%s: error mismatch Go=%q Blood=%q", label, want.Error, got.Error)
		}
		return
	}
	wantVal := decodeAny(t, want.Value)
	gotVal := decodeAny(t, got.Value)
	if !reflect.DeepEqual(wantVal, gotVal) {
		wantJSON, _ := json.Marshal(wantVal)
		gotJSON, _ := json.Marshal(gotVal)
		t.Fatalf("%s: value mismatch\n Go: %s\nBlood: %s", label, clip(string(wantJSON), 2000), clip(string(gotJSON), 2000))
	}
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// runScenarioParity sends the same requests to the Blood probe and the Go
// reference helper process, each with its own isolated data directories.
func runScenarioParity(t *testing.T, se *scenarioEnv, reqs []probeRequest) ([]probeReply, []probeReply) {
	t.Helper()
	bloodReplies := runBloodProbe(t, se, reqs)
	goReplies := runGoHelper(t, se, reqs)
	if len(bloodReplies) != len(goReplies) {
		t.Fatalf("reply count mismatch blood=%d go=%d", len(bloodReplies), len(goReplies))
	}
	for i := range reqs {
		if !bloodReplies[i].OK {
			t.Fatalf("request %d (%s) failed in Blood: %s", i, reqs[i].Fn, bloodReplies[i].Error)
		}
		assertReplyParity(t, fmt.Sprintf("request %d (%s)", i, reqs[i].Fn), goReplies[i], bloodReplies[i])
	}
	return goReplies, bloodReplies
}

func mustJSONString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func textOfResult(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode result %s: %v", raw, err)
	}
	if len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("unexpected content in %s", raw)
	}
	return result.Content[0].Text
}

func argStr(args map[string]any, key, fallback string) string {
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return fallback
}

func argBool(args map[string]any, key string) bool {
	if v, ok := args[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return false
}

func argI64(args map[string]any, key string) int64 {
	if v, ok := args[key]; ok {
		switch n := v.(type) {
		case float64:
			return int64(n)
		case json.Number:
			i, _ := n.Int64()
			return i
		case int64:
			return n
		case int:
			return int64(n)
		}
	}
	return 0
}

func argFloat(args map[string]any, key string) (float64, bool) {
	if v, ok := args[key]; ok {
		switch n := v.(type) {
		case float64:
			return n, true
		case json.Number:
			f, err := n.Float64()
			return f, err == nil
		}
	}
	return 0, false
}

func parseByteList(args map[string]any, key string) []byte {
	raw, ok := args[key]
	if !ok {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]byte, 0, len(list))
	for _, item := range list {
		switch n := item.(type) {
		case float64:
			out = append(out, byte(int(n)))
		case json.Number:
			i, _ := n.Int64()
			out = append(out, byte(i))
		}
	}
	return out
}

func dispatchGo(fn string, args map[string]any) (any, error) {
	ctx := context.Background()
	switch fn {
	case "definition":
		switch argStr(args, "tool", "") {
		case "compress":
			return compress.Tool, nil
		case "status":
			return status.Tool, nil
		case "configure":
			return configure.Tool, nil
		default:
			return nil, fmt.Errorf("unknown tool")
		}
	case "handle":
		tool := argStr(args, "tool", "")
		toolArgs := map[string]any{}
		if raw, ok := args["args"]; ok {
			if m, ok := raw.(map[string]any); ok {
				toolArgs = m
			} else {
				return nil, fmt.Errorf("handler failed")
			}
		}
		switch tool {
		case "compress":
			return compress.Tool.Handler(ctx, toolArgs)
		case "status":
			return status.Tool.Handler(ctx, toolArgs)
		case "configure":
			return configure.Tool.Handler(ctx, toolArgs)
		default:
			return nil, fmt.Errorf("unknown tool")
		}
	case "reset_stats":
		compression.ResetStats(ctx)
		return nil, nil
	case "reset_cache":
		compression.ResetCache(ctx)
		return nil, nil
	case "record_read":
		compression.RecordRead(ctx, argStr(args, "file_path", ""), argBool(args, "was_compressed"), argI64(args, "chars_sent"))
		return nil, nil
	case "record_edit":
		compression.RecordEdit(ctx, argStr(args, "file_path", ""))
		return nil, nil
	case "record_range_echo_saved":
		compression.RecordRangeEchoSaved(ctx, argI64(args, "chars"))
		return nil, nil
	case "fs_write":
		path := argStr(args, "path", "")
		content := argStr(args, "content", "")
		if dir := filepath.Dir(path); dir != "." && dir != "" {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return nil, err
		}
		return nil, nil
	case "update_file_cache":
		update := compression.FileCacheUpdate{}
		if raw, ok := args["content"]; ok {
			if s, ok := raw.(string); ok {
				update.Content = []byte(s)
			}
		}
		if raw, ok := args["hash"]; ok {
			if s, ok := raw.(string); ok {
				update.Hash = s
			}
		}
		if f, ok := argFloat(args, "mtime_ms"); ok {
			v := f
			update.MtimeMs = &v
		}
		if _, ok := args["emitted_chars"]; ok {
			v := int(argI64(args, "emitted_chars"))
			update.EmittedChars = &v
		}
		if raw, ok := args["delivery_key"]; ok {
			if s, ok := raw.(string); ok {
				v := s
				update.DeliveryKey = &v
			}
		}
		compression.UpdateFileCache(ctx, argStr(args, "file_path", ""), argStr(args, "session_id", ""), update)
		return nil, nil
	case "store_archive":
		id, _, err := compression.StoreArchive(argStr(args, "output", ""), argStr(args, "command", ""))
		if err != nil {
			return nil, fmt.Errorf("store_archive failed")
		}
		return id, nil
	case "write_raw_archive":
		data := parseByteList(args, "bytes")
		sum := sha256.Sum256(data)
		id := hex.EncodeToString(sum[:])
		prefix := id
		if len(prefix) > 2 {
			prefix = prefix[:2]
		}
		dir := filepath.Join(storage.ArchiveDir(), prefix)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("write_raw_archive failed")
		}
		if err := os.WriteFile(filepath.Join(dir, id+".txt"), data, 0o600); err != nil {
			return nil, fmt.Errorf("write_raw_archive failed")
		}
		return id, nil
	case "reset_rtk_availability_cache":
		compression.ResetRTKAvailabilityCache()
		return nil, nil
	case "is_rtk_available":
		return compression.IsRtkAvailable(), nil
	case "rewrite_rtk":
		return compression.RewriteCommandWithRtk(ctx, argStr(args, "command", ""), argBool(args, "incoming_already_wrapped")), nil
	case "add_codebook_file":
		compression.AddCodebookFile(argStr(args, "path", ""), argStr(args, "content", ""))
		return nil, nil
	case "noop":
		return nil, nil
	default:
		return nil, fmt.Errorf("unknown fn")
	}
}

func TestAdminGoHelperProcess(t *testing.T) {
	if os.Getenv("CAVE_TOOLS_ADMIN_HELPER") == "" {
		t.Skip("helper process only")
	}
	reqPath := os.Getenv("ADMIN_REQ")
	outPath := os.Getenv("ADMIN_OUT")
	data, err := os.ReadFile(reqPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	var out bytes.Buffer
	for _, line := range lines {
		var req probeRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		value, callErr := dispatchGo(req.Fn, req.Args)
		reply := map[string]any{"ok": callErr == nil}
		if callErr != nil {
			reply["error"] = callErr.Error()
		} else {
			reply["value"] = value
		}
		encoded, err := json.Marshal(reply)
		if err != nil {
			t.Fatalf("marshal reply: %v", err)
		}
		out.Write(encoded)
		out.WriteByte('\n')
	}
	if err := os.WriteFile(outPath, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
