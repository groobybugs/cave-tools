//go:build parityblood

package perfparity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

var (
	repoRoot   string
	probeBin   string
	probeEnv   []string
	buildRoot  string
	buildFlags []string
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
	bloodTool := findBloodTool()

	flagText := os.Getenv("BLOOD_BUILD_FLAGS")
	if flagText == "" {
		flagText = "--release --opt 3 --lto thin"
	}
	buildFlags = strings.Fields(flagText)

	buildRoot, err = os.MkdirTemp("", "blood-perf-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdtemp:", err)
		os.Exit(1)
	}
	cleanup := func() { _ = os.RemoveAll(buildRoot) }

	pkgDir := filepath.Join(buildRoot, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir pkg:", err)
		cleanup()
		os.Exit(1)
	}
	if err := copyDir(filepath.Join(pkgDir, "src"), filepath.Join(caveDir, "src")); err != nil {
		fmt.Fprintln(os.Stderr, "copy src:", err)
		cleanup()
		os.Exit(1)
	}
	pkgLockBytes, err := os.ReadFile(filepath.Join(caveDir, "package.lock"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read package.lock:", err)
		cleanup()
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.lock"), pkgLockBytes, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write package.lock:", err)
		cleanup()
		os.Exit(1)
	}
	pkgManifest, err := os.ReadFile(filepath.Join(caveDir, "package.blood"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read package.blood:", err)
		cleanup()
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.blood"), pkgManifest, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write package.blood:", err)
		cleanup()
		os.Exit(1)
	}
	if err := os.MkdirAll(filepath.Join(pkgDir, "probes"), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir probes:", err)
		cleanup()
		os.Exit(1)
	}
	probeSrc, err := os.ReadFile(filepath.Join(caveDir, "probes", "perf.blood"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read probes/perf.blood:", err)
		cleanup()
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "probes", "perf.blood"), probeSrc, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write probe source:", err)
		cleanup()
		os.Exit(1)
	}

	probeBin = filepath.Join(buildRoot, "probe-bin")
	args := []string{"build", "probes/perf.blood", "-o", probeBin}
	args = append(args, buildFlags...)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	fetch := exec.CommandContext(ctx, bloodTool, "pkg", "fetch")
	fetch.Dir = pkgDir
	if fetchOut, fetchErr := fetch.CombinedOutput(); fetchErr != nil {
		cancel()
		fmt.Fprintf(os.Stderr, "blood pkg fetch failed: %v\n%s\n", fetchErr, fetchOut)
		cleanup()
		os.Exit(1)
	}
	cmd := exec.CommandContext(ctx, bloodTool, args...)
	cmd.Dir = pkgDir
	out, buildErr := cmd.CombinedOutput()
	cancel()
	if buildErr != nil {
		fmt.Fprintf(os.Stderr, "blood build probe failed: %v\n%s", buildErr, out)
		cleanup()
		os.Exit(1)
	}

	probeHome := filepath.Join(buildRoot, "probe-home")
	probeData := filepath.Join(buildRoot, "probe-data")
	probeClaude := filepath.Join(buildRoot, "probe-claude")
	goHome := filepath.Join(buildRoot, "go-home")
	goData := filepath.Join(buildRoot, "go-data")
	goClaude := filepath.Join(buildRoot, "go-claude")
	for _, d := range []string{probeHome, probeData, probeClaude, goHome, goData, goClaude} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			fmt.Fprintf(os.Stderr, "mkdir state dir %s: %v\n", d, err)
			cleanup()
			os.Exit(1)
		}
	}
	probeEnv = append([]string{}, os.Environ()...)
	probeEnv = append(probeEnv,
		"HOME="+probeHome,
		"CAVE_TOOLS_DATA_DIR="+probeData,
		"CLAUDE_CONFIG_DIR="+probeClaude,
		"CAVE_TOOLS_DAEMON=0",
	)
	// Keep the Go reference away from the developer's real data directory.
	os.Setenv("HOME", goHome)
	os.Setenv("CAVE_TOOLS_DATA_DIR", goData)
	os.Setenv("CLAUDE_CONFIG_DIR", goClaude)
	os.Setenv("CAVE_TOOLS_DAEMON", "0")

	code := m.Run()
	// Give any coalesced Go background stats write a moment to settle before
	// removing its temporary data directory.
	time.Sleep(50 * time.Millisecond)
	cleanup()
	os.Exit(code)
}

type probeReply struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error"`
	Value json.RawMessage `json:"value"`
}

func runProbeBytes(t *testing.T, in []byte) ([]byte, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probeBin)
	cmd.Env = probeEnv
	cmd.Stdin = bytes.NewReader(in)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	code := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("probe process exec error: %v", runErr)
		}
	}
	return stdout.Bytes(), stderr.String(), code
}

func runProbeLines(t *testing.T, reqs []map[string]any) []probeReply {
	t.Helper()
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	enc.SetEscapeHTML(false)
	for _, r := range reqs {
		if err := enc.Encode(r); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	out, stderr, code := runProbeBytes(t, in.Bytes())
	if code != 0 {
		t.Fatalf("probe exited %d, stderr: %s", code, stderr)
	}
	lines := bytes.Split(out, []byte("\n"))
	replies := make([]probeReply, 0, len(reqs))
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		var pr probeReply
		if err := json.Unmarshal(line, &pr); err != nil {
			t.Fatalf("decode probe reply %s: %v", string(line), err)
		}
		if !pr.OK {
			t.Fatalf("probe request failed: %s", pr.Error)
		}
		replies = append(replies, pr)
	}
	if len(replies) != len(reqs) {
		t.Fatalf("probe replied %d times, want %d (stderr: %s)", len(replies), len(reqs), stderr)
	}
	return replies
}

type probeSession struct {
	cmd  *exec.Cmd
	in   *bufio.Writer
	out  *bufio.Reader
	done chan error
}

func startProbeSession(t *testing.T) *probeSession {
	t.Helper()
	cmd := exec.Command(probeBin)
	cmd.Env = probeEnv
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("probe stdin: %v", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("probe stdout: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start probe: %v", err)
	}
	p := &probeSession{
		cmd:  cmd,
		in:   bufio.NewWriterSize(stdin, 64*1024),
		out:  bufio.NewReaderSize(stdoutPipe, 1024*1024),
		done: make(chan error, 1),
	}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = p.in.Flush()
		_ = cmd.Process.Kill()
		<-p.done
	})
	return p
}

func (p *probeSession) call(t *testing.T, req map[string]any) probeReply {
	t.Helper()
	line, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("encode probe request: %v", err)
	}
	line = append(line, '\n')
	if _, err := p.in.Write(line); err != nil {
		t.Fatalf("write probe request: %v", err)
	}
	if err := p.in.Flush(); err != nil {
		t.Fatalf("flush probe request: %v", err)
	}
	replyLine, err := p.out.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read probe reply: %v", err)
	}
	var pr probeReply
	if err := json.Unmarshal(replyLine, &pr); err != nil {
		t.Fatalf("decode probe reply %s: %v", string(replyLine), err)
	}
	if !pr.OK {
		t.Fatalf("probe request failed: %s", pr.Error)
	}
	return pr
}

func decodeJSON(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode json %s: %v", string(raw), err)
	}
	return v
}

func compareJSON(t *testing.T, label string, gotRaw []byte, want any) {
	t.Helper()
	wantRaw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal want: %v", err)
	}
	got := decodeJSON(t, gotRaw)
	wantDecoded := decodeJSON(t, wantRaw)
	if !reflect.DeepEqual(got, wantDecoded) {
		t.Fatalf("%s mismatch\n blood: %s\n   go: %s", label, string(gotRaw), string(wantRaw))
	}
}

func compareProbeValues(t *testing.T, labels []string, replies []probeReply, wants []any) {
	t.Helper()
	if len(replies) != len(wants) {
		t.Fatalf("reply/want length mismatch: %d vs %d", len(replies), len(wants))
	}
	for i := range wants {
		compareJSON(t, labels[i], replies[i].Value, wants[i])
	}
}

func makeReq(fn string, fields map[string]any) map[string]any {
	req := map[string]any{"f": fn}
	for k, v := range fields {
		req[k] = v
	}
	return req
}

func shortLabel(fn, s string) string {
	if len(s) > 120 {
		return fmt.Sprintf("%s(%q...)", fn, s[:120])
	}
	return fmt.Sprintf("%s(%q)", fn, s)
}

func ctxWithEnv(env map[string]string) context.Context {
	call := &runtime.CallContext{SessionID: "perf-probe", Cwd: "/", Env: env}
	return runtime.RunWithContext(context.Background(), call, func(ctx context.Context) context.Context { return ctx })
}

func toolCtx(cwd string, env map[string]string) context.Context {
	call := &runtime.CallContext{SessionID: "perf-probe", Cwd: cwd, Env: env}
	return runtime.RunWithContext(context.Background(), call, func(ctx context.Context) context.Context { return ctx })
}
