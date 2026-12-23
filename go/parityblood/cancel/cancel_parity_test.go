//go:build parityblood

package cancelparity

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
)

type cancelSpec struct {
	Cwd          string
	Command      string
	Options      rt.RunCommandOptions
	Env          map[string]string
	Cancel       bool
	CancelBefore bool
	KillOnCancel bool
	DelayMs      int64
	ReadyFile    string
}

type runOut struct {
	Result    rt.RunCommandResult `json:"result"`
	ElapsedMs int64               `json:"elapsed_ms"`
	Error     string              `json:"error"`
	Cancel    bool                `json:"cancel"`
}

type runCancelResp struct {
	Run                runOut `json:"run"`
	StateCountAfter    int    `json:"state_count_after"`
	StateCountHitsZero bool   `json:"state_count_hits_zero"`
}

type parallelResp struct {
	Items              []runOut `json:"items"`
	ElapsedMs          int64    `json:"elapsed_ms"`
	StateCountAfter    int      `json:"state_count_after"`
	StateCountHitsZero bool     `json:"state_count_hits_zero"`
}

func cloneEnv(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func waitForFile(path string, timeout time.Duration) {
	if path == "" {
		return
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func goRunSpec(sp cancelSpec) (rt.RunCommandResult, error, int64) {
	call := &rt.CallContext{SessionID: "parity", Cwd: sp.Cwd, Env: cloneEnv(sp.Env), ClientID: "parity"}
	base := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
	if sp.KillOnCancel {
		base = rt.WithKillOnCancel(base)
	}
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	if sp.CancelBefore {
		cancel()
	} else if sp.Cancel {
		go func() {
			waitForFile(sp.ReadyFile, 10*time.Second)
			if sp.DelayMs > 0 {
				time.Sleep(time.Duration(sp.DelayMs) * time.Millisecond)
			}
			cancel()
		}()
	}
	start := time.Now()
	res, err := rt.RunCommand(ctx, sp.Command, sp.Options)
	elapsed := time.Since(start).Milliseconds()
	return res, err, elapsed
}

func probeRunSpec(t *testing.T, pc *probeClient, sp cancelSpec) (rt.RunCommandResult, string, int64) {
	t.Helper()
	ctxMap := map[string]any{
		"cwd":      sp.Cwd,
		"env":      sp.Env,
		"has_call": true,
	}
	args := map[string]any{
		"ctx":            ctxMap,
		"command":        sp.Command,
		"options":        sp.Options,
		"cancel":         sp.Cancel,
		"cancel_before":  sp.CancelBefore,
		"kill_on_cancel": sp.KillOnCancel,
		"delay_ms":       sp.DelayMs,
		"ready_file":     sp.ReadyFile,
	}
	pr := pc.call(req("run_cancel", args))
	var out runCancelResp
	if err := json.Unmarshal(mustResultJSON(t, pr), &out); err != nil {
		t.Fatalf("unmarshal run_cancel: %v", err)
	}
	if out.StateCountAfter != 0 || !out.StateCountHitsZero {
		t.Fatalf("cancel state not freed: count=%d zero=%v", out.StateCountAfter, out.StateCountHitsZero)
	}
	return out.Run.Result, out.Run.Error, out.Run.ElapsedMs
}

func compareRunOut(t *testing.T, label string, goRes rt.RunCommandResult, goErr error, bloodRes rt.RunCommandResult, bloodErr string) {
	t.Helper()
	if goErr != nil {
		if bloodErr != goErr.Error() {
			t.Fatalf("%s: error mismatch: go=%q blood=%q", label, goErr.Error(), bloodErr)
		}
		return
	}
	if bloodErr != "" {
		t.Fatalf("%s: blood error %q, go succeeded %+v", label, bloodErr, goRes)
	}
	if !reflect.DeepEqual(goRes, bloodRes) {
		t.Fatalf("%s: result mismatch:\n  go:    %+v\n  blood: %+v", label, goRes, bloodRes)
	}
}

func mustSignal(t *testing.T, label string, res rt.RunCommandResult, signal string, stdout string) {
	t.Helper()
	if res.TimedOut || res.ExitCode != nil || res.Stdout != stdout || res.Stderr != "" || res.Signal == nil || *res.Signal != signal {
		t.Fatalf("%s: unexpected result %+v (want signal=%s stdout=%q timedOut=false exit=nil)", label, res, signal, stdout)
	}
	if res.StdoutTruncated || res.StderrTruncated {
		t.Fatalf("%s: unexpected truncation %+v", label, res)
	}
}

func TestCancelContextFlow(t *testing.T) {
	pc := newProbeClient(t)
	for i := 0; i < 3; i++ {
		key := fmt.Sprintf("mcp-request-%d", i)
		pr := pc.call(req("cancel_flow", map[string]any{"timeout_ms": 30, "custom_key": key}))
		var got struct {
			Before                bool  `json:"before"`
			TimedOutWait          bool  `json:"timed_out_wait"`
			TimeoutElapsedMs      int64 `json:"timeout_elapsed_ms"`
			Woke                  bool  `json:"woke"`
			WaitElapsedMs         int64 `json:"wait_elapsed_ms"`
			During                bool  `json:"during"`
			Closed                bool  `json:"closed"`
			LateCancel            bool  `json:"late_cancel"`
			AfterReleaseCancelled bool  `json:"after_release_cancelled"`
			CloseAgain            bool  `json:"close_again"`
			StateAfter            int   `json:"state_after"`
			Registered            bool  `json:"registered"`
			DuplicateRegister     bool  `json:"duplicate_register"`
			CustomBefore          bool  `json:"custom_before"`
			CustomCancel          bool  `json:"custom_cancel"`
			CustomAfter           bool  `json:"custom_after"`
			CustomRelease         bool  `json:"custom_release"`
			CustomReleaseAgain    bool  `json:"custom_release_again"`
			CustomAfterRelease    bool  `json:"custom_after_release"`
			StateAfterCustom      int   `json:"state_after_custom"`
		}
		if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
			t.Fatalf("unmarshal cancel_flow: %v", err)
		}
		if !got.Before || got.TimedOutWait || !got.Woke || !got.During || !got.Closed || got.LateCancel || !got.AfterReleaseCancelled || got.CloseAgain || got.StateAfter != 0 {
			t.Fatalf("cancel_flow core mismatch: %+v", got)
		}
		if !got.Registered || got.DuplicateRegister || got.CustomBefore || !got.CustomCancel || !got.CustomAfter || !got.CustomRelease || got.CustomReleaseAgain || got.CustomAfterRelease || got.StateAfterCustom != 0 {
			t.Fatalf("cancel_flow custom key mismatch: %+v", got)
		}
		if got.TimeoutElapsedMs < 15 || got.TimeoutElapsedMs > 500 {
			t.Fatalf("timeout elapsed %dms out of bounds", got.TimeoutElapsedMs)
		}
		if got.WaitElapsedMs < 15 || got.WaitElapsedMs > 500 {
			t.Fatalf("wake elapsed %dms out of bounds", got.WaitElapsedMs)
		}
	}

	// Go reference for the same before/during/timeout behavior.
	base := rt.RunWithContext(context.Background(), &rt.CallContext{Cwd: "/tmp"}, func(c context.Context) context.Context { return c })
	ctx, cancel := context.WithCancel(base)
	if ctx.Err() != nil {
		t.Fatal("fresh Go context already cancelled")
	}
	select {
	case <-ctx.Done():
		t.Fatal("fresh Go context done before cancel")
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	if ctx.Err() == nil {
		t.Fatal("Go context not cancelled")
	}
}

func TestCancelDeterministicCases(t *testing.T) {
	processEnv, _ := isolatedEnv(t)
	pc := newProbeClient(t)
	env := childEnv(processEnv)

	// Pre-cancelled call with kill_on_cancel kills before command work.
	dirG := t.TempDir()
	dirB := t.TempDir()
	spG := cancelSpec{Cwd: dirG, Command: "sleep 5", Options: rt.RunCommandOptions{Cwd: dirG, ForceKillAfterMs: 200}, Env: env, CancelBefore: true, KillOnCancel: true}
	spB := spG
	spB.Cwd = dirB
	spB.Options.Cwd = dirB
	goRes, goErr, _ := goRunSpec(spG)
	bloodRes, bloodErr, _ := probeRunSpec(t, pc, spB)
	compareRunOut(t, "pre-cancel kill_on_cancel", goRes, goErr, bloodRes, bloodErr)
	if goErr != nil {
		t.Fatalf("pre-cancel go error: %v", goErr)
	}
	mustSignal(t, "pre-cancel", bloodRes, "SIGTERM", "")

	// A plain cancelled context without kill_on_cancel must NOT stop the command.
	dirG = t.TempDir()
	dirB = t.TempDir()
	spG = cancelSpec{Cwd: dirG, Command: "sleep 0.12; printf survived", Options: rt.RunCommandOptions{Cwd: dirG, Timeout: 0, ForceKillAfterMs: 200}, Env: env, Cancel: true, KillOnCancel: false, DelayMs: 15}
	spB = spG
	spB.Cwd = dirB
	spB.Options.Cwd = dirB
	goRes, goErr, _ = goRunSpec(spG)
	bloodRes, bloodErr, _ = probeRunSpec(t, pc, spB)
	compareRunOut(t, "plain cancel ignored", goRes, goErr, bloodRes, bloodErr)
	if bloodRes.ExitCode == nil || *bloodRes.ExitCode != 0 || bloodRes.Stdout != "survived" || bloodRes.Signal != nil {
		t.Fatalf("plain cancel touched command: %+v", bloodRes)
	}

	// Ignored TERM with a grandchild: TERM then grace then KILL, whole group dies.
	dirG = t.TempDir()
	dirB = t.TempDir()
	makeCmd := func(dir string, ignore bool) (string, string, string, string) {
		shellPid := filepath.Join(dir, "shell.pid")
		grandPid := filepath.Join(dir, "grand.pid")
		ready := filepath.Join(dir, "ready")
		if ignore {
			cmd := fmt.Sprintf("echo $$ > %s; printf 'hard\\n'; trap '' TERM; (trap '' TERM; exec sleep 10) & echo $! > %s; : > %s; wait", shellQuote(shellPid), shellQuote(grandPid), shellQuote(ready))
			return cmd, shellPid, grandPid, ready
		}
		cmd := fmt.Sprintf("echo $$ > %s; printf 'tree\\n'; (exec sleep 5) & echo $! > %s; : > %s; wait", shellQuote(shellPid), shellQuote(grandPid), shellQuote(ready))
		return cmd, shellPid, grandPid, ready
	}
	cmdG, shellG, grandG, readyG := makeCmd(dirG, true)
	cmdB, shellB, grandB, readyB := makeCmd(dirB, true)
	spG = cancelSpec{Cwd: dirG, Command: cmdG, Options: rt.RunCommandOptions{Cwd: dirG, Timeout: 0, ForceKillAfterMs: 100}, Env: env, Cancel: true, KillOnCancel: true, DelayMs: 20, ReadyFile: readyG}
	spB = cancelSpec{Cwd: dirB, Command: cmdB, Options: rt.RunCommandOptions{Cwd: dirB, Timeout: 0, ForceKillAfterMs: 100}, Env: env, Cancel: true, KillOnCancel: true, DelayMs: 20, ReadyFile: readyB}
	goRes, goErr, _ = goRunSpec(spG)
	bloodRes, bloodErr, _ = probeRunSpec(t, pc, spB)
	compareRunOut(t, "ignore TERM grandchild", goRes, goErr, bloodRes, bloodErr)
	mustSignal(t, "ignore TERM grandchild", bloodRes, "SIGKILL", "hard\n")
	waitPidGone(t, "go shell", readPid(t, shellG))
	waitPidGone(t, "go grand", readPid(t, grandG))
	waitPidGone(t, "blood shell", readPid(t, shellB))
	waitPidGone(t, "blood grand", readPid(t, grandB))

	dirG = t.TempDir()
	dirB = t.TempDir()
	cmdG, shellG, grandG, readyG = makeCmd(dirG, false)
	cmdB, shellB, grandB, readyB = makeCmd(dirB, false)
	spG = cancelSpec{Cwd: dirG, Command: cmdG, Options: rt.RunCommandOptions{Cwd: dirG, Timeout: 0, ForceKillAfterMs: 100}, Env: env, Cancel: true, KillOnCancel: true, DelayMs: 20, ReadyFile: readyG}
	spB = cancelSpec{Cwd: dirB, Command: cmdB, Options: rt.RunCommandOptions{Cwd: dirB, Timeout: 0, ForceKillAfterMs: 100}, Env: env, Cancel: true, KillOnCancel: true, DelayMs: 20, ReadyFile: readyB}
	goRes, goErr, _ = goRunSpec(spG)
	bloodRes, bloodErr, _ = probeRunSpec(t, pc, spB)
	compareRunOut(t, "normal grandchild", goRes, goErr, bloodRes, bloodErr)
	mustSignal(t, "normal grandchild", bloodRes, "SIGTERM", "tree\n")
	waitPidGone(t, "go shell", readPid(t, shellG))
	waitPidGone(t, "go grand", readPid(t, grandG))
	waitPidGone(t, "blood shell", readPid(t, shellB))
	waitPidGone(t, "blood grand", readPid(t, grandB))
}

func readPid(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file %s: %v", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse pid %q: %v", data, err)
	}
	return pid
}

func waitPidGone(t *testing.T, label string, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil {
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
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("%s: pid %d still alive", label, pid)
}

func TestCancelSeededRandomCases(t *testing.T) {
	processEnv, _ := isolatedEnv(t)
	env := childEnv(processEnv)
	pc := newProbeClient(t)
	workspace := t.TempDir()
	rng := rand.New(rand.NewSource(0x5eedC0de))

	cats := make([]int, 200)
	for i := range cats {
		cats[i] = i % 4
	}
	rng.Shuffle(len(cats), func(i, j int) { cats[i], cats[j] = cats[j], cats[i] })

	for i, cat := range cats {
		delay := int64(6 + rng.Intn(25))
		grace := int64(70 + rng.Intn(70))
		dirG := filepath.Join(workspace, fmt.Sprintf("g%03d", i))
		dirB := filepath.Join(workspace, fmt.Sprintf("b%03d", i))
		for _, d := range []string{dirG, dirB} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
		}
		makeCase := func(dir string) (cancelSpec, string, string) {
			shellPid := filepath.Join(dir, "shell.pid")
			grandPid := filepath.Join(dir, "grand.pid")
			ready := filepath.Join(dir, "ready")
			var cmd string
			switch cat {
			case 0:
				cmd = fmt.Sprintf("echo $$ > %s; : > %s; exec sleep 5", shellQuote(shellPid), shellQuote(ready))
			case 1:
				cmd = fmt.Sprintf("echo $$ > %s; printf 'ready\\n'; : > %s; exec sleep 5", shellQuote(shellPid), shellQuote(ready))
			case 2:
				cmd = fmt.Sprintf("echo $$ > %s; printf 'hard\\n'; trap '' TERM; (trap '' TERM; exec sleep 10) & echo $! > %s; : > %s; wait", shellQuote(shellPid), shellQuote(grandPid), shellQuote(ready))
			case 3:
				cmd = fmt.Sprintf("echo $$ > %s; printf 'tree\\n'; (exec sleep 5) & echo $! > %s; : > %s; wait", shellQuote(shellPid), shellQuote(grandPid), shellQuote(ready))
			}
			sp := cancelSpec{
				Cwd:          dir,
				Command:      cmd,
				Options:      rt.RunCommandOptions{Cwd: dir, Timeout: 0, ForceKillAfterMs: grace},
				Env:          env,
				Cancel:       true,
				KillOnCancel: true,
				DelayMs:      delay,
				ReadyFile:    ready,
			}
			return sp, shellPid, grandPid
		}
		spG, shellG, grandG := makeCase(dirG)
		spB, shellB, grandB := makeCase(dirB)
		goRes, goErr, goElapsed := goRunSpec(spG)
		bloodRes, bloodErr, bloodElapsed := probeRunSpec(t, pc, spB)
		label := fmt.Sprintf("random[%d] cat=%d delay=%d grace=%d", i, cat, delay, grace)
		compareRunOut(t, label, goRes, goErr, bloodRes, bloodErr)
		if goErr != nil {
			t.Fatalf("%s: go error %v", label, goErr)
		}
		wantStdout := []string{"", "ready\n", "hard\n", "tree\n"}[cat]
		wantSignal := "SIGTERM"
		if cat == 2 {
			wantSignal = "SIGKILL"
		}
		mustSignal(t, label, bloodRes, wantSignal, wantStdout)

		minElapsed := delay - 5
		if cat == 2 {
			minElapsed = delay + grace - 20
		}
		maxElapsed := delay + grace + 800
		if goElapsed < minElapsed || goElapsed > maxElapsed {
			t.Fatalf("%s: Go elapsed %dms out of [%d,%d]", label, goElapsed, minElapsed, maxElapsed)
		}
		if bloodElapsed < minElapsed || bloodElapsed > maxElapsed {
			t.Fatalf("%s: Blood elapsed %dms out of [%d,%d]", label, bloodElapsed, minElapsed, maxElapsed)
		}
		diff := goElapsed - bloodElapsed
		if diff < 0 {
			diff = -diff
		}
		if diff > 300 {
			t.Fatalf("%s: elapsed divergence go=%dms blood=%dms", label, goElapsed, bloodElapsed)
		}
		waitPidGone(t, label+" go shell", readPid(t, shellG))
		waitPidGone(t, label+" blood shell", readPid(t, shellB))
		if cat >= 2 {
			waitPidGone(t, label+" go grand", readPid(t, grandG))
			waitPidGone(t, label+" blood grand", readPid(t, grandB))
		}
	}
}

func TestCancelNoticeWithin50ms(t *testing.T) {
	processEnv, _ := isolatedEnv(t)
	env := childEnv(processEnv)
	pc := newProbeClient(t)

	for i := 0; i < 5; i++ {
		dir := t.TempDir()
		ready := filepath.Join(dir, "ready")
		cmd := fmt.Sprintf(": > %s; exec sleep 5", shellQuote(ready))
		pr := pc.call(req("run_cancel_notice", map[string]any{
			"ctx":            map[string]any{"cwd": dir, "env": env, "has_call": true},
			"command":        cmd,
			"options":        rt.RunCommandOptions{Cwd: dir, Timeout: 0, ForceKillAfterMs: 300},
			"cancel":         true,
			"cancel_before":  false,
			"kill_on_cancel": true,
			"delay_ms":       0,
			"ready_file":     ready,
		}))
		var got struct {
			Result          rt.RunCommandResult `json:"result"`
			Error           string              `json:"error"`
			CancelToExitMs  int64               `json:"cancel_to_exit_ms"`
			StateCountAfter int                 `json:"state_count_after"`
		}
		if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
			t.Fatalf("unmarshal run_cancel_notice: %v", err)
		}
		if got.Error != "" || got.StateCountAfter != 0 {
			t.Fatalf("notice round %d: error=%q state=%d", i, got.Error, got.StateCountAfter)
		}
		mustSignal(t, fmt.Sprintf("notice round %d", i), got.Result, "SIGTERM", "")
		if got.CancelToExitMs < 0 || got.CancelToExitMs > 50 {
			t.Fatalf("notice round %d: cancel to exit %dms > 50ms", i, got.CancelToExitMs)
		}

		// Go reference: cancel an already-running command and measure wake/kill time.
		goDir := t.TempDir()
		goReady := filepath.Join(goDir, "ready")
		goCmd := fmt.Sprintf(": > %s; exec sleep 5", shellQuote(goReady))
		call := &rt.CallContext{SessionID: "parity", Cwd: goDir, Env: env, ClientID: "parity"}
		base := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		base = rt.WithKillOnCancel(base)
		ctx, cancel := context.WithCancel(base)
		defer cancel()
		type goOut struct {
			res rt.RunCommandResult
			err error
		}
		done := make(chan goOut, 1)
		go func() {
			res, err := rt.RunCommand(ctx, goCmd, rt.RunCommandOptions{Cwd: goDir, Timeout: 0, ForceKillAfterMs: 300})
			done <- goOut{res, err}
		}()
		waitForFile(goReady, 10*time.Second)
		cancelAt := time.Now()
		cancel()
		out := <-done
		goNotice := time.Since(cancelAt).Milliseconds()
		if out.err != nil {
			t.Fatalf("go notice round %d: %v", i, out.err)
		}
		mustSignal(t, fmt.Sprintf("go notice round %d", i), out.res, "SIGTERM", "")
		if goNotice < 0 || goNotice > 50 {
			t.Fatalf("go notice round %d: %dms > 50ms", i, goNotice)
		}
	}
}

func TestCancelEightParallelPartial(t *testing.T) {
	processEnv, _ := isolatedEnv(t)
	env := childEnv(processEnv)
	pc := newProbeClient(t)
	workspace := t.TempDir()
	rng := rand.New(rand.NewSource(0x8ca11))
	patterns := [][]bool{
		{true, false, true, false, true, false, true, false},
		{false, true, false, true, false, true, false, true},
		{true, false, false, true, false, true, false, false},
	}
	for round, cancelMask := range patterns {
		specsG := make([]cancelSpec, 8)
		specsB := make([]cancelSpec, 8)
		shellG := make([]string, 8)
		shellB := make([]string, 8)
		for i := 0; i < 8; i++ {
			dirG := filepath.Join(workspace, fmt.Sprintf("r%d-g%d", round, i))
			dirB := filepath.Join(workspace, fmt.Sprintf("r%d-b%d", round, i))
			for _, d := range []string{dirG, dirB} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
			}
			delay := int64(15 + rng.Intn(30))
			makeItem := func(dir string) (cancelSpec, string) {
				pidPath := filepath.Join(dir, "shell.pid")
				ready := filepath.Join(dir, "ready")
				if cancelMask[i] {
					cmd := fmt.Sprintf("echo $$ > %s; : > %s; exec sleep 5", shellQuote(pidPath), shellQuote(ready))
					sp := cancelSpec{Cwd: dir, Command: cmd, Options: rt.RunCommandOptions{Cwd: dir, Timeout: 0, ForceKillAfterMs: 100}, Env: env, Cancel: true, KillOnCancel: true, DelayMs: delay, ReadyFile: ready}
					return sp, pidPath
				}
				cmd := fmt.Sprintf("echo $$ > %s; sleep 0.25; printf ok", shellQuote(pidPath))
				sp := cancelSpec{Cwd: dir, Command: cmd, Options: rt.RunCommandOptions{Cwd: dir, Timeout: 0, ForceKillAfterMs: 100}, Env: env, Cancel: false, KillOnCancel: true}
				return sp, pidPath
			}
			specsG[i], shellG[i] = makeItem(dirG)
			specsB[i], shellB[i] = makeItem(dirB)
		}

		items := make([]map[string]any, 8)
		for i := 0; i < 8; i++ {
			sp := specsB[i]
			items[i] = map[string]any{
				"ctx":            map[string]any{"cwd": sp.Cwd, "env": sp.Env, "has_call": true},
				"command":        sp.Command,
				"options":        sp.Options,
				"cancel":         sp.Cancel,
				"cancel_before":  sp.CancelBefore,
				"kill_on_cancel": sp.KillOnCancel,
				"delay_ms":       sp.DelayMs,
				"ready_file":     sp.ReadyFile,
			}
		}
		pr := pc.call(req("run_parallel", map[string]any{"items": items}))
		var got parallelResp
		if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
			t.Fatalf("unmarshal run_parallel: %v", err)
		}
		if len(got.Items) != 8 || got.StateCountAfter != 0 || !got.StateCountHitsZero {
			t.Fatalf("round %d parallel state/len bad: len=%d state=%d zero=%v", round, len(got.Items), got.StateCountAfter, got.StateCountHitsZero)
		}

		goResults := make([]rt.RunCommandResult, 8)
		goErrs := make([]error, 8)
		startCh := make(chan struct{})
		doneCh := make(chan struct{}, 8)
		start := time.Now()
		for i := 0; i < 8; i++ {
			idx := i
			go func() {
				<-startCh
				goResults[idx], goErrs[idx], _ = goRunSpec(specsG[idx])
				doneCh <- struct{}{}
			}()
		}
		close(startCh)
		for i := 0; i < 8; i++ {
			<-doneCh
		}
		goElapsed := time.Since(start).Milliseconds()

		for i := 0; i < 8; i++ {
			label := fmt.Sprintf("parallel round=%d item=%d cancel=%v", round, i, cancelMask[i])
			compareRunOut(t, label, goResults[i], goErrs[i], got.Items[i].Result, got.Items[i].Error)
			if goErrs[i] != nil {
				t.Fatalf("%s: go error %v", label, goErrs[i])
			}
			if cancelMask[i] {
				mustSignal(t, label, got.Items[i].Result, "SIGTERM", "")
				if got.Items[i].ElapsedMs < 5 || got.Items[i].ElapsedMs > 1000 {
					t.Fatalf("%s: cancel elapsed %dms", label, got.Items[i].ElapsedMs)
				}
			} else {
				if got.Items[i].Result.ExitCode == nil || *got.Items[i].Result.ExitCode != 0 || got.Items[i].Result.Stdout != "ok" || got.Items[i].Result.Signal != nil {
					t.Fatalf("%s: uncancelled result %+v", label, got.Items[i].Result)
				}
				if got.Items[i].ElapsedMs < 180 || got.Items[i].ElapsedMs > 1500 {
					t.Fatalf("%s: uncancelled elapsed %dms", label, got.Items[i].ElapsedMs)
				}
			}
			waitPidGone(t, label+" blood pid", readPid(t, shellB[i]))
			waitPidGone(t, label+" go pid", readPid(t, shellG[i]))
		}
		if got.ElapsedMs < 180 || got.ElapsedMs > 1500 {
			t.Fatalf("round %d probe parallel elapsed %dms out of bounds", round, got.ElapsedMs)
		}
		if goElapsed < 180 || goElapsed > 1500 {
			t.Fatalf("round %d go parallel elapsed %dms out of bounds", round, goElapsed)
		}
		if diff := goElapsed - got.ElapsedMs; diff > 500 || diff < -500 {
			t.Fatalf("round %d parallel elapsed divergence go=%dms blood=%dms", round, goElapsed, got.ElapsedMs)
		}
	}
}
