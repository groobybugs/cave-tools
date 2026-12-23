//go:build parityblood

// End-to-end acceptance suite: the Go binary is the reference implementation
// and the Blood binary is the candidate. Every case compares bytes (stdout,
// stderr, exit code, files, JSON-RPC frames) after only the documented
// nondeterministic normalizations in harness_test.go.
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	repoRootDir string
	goBin       string
	bloodBin    string
	fakeDistDir string

	matrixMu sync.Mutex
	matrix   []matrixRow
)

type matrixRow struct {
	name string
	pass bool
}

// TestMain builds the Go reference and locates/builds the Blood candidate
// before running the suite. Blood comes from CAVE_BLOOD_BIN when set;
// otherwise it is built with `blood build -o <tmp>` in blood/cave.
func TestMain(m *testing.M) {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e setup: getwd:", err)
		os.Exit(1)
	}
	repoRootDir = filepath.Clean(filepath.Join(wd, "..", "..", ".."))

	tmp, err := os.MkdirTemp("", "cave-e2e-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e setup: mktemp:", err)
		os.Exit(1)
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }

	version, err := packageVersion(repoRootDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e setup:", err)
		cleanup()
		os.Exit(1)
	}
	goBin = filepath.Join(tmp, "cave-tools-go")
	if err := runBuild("go build", filepath.Join(repoRootDir, "go"), 180*time.Second,
		"go", "build", "-ldflags", "-X main.version="+version, "-o", goBin, "./cmd/cave-tools-go"); err != nil {
		fmt.Fprintln(os.Stderr, "e2e setup:", err)
		cleanup()
		os.Exit(1)
	}

	if override := os.Getenv("CAVE_BLOOD_BIN"); override != "" {
		abs, err := filepath.Abs(override)
		if err != nil {
			fmt.Fprintln(os.Stderr, "e2e setup: CAVE_BLOOD_BIN:", err)
			cleanup()
			os.Exit(1)
		}
		if info, err := os.Stat(abs); err != nil || info.IsDir() {
			fmt.Fprintf(os.Stderr, "e2e setup: CAVE_BLOOD_BIN %q is not an executable file: %v\n", abs, err)
			cleanup()
			os.Exit(1)
		}
		bloodBin = abs
	} else {
		bloodTool, err := findBloodTool()
		if err != nil {
			fmt.Fprintln(os.Stderr, "e2e setup: Blood toolchain:", err)
			cleanup()
			os.Exit(1)
		}
		bloodBin = filepath.Join(tmp, "cave-blood")
		if err := runBuild("blood build", filepath.Join(repoRootDir, "blood", "cave"), 180*time.Second,
			bloodTool, "build", "-o", bloodBin); err != nil {
			fmt.Fprintln(os.Stderr, "e2e setup:", err)
			cleanup()
			os.Exit(1)
		}
	}

	// Daemon build-id hashing needs a dist directory with .js files. The
	// worktree has no pnpm build output and this suite never uses node, so
	// give both binaries one deterministic synthetic dist tree.
	fakeDistDir = filepath.Join(tmp, "dist")
	if err := os.MkdirAll(fakeDistDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "e2e setup: fake dist:", err)
		cleanup()
		os.Exit(1)
	}
	if err := os.WriteFile(filepath.Join(fakeDistDir, "cli.js"), []byte("// synthetic build id fixture\n"), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "e2e setup: fake dist file:", err)
		cleanup()
		os.Exit(1)
	}

	code := m.Run()

	fmt.Println("\n=== FINAL MATRIX ===")
	matrixMu.Lock()
	for _, row := range matrix {
		status := "FAIL"
		if row.pass {
			status = "PASS"
		}
		fmt.Printf("%s: %s\n", row.name, status)
	}
	matrixMu.Unlock()

	cleanup()
	os.Exit(code)
}

// packageVersion reads the version both implementations must agree on.
func packageVersion(root string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return "", fmt.Errorf("read package.json: %w", err)
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return "", fmt.Errorf("parse package.json: %w", err)
	}
	if pkg.Version == "" {
		return "", fmt.Errorf("package.json has no version")
	}
	return pkg.Version, nil
}

// runBuild executes one build command with a deadline.
func runBuild(label, dir string, timeout time.Duration, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s failed: %v\n%s", label, err, out)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("%s timed out: %v", label, ctx.Err())
	}
	return nil
}

// findBloodTool honors BLOOD_BIN, PATH, and the default install path.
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

// runCase records one leaf case in the final matrix and runs it as a subtest.
// Leaf failures use t.Error/t.Fatal inside the subtest, so every case runs and
// appears in the matrix even when earlier cases fail.
func runCase(t *testing.T, name string, fn func(t *testing.T)) {
	t.Helper()
	passed := t.Run(name, fn)
	matrixMu.Lock()
	matrix = append(matrix, matrixRow{name: name, pass: passed})
	matrixMu.Unlock()
}

// groupPrefix joins a top-level group and leaf name for the matrix.
func groupPrefix(group, name string) string {
	if strings.HasPrefix(name, group+"/") {
		return name
	}
	return group + "/" + name
}
