//go:build parityblood

// Package jsvalparity proves cave.jsval and the shared UTF-8 decoders against
// the Go reference helpers. The Blood probe is built into a temp copy of the
// package and fed JSON lines; Go reference helpers run through an in-memory
// `go test -overlay` file so no Go source in go/internal is modified.
package jsvalparity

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
	bloodTool = findBloodTool()
	buildRoot, err = os.MkdirTemp("", "blood-jsval-parity-")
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
	lock, err := os.ReadFile(filepath.Join(caveDir, "package.lock"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read package.lock:", err)
		cleanup()
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.lock"), lock, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write package.lock:", err)
		cleanup()
		os.Exit(1)
	}
	manifest, err := os.ReadFile(filepath.Join(caveDir, "package.blood"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read package.blood:", err)
		cleanup()
		os.Exit(1)
	}
	manifestText := strings.Replace(string(manifest), `entry: "cave.main"`, `entry: "jsvalprobe.main"`, 1)
	if err := os.WriteFile(filepath.Join(pkgDir, "package.blood"), []byte(manifestText), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write package.blood:", err)
		cleanup()
		os.Exit(1)
	}
	probeMain := `namespace jsvalprobe

pub fn main() -> u8 needs { std.sys.Stdio } {
    provide { std.sys.SystemStdio } {
        return cave.jsval_probe.jsval_probe_main()
    }
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "src", "zz_jsval_probe.blood"), []byte(probeMain), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write probe main:", err)
		cleanup()
		os.Exit(1)
	}

	probeBin = filepath.Join(buildRoot, "probe-bin")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	fetch := exec.CommandContext(ctx, bloodTool, "pkg", "fetch")
	fetch.Dir = pkgDir
	if fetchOut, fetchErr := fetch.CombinedOutput(); fetchErr != nil {
		cancel()
		fmt.Fprintf(os.Stderr, "blood pkg fetch failed: %v\n%s\n", fetchErr, fetchOut)
		cleanup()
		os.Exit(1)
	}
	cmd := exec.CommandContext(ctx, bloodTool, "build", "jsvalprobe.main", "-o", probeBin)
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
	probeEnv = append([]string{}, os.Environ()...)
	probeEnv = append(probeEnv,
		"HOME="+homeDir,
		"CAVE_TOOLS_DATA_DIR="+dataDir,
		"CLAUDE_CONFIG_DIR="+claudeDir,
		"CAVE_TOOLS_DAEMON=0",
	)

	code := m.Run()
	cleanup()
	os.Exit(code)
}

type probeReply struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error"`
	Value json.RawMessage `json:"value"`
}

func runProbeBytes(t *testing.T, input []byte, wantLines int) []probeReply {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probeBin)
	cmd.Env = probeEnv
	cmd.Stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("probe process failed after %d lines: %v\nstderr: %s\n", wantLines, err, stderr.String())
	}
	trimmed := bytes.TrimSuffix(stdout.Bytes(), []byte("\n"))
	if wantLines == 0 {
		if len(bytes.TrimSpace(trimmed)) != 0 {
			t.Fatalf("probe produced unexpected output: %s", trimmed)
		}
		return nil
	}
	if len(bytes.TrimSpace(trimmed)) == 0 {
		t.Fatalf("probe produced empty output, want %d lines", wantLines)
	}
	lines := bytes.Split(trimmed, []byte("\n"))
	if len(lines) != wantLines {
		t.Fatalf("probe produced %d lines, want %d; stderr=%s", len(lines), wantLines, stderr.String())
	}
	replies := make([]probeReply, len(lines))
	for i, raw := range lines {
		if err := json.Unmarshal(raw, &replies[i]); err != nil {
			t.Fatalf("decode probe reply %d %s: %v", i, string(raw), err)
		}
	}
	return replies
}

// runProbeRaw replays already-encoded JSON request lines.
func runProbeRaw(t *testing.T, requestLines [][]byte) []probeReply {
	t.Helper()
	var in bytes.Buffer
	for _, line := range requestLines {
		in.Write(line)
		in.WriteByte('\n')
	}
	return runProbeBytes(t, in.Bytes(), len(requestLines))
}

func encodeRequest(t *testing.T, fn string, args map[string]any) []byte {
	t.Helper()
	req := map[string]any{"fn": fn, "args": args}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("encode request %s: %v", fn, err)
	}
	return raw
}
