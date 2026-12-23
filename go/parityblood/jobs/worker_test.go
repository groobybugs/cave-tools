//go:build parityblood

package jobsparity

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

// TestJobWorkerParity runs the real Go worker and the probe binary's
// __job-worker dispatch with the same arguments and compares exit code, log
// bytes and result sidecar (minus the wall-clock endedAt).
func TestJobWorkerParity(t *testing.T) {
	cases := []struct {
		name    string
		shell   string
		command string
	}{
		{name: "exit7", shell: "/bin/sh", command: "echo hello; exit 7"},
		{name: "output", shell: "/bin/sh", command: "echo out; echo err 1>&2; printf 'no-newline'"},
		{name: "signal", shell: "/bin/sh", command: "kill -TERM $$"},
		{name: "empty", shell: "/bin/sh", command: ""},
		{name: "clamp", shell: "/bin/sh", command: "exit 300"},
		{name: "missing-shell", shell: "/nonexistent/sh", command: "true"},
		{name: "utf8", shell: "/bin/sh", command: "printf 'héllo 世界\\n'; exit 2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			jobID := "j-worker-" + tc.name
			goLog := filepath.Join(dir, "go.log")
			goResult := filepath.Join(dir, "go.result.json")
			bloodLog := filepath.Join(dir, "blood.log")
			bloodResult := filepath.Join(dir, "blood.result.json")

			goCode := runtime.RunJobWorker([]string{jobID, goLog, goResult, tc.shell, tc.command})

			cmd := exec.Command(probeBin, "__job-worker", jobID, bloodLog, bloodResult, tc.shell, tc.command)
			cmd.Env = probeEnv(goDataDir())
			cmd.Dir = dir
			_ = cmd.Run()
			bloodCode := cmd.ProcessState.ExitCode()

			if goCode != bloodCode {
				t.Fatalf("exit code: go %d, blood %d", goCode, bloodCode)
			}
			goLogBytes, err := os.ReadFile(goLog)
			if err != nil {
				t.Fatalf("read go log: %v", err)
			}
			bloodLogBytes, err := os.ReadFile(bloodLog)
			if err != nil {
				t.Fatalf("read blood log: %v", err)
			}
			if string(goLogBytes) != string(bloodLogBytes) {
				t.Fatalf("log mismatch:\n go:    %q\n blood: %q", goLogBytes, bloodLogBytes)
			}

			goResultObj := readResult(t, goResult)
			bloodResultObj := readResult(t, bloodResult)
			delete(goResultObj, "endedAt")
			delete(bloodResultObj, "endedAt")
			want, _ := json.Marshal(goResultObj)
			got, _ := json.Marshal(bloodResultObj)
			compareJSON(t, "result sidecar", want, got)
		})
	}
}

func readResult(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read result %s: %v", path, err)
	}
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		t.Fatalf("decode result %s: %v", path, err)
	}
	return obj
}

// TestJobWorkerInvalidArgsParity checks the argv guard.
func TestJobWorkerInvalidArgsParity(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"only-one"},
		{"j", "log", "result", "", "cmd"},
		{"", "log", "result", "/bin/sh", "cmd"},
		{"j", "", "result", "/bin/sh", "cmd"},
		{"j", "log", "", "/bin/sh", "cmd"},
	} {
		goCode := runtime.RunJobWorker(args)
		cmd := exec.Command(probeBin, append([]string{"__job-worker"}, args...)...)
		cmd.Env = probeEnv(goDataDir())
		_ = cmd.Run()
		bloodCode := cmd.ProcessState.ExitCode()
		if goCode != bloodCode {
			t.Fatalf("args %q: go %d, blood %d", args, goCode, bloodCode)
		}
	}
}

var _ = errors.Is

// TestJobWorkerResultErrorParity compares the result-error line (Go's
// PathError text) for a missing directory, a permission failure and a rename
// onto a directory.
func TestJobWorkerResultErrorParity(t *testing.T) {
	type errCase struct {
		name    string
		prepare func(t *testing.T, base string) string
		after   func(t *testing.T, base string)
	}
	noop := func(t *testing.T, base string) {}
	cases := []errCase{
		{
			name: "missing-dir",
			prepare: func(t *testing.T, base string) string {
				return filepath.Join(base, "missing", "r.json")
			},
			after: noop,
		},
		{
			name: "permission-denied",
			prepare: func(t *testing.T, base string) string {
				locked := filepath.Join(base, "locked")
				if err := os.MkdirAll(locked, 0o700); err != nil {
					t.Fatalf("mkdir locked: %v", err)
				}
				if err := os.Chmod(locked, 0o500); err != nil {
					t.Fatalf("chmod locked: %v", err)
				}
				return filepath.Join(locked, "r.json")
			},
			after: func(t *testing.T, base string) {
				_ = os.Chmod(filepath.Join(base, "locked"), 0o700)
			},
		},
		{
			name: "rename-onto-dir",
			prepare: func(t *testing.T, base string) string {
				target := filepath.Join(base, "r.json")
				if err := os.MkdirAll(target, 0o700); err != nil {
					t.Fatalf("mkdir target: %v", err)
				}
				return target
			},
			after: noop,
		},
	}
	pidRe := regexp.MustCompile(`\.\d+\.tmp`)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goDir := t.TempDir()
			bloodDir := t.TempDir()
			goResult := tc.prepare(t, goDir)
			bloodResult := tc.prepare(t, bloodDir)
			defer tc.after(t, goDir)
			defer tc.after(t, bloodDir)
			goLog := filepath.Join(goDir, "w.log")
			bloodLog := filepath.Join(bloodDir, "w.log")

			goCode := runtime.RunJobWorker([]string{"j-rerr", goLog, goResult, "/bin/sh", "true"})

			cmd := exec.Command(probeBin, "__job-worker", "j-rerr", bloodLog, bloodResult, "/bin/sh", "true")
			cmd.Env = probeEnv(goDataDir())
			cmd.Dir = bloodDir
			_ = cmd.Run()
			bloodCode := cmd.ProcessState.ExitCode()
			if goCode != bloodCode {
				t.Fatalf("exit code: go %d, blood %d", goCode, bloodCode)
			}
			goText, err := os.ReadFile(goLog)
			if err != nil {
				t.Fatalf("read go log: %v", err)
			}
			bloodText, err := os.ReadFile(bloodLog)
			if err != nil {
				t.Fatalf("read blood log: %v", err)
			}
			normalize := func(text, dir string) string {
				text = strings.ReplaceAll(text, dir, "<dir>")
				return pidRe.ReplaceAllString(text, ".<pid>.tmp")
			}
			if got, want := normalize(string(bloodText), bloodDir), normalize(string(goText), goDir); got != want {
				t.Fatalf("log mismatch:\n go:    %q\n blood: %q", want, got)
			}
		})
	}
}
