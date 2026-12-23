//go:build parityblood

package bashparity

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/bash"
)

func benchCtx(cwd string, env map[string]string) context.Context {
	call := &rt.CallContext{SessionID: "bench", Cwd: cwd, Env: env, ClientID: "local"}
	return rt.RunWithContext(context.Background(), call, func(ctx context.Context) context.Context { return ctx })
}

func benchText(size int, unit string) string {
	if size <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(size + len(unit))
	for b.Len() < size {
		b.WriteString(unit)
	}
	return b.String()[:size]
}

func benchIters(name string, size int) int {
	if name == "definition" || name == "shell_exit_code" {
		return 50000
	}
	switch name {
	case "cli_shell":
		switch size {
		case 1 << 10:
			return 5000
		case 100 << 10:
			return 200
		default:
			return 10
		}
	case "handle":
		switch size {
		case 1 << 10:
			return 100
		case 100 << 10:
			return 20
		default:
			return 2
		}
	default:
		switch size {
		case 1 << 10:
			return 100
		case 100 << 10:
			return 10
		default:
			return 2
		}
	}
}

func bloodBench(t *testing.T, p *probe, name string, size int, iters int, env map[string]string) float64 {
	t.Helper()
	req := map[string]any{
		"fn":    "bench",
		"op":    name,
		"size":  size,
		"iters": iters,
		"ctx":   map[string]any{"cwd": "/", "env": env, "has_call": true},
	}
	best := float64(1 << 62)
	for round := 0; round < 2; round++ {
		reply := p.call(t, req)
		if !reply.OK {
			t.Fatalf("bench %s failed: %s", name, reply.Error)
		}
		var value struct {
			NS    uint64 `json:"ns"`
			Iters uint64 `json:"iters"`
		}
		if err := json.Unmarshal(reply.Result, &value); err != nil {
			t.Fatal(err)
		}
		if value.Iters != uint64(iters) {
			t.Fatalf("bench %s iters=%d want %d", name, value.Iters, iters)
		}
		avg := float64(value.NS) / float64(value.Iters)
		if avg < best {
			best = avg
		}
	}
	return best
}

func goBench(name string, size int, iters int, env map[string]string) float64 {
	best := float64(1 << 62)
	var fn func()
	switch name {
	case "definition":
		fn = func() {
			d := bash.Tool
			if len(d.Name) == 0 {
				panic("empty name")
			}
		}
	case "shell_exit_code":
		result := rt.RunCommandResult{}
		seven := 7
		result.ExitCode = &seven
		fn = func() {
			if bash.ShellExitCode(result) == 12345 {
				panic("impossible")
			}
		}
	case "cli_shell":
		shell := benchText(size, "x") + "/bin/bash"
		ctx := benchCtx("/", map[string]string{"SHELL": shell})
		fn = func() {
			if bash.CliShell(ctx) == "" {
				panic("empty shell")
			}
		}
	case "handle":
		command := benchText(size, "echo x ")
		ctx := benchCtx("/nonexistent-bash-bench-cwd", map[string]string{"PATH": "/usr/bin:/bin"})
		args := map[string]any{
			"command":        command,
			"description":    "bench",
			"redact_secrets": false,
		}
		fn = func() {
			_, _ = bash.Tool.Handler(ctx, args)
		}
	case "filter_shell_output":
		text := benchText(size, "line 000001 payload 0123456789abcdef\n")
		ctx := benchCtx("/", env)
		off := false
		input := bash.ShellOutput{
			Command: "echo x",
			Stdout:  text,
			Redact:  &off,
		}
		fn = func() {
			_ = bash.FilterShellOutput(ctx, input)
		}
	default:
		panic("unknown bench " + name)
	}
	fn() // warm up caches/regexes exactly like the probe
	for round := 0; round < 2; round++ {
		start := time.Now()
		for i := 0; i < iters; i++ {
			fn()
		}
		avg := float64(time.Since(start).Nanoseconds()) / float64(iters)
		if avg < best {
			best = avg
		}
	}
	return best
}

func TestBenchmarkPublicFunctions(t *testing.T) {
	p := startProbe(t)
	env := processEnv()
	sizes := []int{1 << 10, 100 << 10, 5 << 20}
	names := []string{"definition", "shell_exit_code", "cli_shell", "handle", "filter_shell_output"}
	for _, name := range names {
		for _, size := range sizes {
			iters := benchIters(name, size)
			blood := bloodBench(t, p, name, size, iters, env)
			goDur := goBench(name, size, iters, env)
			ratio := blood / goDur
			t.Logf("BENCH fn=%s input=%s iters=%d go=%.1fns blood=%.1fns ratio=%.2f",
				name, sizeLabel(size), iters, goDur, blood, ratio)
			if blood <= 0 || goDur <= 0 {
				t.Fatalf("invalid timing for %s size=%d", name, size)
			}
		}
	}
	_ = fmt.Sprintf
}

func sizeLabel(size int) string {
	switch size {
	case 1 << 10:
		return "1KB"
	case 100 << 10:
		return "100KB"
	case 5 << 20:
		return "5MB"
	default:
		return fmt.Sprintf("%dB", size)
	}
}
