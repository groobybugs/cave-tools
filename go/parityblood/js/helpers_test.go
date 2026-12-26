//go:build parityblood

package jsparity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

	buildRoot, err = os.MkdirTemp("", "blood-js-parity-")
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
	manifestText := strings.Replace(string(pkgManifest), `entry: "cave.main"`, `entry: "jsprobe.main"`, 1)
	if err := os.WriteFile(filepath.Join(pkgDir, "package.blood"), []byte(manifestText), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write package.blood:", err)
		cleanup()
		os.Exit(1)
	}
	probeSrc, err := os.ReadFile(filepath.Join(caveDir, "probes", "js.blood"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "read probes/js.blood:", err)
		cleanup()
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "src", "zz_js_probe.blood"), probeSrc, 0o644); err != nil {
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
	cmd := exec.CommandContext(ctx, bloodTool, "build", "jsprobe.main", "-o", probeBin)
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
	OK      bool            `json:"ok"`
	Error   string          `json:"error"`
	Values  json.RawMessage `json:"values"`
	Results json.RawMessage `json:"results"`
	Extra   json.RawMessage `json:"extra"`
}

func runProbeTrapProcess(t *testing.T, fn string, args map[string]any) (int, string) {
	t.Helper()
	in, err := json.Marshal(map[string]any{"fn": fn, "args": args})
	if err != nil {
		t.Fatal(err)
	}
	in = append(in, '\n')
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probeBin)
	cmd.Env = probeEnv
	cmd.Stdin = bytes.NewReader(in)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	exitCode := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			t.Fatalf("probe process exec error: %v", runErr)
		}
	}
	return exitCode, stderr.String()
}

func runProbeLines(t *testing.T, reqs []map[string]any) [][]byte {
	t.Helper()
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	for _, r := range reqs {
		if err := enc.Encode(r); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	return runProbeBytes(t, in.Bytes(), len(reqs))
}

func runProbe(t *testing.T, fn string, args map[string]any) probeReply {
	t.Helper()
	raws := runProbeLines(t, []map[string]any{{"fn": fn, "args": args}})
	var pr probeReply
	if err := json.Unmarshal(raws[0], &pr); err != nil {
		t.Fatalf("decode probe reply %s: %v", string(raws[0]), err)
	}
	return pr
}

func runProbeStrings(t *testing.T, fn string, inputs []string) []string {
	t.Helper()
	const batch = 1000
	out := make([]string, 0, len(inputs))
	for start := 0; start < len(inputs); start += batch {
		end := start + batch
		if end > len(inputs) {
			end = len(inputs)
		}
		pr := runProbe(t, fn, map[string]any{"inputs": inputs[start:end]})
		if !pr.OK {
			t.Fatalf("probe %s failed: %s", fn, pr.Error)
		}
		var vals []string
		if err := json.Unmarshal(pr.Values, &vals); err != nil {
			t.Fatalf("decode values for %s: %v", fn, err)
		}
		if len(vals) != end-start {
			t.Fatalf("probe %s returned %d values, want %d", fn, len(vals), end-start)
		}
		out = append(out, vals...)
	}
	return out
}

func runProbeBytes(t *testing.T, input []byte, wantLines int) [][]byte {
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
		outRaw := bytes.TrimSuffix(stdout.Bytes(), []byte("\n"))
		completed := 0
		if len(outRaw) > 0 {
			completed = len(bytes.Split(outRaw, []byte("\n")))
		}
		inLines := bytes.Split(bytes.TrimSuffix(input, []byte("\n")), []byte("\n"))
		badReq := "<none>"
		if completed >= 0 && completed < len(inLines) {
			badReq = string(inLines[completed])
		}
		t.Fatalf("probe process failed after %d/%d lines: %v\nstderr: %s\nfailing request: %s\n",
			completed, wantLines, err, stderr.String(), firstBytes(badReq, 2000))
	}
	if ctx.Err() != nil {
		t.Fatalf("probe timed out")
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
		t.Fatalf("probe produced %d lines, want %d; stderr=%s; last=%s", len(lines), wantLines, stderr.String(), string(lastLine(lines)))
	}
	return lines
}

func firstBytes(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func lastLine(lines [][]byte) []byte {
	if len(lines) == 0 {
		return nil
	}
	return lines[len(lines)-1]
}

func decodeStringArray(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal string array: %v (%s)", err, string(raw[:min(len(raw), 500)]))
	}
	return out
}

func decodeBoolArray(t *testing.T, raw json.RawMessage) []bool {
	t.Helper()
	var out []bool
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal bool array: %v", err)
	}
	return out
}

func decodeJSONWithNumbers(data []byte) (any, error) {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return convertJSONNumbers(v)
}

func convertJSONNumbers(v any) (any, error) {
	switch x := v.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(string(x), 64)
		if err != nil {
			var numErr *strconv.NumError
			if errors.As(err, &numErr) && errors.Is(numErr.Err, strconv.ErrRange) {
				return f, nil
			}
			return nil, err
		}
		return f, nil
	case []any:
		for i := range x {
			c, err := convertJSONNumbers(x[i])
			if err != nil {
				return nil, err
			}
			x[i] = c
		}
		return x, nil
	case map[string]any:
		for k, val := range x {
			c, err := convertJSONNumbers(val)
			if err != nil {
				return nil, err
			}
			x[k] = c
		}
		return x, nil
	default:
		return v, nil
	}
}
