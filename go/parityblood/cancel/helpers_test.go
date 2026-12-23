//go:build parityblood

package cancelparity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	bloodBin string
	rootTmp  string
)

func findBloodBinary() (string, error) {
	if value := os.Getenv("BLOOD_BIN"); value != "" {
		if _, err := os.Stat(value); err != nil {
			return "", fmt.Errorf("BLOOD_BIN=%q: %w", value, err)
		}
		return value, nil
	}
	if value, err := exec.LookPath("blood"); err == nil {
		return value, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(home, ".local", "blood", "blood")
	if _, err := os.Stat(candidate); err != nil {
		return "", fmt.Errorf("no BLOOD_BIN, no blood in PATH, and %s: %w", candidate, err)
	}
	return candidate, nil
}

func TestMain(m *testing.M) {
	if os.Getenv("PARITY_DURABLE_WORKER") == "1" {
		if len(os.Args) < 7 {
			os.Exit(2)
		}
		content := fmt.Sprintf("job=%s log=%s shell=%s command=%s", os.Args[2], os.Args[3], os.Args[5], os.Args[6])
		if err := os.WriteFile(os.Args[4], []byte(content), 0o666); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	root, err := os.MkdirTemp("", "blood-cancel-parity-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdtemp:", err)
		os.Exit(1)
	}
	rootTmp = root
	blood, err := findBloodBinary()
	if err != nil {
		fmt.Fprintln(os.Stderr, "blood lookup failed:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	binPath := filepath.Join(root, "cancel-probe")
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "repoRoot:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	cmd := exec.Command(blood, "build", "probes/cancel.blood", "-o", binPath)
	cmd.Dir = filepath.Join(repoRoot, "blood", "cave")
	out, err := cmd.CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "blood build probes/cancel.blood failed: %v\n%s\n", err, out)
		os.RemoveAll(root)
		os.Exit(1)
	}
	bloodBin = binPath
	code := m.Run()
	os.RemoveAll(root)
	os.Exit(code)
}

func envSlice(m map[string]string) []string {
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

func isolatedEnv(t *testing.T) (map[string]string, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	data := filepath.Join(dir, "data")
	claude := filepath.Join(dir, "claude")
	for _, d := range []string{home, data, claude} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	process := map[string]string{
		"PATH":                os.Getenv("PATH"),
		"HOME":                home,
		"CAVE_TOOLS_DATA_DIR": data,
		"CLAUDE_CONFIG_DIR":   claude,
		"CAVE_TOOLS_DAEMON":   "0",
	}
	probe := map[string]string{
		"PATH":                os.Getenv("PATH"),
		"TMPDIR":              os.TempDir(),
		"HOME":                home,
		"CAVE_TOOLS_DATA_DIR": data,
		"CLAUDE_CONFIG_DIR":   claude,
		"CAVE_TOOLS_DAEMON":   "0",
	}
	return process, probe
}

func childEnv(process map[string]string) map[string]string {
	return map[string]string{
		"PATH":              process["PATH"],
		"HOME":              process["HOME"],
		"CAVE_TOOLS_DAEMON": "0",
	}
}

type probeResp struct {
	OK     bool            `json:"ok"`
	Error  string          `json:"error"`
	Result json.RawMessage `json:"result"`
}

type probeClient struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	mu     sync.Mutex
}

func newProbeClient(t *testing.T) *probeClient {
	t.Helper()
	_, probeEnv := isolatedEnv(t)
	cmd := exec.Command(bloodBin)
	cmd.Env = envSlice(probeEnv)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start cancel probe: %v", err)
	}
	pc := &probeClient{t: t, cmd: cmd, stdin: stdin, stdout: bufio.NewReaderSize(stdout, 256*1024)}
	t.Cleanup(func() { pc.close() })
	return pc
}

func (pc *probeClient) close() {
	pc.mu.Lock()
	defer pc.mu.Unlock()
	if pc.cmd == nil {
		return
	}
	_ = pc.stdin.Close()
	done := make(chan struct{})
	go func() {
		_ = pc.cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = pc.cmd.Process.Kill()
		<-done
	}
	pc.cmd = nil
}

func req(fn string, args map[string]any) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	return map[string]any{"fn": fn, "args": args}
}

func (pc *probeClient) call(req map[string]any) probeResp {
	pc.t.Helper()
	pc.mu.Lock()
	defer pc.mu.Unlock()
	if pc.cmd == nil {
		pc.t.Fatal("probe client closed")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		pc.t.Fatalf("marshal request: %v", err)
	}
	raw = append(raw, '\n')
	if _, err := pc.stdin.Write(raw); err != nil {
		pc.t.Fatalf("probe write: %v", err)
	}
	type readResult struct {
		line []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		line, err := pc.stdout.ReadBytes('\n')
		ch <- readResult{line, err}
	}()
	var lr readResult
	select {
	case lr = <-ch:
	case <-time.After(60 * time.Second):
		fn := req["fn"]
		pc.t.Fatalf("probe timed out on fn=%v", fn)
	}
	if lr.err != nil {
		pc.t.Fatalf("probe read (%s): %v", string(lr.line), lr.err)
	}
	var pr probeResp
	if err := json.Unmarshal(lr.line, &pr); err != nil {
		pc.t.Fatalf("probe response not JSON (%v): %.500s", err, lr.line)
	}
	return pr
}

func mustResultJSON(t *testing.T, pr probeResp) json.RawMessage {
	t.Helper()
	if !pr.OK {
		t.Fatalf("probe failed: %s", pr.Error)
	}
	return pr.Result
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
