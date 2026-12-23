//go:build parityblood

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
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

var bloodProbeBin string

func TestMain(m *testing.M) {
	if os.Getenv("CAVE_MCP_GO_HELPER") == "1" {
		code := runGoHelperProcess()
		os.Exit(code)
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "getwd:", err)
		os.Exit(1)
	}
	repoRoot := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	blood, err := findBloodTool()
	if err != nil {
		fmt.Fprintln(os.Stderr, "blood toolchain:", err)
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "mcp-probe-build-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mktemp:", err)
		os.Exit(1)
	}
	outBin := filepath.Join(dir, "mcp-probe")
	build := exec.Command(blood, "build", "probes/mcp.blood", "-o", outBin)
	build.Dir = filepath.Join(repoRoot, "blood", "cave")
	if output, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probes/mcp.blood failed: %v\n%s\n", err, output)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	bloodProbeBin = outBin
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func runGoHelperProcess() int {
	if hx := os.Getenv("CAVE_MCP_PRESET_KEY_HEX"); hx != "" {
		key, err := hex.DecodeString(hx)
		if err == nil {
			dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
			jobsDir := filepath.Join(dataDir, "jobs")
			if err := os.MkdirAll(jobsDir, 0o700); err == nil {
				_ = os.WriteFile(filepath.Join(jobsDir, jobTaskKeyFileName), key, 0o600)
				_ = os.Chmod(filepath.Join(jobsDir, jobTaskKeyFileName), 0o600)
			}
		}
	}
	version := os.Getenv("CAVE_MCP_VERSION")
	if version == "" {
		version = "1.2.3"
	}
	if err := runRefServer(context.Background(), version, os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "Fatal error: %v\n", err)
		return 1
	}
	return 0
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
		return "", fmt.Errorf("blood not found")
	}
	return cand, nil
}

type procClient struct {
	label   string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	lines   chan string
	errBuf  *syncBuf
	done    chan error
	writeMu sync.Mutex
	stopped bool
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func controlledEnv(t *testing.T, extra map[string]string) ([]string, string) {
	t.Helper()
	root, err := os.MkdirTemp("", "mcp-parity-env-*")
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"home", "data", "claude"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	skip := map[string]bool{
		"HOME": true, "CAVE_TOOLS_DATA_DIR": true, "CLAUDE_CONFIG_DIR": true, "CAVE_TOOLS_DAEMON": true,
		"CAVE_MCP_GO_HELPER": true, "CAVE_TOOLS_TASKS": true, "CAVE_TOOLS_TASK_AFTER_MS": true,
		"CAVE_MCP_INSTRUCTIONS": true, "CAVE_MCP_CAPABILITIES": true, "CAVE_MCP_FIXED_TIME_NS": true,
		"CAVE_MCP_DETERMINISTIC_IDS": true, "CAVE_MCP_PRESET_KEY_HEX": true, "CAVE_MCP_VERSION": true,
		"MCPGODEBUG": true,
	}
	for k := range extra {
		skip[k] = true
	}
	env := make([]string, 0, len(os.Environ())+len(extra)+8)
	for _, kv := range os.Environ() {
		k := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k = kv[:i]
		}
		if !skip[k] {
			env = append(env, kv)
		}
	}
	env = append(env,
		"HOME="+filepath.Join(root, "home"),
		"CAVE_TOOLS_DATA_DIR="+filepath.Join(root, "data"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(root, "claude"),
		"CAVE_TOOLS_DAEMON=0",
	)
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env, root
}

func startProc(t *testing.T, label, bin string, args []string, extra map[string]string) (*procClient, string) {
	t.Helper()
	env, root := controlledEnv(t, extra)
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	eb := &syncBuf{}
	cmd.Stderr = eb
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pc := &procClient{
		label: label, cmd: cmd, stdin: in, lines: make(chan string, 512),
		errBuf: eb, done: make(chan error, 1),
	}
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1024*1024), 32*1024*1024)
		for sc.Scan() {
			pc.lines <- sc.Text()
		}
		close(pc.lines)
	}()
	go func() {
		pc.done <- cmd.Wait()
	}()
	return pc, root
}

func (c *procClient) writeRaw(b []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	ch := make(chan error, 1)
	go func() {
		_, err := c.stdin.Write(b)
		ch <- err
	}()
	select {
	case err := <-ch:
		return err
	case <-time.After(3 * time.Second):
		return fmt.Errorf("%s write timeout", c.label)
	}
}

func (c *procClient) send(raw string) error {
	return c.writeRaw(append([]byte(raw), '\n'))
}

func (c *procClient) recv(timeout time.Duration) (string, bool) {
	select {
	case s, ok := <-c.lines:
		if !ok {
			return "", false
		}
		return s, true
	case <-time.After(timeout):
		return "", false
	}
}

func (c *procClient) drainAvailable(wait time.Duration) []string {
	out := []string{}
	for {
		s, ok := c.recv(wait)
		if !ok {
			return out
		}
		out = append(out, s)
	}
}

func (c *procClient) closeStdinAndWait(timeout time.Duration) (int, string) {
	_ = c.stdin.Close()
	select {
	case err := <-c.done:
		c.stopped = true
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				code = -1
			}
		}
		return code, c.errBuf.String()
	case <-time.After(timeout):
		_ = c.cmd.Process.Kill()
		<-c.done
		c.stopped = true
		return -999, c.errBuf.String()
	}
}

func (c *procClient) stop() {
	if c.stopped {
		return
	}
	_ = c.stdin.Close()
	select {
	case <-c.done:
		c.stopped = true
		return
	case <-time.After(2 * time.Second):
	}
	_ = c.cmd.Process.Kill()
	<-c.done
	c.stopped = true
}
