//go:build parityblood

package serverpoolparity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/server"
)

var bloodServerBin string

func TestMain(m *testing.M) {
	if os.Getenv("CAVE_SERVERPOOL_GO_HELPER") == "1" {
		version := os.Getenv("CAVE_MCP_VERSION")
		if version == "" {
			version = "1.2.3"
		}
		if err := server.StartServer(context.Background(), version, os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintf(os.Stderr, "Fatal error: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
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
	dir, err := os.MkdirTemp("", "serverpool-probe-build-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mktemp:", err)
		os.Exit(1)
	}
	outBin := filepath.Join(dir, "serverpool-probe")
	build := exec.Command(blood, "build", "probes/serverpool.blood", "-o", outBin)
	build.Dir = filepath.Join(repoRoot, "blood", "cave")
	if output, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probes/serverpool.blood failed: %v\n%s\n", err, output)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	bloodServerBin = outBin
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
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

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type serverProc struct {
	label  string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string
	stderr *lockedBuffer
	done   chan error
	mu     sync.Mutex
	closed bool
}

func startServer(t *testing.T, label, bin string, args []string, workspace, root, marker string) *serverProc {
	t.Helper()
	skip := map[string]bool{
		"HOME": true, "CLAUDE_CONFIG_DIR": true,
		"CAVE_SERVERPOOL_GO_HELPER": true, "CAVE_MCP_VERSION": true,
		"CAVE_TOOLS_DATA_DIR": true, "CAVE_TOOLS_DAEMON": true,
		"CAVE_TOOLS_TASKS": true, "CAVE_TOOLS_METRICS": true,
		"CAVE_TOOLS_METRICS_DIR": true, "CAVE_TOOLS_ERROR_LOG": true,
		"CAVE_SERVERPOOL_MARKER": true,
		"HTTP_PROXY":             true, "HTTPS_PROXY": true, "ALL_PROXY": true,
		"http_proxy": true, "https_proxy": true, "all_proxy": true,
	}
	env := make([]string, 0, len(os.Environ())+16)
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if !skip[key] {
			env = append(env, kv)
		}
	}
	env = append(env,
		"HOME="+filepath.Join(root, "home"),
		"CAVE_TOOLS_DATA_DIR="+filepath.Join(root, "data"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(root, "claude"),
		"CAVE_TOOLS_DAEMON=0",
		"CAVE_TOOLS_TASKS=0",
		"CAVE_TOOLS_METRICS=off",
		"CAVE_TOOLS_ERROR_LOG=0",
		"CAVE_MCP_VERSION=1.2.3",
		"CAVE_SERVERPOOL_MARKER="+marker,
		"NO_PROXY=*",
		"no_proxy=*",
	)
	for _, sub := range []string{"home", "data", "claude"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", sub, err)
		}
	}
	if label == "go" {
		env = append(env, "CAVE_SERVERPOOL_GO_HELPER=1")
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = workspace
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderrBuf := &lockedBuffer{}
	cmd.Stderr = stderrBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", label, err)
	}
	p := &serverProc{
		label:  label,
		cmd:    cmd,
		stdin:  stdin,
		lines:  make(chan string, 256),
		stderr: stderrBuf,
		done:   make(chan error, 1),
	}
	go func() {
		reader := bufio.NewReaderSize(stdout, 1024*1024)
		for {
			line, err := reader.ReadString('\n')
			if len(line) > 0 {
				line = strings.TrimRight(line, "\r\n")
				if line != "" {
					p.lines <- line
				}
			}
			if err != nil {
				close(p.lines)
				return
			}
		}
	}()
	go func() {
		p.done <- cmd.Wait()
	}()
	t.Cleanup(func() { p.killIfNeeded() })
	return p
}

func (p *serverProc) killIfNeeded() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.mu.Unlock()
	_ = p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(1500 * time.Millisecond):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

func (p *serverProc) sendRaw(raw string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return fmt.Errorf("%s stdin closed", p.label)
	}
	_, err := io.WriteString(p.stdin, raw+"\n")
	return err
}

func (p *serverProc) sendJSON(t *testing.T, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	if err := p.sendRaw(string(raw)); err != nil {
		t.Fatalf("%s send: %v", p.label, err)
	}
}

func (p *serverProc) recvRaw(timeout time.Duration) (string, bool) {
	select {
	case line, ok := <-p.lines:
		return line, ok
	case <-time.After(timeout):
		return "", false
	}
}

func (p *serverProc) recvJSON(t *testing.T, timeout time.Duration) map[string]any {
	t.Helper()
	line, ok := p.recvRaw(timeout)
	if !ok {
		t.Fatalf("%s timed out waiting for response; stderr=%s", p.label, p.stderr.String())
	}
	var msg map[string]any
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("%s invalid JSON line %q: %v", p.label, line, err)
	}
	return msg
}

func (p *serverProc) closeAndWait(t *testing.T, timeout time.Duration) (int, time.Duration, error) {
	t.Helper()
	start := time.Now()
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		_ = p.stdin.Close()
	}
	p.mu.Unlock()
	var err error
	select {
	case err = <-p.done:
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill()
		err = <-p.done
		t.Fatalf("%s did not exit within %s; stderr=%s", p.label, timeout, p.stderr.String())
	}
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	return code, time.Since(start), err
}

func readRSSKB(pid int) int64 {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				v, _ := strconv.ParseInt(fields[1], 10, 64)
				return v
			}
		}
	}
	return 0
}

func sampleRSS(pid int) (stop func() int64) {
	var max int64
	var mu sync.Mutex
	finished := make(chan struct{})
	go func() {
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-finished:
				return
			case <-ticker.C:
				if rss := readRSSKB(pid); rss > 0 {
					mu.Lock()
					if rss > max {
						max = rss
					}
					mu.Unlock()
				}
			}
		}
	}()
	return func() int64 {
		close(finished)
		mu.Lock()
		defer mu.Unlock()
		return max
	}
}

type slowTracker struct {
	mu sync.Mutex
	ch chan string
}

func (s *slowTracker) reset() chan string {
	ch := make(chan string, 32)
	s.mu.Lock()
	s.ch = ch
	s.mu.Unlock()
	return ch
}

func (s *slowTracker) signal(tag string) {
	s.mu.Lock()
	ch := s.ch
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- tag:
		default:
		}
	}
}

func newSlowServer(t *testing.T) (*httptestServer, *slowTracker) {
	t.Helper()
	tracker := &slowTracker{}
	mux := http.NewServeMux()
	mux.HandleFunc("/fast", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = fmt.Fprintf(w, "fast response %s", r.URL.Query().Get("i"))
	})
	mux.HandleFunc("/slow-headers", func(w http.ResponseWriter, r *http.Request) {
		tracker.signal(r.URL.Query().Get("tag"))
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	mux.HandleFunc("/slow-body", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial body"))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		tracker.signal(r.URL.Query().Get("tag"))
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return &httptestServer{server: server, tracker: tracker}, tracker
}

type httptestServer struct {
	server  *httptest.Server
	tracker *slowTracker
}

func (s *httptestServer) URL() string { return s.server.URL }

func setupWorkspace(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	mustWrite := func(rel, content string) {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("readonly/a.txt", "alpha needle\nbeta line\ngamma needle\n")
	mustWrite("readonly/b.md", "# title\nneedle markdown\n")
	mustWrite("readonly/sub/c.txt", "gamma\nneedle deep\n")
	for i := 0; i < 4; i++ {
		mustWrite(fmt.Sprintf("edit-%d.txt", i), fmt.Sprintf("old value %d\nsecond line %d\n", i, i))
	}
}

func snapshotWorkspace(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func canonicalJSON(t *testing.T, raw string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	encoded, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func responseLine(t *testing.T, msg map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

var serverpoolStatsRE = regexp.MustCompile(`\{"serverpool":\{"cancel_keys":(\d+),"progress_entries":(\d+)\}\}`)

func parseServerpoolStats(t *testing.T, stderr string) (int64, int64) {
	t.Helper()
	m := serverpoolStatsRE.FindStringSubmatch(stderr)
	if m == nil {
		t.Fatalf("serverpool stats line missing from stderr: %q", stderr)
	}
	keys, _ := strconv.ParseInt(m[1], 10, 64)
	progress, _ := strconv.ParseInt(m[2], 10, 64)
	return keys, progress
}

func scanMarkerProcesses(marker string) []string {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	needle := []byte("CAVE_SERVERPOOL_MARKER=" + marker)
	found := []string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "environ"))
		if err != nil {
			continue
		}
		if bytes.Contains(data, needle) {
			found = append(found, entry.Name())
		}
	}
	return found
}
