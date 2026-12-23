//go:build parityblood

package bashparity

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/bash"
)

func TestCustomBudgetParity(t *testing.T) {
	p := startProbe(t)
	env := processEnv()
	ctxSpec := ctxJSON("/", env, nil)
	var lines []string
	for i := 0; i < 120; i++ {
		lines = append(lines, fmt.Sprintf("line %03d payload payload payload", i))
	}
	stdout := strings.Join(lines, "\n") + "\n"

	call := &rt.CallContext{SessionID: "parity", Cwd: "/", Env: env, ClientID: "local"}
	var orig bashBudget
	rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
		cfg := compression.GetBudget("bash")
		orig = bashBudget{cfg.MaxLines, cfg.HeadLines, cfg.TailLines, cfg.MaxChars}
		return struct{}{}
	})
	t.Cleanup(func() {
		rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
			compression.SetBudget(ctx, "bash", orig.maxLines, orig.headLines, orig.tailLines, orig.maxChars)
			return struct{}{}
		})
	})

	cases := []struct {
		name     string
		maxLines float64
		head     float64
		tail     float64
		maxChars *float64
	}{
		{"lines-and-chars", 10, 3, 4, floatPtr(160)},
		{"lines-only", 6, 2, 2, nil},
		{"zero-lines", 0, 0, 0, nil},
		{"huge-lines", 1e9, 5, 5, floatPtr(200)},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			maxCharsVal := 0.0
			hasChars := testCase.maxChars != nil
			if hasChars {
				maxCharsVal = *testCase.maxChars
			}
			req := map[string]any{
				"fn":         "set_budget",
				"ctx":        ctxSpec,
				"tool":       "bash",
				"max_lines":  testCase.maxLines,
				"head_lines": testCase.head,
				"tail_lines": testCase.tail,
			}
			if hasChars {
				req["max_chars"] = maxCharsVal
			}
			if reply := p.call(t, req); !reply.OK {
				t.Fatalf("set_budget: %s", reply.Error)
			}
			rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
				var maxChars *float64
				if hasChars {
					v := maxCharsVal
					maxChars = &v
				}
				compression.SetBudget(ctx, "bash", testCase.maxLines, testCase.head, testCase.tail, maxChars)
				return struct{}{}
			})

			filterReq := map[string]any{
				"fn":      "filter",
				"ctx":     ctxSpec,
				"command": "echo x",
				"stdout":  stdout,
			}
			reply := p.call(t, filterReq)
			if !reply.OK {
				t.Fatalf("filter: %s", reply.Error)
			}
			var got struct {
				Stdout string `json:"stdout"`
				Stderr string `json:"stderr"`
			}
			if err := json.Unmarshal(reply.Result, &got); err != nil {
				t.Fatal(err)
			}
			input := bash.ShellOutput{Command: "echo x", Stdout: stdout}
			var want bash.FilteredShellOutput
			rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
				want = bash.FilterShellOutput(ctx, input)
				return struct{}{}
			})
			if got.Stdout != want.Stdout || got.Stderr != want.Stderr {
				t.Fatalf("filter differs\ngo:\n%q\nblood:\n%q", want.Stdout, got.Stdout)
			}
			// Also check handler budgeting with the same custom budget.
			checkHandle(t, p, "/", env, map[string]any{"command": "seq 1 120", "description": "d"})
		})
	}
}

type bashBudget struct {
	maxLines  float64
	headLines float64
	tailLines float64
	maxChars  *float64
}

func floatPtr(v float64) *float64 { return &v }
