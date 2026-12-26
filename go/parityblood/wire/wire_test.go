//go:build parityblood

package wireparity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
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
		return "", fmt.Errorf("blood compiler not found: %w", err)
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
	tmp, err := os.MkdirTemp("", "wire-parity-*")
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

	goRoot, err := os.MkdirTemp("", "wire-parity-go-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = os.RemoveAll(tmp)
		os.Exit(1)
	}
	for _, pair := range [][2]string{
		{"HOME", filepath.Join(goRoot, "home")},
		{"CLAUDE_CONFIG_DIR", filepath.Join(goRoot, "cfg")},
		{"CAVE_TOOLS_DATA_DIR", filepath.Join(goRoot, "data")},
		{"CAVE_TOOLS_DAEMON", "0"},
	} {
		_ = os.MkdirAll(pair[1], 0o755)
		_ = os.Setenv(pair[0], pair[1])
	}
	code := m.Run()
	_ = os.RemoveAll(tmp)
	_ = os.RemoveAll(goRoot)
	os.Exit(code)
}

type probe struct {
	cmd *exec.Cmd
	in  *bufio.Writer
	out *bufio.Scanner
}

type probeReply struct {
	OK    bool            `json:"ok"`
	Value json.RawMessage `json:"value"`
	Error string          `json:"error"`
}

func startProbe(t *testing.T, env []string) *probe {
	t.Helper()
	cmd := exec.Command(probeBin)
	cmd.Env = env
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	p := &probe{cmd: cmd, in: bufio.NewWriter(stdin), out: scanner}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return p
}

func (p *probe) call(t *testing.T, fn string, args map[string]any) probeReply {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"fn": fn, "args": args})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.in.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	if err := p.in.Flush(); err != nil {
		t.Fatal(err)
	}
	if !p.out.Scan() {
		t.Fatalf("probe %s produced no reply: %v", fn, p.out.Err())
	}
	var reply probeReply
	if err := json.Unmarshal(p.out.Bytes(), &reply); err != nil {
		t.Fatalf("decode probe %s reply %q: %v", fn, p.out.Text(), err)
	}
	if !reply.OK {
		t.Fatalf("probe %s failed: %s", fn, reply.Error)
	}
	return reply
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

func goContext(cwd string, env map[string]string) context.Context {
	return runtime.RunWithContext(context.Background(), &runtime.CallContext{
		SessionID: "wire-session",
		Cwd:       cwd,
		Env:       env,
		ClientID:  "wire",
	}, func(ctx context.Context) context.Context { return ctx })
}

func TestReadPathCompatWiringParity(t *testing.T) {
	root := t.TempDir()
	goCfg := filepath.Join(root, "go-cfg")
	bloodCfg := filepath.Join(root, "blood-cfg")
	bloodHome := filepath.Join(root, "blood-home")
	bloodData := filepath.Join(root, "blood-data")
	for _, dir := range []string{goCfg, bloodCfg, bloodHome, bloodData} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	filePath := filepath.Join(root, "input.txt")
	if err := os.WriteFile(filePath, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	goEnv := map[string]string{"CLAUDE_CONFIG_DIR": goCfg}
	bloodEnv := map[string]string{"CLAUDE_CONFIG_DIR": bloodCfg}

	probeEnv := withEnv(os.Environ(),
		"HOME", bloodHome,
		"CLAUDE_CONFIG_DIR", bloodCfg,
		"CAVE_TOOLS_DATA_DIR", bloodData,
		"CAVE_TOOLS_DAEMON", "0",
	)
	p := startProbe(t, probeEnv)
	ctxArg := map[string]any{
		"cwd":        root,
		"env":        bloodEnv,
		"session_id": "wire-session",
		"client_id":  "wire",
		"has_call":   true,
	}

	goCtx := goContext(root, goEnv)
	compression.ResetCache(goCtx)
	compression.ResetStats(goCtx)
	p.call(t, "reset_cache", map[string]any{"ctx": ctxArg})
	p.call(t, "reset_stats", map[string]any{"ctx": ctxArg})

	compression.UpdateFileCache(goCtx, filePath, "wire-session", compression.FileCacheUpdate{})
	p.call(t, "update_file_cache", map[string]any{
		"ctx":        ctxArg,
		"file_path":  filePath,
		"session_id": "wire-session",
		"update":     map[string]any{},
	})

	goRegistryPath := filepath.Join(goCfg, "cave-tools", "read-registry.txt")
	bloodRegistryPath := filepath.Join(bloodCfg, "cave-tools", "read-registry.txt")
	goRegistry, err := os.ReadFile(goRegistryPath)
	if err != nil {
		t.Fatalf("read go registry: %v", err)
	}
	bloodRegistry, err := os.ReadFile(bloodRegistryPath)
	if err != nil {
		t.Fatalf("read blood registry: %v", err)
	}
	if !strings.Contains(string(goRegistry), filePath) {
		t.Fatalf("go registry missing path: %q", goRegistry)
	}
	if string(goRegistry) != string(bloodRegistry) {
		t.Fatalf("registry differs\ngo:    %q\nblood: %q", goRegistry, bloodRegistry)
	}

	if !compression.IsFileUnchanged(goCtx, filePath, "wire-session", compression.DefaultDeliveryKey) {
		t.Fatal("go IsFileUnchanged = false")
	}
	reply := p.call(t, "is_file_unchanged", map[string]any{
		"ctx":          ctxArg,
		"file_path":    filePath,
		"session_id":   "wire-session",
		"delivery_key": "default",
	})
	if string(bytes.TrimSpace(reply.Value)) != "true" {
		t.Fatalf("blood IsFileUnchanged = %s", reply.Value)
	}
	goRegistryAfter, _ := os.ReadFile(goRegistryPath)
	bloodRegistryAfter, _ := os.ReadFile(bloodRegistryPath)
	if string(goRegistryAfter) != string(bloodRegistryAfter) {
		t.Fatalf("registry differs after is_file_unchanged\ngo:    %q\nblood: %q", goRegistryAfter, bloodRegistryAfter)
	}
}

func TestResetCacheResetsSnapshotsParity(t *testing.T) {
	root := t.TempDir()
	goCfg := filepath.Join(root, "go-cfg")
	bloodCfg := filepath.Join(root, "blood-cfg")
	bloodHome := filepath.Join(root, "blood-home")
	bloodData := filepath.Join(root, "blood-data")
	for _, dir := range []string{goCfg, bloodCfg, bloodHome, bloodData} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	probeEnv := withEnv(os.Environ(),
		"HOME", bloodHome,
		"CLAUDE_CONFIG_DIR", bloodCfg,
		"CAVE_TOOLS_DATA_DIR", bloodData,
		"CAVE_TOOLS_DAEMON", "0",
	)
	p := startProbe(t, probeEnv)
	ctxArg := map[string]any{
		"cwd":        root,
		"env":        map[string]string{"CLAUDE_CONFIG_DIR": bloodCfg},
		"session_id": "wire-session",
		"client_id":  "wire",
		"has_call":   true,
	}

	goCtx := goContext(root, map[string]string{"CLAUDE_CONFIG_DIR": goCfg})
	compression.ResetCache(goCtx)
	compression.RememberSnapshot("wire-session", "/tmp/wire.txt", "hash", "content")
	goFiles, goBytes := compression.GetSnapshotStats()
	if goFiles != 1 || goBytes != 7 {
		t.Fatalf("go snapshot stats = %d/%d", goFiles, goBytes)
	}
	compression.ResetCache(goCtx)
	goFiles, goBytes = compression.GetSnapshotStats()
	if goFiles != 0 || goBytes != 0 {
		t.Fatalf("go snapshot stats after reset = %d/%d", goFiles, goBytes)
	}

	p.call(t, "remember_snapshot", map[string]any{
		"session_id": "wire-session",
		"file_path":  "/tmp/wire.txt",
		"hash":       "hash",
		"content":    "content",
	})
	reply := p.call(t, "snapshot_stats", map[string]any{})
	var before struct {
		Files int64 `json:"files"`
		Bytes int64 `json:"bytes"`
	}
	if err := json.Unmarshal(reply.Value, &before); err != nil {
		t.Fatal(err)
	}
	if before.Files != 1 || before.Bytes != 7 {
		t.Fatalf("blood snapshot stats = %+v", before)
	}
	p.call(t, "reset_cache", map[string]any{"ctx": ctxArg})
	reply = p.call(t, "snapshot_stats", map[string]any{})
	var after struct {
		Files int64 `json:"files"`
		Bytes int64 `json:"bytes"`
	}
	if err := json.Unmarshal(reply.Value, &after); err != nil {
		t.Fatal(err)
	}
	if after.Files != 0 || after.Bytes != 0 {
		t.Fatalf("blood snapshot stats after reset = %+v", after)
	}
}
