//go:build parityblood

package cavestorage

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var builtBloodProbe string

func findBlood() (string, error) {
	if blood := os.Getenv("BLOOD_BIN"); blood != "" {
		if _, err := os.Stat(blood); err != nil {
			return "", fmt.Errorf("BLOOD_BIN %q: %w", blood, err)
		}
		return blood, nil
	}
	if p, err := exec.LookPath("blood"); err == nil {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		p := filepath.Join(home, ".local", "blood", "blood")
		if _, statErr := os.Stat(p); statErr == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("blood binary not found (set BLOOD_BIN, put blood on PATH, or install in $HOME/.local/blood/blood)")
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", "..", ".."))
}

func buildBloodProbe(t *testing.T) string {
	t.Helper()
	return builtBloodProbe
}

type testState struct {
	root   string
	home   string
	data   string
	claude string
}

func newState(t *testing.T) *testState {
	t.Helper()
	root, err := os.MkdirTemp("", "cave-storage-state-*")
	if err != nil {
		t.Fatalf("mkdtemp: %v", err)
	}
	st := &testState{
		root:   root,
		home:   filepath.Join(root, "home"),
		data:   filepath.Join(root, "data"),
		claude: filepath.Join(root, "claude"),
	}
	for _, d := range []string{st.home, st.claude} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			os.RemoveAll(root)
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	return st
}

func (s *testState) dbPath() string { return filepath.Join(s.data, "cave-tools.db") }

func (s *testState) env() []string {
	var env []string
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		switch key {
		case "HOME", "CAVE_TOOLS_DATA_DIR", "CLAUDE_CONFIG_DIR", "CAVE_TOOLS_DAEMON":
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"HOME="+s.home,
		"CAVE_TOOLS_DATA_DIR="+s.data,
		"CLAUDE_CONFIG_DIR="+s.claude,
		"CAVE_TOOLS_DAEMON=0",
	)
}

func (s *testState) baseArgs() map[string]any {
	return map[string]any{
		"home":      s.home,
		"dataDir":   s.data,
		"claudeDir": s.claude,
	}
}

type probeEnvelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

type probeCallError struct{ msg string }

func (e *probeCallError) Error() string { return e.msg }

type probeClient struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	errLog string
}

func startProbe(t *testing.T) *probeClient {
	t.Helper()
	bin := buildBloodProbe(t)
	st := newState(t)
	errFile := filepath.Join(st.root, "probe-stderr.log")
	ef, err := os.Create(errFile)
	if err != nil {
		t.Fatalf("create stderr file: %v", err)
	}
	cmd := exec.Command(bin)
	cmd.Env = st.env()
	cmd.Stderr = ef
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = ef.Close()
		t.Fatalf("stdin pipe: %v", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = ef.Close()
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		_ = ef.Close()
		t.Fatalf("start probe: %v", err)
	}
	pc := &probeClient{t: t, cmd: cmd, stdin: stdin, stdout: bufio.NewReaderSize(stdoutPipe, 256*1024), errLog: errFile}
	t.Cleanup(func() {
		_ = pc.stdin.Close()
		if pc.cmd.Process != nil && pc.cmd.ProcessState == nil {
			_ = pc.cmd.Process.Kill()
		}
		_ = pc.cmd.Wait()
		_ = ef.Close()
	})
	return pc
}

func (p *probeClient) stderrText() string {
	b, _ := os.ReadFile(p.errLog)
	return string(b)
}

func (p *probeClient) callRaw(fn string, args map[string]any) (probeEnvelope, error) {
	if args == nil {
		args = map[string]any{}
	}
	payload, err := json.Marshal(map[string]any{"fn": fn, "args": args})
	if err != nil {
		return probeEnvelope{}, err
	}
	payload = append(payload, '\n')
	if _, err := p.stdin.Write(payload); err != nil {
		return probeEnvelope{}, fmt.Errorf("write probe request %s: %w (stderr=%s)", fn, err, p.stderrText())
	}
	line, err := p.stdout.ReadBytes('\n')
	if err != nil {
		return probeEnvelope{}, fmt.Errorf("read probe response for %s: %w (stderr=%s)", fn, err, p.stderrText())
	}
	var env probeEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		return probeEnvelope{}, fmt.Errorf("decode probe envelope for %s: %w: %s", fn, err, string(line))
	}
	return env, nil
}

func (p *probeClient) call(fn string, args map[string]any, out any) error {
	env, err := p.callRaw(fn, args)
	if err != nil {
		return err
	}
	if !env.OK {
		return &probeCallError{msg: env.Error}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return fmt.Errorf("unmarshal result for %s (%s): %w", fn, string(env.Result), err)
	}
	return nil
}

func mustProbe(t *testing.T, pc *probeClient, fn string, args map[string]any, out any) {
	t.Helper()
	if err := pc.call(fn, args, out); err != nil {
		t.Fatalf("probe %s failed: %v (args keys=%v)", fn, err, keysOf(args))
	}
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
