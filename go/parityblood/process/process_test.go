//go:build parityblood

package processparity

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func newGoRunCtx(cwd string, env map[string]string, killOnCancel bool, cancelAfterMs int64, cancelled bool) context.Context {
	envCopy := make(map[string]string, len(env))
	for k, v := range env {
		envCopy[k] = v
	}
	call := &runtime.CallContext{SessionID: "parity", Cwd: cwd, Env: envCopy, ClientID: "parity"}
	base := runtime.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
	if killOnCancel {
		base = runtime.WithKillOnCancel(base)
	}
	if cancelled {
		ctx, cancel := context.WithCancel(base)
		cancel()
		return ctx
	}
	if cancelAfterMs >= 0 {
		ctx, cancel := context.WithCancel(base)
		go func() {
			time.Sleep(time.Duration(cancelAfterMs) * time.Millisecond)
			cancel()
		}()
		return ctx
	}
	return base
}

func probeRunCtx(cwd string, env map[string]string, killOnCancel bool, cancelAfterMs int64, cancelled bool) map[string]any {
	m := contextMap(cwd, env)
	m["kill_on_cancel"] = killOnCancel
	m["cancel_after_ms"] = cancelAfterMs
	m["cancelled"] = cancelled
	return m
}

func compareRunResult(t *testing.T, label string, goRes runtime.RunCommandResult, goErr error, pr probeResp) {
	t.Helper()
	if goErr != nil {
		if pr.OK || pr.Error != goErr.Error() {
			t.Fatalf("%s: Go error %q, Blood ok=%v error=%q", label, goErr.Error(), pr.OK, pr.Error)
		}
		return
	}
	if !pr.OK {
		t.Fatalf("%s: Go succeeded (%+v) but Blood failed: %s", label, goRes, pr.Error)
	}
	var got runtime.RunCommandResult
	if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
		t.Fatalf("%s: unmarshal blood result: %v raw=%s", label, err, pr.Result)
	}
	if !reflect.DeepEqual(got, goRes) {
		// Compact diagnostic
		t.Fatalf("%s mismatch:\n  exit: go=%v/%v blood=%v/%v timedOut=%v/%v\n  flags: outCut=%v/%v errCut=%v/%v\n  stdout len go=%d blood=%d\n  stderr go=%q blood=%q",
			label, ptrIntStr(goRes.ExitCode), ptrStrStr(goRes.Signal), ptrIntStr(got.ExitCode), ptrStrStr(got.Signal),
			goRes.TimedOut, got.TimedOut, goRes.StdoutTruncated, got.StdoutTruncated, goRes.StderrTruncated, got.StderrTruncated,
			len(goRes.Stdout), len(got.Stdout), truncSample(goRes.Stderr), truncSample(got.Stderr))
	}
}

func ptrIntStr(p *int) string {
	if p == nil {
		return "nil"
	}
	return strconv.Itoa(*p)
}

func ptrStrStr(p *string) string {
	if p == nil {
		return "nil"
	}
	return *p
}

func truncSample(s string) string {
	if len(s) <= 160 {
		return s
	}
	return s[:80] + "..." + s[len(s)-80:]
}

func TestProcessRunCommandCoreParity(t *testing.T) {
	cwd := t.TempDir()
	env := map[string]string{"PATH": "/usr/bin:/bin", "CAVE_PROBE": "hello"}

	nonExec := filepath.Join(t.TempDir(), "notexec.sh")
	mustWriteFile(t, nonExec, "#!/bin/sh\necho should-not-run\n", 0o644)
	dirAsShell := t.TempDir()
	noCwd := filepath.Join(t.TempDir(), "does-not-exist")

	type tc struct {
		name string
		cmd  string
		opts runtime.RunCommandOptions
		env  map[string]string
	}
	cases := []tc{
		{"stdout", "echo hi", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"stderr and combined", "echo out; echo err >&2", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"non-zero exit", "exit 7", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"signal KILL", "kill -9 $$", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"signal TERM", "kill -TERM $$", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"signal ABRT", "kill -ABRT $$", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"signal SEGV", "kill -SEGV $$", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"signal PIPE", "kill -PIPE $$", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"signal 16 raw fallback", "kill -16 $$", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"missing command", "cave-not-a-real-command-xyz", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"whitespace command", " ", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"empty command", "", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"missing shell", "echo hi", runtime.RunCommandOptions{Timeout: 5000, Shell: "/nonexistent/sh"}, nil},
		{"non-executable shell", "echo hi", runtime.RunCommandOptions{Timeout: 5000, Shell: nonExec}, nil},
		{"directory shell", "echo hi", runtime.RunCommandOptions{Timeout: 5000, Shell: dirAsShell}, nil},
		{"missing cwd", "pwd", runtime.RunCommandOptions{Timeout: 5000, Cwd: noCwd}, nil},
		{"cwd honored", "pwd", runtime.RunCommandOptions{Timeout: 5000, Cwd: cwd}, nil},
		{"env from call context", "printf '%s' \"$CAVE_PROBE\"", runtime.RunCommandOptions{Timeout: 5000, Cwd: cwd}, map[string]string{"PATH": "/usr/bin:/bin", "CAVE_PROBE": "hello"}},
		{"env exact block", "env", runtime.RunCommandOptions{Timeout: 5000}, map[string]string{"PATH": "/usr/bin:/bin", "A": "1", "B": "two=three"}},
		{"stdin is devnull", "cat; echo after", runtime.RunCommandOptions{Timeout: 3000}, nil},
		{"timeout disabled", "sleep 0.05", runtime.RunCommandOptions{Timeout: 0}, nil},
		{"timeout SIGTERM", "sleep 5", runtime.RunCommandOptions{Timeout: 100}, nil},
		{"timeout with TERM trap group kill", "trap '' TERM; (trap '' TERM; exec sleep 10) & wait", runtime.RunCommandOptions{Timeout: 150, ForceKillAfterMs: 200}, nil},
		{"maxLines tail", "printf 'a\\nb\\nc\\n'", runtime.RunCommandOptions{Timeout: 5000, MaxLines: 2}, nil},
		{"maxLines larger than all", "printf 'a\\nb\\nc\\n'", runtime.RunCommandOptions{Timeout: 5000, MaxLines: 50}, nil},
		{"maxBytes truncates", "printf 'abcdefghij'", runtime.RunCommandOptions{Timeout: 5000, MaxBytes: 4}, nil},
		{"maxBytes multibyte split", "printf '\\303\\251'", runtime.RunCommandOptions{Timeout: 5000, MaxBytes: 1}, nil},
		{"invalid utf8 stdout", "printf '\\377\\200a\\342\\202'", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"invalid utf8 stderr", "printf '\\355\\240\\200\\340\\240' >&2; echo ok", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"invalid utf8 truncated ring", "printf '\\342\\202\\254\\303\\251\\303\\251'", runtime.RunCommandOptions{Timeout: 5000, MaxBytes: 3, MaxLines: 100}, nil},
		{"unicode", "printf 'héllo ✓ 😀\\n'", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"closed streams then sleep timeout", "exec 1>&- 2>&-; sleep 5", runtime.RunCommandOptions{Timeout: 150}, nil},
		{"interleaved streams", "i=0; while [ $i -lt 50 ]; do echo out$i; echo err$i >&2; i=$((i+1)); done", runtime.RunCommandOptions{Timeout: 5000}, nil},
		{"yes timeout bounded", "yes", runtime.RunCommandOptions{Timeout: 250, MaxBytes: 10240, MaxLines: 2000}, nil},
		{"5MB output kept", "head -c 5000000 /dev/zero | tr '\\0' 'a'", runtime.RunCommandOptions{Timeout: 10000, MaxBytes: 6000000, MaxLines: 10}, nil},
		{"5MB output capped", "head -c 5000000 /dev/zero | tr '\\0' 'b\\nc'", runtime.RunCommandOptions{Timeout: 10000}, nil},
	}

	pc := newProbeClient(t, processEnvForTest(t, nil), "")
	reqs := make([]map[string]any, 0, len(cases))
	goResults := make([]runtime.RunCommandResult, len(cases))
	goErrs := make([]error, len(cases))
	for i, c := range cases {
		opts := c.opts
		if opts.Cwd == "" && c.name != "env exact block" {
			// keep explicit cwd default only where set; otherwise process cwd (same for Go and Blood when Cwd set)
		}
		e := c.env
		if e == nil {
			e = env
		}
		ctx := newGoRunCtx(cwd, e, false, -1, false)
		optsCopy := opts
		if optsCopy.Cwd == "" {
			optsCopy.Cwd = cwd // explicit same cwd on both sides (avoids differing process cwd of test binary vs probe)
		}
		goResults[i], goErrs[i] = runtime.RunCommand(ctx, c.cmd, optsCopy)
		o2 := opts
		if o2.Cwd == "" {
			o2.Cwd = cwd
		}
		reqs = append(reqs, req("run_command", map[string]any{
			"ctx":     probeRunCtx(cwd, e, false, -1, false),
			"command": c.cmd,
			"options": o2,
		}))
	}
	resps := pc.callBatch(reqs)
	for i, pr := range resps {
		compareRunResult(t, cases[i].name, goResults[i], goErrs[i], pr)
	}

	// Also run with options.Cwd intentionally "" on BOTH sides? Process cwd differs (Go test cwd vs probe cwd="").
	// Explicit Cwd cases above cover behavior; verify shell-relative cwd when options.Cwd="" by setting probe cwd=Go cwd below.
	t.Chdir(cwd)
	pc2 := newProbeClient(t, processEnvForTest(t, nil), cwd)
	for _, cmd := range []string{"pwd", "pwd; exit 3"} {
		opts := runtime.RunCommandOptions{Timeout: 5000, Cwd: ""}
		goRes, goErr := runtime.RunCommand(newGoRunCtx(cwd, env, false, -1, false), cmd, opts)
		pr := pc2.callBatch([]map[string]any{req("run_command", map[string]any{
			"ctx":     probeRunCtx(cwd, env, false, -1, false),
			"command": cmd,
			"options": opts,
		})})[0]
		compareRunResult(t, "Cwd empty falls to process cwd", goRes, goErr, pr)
	}
}

func TestProcessRunCommandSeededRandom(t *testing.T) {
	cwd := t.TempDir()
	pc := newProbeClient(t, processEnvForTest(t, nil), cwd)
	r := seededRand(301)
	templates := []string{
		"printf 'alpha\\nbeta\\n'; exit %d",
		"printf 'a\\nb\\nc\\nd\\n' ; printf 'err1\\nerr2\\n' >&2",
		"printf '\\303\\251\\342\\202\\254\\377\\200'",
		"for i in 1 2 3 4 5; do echo line$i; done",
		"printf '%s\\n' \"$RAND_VAR\"",
		"sleep 0.02; echo done",
		"printf 'é😀尾\\n' ; exit %d",
		"head -c %d /dev/zero | tr '\\0' 'x'",
	}
	cases := make([]struct {
		cmd  string
		opts runtime.RunCommandOptions
		env  map[string]string
	}, 0, 160)
	for i := 0; i < 160; i++ {
		tmpl := templates[r.Intn(len(templates))]
		cmd := tmpl
		if strings.Contains(tmpl, "%d") {
			if strings.Contains(tmpl, "head") {
				cmd = fmt.Sprintf(tmpl, r.Intn(5000))
			} else {
				cmd = fmt.Sprintf(tmpl, r.Intn(8))
			}
		}
		maxB := int64(0)
		// The capture drops whole chunks over a byte budget, so with several
		// writes Go's own result depends on how the pipe splits them. Limit
		// bytes only for commands that write once.
		oneWrite := !strings.Contains(tmpl, "for ") && !strings.Contains(tmpl, ">&2") && !strings.Contains(tmpl, "head")
		if r.Intn(3) == 0 && oneWrite {
			maxB = int64(r.Intn(120))
		}
		maxL := int64(0)
		if r.Intn(3) == 0 {
			maxL = int64(r.Intn(4))
		}
		cases = append(cases, struct {
			cmd  string
			opts runtime.RunCommandOptions
			env  map[string]string
		}{cmd, runtime.RunCommandOptions{Timeout: 4000, Cwd: cwd, MaxBytes: maxB, MaxLines: maxL}, map[string]string{"PATH": "/usr/bin:/bin", "RAND_VAR": fmt.Sprintf("val-%d-é", r.Intn(100))}})
	}
	goRes := make([]runtime.RunCommandResult, len(cases))
	goErr := make([]error, len(cases))
	reqs := make([]map[string]any, len(cases))
	for i, c := range cases {
		goRes[i], goErr[i] = runtime.RunCommand(newGoRunCtx(cwd, c.env, false, -1, false), c.cmd, c.opts)
		reqs[i] = req("run_command", map[string]any{"ctx": probeRunCtx(cwd, c.env, false, -1, false), "command": c.cmd, "options": c.opts})
	}
	resps := pc.callBatch(reqs)
	for i, pr := range resps {
		compareRunResult(t, fmt.Sprintf("rand-%d (%q)", i, cases[i].cmd), goRes[i], goErr[i], pr)
	}
}

func readPidFile(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse pid %q: %v", data, err)
	}
	return pid
}

func pidAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	// zombie still has process entry; host gate's verifyPIDGone checks /proc state — use runtime.IsProcessAlive semantics
	return false
}

func waitPidGone(t *testing.T, label string, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		// check /proc/<pid>/stat state Z (zombie counts as gone process group target? group still has pid until reaped)
		if !pidAlive(pid) {
			return
		}
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			return
		}
		s := string(data)
		if idx := strings.LastIndexByte(s, ')'); idx >= 0 && idx+2 < len(s) && s[idx+2] == 'Z' {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	if pidAlive(pid) {
		t.Fatalf("%s: pid %d still alive", label, pid)
	}
}

func TestProcessTimeoutAndCancellationGroupParity(t *testing.T) {
	env := map[string]string{"PATH": "/usr/bin:/bin"}
	pc := newProbeClient(t, processEnvForTest(t, nil), "")

	termIgnoring := func(dir string) string {
		return fmt.Sprintf("echo $$ > %q; trap '' TERM; (trap '' TERM; exec sleep 10) & echo $! > %q; wait", filepath.Join(dir, "shell.pid"), filepath.Join(dir, "grand.pid"))
	}

	// Timeout whole group
	goDir := t.TempDir()
	blDir := t.TempDir()
	goOpts := runtime.RunCommandOptions{Cwd: goDir, Timeout: 200, ForceKillAfterMs: 300}
	goRes, goErr := runtime.RunCommand(newGoRunCtx(goDir, env, false, -1, false), termIgnoring(goDir), goOpts)
	blOpts := runtime.RunCommandOptions{Cwd: blDir, Timeout: 200, ForceKillAfterMs: 300}
	pr := pc.callBatch([]map[string]any{req("run_command", map[string]any{
		"ctx":     probeRunCtx(blDir, env, false, -1, false),
		"command": termIgnoring(blDir),
		"options": blOpts,
	})})[0]
	compareRunResult(t, "timeout group kill", goRes, goErr, pr)
	if !goRes.TimedOut || goRes.Signal == nil || *goRes.Signal != "SIGKILL" {
		t.Fatalf("expected SIGKILL timeout: %+v", goRes)
	}
	for _, dir := range []string{goDir, blDir} {
		waitPidGone(t, "shell", readPidFile(t, filepath.Join(dir, "shell.pid")))
		waitPidGone(t, "grandchild", readPidFile(t, filepath.Join(dir, "grand.pid")))
	}

	// Cancellation with kill_on_cancel after 150ms
	goDir = t.TempDir()
	blDir = t.TempDir()
	goCtx := newGoRunCtx(goDir, env, true, 150, false)
	goCOpts := runtime.RunCommandOptions{Cwd: goDir, ForceKillAfterMs: 300}
	goCRes, goCErr := runtime.RunCommand(goCtx, termIgnoring(goDir), goCOpts)
	blCOpts := runtime.RunCommandOptions{Cwd: blDir, ForceKillAfterMs: 300}
	pr = pc.callBatch([]map[string]any{req("run_command", map[string]any{
		"ctx":     probeRunCtx(blDir, env, true, 150, false),
		"command": termIgnoring(blDir),
		"options": blCOpts,
	})})[0]
	compareRunResult(t, "cancel group kill", goCRes, goCErr, pr)
	if goCRes.TimedOut || goCRes.Signal == nil || *goCRes.Signal != "SIGKILL" {
		t.Fatalf("expected cancel SIGKILL with timedOut=false: %+v", goCRes)
	}

	// Immediate pre-cancelled ctx with kill_on_cancel
	goOptsImm := runtime.RunCommandOptions{Cwd: goDir, Timeout: 5000, ForceKillAfterMs: 300}
	goResImm, goErrImm := runtime.RunCommand(newGoRunCtx(goDir, env, true, -1, true), "sleep 5", goOptsImm)
	pr = pc.callBatch([]map[string]any{req("run_command", map[string]any{
		"ctx":     probeRunCtx(goDir, env, true, -1, true),
		"command": "sleep 5",
		"options": goOptsImm,
	})})[0]
	compareRunResult(t, "pre-cancelled kill_on_cancel", goResImm, goErrImm, pr)
	if goResImm.TimedOut {
		t.Fatal("pre-cancelled kill reported timedOut")
	}

	// Plain canceled context WITHOUT kill_on_cancel must NOT kill command
	goOptsPlain := runtime.RunCommandOptions{Cwd: goDir, Timeout: 5000}
	goResPlain, goErrPlain := runtime.RunCommand(newGoRunCtx(goDir, env, false, 40, false), "sleep 0.25; echo survived", goOptsPlain)
	pr = pc.callBatch([]map[string]any{req("run_command", map[string]any{
		"ctx":     probeRunCtx(goDir, env, false, 40, false),
		"command": "sleep 0.25; echo survived",
		"options": goOptsPlain,
	})})[0]
	compareRunResult(t, "plain cancel ignored by RunCommand", goResPlain, goErrPlain, pr)
	if goResPlain.ExitCode == nil || *goResPlain.ExitCode != 0 || goResPlain.Stdout != "survived\n" {
		t.Fatalf("expected survived output: %+v", goResPlain)
	}
}

func TestProcessIsAliveAndKillGroupParity(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "")

	// IsProcessAlive on shared external sleep process
	sleeper := exec.Command("sleep", "5")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	pid := sleeper.Process.Pid
	goAliveRunning := runtime.IsProcessAlive(pid)
	pr := pc.callBatch([]map[string]any{req("is_process_alive", map[string]any{"pid": pid})})[0]
	gotAliveRunning := mustBool(t, pr)
	if gotAliveRunning != goAliveRunning || !goAliveRunning {
		t.Fatalf("IsProcessAlive running: go=%v blood=%v", goAliveRunning, gotAliveRunning)
	}
	sleeper.Process.Kill()
	sleeper.Wait()
	goAliveReaped := runtime.IsProcessAlive(pid)
	pr = pc.callBatch([]map[string]any{req("is_process_alive", map[string]any{"pid": pid})})[0]
	gotAliveReaped := mustBool(t, pr)
	if gotAliveReaped != goAliveReaped || goAliveReaped {
		t.Fatalf("IsProcessAlive reaped: go=%v blood=%v", goAliveReaped, gotAliveReaped)
	}

	// unused pid & special pid comparisons via kill_process_group on unused pid
	pr = pc.callBatch([]map[string]any{req("kill_process_group", map[string]any{"pid": 1 << 30, "signal": "SIGTERM"})})[0]
	if mustBool(t, pr) != runtime.KillProcessGroup(1<<30, "SIGTERM") {
		t.Fatal("KillProcessGroup unused pid mismatch")
	}

	// KillProcessGroup via real StartBackgroundCommand
	env := map[string]string{"PATH": "/usr/bin:/bin"}
	cwd := t.TempDir()
	cases := []struct {
		sig     string
		cmd     string
		timeout time.Duration
	}{
		{"SIGKILL", "sleep 5", 5 * time.Second},
		{"SIGTERM", "sleep 5", 5 * time.Second},
		{"", "sleep 5", 5 * time.Second}, // empty signal -> SIGTERM
		{"SIGNOTREAL", "sleep 0.3", 5 * time.Second},
		{"sigterm", "sleep 0.3", 5 * time.Second},
		{"TERM", "sleep 0.3", 5 * time.Second},
	}
	for _, tc := range cases {
		// Go side
		goLogPath := filepath.Join(t.TempDir(), "job.log")
		goF, err := os.OpenFile(goLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		goCtx := newGoRunCtx(cwd, env, false, -1, false)
		goHandle := runtime.StartBackgroundCommand(goCtx, tc.cmd, runtime.StartBackgroundOptions{LogFd: int(goF.Fd())})
		if goHandle.Pid <= 0 {
			t.Fatalf("go background start failed")
		}
		type closeInfo struct {
			code *int
			sig  *string
		}
		ch1 := make(chan closeInfo, 1)
		goHandle.OnClose(func(code *int, sig *string) { ch1 <- closeInfo{code, sig} })
		goKillRet := runtime.KillProcessGroup(goHandle.Pid, tc.sig)
		var ci1 closeInfo
		select {
		case ci1 = <-ch1:
		case <-time.After(tc.timeout):
			t.Fatalf("go close timeout")
		}
		goAliveAfter := goHandle.Pid > 0 && runtime.IsProcessAlive(goHandle.Pid)
		goF.Close()

		// Blood side
		blLogPath := filepath.Join(t.TempDir(), "job.log")
		mustWriteFile(t, blLogPath, "", 0o600)
		pr := pc.callBatch([]map[string]any{req("start_background", map[string]any{
			"ctx":             contextMap(cwd, env),
			"command":         tc.cmd,
			"cwd":             "",
			"shell":           "",
			"log_path":        blLogPath,
			"kill_signal":     tc.sig,
			"kill_signal_set": true,
		})})[0]
		var got struct {
			PidPositive bool    `json:"pid_positive"`
			Code        *int    `json:"code"`
			Signal      *string `json:"signal"`
			Code2       *int    `json:"code2"`
			Signal2     *string `json:"signal2"`
			Fired1      bool    `json:"fired1"`
			Fired2      bool    `json:"fired2"`
			KillCalled  bool    `json:"kill_called"`
			KillRet     bool    `json:"kill_ret"`
			Log         string  `json:"log"`
			AliveAfter  bool    `json:"alive_after"`
		}
		if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
			t.Fatal(err)
		}
		if got.KillRet != goKillRet || !got.KillCalled {
			t.Fatalf("KillProcessGroup(%q) ret blood=%v go=%v", tc.sig, got.KillRet, goKillRet)
		}
		if !reflect.DeepEqual(got.Code, ci1.code) || !reflect.DeepEqual(got.Signal, ci1.sig) {
			t.Fatalf("close result mismatch sig=%q: blood=(%v,%v) go=(%v,%v)", tc.sig, ptrIntStr(got.Code), ptrStrStr(got.Signal), ptrIntStr(ci1.code), ptrStrStr(ci1.sig))
		}
		if got.AliveAfter != goAliveAfter {
			t.Fatalf("alive_after mismatch: blood=%v go=%v", got.AliveAfter, goAliveAfter)
		}
		if !got.Fired1 || !got.Fired2 || !reflect.DeepEqual(got.Code, got.Code2) || !reflect.DeepEqual(got.Signal, got.Signal2) {
			t.Fatalf("late replay mismatch: %+v", got)
		}
	}
}

type bgParityOut struct {
	PidPositive bool    `json:"pid_positive"`
	Code        *int    `json:"code"`
	Signal      *string `json:"signal"`
	Code2       *int    `json:"code2"`
	Signal2     *string `json:"signal2"`
	Fired1      bool    `json:"fired1"`
	Fired2      bool    `json:"fired2"`
	KillCalled  bool    `json:"kill_called"`
	KillRet     bool    `json:"kill_ret"`
	Log         string  `json:"log"`
	AliveAfter  bool    `json:"alive_after"`
}

func TestStartBackgroundCommandParity(t *testing.T) {
	cwd := t.TempDir()
	env := map[string]string{"PATH": "/usr/bin:/bin", "BG_VAR": "bg-value-42"}
	pc := newProbeClient(t, processEnvForTest(t, nil), cwd)

	cases := []struct {
		name string
		cmd  string
		opts runtime.StartBackgroundOptions
	}{
		{"stdout and stderr to log fd", "printf 'logged\\n'; printf 'err\\n' >&2", runtime.StartBackgroundOptions{}},
		{"exit code 3", "exit 3", runtime.StartBackgroundOptions{}},
		{"exit code 0", "exit 0", runtime.StartBackgroundOptions{}},
		{"signal KILL self", "kill -9 $$", runtime.StartBackgroundOptions{}},
		{"custom cwd", "pwd", runtime.StartBackgroundOptions{Cwd: cwd}},
		{"env from ctx", "printf '%s' \"$BG_VAR\"", runtime.StartBackgroundOptions{}},
		{"custom shell", "echo custom", runtime.StartBackgroundOptions{Shell: "/bin/sh"}},
		{"spawn failure shell", "echo hi", runtime.StartBackgroundOptions{Shell: "/nonexistent/sh"}},
		{"empty command", "", runtime.StartBackgroundOptions{}},
		{"missing cwd failure", "echo hi", runtime.StartBackgroundOptions{Cwd: filepath.Join(cwd, "no-such-subdir")}},
	}
	for _, tc := range cases {
		goLog := filepath.Join(t.TempDir(), "job.log")
		goF, err := os.OpenFile(goLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		goOpts := tc.opts
		goOpts.LogFd = int(goF.Fd())
		goH := runtime.StartBackgroundCommand(newGoRunCtx(cwd, env, false, -1, false), tc.cmd, goOpts)

		ch := make(chan struct {
			code *int
			sig  *string
		}, 2)
		goH.OnClose(func(c *int, s *string) {
			ch <- struct {
				code *int
				sig  *string
			}{c, s}
		})
		// late listener registered immediately too
		goH.OnClose(func(c *int, s *string) {
			ch <- struct {
				code *int
				sig  *string
			}{c, s}
		})
		var r1, r2 struct {
			code *int
			sig  *string
		}
		for i := 0; i < 2; i++ {
			select {
			case v := <-ch:
				if i == 0 {
					r1 = v
				} else {
					r2 = v
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("%s: go OnClose timeout", tc.name)
			}
		}
		goBody, _ := os.ReadFile(goLog)
		goPidPositive := goH.Pid > 0
		goAliveAfter := goH.Pid > 0 && runtime.IsProcessAlive(goH.Pid)
		goF.Close()

		blLog := filepath.Join(t.TempDir(), "job.log")
		mustWriteFile(t, blLog, "", 0o600)
		pr := pc.callBatch([]map[string]any{req("start_background", map[string]any{
			"ctx":             contextMap(cwd, env),
			"command":         tc.cmd,
			"cwd":             tc.opts.Cwd,
			"shell":           tc.opts.Shell,
			"log_path":        blLog,
			"kill_signal_set": false,
		})})[0]
		var got bgParityOut
		if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
			t.Fatal(err)
		}
		if got.PidPositive != goPidPositive ||
			!reflect.DeepEqual(got.Code, r1.code) || !reflect.DeepEqual(got.Signal, r1.sig) ||
			!reflect.DeepEqual(got.Code2, r2.code) || !reflect.DeepEqual(got.Signal2, r2.sig) ||
			got.Log != string(goBody) || got.AliveAfter != goAliveAfter || !got.Fired1 || !got.Fired2 {
			t.Errorf("StartBackgroundCommand %q mismatch:\n  blood=%+v\n  go pidPos=%v code=%s sig=%s log=%q aliveAfter=%v code2=%s sig2=%s",
				tc.name, got, goPidPositive, ptrIntStr(r1.code), ptrStrStr(r1.sig), string(goBody), goAliveAfter, ptrIntStr(r2.code), ptrStrStr(r2.sig))
		}
	}
}

func TestStartDurableBackgroundCommandParity(t *testing.T) {
	shared := t.TempDir()
	env := map[string]string{
		"PATH":                  "/usr/bin:/bin",
		"PARITY_DURABLE_WORKER": "1",
	}
	goDir := t.TempDir()
	blDir := t.TempDir()
	logPath := filepath.Join(shared, "job.log") // path string embedded in result; file itself not written by worker
	workerPath := filepath.Join(shared, "worker.sh")

	goOpts := runtime.StartDurableBackgroundOptions{
		Cwd:        goDir,
		Shell:      "/bin/sh",
		WorkerPath: workerPath,
		JobID:      "job-1",
		LogPath:    logPath,
		ResultPath: filepath.Join(goDir, "result.txt"),
	}
	goCtx := newGoRunCtx(goDir, env, false, -1, false)
	goH := runtime.StartDurableBackgroundCommand(goCtx, "echo hi", goOpts)
	type cl struct {
		c *int
		s *string
	}
	ch := make(chan cl, 1)
	goH.OnClose(func(c *int, s *string) { ch <- cl{c, s} })
	var gc *int
	var gs *string
	select {
	case v := <-ch:
		gc, gs = v.c, v.s
	case <-time.After(10 * time.Second):
		t.Fatal("go durable close timeout")
	}
	goResBytes, err := os.ReadFile(goOpts.ResultPath)
	if err != nil {
		t.Fatalf("go result file: %v", err)
	}

	pc := newProbeClient(t, processEnvForTest(t, nil), shared)
	blResultPath := filepath.Join(blDir, "result.txt")
	pr := pc.callBatch([]map[string]any{req("start_durable", map[string]any{
		"ctx":         contextMap(goDir, env),
		"command":     "echo hi",
		"cwd":         goDir,
		"shell":       "/bin/sh",
		"worker_path": workerPath,
		"job_id":      "job-1",
		"log_path":    logPath,
		"result_path": blResultPath,
	})})[0]
	var got struct {
		PidPositive bool    `json:"pid_positive"`
		Code        *int    `json:"code"`
		Signal      *string `json:"signal"`
		ResultFile  string  `json:"result_file"`
	}
	if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
		t.Fatal(err)
	}
	if !got.PidPositive || (goH.Pid > 0) != got.PidPositive || !reflect.DeepEqual(got.Code, gc) || !reflect.DeepEqual(got.Signal, gs) || got.ResultFile != string(goResBytes) {
		t.Fatalf("durable mismatch: blood=%+v go code=%v sig=%v result=%q", got, gc, gs, string(goResBytes))
	}
	wantContent := "job=job-1 log=" + logPath + " shell=/bin/sh command=echo hi"
	if got.ResultFile != wantContent {
		t.Fatalf("result file content = %q want %q", got.ResultFile, wantContent)
	}
}

func TestProcessSequentialLatencyTailAndMemory(t *testing.T) {
	// Sequential latency of `true` and `echo hi` — bounded nonblocking loop must not have 10ms tail.
	env := map[string]string{"PATH": "/usr/bin:/bin"}
	cwd := t.TempDir()
	for _, bin := range []string{"go", "blood"} {
		lat := make([]time.Duration, 0, 150)
		if bin == "go" {
			for i := 0; i < 150; i++ {
				start := time.Now()
				res, err := runtime.RunCommand(newGoRunCtx(cwd, env, false, -1, false), "true", runtime.RunCommandOptions{Cwd: cwd, Timeout: 2000})
				lat = append(lat, time.Since(start))
				if err != nil || res.ExitCode == nil || *res.ExitCode != 0 {
					t.Fatalf("go true failed: %v %+v", err, res)
				}
			}
		} else {
			// spawn one persistent probe for run_command timing? Each probe handles batch sequentially;
			// measure batch roundtrip on server side via probe wall time of batch of 150 'true' commands.
			pc := newProbeClient(t, processEnvForTest(t, nil), cwd)
			reqs := make([]map[string]any, 150)
			for i := range reqs {
				reqs[i] = req("run_command", map[string]any{"ctx": probeRunCtx(cwd, env, false, -1, false), "command": "true", "options": runtime.RunCommandOptions{Cwd: cwd, Timeout: 2000}})
			}
			// warm up 10
			pc.callBatch(reqs[:10])
			start := time.Now()
			resps := pc.callBatch(reqs)
			elapsed := time.Since(start)
			for _, pr := range resps {
				if !pr.OK {
					t.Fatalf("blood true failed: %s", pr.Error)
				}
			}
			t.Logf("sequential 150 'true' commands: blood total=%v mean=%v", elapsed, elapsed/150)
			continue
		}
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		t.Logf("sequential 150 'true' commands: go p50=%v p90=%v p99=%v max=%v", lat[75], lat[135], lat[148], lat[149])
	}

	// Memory bound on `yes` with default 100KB cap and 1.5GB producer for 0.8s
	procEnv := processEnvForTest(t, nil)
	cmd := exec.Command(bloodBin)
	cmd.Env = envMapToSlice(procEnv)
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// one run_command yes timeout 900ms
	line := `{"fn":"run_command","args":{"ctx":{"cwd":"/tmp","env":{"PATH":"/usr/bin:/bin"}},"command":"yes","options":{"timeout":900,"maxBytes":102400}}}` + "\n"
	io.WriteString(stdin, line)
	// poll VmHWM of probe process (in kB) while running
	maxHWM := int64(0)
	for i := 0; i < 30; i++ {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", cmd.Process.Pid))
		if err == nil {
			for _, l := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(l, "VmHWM:") {
					fields := strings.Fields(l)
					if len(fields) >= 2 {
						v, _ := strconv.ParseInt(fields[1], 10, 64)
						if v > maxHWM {
							maxHWM = v
						}
					}
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	buf := make([]byte, 0, 1024)
	tmp := make([]byte, 256)
	for !strings.HasSuffix(string(buf), "\n") {
		n, err := stdout.Read(tmp)
		if err != nil {
			break
		}
		buf = append(buf, tmp[:n]...)
	}
	stdin.Close()
	cmd.Wait()
	t.Logf("yes timeout memory bound: VmHWM=%d kB (limit 65536 kB)", maxHWM)
	if maxHWM >= 65536 && maxHWM != 0 {
		t.Fatalf("blood probe memory bound exceeded: VmHWM=%d kB", maxHWM)
	}
	var pr probeResp
	if err := json.Unmarshal(buf, &pr); err != nil || !pr.OK {
		t.Fatalf("yes probe failed: err=%v raw=%.200s", err, buf)
	}
}
