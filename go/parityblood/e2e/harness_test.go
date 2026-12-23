//go:build parityblood

// Twin-sandbox harness for Go-vs-Blood black-box differentials. Each side gets
// an identical fixture tree and its own private data/home/runtime/claude dirs.
// Commands run with the fixture root as cwd; stdout, stderr and exit codes are
// compared after only the documented path/nondeterminism normalizations below,
// and the fixture and Claude-config trees are snapshotted as side effects.
package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// fixtureFile is one file or symlink in a sandbox fixture.
type fixtureFile struct {
	Content string
	// Mode defaults to 0o644 for files. Directories default to 0o755.
	Mode fs.FileMode
	// Symlink replaces the file with a symlink to this target.
	Symlink string
}

// fixtureSpec is the shared tree both sides start from.
type fixtureSpec struct {
	Files map[string]fixtureFile
	Dirs  []string
}

// baseFixture is the small tree most CLI cases use.
func baseFixture() fixtureSpec {
	return fixtureSpec{
		Files: map[string]fixtureFile{
			"note.txt": {
				Content: "alpha\nbeta token\nGamma 42\n",
			},
			"code.ts": {
				Content: "export const x = 1;\nexport function f(a) {\n  return a;\n}\n// comment\nexport async function g() {}\n",
			},
			"lines.txt": {
				Content: "one\ntwo\nthree\nfour\nfive\n",
			},
			"crlf.txt": {
				Content: "first\r\nsecond\r\n",
			},
			"nonl.txt": {
				Content: "no newline at end",
			},
			"unicode.txt": {
				Content: "héllo wörld\n日本\n",
			},
			"sub/a.txt": {
				Content: "needle one\nother\nneedle two\n",
			},
			"sub/b.md": {
				Content: "markdown needle\n",
			},
			"binary.bin": {
				Content: "a\x00b\n",
			},
			"img.png": {
				Content: "\x89PNG\r\n\x1a\n" + strings.Repeat("0", 64),
			},
			"doc.pdf": {
				Content: "%PDF-1.4\nfake pdf\n",
			},
			"empty.txt": {
				Content: "",
			},
		},
		Dirs: []string{"emptydir", "existingdir"},
	}
}

// fixtureWith adds files to the base fixture.
func fixtureWith(extra map[string]fixtureFile) fixtureSpec {
	fixture := baseFixture()
	for name, spec := range extra {
		if fixture.Files == nil {
			fixture.Files = map[string]fixtureFile{}
		}
		fixture.Files[name] = spec
	}
	return fixture
}

// outcome is one process run's observable result.
type outcome struct {
	stdout string
	stderr string
	code   int
}

// side is one implementation's private sandbox.
type side struct {
	label    string
	binary   string
	prefix   []string
	root     string
	data     string
	home     string
	runDir   string
	claude   string
	extraEnv map[string]string
}

// newSide creates a sandbox for one implementation and seeds fixture into root.
func newSide(t *testing.T, label, binary string, prefix []string, fixture fixtureSpec) *side {
	t.Helper()
	base := t.TempDir()
	paths := map[string]string{
		"root":   filepath.Join(base, "root"),
		"data":   filepath.Join(base, "data"),
		"home":   filepath.Join(base, "home"),
		"run":    filepath.Join(base, "run"),
		"claude": filepath.Join(base, "claude"),
	}
	for _, dir := range paths {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	resolved := make(map[string]string, len(paths))
	for key, dir := range paths {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			real = dir
		}
		resolved[key] = real
	}
	seedFixture(t, resolved["root"], fixture)
	return &side{
		label:  label,
		binary: binary,
		prefix: prefix,
		root:   resolved["root"],
		data:   resolved["data"],
		home:   resolved["home"],
		runDir: resolved["run"],
		claude: resolved["claude"],
	}
}

// seedFixture writes the fixture tree below root.
func seedFixture(t *testing.T, root string, fixture fixtureSpec) {
	t.Helper()
	for _, dir := range fixture.Dirs {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatalf("mkdir fixture %s: %v", dir, err)
		}
	}
	names := make([]string, 0, len(fixture.Files))
	for name := range fixture.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		spec := fixture.Files[name]
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", name, err)
		}
		if spec.Symlink != "" {
			if err := os.Symlink(spec.Symlink, full); err != nil {
				t.Fatalf("symlink %s: %v", name, err)
			}
			continue
		}
		mode := spec.Mode
		if mode == 0 {
			mode = 0o644
		}
		if err := os.WriteFile(full, []byte(spec.Content), mode); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		if err := os.Chmod(full, mode); err != nil {
			t.Fatalf("chmod %s: %v", name, err)
		}
	}
}

// cleanEnv returns a deterministic environment without developer CAVE_*,
// window-manager, proxy or secret variables, so the suite stays hermetic.
func cleanEnv(extra map[string]string) map[string]string {
	env := map[string]string{
		"PATH":    os.Getenv("PATH"),
		"TMPDIR":  os.Getenv("TMPDIR"),
		"LANG":    "C.UTF-8",
		"LC_ALL":  "C.UTF-8",
		"TZ":      "UTC",
		"SHELL":   "/bin/sh",
		"USER":    os.Getenv("USER"),
		"LOGNAME": os.Getenv("LOGNAME"),
	}
	for _, key := range []string{"SystemRoot", "ComSpec", "PATHEXT", "USERPROFILE", "WINDIR"} {
		if value := os.Getenv(key); value != "" {
			env[key] = value
		}
	}
	for key, value := range extra {
		env[key] = value
	}
	return env
}

// baseEnv is the isolated environment for one side. The suite sets
// CAVE_TOOLS_DAEMON=0 unless a test opts into the daemon.
func (s *side) baseEnv(extra map[string]string) map[string]string {
	merged := map[string]string{
		"CAVE_TOOLS_DATA_DIR":   s.data,
		"CLAUDE_CONFIG_DIR":     s.claude,
		"XDG_RUNTIME_DIR":       s.runDir,
		"HOME":                  s.home,
		"CAVE_TOOLS_DAEMON":     "0",
		"CAVE_TOOLS_STATUS_RTK": "0",
		"CAVE_TOOLS_ERROR_LOG":  "1",
	}
	for key, value := range s.extraEnv {
		merged[key] = value
	}
	for key, value := range extra {
		merged[key] = value
	}
	return cleanEnv(merged)
}

// envSlice renders a map as KEY=VALUE entries sorted by key.
func flattenEnv(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	flat := make([]string, 0, len(keys))
	for _, key := range keys {
		flat = append(flat, key+"="+env[key])
	}
	return flat
}

// runCommandOutcome runs binary+prefix with argv in cwd and a merged env.
func runCommandOutcome(t *testing.T, binary string, prefix []string, cwd string, env map[string]string, stdin string, args ...string) outcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	full := append(append([]string{}, prefix...), args...)
	cmd := exec.CommandContext(ctx, binary, full...)
	cmd.Dir = cwd
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = flattenEnv(env)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run %s %v: %v", binary, full, err)
		}
		code = exitErr.ExitCode()
	}
	if ctx.Err() != nil {
		t.Fatalf("%s %v timed out: %v", binary, full, ctx.Err())
	}
	return outcome{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

// run executes one CLI step in the side's fixture root.
func (s *side) run(t *testing.T, args []string, stdin string, extraEnv map[string]string) outcome {
	t.Helper()
	return runCommandOutcome(t, s.binary, s.prefix, s.root, s.baseEnv(extraEnv), stdin, args...)
}

// normalize replaces implementation-private absolute paths with placeholders.
// This is the temp-path normalization: each side gets its own t.TempDir().
func (s *side) normalize(text string) string {
	replacements := []string{
		s.claude, "<CLAUDE>",
		s.data, "<DATA>",
		s.home, "<HOME>",
		s.runDir, "<RUN>",
		s.root, "<ROOT>",
	}
	return strings.NewReplacer(replacements...).Replace(text)
}

// Normalization list (every normalization in this suite is one of these):
//  1. side.normalize: temp build/sandbox roots -> <ROOT>/<DATA>/<HOME>/<RUN>/<CLAUDE>.
//  2. normalizeStatusClock: wall-clock "updated <N>[smh] ago" field -> <AGE>.
//  3. normalizeDaemonKey: daemon socket key derived from temp data/config paths.
//  4. normalizeToolErrorFields: generated error UUID, timestamp, elapsed ms,
//     and the file hash derived from the side's temp root.
//  5. normalizeLiveJobFields: generated job id, process pid, ISO timestamp
//     and elapsed seconds of a live background job.
//  6. normalizeTreeContent: applies the same path normalizations before
//     hashing regular files in the Claude config tree.
var (
	statusClockRE   = regexp.MustCompile(`updated \d+[smh] ago`)
	daemonKeyRE     = regexp.MustCompile(`daemon-[0-9a-f]{12}`)
	toolErrorTimeRE = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z`)
	toolErrorIDRE   = regexp.MustCompile(`id=[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	toolErrorMSRE   = regexp.MustCompile(`elapsed=\d+ms`)
	toolErrorFileRE = regexp.MustCompile(`file=[0-9a-f]{16}`)

	liveJobIDRE      = regexp.MustCompile(`\bj[0-9a-z]{8,}\b`)
	liveJobPIDRE     = regexp.MustCompile(`(pid[=:] |pid |process group )\d+`)
	liveJobTimeRE    = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z`)
	liveJobAfterRE   = regexp.MustCompile(`(after )\d+s`)
	liveJobElapsedRE = regexp.MustCompile(`\d+s elapsed`)
)

// normalizeStatusClock removes the wall-clock age, which can cross a second
// boundary between the two sequential runs.
func normalizeStatusClock(text string) string {
	return statusClockRE.ReplaceAllString(text, "updated <AGE> ago")
}

const builtinSearchStatusLine = "search: built-in search in use (rg: bgrep, fd: bfd)"

// acceptBuiltinStatusLine removes exactly the one built-in search status line
// Blood appends to status output (CLI: line + newline, MCP/JSON: escaped
// newline + line). Zero or multiple occurrences fail.
func acceptBuiltinStatusLine(t *testing.T, text string) string {
	t.Helper()
	if count := strings.Count(text, builtinSearchStatusLine); count != 1 {
		t.Fatalf("Blood output must contain exactly one built-in search line, got %d:\n%s", count, text)
	}
	if i := strings.Index(text, builtinSearchStatusLine+"\n"); i >= 0 {
		return text[:i] + text[i+len(builtinSearchStatusLine)+1:]
	}
	if i := strings.Index(text, "\\n"+builtinSearchStatusLine); i >= 0 {
		return text[:i] + text[i+len(builtinSearchStatusLine)+2:]
	}
	if i := strings.Index(text, "\n"+builtinSearchStatusLine); i >= 0 {
		return text[:i] + text[i+len(builtinSearchStatusLine)+1:]
	}
	return strings.Replace(text, builtinSearchStatusLine, "", 1)
}

// normalizeDaemonKey removes the temp-path-derived daemon socket suffix.
func normalizeDaemonKey(text string) string {
	return daemonKeyRE.ReplaceAllString(text, "daemon-<KEY>")
}

// normalizeToolErrorFields smooths only generated time, UUID id, elapsed time
// and the temp-root-derived file hash; counts, codes and args stay exact.
func normalizeToolErrorFields(text string) string {
	text = toolErrorTimeRE.ReplaceAllString(text, "<TIME>")
	text = toolErrorIDRE.ReplaceAllString(text, "id=<ID>")
	text = toolErrorFileRE.ReplaceAllString(text, "file=<PATHHASH>")
	return toolErrorMSRE.ReplaceAllString(text, "elapsed=<MS>")
}

// normalizeLiveJobFields smooths generated job id, pid and time fields of a
// live background job; every other character stays compared byte-for-byte.
func normalizeLiveJobFields(text string) string {
	text = liveJobTimeRE.ReplaceAllString(text, "<TIME>")
	text = liveJobIDRE.ReplaceAllString(text, "<JOBID>")
	text = liveJobPIDRE.ReplaceAllString(text, "${1}<PID>")
	text = liveJobAfterRE.ReplaceAllString(text, "${1}<SECS>s")
	return liveJobElapsedRE.ReplaceAllString(text, "<SECS>s elapsed")
}

// treeEntry is one filesystem entry in a side-effect snapshot.
type treeEntry struct {
	Kind   string
	Mode   fs.FileMode
	Hash   string
	Target string
}

// snapshotTree captures relative path, type, permission bits and content hash.
// normalize (optional) is applied to regular-file content before hashing.
func snapshotTree(t *testing.T, root string, normalize func(string) string) map[string]treeEntry {
	t.Helper()
	entries := map[string]treeEntry{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		item := treeEntry{Mode: info.Mode().Perm()}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			item.Kind = "symlink"
			item.Target = target
		case info.IsDir():
			item.Kind = "dir"
		case info.Mode().IsRegular():
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if normalize != nil {
				content = []byte(normalize(string(content)))
			}
			sum := sha256.Sum256(content)
			item.Kind = "file"
			item.Hash = hex.EncodeToString(sum[:])
		default:
			item.Kind = "other"
		}
		entries[filepath.ToSlash(rel)] = item
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return entries
}

// formatTreeDiff renders the first differences between two snapshots.
func formatTreeDiff(want, got map[string]treeEntry) string {
	var lines []string
	keys := make([]string, 0, len(want)+len(got))
	for key := range want {
		keys = append(keys, key)
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	seen := map[string]bool{}
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		wantEntry, wantOK := want[key]
		gotEntry, gotOK := got[key]
		switch {
		case !wantOK:
			lines = append(lines, fmt.Sprintf("extra %s (%s mode=%o)", key, gotEntry.Kind, gotEntry.Mode))
		case !gotOK:
			lines = append(lines, fmt.Sprintf("missing %s (%s mode=%o)", key, wantEntry.Kind, wantEntry.Mode))
		case !reflect.DeepEqual(wantEntry, gotEntry):
			lines = append(lines, fmt.Sprintf("%s: go=%#v blood=%#v", key, wantEntry, gotEntry))
		}
		if len(lines) == 20 {
			lines = append(lines, "...")
			break
		}
	}
	return strings.Join(lines, "\n")
}

// cliStep is one invocation in a black-box case.
type cliStep struct {
	args  []string
	stdin string
	env   map[string]string
	pause time.Duration
	// setup runs on each side before the step (for example to seed a job).
	setup func(t *testing.T, s *side)
}

// cliCase compares a sequence of CLI invocations and the final trees.
type cliCase struct {
	name    string
	fixture fixtureSpec
	steps   []cliStep
	// skipTree disables the fixture tree comparison for cases that only have
	// nondeterministic fixture effects.
	skipTree bool
	// normalize smooths only one of the documented nondeterministic fields.
	normalize func(string) string
	// candidateEnv overrides the Blood side environment for this case.
	candidateEnv map[string]string
	// acceptSearchLine allows exactly the one built-in status line in Blood output.
	acceptSearchLine bool
	// verify runs after the transcript/tree comparison for independent
	// invariants a normalization could otherwise hide.
	verify func(t *testing.T, ref, cand *side)
}

// transcriptOutcome captures one side's transcript and evidence of behavior.
type transcriptOutcome struct {
	text     string
	evidence bool
}

// runTranscript runs every step on one side and renders the observable result.
func runTranscript(t *testing.T, s *side, steps []cliStep, normalize func(string) string) transcriptOutcome {
	t.Helper()
	clean := func(text string) string {
		text = s.normalize(text)
		if normalize != nil {
			text = normalize(text)
		}
		return text
	}
	var transcript strings.Builder
	evidence := false
	for index, step := range steps {
		if step.setup != nil {
			step.setup(t, s)
		}
		if step.pause > 0 {
			time.Sleep(step.pause)
		}
		result := s.run(t, step.args, step.stdin, step.env)
		if result.stdout != "" || result.stderr != "" || result.code != 0 {
			evidence = true
		}
		fmt.Fprintf(&transcript, "=== step %d: %q\n", index+1, step.args)
		if step.stdin != "" {
			fmt.Fprintf(&transcript, "stdin: %q\n", step.stdin)
		}
		fmt.Fprintf(&transcript, "exit: %d\nstdout:\n%s\nstderr:\n%s\n", result.code, clean(result.stdout), clean(result.stderr))
	}
	return transcriptOutcome{text: transcript.String(), evidence: evidence}
}

// runCLICase runs the same cliCase against Go (reference) and Blood
// (candidate), compares transcripts and side effects byte-for-byte, and
// rejects a case that would pass vacuously against an empty binary.
func runCLICase(t *testing.T, testCase cliCase) {
	t.Helper()
	fixture := testCase.fixture
	if fixture.Files == nil && fixture.Dirs == nil {
		fixture = baseFixture()
	}
	ref := newSide(t, "go", goBin, nil, fixture)
	cand := newSide(t, "blood", bloodBin, nil, fixture)
	if len(testCase.candidateEnv) > 0 {
		cand.extraEnv = testCase.candidateEnv
	}

	beforeRoot := snapshotTree(t, ref.root, nil)
	beforeClaude := snapshotTree(t, ref.claude, ref.normalize)

	refRun := runTranscript(t, ref, testCase.steps, testCase.normalize)
	candRun := runTranscript(t, cand, testCase.steps, testCase.normalize)
	if testCase.acceptSearchLine {
		candRun.text = acceptBuiltinStatusLine(t, candRun.text)
	}
	if testCase.name == "cli.version" {
		if strings.Count(candRun.text, "cave-tools-blood ") != 1 {
			t.Fatalf("Blood --version must name cave-tools-blood once:\n%s", candRun.text)
		}
		candRun.text = strings.Replace(candRun.text, "cave-tools-blood ", "cave-tools-go ", 1)
	}
	if refRun.text != candRun.text {
		t.Fatalf("Go and Blood transcripts differ\n--- go ---\n%s\n--- blood ---\n%s", refRun.text, candRun.text)
	}
	if testCase.skipTree {
		if testCase.verify != nil {
			testCase.verify(t, ref, cand)
		}
		return
	}
	refTree := snapshotTree(t, ref.root, nil)
	candTree := snapshotTree(t, cand.root, nil)
	if !reflect.DeepEqual(refTree, candTree) {
		t.Fatalf("fixture side effects differ:\n%s", formatTreeDiff(refTree, candTree))
	}
	refClaude := snapshotTree(t, ref.claude, ref.normalize)
	candClaude := snapshotTree(t, cand.claude, cand.normalize)
	if !reflect.DeepEqual(refClaude, candClaude) {
		t.Fatalf("claude config side effects differ:\n%s", formatTreeDiff(refClaude, candClaude))
	}
	if testCase.verify != nil {
		testCase.verify(t, ref, cand)
	}
	if !refRun.evidence && reflect.DeepEqual(beforeRoot, refTree) && reflect.DeepEqual(beforeClaude, refClaude) {
		t.Fatalf("case %q has no observable reference behavior and would pass against an empty binary", testCase.name)
	}
}
