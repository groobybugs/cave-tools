//go:build parityblood

package searchparity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// generatedSearchTree builds a deterministic repository fixture used by the
// seeded random comparisons. It exercises nested ignores, global fd/git
// ignores, hidden entries, CRLF, binary content, long lines and multiline
// matches.
func generatedSearchTree(t *testing.T) (dir, home, xdg string) {
	t.Helper()
	root := t.TempDir()
	dir = filepath.Join(root, "repo")
	home = filepath.Join(root, "home")
	xdg = filepath.Join(root, "xdg")
	for _, d := range []string{dir, home, xdg} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeFixture(t, xdg, "fd/ignore", "*.fdglobal\n")
	writeFixture(t, xdg, "git/ignore", "*.gitglobal\n")

	writeFixture(t, dir, ".git/HEAD", "ref: refs/heads/main\n")
	writeFixture(t, dir, ".gitignore", "*.tmp\n!keep.tmp\n*.log\nignored-dir/\n")
	writeFixture(t, dir, ".ignore", "*.ignored\nsecret.txt\n")
	writeFixture(t, dir, ".rgignore", "rg-skip.txt\n")
	writeFixture(t, dir, ".fdignore", "fd-skip.txt\n")

	writeFixture(t, dir, "alpha/a.txt", "needle\nsecond\nalpha beta\n$5.00\ncafé\nline1\nline2\nend\n")
	writeFixture(t, dir, "alpha/b.md", "NEEDLE\nmulti\nsecond\nfoo bar\n")
	writeFixture(t, dir, "alpha/keep.tmp", "needle keep\n")
	writeFixture(t, dir, "alpha/drop.tmp", "needle drop\n")
	writeFixture(t, dir, "beta/c.txt", "needle\nsecond\nLINE_A\nLINE_B\n")
	writeFixture(t, dir, "beta/d.log", "needle ignored log\n")
	writeFixture(t, dir, "beta/d.md", "a.b literal\nneedle\n")
	writeFixture(t, dir, "beta/x.fdglobal", "needle fd global\n")
	writeFixture(t, dir, "beta/y.gitglobal", "needle git global\n")
	writeFixture(t, dir, "gamma/secret.ignored", "needle ignored suffix\n")
	writeFixture(t, dir, "gamma/secret.txt", "needle ignored secret\n")
	writeFixture(t, dir, "gamma/rg-skip.txt", "needle rg skip\n")
	writeFixture(t, dir, "gamma/fd-skip.txt", "needle fd skip\n")
	writeFixture(t, dir, "gamma/crlf.txt", "needle\r\nsecond\r\nend\r\n")
	writeFixture(t, dir, "gamma/long.txt", strings.Repeat("x", 2500)+" needle\n")
	writeFixture(t, dir, "gamma/binary.bin", "needle\x00binary\nneedle after\n")
	writeFixture(t, dir, "multi/multiline.txt", "alpha line1\nneedle\nsecond\nbeta line3\nline1\nline2\nLINE_A\nLINE_B\ntoken end\n")
	writeFixture(t, dir, "multi/weird name.txt", "needle spaced\n")
	writeFixture(t, dir, "hidden/.hidden.txt", "needle hidden\n")
	writeFixture(t, dir, "hidden/.hidden-dir/inside.txt", "needle deep\n")
	writeFixture(t, dir, "ignored-dir/skip.txt", "needle ignored dir\n")
	writeFixture(t, dir, "single/only.txt", "needle\nsecond\nthird\n")
	if err := os.MkdirAll(filepath.Join(dir, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, home, xdg
}

func generatedSearchEnv(home, xdg string) map[string]string {
	env := processEnv()
	env["HOME"] = home
	env["XDG_CONFIG_HOME"] = xdg
	env["LC_ALL"] = "C.UTF-8"
	env["LANG"] = "C.UTF-8"
	env["CAVE_TOOLS_SEARCH"] = "builtin"
	delete(env, "RIPGREP_CONFIG_PATH")
	return env
}

// checkHandlerEnv compares Go's handler (which invokes real rg/fd through its
// PATH resolution) with the Blood probe's built-in rg/fd output.

var generatedArchivePathRE = regexp.MustCompile(`\$DATA/archives/[0-9a-f]{2}/[0-9a-f]{64}\.txt`)

func normalizeGeneratedValue(value any) any {
	value = normalizeDirsValue(value)
	switch x := value.(type) {
	case string:
		return generatedArchivePathRE.ReplaceAllString(x, "$DATA/archives/<CONTENT>.txt")
	case []any:
		for i, item := range x {
			x[i] = normalizeGeneratedValue(item)
		}
		return x
	case map[string]any:
		for k, item := range x {
			x[k] = normalizeGeneratedValue(item)
		}
		return x
	default:
		return value
	}
}

func checkHandlerEnv(t *testing.T, p *probe, cwd, tool string, args map[string]any, env map[string]string, sortLines bool) {
	t.Helper()
	goResult, goErr := callGoTB(t, cwd, env, tool, args)
	reply := p.call(t, map[string]any{
		"fn":   "handle",
		"tool": tool,
		"args": args,
		"ctx":  map[string]any{"cwd": cwd, "env": env},
	})
	if goErr != nil {
		t.Fatalf("go handler failed: %v", goErr)
	}
	if !reply.OK {
		t.Fatalf("blood handler failed: %s", reply.Error)
	}
	goJSON, err := json.Marshal(goResult)
	if err != nil {
		t.Fatal(err)
	}
	var goValue, bloodValue any
	if err := json.Unmarshal(goJSON, &goValue); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(reply.Result, &bloodValue); err != nil {
		t.Fatalf("blood result %s: %v", reply.Result, err)
	}
	goValue = normalizeGeneratedValue(goValue)
	bloodValue = normalizeGeneratedValue(bloodValue)
	if sortLines {
		goValue = normalizeLineOrder(goValue)
		bloodValue = normalizeLineOrder(bloodValue)
	}
	if !reflect.DeepEqual(goValue, bloodValue) {
		t.Fatalf("result differs for %s %v\ngo:    %#v\nblood: %#v", tool, args, goValue, bloodValue)
	}
}

// TestRandomGeneratedTreeSearches runs at least 500 seeded searches over a
// generated tree. Grep and find go through the Cave handlers (Go invokes real
// rg/fd, Blood uses its built-in search); the remaining cases invoke the hidden
// __bgrep command with -U and compare it directly with real rg.
func TestRandomGeneratedTreeSearches(t *testing.T) {
	dir, home, xdg := generatedSearchTree(t)
	env := generatedSearchEnv(home, xdg)
	p := startProbe(t)
	resetStates(t, p, dir, env)

	rng := rand.New(rand.NewSource(20261223))
	const grepCases = 360
	const findCases = 120
	const multilineCases = 80
	total := 0

	grepPatterns := []string{
		"needle", "NEEDLE", "alpha", "Beta", "line[0-9]+", "^line", "end$",
		"foo|bar", "$5.00", "a.b", "café", "ne+dle", "no-such-token", "(", "[",
	}
	grepGlobs := []string{"", "*.txt", "**/*.md", "*.log", "alpha/*.txt", "*.tmp", "*.bin", "!*.md", "*.{txt,md}"}
	grepPaths := []string{".", ".", ".", ".", ".", ".", "alpha/a.txt", "beta/c.txt", "gamma/crlf.txt", "multi/multiline.txt", "gamma/binary.bin"}

	for i := 0; i < grepCases; i++ {
		total++
		pattern := grepPatterns[rng.Intn(len(grepPatterns))]
		path := grepPaths[rng.Intn(len(grepPaths))]
		limit := 1 + rng.Intn(15)
		if path == "." {
			// Directory output order is not deterministic across parallel workers.
			// Keep truncation tests on single files, where match order is stable.
			limit = 100 + rng.Intn(100)
		}
		args := map[string]any{
			"pattern": pattern,
			"path":    path,
			"limit":   float64(limit),
		}
		if glob := grepGlobs[rng.Intn(len(grepGlobs))]; glob != "" {
			args["glob"] = glob
		}
		if rng.Intn(2) == 0 {
			args["ignoreCase"] = true
		}
		if rng.Intn(3) == 0 {
			args["literal"] = true
		}
		if context := rng.Intn(3); context > 0 {
			args["context"] = float64(context)
		}
		sortLines := path == "."
		t.Run("grep/"+strconv.Itoa(i), func(t *testing.T) {
			checkHandlerEnv(t, p, dir, "grep", args, env, sortLines)
		})
	}

	findPatterns := []string{
		"*", "*.txt", "**/*.txt", "*.md", "*.tmp", "*.bin", "alpha*",
		"*/*.txt", "*.log", "*.ignored", "*.fdglobal", "*.gitglobal",
		".hidden*", "*skip*", "weird*",
	}
	findPaths := []string{".", ".", ".", "single", "single", "hidden/.hidden-dir"}
	for i := 0; i < findCases; i++ {
		total++
		path := findPaths[rng.Intn(len(findPaths))]
		limit := 1 + rng.Intn(4)
		if path != "single" && path != "hidden/.hidden-dir" {
			// Avoid truncating a multi-file directory: parallel traversal may pick a
			// different subset than fd for the same limit.
			limit = 50 + rng.Intn(50)
		}
		args := map[string]any{
			"pattern": findPatterns[rng.Intn(len(findPatterns))],
			"path":    path,
			"limit":   float64(limit),
			"hidden":  rng.Intn(2) == 0,
		}
		t.Run("find/"+strconv.Itoa(i), func(t *testing.T) {
			checkHandlerEnv(t, p, dir, "find", args, env, true)
		})
	}

	rgPath, err := exec.LookPath("rg")
	if err != nil {
		t.Fatalf("real rg not found: %v", err)
	}
	envSlice := make([]string, 0, len(env))
	for k, v := range env {
		envSlice = append(envSlice, k+"="+v)
	}
	sort.Strings(envSlice)
	multilinePatterns := []struct {
		pattern string
		fixed   bool
	}{
		{`needle\nsecond`, false},
		{`line[0-9]+\nLINE_[A-Z]`, false},
		{`alpha.*\nneedle`, false},
		{`LINE_A\nLINE_B`, false},
		{`needle\nsecond\nLINE_A\nLINE_B`, false},
		{"needle\nsecond", true},
		{"LINE_A\nLINE_B", true},
		{"alpha line1\nneedle", true},
		{"token end\nmissing", true},
	}
	for i := 0; i < multilineCases; i++ {
		total++
		spec := multilinePatterns[rng.Intn(len(multilinePatterns))]
		args := []string{"--no-config", "--json", "--hidden", "--no-messages", "-U"}
		if rng.Intn(2) == 0 {
			args = append(args, "-i")
		}
		if spec.fixed {
			args = append(args, "-F")
		}
		args = append(args, "--", spec.pattern, "multi/multiline.txt")
		t.Run("multiline/"+strconv.Itoa(i), func(t *testing.T) {
			candidate := runHiddenSearch(t, probeBin, append([]string{"__bgrep"}, args...), dir, envSlice)
			reference := runHiddenSearch(t, rgPath, args, dir, envSlice)
			candidateMatches := parseRGJSONMatches(t, candidate.stdout)
			referenceMatches := parseRGJSONMatches(t, reference.stdout)
			if candidate.code != reference.code || !reflect.DeepEqual(candidateMatches, referenceMatches) {
				t.Fatalf("multiline differs for %v\nbgrep code=%d stderr=%q matches=%#v\nrg    code=%d stderr=%q matches=%#v",
					args, candidate.code, candidate.stderr, candidateMatches, reference.code, reference.stderr, referenceMatches)
			}
		})
	}

	if total < 500 {
		t.Fatalf("random search count = %d, want at least 500", total)
	}
}

type hiddenSearchOutcome struct {
	stdout string
	stderr string
	code   int
}

func runHiddenSearch(t *testing.T, binary string, args []string, dir string, env []string) hiddenSearchOutcome {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run %s %v: %v", binary, args, err)
		}
	}
	return hiddenSearchOutcome{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

func parseRGJSONMatches(t *testing.T, stdout string) []string {
	t.Helper()
	matches := make([]string, 0)
	for _, line := range strings.Split(stdout, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event struct {
			Type string `json:"type"`
			Data struct {
				Path struct {
					Text string `json:"text"`
				} `json:"path"`
				Lines struct {
					Text string `json:"text"`
				} `json:"lines"`
				LineNumber int64           `json:"line_number"`
				Submatches json.RawMessage `json:"submatches"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("parse rg JSON %q: %v", line, err)
		}
		if event.Type != "match" {
			continue
		}
		matches = append(matches, fmt.Sprintf("%s:%d:%q:%s",
			event.Data.Path.Text, event.Data.LineNumber, event.Data.Lines.Text,
			string(event.Data.Submatches)))
	}
	sort.Strings(matches)
	return matches
}

// TestSearchConfigParity covers the user configuration sources: RIPGREP_CONFIG_PATH,
// global git/fd ignore files, .ignore/.rgignore/.fdignore, gitignore outside a
// repository, hidden entries, symlinks, binary/non-UTF-8 content, CRLF and long lines.
func TestSearchConfigParity(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	home := filepath.Join(root, "home")
	xdg := filepath.Join(root, "xdg")
	for _, d := range []string{repo, home, xdg} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(t, repo, ".git/HEAD", "ref: refs/heads/main\n")
	writeFixture(t, repo, ".gitignore", "*.tmp\n!keep.tmp\n")
	writeFixture(t, repo, ".ignore", "*.ignored\n")
	writeFixture(t, repo, ".rgignore", "rg.txt\n")
	writeFixture(t, repo, ".fdignore", "fd.txt\n")
	writeFixture(t, repo, "keep.tmp", "needle keep\n")
	writeFixture(t, repo, "drop.tmp", "needle drop\n")
	writeFixture(t, repo, "a.txt", "needle\r\nsecond\r\n")
	writeFixture(t, repo, "b.ignored", "needle ignored\n")
	writeFixture(t, repo, "rg.txt", "needle rg\n")
	writeFixture(t, repo, "fd.txt", "needle fd\n")
	writeFixture(t, repo, "x.fdglobal", "needle fd global\n")
	writeFixture(t, repo, "y.gitglobal", "needle git global\n")
	writeFixture(t, repo, "long.txt", strings.Repeat("x", 3000)+" needle\n")
	writeFixture(t, repo, "bad.txt", "needle \xff\xfe text\n")
	writeFixture(t, repo, "hidden/.h.txt", "needle hidden\n")
	if err := os.Symlink(filepath.Join(repo, "a.txt"), filepath.Join(repo, "link.txt")); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, xdg, "fd/ignore", "*.fdglobal\n")
	writeFixture(t, xdg, "git/ignore", "*.gitglobal\n")
	configPath := filepath.Join(root, "ripgrep.conf")
	if err := os.WriteFile(configPath, []byte("--glob=!*.txt\n--hidden\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := generatedSearchEnv(home, xdg)
	env["RIPGREP_CONFIG_PATH"] = configPath
	p := startProbe(t)
	resetStates(t, p, repo, env)

	for _, c := range []struct {
		name string
		tool string
		args map[string]any
	}{
		{"grep-repo", "grep", map[string]any{"pattern": "needle", "path": ".", "hidden": true, "limit": 100}},
		{"grep-glob", "grep", map[string]any{"pattern": "needle", "path": ".", "glob": "*.txt", "limit": 100}},
		{"find-repo", "find", map[string]any{"pattern": "*", "path": ".", "hidden": true, "limit": 100}},
		{"find-hidden-off", "find", map[string]any{"pattern": "*", "path": ".", "hidden": false, "limit": 100}},
	} {
		t.Run(c.name, func(t *testing.T) {
			checkHandlerEnv(t, p, repo, c.tool, c.args, env, true)
		})
	}

	// Outside a git repository, .gitignore is not read by default in both tools.
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, outside, ".gitignore", "ignored.txt\n")
	writeFixture(t, outside, "ignored.txt", "needle outside\n")
	writeFixture(t, outside, "kept.txt", "needle outside keep\n")
	for _, c := range []struct {
		name string
		tool string
		args map[string]any
	}{
		{"grep-outside-repo", "grep", map[string]any{"pattern": "needle", "path": ".", "hidden": true, "limit": 100}},
		{"find-outside-repo", "find", map[string]any{"pattern": "*", "path": ".", "hidden": true, "limit": 100}},
	} {
		t.Run(c.name, func(t *testing.T) {
			checkHandlerEnv(t, p, outside, c.tool, c.args, env, true)
		})
	}

	// fd flags that Cave's find tool does not expose, compared directly with fd:
	// -I disables the global ignore file, --no-ignore-vcs keeps it, and
	// --ignore-file outranks it.
	fdPath, err := exec.LookPath("fdfind")
	if err != nil {
		if found, err2 := exec.LookPath("fd"); err2 == nil {
			fdPath = found
		} else {
			t.Fatalf("real fd not found: %v", err)
		}
	}
	envSlice := make([]string, 0, len(env))
	for k, v := range env {
		envSlice = append(envSlice, k+"="+v)
	}
	sort.Strings(envSlice)
	customIgnore := filepath.Join(root, "custom.ignore")
	if err := os.WriteFile(customIgnore, []byte("!keep.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	baseArgs := []string{"--glob", "*", "--hidden", "--exclude", ".git", "."}
	for _, c := range []struct {
		name string
		args []string
	}{
		{"fd-global", append([]string(nil), baseArgs...)},
		{"fd-no-ignore", append([]string{"-I"}, baseArgs...)},
		{"fd-no-ignore-vcs", append([]string{"--no-ignore-vcs"}, baseArgs...)},
		{"fd-custom-ignore", append([]string{"--ignore-file", customIgnore}, baseArgs...)},
	} {
		t.Run(c.name, func(t *testing.T) {
			candidate := runHiddenSearch(t, probeBin, append([]string{"__bfd"}, c.args...), repo, envSlice)
			reference := runHiddenSearch(t, fdPath, c.args, repo, envSlice)
			candLines := normalizePathLines(candidate.stdout)
			refLines := normalizePathLines(reference.stdout)
			if candidate.code != reference.code || !reflect.DeepEqual(candLines, refLines) {
				t.Fatalf("fd flags differ for %v\nbfd code=%d stdout=%q stderr=%q\nfd  code=%d stdout=%q stderr=%q",
					c.args, candidate.code, candLines, candidate.stderr, reference.code, refLines, reference.stderr)
			}
		})
	}
}

func normalizePathLines(stdout string) []string {
	lines := make([]string, 0)
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.TrimPrefix(line, "./")
		lines = append(lines, line)
	}
	sort.Strings(lines)
	return lines
}
