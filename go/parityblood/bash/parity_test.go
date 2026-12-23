//go:build parityblood

package bashparity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/bash"
)

func TestMetadataParity(t *testing.T) {
	p := startProbe(t)
	reply := p.call(t, map[string]any{"fn": "definition"})
	if !reply.OK {
		t.Fatalf("definition failed: %s", reply.Error)
	}
	var got struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Annotations string `json:"annotations"`
		InputSchema string `json:"input_schema"`
	}
	if err := json.Unmarshal(reply.Result, &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != bash.Tool.Name || got.Description != bash.Tool.Description || got.InputSchema != string(bash.Tool.InputSchema) {
		t.Fatalf("definition differs\ngo: %+v\nblood: %+v", bash.Tool, got)
	}
	if got.Annotations != "" || len(bash.Tool.Annotations) != 0 {
		t.Fatalf("annotations differ: go=%q blood=%q", bash.Tool.Annotations, got.Annotations)
	}
}

func TestHandlerParityCore(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	cases := []struct {
		name string
		args map[string]any
	}{
		{"echo", map[string]any{"command": "echo hello", "description": "d"}},
		{"soft-failure", map[string]any{"command": "sh -c 'echo out; echo err >&2; exit 7'", "description": "d", "allowFailure": true}},
		{"hard-failure", map[string]any{"command": "sh -c 'exit 7'", "description": "d"}},
		{"bearer-redaction", map[string]any{"command": "echo 'Authorization: Bearer sk-live-abc123xyz789secret'", "description": "d"}},
		{"aws-redaction-off", map[string]any{"command": "echo 'api_key=AKIAIOSFODNN7EXAMPLE'", "description": "d", "redact_secrets": false}},
		{"aws-redaction-on", map[string]any{"command": "echo 'api_key=AKIAIOSFODNN7EXAMPLE'", "description": "d"}},
		{"negative-timeout", map[string]any{"command": "echo hi", "description": "d", "timeout": -1.0}},
		{"oversize-timeout", map[string]any{"command": "echo hi", "description": "d", "timeout": 600001.0}},
		{"string-timeout", map[string]any{"command": "echo hi", "description": "d", "timeout": "abc"}},
		{"zero-timeout", map[string]any{"command": "echo no-timeout-ok", "description": "d", "timeout": 0.0}},
		{"null-timeout", map[string]any{"command": "echo hi", "description": "d", "timeout": nil}},
		{"bool-timeout", map[string]any{"command": "sleep 1; echo hi", "description": "d", "timeout": true}},
		{"object-timeout", map[string]any{"command": "echo hi", "description": "d", "timeout": map[string]any{}}},
		{"array-timeout", map[string]any{"command": "echo hi", "description": "d", "timeout": []any{1.0, 2.0}}},
		{"empty-array-timeout", map[string]any{"command": "echo hi", "description": "d", "timeout": []any{}}},
		{"budgeted-lines", map[string]any{"command": "seq 1 70", "description": "d", "allowFailure": true}},
		{"compact-json", map[string]any{"command": "printf '{\\n  \"a\": 1,\\n  \"b\": 2\\n}'", "description": "d"}},
		{"missing-workdir", map[string]any{"command": "echo hi", "description": "d", "workdir": "nope-does-not-exist"}},
		{"missing-workdir-redacts", map[string]any{"command": "echo 'Authorization: Bearer sk-live-abc123xyz789secret'", "description": "d", "workdir": "nope-does-not-exist"}},
		{"missing-workdir-redact-off", map[string]any{"command": "echo 'Authorization: Bearer sk-live-abc123xyz789secret'", "description": "d", "workdir": "nope-does-not-exist", "redact_secrets": false}},
		{"missing-workdir-allow", map[string]any{"command": "echo hi", "description": "d", "workdir": "nope-does-not-exist", "allowFailure": true}},
		{"missing-workdir-budget", map[string]any{"command": strings.Repeat("echo x; ", 200), "description": "d", "workdir": "nope-does-not-exist"}},
		{"cmd-alias-hint", map[string]any{"cmd": "echo hi", "description": "d"}},
		{"cli-mode", map[string]any{"command": "echo o; echo e >&2; exit 3", "description": "cli", "__cli": true}},
		{"cli-mode-clean", map[string]any{"command": "echo clean", "description": "cli", "__cli": true}},
		{"cli-mode-allow", map[string]any{"command": "echo o; echo e >&2; exit 3", "description": "cli", "__cli": true, "allowFailure": true}},
		{"cli-mode-timeout", map[string]any{"command": "sleep 5", "description": "cli", "__cli": true, "timeout": 25.0}},
		{"mcp-timeout", map[string]any{"command": "sleep 5", "description": "t", "timeout": 25.0}},
		{"signal", map[string]any{"command": "kill -TERM $$", "description": "signal"}},
		{"signal-allow", map[string]any{"command": "kill -TERM $$", "description": "signal", "allowFailure": true}},
		{"whitespace-command", map[string]any{"command": " ", "description": "space", "__cli": true}},
		{"null-command", map[string]any{"command": nil, "description": "d"}},
		{"empty-command", map[string]any{"command": "", "description": "empty", "__cli": true}},
		{"empty-command-allow", map[string]any{"command": "", "description": "empty", "__cli": true, "allowFailure": true}},
		{"empty-command-mcp", map[string]any{"command": "", "description": "empty"}},
		{"whitespace-workdir-cwd", map[string]any{"command": "echo cwd-ok", "description": "d", "workdir": "  "}},
		{"number-workdir-missing", map[string]any{"command": "echo hi", "description": "d", "workdir": 123.0}},
		{"false-workdir", map[string]any{"command": "echo false-workdir-ok", "description": "d", "workdir": false}},
		{"array-workdir", map[string]any{"command": "echo hi", "description": "d", "workdir": []any{}}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			checkHandle(t, p, dir, env, testCase.args)
		})
	}
}

func TestHandlerParityEmptyCommandWithBadWorkdir(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	checkHandle(t, p, dir, env, map[string]any{
		"command":     "",
		"description": "empty",
		"__cli":       true,
		"workdir":     filepath.Join(dir, "missing"),
	})
}

func TestHandlerParityWorkdirPaths(t *testing.T) {
	if os.PathSeparator != '/' {
		t.Skip("POSIX path errors")
	}
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop-b", filepath.Join(dir, "loop-a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop-a", filepath.Join(dir, "loop-b")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sub, filepath.Join(dir, "link-sub")); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	cases := []struct {
		name    string
		workdir string
	}{
		{"relative-missing", "missing-dir"},
		{"absolute-missing", filepath.Join(dir, "missing-abs")},
		{"file-not-dir", "file.txt"},
		{"nested-under-file", "file.txt/child"},
		{"symlink-loop", "loop-a"},
		{"denied", "locked/child"},
		{"symlink-dir", "link-sub"},
		{"empty", ""},
		{"dot", "."},
		{"dotdot", "sub/.."},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			checkHandle(t, p, dir, env, map[string]any{
				"command":     "pwd",
				"description": "d",
				"workdir":     testCase.workdir,
			})
		})
	}
}

func TestShellExitCodeParity(t *testing.T) {
	p := startProbe(t)
	signals := []any{
		nil, "", "SIGTERM", "SIGKILL", "SIGINT", "SIGHUP", "SIGCHLD",
		"SIGUSR1", "SIGUSR2", "SIGSYS", "SIGEMT", "SIGBOGUS", "sigterm",
		"SIGQUIT", "SIGILL", "SIGTRAP", "SIGABRT", "SIGBUS", "SIGFPE",
		"SIGSEGV", "SIGPIPE", "SIGALRM", "SIGCONT", "SIGSTOP", "SIGTSTP",
		"SIGTTIN", "SIGTTOU", "SIGURG", "SIGXCPU", "SIGXFSZ", "SIGVTALRM",
		"SIGPROF", "SIGWINCH", "SIGIO",
	}
	exitCodes := []any{nil, 0, 1, 7, 255, -1}
	timeouts := []bool{false, true}
	for _, timedOut := range timeouts {
		for _, exitCode := range exitCodes {
			for _, signal := range signals {
				req := map[string]any{"fn": "shell_exit_code", "timed_out": timedOut}
				if exitCode != nil {
					req["exit_code"] = exitCode
				}
				if signal != nil {
					req["signal"] = signal
				}
				reply := p.call(t, req)
				if !reply.OK {
					t.Fatalf("probe failed: %s", reply.Error)
				}
				var got int
				if err := json.Unmarshal(reply.Result, &got); err != nil {
					t.Fatal(err)
				}
				result := rt.RunCommandResult{TimedOut: timedOut}
				if exitCode != nil {
					code := int(exitCode.(int))
					result.ExitCode = &code
				}
				if signal != nil {
					s := signal.(string)
					result.Signal = &s
				}
				want := bash.ShellExitCode(result)
				if got != want {
					t.Fatalf("ShellExitCode(timedOut=%v, code=%v, signal=%v) = %d, want %d", timedOut, exitCode, signal, got, want)
				}
			}
		}
	}
}

func TestCliShellParity(t *testing.T) {
	p := startProbe(t)
	shells := []string{"", "/bin/bash", "/bin/zsh", "/usr/bin/fish", "bash", "/bin/sh", "/bin/zsh\n", "/bin/bash -l", "/opt/bash", "/bin/bash/", "/bin/BASH", "zsh"}
	for _, shell := range shells {
		env := processEnv()
		env["SHELL"] = shell
		ctxSpec := ctxJSON("/", env, nil)
		var got string
		reply := p.call(t, map[string]any{"fn": "cli_shell", "ctx": ctxSpec})
		if !reply.OK {
			t.Fatalf("probe failed: %s", reply.Error)
		}
		if err := json.Unmarshal(reply.Result, &got); err != nil {
			t.Fatal(err)
		}
		var want string
		rt.RunWithContext(t.Context(), &rt.CallContext{Cwd: "/", Env: env, ClientID: "local"}, func(ctx context.Context) struct{} {
			want = bash.CliShell(ctx)
			return struct{}{}
		})
		if got != want {
			t.Fatalf("CliShell(SHELL=%q) = %q, want %q", shell, got, want)
		}
	}
	t.Run("background-context", func(t *testing.T) {
		t.Setenv("SHELL", "/bin/zsh")
		probe := startProbe(t, "SHELL=/bin/zsh")
		reply := probe.call(t, map[string]any{"fn": "cli_shell", "ctx": map[string]any{"has_call": false}})
		if !reply.OK {
			t.Fatalf("probe failed: %s", reply.Error)
		}
		var got string
		if err := json.Unmarshal(reply.Result, &got); err != nil {
			t.Fatal(err)
		}
		want := bash.CliShell(context.Background())
		if got != want || got != "/bin/zsh" {
			t.Fatalf("background CliShell = %q, want %q (/bin/zsh)", got, want)
		}
	})
}

func TestFilterShellOutputParity(t *testing.T) {
	p := startProbe(t)
	longLines := make([]string, 600)
	for i := range longLines {
		longLines[i] = "row " + strings.Repeat("x", i%17)
	}
	cases := []struct {
		name string
		req  map[string]any
	}{
		{"passthrough", map[string]any{"command": "git commit -m msg", "stdout": "line1\nline2   \nline3\n"}},
		{"redact-on", map[string]any{"command": "echo x", "stdout": "token=abcdef0123456789abcdef0123456789\n"}},
		{"redact-off", map[string]any{"command": "echo x", "stdout": "token=abcdef0123456789abcdef0123456789\n", "redact": false}},
		{"redact-missing", map[string]any{"command": "echo x", "stdout": "api_key=AKIAIOSFODNN7EXAMPLE\n", "redact": nil}},
		{"stderr-redact", map[string]any{"command": "echo x", "stdout": "", "stderr": "Authorization: Bearer sk-live-abc123xyz789secret\n"}},
		{"stderr-budget", map[string]any{"command": "echo x", "stdout": "ok", "stderr": strings.Repeat("err line\n", 100)}},
		{"verbatim-short", map[string]any{"command": "cat note.txt", "stdout": "a\nb\nc\n"}},
		{"verbatim-500", map[string]any{"command": "cat note.txt", "stdout": strings.Join(longLines[:499], "\n") + "\n"}},
		{"verbatim-501", map[string]any{"command": "cat note.txt", "stdout": strings.Join(longLines[:500], "\n") + "\n"}},
		{"verbatim-600", map[string]any{"command": "cat note.txt", "stdout": strings.Join(longLines[:600], "\n") + "\n"}},
		{"verbatim-no-trailing", map[string]any{"command": "cat note.txt", "stdout": strings.Join(longLines, "\n")}},
		{"verbatim-archive", map[string]any{"command": "cat note.txt", "stdout": strings.Repeat("abcdefghij", 8000) + "\n"}},
		{"verbatim-emoji-lines", map[string]any{"command": "cat note.txt", "stdout": strings.Repeat("héllo 🙂 世界 line\n", 600)}},
		{"compressible-huge-emoji", map[string]any{"command": "seq 1 200", "stdout": strings.Repeat("🙂 accént line with extra payload 0123456789abcdef\n", 400)}},
		{"compressible-single-emoji-line", map[string]any{"command": "echo x", "stdout": strings.Repeat("🙂", 7000)}},
		{"compressible-crlf-budget", map[string]any{"command": "seq 1 200", "stdout": strings.Repeat("row value\r\n", 300)}},
		{"bom-budget", map[string]any{"command": "seq 1 200", "stdout": "\ufeff" + strings.Repeat("line value\n", 300)}},
		{"compressible-repetition", map[string]any{"command": "seq 1 200", "stdout": strings.Repeat("same line\n", 300)}},
		{"compressible-json", map[string]any{"command": "jq .", "stdout": "{\n  \"a\": 1,\n  \"b\": [2, 3]\n}\n"}},
		{"structured-hint", map[string]any{"command": "echo x", "rewritten_command": "git status", "stdout": strings.Repeat("status line\n", 120)}},
		{"crlf", map[string]any{"command": "echo x", "stdout": strings.Repeat("row\r\n", 100)}},
		{"accents-emoji", map[string]any{"command": "echo x", "stdout": strings.Repeat("héllo 🙂 世界\n", 80)}},
		{"bom", map[string]any{"command": "echo x", "stdout": "\ufefffirst\nsecond\n"}},
		{"empty-command", map[string]any{"command": "", "stdout": "hello\n"}},
		{"exit-code-ignored", map[string]any{"command": "echo x", "stdout": "", "exit_code": 7}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			req := map[string]any{"fn": "filter", "ctx": ctxJSON("/", processEnv(), nil)}
			for k, v := range testCase.req {
				req[k] = v
			}
			reply := p.call(t, req)
			if !reply.OK {
				t.Fatalf("probe failed: %s", reply.Error)
			}
			var got struct {
				Stdout string `json:"stdout"`
				Stderr string `json:"stderr"`
			}
			if err := json.Unmarshal(reply.Result, &got); err != nil {
				t.Fatal(err)
			}
			input := bash.ShellOutput{
				Command: testCase.req["command"].(string),
				Stdout:  stringField(testCase.req, "stdout"),
				Stderr:  stringField(testCase.req, "stderr"),
			}
			if v, ok := testCase.req["exit_code"]; ok {
				code := v.(int)
				input.ExitCode = &code
			}
			if v, ok := testCase.req["rewritten_command"]; ok {
				s := v.(string)
				input.RewrittenCommand = &s
			}
			if v, ok := testCase.req["redact"]; ok && v != nil {
				b := v.(bool)
				input.Redact = &b
			}
			call := &rt.CallContext{Cwd: "/", Env: processEnv(), ClientID: "local"}
			var want bash.FilteredShellOutput
			rt.RunWithContext(t.Context(), call, func(ctx context.Context) struct{} {
				want = bash.FilterShellOutput(ctx, input)
				return struct{}{}
			})
			if got.Stdout != want.Stdout || got.Stderr != want.Stderr {
				t.Fatalf("filter differs\ngo stdout=%q stderr=%q\nblood stdout=%q stderr=%q", want.Stdout, want.Stderr, got.Stdout, got.Stderr)
			}
		})
	}
}

func stringField(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}
