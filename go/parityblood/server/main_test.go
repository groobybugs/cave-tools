//go:build parityblood

// Black-box server parity suite: the Go binary is the reference and the Blood
// binary is the candidate. Both are release binaries built the same way as the
// e2e suite (Blood comes from CAVE_BLOOD_BIN when set) and driven over stdio.
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

var (
	repoRootDir string
	goBin       string
	bloodBin    string
)

func TestMain(m *testing.M) {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "server parity setup: getwd:", err)
		os.Exit(1)
	}
	repoRootDir = filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	tmp, err := os.MkdirTemp("", "cave-server-parity-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "server parity setup: mktemp:", err)
		os.Exit(1)
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }

	version, err := packageVersion(repoRootDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "server parity setup:", err)
		cleanup()
		os.Exit(1)
	}
	goBin = filepath.Join(tmp, "cave-tools-go")
	if err := runBuild("go build", filepath.Join(repoRootDir, "go"), 180*time.Second,
		"go", "build", "-ldflags", "-X main.version="+version, "-o", goBin, "./cmd/cave-tools-go"); err != nil {
		fmt.Fprintln(os.Stderr, "server parity setup:", err)
		cleanup()
		os.Exit(1)
	}

	if override := os.Getenv("CAVE_BLOOD_BIN"); override != "" {
		abs, err := filepath.Abs(override)
		if err != nil {
			fmt.Fprintln(os.Stderr, "server parity setup: CAVE_BLOOD_BIN:", err)
			cleanup()
			os.Exit(1)
		}
		if info, err := os.Stat(abs); err != nil || info.IsDir() {
			fmt.Fprintf(os.Stderr, "server parity setup: CAVE_BLOOD_BIN %q is not an executable file: %v\n", abs, err)
			cleanup()
			os.Exit(1)
		}
		bloodBin = abs
	} else {
		bloodTool, err := findBloodTool()
		if err != nil {
			fmt.Fprintln(os.Stderr, "server parity setup: Blood toolchain:", err)
			cleanup()
			os.Exit(1)
		}
		bloodBin = filepath.Join(tmp, "cave-blood")
		if err := runBuild("blood build", filepath.Join(repoRootDir, "blood", "cave"), 180*time.Second,
			bloodTool, "build", "-o", bloodBin); err != nil {
			fmt.Fprintln(os.Stderr, "server parity setup:", err)
			cleanup()
			os.Exit(1)
		}
	}

	code := m.Run()
	cleanup()
	os.Exit(code)
}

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
