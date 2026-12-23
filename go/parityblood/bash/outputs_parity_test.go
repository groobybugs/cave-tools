//go:build parityblood

package bashparity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
)

func TestOutputEdgeParity(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	cases := []struct {
		name string
		args map[string]any
	}{
		{"seq-2000-lines", map[string]any{"command": "seq 1 2000", "description": "d"}},
		{"seq-3000-lines", map[string]any{"command": "seq 1 3000", "description": "d"}},
		{"huge-bytes", map[string]any{"command": "yes '0123456789abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz' | head -n 2000", "description": "d"}},
		{"huge-single-line", map[string]any{"command": "head -c 150000 /dev/zero | tr '\\0' x", "description": "d"}},
		{"both-streams-huge", map[string]any{"command": "sh -c 'yes errline | head -n 3000 >&2; yes outline | head -n 3000; exit 5'", "description": "d"}},
		{"both-streams-cli", map[string]any{"command": "sh -c 'yes errline | head -n 3000 >&2; yes outline | head -n 3000; exit 5'", "description": "d", "__cli": true}},
		{"invalid-utf8", map[string]any{"command": "printf 'ok\\377\\376tail\\n'", "description": "d"}},
		{"invalid-utf8-truncated", map[string]any{"command": "printf 'a\\303b\\342\\202c\\360\\237\\230d\\n'", "description": "d"}},
		{"invalid-utf8-cli", map[string]any{"command": "printf 'ok\\377\\376tail\\n'", "description": "d", "__cli": true}},
		{"binary-nul", map[string]any{"command": "printf 'a\\0b\\0c\\n'", "description": "d"}},
		{"escaped-binary", map[string]any{"command": "printf '\\001\\002\\007\\010\\014\\013\\033[?25l\\n'", "description": "d"}},
		{"accents-emoji", map[string]any{"command": "printf 'héllo 🙂 世界\\n'", "description": "d"}},
		{"crlf", map[string]any{"command": "printf 'a\\r\\nb\\r\\n'", "description": "d"}},
		{"carriage-returns", map[string]any{"command": "printf '1%%\\r2%%\\r3%%\\r\\n'", "description": "d"}},
		{"ansi-color", map[string]any{"command": "printf '\\033[31mred\\033[0m normal\\n'", "description": "d"}},
		{"repeated-lines", map[string]any{"command": "yes 'same line' | head -n 300", "description": "d"}},
		{"repeated-no-number", map[string]any{"command": "yes 'same line' | head -n 300", "description": "d", "allowFailure": true}},
		{"bom", map[string]any{"command": "printf '\\357\\273\\277bom\\n'", "description": "d"}},
		{"trailing-spaces", map[string]any{"command": "printf 'a   \\nb\\t\\n'", "description": "d"}},
		{"no-trailing-newline", map[string]any{"command": "printf 'no newline'", "description": "d"}},
		{"exit-127", map[string]any{"command": "exit 127", "description": "d"}},
		{"exit-255", map[string]any{"command": "exit 255", "description": "d"}},
		{"exit-255-allow", map[string]any{"command": "exit 255", "description": "d", "allowFailure": true}},
		{"stderr-only", map[string]any{"command": "echo only-err >&2", "description": "d"}},
		{"stderr-only-cli", map[string]any{"command": "echo only-err >&2", "description": "d", "__cli": true}},
		{"stderr-newline-cli", map[string]any{"command": "printf 'e\\n' >&2; exit 2", "description": "d", "__cli": true}},
		{"stderr-no-newline-cli", map[string]any{"command": "printf 'e' >&2; exit 2", "description": "d", "__cli": true}},
		{"stdout-stderr-nonl-cli", map[string]any{"command": "printf 'o'; printf 'e' >&2; exit 4", "description": "d", "__cli": true}},
		{"bash-builtin", map[string]any{"command": "echo builtin-ok", "description": "d"}},
		{"background-keeps-stdout", map[string]any{"command": "sh -c '(sleep 0.05; echo bg) & echo fg'", "description": "d"}},
		{"background-keeps-stdout-timeout", map[string]any{"command": "(sleep 30) & echo started", "description": "d", "timeout": 80.0}},
		{"timeout-partial", map[string]any{"command": "printf 'before\\n'; sleep 5; printf 'after\\n'", "description": "d", "timeout": 60.0}},
		{"timeout-cli", map[string]any{"command": "printf 'before\\n'; sleep 5; printf 'after\\n'", "description": "d", "timeout": 60.0, "__cli": true}},
		{"timeout-fractional", map[string]any{"command": "sleep 0.2", "description": "d", "timeout": 0.5}},
		{"timeout-1.9", map[string]any{"command": "sleep 0.2", "description": "d", "timeout": 1.9}},
		{"timeout-zero", map[string]any{"command": "echo unbounded", "description": "d", "timeout": 0.0}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			checkHandle(t, p, dir, env, testCase.args)
		})
	}
}

func TestEnvironmentAndWorkdirParity(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "marker.txt"), []byte("marker\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sub, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	p := startProbe(t)
	env := processEnv()
	env["FOO"] = "bar baz"
	env["EMPTY_VAR"] = ""
	env["UNICODE_VAR"] = "hé🙂"
	env["MULTILINE"] = "line1\nline2"
	cases := []struct {
		name string
		args map[string]any
	}{
		{"env-foo", map[string]any{"command": "printf '%s' \"$FOO\"", "description": "d"}},
		{"env-empty", map[string]any{"command": "printf '[%s]' \"$EMPTY_VAR\"", "description": "d"}},
		{"env-unicode", map[string]any{"command": "printf '%s' \"$UNICODE_VAR\"", "description": "d"}},
		{"env-multiline", map[string]any{"command": "printf '%s' \"$MULTILINE\"", "description": "d"}},
		{"env-unset", map[string]any{"command": "printf '[%s]' \"$DOES_NOT_EXIST\"", "description": "d"}},
		{"workdir-sub", map[string]any{"command": "pwd && cat marker.txt", "description": "d", "workdir": "sub"}},
		{"workdir-link", map[string]any{"command": "pwd", "description": "d", "workdir": "link"}},
		{"workdir-abs", map[string]any{"command": "pwd", "description": "d", "workdir": sub}},
		{"workdir-dot", map[string]any{"command": "pwd", "description": "d", "workdir": "."}},
		{"cwd-relative", map[string]any{"command": "pwd", "description": "d"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			checkHandle(t, p, dir, env, testCase.args)
		})
	}
}

func TestShellSpawnFailureParity(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	env["SHELL"] = "/nonexistent/bash"
	cases := []struct {
		name string
		args map[string]any
	}{
		{"cli-missing-shell", map[string]any{"command": "echo hi", "description": "d", "__cli": true}},
		{"cli-missing-shell-allow", map[string]any{"command": "echo hi", "description": "d", "__cli": true, "allowFailure": true}},
		{"mcp-ignores-shell", map[string]any{"command": "echo hi", "description": "d"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			checkHandle(t, p, dir, env, testCase.args)
		})
	}
}

func TestSavedOutputStatisticsParity(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	ctxSpec := ctxJSON(dir, env, nil)
	// Reset both sides' in-memory stats for the "parity" session.
	reply := p.call(t, map[string]any{"fn": "reset_stats", "ctx": ctxSpec})
	if !reply.OK {
		t.Fatalf("reset_stats: %s", reply.Error)
	}
	call := &rt.CallContext{SessionID: "parity", Cwd: dir, Env: env, ClientID: "local"}
	rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
		compression.ResetStats(ctx)
		return struct{}{}
	})
	// Run a workload with a known saving on both sides.
	args := map[string]any{"command": "seq 1 300", "description": "d"}
	checkHandle(t, p, dir, env, args)
	gotReply := p.call(t, map[string]any{"fn": "savings_stats", "ctx": ctxSpec})
	if !gotReply.OK {
		t.Fatalf("savings_stats: %s", gotReply.Error)
	}
	var got any
	if err := json.Unmarshal(gotReply.Result, &got); err != nil {
		t.Fatal(err)
	}
	var wantRaw []byte
	rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
		raw, err := json.Marshal(compression.GetSavingsStats(ctx))
		if err != nil {
			t.Fatal(err)
		}
		wantRaw = raw
		return struct{}{}
	})
	var want any
	if err := json.Unmarshal(wantRaw, &want); err != nil {
		t.Fatal(err)
	}
	compareJSON(t, want, got)
}
