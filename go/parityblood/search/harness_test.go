//go:build parityblood

// Package searchparity compares the Blood port of the grep, find and ls tools
// against the Go reference implementation.
package searchparity

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
	"github.com/groobybugs/cave-tools/go/internal/tools/find"
	"github.com/groobybugs/cave-tools/go/internal/tools/grep"
	"github.com/groobybugs/cave-tools/go/internal/tools/ls"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

var (
	probeBin       string
	probeEnv       []string
	goDataDir      string
	bloodDataDir   string
	goHomeDir      string
	bloodHomeDir   string
	goConfigDir    string
	bloodConfigDir string
)

func withEnv(base []string, kv ...string) []string {
	out := append([]string(nil), base...)
	for i := 0; i+1 < len(kv); i += 2 {
		key, val := kv[i], kv[i+1]
		prefix := key + "="
		kept := out[:0]
		for _, entry := range out {
			if !strings.HasPrefix(entry, prefix) {
				kept = append(kept, entry)
			}
		}
		out = append(kept, prefix+val)
	}
	return out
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
	dataRoot, err := os.MkdirTemp("", "search-parity-data-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	goDataDir = filepath.Join(dataRoot, "go-data")
	bloodDataDir = filepath.Join(dataRoot, "blood-data")
	goHomeDir = filepath.Join(dataRoot, "go-home")
	bloodHomeDir = filepath.Join(dataRoot, "blood-home")
	goConfigDir = filepath.Join(dataRoot, "go-claude")
	bloodConfigDir = filepath.Join(dataRoot, "blood-claude")
	for _, dir := range []string{goDataDir, bloodDataDir, goHomeDir, bloodHomeDir, goConfigDir, bloodConfigDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	goBin, err := findBlood()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tmp, err := os.MkdirTemp("", "search-parity-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin := filepath.Join(tmp, "search-probe")
	build := exec.Command(goBin, "build", "probes/search.blood", "-o", bin)
	build.Dir = filepath.Join(root, "blood", "cave")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probe: %v\n%s", err, out)
		_ = os.RemoveAll(tmp)
		_ = os.RemoveAll(dataRoot)
		os.Exit(1)
	}
	probeBin = bin

	_ = os.Setenv("HOME", goHomeDir)
	_ = os.Setenv("CAVE_TOOLS_DATA_DIR", goDataDir)
	_ = os.Setenv("CLAUDE_CONFIG_DIR", goConfigDir)
	_ = os.Setenv("CAVE_TOOLS_DAEMON", "0")
	probeEnv = withEnv(os.Environ(),
		"HOME", bloodHomeDir,
		"CAVE_TOOLS_DATA_DIR", bloodDataDir,
		"CLAUDE_CONFIG_DIR", bloodConfigDir,
		"CAVE_TOOLS_DAEMON", "0",
	)

	code := m.Run()
	_ = os.RemoveAll(tmp)
	_ = os.RemoveAll(dataRoot)
	os.Exit(code)
}

type probe struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Scanner
}

type probeReply struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func startProbe(t testing.TB) *probe {
	t.Helper()
	cmd := exec.Command(probeBin)
	cmd.Env = probeEnv
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	p := &probe{cmd: cmd, in: in, out: scanner}
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return p
}

func (p *probe) call(t testing.TB, request any) probeReply {
	t.Helper()
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.in.Write(append(raw, '\n')); err != nil {
		t.Fatalf("probe write: %v", err)
	}
	if !p.out.Scan() {
		t.Fatalf("probe produced no reply: %v", p.out.Err())
	}
	var reply probeReply
	if err := json.Unmarshal(p.out.Bytes(), &reply); err != nil {
		t.Fatalf("probe reply %q: %v", p.out.Text(), err)
	}
	return reply
}

func processEnv() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		env[key] = value
	}
	return env
}

func callGo(t *testing.T, cwd string, env map[string]string, tool string, args map[string]any) (types.ToolResult, error) {
	t.Helper()
	return callGoTB(t, cwd, env, tool, args)
}

func callGoTB(tb testing.TB, cwd string, env map[string]string, tool string, args map[string]any) (types.ToolResult, error) {
	tb.Helper()
	call := &rt.CallContext{Cwd: cwd, Env: env}
	var result types.ToolResult
	var handlerErr error
	rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
		switch tool {
		case "grep":
			result, handlerErr = grep.Tool.Handler(ctx, args)
		case "find":
			result, handlerErr = find.Tool.Handler(ctx, args)
		case "ls":
			result, handlerErr = ls.Tool.Handler(ctx, args)
		default:
			tb.Fatalf("unknown tool %q", tool)
		}
		return struct{}{}
	})
	return result, handlerErr
}

func normalizeDirsValue(value any) any {
	switch x := value.(type) {
	case string:
		return normalizeDirsText(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalizeDirsValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = normalizeDirsValue(item)
		}
		return out
	default:
		return value
	}
}

func normalizeDirsText(s string) string {
	pairs := [][2]string{
		{goDataDir, "$DATA"},
		{bloodDataDir, "$DATA"},
		{goHomeDir, "$HOME"},
		{bloodHomeDir, "$HOME"},
		{goConfigDir, "$CONFIG"},
		{bloodConfigDir, "$CONFIG"},
	}
	for _, pair := range pairs {
		if pair[0] != "" {
			s = strings.ReplaceAll(s, pair[0], pair[1])
		}
	}
	return s
}

func toolSavingsMap(in map[string]storage.ToolSavings) map[string]any {
	out := map[string]any{}
	for name, item := range in {
		out[name] = map[string]any{
			"calls":           item.Calls,
			"rawChars":        item.RawChars,
			"compressedChars": item.CompressedChars,
			"savedChars":      item.SavedChars,
		}
	}
	return out
}

func bounceStatsMap(in map[string]storage.BounceStats) map[string]any {
	out := map[string]any{}
	for name, item := range in {
		out[name] = map[string]any{
			"totalReads":  item.TotalReads,
			"bounces":     item.Bounces,
			"wastedChars": item.WastedChars,
		}
	}
	return out
}

func goStateSnapshot(ctx context.Context) map[string]any {
	cs := compression.GetCacheStats(ctx)
	sv := compression.GetSavingsStats(ctx)
	re := compression.GetRangeEditStats(ctx)
	rtk := compression.GetRtkStats(ctx)
	bo := compression.GetBounceStats(ctx)
	dd := compression.GetDedupDiagnostics(ctx)
	files, bytes := compression.GetSnapshotStats()
	return map[string]any{
		"cache": map[string]any{
			"hits": cs.Hits, "misses": cs.Misses, "total": cs.Total,
			"hitRate": cs.HitRate, "filesTracked": cs.FilesTracked,
		},
		"savings": map[string]any{
			"totalCalls": sv.TotalCalls, "rawChars": sv.RawChars,
			"compressedChars":       sv.CompressedChars,
			"compressionSavedChars": sv.CompressionSavedChars,
			"dedupSavedChars":       sv.DedupSavedChars,
			"savedChars":            sv.SavedChars,
			"estimatedTokensSaved":  sv.EstimatedTokensSaved,
			"byTool":                toolSavingsMap(sv.ByTool),
		},
		"rangeEdit": map[string]any{
			"edits":                re.Edits,
			"echoSavedChars":       re.EchoSavedChars,
			"estimatedTokensSaved": re.EstimatedTokensSaved,
		},
		"rtk": map[string]any{
			"rewrites":       rtk.Rewrites,
			"alreadyWrapped": rtk.AlreadyWrapped,
			"passthrough":    rtk.Passthrough,
		},
		"bounces": map[string]any{
			"totalBounces":     bo.TotalBounces,
			"totalWastedChars": bo.TotalWastedChars,
			"byExtension":      bounceStatsMap(bo.ByExtension),
		},
		"dedup": map[string]any{
			"coldFirst":      dd.ColdFirst,
			"forcedBypassed": dd.ForcedBypassed,
			"repeatedMiss":   dd.RepeatedMiss,
			"hit":            dd.Hit,
		},
		"snapshots": map[string]any{"files": files, "bytes": bytes},
	}
}

func decodeJSON(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decode JSON %s: %v", raw, err)
	}
	return value
}

func bloodStateSnapshot(t *testing.T, p *probe, cwd string, env map[string]string) any {
	t.Helper()
	reply := p.call(t, map[string]any{
		"fn": "state",
		"args": map[string]any{
			"ctx": map[string]any{"cwd": cwd, "env": env},
		},
	})
	if !reply.OK {
		t.Fatalf("blood state: %s", reply.Error)
	}
	return decodeJSON(t, reply.Result)
}

func resetStates(t *testing.T, p *probe, cwd string, env map[string]string) {
	t.Helper()
	compression.ResetCache(context.Background())
	compression.ResetStats(context.Background())
	reply := p.call(t, map[string]any{
		"fn": "reset_state",
		"args": map[string]any{
			"ctx": map[string]any{"cwd": cwd, "env": env},
		},
	})
	if !reply.OK {
		t.Fatalf("blood reset_state: %s", reply.Error)
	}
}

func checkStateParity(t *testing.T, p *probe, cwd string, env map[string]string) {
	t.Helper()
	goState := goStateSnapshot(context.Background())
	bloodState := bloodStateSnapshot(t, p, cwd, env)
	goJSON, _ := json.Marshal(goState)
	var goValue any
	if err := json.Unmarshal(goJSON, &goValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goValue, bloodState) {
		bloodJSON, _ := json.Marshal(bloodState)
		t.Fatalf("stats state differs\ngo:    %s\nblood: %s", goJSON, bloodJSON)
	}
}

// checkHandle runs the same tool call through Go and the Blood probe and
// compares the whole ToolResult (or the error text).
func checkHandle(t *testing.T, p *probe, cwd string, tool string, args map[string]any) (any, any) {
	t.Helper()
	return checkHandleOpts(t, p, cwd, tool, args, false)
}

func checkHandleOpts(t *testing.T, p *probe, cwd string, tool string, args map[string]any, sortLines bool) (any, any) {
	t.Helper()
	env := processEnv()
	goResult, goErr := callGo(t, cwd, env, tool, args)
	reply := p.call(t, map[string]any{
		"fn":   "handle",
		"tool": tool,
		"args": args,
		"ctx":  map[string]any{"cwd": cwd, "env": env},
	})
	if goErr != nil {
		if reply.OK {
			t.Fatalf("go failed (%v) but blood succeeded: %s", goErr, reply.Result)
		}
		if reply.Error != goErr.Error() {
			t.Fatalf("error text differs\ngo:    %q\nblood: %q", goErr.Error(), reply.Error)
		}
	} else {
		if !reply.OK {
			t.Fatalf("go succeeded but blood failed: %s", reply.Error)
		}
		goJSON, err := json.Marshal(goResult)
		if err != nil {
			t.Fatal(err)
		}
		var goValue, bloodValue any
		if err := json.Unmarshal(goJSON, &goValue); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(reply.Result, &bloodValue); err != nil {
			t.Fatalf("blood result %s: %v", reply.Result, err)
		}
		goValue = normalizeDirsValue(goValue)
		bloodValue = normalizeDirsValue(bloodValue)
		if sortLines {
			goValue = normalizeLineOrder(goValue)
			bloodValue = normalizeLineOrder(bloodValue)
		}
		if !reflect.DeepEqual(goValue, bloodValue) {
			t.Fatalf("result differs\ngo:    %#v\nblood: %#v", goValue, bloodValue)
		}
		checkStateParity(t, p, cwd, env)
		return goValue, bloodValue
	}
	checkStateParity(t, p, cwd, env)
	return nil, nil
}

// normalizeLineOrder sorts match lines: ripgrep emits matches from parallel
// workers, so cross-file order is not stable between runs. Order inside one
// file stays covered by single-file cases.
func normalizeLineOrder(value any) any {
	result, ok := value.(map[string]any)
	if !ok {
		return value
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		return value
	}
	block, ok := content[0].(map[string]any)
	if !ok {
		return value
	}
	text, ok := block["text"].(string)
	if !ok {
		return value
	}
	body := text
	notice := ""
	if index := strings.Index(text, "\n\n["); index >= 0 {
		body, notice = text[:index], text[index:]
	}
	lines := strings.Split(body, "\n")
	sort.Strings(lines)
	block["text"] = strings.Join(lines, "\n") + notice
	return result
}

func writeFixture(t *testing.T, dir, name, content string) {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture builds the shared search fixture tree.
func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFixture(t, dir, "a.ts", "export const ALPHA = 1;\nexport const beta = 2;\n")
	writeFixture(t, dir, "b.md", "# Title\nALPHA reference here\n")
	writeFixture(t, dir, "lit.txt", "price is $5.00 each\n")
	many := make([]string, 0, 12)
	for i := 1; i <= 12; i++ {
		many = append(many, fmt.Sprintf("HIT_TOKEN line %d", i))
	}
	writeFixture(t, dir, "many.ts", strings.Join(many, "\n")+"\n")
	writeFixture(t, dir, "ctx.txt", "one\ntwo\nthree\nfour\nfive\nsix\nseven\n")
	writeFixture(t, dir, "sub/c.ts", "export const ALPHA = 3;\nexport const gamma = 4;\n")
	writeFixture(t, dir, ".hidden/h.ts", "ALPHA hidden\n")
	writeFixture(t, dir, "ignored.ts", "ALPHA ignored\n")
	writeFixture(t, dir, ".gitignore", "ignored.ts\n")
	writeFixture(t, dir, ".git/HEAD", "ref: refs/heads/main\n")
	writeFixture(t, dir, "sp ace.ts", "ALPHA spaced\n")
	writeFixture(t, dir, "üni.ts", "ALPHA unicode\n")
	writeFixture(t, dir, "quote\"name.ts", "ALPHA quoted\n")
	return dir
}

// lsFixture builds a directory tree with regular files, directories, dotfiles
// and symlinks (inside, outside, broken, looping).
func lsFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	outside := t.TempDir()
	writeFixture(t, outside, "outside.txt", "x\n")
	writeFixture(t, dir, "file.txt", "x\n")
	writeFixture(t, dir, "Zeta.txt", "x\n")
	writeFixture(t, dir, "alpha.txt", "x\n")
	writeFixture(t, dir, ".dotfile", "x\n")
	writeFixture(t, dir, "sub/inner.txt", "x\n")
	writeFixture(t, dir, "empty/.keep", "")
	writeFixture(t, dir, "é.txt", "x\n")
	writeFixture(t, dir, "e.txt", "x\n")
	if err := os.Symlink(filepath.Join(dir, "file.txt"), filepath.Join(dir, "link-file")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "sub"), filepath.Join(dir, "link-dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "outside.txt"), filepath.Join(dir, "link-outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "link-broken")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "loop-b"), filepath.Join(dir, "loop-a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "loop-a"), filepath.Join(dir, "loop-b")); err != nil {
		t.Fatal(err)
	}
	return dir
}
