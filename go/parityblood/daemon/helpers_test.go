//go:build parityblood

package daemonparity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/daemon"
)

var (
	bloodProbeBin string
	repoRootDir   string
	harnessRoot   string
	shortBase     string
)

func findBloodBinary() (string, error) {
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
	p := filepath.Join(home, ".local", "blood", "blood")
	if _, err := os.Stat(p); err != nil {
		return "", err
	}
	return p, nil
}

func hasDaemonStartArgs(args []string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "daemon" && args[i+1] == "start" {
			return true
		}
	}
	return false
}

func TestMain(m *testing.M) {
	if hasDaemonStartArgs(os.Args[1:]) || os.Getenv("DAEMON_PARITY_ROLE") == "daemon" {
		var err error
		if os.Getenv("CAVE_TOOLS_DAEMON_TOOLSET") == "real" {
			err = daemon.StartDaemon(context.Background(), realToolDefs(), realToolCall)
		} else {
			err = daemon.StartDaemon(context.Background(), fixtureTools(), fixtureCall)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "helper daemon:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("DAEMON_PARITY_ROLE") == "daemon_ctx" {
		runDaemonCtxRole()
		os.Exit(0)
	}
	if os.Getenv("DAEMON_PARITY_ROLE") == "db_seed" {
		runDBSeedRole()
		os.Exit(0)
	}
	if os.Getenv("DAEMON_PARITY_ROLE") == "go_ops" {
		goOpsLoop()
		os.Exit(0)
	}
	if os.Getenv("DAEMON_PARITY_ROLE") == "scenario" {
		specPath := os.Getenv("CAVE_TOOLS_DAEMON_SCENARIO_FILE")
		raw, err := os.ReadFile(specPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "scenario read:", err)
			os.Exit(2)
		}
		var spec map[string]any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&spec); err != nil {
			fmt.Fprintln(os.Stderr, "scenario parse:", err)
			os.Exit(2)
		}
		// Helper mode args must not make a spawned child run scenario mode forever: scenario
		// children spawned via spawnDaemon get "daemon start" args which take precedence.
		res, err := goRunClientScenario(spec)
		if err != nil {
			fmt.Fprintln(os.Stderr, "scenario failed:", err)
			os.Exit(3)
		}
		out, err := json.Marshal(res)
		if err != nil {
			fmt.Fprintln(os.Stderr, "scenario marshal:", err)
			os.Exit(4)
		}
		os.Stdout.Write(out)
		os.Stdout.Write([]byte("\n"))
		os.Exit(0)
	}

	root, err := os.MkdirTemp("", "blood-daemon-parity-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdtemp:", err)
		os.Exit(1)
	}
	harnessRoot = root
	blood, err := findBloodBinary()
	if err != nil {
		fmt.Fprintln(os.Stderr, "find blood:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "repo root:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	repoRootDir = repoRoot
	pkgDir := filepath.Join(repoRoot, "blood", "cave")
	bloodProbeBin = filepath.Join(root, "daemon-probe")
	buildCmd := exec.Command(blood, "build", "probes/daemon.blood", "-o", bloodProbeBin)
	buildCmd.Dir = pkgDir
	bout, err := buildCmd.CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "blood build probes/daemon.blood failed: %v\n%s\n", err, bout)
		os.RemoveAll(root)
		os.Exit(1)
	}

	shortRoot, err := os.MkdirTemp("/tmp", "bd-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "short tmp root:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	shortBase = shortRoot
	os.Chmod(shortRoot, 0o700)

	// Defense in depth: even accidental direct calls in this test process only ever see
	// temporary HOME / data / cache / config / socket directories.
	for _, sub := range []string{"home", "data", "claude", "cache", "config", "runtime", "tmp"} {
		os.MkdirAll(filepath.Join(root, sub), 0o700)
	}
	os.Setenv("HOME", filepath.Join(root, "home"))
	os.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(root, "data"))
	os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude"))
	os.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	os.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "runtime"))
	os.Setenv("TMPDIR", filepath.Join(root, "tmp"))
	os.Setenv("CAVE_TOOLS_DAEMON", "0")

	code := m.Run()
	os.RemoveAll(shortRoot)
	os.RemoveAll(root)
	os.Exit(code)
}

func runDaemonCtxRole() {
	var ctx context.Context
	var cancel context.CancelFunc
	mode := os.Getenv("DAEMON_PARITY_CTX_MODE")
	if mode == "pre" {
		ctx, cancel = context.WithCancel(context.Background())
		cancel()
	} else {
		ms := 200
		fmt.Sscanf(os.Getenv("DAEMON_PARITY_CTX_TIMEOUT_MS"), "%d", &ms)
		ctx, cancel = context.WithTimeout(context.Background(), time.Duration(ms)*time.Millisecond)
	}
	defer cancel()
	err := daemon.StartDaemon(ctx, fixtureTools(), fixtureCall)
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	b, _ := json.Marshal(map[string]any{"err": errStr})
	os.Stdout.Write(b)
	os.Stdout.Write([]byte("\n"))
}

type lockedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func envSliceFromMap(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k, v := range env {
		if v == "\x00unset" {
			continue
		}
		keys = append(keys, k)
	}
	// simple insertion sort to avoid extra import noise (small maps)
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

type isolatedEnv struct {
	Name    string
	Root    string
	Home    string
	Data    string
	Claude  string
	Cache   string
	Config  string
	Tmp     string
	Runtime string
	Proj    string
	Dist    string
	Work    string
	Env     map[string]string
}

func cloneMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func newIsolatedEnv(t *testing.T, name string) *isolatedEnv {
	t.Helper()
	root, err := os.MkdirTemp(shortBase, "e")
	if err != nil {
		t.Fatalf("mkdtemp short env: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	e := &isolatedEnv{
		Name:    name,
		Root:    root,
		Home:    filepath.Join(root, "home"),
		Data:    filepath.Join(root, "data"),
		Claude:  filepath.Join(root, "claude"),
		Cache:   filepath.Join(root, "cache"),
		Config:  filepath.Join(root, "config"),
		Tmp:     filepath.Join(root, "tmp"),
		Runtime: filepath.Join(root, "runtime"),
		Proj:    filepath.Join(root, "proj"),
		Dist:    filepath.Join(root, "proj", "dist"),
		Work:    filepath.Join(root, "work"),
	}
	for _, d := range []string{e.Home, e.Data, e.Claude, e.Cache, e.Config, e.Tmp, e.Runtime, e.Dist, filepath.Join(e.Dist, "sub"), e.Work, filepath.Join(e.Work, "nested", "deep")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	writeFileT(t, filepath.Join(e.Proj, "package.json"), `{"version":"0.1.0"}`)
	writeFileT(t, filepath.Join(e.Dist, "cli.js"), "console.log('cli')\n")
	writeFileT(t, filepath.Join(e.Dist, "a.js"), "console.log(1)\n")
	writeFileT(t, filepath.Join(e.Dist, "sub", "b.js"), "console.log(2)\n")
	writeFileT(t, filepath.Join(e.Dist, "ignored.txt"), "not js\n")
	fixedTime := time.Unix(1700000000, 123456789)
	for _, f := range []string{filepath.Join(e.Dist, "cli.js"), filepath.Join(e.Dist, "a.js"), filepath.Join(e.Dist, "sub", "b.js")} {
		os.Chtimes(f, fixedTime, fixedTime)
	}
	e.Env = map[string]string{
		"HOME":                      e.Home,
		"CAVE_TOOLS_DATA_DIR":       e.Data,
		"CLAUDE_CONFIG_DIR":         e.Claude,
		"XDG_CACHE_HOME":            e.Cache,
		"XDG_CONFIG_HOME":           e.Config,
		"TMPDIR":                    e.Tmp,
		"TMP":                       e.Tmp,
		"TEMP":                      e.Tmp,
		"TEMPDIR":                   e.Tmp,
		"XDG_RUNTIME_DIR":           e.Runtime,
		"CAVE_TOOLS_GO_DIST_DIR":    e.Dist,
		"CAVE_TOOLS_DAEMON":         "0",
		"CAVE_TOOLS_DAEMON_IDLE_MS": "600000",
		"PATH":                      os.Getenv("PATH"),
		"LANG":                      "C",
		"LC_ALL":                    "C",
		"TZ":                        "UTC",
	}
	return e
}

func (e *isolatedEnv) With(extra map[string]string) map[string]string {
	out := cloneMap(e.Env)
	for k, v := range extra {
		if v == "\x00unset" {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

func writeFileT(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

type probeResp struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

type lineProc struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr *lockedBuf
	done   chan struct{}
	mu     sync.Mutex
	callMu sync.Mutex
	werr   error
	closed bool
}

func newLineProc(t *testing.T, bin string, args []string, env map[string]string, dir string) *lineProc {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = envSliceFromMap(env)
	if dir != "" {
		cmd.Dir = dir
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	lb := &lockedBuf{}
	cmd.Stderr = lb
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", bin, err)
	}
	p := &lineProc{
		t:      t,
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewReaderSize(stdout, 1024*1024),
		stderr: lb,
		done:   make(chan struct{}),
	}
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		p.werr = err
		p.mu.Unlock()
		close(p.done)
	}()
	t.Cleanup(func() { p.close() })
	return p
}

func (p *lineProc) close() {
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
		return
	case <-time.After(1500 * time.Millisecond):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

func (p *lineProc) callBatch(reqs []map[string]any) []probeResp {
	p.t.Helper()
	p.callMu.Lock()
	defer p.callMu.Unlock()
	var buf bytes.Buffer
	for _, r := range reqs {
		raw, err := json.Marshal(r)
		if err != nil {
			p.t.Fatalf("marshal req: %v", err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if _, err := p.stdin.Write(buf.Bytes()); err != nil {
		select {
		case <-p.done:
			p.t.Fatalf("probe exited (%v) during write; stderr: %s", p.getErr(), p.stderr.String())
		default:
		}
		p.t.Fatalf("write batch: %v; stderr: %s", err, p.stderr.String())
	}
	out := make([]probeResp, len(reqs))
	for i := 0; i < len(reqs); i++ {
		line, err := readLineBytes(p.stdout)
		if err != nil {
			p.t.Fatalf("read response %d/%d: %v; stderr: %s", i, len(reqs), err, p.stderr.String())
		}
		if err := json.Unmarshal(line, &out[i]); err != nil {
			p.t.Fatalf("bad response line %d (%q): %v", i, truncateStr(string(line), 200), err)
		}
	}
	return out
}

func (p *lineProc) getErr() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.werr
}

func (p *lineProc) call(fn string, args map[string]any) probeResp {
	p.t.Helper()
	r := p.callBatch([]map[string]any{{"fn": fn, "args": args}})
	return r[0]
}

func readLineBytes(r *bufio.Reader) ([]byte, error) {
	var acc []byte
	for {
		part, err := r.ReadSlice('\n')
		acc = append(acc, part...)
		if err == nil {
			return bytes.TrimRight(acc, "\n"), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(acc) > 0 {
			return acc, io.ErrUnexpectedEOF
		}
		return nil, err
	}
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func newBloodProbe(t *testing.T, env map[string]string) *lineProc {
	return newLineProc(t, bloodProbeBin, nil, env, "")
}

func newBloodProbeInDir(t *testing.T, env map[string]string, dir string) *lineProc {
	return newLineProc(t, bloodProbeBin, nil, env, dir)
}

func newGoOps(t *testing.T, env map[string]string) *lineProc {
	return newLineProc(t, os.Args[0], nil, withRole(env, "go_ops"), "")
}

func newGoOpsInDir(t *testing.T, env map[string]string, dir string) *lineProc {
	return newLineProc(t, os.Args[0], nil, withRole(env, "go_ops"), dir)
}

func withRole(env map[string]string, role string) map[string]string {
	m := cloneMap(env)
	m["DAEMON_PARITY_ROLE"] = role
	delete(m, "CAVE_TOOLS_DAEMON_SCENARIO_FILE")
	return m
}

type bgProc struct {
	cmd    *exec.Cmd
	done   chan struct{}
	mu     sync.Mutex
	werr   error
	out    *lockedBuf
	errBuf *lockedBuf
	once   sync.Once
}

func startBgProc(t *testing.T, bin string, args []string, env map[string]string, dir string) *bgProc {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = envSliceFromMap(env)
	if dir != "" {
		cmd.Dir = dir
	}
	ob, eb := &lockedBuf{}, &lockedBuf{}
	cmd.Stdout = ob
	cmd.Stderr = eb
	if err := cmd.Start(); err != nil {
		t.Fatalf("start bg %s %v: %v", bin, args, err)
	}
	p := &bgProc{cmd: cmd, done: make(chan struct{}), out: ob, errBuf: eb}
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		p.werr = err
		p.mu.Unlock()
		close(p.done)
	}()
	t.Cleanup(func() { p.killIfRunning() })
	return p
}

func (p *bgProc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *bgProc) wait(d time.Duration) (error, bool) {
	select {
	case <-p.done:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.werr, true
	case <-time.After(d):
		return nil, false
	}
}

func (p *bgProc) exitCode() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.werr == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(p.werr, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func (p *bgProc) killIfRunning() {
	p.once.Do(func() {
		if !p.exited() {
			_ = p.cmd.Process.Kill()
		}
		select {
		case <-p.done:
		case <-time.After(3 * time.Second):
		}
	})
}

type daemonProc struct {
	*bgProc
	SocketPath string
	Key        string
	Build      string
}

func computeEnvString(t *testing.T, env map[string]string, fn string, extra map[string]any) string {
	t.Helper()
	args := map[string]any{}
	for k, v := range extra {
		args[k] = v
	}
	p := newGoOps(t, env)
	r := p.call(fn, args)
	p.close()
	if !r.OK {
		t.Fatalf("compute %s failed: %s", fn, r.Error)
	}
	var s string
	if err := json.Unmarshal(r.Result, &s); err != nil {
		t.Fatalf("compute %s non-string: %s", fn, string(r.Result))
	}
	return s
}

func startDaemonProc(t *testing.T, which string, env map[string]string) *daemonProc {
	t.Helper()
	var p *bgProc
	if which == "go" {
		p = startBgProc(t, os.Args[0], nil, withRole(env, "daemon"), "")
	} else {
		p = startBgProc(t, bloodProbeBin, []string{"daemon", "start"}, env, "")
	}
	path := computeEnvString(t, env, "socket_path", nil)
	dp := &daemonProc{bgProc: p, SocketPath: path}
	dp.Key = computeEnvString(t, env, "daemon_key", nil)
	dp.Build = computeEnvString(t, env, "build_id", nil)
	if !waitPathAlive(path, true, 5*time.Second) {
		if !p.exited() {
			p.killIfRunning()
		}
		w, _ := p.wait(100 * time.Millisecond)
		t.Fatalf("%s daemon did not listen at %s (exited=%v err=%v)\nstdout: %s\nstderr: %s", which, path, p.exited(), w, p.out.String(), p.errBuf.String())
	}
	t.Cleanup(func() {
		shutdownDaemonPath(path, 1500*time.Millisecond)
		if _, ok := p.wait(2 * time.Second); !ok {
			p.killIfRunning()
		}
	})
	return dp
}

func waitPathAlive(path string, wantAlive bool, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		alive := false
		conn, err := net.DialTimeout("unix", path, 200*time.Millisecond)
		if err == nil {
			alive = true
			conn.Close()
		}
		if alive == wantAlive {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

func socketExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func waitSocketFile(path string, want bool, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if socketExists(path) == want {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return socketExists(path) == want
}

func rawSendLines(path string, lines []string, timeout time.Duration) ([]string, error) {
	conn, err := net.DialTimeout("unix", path, timeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if len(lines) > 0 {
		payload := strings.Join(lines, "\n") + "\n"
		if _, err := io.WriteString(conn, payload); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func shutdownDaemonPath(path string, timeout time.Duration) bool {
	conn, err := net.DialTimeout("unix", path, 500*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	_, _ = io.WriteString(conn, `{"id":1,"method":"hello"}`+"\n")
	_, _ = io.WriteString(conn, `{"id":2,"method":"shutdown"}`+"\n")
	r := bufio.NewReader(conn)
	_, err = r.ReadString('\n')
	return true
}
