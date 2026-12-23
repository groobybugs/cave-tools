//go:build parityblood

package processparity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

var (
	bloodBin       string
	bloodTempDir   string
	baseTempRoot   string
	defaultProcEnv []string
	goOSPathEnv    string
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

// durable worker mirror used by Go's StartDurableBackgroundCommand: it executes
// os.Executable with argv [workerPath, jobID, logPath, resultPath, shell, command].
func runGoDurableWorker() bool {
	if os.Getenv("PARITY_DURABLE_WORKER") != "1" {
		return false
	}
	if len(os.Args) < 7 {
		os.Exit(2)
	}
	// os.Args: [0]=exe, [1]=workerPath, [2]=jobID, [3]=logPath, [4]=resultPath, [5]=shell, [6]=command
	content := fmt.Sprintf("job=%s log=%s shell=%s command=%s", os.Args[2], os.Args[3], os.Args[5], os.Args[6])
	if err := os.WriteFile(os.Args[4], []byte(content), 0o666); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
	return false
}

func runContextHelper() bool {
	if os.Getenv("PARITY_CTX_HELPER") != "1" {
		return false
	}
	cwd := runtime.GetCwd(context.Background())
	env := runtime.GetEnv(context.Background())
	cid := runtime.GetClientID(context.Background())
	out := map[string]any{"cwd": cwd, "env": env, "client_id": cid}
	b, _ := json.Marshal(out)
	os.Stdout.Write(b)
	os.Stdout.Write([]byte("\n"))
	os.Exit(0)
	return true
}

func TestMain(m *testing.M) {
	if runGoDurableWorker() || runContextHelper() || runGoBinsDownloadHelper() || runGoYesHelper() {
		return
	}
	root, err := os.MkdirTemp("", "blood-process-parity-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdtemp:", err)
		os.Exit(1)
	}
	bloodTempDir = filepath.Join(root, "bin")
	if err := os.MkdirAll(bloodTempDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir bin:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	blood, err := findBloodBinary()
	if err != nil {
		fmt.Fprintln(os.Stderr, "blood tool lookup failed:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	binPath := filepath.Join(bloodTempDir, "process-probe")
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "repoRoot:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	pkgDir := filepath.Join(repoRoot, "blood", "cave")
	cmd := exec.Command(blood, "build", "probes/process.blood", "-o", binPath)
	cmd.Dir = pkgDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "blood build probes/process.blood failed: %v\n%s", err, out)
		os.RemoveAll(root)
		os.Exit(1)
	}
	bloodBin = binPath
	baseTempRoot = root
	goOSPathEnv = os.Getenv("PATH")

	// Proxy env for process scope: GitHub downloads fail fast (connection refused
	// on 127.0.0.1:1) instead of reaching the network in tests that expect no bins.
	// Loopback servers are excluded via NO_PROXY so httptest download tests work.
	proxyEnv := map[string]string{
		"HTTP_PROXY":        "http://127.0.0.1:1",
		"HTTPS_PROXY":       "http://127.0.0.1:1",
		"http_proxy":        "http://127.0.0.1:1",
		"https_proxy":       "http://127.0.0.1:1",
		"NO_PROXY":          "127.0.0.1,localhost",
		"no_proxy":          "127.0.0.1,localhost",
		"CAVE_TOOLS_DAEMON": "0",
	}
	for k, v := range proxyEnv {
		os.Setenv(k, v)
	}
	baseEnv := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			baseEnv[k] = v
		}
	}
	for k, v := range proxyEnv {
		baseEnv[k] = v
	}
	baseTemp := filepath.Join(root, "base-tmp")
	os.MkdirAll(baseTemp, 0o755)
	baseEnv["TMPDIR"] = baseTemp
	baseEnv["PATH"] = goOSPathEnv
	defaultProcEnv = envMapToSlice(baseEnv)

	code := m.Run()
	os.RemoveAll(root)
	os.Exit(code)
}

func envMapToSlice(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	// sort keys for determinism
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

func envSliceFromMap(env map[string]string) []string {
	return envMapToSlice(env)
}

func envMapFromSlice(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

// processEnvForTest builds a controlled process env with temp HOME/data/claude dirs.
func processEnvForTest(t *testing.T, extra map[string]string) map[string]string {
	t.Helper()
	dir, err := os.MkdirTemp("", "proc-test-env-*")
	if err != nil {
		t.Fatalf("mkdtemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	home := filepath.Join(dir, "home")
	data := filepath.Join(dir, "data")
	claude := filepath.Join(dir, "claude")
	for _, d := range []string{home, data, claude} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	m := envMapFromSlice(defaultProcEnv)
	m["HOME"] = home
	m["CAVE_TOOLS_DATA_DIR"] = data
	m["CLAUDE_CONFIG_DIR"] = claude
	m["CAVE_TOOLS_DAEMON"] = "0"
	// These comparison tests pin Go's search resolution order (PATH, cached
	// download, fallback); the Blood default is the built-in searcher.
	m["CAVE_TOOLS_SEARCH"] = "external"
	for k, v := range extra {
		if v == "\x00unset" {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	return m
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
	closed bool
}

func newProbeClient(t *testing.T, procEnv map[string]string, dir string, extraCmdEnv ...string) *probeClient {
	t.Helper()
	cmd := exec.Command(bloodBin)
	cmd.Env = envMapToSlice(procEnv)
	cmd.Env = append(cmd.Env, extraCmdEnv...)
	if dir != "" {
		cmd.Dir = dir
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	var stderrBuf lockedBuf
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start probe: %v", err)
	}
	pc := &probeClient{
		t:      t,
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewReaderSize(stdoutPipe, 1024*1024),
	}
	t.Cleanup(func() {
		pc.close()
		if stderrBuf.String() != "" {
			t.Logf("probe stderr: %s", stderrBuf.String())
		}
	})
	return pc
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

func (pc *probeClient) close() {
	pc.mu.Lock()
	defer pc.mu.Unlock()
	if pc.closed {
		return
	}
	pc.closed = true
	pc.stdin.Close()
	done := make(chan struct{})
	go func() {
		pc.cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		pc.cmd.Process.Kill()
		<-done
	}
}

// callBatch sends all requests to the probe and reads one response per request.
func (pc *probeClient) callBatch(reqs []map[string]any) []probeResp {
	pc.mu.Lock()
	defer pc.mu.Unlock()
	if pc.closed {
		pc.t.Fatal("probe client closed")
	}
	if len(reqs) == 0 {
		return nil
	}
	type writeResult struct{ err error }
	wch := make(chan writeResult, 1)
	go func() {
		bw := bufio.NewWriterSize(pc.stdin, 256*1024)
		for _, r := range reqs {
			b, err := json.Marshal(r)
			if err != nil {
				wch <- writeResult{err}
				return
			}
			if _, err := bw.Write(b); err != nil {
				wch <- writeResult{err}
				return
			}
			if err := bw.WriteByte('\n'); err != nil {
				wch <- writeResult{err}
				return
			}
		}
		wch <- writeResult{bw.Flush()}
	}()

	resps := make([]probeResp, 0, len(reqs))
	type lineResult struct {
		line []byte
		err  error
	}
	lch := make(chan lineResult, 64)
	go func() {
		for i := 0; i < len(reqs); i++ {
			line, err := pc.stdout.ReadBytes('\n')
			lch <- lineResult{line, err}
			if err != nil {
				return
			}
		}
	}()
	for i := 0; i < len(reqs); i++ {
		select {
		case lr := <-lch:
			if lr.err != nil {
				pc.t.Fatalf("probe read response %d/%d: %v (got %d lines)", i, len(reqs), lr.err, len(resps))
			}
			var pr probeResp
			if err := json.Unmarshal(lr.line, &pr); err != nil {
				pc.t.Fatalf("probe line %d not JSON (%v): %.500s", i, err, lr.line)
			}
			resps = append(resps, pr)
		case <-time.After(60 * time.Second):
			fn := reqs[i]["fn"]
			pc.t.Fatalf("probe timed out on batch item %d (fn=%v) after 60s", i, fn)
		}
	}
	wr := <-wch
	if wr.err != nil {
		pc.t.Fatalf("probe write error: %v", wr.err)
	}
	return resps
}

func req(fn string, args map[string]any) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	return map[string]any{"fn": fn, "args": args}
}

func mustResultJSON(t *testing.T, pr probeResp) json.RawMessage {
	t.Helper()
	if !pr.OK {
		t.Fatalf("blood probe returned error: %s", pr.Error)
	}
	return pr.Result
}

func mustResultStr(t *testing.T, pr probeResp) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(mustResultJSON(t, pr), &s); err != nil {
		t.Fatalf("result not string: %v raw=%s", err, pr.Result)
	}
	return s
}

func mustBool(t *testing.T, pr probeResp) bool {
	t.Helper()
	var b bool
	if err := json.Unmarshal(mustResultJSON(t, pr), &b); err != nil {
		t.Fatalf("result not bool: %v raw=%s", err, pr.Result)
	}
	return b
}

func resultOrErr(pr probeResp) (json.RawMessage, string, bool) {
	if !pr.OK {
		return nil, pr.Error, false
	}
	return pr.Result, "", true
}

func hexOf(b []byte) string {
	return hex.EncodeToString(b)
}

func ptrInt(v int) *int { return &v }

func ptrStr(v string) *string { return &v }

func equalStrSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// contextMap builds probe args["ctx"] map matching CallContext fields.
func contextMap(cwd string, env map[string]string) map[string]any {
	if env == nil {
		env = map[string]string{}
	}
	return map[string]any{
		"session_id":      "parity",
		"cwd":             cwd,
		"env":             env,
		"client_id":       "parity",
		"has_call":        true,
		"cancel_after_ms": -1,
	}
}

func newGoCtx(cwd string, env map[string]string) context.Context {
	if env == nil {
		env = map[string]string{}
	}
	return goCallContext(cwd, env)
}

func seededRand(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

func goCallContext(cwd string, env map[string]string) context.Context {
	envCopy := make(map[string]string, len(env))
	for k, v := range env {
		envCopy[k] = v
	}
	return runtime.RunWithContext(context.Background(), &runtime.CallContext{
		SessionID: "parity",
		Cwd:       cwd,
		Env:       envCopy,
		ClientID:  "parity",
	}, func(ctx context.Context) context.Context { return ctx })
}

func equalStringMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}
