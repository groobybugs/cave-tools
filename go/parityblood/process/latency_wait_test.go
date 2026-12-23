//go:build parityblood

package processparity

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func waitMedian(samples []time.Duration) time.Duration {
	copied := append([]time.Duration(nil), samples...)
	sort.Slice(copied, func(i, j int) bool { return copied[i] < copied[j] })
	return copied[len(copied)/2]
}

func TestProcessWaitPromptExitParity(t *testing.T) {
	cwd := t.TempDir()
	env := map[string]string{"PATH": "/usr/bin:/bin"}
	pc := newProbeClient(t, processEnvForTest(t, nil), cwd)
	opts := runtime.RunCommandOptions{Cwd: cwd, Timeout: 5000}

	goTimes := make([]time.Duration, 0, 21)
	bloodTimes := make([]time.Duration, 0, 21)
	for i := 0; i < 21; i++ {
		start := time.Now()
		goRes, goErr := runtime.RunCommand(newGoRunCtx(cwd, env, false, -1, false), "true", opts)
		goTimes = append(goTimes, time.Since(start))
		if goErr != nil || goRes.ExitCode == nil || *goRes.ExitCode != 0 {
			t.Fatalf("go prompt exit run %d: res=%+v err=%v", i, goRes, goErr)
		}
		start = time.Now()
		pr := pc.callBatch([]map[string]any{req("run_command", map[string]any{
			"ctx":     probeRunCtx(cwd, env, false, -1, false),
			"command": "true",
			"options": opts,
		})})[0]
		bloodTimes = append(bloodTimes, time.Since(start))
		compareRunResult(t, fmt.Sprintf("prompt exit run %d", i), goRes, goErr, pr)
	}
	// Generous bound: a healthy event-driven wait finishes far below this even
	// on a heavily loaded machine; a regression that waits a full second fails.
	if median := waitMedian(bloodTimes); median > 100*time.Millisecond {
		t.Fatalf("blood prompt-exit median %v exceeds 100ms", median)
	}
	if median := waitMedian(goTimes); median > 100*time.Millisecond {
		t.Fatalf("go prompt-exit median %v exceeds 100ms (unexpectedly slow machine)", median)
	}
}

func TestProcessWaitTimeoutCancelAndGrandchildParity(t *testing.T) {
	env := map[string]string{"PATH": "/usr/bin:/bin"}
	pc := newProbeClient(t, processEnvForTest(t, nil), "")

	// Timeout.
	goDir := t.TempDir()
	blDir := t.TempDir()
	goOpts := runtime.RunCommandOptions{Cwd: goDir, Timeout: 150}
	start := time.Now()
	goRes, goErr := runtime.RunCommand(newGoRunCtx(goDir, env, false, -1, false), "sleep 5", goOpts)
	goElapsed := time.Since(start)
	blOpts := runtime.RunCommandOptions{Cwd: blDir, Timeout: 150}
	start = time.Now()
	pr := pc.callBatch([]map[string]any{req("run_command", map[string]any{
		"ctx":     probeRunCtx(blDir, env, false, -1, false),
		"command": "sleep 5",
		"options": blOpts,
	})})[0]
	blElapsed := time.Since(start)
	compareRunResult(t, "timeout sleep 5", goRes, goErr, pr)
	if !goRes.TimedOut || goRes.Signal == nil || *goRes.Signal != "SIGTERM" {
		t.Fatalf("unexpected go timeout result: %+v", goRes)
	}
	if goElapsed > 2*time.Second || blElapsed > 2*time.Second {
		t.Fatalf("timeout took too long: go=%v blood=%v", goElapsed, blElapsed)
	}

	// Cancellation through kill_on_cancel.
	goDir = t.TempDir()
	blDir = t.TempDir()
	goOpts = runtime.RunCommandOptions{Cwd: goDir, Timeout: 0, ForceKillAfterMs: 300}
	start = time.Now()
	goRes, goErr = runtime.RunCommand(newGoRunCtx(goDir, env, true, 80, false), "sleep 5", goOpts)
	goElapsed = time.Since(start)
	blOpts = runtime.RunCommandOptions{Cwd: blDir, Timeout: 0, ForceKillAfterMs: 300}
	start = time.Now()
	pr = pc.callBatch([]map[string]any{req("run_command", map[string]any{
		"ctx":     probeRunCtx(blDir, env, true, 80, false),
		"command": "sleep 5",
		"options": blOpts,
	})})[0]
	blElapsed = time.Since(start)
	compareRunResult(t, "cancel sleep 5", goRes, goErr, pr)
	if goRes.TimedOut || goRes.Signal == nil || *goRes.Signal != "SIGTERM" {
		t.Fatalf("unexpected go cancel result: %+v", goRes)
	}
	if goElapsed > 2*time.Second || blElapsed > 2*time.Second {
		t.Fatalf("cancel took too long: go=%v blood=%v", goElapsed, blElapsed)
	}

	// A grandchild that keeps stdout open past the shell's exit.
	command := func(dir string) string {
		return fmt.Sprintf("(sleep 5) & echo $! > %q; echo done; exit 0", filepath.Join(dir, "grand.pid"))
	}
	goDir = t.TempDir()
	blDir = t.TempDir()
	goOpts = runtime.RunCommandOptions{Cwd: goDir, Timeout: 200, ForceKillAfterMs: 300}
	start = time.Now()
	goRes, goErr = runtime.RunCommand(newGoRunCtx(goDir, env, false, -1, false), command(goDir), goOpts)
	goElapsed = time.Since(start)
	blOpts = runtime.RunCommandOptions{Cwd: blDir, Timeout: 200, ForceKillAfterMs: 300}
	start = time.Now()
	pr = pc.callBatch([]map[string]any{req("run_command", map[string]any{
		"ctx":     probeRunCtx(blDir, env, false, -1, false),
		"command": command(blDir),
		"options": blOpts,
	})})[0]
	blElapsed = time.Since(start)
	compareRunResult(t, "grandchild holding pipe", goRes, goErr, pr)
	if !goRes.TimedOut {
		t.Fatalf("expected grandchild pipe timeout, got %+v", goRes)
	}
	if goElapsed > 2*time.Second || blElapsed > 2*time.Second {
		t.Fatalf("grandchild timeout took too long: go=%v blood=%v", goElapsed, blElapsed)
	}
	for _, dir := range []string{goDir, blDir} {
		waitPidGone(t, "grandchild", readPidFile(t, filepath.Join(dir, "grand.pid")))
	}
}

func TestProcess200ParallelChildrenNoLeakParity(t *testing.T) {
	cwd := t.TempDir()
	env := map[string]string{"PATH": "/usr/bin:/bin"}
	pc := newProbeClient(t, processEnvForTest(t, nil), cwd)
	opts := runtime.RunCommandOptions{Cwd: cwd, Timeout: 15000}
	const count = 200

	var wg sync.WaitGroup
	failures := make(chan string, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := runtime.RunCommand(newGoRunCtx(cwd, env, false, -1, false), "printf ok", opts)
			if err != nil {
				failures <- fmt.Sprintf("go run_command error: %v", err)
				return
			}
			if res.ExitCode == nil || *res.ExitCode != 0 || res.Stdout != "ok" {
				failures <- fmt.Sprintf("go run_command unexpected result: %+v", res)
			}
		}()
	}
	wg.Wait()
	close(failures)
	for msg := range failures {
		t.Fatal(msg)
	}

	pr := pc.callBatch([]map[string]any{req("run_command_parallel", map[string]any{
		"ctx":     probeRunCtx(cwd, env, false, -1, false),
		"command": "printf ok",
		"options": opts,
		"count":   count,
	})})[0]
	var got struct {
		Count    int `json:"count"`
		OK       int `json:"ok"`
		Failures int `json:"failures"`
		FDBefore int `json:"fd_before"`
		FDAfter  int `json:"fd_after"`
		Zombies  int `json:"zombies"`
	}
	if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
		t.Fatalf("unmarshal parallel result: %v raw=%s", err, pr.Result)
	}
	if got.Count != count || got.OK != count || got.Failures != 0 {
		t.Fatalf("blood parallel result: %+v", got)
	}
	if got.FDBefore != got.FDAfter {
		t.Fatalf("blood leaked file descriptors: %+v", got)
	}
	if got.Zombies != 0 {
		t.Fatalf("blood left zombies: %+v", got)
	}
}
