//go:build parityblood

package cliui

// Whole-process differential: the real Go CLI binary (go/cmd/cave-tools-go)
// against the Blood CLI process entry (blood run cave.main).
// stdout, stderr and exit code are compared byte for byte after replacing the
// sandbox roots and the documented nondeterministic values.

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// processSandbox is one side's private HOME/data/config/runtime/cache dirs.
type processSandbox struct {
	root   string
	home   string
	data   string
	claude string
	tmp    string
	run    string
	cache  string
	bin    string
	cwd    string
}

func newProcessSandbox(t *testing.T, label string) *processSandbox {
	t.Helper()
	root := t.TempDir()
	s := &processSandbox{
		root:   root,
		home:   filepath.Join(root, "home"),
		data:   filepath.Join(root, "data"),
		claude: filepath.Join(root, "claude"),
		tmp:    filepath.Join(root, "tmp"),
		run:    filepath.Join(root, "run"),
		cache:  filepath.Join(root, "cache"),
		bin:    filepath.Join(root, "bin"),
		cwd:    filepath.Join(root, "cwd"),
	}
	for _, dir := range []string{s.home, s.data, s.claude, s.tmp, s.run, s.cache, s.bin, s.cwd} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("sandbox %s: %v", label, err)
		}
	}
	return s
}

// toolchainCache is the user's cache root that holds the Blood compiler store.
func toolchainCache() string {
	if v := os.Getenv("XDG_CACHE_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache")
}

// bloodRunCacheDir is a private 0700 cache root for `blood run` compiler caches,
// so group-writable user cache dirs never emit fallback warnings on stderr.
var bloodRunCacheDir string

// environ is the complete environment for one side.
func (s *processSandbox) environ(extra map[string]string) []string {
	pkgCache := os.Getenv("BLOOD_PKG_CACHE")
	if pkgCache == "" {
		pkgCache = filepath.Join(toolchainCache(), "blood", "v1", "pkgs")
	}
	values := map[string]string{
		"PATH":   s.bin + ":" + basePathEnv,
		"HOME":   s.home,
		"TMPDIR": s.tmp,
		// Package store stays in the user's cache; object/toolchain cache uses
		// the private 0700 bloodRunCacheDir. The CLI's own dirs are sandboxed.
		"XDG_CACHE_HOME":        toolchainCache(),
		"BLOOD_CACHE_DIR":       bloodRunCacheDir,
		"BLOOD_PKG_CACHE":       pkgCache,
		"XDG_RUNTIME_DIR":       s.run,
		"CAVE_TOOLS_DATA_DIR":   s.data,
		"CLAUDE_CONFIG_DIR":     s.claude,
		"NO_COLOR":              "",
		"FORCE_COLOR":           "",
		"CAVE_TOOLS_ASCII":      "",
		"CAVE_TOOLS_STATUS_RTK": "",
		"CAVE_RAW":              "",
		"CAVE_TOOLS_DAEMON":     "0",
		"CAVE_TOOLS_PROFILE":    "",
		"TERM":                  "dumb",
		"LANG":                  "C",
		"USER":                  "tester",
		"SHELL":                 "/bin/sh",
	}
	for key, value := range extra {
		values[key] = value
	}
	out := make([]string, 0, len(values))
	for key, value := range values {
		out = append(out, key+"="+value)
	}
	return out
}

// parityCwd is the cwd for the Blood process: a subdirectory of the Blood
// package (blood run must be at or below package.blood). Both sides get an
// empty cwd; only relative file writes (init) observe it.
func parityCwd(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "blood", "cave"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".parity-cwd")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// processResult is one captured invocation.
type processResult struct {
	stdout string
	stderr string
	code   int
}

// runProcess executes one side and captures its streams.
func runProcess(t *testing.T, name string, argv []string, env []string, cwd string, stdin []byte, closeAfterLines int) processResult {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Dir = cwd
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	var stdout bytes.Buffer
	if closeAfterLines > 0 {
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatalf("%s stdout pipe: %v", name, err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatalf("%s start: %v", name, err)
		}
		reader := bufio.NewReader(pipe)
		for i := 0; i < closeAfterLines; i++ {
			if _, err := reader.ReadString('\n'); err != nil {
				break
			}
		}
		_ = pipe.Close()
		err = cmd.Wait()
		return processResult{stdout: stdout.String(), stderr: stderr.String(), code: exitCode(err)}
	}
	cmd.Stdout = &stdout
	err := cmd.Run()
	return processResult{stdout: stdout.String(), stderr: stderr.String(), code: exitCode(err)}
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode()
	}
	return -1
}

// bloodCLIArgv is the Blood process invocation for the given CLI args.
func bloodCLIArgv(args []string) []string {
	argv := []string{"blood", "run", "cave.main", "--"}
	return append(argv, args...)
}

// bloodCLI runs the Blood process entry.
func bloodCLI(t *testing.T, s *processSandbox, args []string, stdin []byte, extra map[string]string, closeAfter int) processResult {
	t.Helper()
	bloodTool, err := findBloodTool()
	if err != nil {
		t.Fatalf("find blood: %v", err)
	}
	argv := bloodCLIArgv(args)
	argv[0] = bloodTool
	return runProcess(t, "blood", argv, s.environ(extra), parityCwd(t), stdin, closeAfter)
}

// goCLI runs the Go reference binary.
func goCLI(t *testing.T, s *processSandbox, args []string, stdin []byte, extra map[string]string, closeAfter int) processResult {
	t.Helper()
	return runProcess(t, "go", append([]string{goCLIBin}, args...), s.environ(extra), s.cwd, stdin, closeAfter)
}

var (
	statusAgeRE  = regexp.MustCompile(`updated \d+[smh] ago`)
	statusAge2RE = regexp.MustCompile(`\d+s ago`)
	jobIDRE      = regexp.MustCompile(`j[0-9a-z]+`)
	pidRE        = regexp.MustCompile(`pid=\d+`)
	cliSessionRE = regexp.MustCompile(`cli-\d+-[0-9a-f]{8}`)
	isoStampRE   = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z`)
	uuidRE       = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

// normalizeProcess replaces sandbox roots and known nondeterministic values.
func normalizeProcess(text string, roots map[string]string) string {
	out := text
	keys := make([]string, 0, len(roots))
	for root := range roots {
		keys = append(keys, root)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, root := range keys {
		out = strings.ReplaceAll(out, root, roots[root])
	}
	out = statusAgeRE.ReplaceAllString(out, "updated <AGE> ago")
	out = statusAge2RE.ReplaceAllString(out, "<AGE>s ago")
	out = jobIDRE.ReplaceAllString(out, "<JOB>")
	out = pidRE.ReplaceAllString(out, "pid=<PID>")
	out = cliSessionRE.ReplaceAllString(out, "cli-<PID>-<RAND>")
	out = isoStampRE.ReplaceAllString(out, "<ISO>")
	out = uuidRE.ReplaceAllString(out, "<UUID>")
	out = regexp.MustCompile(`\d+s(\s+pid=)`).ReplaceAllString(out, "<SECS>s$1")
	return out
}

// acceptVersionName maps Blood's own program name in --version output to Go's;
// any other text fails.
func acceptVersionName(t *testing.T, args []string, text string) string {
	t.Helper()
	if len(args) != 1 || args[0] != "--version" {
		return text
	}
	if strings.Count(text, "cave-tools-blood ") != 1 {
		t.Fatalf("Blood --version must name cave-tools-blood once: %q", text)
	}
	return strings.Replace(text, "cave-tools-blood ", "cave-tools-go ", 1)
}

// compareProcess runs the same CLI args on both sides and compares bytes.
func compareProcess(t *testing.T, args []string, stdin []byte, extra map[string]string, setup func(goSide, bloodSide *processSandbox)) {
	t.Helper()
	goSide := newProcessSandbox(t, "go")
	bloodSide := newProcessSandbox(t, "blood")
	if setup != nil {
		setup(goSide, bloodSide)
	}
	want := goCLI(t, goSide, args, stdin, extra, 0)
	got := bloodCLI(t, bloodSide, args, stdin, extra, 0)
	roots := map[string]string{goSide.root: "<ROOT>", bloodSide.root: "<ROOT>"}
	wantOut := normalizeProcess(want.stdout, roots)
	gotOut := acceptVersionName(t, args, normalizeProcess(got.stdout, roots))
	wantErr := normalizeProcess(want.stderr, roots)
	gotErr := normalizeProcess(got.stderr, roots)
	if wantOut != gotOut || wantErr != gotErr || want.code != got.code {
		t.Fatalf("process %v differs:\n go:    code=%d stdout=%q stderr=%q\n blood: code=%d stdout=%q stderr=%q",
			args, want.code, wantOut, wantErr, got.code, gotOut, gotErr)
	}
}

// compareProcessAcceptStatusLine is compareProcess allowing the one built-in
// search status line in Blood status output.
func compareProcessAcceptStatusLine(t *testing.T, args []string, stdin []byte, extra map[string]string, setup func(goSide, bloodSide *processSandbox)) {
	t.Helper()
	goSide := newProcessSandbox(t, "go")
	bloodSide := newProcessSandbox(t, "blood")
	if setup != nil {
		setup(goSide, bloodSide)
	}
	want := goCLI(t, goSide, args, stdin, extra, 0)
	got := bloodCLI(t, bloodSide, args, stdin, extra, 0)
	roots := map[string]string{goSide.root: "<ROOT>", bloodSide.root: "<ROOT>"}
	wantOut := normalizeProcess(want.stdout, roots)
	gotOut := acceptBuiltinStatusLine(t, normalizeProcess(got.stdout, roots))
	wantErr := normalizeProcess(want.stderr, roots)
	gotErr := normalizeProcess(got.stderr, roots)
	if wantOut != gotOut || wantErr != gotErr || want.code != got.code {
		t.Fatalf("process %v differs:\n go:    code=%d stdout=%q stderr=%q\n blood: code=%d stdout=%q stderr=%q",
			args, want.code, wantOut, wantErr, got.code, gotOut, gotErr)
	}
}

// compareProcessFull is compareProcess but also hands both sides their own
// sandbox for a post-run side-effect comparison.
func compareProcessWithCheck(t *testing.T, args []string, stdin []byte, extra map[string]string, setup func(goSide, bloodSide *processSandbox), check func(t *testing.T, goSide, bloodSide *processSandbox)) {
	t.Helper()
	goSide := newProcessSandbox(t, "go")
	bloodSide := newProcessSandbox(t, "blood")
	if setup != nil {
		setup(goSide, bloodSide)
	}
	want := goCLI(t, goSide, args, stdin, extra, 0)
	got := bloodCLI(t, bloodSide, args, stdin, extra, 0)
	roots := map[string]string{goSide.root: "<ROOT>", bloodSide.root: "<ROOT>", goSide.cwd: "<CWD>", parityCwd(t): "<CWD>"}
	if normalizeProcess(want.stdout, roots) != normalizeProcess(got.stdout, roots) ||
		normalizeProcess(want.stderr, roots) != normalizeProcess(got.stderr, roots) || want.code != got.code {
		t.Fatalf("process %v differs:\n go:    code=%d stdout=%q stderr=%q\n blood: code=%d stdout=%q stderr=%q",
			args, want.code, normalizeProcess(want.stdout, roots), normalizeProcess(want.stderr, roots), got.code, normalizeProcess(got.stdout, roots), normalizeProcess(got.stderr, roots))
	}
	if check != nil {
		check(t, goSide, bloodSide)
	}
}

func TestProcessBasics(t *testing.T) {
	cases := [][]string{
		{"--version"},
		{"help"},
		{"help", "read"},
		{"help", "bash"},
		{"help", "apply_patch"},
		{"bogus"},
		{"bogus", "--flag"},
		{"bench"},
		{"daemon", "bogus"},
		{"tool"},
		{"help", "nope"},
		{"read"},
	}
	for _, args := range cases {
		args := args
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			compareProcess(t, args, nil, nil, nil)
		})
	}
}

func TestProcessStatusEmpty(t *testing.T) {
	compareProcessAcceptStatusLine(t, []string{"status"}, nil, nil, nil)
	compareProcessAcceptStatusLine(t, []string{"status", "--verbose"}, nil, nil, nil)
	compareProcessAcceptStatusLine(t, []string{"status", "-v"}, nil, map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1"}, nil)
	compareProcessAcceptStatusLine(t, []string{"status"}, nil, map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1"}, nil)
	compareProcessAcceptStatusLine(t, []string{"status"}, nil, map[string]string{"FORCE_COLOR": "1"}, nil)
	compareProcessAcceptStatusLine(t, []string{"status"}, nil, map[string]string{"CAVE_TOOLS_STATUS_RTK": "0"}, nil)
	compareProcessWithCheck(t, []string{"status", "--emit-statusline"}, nil, nil, nil, func(t *testing.T, goSide, bloodSide *processSandbox) {
		goBadge, goErr := os.ReadFile(filepath.Join(goSide.claude, ".cave-tools-statusline-suffix"))
		bloodBadge, bloodErr := os.ReadFile(filepath.Join(bloodSide.claude, ".cave-tools-statusline-suffix"))
		if (goErr == nil) != (bloodErr == nil) {
			t.Fatalf("badge presence differs: go=%v blood=%v", goErr, bloodErr)
		}
		if goErr == nil && string(goBadge) != string(bloodBadge) {
			t.Fatalf("badge differs: go=%q blood=%q", goBadge, bloodBadge)
		}
	})
}

func TestProcessStatusWithData(t *testing.T) {
	seed := func(s *processSandbox) {
		// One real tool call records compression stats in this sandbox.
		res := runProcess(t, "seed", append([]string{goCLIBin}, "bash", "echo", "hi"), s.environ(nil), s.cwd, nil, 0)
		if res.code != 0 {
			t.Fatalf("seed go: %+v", res)
		}
	}
	seedBlood := func(s *processSandbox) {
		bloodTool, _ := findBloodTool()
		argv := bloodCLIArgv([]string{"bash", "echo", "hi"})
		argv[0] = bloodTool
		res := runProcess(t, "seed", argv, s.environ(nil), parityCwd(t), nil, 0)
		if res.code != 0 {
			t.Fatalf("seed blood: %+v", res)
		}
	}
	for _, args := range [][]string{{"status"}, {"status", "--verbose"}} {
		args := args
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			goSide := newProcessSandbox(t, "go")
			bloodSide := newProcessSandbox(t, "blood")
			seed(goSide)
			seedBlood(bloodSide)
			want := goCLI(t, goSide, args, nil, nil, 0)
			got := bloodCLI(t, bloodSide, args, nil, nil, 0)
			roots := map[string]string{goSide.root: "<ROOT>", bloodSide.root: "<ROOT>"}
			wantOut := normalizeProcess(want.stdout, roots)
			gotOut := acceptBuiltinStatusLine(t, normalizeProcess(got.stdout, roots))
			if wantOut != gotOut || want.code != got.code {
				t.Fatalf("status differs:\n go:    code=%d\n%s\n blood: code=%d\n%s", want.code, wantOut, got.code, gotOut)
			}
		})
	}
}

func TestProcessRaw(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		stdin []byte
		env   map[string]string
	}{
		{"echo", []string{"raw", "echo", "hi"}, nil, nil},
		{"single-arg", []string{"raw", "printf 'a b\\n'"}, nil, nil},
		{"stderr", []string{"raw", "echo err >&2"}, nil, nil},
		{"stdin", []string{"raw", "cat"}, []byte("piped input\n"), nil},
		{"exit7", []string{"raw", "exit 7"}, nil, nil},
		{"signal", []string{"raw", "kill -TERM $$"}, nil, nil},
		{"missing-shell", []string{"raw", "true"}, nil, map[string]string{"SHELL": "/nonexistent/bash"}},
		{"usage", []string{"raw"}, nil, nil},
		{"dash-dash", []string{"raw", "--", "echo", "x"}, nil, nil},
		{"multi-arg", []string{"raw", "echo", "a b", "c"}, nil, nil},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			compareProcess(t, tc.args, tc.stdin, tc.env, nil)
		})
	}
}

func TestProcessFilter(t *testing.T) {
	big := strings.Repeat("same noisy line\n", 300000) // 5 MB
	cases := []struct {
		name  string
		stdin []byte
		env   map[string]string
	}{
		{"invalid-json", []byte("not json"), nil},
		{"missing-fields", []byte(`{"stdout":"x"}`), nil},
		{"not-an-object", []byte(`[]`), nil},
		{"no-json-flag", []byte(`{}`), nil},
		{"simple", []byte(`{"command":"echo hi","stdout":"hi\n","stderr":"","exitCode":0}`), nil},
		{"big", []byte(`{"command":"make","stdout":` + mustJSONText(big) + `,"stderr":"","exitCode":0}`), nil},
		{"redact", []byte(`{"command":"x","stdout":"token=ghp_abcdefghijklmnopqrstuvwxyz0123456789","stderr":"s"}`), nil},
		{"colored", []byte(`{"command":"x","stdout":"\u001b[31mred\u001b[0m\n","stderr":"\u001b[1mbold\u001b[0m"}`), map[string]string{"FORCE_COLOR": "1"}},
		{"bom", []byte("\ufeff{\"command\":\"x\",\"stdout\":\"y\"}"), nil},
		{"crlf", []byte("{\"command\":\"x\",\"stdout\":\"a\\r\\nb\",\"stderr\":\"c\\r\\n\"}"), nil},
		{"invalid-utf8", []byte("{\"command\":\"x\",\"stdout\":\"a\xffb\xf0\x9f\",\"stderr\":\"\x80\"}"), nil},
		{"u2028", []byte("{\"command\":\"x\",\"stdout\":\"a\u2028b\u2029c\"}"), nil},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			compareProcess(t, []string{"filter", "--json", "--session", "s1"}, tc.stdin, tc.env, nil)
		})
	}
}

func mustJSONText(s string) string {
	out, _ := jsonMarshalNoEscape(s)
	return out
}

func jsonMarshalNoEscape(s string) (string, error) {
	var buffer bytes.Buffer
	buffer.WriteString("\"")
	for _, r := range s {
		switch r {
		case '"':
			buffer.WriteString("\\\"")
		case '\\':
			buffer.WriteString("\\\\")
		case '\n':
			buffer.WriteString("\\n")
		case '\r':
			buffer.WriteString("\\r")
		case '\t':
			buffer.WriteString("\\t")
		default:
			buffer.WriteRune(r)
		}
	}
	buffer.WriteString("\"")
	return buffer.String(), nil
}

func TestProcessInit(t *testing.T) {
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		_ = os.Remove(filepath.Join(parityCwd(t), name))
	}
	compareProcessWithCheck(t, []string{"init"}, nil, nil, nil, func(t *testing.T, goSide, bloodSide *processSandbox) {
		for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
			goFile, goErr := os.ReadFile(filepath.Join(goSide.cwd, name))
			bloodFile, bloodErr := os.ReadFile(filepath.Join(parityCwd(t), name))
			_ = os.Remove(filepath.Join(parityCwd(t), name))
			if (goErr == nil) != (bloodErr == nil) {
				t.Fatalf("%s presence differs: go=%v blood=%v", name, goErr, bloodErr)
			}
			if goErr == nil && string(goFile) != string(bloodFile) {
				t.Fatalf("%s content differs", name)
			}
		}
	})
	// Second run: both files already exist. The Blood cwd is recreated empty
	// above, so seed both sides first.
	goSide := newProcessSandbox(t, "go")
	bloodSide := newProcessSandbox(t, "blood")
	goCLI(t, goSide, []string{"init"}, nil, nil, 0)
	bloodCLI(t, bloodSide, []string{"init"}, nil, nil, 0)
	want := goCLI(t, goSide, []string{"init"}, nil, nil, 0)
	got := bloodCLI(t, bloodSide, []string{"init"}, nil, nil, 0)
	if want.stdout != got.stdout || want.code != got.code {
		t.Fatalf("second init differs:\n go:    code=%d stdout=%q\n blood: code=%d stdout=%q", want.code, want.stdout, got.code, got.stdout)
	}
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		_ = os.Remove(filepath.Join(parityCwd(t), name))
	}
}

func TestProcessErrors(t *testing.T) {
	for _, args := range [][]string{
		{"errors"},
		{"errors", "--limit", "3"},
		{"errors", "--limit=5"},
		{"errors", "--limit", "0"},
		{"errors", "--limit", "abc"},
		{"errors", "--bogus"},
		{"errors", "extra"},
	} {
		args := args
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			compareProcess(t, args, nil, nil, nil)
		})
	}
}

func TestProcessBins(t *testing.T) {
	setup := func(goSide, bloodSide *processSandbox) {
		for _, s := range []*processSandbox{goSide, bloodSide} {
			for _, name := range []string{"rg", "fd"} {
				if err := os.WriteFile(filepath.Join(s.bin, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	compareProcess(t, []string{"bins"}, nil, map[string]string{"CAVE_TOOLS_SEARCH": "external"}, setup)
}

func TestProcessStdinArguments(t *testing.T) {
	_ = os.Remove(filepath.Join(parityCwd(t), "file.txt"))
	compareProcessWithCheck(t, []string{"write", "file.txt", "-"}, []byte("from stdin\n"), nil, nil, func(t *testing.T, goSide, bloodSide *processSandbox) {
		goFile, goErr := os.ReadFile(filepath.Join(goSide.cwd, "file.txt"))
		bloodFile, bloodErr := os.ReadFile(filepath.Join(parityCwd(t), "file.txt"))
		_ = os.Remove(filepath.Join(parityCwd(t), "file.txt"))
		if goErr != nil || bloodErr != nil {
			t.Fatalf("written file: go=%v blood=%v", goErr, bloodErr)
		}
		if string(goFile) != string(bloodFile) {
			t.Fatalf("file differs: go=%q blood=%q", goFile, bloodFile)
		}
	})
}

func TestProcessJobs(t *testing.T) {
	startJob := func(bin []string, s *processSandbox, blood bool) string {
		var res processResult
		if blood {
			bloodTool, _ := findBloodTool()
			argv := append([]string{bloodTool}, bin...)
			res = runProcess(t, "start", argv, s.environ(nil), parityCwd(t), nil, 0)
		} else {
			res = runProcess(t, "start", bin, s.environ(nil), s.cwd, nil, 0)
		}
		for _, line := range strings.Split(res.stdout, "\n") {
			if strings.HasPrefix(line, "jobId: ") {
				return strings.TrimSpace(strings.TrimPrefix(line, "jobId: "))
			}
		}
		t.Fatalf("no job id in %q (stderr %q)", res.stdout, res.stderr)
		return ""
	}
	goSide := newProcessSandbox(t, "go")
	bloodSide := newProcessSandbox(t, "blood")
	goID := startJob([]string{goCLIBin, "bash_start", "--command", "echo job-output", "--description", "parity job"}, goSide, false)
	bloodTool, _ := findBloodTool()
	bloodID := startJob([]string{"run", "cave.main", "--", "bash_start", "--command", "echo job-output", "--description", "parity job"}, bloodSide, true)
	_ = bloodTool
	if goID == "" || bloodID == "" {
		t.Fatalf("missing ids: go=%q blood=%q", goID, bloodID)
	}
	// Both processes now own a real job row. Compare the list after
	// normalization, then log/kill each side's own id.
	listGo := goCLI(t, goSide, []string{"jobs"}, nil, nil, 0)
	listBlood := bloodCLI(t, bloodSide, []string{"jobs"}, nil, nil, 0)
	roots := map[string]string{goSide.root: "<ROOT>", bloodSide.root: "<ROOT>"}
	if normalizeProcess(listGo.stdout, roots) != normalizeProcess(listBlood.stdout, roots) {
		t.Fatalf("jobs differs:\n go:    %q\n blood: %q", normalizeProcess(listGo.stdout, roots), normalizeProcess(listBlood.stdout, roots))
	}
	logGo := goCLI(t, goSide, []string{"jobs", "log", goID, "5"}, nil, nil, 0)
	logBlood := bloodCLI(t, bloodSide, []string{"jobs", "log", bloodID, "5"}, nil, nil, 0)
	if logGo.code != logBlood.code {
		t.Fatalf("jobs log code: go=%d blood=%d", logGo.code, logBlood.code)
	}
	killGo := goCLI(t, goSide, []string{"jobs", "kill", goID}, nil, nil, 0)
	killBlood := bloodCLI(t, bloodSide, []string{"jobs", "kill", bloodID}, nil, nil, 0)
	if normalizeProcess(killGo.stdout, roots) != normalizeProcess(killBlood.stdout, roots) || killGo.code != killBlood.code {
		t.Fatalf("jobs kill differs:\n go:    code=%d %q\n blood: code=%d %q", killGo.code, normalizeProcess(killGo.stdout, roots), killBlood.code, normalizeProcess(killBlood.stdout, roots))
	}
}

func TestProcessClosedStdoutPipe(t *testing.T) {
	// `yes x` keeps writing until the reader closes the pipe, so both
	// processes see SIGPIPE on their inherited stdout.
	goSide := newProcessSandbox(t, "go")
	bloodSide := newProcessSandbox(t, "blood")
	want := runProcess(t, "go", []string{goCLIBin, "raw", "yes x"}, goSide.environ(nil), goSide.cwd, nil, 1)
	got := runProcess(t, "blood", []string{findBloodToolOrFatal(t), "run", "cave.main", "--", "raw", "yes x"}, bloodSide.environ(nil), parityCwd(t), nil, 1)
	// The Go process is expected to die of SIGPIPE (141) or exit 0 depending
	// on how the write races; record both and require the same.
	t.Logf("closed pipe: go code=%d stderr=%q; blood code=%d stderr=%q", want.code, want.stderr, got.code, got.stderr)
	if want.code != got.code {
		t.Fatalf("closed stdout pipe exit differs: go=%d blood=%d", want.code, got.code)
	}
}

func findBloodToolOrFatal(t *testing.T) string {
	t.Helper()
	tool, err := findBloodTool()
	if err != nil {
		t.Fatalf("find blood: %v", err)
	}
	return tool
}
