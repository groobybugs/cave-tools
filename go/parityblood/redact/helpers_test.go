//go:build parityblood

package redactparity

import (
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

	buildRoot, err = os.MkdirTemp("", "blood-redact-parity-")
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
	probeSrc, err := os.ReadFile(filepath.Join(caveDir, "probes", "redact.blood"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read probes/redact.blood:", err)
		cleanup()
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "probes", "redact.blood"), probeSrc, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write probe source:", err)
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
	cmd := exec.CommandContext(ctx, bloodTool, "build", "redact_probe.main", "-o", probeBin)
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

func runProbeBytes(t *testing.T, in []byte) ([]byte, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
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
	if len(s) > 160 {
		return fmt.Sprintf("%s(%q...)", fn, s[:160])
	}
	return fmt.Sprintf("%s(%q)", fn, s)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func splitLines(s string) []string {
	return strings.Split(s, "\n")
}
