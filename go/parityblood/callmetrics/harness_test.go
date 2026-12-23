//go:build parityblood

package callmetrics

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var (
	bloodProbeBin  string
	goBridgeBin    string
	goBridgeDir    string
	goBridgeTmpDir string
	baseRootDir    string
	basePathEnv    string
	bloodBinPath   string
	sharedBlood    *procClient
	sharedGo       *procClient
)

type procClient struct {
	name   string
	prefix string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string
	doneCh chan error
	stderr *lockedBuffer

	mu sync.Mutex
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

func copyDirTree(src, dst string) error {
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
		switch {
		case info.IsDir():
			return os.MkdirAll(target, 0o755)
		case info.Mode()&os.ModeSymlink != 0:
			ln, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(ln, target)
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			return os.WriteFile(target, data, 0o644)
		}
		return nil
	})
}

func cleanBuildEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "CAVE_TOOLS_DAEMON=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "CAVE_TOOLS_DAEMON=0")
}

func TestMain(m *testing.M) {
	code := runTestMain(m)
	os.Exit(code)
}

func runTestMain(m *testing.M) int {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "getwd:", err)
		return 1
	}
	repoRoot, err := filepath.Abs(filepath.Join(wd, "..", "..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "repoRoot:", err)
		return 1
	}
	basePathEnv = os.Getenv("PATH")
	if basePathEnv == "" {
		basePathEnv = "/usr/bin:/bin"
	}
	bloodTool, err := findBloodTool()
	if err != nil {
		fmt.Fprintln(os.Stderr, "find blood:", err)
		return 1
	}
	bloodBinPath = bloodTool

	root, err := os.MkdirTemp("", "cm-p-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdirtemp:", err)
		return 1
	}
	baseRootDir = root
	defer os.RemoveAll(root)

	// Temp copy of go/ module and package.json, with generated test-only bridge file.
	modCopy := filepath.Join(root, "repo", "go")
	if err := copyDirTree(filepath.Join(repoRoot, "go"), modCopy); err != nil {
		fmt.Fprintln(os.Stderr, "copy go module:", err)
		return 1
	}
	pkgJSON, err := os.ReadFile(filepath.Join(repoRoot, "package.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read package.json:", err)
		return 1
	}
	if err := os.WriteFile(filepath.Join(root, "repo", "package.json"), pkgJSON, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write package.json:", err)
		return 1
	}
	bridgeSrc, err := os.ReadFile("bridge_helper.go.txt")
	if err != nil {
		fmt.Fprintln(os.Stderr, "read bridge_helper.go.txt:", err)
		return 1
	}
	helperPath := filepath.Join(modCopy, "internal", "server", "zz_parityblood_bridge_test.go")
	if err := os.WriteFile(helperPath, bridgeSrc, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write bridge helper:", err)
		return 1
	}

	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir bin:", err)
		return 1
	}
	bloodProbeBin = filepath.Join(binDir, "callmetrics-probe")

	buildCtxTimeout := 6 * time.Minute
	{
		cmd := exec.Command(bloodTool, "build", "probes/callmetrics.blood", "-o", bloodProbeBin)
		cmd.Dir = filepath.Join(repoRoot, "blood", "cave")
		cmd.Env = cleanBuildEnv()
		out, err := runCmdTimeout(cmd, buildCtxTimeout)
		if err != nil {
			fmt.Fprintf(os.Stderr, "blood build probe failed: %v\n%s\n", err, out)
			return 1
		}
	}

	goBridgeBin = filepath.Join(binDir, "server-bridge.test")
	{
		goTool, err := exec.LookPath("go")
		if err != nil {
			goTool = filepath.Join(os.Getenv("GOROOT"), "bin", "go")
		}
		cmd := exec.Command(goTool, "test", "-c", "-tags", "parityblood", "-o", goBridgeBin, "./internal/server")
		cmd.Dir = modCopy
		cmd.Env = cleanBuildEnv()
		out, err := runCmdTimeout(cmd, 8*time.Minute)
		if err != nil {
			fmt.Fprintf(os.Stderr, "go test -c bridge failed: %v\n%s\n", err, out)
			return 1
		}
	}
	goBridgeDir = filepath.Join(modCopy, "internal", "server")

	// Bridge test process CWD is internal/server so ../../../package.json resolves.
	bridgeBase := filepath.Join(root, "bridge-base")
	baseBridgeEnv, err := makeSandboxEnvMap(bridgeBase, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sandbox bridge env:", err)
		return 1
	}
	goBridgeTmpDir = baseBridgeEnv["TMPDIR"]

	goClient, err := startProcClient("go-bridge", goBridgeBin, []string{"-test.run=^TestParityBloodBridge$", "-test.timeout=20m"}, "@@", envMapToSlice(baseBridgeEnv), goBridgeDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start go bridge:", err)
		return 1
	}
	sharedGo = goClient
	defer goClient.close()

	bloodBase := filepath.Join(root, "blood-base")
	baseBloodEnvMap, err := makeSandboxEnvMap(bloodBase, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sandbox blood env:", err)
		return 1
	}
	bloodClient, err := startProcClient("blood-probe", bloodProbeBin, nil, "", envMapToSlice(baseBloodEnvMap), root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start blood probe:", err)
		return 1
	}
	sharedBlood = bloodClient
	defer bloodClient.close()

	return m.Run()
}

func runCmdTimeout(cmd *exec.Cmd, timeout time.Duration) ([]byte, error) {
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		return buf.Bytes(), err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return buf.Bytes(), err
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		return buf.Bytes(), fmt.Errorf("command timed out after %s", timeout)
	}
}

func startProcClient(name, bin string, args []string, prefix string, env []string, dir string) (*procClient, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Dir = dir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderrBuf := &lockedBuffer{}
	cmd.Stderr = stderrBuf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &procClient{
		name:   name,
		prefix: prefix,
		cmd:    cmd,
		stdin:  stdin,
		lines:  make(chan string, 128),
		doneCh: make(chan error, 1),
		stderr: stderrBuf,
	}
	go func() {
		r := bufio.NewReaderSize(stdout, 256*1024)
		for {
			line, err := r.ReadString('\n')
			if len(line) > 0 {
				c.lines <- strings.TrimRight(line, "\r\n")
			}
			if err != nil {
				c.doneCh <- err
				close(c.lines)
				return
			}
		}
	}()
	return c, nil
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (c *procClient) close() {
	if c == nil || c.cmd == nil {
		return
	}
	_ = c.stdin.Close()
	done := make(chan error, 1)
	go func() { done <- c.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = c.cmd.Process.Kill()
		<-done
	}
}

type cmResp struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func (c *procClient) call(fn string, args map[string]any) (cmResp, error) {
	return c.callRawPayload(map[string]any{"fn": fn, "args": args})
}

func (c *procClient) callRawPayload(payload map[string]any) (cmResp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, err := json.Marshal(payload)
	if err != nil {
		return cmResp{}, err
	}
	data = append(data, '\n')
	if _, err := c.stdin.Write(data); err != nil {
		return cmResp{}, fmt.Errorf("%s write: %w", c.name, err)
	}
	deadline := time.After(90 * time.Second)
	for {
		select {
		case line, ok := <-c.lines:
			if !ok {
				select {
				case werr := <-c.doneCh:
					return cmResp{}, fmt.Errorf("%s exited early: %v stderr=%s", c.name, werr, c.stderr.String())
				default:
					return cmResp{}, fmt.Errorf("%s stdout closed stderr=%s", c.name, c.stderr.String())
				}
			}
			if c.prefix == "@@" {
				if !strings.HasPrefix(line, "@@") {
					continue
				}
				line = strings.TrimPrefix(line, "@@")
			} else {
				if !strings.HasPrefix(line, "{") {
					continue
				}
			}
			var resp cmResp
			if err := json.Unmarshal([]byte(line), &resp); err != nil {
				return cmResp{}, fmt.Errorf("%s bad resp json %q: %w", c.name, line, err)
			}
			return resp, nil
		case <-deadline:
			_ = c.cmd.Process.Kill()
			return cmResp{}, fmt.Errorf("%s timed out waiting for response stderr=%s", c.name, c.stderr.String())
		}
	}
}

func callBool(t *testing.T, c *procClient, fn string, args map[string]any) bool {
	t.Helper()
	r, err := c.call(fn, args)
	if err != nil {
		t.Fatalf("%s.%s call error: %v", c.name, fn, err)
	}
	if !r.OK {
		t.Fatalf("%s.%s not ok: %s args=%s", c.name, fn, r.Error, truncJSON(args))
	}
	var b bool
	if err := json.Unmarshal(r.Result, &b); err != nil {
		t.Fatalf("%s.%s decode bool %s: %v", c.name, fn, string(r.Result), err)
	}
	return b
}

func callString(t *testing.T, c *procClient, fn string, args map[string]any) string {
	t.Helper()
	r, err := c.call(fn, args)
	if err != nil {
		t.Fatalf("%s.%s call error: %v", c.name, fn, err)
	}
	if !r.OK {
		t.Fatalf("%s.%s not ok: %s args=%s", c.name, fn, r.Error, truncJSON(args))
	}
	var s string
	if err := json.Unmarshal(r.Result, &s); err != nil {
		t.Fatalf("%s.%s decode string %s: %v", c.name, fn, string(r.Result), err)
	}
	return s
}

func callStrings(t *testing.T, c *procClient, fn string, args map[string]any) []string {
	t.Helper()
	r, err := c.call(fn, args)
	if err != nil {
		t.Fatalf("%s.%s call error: %v", c.name, fn, err)
	}
	if !r.OK {
		t.Fatalf("%s.%s not ok: %s", c.name, fn, r.Error)
	}
	var s []string
	if err := json.Unmarshal(r.Result, &s); err != nil {
		t.Fatalf("%s.%s decode strings %s: %v", c.name, fn, string(r.Result), err)
	}
	if s == nil {
		s = []string{}
	}
	return s
}

func callRawResult(t *testing.T, c *procClient, fn string, args map[string]any) json.RawMessage {
	t.Helper()
	r, err := c.call(fn, args)
	if err != nil {
		t.Fatalf("%s.%s call error: %v", c.name, fn, err)
	}
	if !r.OK {
		t.Fatalf("%s.%s not ok: %s", c.name, fn, r.Error)
	}
	return r.Result
}

func truncJSON(v any) string {
	b, _ := json.Marshal(v)
	if len(b) > 400 {
		return string(b[:200]) + "..." + string(b[len(b)-200:])
	}
	return string(b)
}

func envMapToSlice(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}

var hostSignalEnvKeys = []string{
	"OPENCODE", "OPENCODE_CONFIG_DIR", "OPENCODE_DB", "OPENCODE_DB_PATH",
	"CODEX_HOME", "CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_CI",
	"CURSOR_TASK_ID", "CURSOR_AGENT", "CURSOR_SESSION_ID", "CURSOR_TRACE_ID",
	"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_SUBAGENT",
}

// makeSandboxEnvMap creates an isolated HOME, data, cache, config, claude, runtime socket and tmp dir.
func makeSandboxEnvMap(root string, extra map[string]string) (map[string]string, error) {
	m := map[string]string{
		"PATH":                   basePathEnv,
		"TMPDIR":                 filepath.Join(root, "tmp"),
		"TMP":                    filepath.Join(root, "tmp"),
		"TEMP":                   filepath.Join(root, "tmp"),
		"HOME":                   filepath.Join(root, "home"),
		"CAVE_TOOLS_DATA_DIR":    filepath.Join(root, "data"),
		"XDG_CACHE_HOME":         filepath.Join(root, "cache"),
		"XDG_CONFIG_HOME":        filepath.Join(root, "config"),
		"CLAUDE_CONFIG_DIR":      filepath.Join(root, "claude"),
		"XDG_RUNTIME_DIR":        filepath.Join(root, "run"),
		"CAVE_TOOLS_DAEMON":      "0",
		"CAVE_TOOLS_GO_DIST_DIR": filepath.Join(root, "dist"),
		"CAVE_TOOLS_METRICS":     "",
	}
	for _, d := range m {
		if strings.HasPrefix(d, root+string(filepath.Separator)) {
			if err := os.MkdirAll(d, 0o700); err != nil {
				return nil, err
			}
		}
	}
	for _, hk := range hostSignalEnvKeys {
		m[hk] = ""
	}
	for k, v := range extra {
		if v == "\x00unset" {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	return m, nil
}

func sandboxEnv(t *testing.T, extra map[string]string) map[string]string {
	t.Helper()
	root := t.TempDir()
	m, err := makeSandboxEnvMap(root, extra)
	if err != nil {
		t.Fatalf("sandbox env: %v", err)
	}
	return m
}

func applySandboxToT(t *testing.T, env map[string]string) {
	t.Helper()
	// Clear host signal vars and point process HOME/data dirs at temp dirs for pure Go test calls.
	for k, v := range env {
		t.Setenv(k, v)
	}
}

type fsFixtureOp struct {
	Op      string
	Path    string
	Target  string
	Content []byte
	Mode    uint32
}

func applyFsFixture(t *testing.T, rootDir string, ops []fsFixtureOp) {
	t.Helper()
	for _, op := range ops {
		p := strings.ReplaceAll(op.Path, "$ROOT", rootDir)
		full := p
		if !filepath.IsAbs(full) {
			full = filepath.Join(rootDir, p)
		}
		switch op.Op {
		case "mkdir":
			if err := os.MkdirAll(full, os.FileMode(op.Mode)); err != nil {
				t.Fatalf("fixture mkdir %s: %v", full, err)
			}
			if err := os.Chmod(full, os.FileMode(op.Mode)); err != nil {
				t.Fatalf("fixture chmod dir %s: %v", full, err)
			}
		case "write":
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				t.Fatalf("fixture mkdir parent %s: %v", full, err)
			}
			if err := os.WriteFile(full, op.Content, os.FileMode(op.Mode)); err != nil {
				t.Fatalf("fixture write %s: %v", full, err)
			}
			if err := os.Chmod(full, os.FileMode(op.Mode)); err != nil {
				t.Fatalf("fixture chmod %s: %v", full, err)
			}
		case "symlink":
			target := strings.ReplaceAll(op.Target, "$ROOT", rootDir)
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				t.Fatalf("fixture mkdir parent symlink: %v", err)
			}
			if err := os.Symlink(target, full); err != nil {
				t.Fatalf("fixture symlink %s -> %s: %v", full, target, err)
			}
		case "hardlink":
			target := strings.ReplaceAll(op.Target, "$ROOT", rootDir)
			if !filepath.IsAbs(target) {
				target = filepath.Join(rootDir, target)
			}
			if err := os.Link(target, full); err != nil {
				t.Fatalf("fixture hardlink %s -> %s: %v", full, target, err)
			}
		case "fifo":
			if err := syscall.Mkfifo(full, uint32(op.Mode)); err != nil {
				t.Fatalf("fixture mkfifo %s: %v", full, err)
			}
		case "chmod":
			if err := os.Chmod(full, os.FileMode(op.Mode)); err != nil {
				t.Fatalf("fixture chmod %s: %v", full, err)
			}
		default:
			t.Fatalf("unknown fixture op %q", op.Op)
		}
	}
}

// snapshotDir returns a canonical sorted string of all entries under rootDir (including rootDir itself).
func snapshotDir(t *testing.T, rootDir string) string {
	t.Helper()
	var lines []string
	if _, err := os.Lstat(rootDir); os.IsNotExist(err) {
		return "<absent>"
	}
	err := filepath.WalkDir(rootDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(rootDir, p)
		if err != nil {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		mode := info.Mode()
		kind := "o"
		extra := ""
		switch {
		case mode.IsDir():
			kind = "d"
		case mode.IsRegular():
			kind = "f"
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			extra = fmt.Sprintf("%d:%x", len(data), sum[:])
		case mode&os.ModeSymlink != 0:
			kind = "l"
			ln, err := os.Readlink(p)
			if err != nil {
				return err
			}
			ln = strings.ReplaceAll(ln, rootDir, "$ROOT")
			extra = hex.EncodeToString([]byte(ln))
		}
		lines = append(lines, fmt.Sprintf("%s|%s|%04o|%s", hex.EncodeToString([]byte(rel)), kind, mode.Perm(), extra))
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot walk %s: %v", rootDir, err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
