//go:build parityblood

package bashparity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/bash"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

func goHandleCancel(t *testing.T, ctxSpec map[string]any, args map[string]any, cancelBefore bool, cancelAfterMs int64, readyFile string, killOnCancel bool) (types.ToolResult, error) {
	t.Helper()
	call := &rt.CallContext{
		SessionID: "parity",
		Cwd:       ctxSpec["cwd"].(string),
		Env:       ctxSpec["env"].(map[string]string),
		ClientID:  "local",
	}
	base := context.Background()
	if killOnCancel {
		base = rt.WithKillOnCancel(base)
	}
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	if cancelBefore {
		cancel()
	}
	if !cancelBefore && (cancelAfterMs >= 0 || readyFile != "") {
		go func() {
			if readyFile != "" {
				deadline := time.Now().Add(10 * time.Second)
				for time.Now().Before(deadline) {
					if _, err := os.Stat(readyFile); err == nil {
						break
					}
					time.Sleep(2 * time.Millisecond)
				}
			}
			if cancelAfterMs > 0 {
				time.Sleep(time.Duration(cancelAfterMs) * time.Millisecond)
			}
			cancel()
		}()
	}
	var result types.ToolResult
	var handlerErr error
	rt.RunWithContext(ctx, call, func(c context.Context) struct{} {
		result, handlerErr = bash.Tool.Handler(c, args)
		return struct{}{}
	})
	return result, handlerErr
}

func cancelCtxSpec(cwd string, env map[string]string, killOnCancel bool) map[string]any {
	return ctxJSON(cwd, env, map[string]any{
		"kill_on_cancel": killOnCancel,
	})
}

func runCancelCase(t *testing.T, p *probe, cwd string, env map[string]string, killOnCancel bool, cancelBefore bool, cancelAfterMs int64, readyFile string, args map[string]any) {
	t.Helper()
	spec := cancelCtxSpec(cwd, env, killOnCancel)
	wantResult, wantErr := goHandleCancel(t, spec, args, cancelBefore, cancelAfterMs, readyFile, killOnCancel)
	want := renderGoResult(t, wantResult, wantErr)
	req := map[string]any{
		"fn":              "handle_cancel",
		"ctx":             spec,
		"args":            args,
		"cancel_before":   cancelBefore,
		"cancel_after_ms": cancelAfterMs,
	}
	if readyFile != "" {
		req["ready_file"] = readyFile
	}
	reply := p.call(t, req)
	if !reply.OK {
		t.Fatalf("probe failed: %s", reply.Error)
	}
	var got any
	if err := json.Unmarshal(reply.Result, &got); err != nil {
		t.Fatalf("decode probe result: %v", err)
	}
	compareJSON(t, want, got)
}

type forkJob struct {
	args         map[string]any
	cancel       bool
	cancelBefore bool
	killOnCancel bool
}

func TestForkedWorkersParity(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	delayMs := int64(120)
	commands := []string{"echo worker-0", "sleep 5", "echo worker-2", "sleep 5", "echo worker-4", "sleep 5", "echo worker-6", "sleep 5"}
	jobs := make([]forkJob, 8)
	probeJobs := make([]map[string]any, 8)
	for i, command := range commands {
		kill := true
		cancel := i == 1 || i == 3 || i == 7
		pre := i == 5
		args := map[string]any{"command": command, "description": "worker"}
		jobs[i] = forkJob{args: args, cancel: cancel, cancelBefore: pre, killOnCancel: kill}
		probeJobs[i] = map[string]any{
			"args":          args,
			"cancel":        cancel,
			"cancel_before": pre,
			"ctx":           cancelCtxSpec(dir, env, kill),
		}
	}
	// Go reference: 8 parallel handler calls, some cancelled.
	results := make([]types.ToolResult, 8)
	errs := make([]error, 8)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range jobs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			job := jobs[i]
			call := &rt.CallContext{SessionID: "parity", Cwd: dir, Env: env, ClientID: "local"}
			base := context.Background()
			if job.killOnCancel {
				base = rt.WithKillOnCancel(base)
			}
			ctx, cancel := context.WithCancel(base)
			defer cancel()
			if job.cancelBefore {
				cancel()
			} else if job.cancel {
				time.AfterFunc(time.Duration(delayMs)*time.Millisecond, cancel)
			}
			<-start
			rt.RunWithContext(ctx, call, func(c context.Context) struct{} {
				results[i], errs[i] = bash.Tool.Handler(c, job.args)
				return struct{}{}
			})
		}(i)
	}
	close(start)
	wg.Wait()

	reply := p.call(t, map[string]any{
		"fn":              "handles_forked",
		"jobs":            probeJobs,
		"cancel_delay_ms": delayMs,
	})
	if !reply.OK {
		t.Fatalf("probe failed: %s", reply.Error)
	}
	var got []any
	if err := json.Unmarshal(reply.Result, &got); err != nil {
		t.Fatalf("decode probe result: %v", err)
	}
	if len(got) != 8 {
		t.Fatalf("probe returned %d results", len(got))
	}
	for i := range jobs {
		wantRaw, err := json.Marshal(results[i])
		if err != nil {
			t.Fatal(err)
		}
		var want any
		if err := json.Unmarshal(wantRaw, &want); err != nil {
			t.Fatal(err)
		}
		if errs[i] != nil {
			t.Fatalf("go worker %d failed: %v", i, errs[i])
		}
		if !reflect.DeepEqual(want, got[i]) {
			wRaw, _ := json.MarshalIndent(want, "", "  ")
			gRaw, _ := json.MarshalIndent(got[i], "", "  ")
			t.Fatalf("worker %d differs\ngo:\n%s\nblood:\n%s", i, wRaw, gRaw)
		}
	}
}

func TestCancellationParity(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()

	t.Run("killed-mid-run", func(t *testing.T) {
		runCancelCase(t, p, dir, env, true, false, 80, "", map[string]any{
			"command":     "sleep 5",
			"description": "cancel live",
		})
	})
	t.Run("killed-cli-mode", func(t *testing.T) {
		runCancelCase(t, p, dir, env, true, false, 80, "", map[string]any{
			"command":     "sleep 5",
			"description": "cancel cli",
			"__cli":       true,
		})
	})
	t.Run("killed-allow-failure", func(t *testing.T) {
		runCancelCase(t, p, dir, env, true, false, 80, "", map[string]any{
			"command":      "sleep 5",
			"description":  "cancel allow",
			"allowFailure": true,
		})
	})
	t.Run("cancelled-before-start", func(t *testing.T) {
		// Go's kill-on-cancel watcher races a command that prints immediately
		// when the context is already cancelled, so use a silent sleeper: both
		// sides deterministically die by SIGTERM.
		runCancelCase(t, p, dir, env, true, true, -1, "", map[string]any{
			"command":     "sleep 5",
			"description": "pre-cancelled",
		})
	})
	t.Run("cancel-ignored-without-kill-on-cancel", func(t *testing.T) {
		runCancelCase(t, p, dir, env, false, false, 20, "", map[string]any{
			"command":     "echo ignored-cancel; sleep 0.05; echo finished",
			"description": "no kill",
		})
	})
	t.Run("pre-cancel-ignored-without-kill-on-cancel", func(t *testing.T) {
		runCancelCase(t, p, dir, env, false, true, -1, "", map[string]any{
			"command":     "echo still-runs",
			"description": "no kill pre",
		})
	})
	ready := filepath.Join(dir, "ready-marker")
	t.Run("ready-file-cancel", func(t *testing.T) {
		runCancelCase(t, p, dir, env, true, false, -1, ready, map[string]any{
			"command":     "touch " + ready + "; sleep 5",
			"description": "ready cancel",
		})
	})
	t.Run("cancel-process-group-with-background-child", func(t *testing.T) {
		runCancelCase(t, p, dir, env, true, false, 80, "", map[string]any{
			"command":     "(sleep 5) & sleep 5",
			"description": "cancel group",
		})
	})
}
