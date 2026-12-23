//go:build parityblood

package delivery

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	bloodProbeBin string
	goBridgeBin   string
	baseRootDir   string
	sharedBlood   *dlProc
	sharedGo      *dlProc
)

type dlProc struct {
	label  string
	prefix string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string
	stderr *dlBuf
	done   chan error
	mu     sync.Mutex
	closed bool
}

type dlBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *dlBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *dlBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func findBloodTool() (string, error) {
	if v := os.Getenv("BLOOD_BIN"); v != "" {
		if _, err := os.Stat(v); err != nil {
			return "", err
		}
		return v, nil
	}
	if p, err := exec.LookPath("blood"); err == nil {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	cand := filepath.Join(home, ".local", "blood", "blood")
	if _, err := os.Stat(cand); err != nil {
		return "", fmt.Errorf("blood not found at %s (set BLOOD_BIN)", cand)
	}
	return cand, nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func cleanEnv() []string {
	blocked := map[string]bool{
		"OPENCODE": true, "OPENCODE_CONFIG_DIR": true, "OPENCODE_DB": true, "OPENCODE_DB_PATH": true,
		"CODEX_HOME": true, "CODEX_THREAD_ID": true, "CODEX_SANDBOX": true, "CODEX_CI": true,
		"CURSOR_TASK_ID": true, "CURSOR_AGENT": true, "CURSOR_SESSION_ID": true, "CURSOR_TRACE_ID": true,
		"CLAUDECODE": true, "CLAUDE_CODE_ENTRYPOINT": true, "CLAUDE_CODE_SESSION_ID": true, "CLAUDE_CODE_SUBAGENT": true,
	}
	out := make([]string, 0, len(os.Environ())+8)
	for _, kv := range os.Environ() {
		k := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k = kv[:i]
		}
		if blocked[k] {
			continue
		}
		if strings.HasPrefix(k, "CAVE_TOOLS_JOB_") || strings.HasPrefix(k, "DELIVERY_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func sandboxEnv(root string) []string {
	for _, sub := range []string{"home", "data", "claude", "run", "tmp"} {
		_ = os.MkdirAll(filepath.Join(root, sub), 0o700)
	}
	env := cleanEnv()
	env = append(env,
		"HOME="+filepath.Join(root, "home"),
		"CAVE_TOOLS_DATA_DIR="+filepath.Join(root, "data"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(root, "claude"),
		"XDG_RUNTIME_DIR="+filepath.Join(root, "run"),
		"TMPDIR="+filepath.Join(root, "tmp"),
		"CAVE_TOOLS_DAEMON=0",
		"CAVE_TOOLS_PROFILE=full",
		"CAVE_TOOLS_METRICS=off",
		"CAVE_TOOLS_ERROR_LOG=0",
		"CAVE_TOOLS_TASKS=1",
	)
	return env
}

func startProc(label, prefix, bin string, args []string, env []string, dir string) *dlProc {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		panic(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		panic(err)
	}
	eb := &dlBuf{}
	cmd.Stderr = eb
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	p := &dlProc{label: label, prefix: prefix, cmd: cmd, stdin: in, lines: make(chan string, 512), stderr: eb, done: make(chan error, 1)}
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64*1024), 64*1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if prefix != "" {
				if !strings.HasPrefix(line, prefix) {
					continue
				}
				line = strings.TrimPrefix(line, prefix)
			}
			p.lines <- line
		}
		close(p.lines)
	}()
	go func() { p.done <- cmd.Wait() }()
	return p
}

func (p *dlProc) close() {
	if p == nil || p.closed {
		return
	}
	p.closed = true
	_ = p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

type dlResp struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func (p *dlProc) call(t *testing.T, fn string, args map[string]any) (dlResp, error) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if args == nil {
		args = map[string]any{}
	}
	payload := map[string]any{"fn": fn, "args": args}
	raw, err := json.Marshal(payload)
	if err != nil {
		return dlResp{}, err
	}
	if _, err := p.stdin.Write(append(raw, '\n')); err != nil {
		return dlResp{}, fmt.Errorf("%s write: %w stderr=%q", p.label, err, p.stderr.String())
	}
	select {
	case line, ok := <-p.lines:
		if !ok {
			return dlResp{}, fmt.Errorf("%s closed; stderr=%q", p.label, p.stderr.String())
		}
		var r dlResp
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return dlResp{}, fmt.Errorf("%s bad response %q: %w", p.label, line, err)
		}
		return r, nil
	case <-time.After(60 * time.Second):
		return dlResp{}, fmt.Errorf("%s timeout on %s; stderr=%q", p.label, fn, p.stderr.String())
	}
}

func mustCall(t *testing.T, p *dlProc, fn string, args map[string]any) json.RawMessage {
	t.Helper()
	r, err := p.call(t, fn, args)
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK {
		t.Fatalf("%s %s failed: %s", p.label, fn, r.Error)
	}
	return r.Result
}

func TestMain(m *testing.M) {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "getwd:", err)
		os.Exit(1)
	}
	repoRoot, err := filepath.Abs(filepath.Join(wd, "..", "..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "repoRoot:", err)
		os.Exit(1)
	}
	root, err := os.MkdirTemp("", "delivery-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mktemp:", err)
		os.Exit(1)
	}
	baseRootDir = root
	bloodTool, err := findBloodTool()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	binDir := filepath.Join(root, "bin")
	_ = os.MkdirAll(binDir, 0o755)
	bloodProbeBin = filepath.Join(binDir, "delivery-probe")
	build := exec.Command(bloodTool, "build", "probes/delivery.blood", "-o", bloodProbeBin)
	build.Dir = filepath.Join(repoRoot, "blood", "cave")
	build.Env = append(cleanEnv(), "CAVE_TOOLS_DAEMON=0")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probes/delivery.blood failed: %v\n%s\n", err, out)
		os.RemoveAll(root)
		os.Exit(1)
	}
	modCopy := filepath.Join(root, "repo", "go")
	if err := copyDir(filepath.Join(repoRoot, "go"), modCopy); err != nil {
		fmt.Fprintln(os.Stderr, "copy go module:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	bridgeSrc, err := os.ReadFile("bridge_helper.go.txt")
	if err != nil {
		fmt.Fprintln(os.Stderr, "read bridge:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(modCopy, "internal", "server", "zz_delivery_bridge_test.go"), bridgeSrc, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write bridge:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	goBridgeBin = filepath.Join(binDir, "bridge.test")
	goBuild := exec.Command("go", "test", "-c", "-tags", "parityblood", "-o", goBridgeBin, "./internal/server")
	goBuild.Dir = modCopy
	goBuild.Env = append(cleanEnv(), "CAVE_TOOLS_DAEMON=0")
	if out, err := goBuild.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "go test -c bridge failed: %v\n%s\n", err, out)
		os.RemoveAll(root)
		os.Exit(1)
	}

	sharedEnv := sandboxEnv(filepath.Join(root, "shared"))
	sharedBlood = startProc("blood", "", bloodProbeBin, nil, sharedEnv, filepath.Join(root, "shared"))
	sharedGo = startProc("go", "@@", goBridgeBin, []string{"-test.run=^TestDeliveryBridge$", "-test.timeout=20m"}, sharedEnv, modCopy)

	code := m.Run()
	sharedBlood.close()
	sharedGo.close()
	os.RemoveAll(root)
	os.Exit(code)
}

func tempSandbox(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp(baseRootDir, "sb-")
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"home", "data", "claude", "run", "tmp"} {
		_ = os.MkdirAll(filepath.Join(root, sub), 0o700)
	}
	return root
}

func jsonUnmarshal(t *testing.T, raw []byte, v interface{}) error {
	t.Helper()
	return json.Unmarshal(raw, v)
}
