//go:build parityblood

package jobsparity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

var (
	probeBin string
	tempRoot string
)

func findBlood() (string, error) {
	if blood := os.Getenv("BLOOD_BIN"); blood != "" {
		if _, err := os.Stat(blood); err != nil {
			return "", fmt.Errorf("BLOOD_BIN %q: %w", blood, err)
		}
		return blood, nil
	}
	if p, err := exec.LookPath("blood"); err == nil {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		p := filepath.Join(home, ".local", "blood", "blood")
		if _, statErr := os.Stat(p); statErr == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("blood binary not found (set BLOOD_BIN)")
}

func TestMain(m *testing.M) {
	// Serve as the durable job worker when the runtime re-executes this
	// binary, exactly like go/internal/runtime's TestMain.
	if len(os.Args) >= 2 && os.Args[1] == runtime.JobWorkerCommand {
		os.Exit(runtime.RunJobWorker(os.Args[2:]))
	}
	root, err := os.MkdirTemp("", "cave-jobs-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tempRoot = root
	dataDir := filepath.Join(root, "data")
	os.Setenv("CAVE_TOOLS_DATA_DIR", dataDir)
	os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude"))
	os.Setenv("CAVE_TOOLS_DAEMON", "0")

	blood, err := findBlood()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	probeBin = filepath.Join(root, "jobs-probe")
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "repo root:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	cmd := exec.Command(blood, "build", "probes/jobs.blood", "-o", probeBin)
	cmd.Dir = filepath.Join(repoRoot, "blood", "cave")
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probes/jobs.blood failed: %v\n%s", err, out)
		os.RemoveAll(root)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(root)
	os.Exit(code)
}

type probeRequest struct {
	Fn   string         `json:"fn"`
	Args map[string]any `json:"args"`
}

type probeResponse struct {
	Ok     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

// probeEnv is the environment for a probe process: the test's own environment
// with the data dir pointed at dir.
func probeEnv(dataDir string) []string {
	env := os.Environ()
	env = append(env,
		"CAVE_TOOLS_DATA_DIR="+dataDir,
		"CAVE_TOOLS_DAEMON=0",
		"HOME="+filepath.Join(filepath.Dir(dataDir), "home"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(filepath.Dir(dataDir), "claude"),
	)
	return env
}

// runProbe feeds requests as JSON lines and returns one response per line.
func runProbe(t *testing.T, dataDir, workDir string, requests []probeRequest) []probeResponse {
	t.Helper()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(filepath.Dir(dataDir), "home"), 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(filepath.Dir(dataDir), "claude"), 0o700); err != nil {
		t.Fatalf("mkdir claude: %v", err)
	}
	var stdin bytes.Buffer
	for _, req := range requests {
		line, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		stdin.Write(line)
		stdin.WriteByte('\n')
	}
	cmd := exec.Command(probeBin)
	cmd.Stdin = &stdin
	cmd.Dir = workDir
	cmd.Env = probeEnv(dataDir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("probe failed: %v\nstderr: %s", err, stderr.String())
	}
	var out []probeResponse
	scanner := bufio.NewScanner(&stdout)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var resp probeResponse
		if err := json.Unmarshal(line, &resp); err != nil {
			t.Fatalf("bad probe line %q: %v", line, err)
		}
		out = append(out, resp)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan probe output: %v", err)
	}
	if len(out) != len(requests) {
		t.Fatalf("probe answered %d of %d requests; stderr: %s", len(out), len(requests), stderr.String())
	}
	return out
}

func mustProbe(t *testing.T, resp probeResponse) json.RawMessage {
	t.Helper()
	if !resp.Ok {
		t.Fatalf("probe error: %s", resp.Error)
	}
	return resp.Result
}

// canonical normalises JSON so numbers and key order compare equal.
func canonical(t *testing.T, raw []byte) string {
	t.Helper()
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	return string(out)
}

// compareJSON fails unless both encodings hold the same JSON value.
func compareJSON(t *testing.T, label string, want, got []byte) {
	t.Helper()
	w, g := canonical(t, want), canonical(t, got)
	if w != g {
		t.Fatalf("%s mismatch:\n go:   %s\n blood: %s", label, w, g)
	}
}

// probeDataDir returns a fresh data directory next to the test's temp dir.
func probeDataDir(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join(tempRoot, "probe-"+name+"-"+fmt.Sprint(time.Now().UnixNano()))
}

func goDataDir() string {
	return os.Getenv("CAVE_TOOLS_DATA_DIR")
}

// goCtx is the call context the Go reference uses for startJob.
func goCtx() context.Context {
	return context.Background()
}
