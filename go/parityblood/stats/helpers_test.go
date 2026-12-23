//go:build parityblood

package statsparity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/jsre"
)

var probeBin string

func findBlood() (string, error) {
	if v := os.Getenv("BLOOD_BIN"); v != "" {
		return v, nil
	}
	if v, err := exec.LookPath("blood"); err == nil {
		return v, nil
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

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "blood", "cave", "package.blood")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("repository root not found")
		}
		dir = parent
	}
}

func TestMain(m *testing.M) {
	blood, err := findBlood()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tmp, err := os.MkdirTemp("", "stats-parity-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin := filepath.Join(tmp, "stats-probe")
	build := exec.Command(blood, "build", "probes/stats.blood", "-o", bin)
	build.Dir = filepath.Join(root, "blood", "cave")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probe: %v\n%s\n", err, out)
		_ = os.RemoveAll(tmp)
		os.Exit(1)
	}
	probeBin = bin
	// Keep the Go reference off the developer's real data directory. The
	// storage package caches one DB per process, so configure it before any
	// Go stateful call and keep the same temp tree for the whole package.
	goDataRoot, err := os.MkdirTemp("", "stats-parity-go-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = os.RemoveAll(tmp)
		os.Exit(1)
	}
	for _, pair := range [][2]string{
		{"HOME", filepath.Join(goDataRoot, "home")},
		{"CLAUDE_CONFIG_DIR", filepath.Join(goDataRoot, "cfg")},
		{"CAVE_TOOLS_DATA_DIR", filepath.Join(goDataRoot, "data")},
		{"CAVE_TOOLS_DAEMON", "0"},
	} {
		_ = os.MkdirAll(pair[1], 0o755)
		_ = os.Setenv(pair[0], pair[1])
	}
	code := m.Run()
	_ = os.RemoveAll(tmp)
	os.Exit(code)
}

type probeEnv struct {
	home   string
	cfg    string
	data   string
	root   string
	env    []string
	claude string
}

func newProbeEnv(t *testing.T) *probeEnv {
	t.Helper()
	root := t.TempDir()
	pe := &probeEnv{
		root:   root,
		home:   filepath.Join(root, "home"),
		cfg:    filepath.Join(root, "cfg"),
		data:   filepath.Join(root, "data"),
		claude: filepath.Join(root, "claude"),
	}
	for _, d := range []string{pe.home, pe.cfg, pe.data, pe.claude} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pe.env = withEnv(os.Environ(),
		"HOME", pe.home, "CLAUDE_CONFIG_DIR", pe.cfg, "CAVE_TOOLS_DATA_DIR", pe.data, "CAVE_TOOLS_DAEMON", "0")
	return pe
}

func withEnv(base []string, kv ...string) []string {
	out := append([]string(nil), base...)
	for i := 0; i+1 < len(kv); i += 2 {
		key, val := kv[i], kv[i+1]
		prefix := key + "="
		kept := out[:0]
		for _, entry := range out {
			if !strings.HasPrefix(entry, prefix) {
				kept = append(kept, entry)
			}
		}
		out = append(kept, prefix+val)
	}
	return out
}

type probeReply struct {
	OK    bool            `json:"ok"`
	Value json.RawMessage `json:"value"`
	Error string          `json:"error"`
}

func runProbeReplies(t *testing.T, env []string, reqs []map[string]any) []probeReply {
	t.Helper()
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	enc.SetEscapeHTML(false)
	for _, r := range reqs {
		if err := enc.Encode(r); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	cmd := exec.Command(probeBin)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(in.Bytes())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run probe: %v\nstderr:\n%s", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != len(reqs) {
		t.Fatalf("probe returned %d lines, want %d\nstdout:\n%s\nstderr:\n%s", len(lines), len(reqs), stdout.String(), stderr.String())
	}
	replies := make([]probeReply, 0, len(reqs))
	for _, line := range lines {
		var r probeReply
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("decode probe reply %q: %v", line, err)
		}
		if !r.OK {
			t.Fatalf("probe call failed: %s", r.Error)
		}
		replies = append(replies, r)
	}
	return replies
}

func runProbe(t *testing.T, env []string, fn string, args map[string]any) json.RawMessage {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	replies := runProbeReplies(t, env, []map[string]any{{"fn": fn, "args": args}})
	return replies[0].Value
}

func decodeValue(t *testing.T, raw json.RawMessage, target any) {
	t.Helper()
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("decode value %s: %v", raw, err)
	}
}

func gotoProbe(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode value %s: %v", raw, err)
	}
	return v
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func replyRequest(fn string, args map[string]any) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	return map[string]any{"fn": fn, "args": args}
}

func goCtx() context.Context {
	return context.Background()
}

func osGetenv(key string) string {
	return os.Getenv(key)
}

func caveTrim(s string) string {
	return jsre.Trim(s)
}

const fakeRtkScript = `#!/bin/sh
if [ "$1" = "--version" ]; then printf 'rtk-fake 0\n'; exit 0; fi
if [ "$1" = "rewrite" ]; then
  shift
  cmd="$*"
  if [ -n "$FAKE_RTK_SLEEP_MS" ]; then exec sleep 5; fi
  if [ "$FAKE_RTK_EMPTY" = "1" ]; then exit 1; fi
  if [ "$FAKE_RTK_IDENTICAL" = "1" ]; then printf '%s' "$cmd"; exit 0; fi
  if [ "$FAKE_RTK_SIGNAL" = "1" ]; then printf 'rtk partial'; kill -9 $$; fi
  if [ -n "$cmd" ]; then printf 'rtk %s' "$cmd"; fi
  exit 0
fi
exit 1
`

const fakeRtkSelfKillScript = `#!/bin/sh
if [ "$1" = "--version" ]; then printf 'rtk-fake 0\n'; exit 0; fi
if [ "$1" = "rewrite" ]; then printf 'rtk partial'; kill -9 $$; fi
exit 1
`

func writeFakeRtk(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "rtk")
	if err := os.WriteFile(path, []byte(fakeRtkScript), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFakeRtkSelfKill(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "rtk")
	if err := os.WriteFile(path, []byte(fakeRtkSelfKillScript), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func runProbeCapture(t *testing.T, env []string, reqs []map[string]any) ([]probeReply, string) {
	t.Helper()
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	enc.SetEscapeHTML(false)
	for _, r := range reqs {
		if err := enc.Encode(r); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	cmd := exec.Command(probeBin)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(in.Bytes())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run probe: %v\nstderr:\n%s", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != len(reqs) {
		t.Fatalf("probe returned %d lines, want %d\nstdout:\n%s\nstderr:\n%s", len(lines), len(reqs), stdout.String(), stderr.String())
	}
	replies := make([]probeReply, 0, len(reqs))
	for _, line := range lines {
		var r probeReply
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("decode probe reply %q: %v", line, err)
		}
		if !r.OK {
			t.Fatalf("probe call failed: %s", r.Error)
		}
		replies = append(replies, r)
	}
	return replies, stderr.String()
}

func captureGoStderr(t *testing.T, body func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	body()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stderr = old
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	return string(data)
}
