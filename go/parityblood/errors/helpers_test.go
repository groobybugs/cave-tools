//go:build parityblood

package errorsparity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	repoRoot     string
	bloodTool    string
	probeBin     string
	buildRoot    string
	baseProbeEnv map[string]string
	goTempHome   string
	goTempData   string
	goTempClaude string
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
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "getwd:", err)
		os.Exit(1)
	}
	repoRoot = filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	caveDir := filepath.Join(repoRoot, "blood", "cave")
	bloodTool = findBloodTool()

	var mkErr error
	buildRoot, mkErr = os.MkdirTemp("", "blood-errors-parity-")
	if mkErr != nil {
		fmt.Fprintln(os.Stderr, "mkdtemp:", mkErr)
		os.Exit(1)
	}
	cleanup := func() { _ = os.RemoveAll(buildRoot) }

	pkgDir := filepath.Join(buildRoot, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir pkg:", err)
		cleanup()
		os.Exit(1)
	}
	for _, pair := range [][2]string{
		{filepath.Join(pkgDir, "src"), filepath.Join(caveDir, "src")},
		{filepath.Join(pkgDir, "probes"), filepath.Join(caveDir, "probes")},
	} {
		if err := copyDir(pair[0], pair[1]); err != nil {
			fmt.Fprintln(os.Stderr, "copy:", err)
			cleanup()
			os.Exit(1)
		}
	}
	for _, name := range []string{"package.lock", "package.blood"} {
		data, err := os.ReadFile(filepath.Join(caveDir, name))
		if err != nil {
			fmt.Fprintln(os.Stderr, "read", name, err)
			cleanup()
			os.Exit(1)
		}
		if err := os.WriteFile(filepath.Join(pkgDir, name), data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "write", name, err)
			cleanup()
			os.Exit(1)
		}
	}

	probeBin = filepath.Join(buildRoot, "errors-probe")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	fetch := exec.CommandContext(ctx, bloodTool, "pkg", "fetch")
	fetch.Dir = pkgDir
	if fetchOut, fetchErr := fetch.CombinedOutput(); fetchErr != nil {
		cancel()
		fmt.Fprintf(os.Stderr, "blood pkg fetch failed: %v\n%s\n", fetchErr, fetchOut)
		cleanup()
		os.Exit(1)
	}
	cmd := exec.CommandContext(ctx, bloodTool, "build", "probes/errors.blood", "-o", probeBin)
	cmd.Dir = pkgDir
	out, buildErr := cmd.CombinedOutput()
	cancel()
	if buildErr != nil {
		fmt.Fprintf(os.Stderr, "blood build probes/errors.blood failed: %v\n%s\n", buildErr, out)
		cleanup()
		os.Exit(1)
	}

	goTempHome = filepath.Join(buildRoot, "home")
	goTempData = filepath.Join(buildRoot, "data")
	goTempClaude = filepath.Join(buildRoot, "claude")
	for _, d := range []string{goTempHome, goTempData, goTempClaude} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "mkdir state dir:", err)
			cleanup()
			os.Exit(1)
		}
	}

	// The Go process must also never inherit the developer's real cave-tools or
	// Orca environment.
	for _, kv := range os.Environ() {
		k := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k = kv[:i]
		}
		if k == "HOME" || k == "CLAUDE_CONFIG_DIR" || strings.HasPrefix(k, "CAVE_TOOLS_") || strings.HasPrefix(k, "ORCA_") {
			_ = os.Unsetenv(k)
		}
	}
	_ = os.Setenv("HOME", goTempHome)
	_ = os.Setenv("CAVE_TOOLS_DATA_DIR", goTempData)
	_ = os.Setenv("CLAUDE_CONFIG_DIR", goTempClaude)
	_ = os.Setenv("CAVE_TOOLS_DAEMON", "0")

	baseProbeEnv = map[string]string{}
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if k == "HOME" || k == "CLAUDE_CONFIG_DIR" || strings.HasPrefix(k, "CAVE_TOOLS_") || strings.HasPrefix(k, "ORCA_") {
			continue
		}
		baseProbeEnv[k] = v
	}
	baseProbeEnv["HOME"] = goTempHome
	baseProbeEnv["CAVE_TOOLS_DATA_DIR"] = goTempData
	baseProbeEnv["CLAUDE_CONFIG_DIR"] = goTempClaude
	baseProbeEnv["CAVE_TOOLS_DAEMON"] = "0"

	code := m.Run()
	cleanup()
	os.Exit(code)
}

type probeReply struct {
	OK     bool            `json:"ok"`
	Error  string          `json:"error"`
	Value  json.RawMessage `json:"value"`
	Result json.RawMessage `json:"result"`
}

type probeRequest struct {
	Fn   string         `json:"fn"`
	Args map[string]any `json:"args"`
}

func req(fn string, args map[string]any) probeRequest {
	if args == nil {
		args = map[string]any{}
	}
	return probeRequest{Fn: fn, Args: args}
}

func envMapToSlice(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

func runProbeLinesEnv(t *testing.T, reqs []probeRequest, extraEnv map[string]string) []probeReply {
	t.Helper()
	if len(reqs) == 0 {
		return nil
	}
	env := make(map[string]string, len(baseProbeEnv)+len(extraEnv))
	for k, v := range baseProbeEnv {
		env[k] = v
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	envObj := make(map[string]any, len(env))
	for k, v := range env {
		envObj[k] = v
	}
	all := make([]probeRequest, 0, len(reqs)+1)
	all = append(all, req("set_env", map[string]any{"env": envObj}))
	all = append(all, reqs...)
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	enc.SetEscapeHTML(false)
	for _, r := range all {
		if err := enc.Encode(r); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probeBin)
	cmd.Env = envMapToSlice(env)
	cmd.Stdin = bytes.NewReader(in.Bytes())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		t.Fatalf("probe failed: %v\nstderr: %s\nstdout: %.1000s", err, stderr.String(), stdout.String())
	}
	if ctx.Err() != nil {
		t.Fatalf("probe timed out")
	}
	trimmed := bytes.TrimSuffix(stdout.Bytes(), []byte("\n"))
	lines := bytes.Split(trimmed, []byte("\n"))
	if len(lines) != len(all) {
		t.Fatalf("probe produced %d reply lines, want %d", len(lines), len(all))
	}
	replies := make([]probeReply, len(lines))
	for i := range lines {
		if err := json.Unmarshal(lines[i], &replies[i]); err != nil {
			t.Fatalf("decode reply %d: %v", i, err)
		}
		if !replies[i].OK {
			t.Fatalf("probe request %d (%s) failed: %s", i, all[i].Fn, replies[i].Error)
		}
	}
	return replies[1:]
}

func runProbeLines(t *testing.T, reqs []probeRequest) []probeReply {
	t.Helper()
	return runProbeLinesEnv(t, reqs, nil)
}

func runProbe(t *testing.T, fn string, args map[string]any) probeReply {
	t.Helper()
	return runProbeLines(t, []probeRequest{req(fn, args)})[0]
}

func runProbeEnv(t *testing.T, fn string, args map[string]any, extraEnv map[string]string) probeReply {
	t.Helper()
	return runProbeLinesEnv(t, []probeRequest{req(fn, args)}, extraEnv)[0]
}

func mustResult[T any](t *testing.T, r probeReply) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(r.Result, &out); err != nil {
		t.Fatalf("decode result (%s): %v", string(r.Result), err)
	}
	return out
}

func mustStr(t *testing.T, r probeReply) string {
	t.Helper()
	return mustResult[string](t, r)
}

func mustOptStr(t *testing.T, r probeReply) *string {
	t.Helper()
	return mustResult[*string](t, r)
}

func mustOptI64(t *testing.T, r probeReply) *int64 {
	t.Helper()
	return mustResult[*int64](t, r)
}

func mustBool(t *testing.T, r probeReply) bool {
	t.Helper()
	return mustResult[bool](t, r)
}

func mustI64(t *testing.T, r probeReply) int64 {
	t.Helper()
	return mustResult[int64](t, r)
}

func ptrI64(v int64) *int64   { return &v }
func ptrStr(v string) *string { return &v }

// isolateEnv creates a fresh data dir for one test and points both the Go
// process and the Blood probe at it.
func isolateEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	data := filepath.Join(dir, "data")
	claude := filepath.Join(dir, "claude")
	for _, d := range []string{home, data, claude} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("CAVE_TOOLS_DATA_DIR", data)
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	return data
}

func envForDir(dir string) map[string]string {
	return map[string]string{
		"CAVE_TOOLS_DATA_DIR": dir,
	}
}

type probeSession struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr bytes.Buffer
}

func startProbeSession(t *testing.T, extraEnv map[string]string) *probeSession {
	t.Helper()
	env := make(map[string]string, len(baseProbeEnv)+len(extraEnv))
	for k, v := range baseProbeEnv {
		env[k] = v
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	cmd := exec.Command(probeBin)
	cmd.Env = envMapToSlice(env)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	sess := &probeSession{t: t, cmd: cmd, stdin: stdin, stdout: bufio.NewReaderSize(stdout, 1024*1024)}
	cmd.Stderr = &sess.stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start probe session: %v", err)
	}
	t.Cleanup(func() {
		sess.close()
		if sess.stderr.Len() > 0 {
			t.Logf("probe session stderr: %s", sess.stderr.String())
		}
	})
	envObj := make(map[string]any, len(env))
	for k, v := range env {
		envObj[k] = v
	}
	_ = sess.call("set_env", map[string]any{"env": envObj})
	return sess
}

func (s *probeSession) call(fn string, args map[string]any) probeReply {
	s.t.Helper()
	line, err := json.Marshal(req(fn, args))
	if err != nil {
		s.t.Fatalf("marshal request: %v", err)
	}
	line = append(line, '\n')
	if _, err := s.stdin.Write(line); err != nil {
		s.t.Fatalf("write probe request: %v (stderr: %s)", err, s.stderr.String())
	}
	replyLine, err := s.stdout.ReadBytes('\n')
	if err != nil {
		s.t.Fatalf("read probe reply: %v (stderr: %s)", err, s.stderr.String())
	}
	var reply probeReply
	if err := json.Unmarshal(replyLine, &reply); err != nil {
		s.t.Fatalf("decode probe reply: %v (%s)", err, replyLine)
	}
	if !reply.OK {
		s.t.Fatalf("probe request %s failed: %s", fn, reply.Error)
	}
	return reply
}

func (s *probeSession) close() {
	if s.stdin != nil {
		_ = s.stdin.Close()
		s.stdin = nil
		_ = s.cmd.Wait()
	}
}
