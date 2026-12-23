//go:build parityblood

package mutateparity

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
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/jsjson"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
	"github.com/groobybugs/cave-tools/go/internal/tools/applypatch"
	"github.com/groobybugs/cave-tools/go/internal/tools/edit"
	"github.com/groobybugs/cave-tools/go/internal/tools/invalidate"
	"github.com/groobybugs/cave-tools/go/internal/tools/write"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

var (
	probeBin       string
	bloodPkgDir    string
	probeEnv       []string
	goDataDir      string
	bloodDataDir   string
	goHomeDir      string
	bloodHomeDir   string
	goConfigDir    string
	bloodConfigDir string
)

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	origEnv := append([]string(nil), os.Environ()...)
	bloodTool := os.Getenv("BLOOD_BIN")
	if bloodTool == "" {
		if p, err := exec.LookPath("blood"); err == nil {
			bloodTool = p
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				fmt.Fprintln(os.Stderr, "mutate parity setup: home:", err)
				return 1
			}
			bloodTool = filepath.Join(home, ".local", "blood", "blood")
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mutate parity setup: getwd:", err)
		return 1
	}
	root, err := findRepoRoot(wd)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mutate parity setup:", err)
		return 1
	}
	bloodPkgDir = filepath.Join(root, "blood", "cave")
	tmp, err := os.MkdirTemp("", "blood-mutate-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mutate parity setup: mktemp:", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	probeBin = filepath.Join(tmp, "mutate-probe")
	buildCtx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	cmd := exec.CommandContext(buildCtx, bloodTool, "build", "probes/mutate.blood", "-o", probeBin)
	cmd.Dir = bloodPkgDir
	cmd.Env = append(origEnv, "CAVE_TOOLS_DAEMON=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "mutate parity setup: build probe: %v\n%s", err, out)
		return 1
	}

	goHomeDir = filepath.Join(tmp, "go-home")
	bloodHomeDir = filepath.Join(tmp, "blood-home")
	goDataDir = filepath.Join(tmp, "go-data")
	bloodDataDir = filepath.Join(tmp, "blood-data")
	goConfigDir = filepath.Join(tmp, "go-claude")
	bloodConfigDir = filepath.Join(tmp, "blood-claude")
	for _, dir := range []string{goHomeDir, bloodHomeDir, goDataDir, bloodDataDir, goConfigDir, bloodConfigDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "mutate parity setup: mkdir:", err)
			return 1
		}
	}
	os.Setenv("HOME", goHomeDir)
	os.Setenv("CAVE_TOOLS_DATA_DIR", goDataDir)
	os.Setenv("CLAUDE_CONFIG_DIR", goConfigDir)
	os.Setenv("CAVE_TOOLS_DAEMON", "0")
	probeEnv = []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + bloodHomeDir,
		"CAVE_TOOLS_DATA_DIR=" + bloodDataDir,
		"CLAUDE_CONFIG_DIR=" + bloodConfigDir,
		"CAVE_TOOLS_DAEMON=0",
	}
	return m.Run()
}

func findRepoRoot(dir string) (string, error) {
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

type probeError string

func (e probeError) Error() string { return string(e) }

type probeSession struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Scanner
	done chan error
}

func startProbe(t *testing.T) *probeSession {
	t.Helper()
	cmd := exec.Command(probeBin)
	cmd.Env = probeEnv
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("probe stdin: %v", err)
	}
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("probe stdout: %v", err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start probe: %v", err)
	}
	scanner := bufio.NewScanner(outPipe)
	scanner.Buffer(make([]byte, 256*1024), 64*1024*1024)
	p := &probeSession{cmd: cmd, in: in, out: scanner, done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = p.in.Close()
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	})
	return p
}

type probeReply struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func (p *probeSession) call(t *testing.T, fn string, args any) (json.RawMessage, error) {
	t.Helper()
	req := map[string]any{"fn": fn, "args": args}
	line, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal probe %s: %v", fn, err)
	}
	line = append(line, '\n')
	if _, err := p.in.Write(line); err != nil {
		t.Fatalf("write probe %s: %v", fn, err)
	}
	if !p.out.Scan() {
		t.Fatalf("probe %s gave no line: %v", fn, p.out.Err())
	}
	var reply probeReply
	if err := json.Unmarshal(p.out.Bytes(), &reply); err != nil {
		t.Fatalf("decode probe %s reply %q: %v", fn, p.out.Bytes(), err)
	}
	if !reply.OK {
		return nil, probeError(reply.Error)
	}
	return reply.Result, nil
}

type fixture struct {
	Path    string
	Content string
	Mode    os.FileMode
	Kind    string // "", "file", "dir", "symlink"
	Target  string
}

func fileFixture(path, content string) fixture {
	return fixture{Path: path, Content: content}
}

type treeEntry struct {
	Kind    string `json:"kind"`
	Mode    uint32 `json:"mode"`
	Content string `json:"content,omitempty"`
	Target  string `json:"target,omitempty"`
}

type caseSpec struct {
	Name     string
	Tool     string
	Args     any
	Env      map[string]string
	Fixtures []fixture
}

type caseOutcome struct {
	Result any
	Err    string
	Tree   map[string]treeEntry
}

func applyFixtures(t *testing.T, dir string, fixtures []fixture) {
	t.Helper()
	for _, fx := range fixtures {
		path := filepath.Join(dir, filepath.FromSlash(fx.Path))
		kind := fx.Kind
		if kind == "" {
			kind = "file"
		}
		switch kind {
		case "dir":
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatalf("fixture dir %s: %v", path, err)
			}
			mode := fx.Mode
			if mode == 0 {
				mode = 0o755
			}
			if err := os.Chmod(path, mode); err != nil {
				t.Fatalf("fixture chmod %s: %v", path, err)
			}
		case "symlink":
			if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
				t.Fatalf("fixture parent %s: %v", path, err)
			}
			if err := os.Symlink(fx.Target, path); err != nil {
				t.Fatalf("fixture symlink %s: %v", path, err)
			}
		case "hardlink":
			if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
				t.Fatalf("fixture parent %s: %v", path, err)
			}
			if err := os.Link(filepath.Join(dir, filepath.FromSlash(fx.Target)), path); err != nil {
				t.Fatalf("fixture hardlink %s: %v", path, err)
			}
		default:
			if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
				t.Fatalf("fixture parent %s: %v", path, err)
			}
			if err := os.WriteFile(path, []byte(fx.Content), 0o644); err != nil {
				t.Fatalf("fixture write %s: %v", path, err)
			}
			mode := fx.Mode
			if mode == 0 {
				mode = 0o644
			}
			if err := os.Chmod(path, mode); err != nil {
				t.Fatalf("fixture chmod %s: %v", path, err)
			}
		}
	}
}

func snapshotTree(t *testing.T, root string) map[string]treeEntry {
	t.Helper()
	out := map[string]treeEntry{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		item := treeEntry{Mode: uint32(info.Mode().Perm())}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			item.Kind = "symlink"
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			item.Target = target
		case info.IsDir():
			item.Kind = "dir"
		default:
			item.Kind = "file"
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			item.Content = string(data)
		}
		out[rel] = item
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return out
}

func goTool(name string) types.ToolDefinition {
	switch name {
	case "edit":
		return edit.Tool
	case "write":
		return write.Tool
	case "apply_patch":
		return applypatch.Tool
	case "invalidate":
		return invalidate.Tool
	default:
		panic("unknown tool " + name)
	}
}

func decodeArgs(args any) map[string]any {
	if args == nil {
		return nil
	}
	raw, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	parsed, err := jsjson.Parse(string(raw))
	if err != nil {
		return nil
	}
	m, _ := parsed.(map[string]any)
	return m
}

func runGo(t *testing.T, dir string, spec caseSpec) (types.ToolResult, error) {
	t.Helper()
	env := map[string]string{"CAVE_TOOLS_MODE": "enforce"}
	if spec.Env != nil {
		env = map[string]string{}
		for k, v := range spec.Env {
			env[k] = v
		}
	}
	ctx := runtime.RunWithContext(context.Background(), &runtime.CallContext{
		SessionID: "mutate-parity",
		Cwd:       dir,
		Env:       env,
		ClientID:  "local",
	}, func(ctx context.Context) context.Context { return ctx })
	args := decodeArgs(spec.Args)
	return goTool(spec.Tool).Handler(ctx, args)
}

func mutateToolSavingsMap(in map[string]storage.ToolSavings) map[string]any {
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

func mutateBounceStatsMap(in map[string]storage.BounceStats) map[string]any {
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

func mutateGoStateSnapshot(ctx context.Context) map[string]any {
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
			"byTool":                mutateToolSavingsMap(sv.ByTool),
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
			"byExtension":      mutateBounceStatsMap(bo.ByExtension),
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

func mutateBloodState(t *testing.T, p *probeSession, argsNode map[string]any) any {
	t.Helper()
	raw, err := p.call(t, "state", argsNode)
	if err != nil {
		t.Fatalf("probe state: %v", err)
	}
	return decodeJSONAny(t, raw)
}

func resetMutateStates(t *testing.T, p *probeSession, goDir, bloodDir string, env map[string]string) {
	t.Helper()
	compression.ResetCache(context.Background())
	compression.ResetStats(context.Background())
	_, err := p.call(t, "reset_state", map[string]any{
		"ctx": map[string]any{
			"cwd":        bloodDir,
			"env":        env,
			"session_id": "mutate-parity",
			"client_id":  "local",
			"has_call":   true,
		},
	})
	if err != nil {
		t.Fatalf("probe reset_state: %v", err)
	}
}

func checkMutateStateParity(t *testing.T, p *probeSession, goDir, bloodDir string, env map[string]string) {
	t.Helper()
	goState := mutateGoStateSnapshot(context.Background())
	goJSON, err := json.Marshal(goState)
	if err != nil {
		t.Fatal(err)
	}
	goValue := decodeJSONAny(t, goJSON)
	bloodValue := mutateBloodState(t, p, map[string]any{
		"ctx": map[string]any{
			"cwd":        bloodDir,
			"env":        env,
			"session_id": "mutate-parity",
			"client_id":  "local",
			"has_call":   true,
		},
	})
	if !reflect.DeepEqual(goValue, bloodValue) {
		bloodJSON, _ := json.Marshal(bloodValue)
		t.Fatalf("stats state differs\ngo:    %s\nblood: %s", goJSON, bloodJSON)
	}
}

func normalizeValue(v any, dirs ...string) any {
	switch x := v.(type) {
	case string:
		s := x
		for i, dir := range dirs {
			if dir == "" {
				continue
			}
			s = strings.ReplaceAll(s, dir, "$DIR")
			s = strings.ReplaceAll(s, filepath.ToSlash(dir), "$DIR")
			_ = i
		}
		return s
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalizeValue(item, dirs...)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = normalizeValue(item, dirs...)
		}
		return out
	default:
		return v
	}
}

func decodeJSONAny(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode JSON %q: %v", string(raw), err)
	}
	return v
}

func normalizeTree(tree map[string]treeEntry, dirs ...string) map[string]treeEntry {
	out := make(map[string]treeEntry, len(tree))
	for k, v := range tree {
		if v.Kind == "symlink" {
			for _, dir := range dirs {
				if dir != "" {
					v.Target = strings.ReplaceAll(v.Target, dir, "$DIR")
				}
			}
		}
		out[k] = v
	}
	return out
}

func runCase(t *testing.T, probe *probeSession, spec caseSpec) {
	t.Helper()
	base := t.TempDir()
	goDir := filepath.Join(base, "go")
	bloodDir := filepath.Join(base, "blood")
	for _, dir := range []string{goDir, bloodDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("%s: mkdir: %v", spec.Name, err)
		}
		applyFixtures(t, dir, spec.Fixtures)
	}

	env := map[string]string{"CAVE_TOOLS_MODE": "enforce"}
	if spec.Env != nil {
		env = map[string]string{}
		for k, v := range spec.Env {
			env[k] = v
		}
	}
	bloodArgs := absoluteArgs(spec.Args, bloodDir)
	goArgs := absoluteArgs(spec.Args, goDir)
	argsJSON, err := json.Marshal(bloodArgs)
	if err != nil {
		t.Fatalf("%s: marshal args: %v", spec.Name, err)
	}
	resetMutateStates(t, probe, goDir, bloodDir, env)
	probeReqArgs := map[string]any{
		"tool": spec.Tool,
		"ctx": map[string]any{
			"cwd":        bloodDir,
			"env":        env,
			"session_id": "mutate-parity",
			"client_id":  "local",
			"has_call":   true,
		},
		"args": json.RawMessage(argsJSON),
	}
	bloodRaw, bloodErr := probe.call(t, "handle", probeReqArgs)
	goSpec := spec
	goSpec.Args = goArgs
	goSpec.Env = env
	goResult, goErr := runGo(t, goDir, goSpec)
	if !probeProbeErrorsMatch(t, spec, goErr, bloodErr) {
		return
	}
	bloodTree := normalizeTree(snapshotTree(t, bloodDir), goDir, bloodDir)
	goTree := normalizeTree(snapshotTree(t, goDir), goDir, bloodDir)
	if goErr == nil {
		goJSON, err := json.Marshal(goResult)
		if err != nil {
			t.Fatalf("%s: marshal go result: %v", spec.Name, err)
		}
		goVal := normalizeValue(decodeJSONAny(t, goJSON), goDir, bloodDir)
		bloodVal := normalizeValue(decodeJSONAny(t, bloodRaw), goDir, bloodDir)
		if !reflect.DeepEqual(goVal, bloodVal) {
			t.Fatalf("%s: result mismatch\n go:    %s\n blood: %s", spec.Name, jsonString(goVal), jsonString(bloodVal))
		}
	}
	if !reflect.DeepEqual(goTree, bloodTree) {
		t.Fatalf("%s: disk tree mismatch\n go:    %s\n blood: %s", spec.Name, jsonString(goTree), jsonString(bloodTree))
	}
	checkMutateStateParity(t, probe, goDir, bloodDir, env)
}

func absoluteArgs(value any, dir string) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			switch key {
			case "file_path", "path":
				if s, ok := item.(string); ok && s != "" && !filepath.IsAbs(s) {
					out[key] = filepath.Join(dir, s)
				} else {
					out[key] = absoluteArgs(item, dir)
				}
			case "patchText":
				if s, ok := item.(string); ok {
					out[key] = absolutizePatchPaths(s, dir)
				} else {
					out[key] = absoluteArgs(item, dir)
				}
			default:
				out[key] = absoluteArgs(item, dir)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = absoluteArgs(item, dir)
		}
		return out
	default:
		return value
	}
}

func absolutizePatchPaths(patchText, dir string) string {
	prefixes := []string{
		"*** Add File: ",
		"*** Delete File: ",
		"*** Update File: ",
		"*** Move to: ",
	}
	lines := strings.Split(patchText, "\n")
	for i, line := range lines {
		for _, prefix := range prefixes {
			if strings.HasPrefix(line, prefix) {
				rest := strings.TrimSpace(line[len(prefix):])
				if rest != "" && !filepath.IsAbs(rest) {
					lines[i] = prefix + filepath.Join(dir, rest)
				}
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

func probeProbeErrorsMatch(t *testing.T, spec caseSpec, goErr, bloodErr error) bool {
	t.Helper()
	if goErr == nil && bloodErr == nil {
		return true
	}
	if goErr == nil || bloodErr == nil {
		t.Fatalf("%s: error mismatch\n go err: %v\n blood err: %v", spec.Name, goErr, bloodErr)
	}
	if goErr.Error() != bloodErr.Error() {
		t.Fatalf("%s: error text mismatch\n go:    %q\n blood: %q", spec.Name, goErr.Error(), bloodErr.Error())
	}
	return true
}

func jsonString(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	s := string(b)
	if len(s) > 2000 {
		return s[:2000] + "..."
	}
	return s
}

func sortedStrings(xs []string) []string {
	out := append([]string(nil), xs...)
	sort.Strings(out)
	return out
}

func bytesEqual(a, b []byte) bool { return bytes.Equal(a, b) }
