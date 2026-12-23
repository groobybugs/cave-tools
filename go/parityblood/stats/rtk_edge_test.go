//go:build parityblood

package statsparity

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

func TestUnknownSubagentLogParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)

	reqs := []map[string]any{
		replyRequest("reset_subagent_context_cache", nil),
		replyRequest("is_subagent_context", map[string]any{"ctx": map[string]any{
			"client_id": "logtest",
			"env": map[string]string{
				"MY_SUBAGENT_ID":         "x",
				"CLAUDE_CODE_ENTRYPOINT": "cli",
				"CLAUDE_CODE_OTHER":      "",
			},
		}}),
		replyRequest("is_subagent_context", map[string]any{"ctx": map[string]any{
			"client_id": "logtest2",
			"env":       map[string]string{"ANOTHER_SUBAGENT": "y"},
		}}),
		replyRequest("reset_subagent_context_cache", nil),
		replyRequest("suppress_subagent_env_log", nil),
		replyRequest("is_subagent_context", map[string]any{"ctx": map[string]any{
			"client_id": "logtest3",
			"env":       map[string]string{"ANOTHER_SUBAGENT": "y"},
		}}),
	}
	replies, probeStderr := runProbeCapture(t, pe.env, reqs)

	compression.ResetSubagentContextCache()
	wantResults := make([]bool, 0, 3)
	var goStderr string
	goStderr = captureGoStderr(t, func() {
		wantResults = append(wantResults, compression.IsSubagentContext(goEnvContext(map[string]string{
			"MY_SUBAGENT_ID":         "x",
			"CLAUDE_CODE_ENTRYPOINT": "cli",
			"CLAUDE_CODE_OTHER":      "",
		}, "logtest")))
		wantResults = append(wantResults, compression.IsSubagentContext(goEnvContext(map[string]string{
			"ANOTHER_SUBAGENT": "y",
		}, "logtest2")))
		compression.ResetSubagentContextCache()
		compression.SuppressSubagentEnvLog()
		wantResults = append(wantResults, compression.IsSubagentContext(goEnvContext(map[string]string{
			"ANOTHER_SUBAGENT": "y",
		}, "logtest3")))
	})
	gotResults := make([]bool, 0, 3)
	for _, index := range []int{1, 2, 5} {
		var v bool
		decodeValue(t, replies[index].Value, &v)
		gotResults = append(gotResults, v)
	}
	assertSameJSON(t, "unknown subagent results", wantResults, []byte(mustJSON(t, gotResults)))
	if probeStderr != goStderr {
		t.Fatalf("unknown subagent log mismatch:\n want %q\n  got %q", goStderr, probeStderr)
	}
	if !strings.Contains(goStderr, "CLAUDE_CODE_ENTRYPOINT, MY_SUBAGENT_ID") {
		t.Fatalf("expected sorted unknown keys in Go stderr, got %q", goStderr)
	}
}

func TestRtkTopCapParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	fakeDir := t.TempDir()
	writeFakeRtk(t, fakeDir)
	newPath := fakeDir + ":" + os.Getenv("PATH")
	probeEnv := withEnv(pe.env, "PATH", newPath)
	t.Setenv("PATH", newPath)
	t.Setenv("FAKE_RTK_EMPTY", "1")

	commands := make([]string, 0, 56)
	for i := 0; i < 50; i++ {
		commands = append(commands, "cmd"+itoa(i)+" --flag")
	}
	commands = append(commands, "cmd5 --flag")
	for i := 50; i < 55; i++ {
		commands = append(commands, "cmd"+itoa(i)+" --flag")
	}

	compression.ResetStats(ctx)
	compression.ResetRTKAvailabilityCache()
	envMap := map[string]any{"PATH": newPath, "FAKE_RTK_EMPTY": "1"}
	steps := []seqStep{
		{label: "reset stats", fn: "reset_stats", goFn: func() any {
			compression.ResetStats(ctx)
			return nil
		}},
		{label: "reset rtk", fn: "reset_rtk_availability_cache", goFn: func() any {
			compression.ResetRTKAvailabilityCache()
			return nil
		}},
	}
	for _, command := range commands {
		c := command
		steps = append(steps, seqStep{
			label: "rewrite " + c,
			fn:    "rewrite_command_with_rtk",
			args: map[string]any{
				"ctx":                      map[string]any{"client_id": "test", "env": envMap},
				"command":                  c,
				"incoming_already_wrapped": false,
			},
			goFn: func() any {
				return compression.RewriteCommandWithRtk(ctx, c, false)
			},
		})
	}
	steps = append(steps,
		seqStep{label: "rtk stats", fn: "get_rtk_stats", goFn: func() any {
			return compression.GetRtkStats(ctx)
		}},
		seqStep{label: "rtk top cap", fn: "get_rtk_top_passthrough", goFn: func() any {
			return compression.GetRtkTopPassthrough(ctx)
		}},
	)
	runParitySeq(t, probeEnv, steps)
}

func TestRtkUnavailableParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	emptyDir := t.TempDir()
	probeEnv := withEnv(pe.env, "PATH", emptyDir)
	t.Setenv("PATH", emptyDir)
	os.Unsetenv("FAKE_RTK_EMPTY")
	os.Unsetenv("FAKE_RTK_IDENTICAL")
	os.Unsetenv("FAKE_RTK_SLEEP_MS")
	os.Unsetenv("FAKE_RTK_SIGNAL")

	steps := []seqStep{
		{label: "reset stats", fn: "reset_stats", goFn: func() any {
			compression.ResetStats(ctx)
			return nil
		}},
		{label: "reset rtk", fn: "reset_rtk_availability_cache", goFn: func() any {
			compression.ResetRTKAvailabilityCache()
			return nil
		}},
		{label: "rtk unavailable", fn: "is_rtk_available", goFn: func() any {
			return compression.IsRtkAvailable()
		}},
		{label: "rewrite passthrough", fn: "rewrite_command_with_rtk", args: map[string]any{
			"command": "echo hi", "incoming_already_wrapped": false,
		}, goFn: func() any {
			return compression.RewriteCommandWithRtk(ctx, "echo hi", false)
		}},
		{label: "stats", fn: "get_rtk_stats", goFn: func() any {
			return compression.GetRtkStats(ctx)
		}},
		{label: "top", fn: "get_rtk_top_passthrough", goFn: func() any {
			return compression.GetRtkTopPassthrough(ctx)
		}},
	}
	runParitySeq(t, probeEnv, steps)
}
