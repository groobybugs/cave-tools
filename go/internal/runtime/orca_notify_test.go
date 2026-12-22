package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func clearOrcaTestEnv(t *testing.T) string {
	t.Helper()
	for _, key := range []string{
		"CAVE_TOOLS_ORCA_NOTIFY",
		"CAVE_TOOLS_JOB_NOTIFY",
		"CAVE_TOOLS_JOB_NOTIFY_MODE",
		"CAVE_TOOLS_JOB_NOTIFY_OUTPUT",
		"ORCA_TERMINAL_HANDLE",
		"ORCA_CLI_COMMAND",
		"ORCA_TEST_CAPTURE",
		"ORCA_TEST_EXIT",
	} {
		t.Setenv(key, "")
	}
	dataDir := filepath.Join(t.TempDir(), "data")
	t.Setenv("CAVE_TOOLS_DATA_DIR", dataDir)
	return dataDir
}

func writeFakeOrca(t *testing.T, dir, name string) string {
	t.Helper()
	if filepath.Separator != '/' {
		t.Skip("fake orca script requires POSIX")
	}
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\n" +
		"if [ -n \"$ORCA_TEST_CAPTURE\" ]; then\n" +
		"  printf '%s\\0' \"$@\" > \"$ORCA_TEST_CAPTURE\"\n" +
		"fi\n" +
		"exit \"${ORCA_TEST_EXIT:-0}\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake orca: %v", err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatalf("chmod fake orca: %v", err)
	}
	return path
}

func writeOrcaLog(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	return path
}

func readCapturedArgv(t *testing.T, capturePath string) []string {
	t.Helper()
	data, err := os.ReadFile(capturePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read capture: %v", err)
	}
	if len(data) == 0 {
		return []string{}
	}
	parts := bytes.Split(data, []byte{0})
	if len(parts) > 0 && len(parts[len(parts)-1]) == 0 {
		parts = parts[:len(parts)-1]
	}
	argv := make([]string, len(parts))
	for i, part := range parts {
		argv[i] = string(part)
	}
	return argv
}

func expectOrcaArgs(t *testing.T, capturePath, handle, body string) {
	t.Helper()
	got := readCapturedArgv(t, capturePath)
	want := []string{
		"orchestration", "send",
		"--to", handle,
		"--subject", "cave job done",
		"--body", body,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("orca argv = %#v, want %#v", got, want)
	}
}

func TestOrcaNotifyDisabledByDefault(t *testing.T) {
	clearOrcaTestEnv(t)
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture.bin")
	t.Setenv("ORCA_TEST_CAPTURE", capture)
	t.Setenv("ORCA_CLI_COMMAND", writeFakeOrca(t, dir, "orca-ide"))
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_test")
	logPath := writeOrcaLog(t, filepath.Join(dir, "job.log"), "job output\n")

	notifyOrcaJobDone("job-disabled", logPath, jobInt64Ptr(7), nil)
	if got := readCapturedArgv(t, capture); got != nil {
		t.Fatalf("disabled notification unexpectedly ran: %#v", got)
	}

	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "0")
	notifyOrcaJobDone("job-disabled", logPath, jobInt64Ptr(7), nil)
	if got := readCapturedArgv(t, capture); got != nil {
		t.Fatalf("CAVE_TOOLS_ORCA_NOTIFY=0 unexpectedly ran: %#v", got)
	}
}

func TestOrcaNotifyEnabledDeliversRedactedTail(t *testing.T) {
	dataDir := clearOrcaTestEnv(t)
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture.bin")
	t.Setenv("ORCA_TEST_CAPTURE", capture)
	fake := writeFakeOrca(t, dir, "orca-ide")
	handle := "term_abc-123:foo.bar"
	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "  TrUe ")
	t.Setenv("ORCA_CLI_COMMAND", fake)
	t.Setenv("ORCA_TERMINAL_HANDLE", "  "+handle+"  ")

	logPath := filepath.Join(dir, "job.log")
	content := "hello line\r\nAuthorization: Bearer supersecret123456\r\nleak " + logPath + " and " + dataDir + "\n\n"
	writeOrcaLog(t, logPath, content)

	notifyOrcaJobDone("job-1", logPath, jobInt64Ptr(7), nil)
	body := "cave job job-1 exited with exit code 7\n" +
		"hello line\n" +
		"Authorization: Bearer [REDACTED:Bearer token]\n" +
		"leak [REDACTED:path] and [REDACTED:path]"
	expectOrcaArgs(t, capture, handle, body)
}

func TestOrcaNotifySuppressedWhenNotificationsOff(t *testing.T) {
	clearOrcaTestEnv(t)
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture.bin")
	t.Setenv("ORCA_TEST_CAPTURE", capture)
	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
	t.Setenv("CAVE_TOOLS_JOB_NOTIFY", "  OfF ")
	t.Setenv("ORCA_CLI_COMMAND", writeFakeOrca(t, dir, "orca-ide"))
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_test")
	logPath := writeOrcaLog(t, filepath.Join(dir, "job.log"), "output\n")

	notifyOrcaJobDone("job-off", logPath, jobInt64Ptr(2), nil)
	if got := readCapturedArgv(t, capture); got != nil {
		t.Fatalf("CAVE_TOOLS_JOB_NOTIFY=off unexpectedly ran: %#v", got)
	}
}

func TestOrcaNotifyFailuresMode(t *testing.T) {
	clearOrcaTestEnv(t)
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture.bin")
	t.Setenv("ORCA_TEST_CAPTURE", capture)
	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
	t.Setenv("CAVE_TOOLS_JOB_NOTIFY_MODE", " Failures ")
	fake := writeFakeOrca(t, dir, "orca-ide")
	t.Setenv("ORCA_CLI_COMMAND", fake)
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_fail")
	logPath := writeOrcaLog(t, filepath.Join(dir, "job.log"), "failure line\n")

	notifyOrcaJobDone("job-zero", logPath, jobInt64Ptr(0), nil)
	if got := readCapturedArgv(t, capture); got != nil {
		t.Fatalf("failures mode sent exit 0 notification: %#v", got)
	}

	notifyOrcaJobDone("job-seven", logPath, jobInt64Ptr(7), nil)
	expectOrcaArgs(t, capture, "term_fail",
		"cave job job-seven exited with exit code 7\nfailure line")
}

func TestOrcaNotifyOutputModes(t *testing.T) {
	t.Run("off sends header only", func(t *testing.T) {
		clearOrcaTestEnv(t)
		dir := t.TempDir()
		capture := filepath.Join(dir, "capture.bin")
		t.Setenv("ORCA_TEST_CAPTURE", capture)
		t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
		t.Setenv("CAVE_TOOLS_JOB_NOTIFY_OUTPUT", " OFF ")
		t.Setenv("ORCA_CLI_COMMAND", writeFakeOrca(t, dir, "orca-ide"))
		t.Setenv("ORCA_TERMINAL_HANDLE", "term_out")
		logPath := writeOrcaLog(t, filepath.Join(dir, "job.log"), "line one\nline two\n")

		notifyOrcaJobDone("job-out", logPath, jobInt64Ptr(3), nil)
		expectOrcaArgs(t, capture, "term_out", "cave job job-out exited with exit code 3")
	})

	t.Run("failures omits output on success", func(t *testing.T) {
		clearOrcaTestEnv(t)
		dir := t.TempDir()
		capture := filepath.Join(dir, "capture.bin")
		t.Setenv("ORCA_TEST_CAPTURE", capture)
		t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
		t.Setenv("CAVE_TOOLS_JOB_NOTIFY_OUTPUT", "failures")
		t.Setenv("ORCA_CLI_COMMAND", writeFakeOrca(t, dir, "orca-ide"))
		t.Setenv("ORCA_TERMINAL_HANDLE", "term_out")
		logPath := writeOrcaLog(t, filepath.Join(dir, "job.log"), "success output\n")

		notifyOrcaJobDone("job-ok", logPath, jobInt64Ptr(0), nil)
		expectOrcaArgs(t, capture, "term_out", "cave job job-ok exited with exit code 0")

		notifyOrcaJobDone("job-bad", logPath, jobInt64Ptr(5), nil)
		expectOrcaArgs(t, capture, "term_out", "cave job job-bad exited with exit code 5\nsuccess output")
	})
}

func TestOrcaNotifyLogSafety(t *testing.T) {
	clearOrcaTestEnv(t)
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture.bin")
	t.Setenv("ORCA_TEST_CAPTURE", capture)
	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
	t.Setenv("ORCA_CLI_COMMAND", writeFakeOrca(t, dir, "orca-ide"))
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_safe")
	realLog := writeOrcaLog(t, filepath.Join(dir, "real.log"), "secret-from-target\n")
	symlinkLog := filepath.Join(dir, "link.log")
	if err := os.Symlink(realLog, symlinkLog); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	missingLog := filepath.Join(dir, "missing.log")
	emptyLog := writeOrcaLog(t, filepath.Join(dir, "empty.log"), "")
	dirLog := filepath.Join(dir, "logdir")
	if err := os.Mkdir(dirLog, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	cases := []struct {
		name    string
		logPath string
	}{
		{"symlink", symlinkLog},
		{"missing", missingLog},
		{"empty", emptyLog},
		{"directory", dirLog},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(capture)
			notifyOrcaJobDone("job-safe", tc.logPath, jobInt64Ptr(2), nil)
			args := readCapturedArgv(t, capture)
			want := []string{
				"orchestration", "send",
				"--to", "term_safe",
				"--subject", "cave job done",
				"--body", "cave job job-safe exited with exit code 2",
			}
			if !reflect.DeepEqual(args, want) {
				t.Fatalf("argv = %#v, want %#v", args, want)
			}
			if strings.Contains(args[7], "secret-from-target") {
				t.Fatalf("symlink log content leaked: %q", args[7])
			}
		})
	}
}

func TestOrcaNotifySecurityGuards(t *testing.T) {
	clearOrcaTestEnv(t)
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture.bin")
	t.Setenv("ORCA_TEST_CAPTURE", capture)
	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_good")
	fake := writeFakeOrca(t, dir, "orca-ide")
	t.Setenv("ORCA_CLI_COMMAND", fake)
	logPath := writeOrcaLog(t, filepath.Join(dir, "job.log"), "output\n")

	for _, name := range []string{"sh", "curl"} {
		t.Run("rejects command "+name, func(t *testing.T) {
			t.Setenv("ORCA_CLI_COMMAND", writeFakeOrca(t, dir, name))
			_ = os.Remove(capture)
			notifyOrcaJobDone("job-sec", logPath, jobInt64Ptr(1), nil)
			if got := readCapturedArgv(t, capture); got != nil {
				t.Fatalf("non-allowlisted command %q ran: %#v", name, got)
			}
		})
	}

	invalidHandles := []string{
		"--bad",
		"-leading",
		"has space",
		"line\nbreak",
		"",
		"bad$handle",
		strings.Repeat("a", 129),
	}
	for _, handle := range invalidHandles {
		t.Run("rejects handle "+strings.ReplaceAll(handle, "\n", "\\n"), func(t *testing.T) {
			t.Setenv("ORCA_TERMINAL_HANDLE", handle)
			_ = os.Remove(capture)
			notifyOrcaJobDone("job-sec", logPath, jobInt64Ptr(1), nil)
			if got := readCapturedArgv(t, capture); got != nil {
				t.Fatalf("invalid handle %q ran: %#v", handle, got)
			}
		})
	}

	t.Run("accepts case-insensitive exe suffix", func(t *testing.T) {
		t.Setenv("ORCA_TERMINAL_HANDLE", "term_good")
		t.Setenv("ORCA_CLI_COMMAND", writeFakeOrca(t, dir, "ORCA-IDE.EXE"))
		_ = os.Remove(capture)
		notifyOrcaJobDone("job-sec", logPath, jobInt64Ptr(1), nil)
		expectOrcaArgs(t, capture, "term_good",
			"cave job job-sec exited with exit code 1\noutput")
	})
}

func TestOrcaNotifyFailOpenWhenBinaryFails(t *testing.T) {
	clearOrcaTestEnv(t)
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture.bin")
	t.Setenv("ORCA_TEST_CAPTURE", capture)
	t.Setenv("ORCA_TEST_EXIT", "9")
	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
	t.Setenv("ORCA_CLI_COMMAND", writeFakeOrca(t, dir, "orca-ide"))
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_failopen")
	logPath := writeOrcaLog(t, filepath.Join(dir, "job.log"), "output\n")

	notifyOrcaJobDone("job-failopen", logPath, jobInt64Ptr(4), nil)
	expectOrcaArgs(t, capture, "term_failopen",
		"cave job job-failopen exited with exit code 4\noutput")
}

func TestOrcaNotifyTailLimits(t *testing.T) {
	clearOrcaTestEnv(t)
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture.bin")
	t.Setenv("ORCA_TEST_CAPTURE", capture)
	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
	t.Setenv("ORCA_CLI_COMMAND", writeFakeOrca(t, dir, "orca-ide"))
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_limits")

	var lines []string
	for i := 1; i <= 25; i++ {
		lines = append(lines, fmt.Sprintf("line-%02d-%s", i, strings.Repeat("a", 300)))
	}
	logPath := writeOrcaLog(t, filepath.Join(dir, "job.log"), strings.Join(lines, "\n")+"\n")
	notifyOrcaJobDone("job-limits", logPath, jobInt64Ptr(0), nil)
	body := readCapturedArgv(t, capture)[7]
	hint := "... (truncated; call cave__bash_status { \"jobId\": \"job-limits\" } for full output)"
	if !strings.HasSuffix(body, "\n"+hint) {
		t.Fatalf("body missing truncation hint: %q", body)
	}
	trimmed := strings.TrimSuffix(body, "\n"+hint)
	parts := strings.Split(trimmed, "\n")
	if len(parts) < 2 || parts[0] != "cave job job-limits exited with exit code 0" {
		t.Fatalf("body header = %q", body)
	}
	tailLines := parts[1:]
	if len(tailLines) > orcaTailMaxLines {
		t.Fatalf("tail lines = %d, want <= %d", len(tailLines), orcaTailMaxLines)
	}
	for _, line := range tailLines {
		if utf8.RuneCountInString(line) > orcaLineMaxChars {
			t.Fatalf("line length = %d, want <= %d", utf8.RuneCountInString(line), orcaLineMaxChars)
		}
	}
	tail := strings.Join(tailLines, "\n")
	if utf8.RuneCountInString(tail) > orcaTailMaxChars {
		t.Fatalf("tail chars = %d, want <= %d", utf8.RuneCountInString(tail), orcaTailMaxChars)
	}
	if !strings.Contains(tail, "line-25-") {
		t.Fatalf("tail lost newest line: %q", tail)
	}
	if strings.Contains(tail, "line-01-") {
		t.Fatalf("tail kept oldest line beyond 20-line limit: %q", tail)
	}

	// A >16KiB log is read from the last 16384 bytes and still marks truncation.
	_ = os.Remove(capture)
	bigPath := writeOrcaLog(t, filepath.Join(dir, "big.log"), strings.Repeat("z", 20000)+"\n")
	notifyOrcaJobDone("job-big", bigPath, jobInt64Ptr(0), nil)
	bigBody := readCapturedArgv(t, capture)[7]
	if !strings.Contains(bigBody, "... (truncated; call cave__bash_status") {
		t.Fatalf("big log body missing truncation hint: %q", bigBody)
	}
}

func TestRunJobWorkerOrcaNotifyPreservesExitCode(t *testing.T) {
	dataDir := clearOrcaTestEnv(t)
	dir := t.TempDir()
	if filepath.Separator != '/' {
		t.Skip("test uses /bin/sh")
	}
	capture := filepath.Join(dir, "capture.bin")
	t.Setenv("ORCA_TEST_CAPTURE", capture)
	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
	t.Setenv("ORCA_CLI_COMMAND", writeFakeOrca(t, dir, "orca-ide"))
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_e2e")

	logPath := filepath.Join(dir, "e2e.log")
	resultPath := filepath.Join(dir, "e2e.result.json")
	command := `printf 'e2e line\nAuthorization: Bearer supersecret123456\n'; exit 7`
	header := "# cave-job jobe2e\n# command: " + command + "\n# started: 2026-01-01T00:00:00.000Z\n\n"
	writeOrcaLog(t, logPath, header)

	code := RunJobWorker([]string{"jobe2e", logPath, resultPath, "/bin/sh", command})
	if code != 7 {
		t.Fatalf("RunJobWorker exit code = %d, want 7", code)
	}
	data, err := os.ReadFile(resultPath)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	var result durableJobResult
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.ExitCode == nil || *result.ExitCode != 7 || result.Signal != nil {
		t.Fatalf("durable result = %+v, want exitCode 7", result)
	}

	expectOrcaArgs(t, capture, "term_e2e",
		"cave job jobe2e exited with exit code 7\n"+
			"e2e line\n"+
			"Authorization: Bearer [REDACTED:Bearer token]\n"+
			"\n"+
			"[cave-job exit=7]")
	body := readCapturedArgv(t, capture)[7]
	for _, forbidden := range []string{"supersecret123456", "printf 'e2e", "# command:", logPath, dataDir} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("notification body leaked %q: %q", forbidden, body)
		}
	}
}
