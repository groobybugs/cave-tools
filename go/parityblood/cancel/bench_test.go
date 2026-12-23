//go:build parityblood

package cancelparity

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
)

var benchSink int64

func benchSizes() []int {
	return []int{1 << 10, 100 << 10, 5 << 20}
}

func sizeLabel(n int) string {
	switch n {
	case 1 << 10:
		return "1KB"
	case 100 << 10:
		return "100KB"
	case 5 << 20:
		return "5MB"
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func sizeIters(n int) int64 {
	switch n {
	case 1 << 10:
		return 1000
	case 100 << 10:
		return 50
	default:
		return 5
	}
}

func keyIters(n int) int64 {
	switch n {
	case 1 << 10:
		return 500
	case 100 << 10:
		return 20
	default:
		return 2
	}
}

func constIters() int64 { return 200000 }

func rep(n int, ch byte) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat(string([]byte{ch}), n)
}

func smallEnv() map[string]string {
	return map[string]string{"PATH": "/usr/bin:/bin"}
}

func envForSize(size int) map[string]string {
	return map[string]string{"PATH": "/usr/bin:/bin", "K": rep(size, 'v')}
}

func makeCtx(cwd, clientID string, env map[string]string) map[string]any {
	return map[string]any{
		"session_id": "parity",
		"cwd":        cwd,
		"env":        env,
		"client_id":  clientID,
		"has_call":   true,
	}
}

func wrapCtx(ctx map[string]any) map[string]any {
	return map[string]any{"ctx": ctx}
}

func mergeArgs(base map[string]any, extra map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func bloodBenchNs(t *testing.T, pc *probeClient, op string, args map[string]any, iters int64) float64 {
	t.Helper()
	best := math.Inf(1)
	for round := 0; round < 2; round++ {
		a := mergeArgs(args, map[string]any{"op": op, "iters": iters})
		pr := pc.call(req("bench", a))
		var out struct {
			Ns    uint64 `json:"ns"`
			Iters uint64 `json:"iters"`
			Value int64  `json:"value"`
		}
		if err := json.Unmarshal(mustResultJSON(t, pr), &out); err != nil {
			t.Fatalf("unmarshal bench %s: %v", op, err)
		}
		if out.Value == -1 {
			t.Fatalf("unknown bench op %s", op)
		}
		if out.Iters == 0 {
			t.Fatalf("bench op %s zero iters", op)
		}
		nsPer := float64(out.Ns) / float64(out.Iters)
		if nsPer < best {
			best = nsPer
		}
	}
	return best
}

func goBenchNs(t *testing.T, iters int64, fn func() int64) float64 {
	t.Helper()
	best := math.Inf(1)
	for round := 0; round < 3; round++ {
		start := time.Now()
		acc := int64(0)
		for i := int64(0); i < iters; i++ {
			acc += fn()
		}
		ns := time.Since(start).Nanoseconds()
		benchSink += acc
		nsPer := float64(ns) / float64(iters)
		if nsPer < best {
			best = nsPer
		}
	}
	return best
}

func TestBenchmarkReport(t *testing.T) {
	if os.Getenv("CAVE_BENCH") != "1" {
		t.Skip("set CAVE_BENCH=1 to run benchmark report")
	}
	_, probeEnv := isolatedEnv(t)
	_ = probeEnv
	pc := newProbeClient(t)
	workDir := t.TempDir()

	type row struct {
		fn      string
		size    string
		goNs    string
		bloodNs string
	}
	rows := []row{}
	add := func(fn, size string, goNs, bloodNs float64, hasGo bool) {
		gs := "-"
		if hasGo {
			gs = fmt.Sprintf("%.1f", goNs)
		}
		rows = append(rows, row{fn: fn, size: size, goNs: gs, bloodNs: fmt.Sprintf("%.1f", bloodNs)})
	}
	measure := func(fn, op string, args func(size int) map[string]any, iters func(size int) int64, goRef func(size int) func() int64) {
		for _, size := range benchSizes() {
			a := args(size)
			it := iters(size)
			bns := bloodBenchNs(t, pc, op, a, it)
			if goRef == nil {
				add(fn, sizeLabel(size), 0, bns, false)
			} else {
				gns := goBenchNs(t, it, goRef(size))
				add(fn, sizeLabel(size), gns, bns, true)
			}
		}
	}

	measure("compact_output", "compact_output", func(size int) map[string]any {
		return map[string]any{"stdout": rep(size/2, 'a'), "stderr": rep(size-size/2, 'b')}
	}, sizeIters, func(size int) func() int64 {
		out := rep(size/2, 'a')
		err := rep(size-size/2, 'b')
		return func() int64 { return int64(len(rt.CompactOutput(out, err))) }
	})
	measure("capture_notice", "capture_notice", func(size int) map[string]any {
		return map[string]any{"stdout_truncated": size%2 == 0, "stderr_truncated": false}
	}, func(int) int64 { return constIters() }, func(size int) func() int64 {
		st := size%2 == 0
		return func() int64 {
			n := rt.CaptureNotice(st, false)
			if n == nil {
				return 1
			}
			return int64(len(*n))
		}
	})
	measure("tail_utf8_safe", "tail_utf8_safe", func(size int) map[string]any {
		return map[string]any{"raw": rep(size, 'a'), "max_lines": 0, "max_bytes": size}
	}, sizeIters, nil)
	measure("env_slice", "env_slice", func(size int) map[string]any {
		return map[string]any{"env": envForSize(size)}
	}, sizeIters, nil)
	measure("default_shell", "default_shell", func(size int) map[string]any {
		return wrapCtx(makeCtx(workDir, "parity", smallEnv()))
	}, func(int) int64 { return constIters() }, func(size int) func() int64 {
		call := &rt.CallContext{Cwd: workDir, Env: smallEnv()}
		ctx := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		return func() int64 { return int64(len(rt.DefaultShell(ctx))) }
	})
	measure("signal_from_name", "signal_from_name", func(size int) map[string]any {
		return map[string]any{"name": rep(size, 'X')}
	}, sizeIters, nil)
	measure("signal_name", "signal_name", func(size int) map[string]any {
		return map[string]any{"number": 15}
	}, func(int) int64 { return constIters() }, nil)
	measure("is_process_alive", "is_process_alive", func(size int) map[string]any {
		return map[string]any{"pid": int64(1 << 30)}
	}, func(int) int64 { return constIters() }, func(size int) func() int64 {
		return func() int64 {
			if rt.IsProcessAlive(1 << 30) {
				return 1
			}
			return 2
		}
	})
	measure("kill_process_group", "kill_process_group", func(size int) map[string]any {
		return map[string]any{"pid": int64(1 << 30), "signal": "SIGTERM"}
	}, func(int) int64 { return constIters() }, func(size int) func() int64 {
		return func() int64 {
			if rt.KillProcessGroup(1<<30, "SIGTERM") {
				return 1
			}
			return 2
		}
	})
	measure("run_command", "run_command", func(size int) map[string]any {
		cmd := fmt.Sprintf("head -c %d /dev/zero | tr '\\0' 'a'", size)
		return mergeArgs(wrapCtx(makeCtx(workDir, "parity", smallEnv())), map[string]any{
			"command": cmd,
			"options": rt.RunCommandOptions{Cwd: workDir, Timeout: 10000, MaxBytes: int64(size + 1024), MaxLines: 100000},
		})
	}, func(size int) int64 {
		if size <= 1<<10 {
			return 5
		}
		if size <= 100<<10 {
			return 2
		}
		return 1
	}, func(size int) func() int64 {
		call := &rt.CallContext{SessionID: "parity", Cwd: workDir, Env: smallEnv(), ClientID: "parity"}
		ctx := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		cmd := fmt.Sprintf("head -c %d /dev/zero | tr '\\0' 'a'", size)
		opts := rt.RunCommandOptions{Cwd: workDir, Timeout: 10000, MaxBytes: int64(size + 1024), MaxLines: 100000}
		return func() int64 {
			r, err := rt.RunCommand(ctx, cmd, opts)
			if err != nil {
				return int64(len(err.Error()))
			}
			return int64(len(r.Stdout) + len(r.Stderr))
		}
	})

	measure("background_context", "background_context", func(size int) map[string]any {
		return map[string]any{}
	}, func(int) int64 { return constIters() }, func(size int) func() int64 {
		return func() int64 {
			_ = context.Background()
			return 2
		}
	})
	measure("run_with_context", "run_with_context", func(size int) map[string]any {
		ctx := makeCtx(workDir, "parity", smallEnv())
		call := makeCtx(workDir, "derived", envForSize(size))
		return map[string]any{"ctx": ctx, "call": call}
	}, sizeIters, func(size int) func() int64 {
		base := rt.RunWithContext(context.Background(), &rt.CallContext{Cwd: workDir, Env: smallEnv()}, func(c context.Context) context.Context { return c })
		call := &rt.CallContext{SessionID: "derived", Cwd: workDir, Env: envForSize(size), ClientID: "parity"}
		return func() int64 {
			return rt.RunWithContext(base, call, func(c context.Context) int64 {
				return int64(len(rt.GetCwd(c)) + len(rt.GetEnv(c)))
			})
		}
	})
	measure("get_context", "get_context", func(size int) map[string]any {
		return wrapCtx(makeCtx(workDir, "parity", envForSize(size)))
	}, sizeIters, func(size int) func() int64 {
		call := &rt.CallContext{SessionID: "parity", Cwd: workDir, Env: envForSize(size), ClientID: "parity"}
		ctx := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		return func() int64 {
			c := rt.GetContext(ctx)
			if c == nil {
				return 1
			}
			return int64(len(c.Cwd) + len(c.Env))
		}
	})
	measure("get_cwd", "get_cwd", func(size int) map[string]any {
		return wrapCtx(makeCtx(rep(size, 'w'), "parity", smallEnv()))
	}, sizeIters, func(size int) func() int64 {
		cwd := rep(size, 'w')
		call := &rt.CallContext{Cwd: cwd}
		ctx := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		return func() int64 { return int64(len(rt.GetCwd(ctx))) }
	})
	measure("get_env", "get_env", func(size int) map[string]any {
		return wrapCtx(makeCtx(workDir, "parity", envForSize(size)))
	}, sizeIters, func(size int) func() int64 {
		call := &rt.CallContext{Env: envForSize(size)}
		ctx := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		return func() int64 { return int64(len(rt.GetEnv(ctx))) }
	})
	measure("get_env_var", "get_env_var", func(size int) map[string]any {
		return mergeArgs(wrapCtx(makeCtx(workDir, "parity", envForSize(size))), map[string]any{"name": "K"})
	}, sizeIters, func(size int) func() int64 {
		call := &rt.CallContext{Env: envForSize(size)}
		ctx := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		return func() int64 { return int64(len(rt.GetEnv(ctx)["K"])) }
	})
	measure("get_client_id", "get_client_id", func(size int) map[string]any {
		return wrapCtx(makeCtx(workDir, rep(size, 'c'), smallEnv()))
	}, sizeIters, func(size int) func() int64 {
		call := &rt.CallContext{ClientID: rep(size, 'c')}
		ctx := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		return func() int64 { return int64(len(rt.GetClientID(ctx))) }
	})
	measure("local_context", "local_context", func(size int) map[string]any {
		return map[string]any{"session_id": rep(size, 's')}
	}, sizeIters, func(size int) func() int64 {
		id := rep(size, 's')
		return func() int64 {
			c := rt.LocalContext(id)
			return int64(len(c.SessionID) + len(c.Env))
		}
	})
	measure("with_kill_on_cancel", "with_kill_on_cancel", func(size int) map[string]any {
		return wrapCtx(makeCtx(workDir, "parity", envForSize(size)))
	}, sizeIters, func(size int) func() int64 {
		call := &rt.CallContext{Env: envForSize(size)}
		base := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		return func() int64 {
			c := rt.WithKillOnCancel(base)
			if c.Err() != nil {
				return 3
			}
			return 2
		}
	})
	measure("with_progress_reporter", "with_progress_reporter", func(size int) map[string]any {
		return mergeArgs(wrapCtx(makeCtx(workDir, "parity", envForSize(size))), map[string]any{"enabled": true})
	}, sizeIters, func(size int) func() int64 {
		call := &rt.CallContext{Env: envForSize(size)}
		base := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		repFn := rt.ProgressReporter(func(float64, float64, string) {})
		return func() int64 {
			c := rt.WithProgressReporter(base, repFn)
			return int64(len(rt.GetClientID(c)))
		}
	})
	measure("progress_reporter_from", "progress_reporter_from", func(size int) map[string]any {
		return wrapCtx(makeCtx(workDir, "parity", smallEnv()))
	}, func(int) int64 { return constIters() }, func(size int) func() int64 {
		base := context.Background()
		return func() int64 {
			if rt.ProgressReporterFrom(base) == nil {
				return 2
			}
			return 1
		}
	})
	measure("cached_env_from_environ", "cached_env_from_environ", func(size int) map[string]any {
		return map[string]any{"lines": []string{"K=" + rep(size-2, 'v')}}
	}, sizeIters, func(size int) func() int64 {
		lines := []string{"K=" + rep(size-2, 'v')}
		return func() int64 { return int64(len(rt.CachedEnvFromEnviron(lines))) }
	})
	measure("env_from_environ", "env_from_environ", func(size int) map[string]any {
		return map[string]any{"lines": []string{"K=" + rep(size-2, 'v')}}
	}, sizeIters, func(size int) func() int64 {
		lines := []string{"K=" + rep(size-2, 'v')}
		return func() int64 { return int64(len(rt.EnvFromEnviron(lines))) }
	})
	measure("cancel_context", "cancel_context", func(size int) map[string]any {
		return wrapCtx(makeCtx(workDir, "parity", envForSize(size)))
	}, sizeIters, func(size int) func() int64 {
		call := &rt.CallContext{Env: envForSize(size)}
		base := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		return func() int64 {
			c, cancel := context.WithCancel(base)
			cancel()
			if c.Err() != nil {
				return 1
			}
			return 2
		}
	})
	measure("is_cancelled", "is_cancelled", func(size int) map[string]any {
		return wrapCtx(makeCtx(workDir, "parity", smallEnv()))
	}, func(int) int64 { return constIters() }, func(size int) func() int64 {
		ctx := context.Background()
		return func() int64 {
			if ctx.Err() != nil {
				return 1
			}
			return 2
		}
	})

	measure("new_cancel", "new_cancel", func(size int) map[string]any {
		return map[string]any{}
	}, func(int) int64 { return 50000 }, func(size int) func() int64 {
		return func() int64 {
			_, cancel := context.WithCancel(context.Background())
			cancel()
			return 1
		}
	})
	measure("cancel_handle", "cancel_handle", func(size int) map[string]any {
		return map[string]any{"key": rep(size, 'k')}
	}, keyIters, nil)
	measure("register_cancel_key", "register_cancel_key", func(size int) map[string]any {
		return map[string]any{"key": rep(size, 'k')}
	}, keyIters, func(size int) func() int64 {
		return func() int64 {
			_, cancel := context.WithCancel(context.Background())
			cancel()
			return 1
		}
	})
	measure("cancel_key", "cancel_key", func(size int) map[string]any {
		return map[string]any{"key": rep(size, 'k')}
	}, keyIters, func(size int) func() int64 {
		return func() int64 {
			c, cancel := context.WithCancel(context.Background())
			cancel()
			_ = c
			return 1
		}
	})
	measure("is_cancelled_key", "is_cancelled_key", func(size int) map[string]any {
		return map[string]any{"key": rep(size, 'k')}
	}, keyIters, func(size int) func() int64 {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return func() int64 {
			if ctx.Err() != nil {
				return 1
			}
			return 2
		}
	})
	measure("release_cancel_key", "release_cancel_key", func(size int) map[string]any {
		return map[string]any{"key": rep(size, 'k')}
	}, keyIters, func(size int) func() int64 {
		return func() int64 {
			_, cancel := context.WithCancel(context.Background())
			cancel()
			return 1
		}
	})
	measure("cancel_state_count", "cancel_state_count", func(size int) map[string]any {
		return map[string]any{}
	}, func(int) int64 { return 50000 }, func(size int) func() int64 {
		return func() int64 { return 1 }
	})
	measure("CancelHandle.cancel", "handle_cancel", func(size int) map[string]any {
		return map[string]any{"key": rep(size, 'k')}
	}, keyIters, func(size int) func() int64 {
		_, cancel := context.WithCancel(context.Background())
		cancel()
		return func() int64 {
			cancel()
			return 1
		}
	})
	measure("CancelHandle.is_cancelled", "handle_is_cancelled", func(size int) map[string]any {
		return map[string]any{"key": rep(size, 'k')}
	}, keyIters, func(size int) func() int64 {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return func() int64 {
			if ctx.Err() != nil {
				return 1
			}
			return 2
		}
	})
	measure("CancelHandle.close", "handle_close", func(size int) map[string]any {
		return map[string]any{}
	}, func(int) int64 { return 50000 }, func(size int) func() int64 {
		return func() int64 {
			_, cancel := context.WithCancel(context.Background())
			cancel()
			return 1
		}
	})
	measure("CancelHandle.attach", "handle_attach", func(size int) map[string]any {
		return wrapCtx(makeCtx(workDir, "parity", envForSize(size)))
	}, sizeIters, func(size int) func() int64 {
		call := &rt.CallContext{Cwd: workDir, Env: envForSize(size), ClientID: "parity"}
		return func() int64 {
			return rt.RunWithContext(context.Background(), call, func(c context.Context) int64 {
				return int64(len(rt.GetCwd(c)) + len(rt.GetEnv(c)))
			})
		}
	})
	measure("release_cancel", "release_cancel", func(size int) map[string]any {
		return wrapCtx(makeCtx(workDir, "parity", smallEnv()))
	}, func(int) int64 { return 50000 }, func(size int) func() int64 {
		return func() int64 {
			_, cancel := context.WithCancel(context.Background())
			cancel()
			return 1
		}
	})
	measure("wait_cancel_ns", "wait_cancel_ns", func(size int) map[string]any {
		return mergeArgs(wrapCtx(makeCtx(workDir, "parity", smallEnv())), map[string]any{"ns": int64(0)})
	}, func(int) int64 { return constIters() }, func(size int) func() int64 {
		ctx := context.Background()
		return func() int64 {
			select {
			case <-ctx.Done():
				return 1
			default:
				return 2
			}
		}
	})
	measure("wait_cancel_ms", "wait_cancel_ms", func(size int) map[string]any {
		return mergeArgs(wrapCtx(makeCtx(workDir, "parity", smallEnv())), map[string]any{"ms": int64(0)})
	}, func(int) int64 { return constIters() }, func(size int) func() int64 {
		ctx := context.Background()
		return func() int64 {
			select {
			case <-ctx.Done():
				return 1
			default:
				return 2
			}
		}
	})

	// Background process APIs. These are lifecycle operations; the payload size
	// changes the child output/I/O work, not an in-memory input argument.
	bgIters := func(size int) int64 {
		if size <= 1<<10 {
			return 5
		}
		if size <= 100<<10 {
			return 2
		}
		return 1
	}
	measure("start_background_command", "background_start_wait", func(size int) map[string]any {
		cmd := fmt.Sprintf("head -c %d /dev/zero | tr '\\0' 'a'", size)
		return mergeArgs(wrapCtx(makeCtx(workDir, "parity", smallEnv())), map[string]any{
			"command":  cmd,
			"options":  rt.RunCommandOptions{Cwd: workDir},
			"log_path": "/dev/null",
		})
	}, bgIters, func(size int) func() int64 {
		call := &rt.CallContext{SessionID: "parity", Cwd: workDir, Env: smallEnv(), ClientID: "parity"}
		ctx := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		cmd := fmt.Sprintf("head -c %d /dev/zero | tr '\\0' 'a'", size)
		f, err := os.OpenFile(os.DevNull, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatalf("open /dev/null: %v", err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return func() int64 {
			h := rt.StartBackgroundCommand(ctx, cmd, rt.StartBackgroundOptions{Cwd: workDir, LogFd: int(f.Fd())})
			done := make(chan struct{}, 1)
			h.OnClose(func(code *int, sig *string) {
				benchSink++
				done <- struct{}{}
			})
			<-done
			return 1
		}
	})
	measure("BackgroundHandle.wait", "background_wait", func(size int) map[string]any {
		return mergeArgs(wrapCtx(makeCtx(workDir, "parity", smallEnv())), map[string]any{
			"command":  "true",
			"options":  rt.RunCommandOptions{Cwd: workDir},
			"log_path": "/dev/null",
		})
	}, func(int) int64 { return 50000 }, nil)
	measure("BackgroundHandle.on_close", "background_on_close", func(size int) map[string]any {
		return mergeArgs(wrapCtx(makeCtx(workDir, "parity", smallEnv())), map[string]any{
			"command":  "true",
			"options":  rt.RunCommandOptions{Cwd: workDir},
			"log_path": "/dev/null",
		})
	}, func(int) int64 { return 5000 }, func(size int) func() int64 {
		call := &rt.CallContext{SessionID: "parity", Cwd: workDir, Env: smallEnv(), ClientID: "parity"}
		ctx := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		f, err := os.OpenFile(os.DevNull, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatalf("open /dev/null: %v", err)
		}
		t.Cleanup(func() { _ = f.Close() })
		h := rt.StartBackgroundCommand(ctx, "true", rt.StartBackgroundOptions{Cwd: workDir, LogFd: int(f.Fd())})
		done := make(chan struct{}, 1)
		h.OnClose(func(*int, *string) { done <- struct{}{} })
		<-done
		return func() int64 {
			ch := make(chan struct{}, 1)
			h.OnClose(func(*int, *string) { ch <- struct{}{} })
			<-ch
			return 1
		}
	})
	measure("start_durable_background_command", "durable_start_wait", func(size int) map[string]any {
		env := smallEnv()
		env["PARITY_DURABLE_WORKER"] = "1"
		resultPath := fmt.Sprintf("%s/result-blood-%d", workDir, size)
		return mergeArgs(wrapCtx(makeCtx(workDir, "parity", env)), map[string]any{
			"command":     "true",
			"options":     rt.RunCommandOptions{Cwd: workDir},
			"log_path":    "/dev/null",
			"result_path": resultPath,
			"worker_path": "worker",
			"job_id":      "job",
			"executable":  "",
		})
	}, func(int) int64 { return 5 }, func(size int) func() int64 {
		env := smallEnv()
		env["PARITY_DURABLE_WORKER"] = "1"
		call := &rt.CallContext{SessionID: "parity", Cwd: workDir, Env: env, ClientID: "parity"}
		ctx := rt.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
		resultPath := fmt.Sprintf("%s/result-go-%d", workDir, size)
		opts := rt.StartDurableBackgroundOptions{
			Cwd:        workDir,
			Shell:      "/bin/sh",
			WorkerPath: "worker",
			JobID:      "job",
			LogPath:    "/dev/null",
			ResultPath: resultPath,
		}
		return func() int64 {
			h := rt.StartDurableBackgroundCommand(ctx, "true", opts)
			done := make(chan struct{}, 1)
			h.OnClose(func(*int, *string) { done <- struct{}{} })
			<-done
			return 1
		}
	})

	fmt.Println("BENCH|function|size|go_ns_op|blood_ns_op")
	for _, r := range rows {
		fmt.Printf("BENCH|%s|%s|%s|%s\n", r.fn, r.size, r.goNs, r.bloodNs)
	}
}
