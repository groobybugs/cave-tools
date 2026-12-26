//go:build parityblood

package structuredparity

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

	"github.com/groobybugs/cave-tools/go/internal/compression"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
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

	buildRoot, err = os.MkdirTemp("", "blood-structured-parity-")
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
	if err := copyDir(filepath.Join(pkgDir, "probes"), filepath.Join(caveDir, "probes")); err != nil {
		fmt.Fprintln(os.Stderr, "copy probes:", err)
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
	cmd := exec.CommandContext(ctx, bloodTool, "build", "probes/structured.blood", "-o", probeBin)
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
	probeEnv = make([]string, 0, len(os.Environ())+5)
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		switch key {
		case "HOME", "CAVE_TOOLS_DATA_DIR", "CLAUDE_CONFIG_DIR", "CAVE_TOOLS_DAEMON", "CAVE_TOOLS_STRUCTURED_COMPRESSION":
			continue
		}
		probeEnv = append(probeEnv, kv)
	}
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
	OK       bool            `json:"ok"`
	Error    string          `json:"error"`
	Value    json.RawMessage `json:"value"`
	Hit      bool            `json:"hit"`
	NS       uint64          `json:"ns"`
	Iters    uint64          `json:"iters"`
	Checksum uint64          `json:"checksum"`
}

type probeRequest struct {
	Fn   string         `json:"fn"`
	Args map[string]any `json:"args"`
}

func runProbeLines(t *testing.T, reqs []probeRequest) []probeReply {
	t.Helper()
	return runProbeLinesEnv(t, reqs, nil)
}

func runProbeLinesEnv(t *testing.T, reqs []probeRequest, extraEnv []string) []probeReply {
	t.Helper()
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	enc.SetEscapeHTML(false)
	for _, r := range reqs {
		if err := enc.Encode(r); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probeBin)
	cmd.Env = append(append([]string{}, probeEnv...), extraEnv...)
	cmd.Stdin = bytes.NewReader(in.Bytes())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		outRaw := bytes.TrimSuffix(stdout.Bytes(), []byte("\n"))
		completed := 0
		if len(outRaw) > 0 {
			completed = len(bytes.Split(outRaw, []byte("\n")))
		}
		t.Fatalf("probe failed after %d/%d replies: %v\nstderr: %s", completed, len(reqs), err, stderr.String())
	}
	if ctx.Err() != nil {
		t.Fatalf("probe timed out")
	}
	trimmed := bytes.TrimSuffix(stdout.Bytes(), []byte("\n"))
	if len(reqs) == 0 {
		if len(bytes.TrimSpace(trimmed)) != 0 {
			t.Fatalf("probe returned output for zero requests")
		}
		return nil
	}
	lines := bytes.Split(trimmed, []byte("\n"))
	if len(lines) != len(reqs) {
		t.Fatalf("probe produced %d reply lines, want %d; last=%s", len(lines), len(reqs), string(lines[len(lines)-1]))
	}
	replies := make([]probeReply, len(lines))
	for i := range lines {
		if err := json.Unmarshal(lines[i], &replies[i]); err != nil {
			t.Fatalf("decode reply %d: %v (%s)", i, err, string(lines[i][:min(len(lines[i]), 500)]))
		}
		if !replies[i].OK {
			t.Fatalf("probe request %d failed: %s", i, replies[i].Error)
		}
	}
	return replies
}

func runProbe(t *testing.T, fn string, args map[string]any) probeReply {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	replies := runProbeLines(t, []probeRequest{{Fn: fn, Args: args}})
	return replies[0]
}

func probeCompressReply(t *testing.T, r probeReply) (string, bool) {
	t.Helper()
	var value string
	if err := json.Unmarshal(r.Value, &value); err != nil {
		t.Fatalf("decode compress value: %v (%s)", err, string(r.Value[:min(len(r.Value), 200)]))
	}
	return value, r.Hit
}

func probeBoolReply(t *testing.T, r probeReply) bool {
	t.Helper()
	var value bool
	if err := json.Unmarshal(r.Value, &value); err != nil {
		t.Fatalf("decode bool value: %v (%s)", err, string(r.Value))
	}
	return value
}

func withEnv(env map[string]string, fn func(context.Context)) {
	if env == nil {
		env = map[string]string{}
	}
	rt.RunWithContext[struct{}](context.Background(), &rt.CallContext{
		SessionID: "structured-parity",
		Cwd:       "/tmp",
		Env:       env,
		ClientID:  "local",
	}, func(ctx context.Context) struct{} { fn(ctx); return struct{}{} })
}

func refCompress(text, hint string, env map[string]string) (string, bool) {
	var out string
	var hit bool
	withEnv(env, func(ctx context.Context) {
		out, hit = compression.CompressStructuredSemantic(ctx, text, hint)
	})
	return out, hit
}

func refEnabled(env map[string]string) bool {
	var enabled bool
	withEnv(env, func(ctx context.Context) {
		enabled = compression.IsStructuredCompressionEnabled(ctx)
	})
	return enabled
}

func envArgs(env map[string]string) map[string]any {
	m := map[string]any{}
	if env != nil {
		m["env"] = env
	}
	return m
}

func compressRequest(text, hint string, env map[string]string) probeRequest {
	args := envArgs(env)
	args["text"] = text
	args["hint"] = hint
	return probeRequest{Fn: "compress", Args: args}
}

func assertCompressParity(t *testing.T, label, text, hint string, env map[string]string) {
	t.Helper()
	want, wantHit := refCompress(text, hint, env)
	r := runProbe(t, "compress", map[string]any{
		"text": text,
		"hint": hint,
		"env":  nonNilEnv(env),
	})
	got, gotHit := probeCompressReply(t, r)
	if gotHit != wantHit || got != want {
		t.Fatalf("%s: mismatch\ninput=%q hint=%q\nGo: hit=%v len=%d %q\nBlood: hit=%v len=%d %q",
			label, clip(text), hint, wantHit, len(want), clipLong(want), gotHit, len(got), clipLong(got))
	}
}

func nonNilEnv(env map[string]string) map[string]string {
	if env == nil {
		return map[string]string{}
	}
	return env
}

func clip(s string) string {
	if len(s) > 500 {
		return s[:500] + "..."
	}
	return s
}

func clipLong(s string) string {
	if len(s) > 1000 {
		return s[:1000] + "..."
	}
	return s
}
