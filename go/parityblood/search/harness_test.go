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
	"github.com/groobybugs/cave-tools/go/internal/tools/find"
	"github.com/groobybugs/cave-tools/go/internal/tools/grep"
	"github.com/groobybugs/cave-tools/go/internal/tools/ls"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

var probeBin string

func findBlood() (string, error) {
	if v := os.Getenv("BLOOD"); v != "" {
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
	dataDir, err := os.MkdirTemp("", "search-parity-data-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_ = os.Setenv("CAVE_TOOLS_DATA_DIR", dataDir)
	_ = os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dataDir, "claude"))
	_ = os.Setenv("CAVE_TOOLS_DAEMON", "0")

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
		_ = os.RemoveAll(dataDir)
		os.Exit(1)
	}
	probeBin = bin

	// The Blood port keeps compression.ApplyBudget neutral (owned by the stats
	// lane), so give Go's budget room to be the identity for compared outputs.
	ctx := context.Background()
	for _, tool := range []string{"grep", "find", "ls"} {
		compression.SetBudget(ctx, tool, 1e9, 5e8, 5e8, nil)
	}

	code := m.Run()
	_ = os.RemoveAll(tmp)
	_ = os.RemoveAll(dataDir)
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
	cmd.Env = os.Environ()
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

// checkHandle runs the same tool call through Go and the Blood probe and
// compares the whole ToolResult (or the error text).
func checkHandle(t *testing.T, p *probe, cwd string, tool string, args map[string]any) {
	t.Helper()
	checkHandleOpts(t, p, cwd, tool, args, false)
}

func checkHandleOpts(t *testing.T, p *probe, cwd string, tool string, args map[string]any, sortLines bool) {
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
		return
	}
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
	if sortLines {
		goValue = normalizeLineOrder(goValue)
		bloodValue = normalizeLineOrder(bloodValue)
	}
	if !reflect.DeepEqual(goValue, bloodValue) {
		t.Fatalf("result differs\ngo:    %#v\nblood: %#v", goValue, bloodValue)
	}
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
