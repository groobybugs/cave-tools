//go:build parityblood

// Package bashparity proves the Blood port of the bash tool against the Go
// reference: blood/cave/probes/bash.blood is built and fed JSON lines, and
// each reply is compared with the real Go function on the same input.
package bashparity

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
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/bash"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

var (
	probeBin  string
	probeEnv  []string
	buildRoot string
	dataDir   string
)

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
	return filepath.Join(home, ".local", "blood", "blood"), nil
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
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	var err error
	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	bloodBin, err := findBlood()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	buildRoot, err = os.MkdirTemp("", "bash-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(buildRoot)

	probeBin = filepath.Join(buildRoot, "bash-probe")
	build := exec.Command(bloodBin, "build", "probes/bash.blood", "-o", probeBin)
	build.Dir = filepath.Join(root, "blood", "cave")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probe: %v\n%s", err, out)
		return 1
	}

	homeDir := filepath.Join(buildRoot, "home")
	dataDir = filepath.Join(buildRoot, "data")
	claudeDir := filepath.Join(buildRoot, "claude")
	for _, dir := range []string{homeDir, dataDir, claudeDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	_ = os.Setenv("HOME", homeDir)
	_ = os.Setenv("CAVE_TOOLS_DATA_DIR", dataDir)
	_ = os.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	_ = os.Setenv("CAVE_TOOLS_DAEMON", "0")
	probeEnv = os.Environ()

	code := m.Run()
	compression.FlushStats()
	compression.ResetStats(context.Background())
	return code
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

func startProbe(t testing.TB, extraEnv ...string) *probe {
	t.Helper()
	envMap := processEnv()
	for _, entry := range extraEnv {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			envMap[key] = value
		}
	}
	env := make([]string, 0, len(envMap))
	for key, value := range envMap {
		env = append(env, key+"="+value)
	}
	cmd := exec.Command(probeBin)
	cmd.Env = env
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 0, 1<<20), 128<<20)
	p := &probe{cmd: cmd, in: in, out: scanner}
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return p
}

func (p *probe) call(t testing.TB, request map[string]any) probeReply {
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

func ctxJSON(cwd string, env map[string]string, extra map[string]any) map[string]any {
	out := map[string]any{
		"cwd":        cwd,
		"env":        env,
		"session_id": "parity",
		"client_id":  "local",
		"has_call":   true,
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func callGo(t *testing.T, ctxSpec map[string]any, args map[string]any) (types.ToolResult, error) {
	t.Helper()
	call := &rt.CallContext{
		SessionID: "parity",
		Cwd:       ctxSpec["cwd"].(string),
		Env:       ctxSpec["env"].(map[string]string),
		ClientID:  "local",
	}
	if s, ok := ctxSpec["session_id"].(string); ok {
		call.SessionID = s
	}
	var result types.ToolResult
	var handlerErr error
	rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
		result, handlerErr = bash.Tool.Handler(ctx, args)
		return struct{}{}
	})
	return result, handlerErr
}

func decodeArgs(t testing.TB, raw string) map[string]any {
	t.Helper()
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatalf("decode args %s: %v", raw, err)
	}
	return args
}

func compareJSON(t *testing.T, want, got any) {
	t.Helper()
	if !reflect.DeepEqual(want, got) {
		wantJSON, _ := json.MarshalIndent(want, "", "  ")
		gotJSON, _ := json.MarshalIndent(got, "", "  ")
		t.Fatalf("result differs\ngo:\n%s\nblood:\n%s", wantJSON, gotJSON)
	}
}

func renderGoResult(t *testing.T, result types.ToolResult, err error) any {
	t.Helper()
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func probeHandleReply(t *testing.T, p *probe, ctxSpec map[string]any, args map[string]any) any {
	t.Helper()
	reply := p.call(t, map[string]any{"fn": "handle", "ctx": ctxSpec, "args": args})
	if !reply.OK {
		t.Fatalf("probe failed: %s", reply.Error)
	}
	var value any
	if err := json.Unmarshal(reply.Result, &value); err != nil {
		t.Fatalf("decode probe result %s: %v", reply.Result, err)
	}
	return value
}

func checkHandle(t *testing.T, p *probe, cwd string, env map[string]string, args map[string]any) {
	t.Helper()
	ctxSpec := ctxJSON(cwd, env, nil)
	result, err := callGo(t, ctxSpec, args)
	want := renderGoResult(t, result, err)
	got := probeHandleReply(t, p, ctxSpec, args)
	compareJSON(t, want, got)
}

func checkHandleRaw(t *testing.T, p *probe, ctxSpec map[string]any, args map[string]any) (types.ToolResult, error, any) {
	t.Helper()
	result, err := callGo(t, ctxSpec, args)
	want := renderGoResult(t, result, err)
	got := probeHandleReply(t, p, ctxSpec, args)
	compareJSON(t, want, got)
	return result, err, got
}
