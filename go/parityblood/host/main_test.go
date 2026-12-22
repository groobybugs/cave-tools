//go:build parityblood

package hostparity

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

var (
	repoRoot  string
	goBinary  string
	bloodBin  string
	buildTemp string
)

func TestMain(m *testing.M) {
	if os.Getenv("PARITY_GO_DETACH_HELPER") == "1" {
		runGoDetachHelper()
		os.Exit(0)
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: getwd:", err)
		os.Exit(1)
	}
	repoRoot = filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(repoRoot, "blood", "host", "package.blood")); err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: blood/host package missing:", err)
		os.Exit(1)
	}
	bloodTool, err := findBloodTool()
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: Blood toolchain:", err)
		os.Exit(1)
	}
	buildTemp, err = os.MkdirTemp("", "blood-parity-build-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: mktemp:", err)
		os.Exit(1)
	}
	goBinary = filepath.Join(buildTemp, "cave-tools-go")
	bloodBin = filepath.Join(buildTemp, "blood-host")

	if err := runBuild("go build", filepath.Join(repoRoot, "go"), "go", "build", "-o", goBinary, "./cmd/cave-tools-go"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(buildTemp)
		os.Exit(1)
	}
	if err := runBuild("blood build", filepath.Join(repoRoot, "blood", "host"), bloodTool, "build", "-o", bloodBin); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(buildTemp)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(buildTemp)
	os.Exit(code)
}

func runBuild(label, dir string, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s failed: %v\n%s", label, err, out)
	}
	return nil
}

func runGoDetachHelper() {
	logPath := os.Getenv("PARITY_HELPER_LOG")
	pidPath := os.Getenv("PARITY_HELPER_PIDFILE")
	cwd := os.Getenv("PARITY_HELPER_CWD")
	if logPath == "" || pidPath == "" {
		fmt.Fprintln(os.Stderr, "helper: missing log/pid path")
		os.Exit(2)
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper: open log:", err)
		os.Exit(2)
	}
	ctx := runtime.RunWithContext(context.Background(), &runtime.CallContext{
		SessionID: "detach-helper",
		Cwd:       cwd,
		Env:       runtime.EnvFromEnviron(os.Environ()),
		ClientID:  "helper",
	}, func(ctx context.Context) context.Context { return ctx })
	handle := runtime.StartBackgroundCommand(ctx, "sleep 0.6; echo go-detached-ok",
		runtime.StartBackgroundOptions{Cwd: cwd, LogFd: int(f.Fd())})
	if handle.Pid <= 0 {
		fmt.Fprintln(os.Stderr, "helper: background start failed")
		os.Exit(2)
	}
	if err := os.WriteFile(pidPath, []byte(fmt.Sprintf("%d\n", handle.Pid)), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "helper: write pid:", err)
		os.Exit(2)
	}
	_ = f.Close()
	os.Exit(0)
}

// lockedBuffer is a concurrency-safe stderr capture.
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

func envSlice(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for _, key := range sortedKeys(env) {
		out = append(out, key+"="+env[key])
	}
	return out
}

func sortedKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

func processEnv(extra map[string]string) map[string]string {
	env := map[string]string{
		"PATH": "/usr/bin:/bin",
	}
	for key, value := range extra {
		env[key] = value
	}
	return env
}

func findBloodTool() (string, error) {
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

func mcpEnv(t *testing.T) map[string]string {
	t.Helper()
	td, err := os.MkdirTemp("", "blood-mcp-state-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(td) })
	for _, dir := range []string{"home", "data", "claude"} {
		if err := os.MkdirAll(filepath.Join(td, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return map[string]string{
		"PATH":                "/usr/bin:/bin",
		"HOME":                filepath.Join(td, "home"),
		"CAVE_TOOLS_DATA_DIR": filepath.Join(td, "data"),
		"CLAUDE_CONFIG_DIR":   filepath.Join(td, "claude"),
		"CAVE_TOOLS_DAEMON":   "0",
	}
}

func goContext(cwd string, env map[string]string) context.Context {
	call := &runtime.CallContext{
		SessionID: "parity",
		Cwd:       cwd,
		Env:       env,
		ClientID:  "parity",
	}
	return runtime.RunWithContext(context.Background(), call, func(ctx context.Context) context.Context { return ctx })
}
