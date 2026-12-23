//go:build parityblood

// Package webparity proves the Blood web lane against the Go reference:
// blood/cave/probes/web.blood is built and fed JSON lines, and each reply is
// compared with the real Go function on the same input.
package webparity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	repoRoot  string
	bloodTool string
	probeBin  string
	probeEnv  []string
	buildRoot string
	testProxy *webProxy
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
	// The proxy-decision helper re-executes this binary; it must not rebuild
	// the probe or reset the environment.
	if os.Getenv("WEB_PROXY_HELPER") == "1" {
		os.Exit(m.Run())
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "getwd:", err)
		os.Exit(1)
	}
	repoRoot = filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	caveDir := filepath.Join(repoRoot, "blood", "cave")
	bloodTool = findBloodTool()

	buildRoot, err = os.MkdirTemp("", "blood-web-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdtemp:", err)
		os.Exit(1)
	}
	cleanup := func() { _ = os.RemoveAll(buildRoot) }

	pkgDir := filepath.Join(buildRoot, "pkg")
	if err := os.MkdirAll(filepath.Join(pkgDir, ".blood"), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir pkg:", err)
		cleanup()
		os.Exit(1)
	}
	if err := copyDir(filepath.Join(pkgDir, "src"), filepath.Join(caveDir, "src")); err != nil {
		fmt.Fprintln(os.Stderr, "copy src:", err)
		cleanup()
		os.Exit(1)
	}
	if err := copyDir(filepath.Join(pkgDir, ".blood", "pkgs"), filepath.Join(caveDir, ".blood", "pkgs")); err != nil {
		fmt.Fprintln(os.Stderr, "copy .blood/pkgs:", err)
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
	manifestText := strings.Replace(string(pkgManifest), `entry: "cave.main"`, `entry: "webprobe.main"`, 1)
	if err := os.WriteFile(filepath.Join(pkgDir, "package.blood"), []byte(manifestText), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write package.blood:", err)
		cleanup()
		os.Exit(1)
	}
	probeSrc, err := os.ReadFile(filepath.Join(caveDir, "probes", "web.blood"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read probes/web.blood:", err)
		cleanup()
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "src", "zz_web_probe.blood"), probeSrc, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write probe source:", err)
		cleanup()
		os.Exit(1)
	}

	probeBin = filepath.Join(buildRoot, "probe-bin")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	cmd := exec.CommandContext(ctx, bloodTool, "build", "webprobe.main", "-o", probeBin)
	cmd.Dir = pkgDir
	out, buildErr := cmd.CombinedOutput()
	cancel()
	if buildErr != nil {
		fmt.Fprintf(os.Stderr, "blood build probe failed: %v\n%s\n", buildErr, out)
		cleanup()
		os.Exit(1)
	}

	homeDir := filepath.Join(buildRoot, "home")
	dataDir := filepath.Join(buildRoot, "data")
	claudeDir := filepath.Join(buildRoot, "claude")
	for _, d := range []string{homeDir, dataDir, claudeDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "mkdir state dir:", err)
			cleanup()
			os.Exit(1)
		}
	}
	// The Go reference's compression layer and any archive writes stay in the
	// temp data dir; the probe gets its own temp environment.
	_ = os.Setenv("HOME", homeDir)
	_ = os.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	_ = os.Setenv("CAVE_TOOLS_DATA_DIR", dataDir)
	_ = os.Setenv("CAVE_TOOLS_DAEMON", "0")

	proxyDir := filepath.Join(buildRoot, "proxy")
	if err := os.MkdirAll(proxyDir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir proxy:", err)
		cleanup()
		os.Exit(1)
	}
	proxy, err := newWebProxy(proxyDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "proxy:", err)
		cleanup()
		os.Exit(1)
	}
	testProxy = proxy
	// Go's ProxyFromEnvironment caches on first use, so the proxy environment
	// is installed once here, before any test makes a request. NO_PROXY keeps
	// local httptest servers direct.
	for key, value := range proxy.env() {
		_ = os.Setenv(key, value)
	}

	probeEnv = append([]string{}, os.Environ()...)
	probeEnv = append(probeEnv,
		"HOME="+homeDir,
		"CAVE_TOOLS_DATA_DIR="+dataDir,
		"CLAUDE_CONFIG_DIR="+claudeDir,
		"CAVE_TOOLS_DAEMON=0",
	)

	code := m.Run()
	testProxy.server.Close()
	cleanup()
	os.Exit(code)
}

type probeReply struct {
	OK     bool            `json:"ok"`
	Error  string          `json:"error"`
	Value  json.RawMessage `json:"value"`
	Result json.RawMessage `json:"result"`
}

func runProbeRaw(t *testing.T, input []byte, wantLines int) [][]byte {
	t.Helper()
	return runProbeRawEnv(t, input, wantLines, probeEnv)
}

func runProbeRawEnv(t *testing.T, input []byte, wantLines int, env []string) [][]byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probeBin)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("probe process failed after %d lines: %v\nstderr: %s\n", wantLines, err, stderr.String())
	}
	trimmed := bytes.TrimSuffix(stdout.Bytes(), []byte("\n"))
	if len(bytes.TrimSpace(trimmed)) == 0 {
		if wantLines == 0 {
			return nil
		}
		t.Fatalf("probe produced empty output, want %d lines", wantLines)
	}
	lines := bytes.Split(trimmed, []byte("\n"))
	if len(lines) != wantLines {
		t.Fatalf("probe produced %d lines, want %d; stderr=%s", len(lines), wantLines, stderr.String())
	}
	return lines
}

func runProbeLines(t *testing.T, reqs []map[string]any) []probeReply {
	t.Helper()
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	for _, r := range reqs {
		if err := enc.Encode(r); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	raws := runProbeRaw(t, in.Bytes(), len(reqs))
	replies := make([]probeReply, len(raws))
	for i, raw := range raws {
		if err := json.Unmarshal(raw, &replies[i]); err != nil {
			t.Fatalf("decode probe reply %s: %v", string(raw), err)
		}
	}
	return replies
}

func runProbe(t *testing.T, fn string, args map[string]any) probeReply {
	t.Helper()
	return runProbeLines(t, []map[string]any{{"fn": fn, "args": args}})[0]
}

func probeValue[T any](t *testing.T, fn string, args map[string]any) T {
	t.Helper()
	reply := runProbe(t, fn, args)
	if !reply.OK {
		t.Fatalf("probe %s failed: %s", fn, reply.Error)
	}
	var out T
	if err := json.Unmarshal(reply.Value, &out); err != nil {
		t.Fatalf("decode %s value: %v (%s)", fn, err, string(reply.Value))
	}
	return out
}

type toolResultJSON struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func probeToolResult(t *testing.T, fn string, args map[string]any) (string, bool) {
	t.Helper()
	reply := runProbe(t, fn, args)
	if !reply.OK {
		t.Fatalf("probe %s failed: %s", fn, reply.Error)
	}
	var result toolResultJSON
	if err := json.Unmarshal(reply.Result, &result); err != nil {
		t.Fatalf("decode %s result: %v (%s)", fn, err, string(reply.Result))
	}
	if len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("%s content = %+v", fn, result.Content)
	}
	return result.Content[0].Text, result.IsError
}
