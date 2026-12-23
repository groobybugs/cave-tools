//go:build parityblood

package bashjobsparity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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
	if os.Getenv("BASHJOBS_GO_HELPER") == "1" {
		os.Exit(goHelperMain())
	}
	root, err := os.MkdirTemp("", "cave-bashjobs-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tempRoot = root
	blood, err := findBlood()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	probeBin = filepath.Join(root, "bashjobs-probe")
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "repo root:", err)
		os.RemoveAll(root)
		os.Exit(1)
	}
	cmd := exec.Command(blood, "build", "probes/bashjobs.blood", "-o", probeBin)
	cmd.Dir = filepath.Join(repoRoot, "blood", "cave")
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probes/bashjobs.blood failed: %v\n%s", err, out)
		os.RemoveAll(root)
		os.Exit(1)
	}
	// Package-process safety env (the helpers and probes run in their own
	// per-test temp dirs).
	home := filepath.Join(root, "home")
	data := filepath.Join(root, "go-data")
	claude := filepath.Join(root, "claude")
	_ = os.MkdirAll(home, 0o700)
	_ = os.MkdirAll(data, 0o700)
	_ = os.MkdirAll(claude, 0o700)
	os.Setenv("HOME", home)
	os.Setenv("CAVE_TOOLS_DATA_DIR", data)
	os.Setenv("CLAUDE_CONFIG_DIR", claude)
	os.Setenv("CAVE_TOOLS_DAEMON", "0")
	code := m.Run()
	os.RemoveAll(root)
	os.Exit(code)
}

// sideDirs holds one test's isolated HOME/data/claude directories for one
// implementation.
type sideDirs struct {
	root       string
	home       string
	data       string
	claude     string
	bloodHome  string
	bloodData  string
	bloodClaud string
	work       string
	shared     string
}

func mkSide(base string) (home, data, claude string, err error) {
	home = filepath.Join(base, "home")
	data = filepath.Join(base, "data")
	claude = filepath.Join(base, "claude")
	for _, p := range []string{home, data, claude} {
		if err = os.MkdirAll(p, 0o700); err != nil {
			return
		}
	}
	return
}

func newSideDirs(t *testing.T, name string) sideDirs {
	t.Helper()
	root := t.TempDir()
	goHome, goData, goClaude, err := mkSide(filepath.Join(root, name+"-go"))
	if err != nil {
		t.Fatalf("mkdir go side: %v", err)
	}
	bloodHome, bloodData, bloodClaude, err := mkSide(filepath.Join(root, name+"-blood"))
	if err != nil {
		t.Fatalf("mkdir blood side: %v", err)
	}
	d := sideDirs{
		root:       root,
		home:       goHome,
		data:       goData,
		claude:     goClaude,
		bloodHome:  bloodHome,
		bloodData:  bloodData,
		bloodClaud: bloodClaude,
		work:       filepath.Join(root, "work"),
		shared:     filepath.Join(root, "shared"),
	}
	for _, p := range []string{d.work, d.shared} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
	}
	return d
}

func sideEnv(d sideDirs, goSide bool, goHelper bool) []string {
	env := make([]string, 0, len(os.Environ())+5)
	for _, entry := range os.Environ() {
		key := entry
		if i := strings.IndexByte(entry, '='); i >= 0 {
			key = entry[:i]
		}
		if key == "HOME" || key == "CAVE_TOOLS_DATA_DIR" || key == "CLAUDE_CONFIG_DIR" || key == "CAVE_TOOLS_DAEMON" || key == "BASHJOBS_GO_HELPER" {
			continue
		}
		env = append(env, entry)
	}
	home, data, claude := d.bloodHome, d.bloodData, d.bloodClaud
	if goSide {
		home, data, claude = d.home, d.data, d.claude
	}
	env = append(env,
		"HOME="+home,
		"CAVE_TOOLS_DATA_DIR="+data,
		"CLAUDE_CONFIG_DIR="+claude,
		"CAVE_TOOLS_DAEMON=0",
	)
	if goHelper {
		env = append(env, "BASHJOBS_GO_HELPER=1")
	}
	return env
}

type sideResponse struct {
	Ok     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func runSideProcess(t *testing.T, binary string, d sideDirs, goHelper bool, requests []map[string]any) []sideResponse {
	t.Helper()
	var stdin strings.Builder
	for _, req := range requests {
		line, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		stdin.Write(line)
		stdin.WriteByte('\n')
	}
	cmd := exec.Command(binary)
	cmd.Stdin = strings.NewReader(stdin.String())
	cmd.Dir = d.work
	cmd.Env = sideEnv(d, goHelper, goHelper)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("side process %s failed: %v\nstderr: %s", binary, err, stderr.String())
	}
	var out []sideResponse
	dec := json.NewDecoder(bufio.NewReader(strings.NewReader(stdout.String())))
	dec.UseNumber()
	for {
		var resp sideResponse
		err := dec.Decode(&resp)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("decode side response %q: %v", stdout.String(), err)
		}
		out = append(out, resp)
	}
	if len(out) != len(requests) {
		t.Fatalf("side answered %d of %d requests; stderr: %s\nstdout: %s", len(out), len(requests), stderr.String(), stdout.String())
	}
	return out
}

// runBoth runs the same JSON-lines requests against the Blood probe and the
// Go helper, each with its own temp HOME/data directories, and returns both
// response lists.
func runBoth(t *testing.T, d sideDirs, requests []map[string]any) (goResps, bloodResps []sideResponse) {
	t.Helper()
	goResps = runSideProcess(t, os.Args[0], d, true, requests)
	bloodResps = runSideProcess(t, probeBin, d, false, requests)
	return goResps, bloodResps
}

func mustResult(t *testing.T, resp sideResponse) json.RawMessage {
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
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %q: %v", string(raw), err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	return string(out)
}

func compareResponses(t *testing.T, label string, goResps, bloodResps []sideResponse) {
	t.Helper()
	if len(goResps) != len(bloodResps) {
		t.Fatalf("%s: response count go=%d blood=%d", label, len(goResps), len(bloodResps))
	}
	for i := range goResps {
		g, b := goResps[i], bloodResps[i]
		if g.Ok != b.Ok {
			t.Fatalf("%s[%d] ok mismatch: go=%v(%s) blood=%v(%s)", label, i, g.Ok, g.Error, b.Ok, b.Error)
		}
		if !g.Ok {
			if g.Error != b.Error {
				t.Fatalf("%s[%d] error mismatch:\n go:   %q\n blood: %q", label, i, g.Error, b.Error)
			}
			continue
		}
		if gs, bs := canonical(t, g.Result), canonical(t, b.Result); gs != bs {
			t.Fatalf("%s[%d] result mismatch:\n go:   %s\n blood: %s", label, i, gs, bs)
		}
	}
}

func compareCanonical(t *testing.T, label string, want, got []byte) {
	t.Helper()
	w, g := canonical(t, want), canonical(t, got)
	if w != g {
		t.Fatalf("%s mismatch:\n go:   %s\n blood: %s", label, w, g)
	}
}

func resultText(t *testing.T, result json.RawMessage) string {
	t.Helper()
	var obj struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(result, &obj); err != nil {
		t.Fatalf("decode tool result %s: %v", string(result), err)
	}
	if len(obj.Content) == 0 {
		return ""
	}
	return obj.Content[0].Text
}

func resultIsError(t *testing.T, result json.RawMessage) bool {
	t.Helper()
	var obj struct {
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(result, &obj); err != nil {
		t.Fatalf("decode tool result %s: %v", string(result), err)
	}
	return obj.IsError
}

var _ = bufio.NewReader
