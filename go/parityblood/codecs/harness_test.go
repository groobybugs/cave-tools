//go:build parityblood

package codecsparity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

var (
	repoRoot   string
	bloodTool  string
	probePath  string
	probeBuild string
	testHome   string
)

const localeHelperEnv = "CODE_PARITY_LOCALE_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(localeHelperEnv) == "1" {
		os.Exit(serveLocaleHelper())
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: getwd:", err)
		os.Exit(1)
	}
	repoRoot = filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(repoRoot, "blood", "cave", "package.blood")); err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: blood/cave package missing:", err)
		os.Exit(1)
	}
	bloodTool, err = findBloodTool()
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity setup:", err)
		os.Exit(1)
	}
	tempDir, err := os.MkdirTemp("", "blood-codecs-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: mktemp:", err)
		os.Exit(1)
	}
	probeBuild = tempDir
	testHome = filepath.Join(tempDir, "home")
	for _, dir := range []string{testHome, filepath.Join(tempDir, "data"), filepath.Join(tempDir, "claude")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintln(os.Stderr, "parity setup: mkdir:", err)
			os.RemoveAll(tempDir)
			os.Exit(1)
		}
	}
	if err := prepareProbePackage(tempDir); err != nil {
		fmt.Fprintln(os.Stderr, "parity setup:", err)
		os.RemoveAll(tempDir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(tempDir)
	os.Exit(code)
}

func findBloodTool() (string, error) {
	if value := os.Getenv("BLOOD_BIN"); value != "" {
		return value, nil
	}
	if value, err := exec.LookPath("blood"); err == nil {
		return value, nil
	}
	home, err := os.UserHomeDir()
	if err == nil {
		candidate := filepath.Join(home, ".local", "blood", "blood")
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("blood toolchain not found (set BLOOD_BIN or put blood on PATH)")
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		return copyFile(path, target, info.Mode().Perm())
	})
}

func prepareProbePackage(tempDir string) error {
	packageDir := filepath.Join(repoRoot, "blood", "cave")
	manifest, err := os.ReadFile(filepath.Join(packageDir, "package.blood"))
	if err != nil {
		return err
	}
	patched := strings.Replace(string(manifest), `entry: "cave.main"`, `entry: "codecs.main"`, 1)
	if patched == string(manifest) {
		return errors.New("blood/cave/package.blood no longer has entry cave.main")
	}
	if err := os.WriteFile(filepath.Join(tempDir, "package.blood"), []byte(patched), 0o644); err != nil {
		return err
	}
	if err := copyFile(filepath.Join(packageDir, "package.lock"), filepath.Join(tempDir, "package.lock"), 0o644); err != nil {
		return err
	}
	if err := copyTree(filepath.Join(packageDir, "src"), filepath.Join(tempDir, "src")); err != nil {
		return err
	}
	if err := copyTree(filepath.Join(packageDir, "probes"), filepath.Join(tempDir, "probes")); err != nil {
		return err
	}
	pkgs := filepath.Join(packageDir, ".blood", "pkgs")
	if _, err := os.Stat(pkgs); err != nil {
		// Populate the dependency store through the repository package first.
		cmd := exec.Command(bloodTool, "check")
		cmd.Dir = packageDir
		if out, checkErr := cmd.CombinedOutput(); checkErr != nil {
			return fmt.Errorf("blood check for dependency fetch failed: %v\n%s", checkErr, out)
		}
	}
	if err := copyTree(pkgs, filepath.Join(tempDir, ".blood", "pkgs")); err != nil {
		return err
	}
	probePath = filepath.Join(tempDir, "codecs_probe")
	cmd := exec.Command(bloodTool, "build", "probes/codecs.blood", "-o", probePath)
	cmd.Dir = tempDir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("blood build probes/codecs.blood failed: %v\n%s", err, out)
	}
	return nil
}

type probeRequest struct {
	Fn   string         `json:"fn"`
	Args map[string]any `json:"args"`
}

type probeResponse struct {
	OK    bool            `json:"ok"`
	Value json.RawMessage `json:"value"`
	Error string          `json:"error"`
}

func controlledEnv(base []string) []string {
	prefixes := []string{"HOME=", "CAVE_TOOLS_DATA_DIR=", "CLAUDE_CONFIG_DIR=", "CAVE_TOOLS_DAEMON="}
	out := make([]string, 0, len(base)+4)
	for _, entry := range base {
		skip := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(entry, prefix) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, entry)
		}
	}
	out = append(out,
		"HOME="+testHome,
		"CAVE_TOOLS_DATA_DIR="+filepath.Join(probeBuild, "data"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(probeBuild, "claude"),
		"CAVE_TOOLS_DAEMON=0",
	)
	return out
}

func runProbe(t *testing.T, env []string, requests []probeRequest) []probeResponse {
	t.Helper()
	var input bytes.Buffer
	encoder := json.NewEncoder(&input)
	encoder.SetEscapeHTML(false)
	for _, request := range requests {
		if err := encoder.Encode(request); err != nil {
			t.Fatalf("encode probe request: %v", err)
		}
	}
	cmd := exec.Command(probePath)
	var baseEnv []string
	if env != nil {
		baseEnv = env
	} else {
		baseEnv = os.Environ()
	}
	cmd.Env = controlledEnv(baseEnv)
	cmd.Stdin = bytes.NewReader(input.Bytes())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("probe failed: %v\nstderr:\n%s", err, stderr.String())
	}
	lines := strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n")
	if len(lines) != len(requests) {
		t.Fatalf("probe returned %d lines for %d requests\nstdout:\n%s\nstderr:\n%s", len(lines), len(requests), stdout.String(), stderr.String())
	}
	responses := make([]probeResponse, len(lines))
	for i, line := range lines {
		if err := json.Unmarshal([]byte(line), &responses[i]); err != nil {
			t.Fatalf("probe line %d is not JSON: %v: %q", i, err, line)
		}
	}
	return responses
}

func probeString(t *testing.T, response probeResponse) string {
	t.Helper()
	if !response.OK {
		t.Fatalf("probe returned error: %s", response.Error)
	}
	var value string
	if err := json.Unmarshal(response.Value, &value); err != nil {
		t.Fatalf("probe value is not a string: %v: %s", err, response.Value)
	}
	return value
}

func probeStrings(t *testing.T, response probeResponse) []string {
	t.Helper()
	if !response.OK {
		t.Fatalf("probe returned error: %s", response.Error)
	}
	var value []string
	if err := json.Unmarshal(response.Value, &value); err != nil {
		t.Fatalf("probe value is not a string array: %v: %s", err, response.Value)
	}
	return value
}

func probeInt(t *testing.T, response probeResponse) int64 {
	t.Helper()
	if !response.OK {
		t.Fatalf("probe returned error: %s", response.Error)
	}
	var value int64
	if err := json.Unmarshal(response.Value, &value); err != nil {
		t.Fatalf("probe value is not an integer: %v: %s", err, response.Value)
	}
	return value
}

func envSlice(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+env[key])
	}
	return out
}

type helperResponse struct {
	OK    bool            `json:"ok"`
	Value json.RawMessage `json:"value"`
	Error string          `json:"error"`
}

func runLocaleHelper(t *testing.T, env map[string]string, requests []map[string]any) []helperResponse {
	t.Helper()
	var input bytes.Buffer
	encoder := json.NewEncoder(&input)
	encoder.SetEscapeHTML(false)
	for _, request := range requests {
		if err := encoder.Encode(request); err != nil {
			t.Fatalf("encode helper request: %v", err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(controlledEnv(envSlice(env)), localeHelperEnv+"=1")
	cmd.Stdin = bytes.NewReader(input.Bytes())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("locale helper failed: %v\nstderr:\n%s", err, stderr.String())
	}
	lines := strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n")
	if len(lines) != len(requests) {
		t.Fatalf("locale helper returned %d lines for %d requests\nstdout:\n%s\nstderr:\n%s", len(lines), len(requests), stdout.String(), stderr.String())
	}
	out := make([]helperResponse, len(lines))
	for i, line := range lines {
		if err := json.Unmarshal([]byte(line), &out[i]); err != nil {
			t.Fatalf("helper line %d is not JSON: %v: %q", i, err, line)
		}
	}
	return out
}

func serveLocaleHelper() int {
	reader := bufio.NewReader(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	for {
		line, err := reader.ReadString('\n')
		if len(strings.TrimSpace(line)) > 0 {
			var request struct {
				Fn    string   `json:"fn"`
				Items []string `json:"items"`
				Names []string `json:"names"`
				A     string   `json:"a"`
				B     string   `json:"b"`
			}
			if decodeErr := json.Unmarshal([]byte(line), &request); decodeErr != nil {
				_ = encoder.Encode(map[string]any{"ok": false, "error": decodeErr.Error()})
			} else {
				switch request.Fn {
				case "locale_tag":
					_ = encoder.Encode(map[string]any{"ok": true, "value": runtime.LocaleTag()})
				case "locale_compare":
					_ = encoder.Encode(map[string]any{"ok": true, "value": runtime.LocaleCompare(request.A, request.B)})
				case "sort_strings_locale":
					items := append([]string{}, request.Items...)
					runtime.SortStringsLocale(items)
					_ = encoder.Encode(map[string]any{"ok": true, "value": items})
				case "sort_stable_by_locale":
					type item struct {
						name string
						id   int
					}
					items := make([]item, len(request.Names))
					for i, name := range request.Names {
						items[i] = item{name: name, id: i}
					}
					runtime.SortStableByLocale(items, func(x item) string { return x.name })
					out := make([]string, len(items))
					for i, it := range items {
						out[i] = fmt.Sprintf("%d:%s", it.id, it.name)
					}
					_ = encoder.Encode(map[string]any{"ok": true, "value": out})
				default:
					_ = encoder.Encode(map[string]any{"ok": false, "error": "unknown fn"})
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return 1
		}
	}
	return 0
}

type decoderFixture struct {
	Name     string `json:"name"`
	Encoding string `json:"encoding"`
	Body     string `json:"body"`
	Decoded  string `json:"decoded"`
	Error    string `json:"error"`
}

func loadDecoderFixtures(t *testing.T) []decoderFixture {
	t.Helper()
	path := filepath.Join(repoRoot, "go", "internal", "httpdecode", "testdata", "content-encoding.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var file struct {
		Cases     []decoderFixture `json:"cases"`
		KnownGaps []decoderFixture `json:"knownGaps"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return append(file.Cases, file.KnownGaps...)
}

type localeScenario struct {
	Name     string            `json:"name"`
	Env      map[string]string `json:"env"`
	Resolved string            `json:"resolved"`
	Order    []int             `json:"order"`
}

type localeEnvFixture struct {
	Probe     []string         `json:"probe"`
	Scenarios []localeScenario `json:"scenarios"`
}

func loadLocaleEnvFixture(t *testing.T) localeEnvFixture {
	t.Helper()
	path := filepath.Join(repoRoot, "go", "internal", "runtime", "testdata", "locale_env.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var fixture localeEnvFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return fixture
}

type corpusFixture struct {
	Locales []struct {
		EnvValue string `json:"envValue"`
		Locale   string `json:"locale"`
	} `json:"locales"`
	Names  []string            `json:"names"`
	Orders map[string][]int    `json:"orders"`
	Pairs  map[string][][3]int `json:"pairs"`
}

func loadCorpusFixture(t *testing.T, name string) corpusFixture {
	t.Helper()
	path := filepath.Join(repoRoot, "go", "internal", "runtime", "testdata", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var fixture corpusFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return fixture
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
