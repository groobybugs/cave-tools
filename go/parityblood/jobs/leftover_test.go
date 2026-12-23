//go:build parityblood

package jobsparity

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func replaceEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		name := entry
		if eq := strings.IndexByte(entry, '='); eq >= 0 {
			name = entry[:eq]
		}
		if _, replaced := overrides[name]; replaced {
			continue
		}
		out = append(out, entry)
	}
	for name, value := range overrides {
		out = append(out, name+"="+value)
	}
	return out
}

func TestJobWorkerNotifiesOrcaParity(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeOrca := filepath.Join(binDir, "orca-ide")
	script := "#!/bin/sh\n: > \"$ORCA_CAPTURE\"\nfor a in \"$@\"; do printf '%s\\0' \"$a\" >> \"$ORCA_CAPTURE\"; done\nexit 0\n"
	if err := os.WriteFile(fakeOrca, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	captureGo := filepath.Join(dir, "capture-go")
	captureBlood := filepath.Join(dir, "capture-blood")
	oldPath := os.Getenv("PATH")
	goPath := binDir + string(os.PathListSeparator) + oldPath

	t.Setenv("PATH", goPath)
	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "true")
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_test")
	t.Setenv("ORCA_CLI_COMMAND", "orca-ide")
	t.Setenv("ORCA_CAPTURE", captureGo)
	t.Setenv("CAVE_TOOLS_JOB_NOTIFY", "")
	t.Setenv("CAVE_TOOLS_JOB_NOTIFY_MODE", "")
	t.Setenv("CAVE_TOOLS_JOB_NOTIFY_OUTPUT", "")

	goLog := filepath.Join(dir, "go.log")
	goResult := filepath.Join(dir, "go.result.json")
	goCode := runtime.RunJobWorker([]string{"j-notify", goLog, goResult, "/bin/sh", "echo out; exit 7"})
	if goCode != 7 {
		t.Fatalf("go worker exit = %d, want 7", goCode)
	}

	bloodLog := filepath.Join(dir, "blood.log")
	bloodResult := filepath.Join(dir, "blood.result.json")
	bloodEnv := replaceEnv(probeEnv(goDataDir()), map[string]string{
		"PATH":                         goPath,
		"CAVE_TOOLS_ORCA_NOTIFY":       "true",
		"ORCA_TERMINAL_HANDLE":         "term_test",
		"ORCA_CLI_COMMAND":             "orca-ide",
		"ORCA_CAPTURE":                 captureBlood,
		"CAVE_TOOLS_JOB_NOTIFY":        "",
		"CAVE_TOOLS_JOB_NOTIFY_MODE":   "",
		"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "",
	})
	cmd := exec.Command(probeBin, "__job-worker", "j-notify", bloodLog, bloodResult, "/bin/sh", "echo out; exit 7")
	cmd.Env = bloodEnv
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 7 {
			t.Fatalf("blood worker: %v\n%s", err, out)
		}
	}
	if code := cmd.ProcessState.ExitCode(); code != 7 {
		t.Fatalf("blood worker exit = %d, want 7", code)
	}

	goCapture, err := os.ReadFile(captureGo)
	if err != nil {
		t.Fatalf("go did not invoke fake orca on PATH: %v", err)
	}
	bloodCapture, err := os.ReadFile(captureBlood)
	if err != nil {
		t.Fatalf("blood did not invoke fake orca on PATH: %v", err)
	}
	if len(goCapture) == 0 {
		t.Fatal("go fake orca capture is empty")
	}
	if !bytes.Equal(goCapture, bloodCapture) {
		t.Fatalf("orca invocation mismatch:\n go:    %q\n blood: %q", goCapture, bloodCapture)
	}
	if !strings.Contains(string(bloodCapture), "orchestration\x00send\x00--to\x00term_test\x00--subject\x00cave job done\x00") {
		t.Fatalf("unexpected orca argv: %q", bloodCapture)
	}
}
