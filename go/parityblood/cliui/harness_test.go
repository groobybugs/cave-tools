//go:build parityblood

// Twin-process harness for the CLI lane: the Blood probe
// (blood/cave/probes/cliui.blood) and a Go bridge injected into a temporary
// copy of go/internal/cli speak the same JSON-lines protocol; every case sends
// the same request to both and compares the decoded results exactly.
package cliui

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
	goCLIBin      string
	goBridgeDir   string
	sharedBlood   *procClient
	sharedGo      *procClient
	basePathEnv   string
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
	root, err := os.MkdirTemp("", "cliui-p-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdirtemp:", err)
		return 1
	}
	defer os.RemoveAll(root)

	// Blood probe.
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir bin:", err)
		return 1
	}
	bloodProbeBin = filepath.Join(binDir, "cliui-probe")
	{
		cmd := exec.Command(bloodTool, "build", "probes/cliui.blood", "-o", bloodProbeBin)
		cmd.Dir = filepath.Join(repoRoot, "blood", "cave")
		cmd.Env = cleanBuildEnv()
		out, err := runCmdTimeout(cmd, 6*time.Minute)
		if err != nil {
			fmt.Fprintf(os.Stderr, "blood build probe failed: %v\n%s\n", err, out)
			return 1
		}
	}
	bloodRunCacheDir = filepath.Join(root, "blood-cache")
	if err := os.MkdirAll(bloodRunCacheDir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir blood run cache:", err)
		return 1
	}

	// The real Go CLI binary, version pinned to what the Blood process entry uses.
	goCLIBin = filepath.Join(binDir, "cave-tools-go")
	{
		goTool, err := exec.LookPath("go")
		if err != nil {
			goTool = filepath.Join(os.Getenv("GOROOT"), "bin", "go")
		}
		cmd := exec.Command(goTool, "build", "-ldflags", "-X main.version=0.10.0", "-o", goCLIBin, "./cmd/cave-tools-go")
		cmd.Dir = filepath.Join(repoRoot, "go")
		cmd.Env = cleanBuildEnv()
		out, err := runCmdTimeout(cmd, 8*time.Minute)
		if err != nil {
			fmt.Fprintf(os.Stderr, "go build CLI failed: %v\n%s\n", err, out)
			return 1
		}
	}

	// Temporary copy of the Go module with the bridge test injected.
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
	if err := os.WriteFile(filepath.Join(modCopy, "internal", "cli", "zz_parityblood_bridge_test.go"), bridgeSrc, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write bridge helper:", err)
		return 1
	}
	goBridgeBin = filepath.Join(binDir, "cli-bridge.test")
	{
		goTool, err := exec.LookPath("go")
		if err != nil {
			goTool = filepath.Join(os.Getenv("GOROOT"), "bin", "go")
		}
		cmd := exec.Command(goTool, "test", "-c", "-tags", "parityblood", "-o", goBridgeBin, "./internal/cli")
		cmd.Dir = modCopy
		cmd.Env = cleanBuildEnv()
		out, err := runCmdTimeout(cmd, 8*time.Minute)
		if err != nil {
			fmt.Fprintf(os.Stderr, "go test -c bridge failed: %v\n%s\n", err, out)
			return 1
		}
	}
	goBridgeDir = filepath.Join(modCopy, "internal", "cli")

	// Both children get a minimal, identical environment; each case overrides.
	bridgeBase := filepath.Join(root, "bridge-base")
	probeBase := filepath.Join(root, "probe-base")
	for _, dir := range []string{bridgeBase, probeBase} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintln(os.Stderr, "mkdir base:", err)
			return 1
		}
	}
	bridgeEnv := []string{"PATH=" + basePathEnv, "HOME=" + bridgeBase, "TMPDIR=" + bridgeBase, "LANG=C", "TERM=dumb"}
	goClient, err := startProcClient("go-bridge", goBridgeBin, []string{"-test.run=^TestParityBloodBridge$", "-test.timeout=30m"}, "@@", bridgeEnv, goBridgeDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start go bridge:", err)
		return 1
	}
	sharedGo = goClient
	defer goClient.close()

	probeEnv := []string{"PATH=" + basePathEnv, "HOME=" + probeBase, "TMPDIR=" + probeBase, "LANG=C", "TERM=dumb"}
	bloodClient, err := startProcClient("blood-probe", bloodProbeBin, nil, "", probeEnv, root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start blood probe:", err)
		return 1
	}
	sharedBlood = bloodClient
	defer bloodClient.close()

	return m.Run()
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

type bridgeResp struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func (c *procClient) call(payload map[string]any) (bridgeResp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, err := json.Marshal(payload)
	if err != nil {
		return bridgeResp{}, err
	}
	data = append(data, '\n')
	if _, err := c.stdin.Write(data); err != nil {
		return bridgeResp{}, fmt.Errorf("%s write: %w", c.name, err)
	}
	deadline := time.After(120 * time.Second)
	for {
		select {
		case line, ok := <-c.lines:
			if !ok {
				select {
				case werr := <-c.doneCh:
					return bridgeResp{}, fmt.Errorf("%s exited early: %v stderr=%s", c.name, werr, c.stderr.String())
				default:
					return bridgeResp{}, fmt.Errorf("%s stdout closed stderr=%s", c.name, c.stderr.String())
				}
			}
			if c.prefix == "@@" {
				if !strings.HasPrefix(line, "@@") {
					continue
				}
				line = strings.TrimPrefix(line, "@@")
			} else if !strings.HasPrefix(line, "{") {
				continue
			}
			var resp bridgeResp
			if err := json.Unmarshal([]byte(line), &resp); err != nil {
				return bridgeResp{}, fmt.Errorf("%s bad resp json %q: %w", c.name, line, err)
			}
			return resp, nil
		case <-deadline:
			_ = c.cmd.Process.Kill()
			return bridgeResp{}, fmt.Errorf("%s timed out waiting for response stderr=%s", c.name, c.stderr.String())
		}
	}
}

// canonical decodes one result so both sides compare as JSON values.
func canonical(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	if len(raw) == 0 {
		return nil
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode result %q: %v", string(raw), err)
	}
	return value
}

// normalize replaces every occurrence of each path with its placeholder.
const builtinSearchStatusLine = "search: built-in search in use (rg: bgrep, fd: bfd)"

// acceptBuiltinStatusLine removes exactly the one built-in status line Blood
// appends to status output; zero or multiple occurrences fail.
func acceptBuiltinStatusLine(t *testing.T, text string) string {
	t.Helper()
	if count := strings.Count(text, builtinSearchStatusLine); count != 1 {
		t.Fatalf("Blood output must contain exactly one built-in search line, got %d:\n%s", count, text)
	}
	if i := strings.Index(text, builtinSearchStatusLine+"\n"); i >= 0 {
		return text[:i] + text[i+len(builtinSearchStatusLine)+1:]
	}
	if i := strings.Index(text, "\n"+builtinSearchStatusLine); i >= 0 {
		return text[:i] + text[i+len(builtinSearchStatusLine)+1:]
	}
	return strings.Replace(text, builtinSearchStatusLine, "", 1)
}

func normalize(value any, replacements map[string]string) any {
	switch v := value.(type) {
	case string:
		out := v
		keys := make([]string, 0, len(replacements))
		for key := range replacements {
			keys = append(keys, key)
		}
		// Longest first so nested paths win.
		for i := 0; i < len(keys); i++ {
			for j := i + 1; j < len(keys); j++ {
				if len(keys[j]) > len(keys[i]) {
					keys[i], keys[j] = keys[j], keys[i]
				}
			}
		}
		for _, key := range keys {
			out = strings.ReplaceAll(out, key, replacements[key])
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			out[key] = normalize(item, replacements)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = normalize(item, replacements)
		}
		return out
	}
	return value
}

// compare sends one request to both implementations and compares the results.
func compare(t *testing.T, fn string, args map[string]any, replacements map[string]string) {
	t.Helper()
	payload := map[string]any{"fn": fn, "args": args}
	goResp, err := sharedGo.call(payload)
	if err != nil {
		t.Fatalf("%s go: %v", fn, err)
	}
	bloodResp, err := sharedBlood.call(payload)
	if err != nil {
		t.Fatalf("%s blood: %v", fn, err)
	}
	if goResp.OK != bloodResp.OK || goResp.Error != bloodResp.Error {
		t.Fatalf("%s envelope differs:\n go:    ok=%v err=%q\n blood: ok=%v err=%q", fn, goResp.OK, goResp.Error, bloodResp.OK, bloodResp.Error)
	}
	if !goResp.OK {
		return
	}
	gotGo := normalize(canonical(t, goResp.Result), replacements)
	gotBlood := normalize(canonical(t, bloodResp.Result), replacements)
	encodedGo, _ := json.Marshal(gotGo)
	encodedBlood, _ := json.Marshal(gotBlood)
	if !bytes.Equal(encodedGo, encodedBlood) {
		t.Fatalf("%s differs (args %v):\n go:    %s\n blood: %s", fn, args, encodedGo, encodedBlood)
	}
}

// compareAcceptStatusLine compares a status renderer result against Go after
// accepting exactly the one built-in status line Blood adds.
func compareAcceptStatusLine(t *testing.T, fn string, args map[string]any, replacements map[string]string) {
	t.Helper()
	payload := map[string]any{"fn": fn, "args": args}
	goResp, err := sharedGo.call(payload)
	if err != nil {
		t.Fatalf("%s go: %v", fn, err)
	}
	bloodResp, err := sharedBlood.call(payload)
	if err != nil {
		t.Fatalf("%s blood: %v", fn, err)
	}
	if goResp.OK != bloodResp.OK || goResp.Error != bloodResp.Error {
		t.Fatalf("%s envelope differs:\n go:    ok=%v err=%q\n blood: ok=%v err=%q", fn, goResp.OK, goResp.Error, bloodResp.OK, bloodResp.Error)
	}
	if !goResp.OK {
		return
	}
	gotGo := normalize(canonical(t, goResp.Result), replacements)
	gotBlood := normalize(canonical(t, bloodResp.Result), replacements)
	goStr, goOK := gotGo.(string)
	bloodStr, bloodOK := gotBlood.(string)
	if !goOK || !bloodOK {
		t.Fatalf("%s status result is not a string: go=%T blood=%T", fn, gotGo, gotBlood)
	}
	gotBlood = acceptBuiltinStatusLine(t, bloodStr)
	encodedGo, _ := json.Marshal(goStr)
	encodedBlood, _ := json.Marshal(gotBlood)
	if !bytes.Equal(encodedGo, encodedBlood) {
		t.Fatalf("%s differs (args %v):\n go:    %s\n blood: %s", fn, args, encodedGo, encodedBlood)
	}
}
