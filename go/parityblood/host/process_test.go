//go:build parityblood

package hostparity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

type processResult struct {
	Stdout          string
	Stderr          string
	Output          string
	ExitCode        *int
	Signal          *string
	TimedOut        bool
	StdoutTruncated bool
	StderrTruncated bool
}

type bloodProcessEnvelope struct {
	OK     bool   `json:"ok"`
	Error  string `json:"error"`
	Result *struct {
		Stdout          string  `json:"stdout"`
		Stderr          string  `json:"stderr"`
		Output          string  `json:"output"`
		ExitCode        *int    `json:"exitCode"`
		Signal          *string `json:"signal"`
		TimedOut        bool    `json:"timedOut"`
		StdoutTruncated bool    `json:"stdoutTruncated"`
		StderrTruncated bool    `json:"stderrTruncated"`
	} `json:"result"`
}

func resultFromRuntime(r runtime.RunCommandResult) processResult {
	return processResult{
		Stdout:          r.Stdout,
		Stderr:          r.Stderr,
		Output:          r.Output,
		ExitCode:        r.ExitCode,
		Signal:          r.Signal,
		TimedOut:        r.TimedOut,
		StdoutTruncated: r.StdoutTruncated,
		StderrTruncated: r.StderrTruncated,
	}
}

func resultFromBlood(r *struct {
	Stdout          string  `json:"stdout"`
	Stderr          string  `json:"stderr"`
	Output          string  `json:"output"`
	ExitCode        *int    `json:"exitCode"`
	Signal          *string `json:"signal"`
	TimedOut        bool    `json:"timedOut"`
	StdoutTruncated bool    `json:"stdoutTruncated"`
	StderrTruncated bool    `json:"stderrTruncated"`
}) processResult {
	return processResult{
		Stdout:          r.Stdout,
		Stderr:          r.Stderr,
		Output:          r.Output,
		ExitCode:        r.ExitCode,
		Signal:          r.Signal,
		TimedOut:        r.TimedOut,
		StdoutTruncated: r.StdoutTruncated,
		StderrTruncated: r.StderrTruncated,
	}
}

func runBloodCLI(t *testing.T, env map[string]string, opts runtime.RunCommandOptions, command string, extraArgs ...string) (bloodProcessEnvelope, time.Duration) {
	t.Helper()
	args := []string{"run"}
	if opts.Timeout != 0 {
		args = append(args, "--timeout-ms", strconv.FormatInt(opts.Timeout, 10))
	}
	if opts.MaxBytes != 0 {
		args = append(args, "--max-bytes", strconv.FormatUint(uint64(opts.MaxBytes), 10))
	}
	if opts.MaxLines != 0 {
		args = append(args, "--max-lines", strconv.FormatUint(uint64(opts.MaxLines), 10))
	}
	if opts.ForceKillAfterMs != 0 {
		args = append(args, "--force-kill-after-ms", strconv.FormatInt(opts.ForceKillAfterMs, 10))
	}
	if opts.Shell != "" {
		args = append(args, "--shell", opts.Shell)
	}
	if opts.Cwd != "" {
		args = append(args, "--cwd", opts.Cwd)
	}
	args = append(args, extraArgs...)
	args = append(args, "--", command)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bloodBin, args...)
	cmd.Env = envSlice(env)
	cmd.Dir = repoRoot
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start)
	if ctx.Err() != nil {
		t.Fatalf("blood run timed out: %v stderr=%q", ctx.Err(), stderr.String())
	}
	out := strings.TrimSpace(stdout.String())
	var envelope bloodProcessEnvelope
	if out != "" {
		if jsonErr := json.Unmarshal([]byte(out), &envelope); jsonErr != nil {
			t.Fatalf("blood run stdout not JSON (%v): %q stderr=%q", jsonErr, out, stderr.String())
		}
	}
	if err != nil && out == "" {
		t.Fatalf("blood run failed without JSON: %v stderr=%q", err, stderr.String())
	}
	return envelope, elapsed
}

func runGoProcess(t *testing.T, env map[string]string, opts runtime.RunCommandOptions, command string) (runtime.RunCommandResult, time.Duration) {
	t.Helper()
	ctx := goContext(opts.Cwd, env)
	start := time.Now()
	res, err := runtime.RunCommand(ctx, command, opts)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("go RunCommand(%q) failed: %v", command, err)
	}
	return res, elapsed
}

func assertSameResult(t *testing.T, label string, goRes runtime.RunCommandResult, blood bloodProcessEnvelope) {
	t.Helper()
	if !blood.OK || blood.Result == nil {
		t.Fatalf("%s: blood error: ok=%v error=%q", label, blood.OK, blood.Error)
	}
	got := resultFromBlood(blood.Result)
	want := resultFromRuntime(goRes)
	if !reflect.DeepEqual(got, want) {
		if got.Stdout != want.Stdout {
			t.Errorf("%s stdout differs: go_len=%d blood_len=%d first_diff=%d go_tail=%q blood_tail=%q", label, len(want.Stdout), len(got.Stdout), firstDiff(want.Stdout, got.Stdout), tailSample(want.Stdout), tailSample(got.Stdout))
		}
		if got.Stderr != want.Stderr {
			t.Errorf("%s stderr differs: go_len=%d blood_len=%d first_diff=%d go_tail=%q blood_tail=%q", label, len(want.Stderr), len(got.Stderr), firstDiff(want.Stderr, got.Stderr), tailSample(want.Stderr), tailSample(got.Stderr))
		}
		if got.Output != want.Output {
			t.Errorf("%s output differs: go_len=%d blood_len=%d first_diff=%d", label, len(want.Output), len(got.Output), firstDiff(want.Output, got.Output))
		}
		if got.ExitCode == nil != (want.ExitCode == nil) || (got.ExitCode != nil && *got.ExitCode != *want.ExitCode) {
			t.Errorf("%s exitCode differs: go=%v blood=%v", label, ptrValue(want.ExitCode), ptrValue(got.ExitCode))
		}
		if got.Signal == nil != (want.Signal == nil) || (got.Signal != nil && *got.Signal != *want.Signal) {
			t.Errorf("%s signal differs: go=%v blood=%v", label, ptrValueString(want.Signal), ptrValueString(got.Signal))
		}
		if got.TimedOut != want.TimedOut || got.StdoutTruncated != want.StdoutTruncated || got.StderrTruncated != want.StderrTruncated {
			t.Errorf("%s flags differ: go=%#v blood=%#v", label, want, got)
		}
		t.Fatalf("%s mismatch", label)
	}
}

func firstDiff(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	if len(a) != len(b) {
		return n
	}
	return -1
}

func tailSample(s string) string {
	if len(s) <= 80 {
		return s
	}
	return s[len(s)-80:]
}

func ptrValue(p *int) string {
	if p == nil {
		return "nil"
	}
	return fmt.Sprintf("%d", *p)
}

func ptrValueString(p *string) string {
	if p == nil {
		return "nil"
	}
	return *p
}

func TestProcessParityCore(t *testing.T) {
	dir := t.TempDir()
	env := processEnv(map[string]string{"PARITY_PROBE": "hello-env"})
	cases := []struct {
		name    string
		command string
		opts    runtime.RunCommandOptions
	}{
		{"stdout", "echo hi", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"stderr and combined", "echo out; echo err >&2", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"exit code", "exit 7", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"signal", "kill -9 $$", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"missing binary", "cave-not-a-real-command-xyz", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"whitespace command", " ", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"cwd", "pwd", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"env", `printf '%s' "$PARITY_PROBE"`, runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"max lines", "printf 'a\\nb\\nc\\n'", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir, MaxLines: 2}},
		{"max bytes", "printf 'abcdefghij'", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir, MaxBytes: 4}},
		{"max bytes multibyte cap", "printf '\\303\\251'", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir, MaxBytes: 1}},
		{"invalid utf8 truncated", "printf '\\342\\202'", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"invalid utf8 stray", "printf '\\200\\200'", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"invalid utf8 lead", "printf '\\377a'", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"invalid utf8 overlong", "printf '\\300\\200'", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"unicode", "printf 'h\\303\\251llo \\360\\237\\230\\200'", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"timeout disabled", "sleep 0.05", runtime.RunCommandOptions{Timeout: 0, Cwd: dir}},
		{"timeout sends SIGTERM", "sleep 5", runtime.RunCommandOptions{Timeout: 100, Cwd: dir}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goRes, _ := runGoProcess(t, env, tc.opts, tc.command)
			blood, _ := runBloodCLI(t, env, tc.opts, tc.command)
			assertSameResult(t, tc.name, goRes, blood)
		})
	}
}

func TestProcessSpawnErrorsParity(t *testing.T) {
	dir := t.TempDir()
	env := processEnv(nil)
	nonExec := filepath.Join(dir, "not-executable")
	if err := os.WriteFile(nonExec, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		command string
		opts    runtime.RunCommandOptions
	}{
		{"empty command", "", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}},
		{"missing shell", "echo hi", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir, Shell: "/nonexistent/sh"}},
		{"non-executable shell", "echo hi", runtime.RunCommandOptions{Timeout: 5000, Cwd: dir, Shell: nonExec}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goRes, err := runtime.RunCommand(goContext(tc.opts.Cwd, env), tc.command, tc.opts)
			if err == nil {
				t.Fatalf("go RunCommand unexpectedly succeeded: %#v", goRes)
			}
			blood, _ := runBloodCLI(t, env, tc.opts, tc.command)
			if blood.OK || blood.Result != nil {
				t.Fatalf("blood unexpectedly succeeded: %#v", blood)
			}
			if blood.Error != err.Error() {
				t.Fatalf("error mismatch\n go:    %q\n blood: %q", err.Error(), blood.Error)
			}
		})
	}
}

func TestProcessStdinParity(t *testing.T) {
	dir := t.TempDir()
	env := processEnv(nil)
	// Go's RunCommand has no stdin option: its child reads /dev/null (EOF).
	// Blood matches that default, and offers an explicit stdin extension.
	opts := runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}
	goRes, _ := runGoProcess(t, env, opts, "cat")
	blood, _ := runBloodCLI(t, env, opts, "cat")
	assertSameResult(t, "default null stdin", goRes, blood)
	if goRes.Stdout != "" || goRes.ExitCode == nil || *goRes.ExitCode != 0 {
		t.Fatalf("go null stdin result = %#v", goRes)
	}
	bloodStdin, _ := runBloodCLI(t, env, opts, "cat", "--stdin", "stdin-payload-\u00e9")
	if !bloodStdin.OK || bloodStdin.Result == nil || bloodStdin.Result.Stdout != "stdin-payload-\u00e9" {
		t.Fatalf("blood stdin extension = %#v", bloodStdin)
	}
}

func TestProcessStdinLargePayloadAndNoReaderTimeout(t *testing.T) {
	dir := t.TempDir()
	env := processEnv(nil)

	// >1 MB payload, passed through a file because argv is limited.
	line := []byte("parity-line-%06d-abcdefghijklmnopqrstuvwxyz\n")
	payload := make([]byte, 0, 1200000)
	for i := 0; i < 26000; i++ {
		payload = append(payload, []byte(fmt.Sprintf(string(line), i))...)
	}
	if len(payload) <= 1024*1024 {
		t.Fatalf("payload is only %d bytes, need > 1 MB", len(payload))
	}
	payloadPath := filepath.Join(dir, "stdin-payload.txt")
	if err := os.WriteFile(payloadPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	// Expected values come from the Go reference reading the same content
	// through a shell redirection; Blood feeds it via the process runner's
	// stdin pipe.
	goOpts := runtime.RunCommandOptions{Timeout: 5000, Cwd: dir}
	goRes, _ := runGoProcess(t, env, goOpts, fmt.Sprintf("cat '%s'", payloadPath))
	blood, _ := runBloodCLI(t, env, goOpts, "cat", "--stdin-file", payloadPath)
	assertSameResult(t, "large stdin through cat", goRes, blood)
	if goRes.ExitCode == nil || *goRes.ExitCode != 0 {
		t.Fatalf("large stdin cat exit = %#v", goRes.ExitCode)
	}

	// A child that never reads stdin must still hit the timeout rather than
	// blocking in the stdin write. Go's reference has no stdin input; the
	// comparable command is sleep 5 with the same timeout/grace options.
	timeoutOpts := runtime.RunCommandOptions{Timeout: 300, ForceKillAfterMs: 300, Cwd: dir}
	goSleep, goElapsed := runGoProcess(t, env, timeoutOpts, "sleep 5")
	bloodSleep, bloodElapsed := runBloodCLI(t, env, timeoutOpts, "sleep 5", "--stdin-file", payloadPath)
	assertSameResult(t, "stdin writer timeout with non-reading child", goSleep, bloodSleep)
	if !goSleep.TimedOut || bloodSleep.Result == nil || !bloodSleep.Result.TimedOut {
		t.Fatalf("expected timeout both sides: go=%#v blood=%#v", goSleep, bloodSleep)
	}
	if bloodElapsed > 2*time.Second {
		t.Fatalf("blood stdin writer took %v instead of timing out promptly", bloodElapsed)
	}
	if bloodElapsed < 250*time.Millisecond {
		t.Fatalf("blood stdin writer returned too early: %v", bloodElapsed)
	}
	_ = goElapsed
}

func TestProcessLargeOutputStreams(t *testing.T) {
	dir := t.TempDir()
	env := processEnv(nil)
	command := "head -c 52428800 /dev/zero | tr '\\0' 'A' & head -c 52428800 /dev/zero | tr '\\0' 'B' >&2 & wait"
	opts := runtime.RunCommandOptions{Timeout: 60000, Cwd: dir}
	goRes, _ := runGoProcess(t, env, opts, command)
	blood, _ := runBloodCLI(t, env, opts, command)
	assertSameResult(t, "50MB both streams", goRes, blood)
	if !goRes.StdoutTruncated || !goRes.StderrTruncated {
		t.Fatalf("expected both streams truncated: %#v", goRes)
	}
	if len(goRes.Stdout) != 102400 || len(goRes.Stderr) != 102400 {
		t.Fatalf("capture lengths = %d/%d, want 102400/102400", len(goRes.Stdout), len(goRes.Stderr))
	}
	if strings.Trim(goRes.Stdout, "A") != "" || strings.Trim(goRes.Stderr, "B") != "" {
		t.Fatal("captured tails contain unexpected data")
	}
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file %s: %v", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("invalid pid %q in %s: %v", string(data), path, err)
	}
	return pid
}

func verifyPIDGone(t *testing.T, label string, pid int) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	var lastState string
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		state := ""
		if data, readErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); readErr == nil {
			if idx := strings.LastIndex(string(data), ") "); idx >= 0 && idx+2 < len(data) {
				state = string(data[idx+2])
			}
		}
		lastState = fmt.Sprintf("kill=%v stat_state=%q", err, state)
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("%s: pid %d still present (%s)", label, pid, lastState)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func termIgnoringCommand(dir string) string {
	shellPID := filepath.Join(dir, "shell.pid")
	grandPID := filepath.Join(dir, "grand.pid")
	return fmt.Sprintf("echo $$ > %q; trap '' TERM; (trap '' TERM; exec sleep 10) & echo $! > %q; wait", shellPID, grandPID)
}

func TestProcessTimeoutKillsWholeGroup(t *testing.T) {
	env := processEnv(nil)
	goDir := t.TempDir()
	bloodDir := t.TempDir()
	opts := runtime.RunCommandOptions{Timeout: 200, ForceKillAfterMs: 300}
	goRes, goElapsed := runGoProcess(t, env, func() runtime.RunCommandOptions {
		o := opts
		o.Cwd = goDir
		o.Timeout = 200
		o.ForceKillAfterMs = 300
		return o
	}(), termIgnoringCommand(goDir))
	bloodOpts := runtime.RunCommandOptions{Timeout: 200, ForceKillAfterMs: 300, Cwd: bloodDir}
	blood, bloodElapsed := runBloodCLI(t, env, bloodOpts, termIgnoringCommand(bloodDir))
	assertSameResult(t, "timeout group kill", goRes, blood)
	if goRes.TimedOut != true || goRes.Signal == nil || *goRes.Signal != "SIGKILL" || goRes.ExitCode != nil {
		t.Fatalf("go timeout result = %#v", goRes)
	}
	if goElapsed < 350*time.Millisecond || goElapsed > 5*time.Second {
		t.Fatalf("go timeout elapsed = %v (expected timeout+grace)", goElapsed)
	}
	if bloodElapsed < 350*time.Millisecond || bloodElapsed > 5*time.Second {
		t.Fatalf("blood timeout elapsed = %v (expected timeout+grace)", bloodElapsed)
	}
	for _, dir := range []string{goDir, bloodDir} {
		shellPID := readPID(t, filepath.Join(dir, "shell.pid"))
		grandPID := readPID(t, filepath.Join(dir, "grand.pid"))
		verifyPIDGone(t, "shell "+dir, shellPID)
		verifyPIDGone(t, "grandchild "+dir, grandPID)
	}
}

func TestProcessCancellationKillsWholeGroup(t *testing.T) {
	env := processEnv(nil)
	goDir := t.TempDir()
	bloodDir := t.TempDir()

	goOpts := runtime.RunCommandOptions{Cwd: goDir, ForceKillAfterMs: 300}
	baseCtx := runtime.WithKillOnCancel(goContext(goDir, env))
	cancelCtx, cancel := context.WithCancel(baseCtx)
	goCancel := make(chan struct{})
	go func() {
		select {
		case <-time.After(150 * time.Millisecond):
			cancel()
		case <-goCancel:
		}
	}()
	start := time.Now()
	goRes, err := runtime.RunCommand(cancelCtx, termIgnoringCommand(goDir), goOpts)
	goElapsed := time.Since(start)
	close(goCancel)
	cancel()
	if err != nil {
		t.Fatalf("go cancel RunCommand: %v", err)
	}

	bloodOpts := runtime.RunCommandOptions{Cwd: bloodDir, ForceKillAfterMs: 300}
	blood, bloodElapsed := runBloodCLI(t, env, bloodOpts, termIgnoringCommand(bloodDir), "--cancel-after-ms", "150")
	assertSameResult(t, "cancellation group kill", goRes, blood)
	if goRes.TimedOut || goRes.Signal == nil || *goRes.Signal != "SIGKILL" || goRes.ExitCode != nil {
		t.Fatalf("go cancel result = %#v", goRes)
	}
	if goElapsed < 300*time.Millisecond || goElapsed > 5*time.Second {
		t.Fatalf("go cancel elapsed = %v", goElapsed)
	}
	if bloodElapsed < 300*time.Millisecond || bloodElapsed > 5*time.Second {
		t.Fatalf("blood cancel elapsed = %v", bloodElapsed)
	}
	for _, dir := range []string{goDir, bloodDir} {
		shellPID := readPID(t, filepath.Join(dir, "shell.pid"))
		grandPID := readPID(t, filepath.Join(dir, "grand.pid"))
		verifyPIDGone(t, "shell "+dir, shellPID)
		verifyPIDGone(t, "grandchild "+dir, grandPID)
	}
}

func waitForFileContains(t *testing.T, path, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q in %s (last=%q err=%v)", want, path, string(data), err)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func waitPIDAlive(t *testing.T, label string, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if err == nil {
			return
		}
		if errors.Is(err, syscall.ESRCH) && time.Now().After(deadline) {
			t.Fatalf("%s: pid %d exited before we observed it alive", label, pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDetachedChildOutlivesParent(t *testing.T) {
	t.Run("go reference", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, "detached.log")
		pidPath := filepath.Join(dir, "detached.pid")
		env := os.Environ()
		env = append(env,
			"PARITY_GO_DETACH_HELPER=1",
			"PARITY_HELPER_LOG="+logPath,
			"PARITY_HELPER_PIDFILE="+pidPath,
			"PARITY_HELPER_CWD="+dir,
		)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0])
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go detach helper failed: %v output=%q", err, out)
		}
		pid := readPID(t, pidPath)
		t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
		waitPIDAlive(t, "go detached", pid)
		if _, err := os.Stat(logPath); err == nil {
			// A marker before the parent exits would not prove outliving; the
			// command sleeps 0.6s, so the log cannot be complete yet.
			data, _ := os.ReadFile(logPath)
			if strings.Contains(string(data), "go-detached-ok") {
				t.Fatalf("go marker appeared before parent exit: %q", data)
			}
		}
		waitForFileContains(t, logPath, "go-detached-ok", 6*time.Second)
		verifyPIDGone(t, "go detached", pid)
	})

	t.Run("blood detach", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, "detached.log")
		env := processEnv(map[string]string{"HOME": dir})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bloodBin, "detach", "--log", logPath, "--", "sleep 0.6; echo blood-detached-ok")
		cmd.Env = envSlice(env)
		cmd.Dir = dir
		start := time.Now()
		out, err := cmd.CombinedOutput()
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("blood detach failed: %v output=%q", err, out)
		}
		if elapsed > 5*time.Second {
			t.Fatalf("blood detach parent took %v", elapsed)
		}
		var envelope struct {
			OK    bool   `json:"ok"`
			PID   int    `json:"pid"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &envelope); err != nil || !envelope.OK || envelope.PID <= 0 {
			t.Fatalf("blood detach output=%q err=%v parsed=%#v", out, err, envelope)
		}
		pid := envelope.PID
		t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
		waitPIDAlive(t, "blood detached", pid)
		if _, err := os.Stat(logPath); err == nil {
			data, _ := os.ReadFile(logPath)
			if strings.Contains(string(data), "blood-detached-ok") {
				t.Fatalf("blood marker appeared before parent exit: %q", data)
			}
		}
		waitForFileContains(t, logPath, "blood-detached-ok", 6*time.Second)
		verifyPIDGone(t, "blood detached", pid)
	})
}
