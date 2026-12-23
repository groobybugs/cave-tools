//go:build parityblood

package cliui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/types"
)

// demoJSON is the synthetic tool both sides parse.
func demoJSON() map[string]any {
	return toolJSON(types.ToolDefinition{
		Name:        "cave__demo",
		Description: "Demo tool.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"count":{"type":"number"},"flag":{"type":"boolean"}},"required":["name"]}`),
	})
}

func textResultJSON(text string, isError bool) map[string]any {
	return map[string]any{"blocks": []any{map[string]any{"kind": "text", "text": text}}, "isError": isError}
}

// runArgs assembles one `run` request.
func runArgs(argv []string, env map[string]any, tools []any, settings map[string]any) map[string]any {
	fixture := map[string]any{"env": env}
	if tools != nil {
		fixture["tools"] = tools
	}
	if settings != nil {
		fixture["settings"] = settings
	}
	return map[string]any{"argv": argv, "version": "1.2.3", "fixture": fixture}
}

func TestRunBasics(t *testing.T) {
	a := newSandbox(t, "go")
	b := newSandbox(t, "blood")
	repl := replacements(a, b)
	envA, envB := a.env(nil), b.env(nil)
	cases := [][]string{
		{"--version"},
		{"bogus"},
		{"bench"},
		{"daemon", "bogus"},
		{"tool"},
		{"help", "nope"},
		{"nope", "--flag"},
	}
	for _, argv := range cases {
		t.Run(strings.Join(argv, "_"), func(t *testing.T) {
			goResp, err := sharedGo.call(map[string]any{"fn": "run", "args": runArgs(argv, envA, nil, nil)})
			if err != nil {
				t.Fatalf("go: %v", err)
			}
			bloodResp, err := sharedBlood.call(map[string]any{"fn": "run", "args": runArgs(argv, envB, nil, nil)})
			if err != nil {
				t.Fatalf("blood: %v", err)
			}
			bloodResp.Result = []byte(acceptVersionName(t, argv, string(bloodResp.Result)))
			compareResults(t, goResp, bloodResp, repl)
		})
	}
}

func TestRunHelpWithRegistry(t *testing.T) {
	a := newSandbox(t, "go")
	b := newSandbox(t, "blood")
	repl := replacements(a, b)
	tools := fullRegistry()
	for _, argv := range [][]string{{"help"}, {"help", "read"}, {"help", "bash"}, {"read", "--help"}} {
		t.Run(strings.Join(argv, "_"), func(t *testing.T) {
			goResp, err := sharedGo.call(map[string]any{"fn": "run", "args": runArgs(argv, a.env(nil), toolListJSON(tools), nil)})
			if err != nil {
				t.Fatalf("go: %v", err)
			}
			bloodResp, err := sharedBlood.call(map[string]any{"fn": "run", "args": runArgs(argv, b.env(nil), toolListJSON(tools), nil)})
			if err != nil {
				t.Fatalf("blood: %v", err)
			}
			compareResults(t, goResp, bloodResp, repl)
		})
	}
}

func TestRunMCPUnlinked(t *testing.T) {
	for _, argv := range [][]string{{"mcp"}, {}} {
		a := newSandbox(t, "go")
		b := newSandbox(t, "blood")
		goResp, err := sharedGo.call(map[string]any{"fn": "run", "args": runArgs(argv, a.env(nil), nil, map[string]any{"unlinked": true})})
		if err != nil {
			t.Fatalf("go: %v", err)
		}
		bloodResp, err := sharedBlood.call(map[string]any{"fn": "run", "args": runArgs(argv, b.env(nil), nil, map[string]any{"start_server_error": "server runtime not linked"})})
		if err != nil {
			t.Fatalf("blood: %v", err)
		}
		compareResults(t, goResp, bloodResp, replacements(a, b))
	}
}

func TestRunToolCommand(t *testing.T) {
	a := newSandbox(t, "go")
	b := newSandbox(t, "blood")
	repl := replacements(a, b)
	tools := []any{demoJSON()}
	cases := []struct {
		name     string
		argv     []string
		settings map[string]any
	}{
		{"text", []string{"demo", "x"}, map[string]any{"call_result": textResultJSON("ok", false)}},
		{"positional-coercion", []string{"demo", "x", "--count", "0x2", "--flag"}, map[string]any{"call_result": textResultJSON("ok", false)}},
		{"error-result", []string{"demo", "x"}, map[string]any{"call_result": textResultJSON("bad", true)}},
		{"cli-meta", []string{"demo", "x"}, map[string]any{"call_result": map[string]any{
			"blocks": []any{map[string]any{"kind": "text", "text": "out"}},
			"meta":   map[string]any{"caveCli": map[string]any{"exitCode": 7, "stderr": "err"}},
		}}},
		{"cli-meta-newline", []string{"demo", "x"}, map[string]any{"call_result": map[string]any{
			"blocks": []any{map[string]any{"kind": "text", "text": "out"}},
			"meta":   map[string]any{"caveCli": map[string]any{"exitCode": 0, "stderr": "err\n"}},
		}}},
		{"call-error", []string{"demo", "x"}, map[string]any{"call_error": "boom"}},
		{"unknown-flag", []string{"demo", "x", "--bogus"}, nil},
		{"missing-required", []string{"demo"}, nil},
		{"help", []string{"demo", "--help"}, nil},
		{"daemon", []string{"demo", "x", "--session", "s9"}, map[string]any{
			"daemon_enabled": true,
			"daemon_outcome": map[string]any{"sent": true, "result": textResultJSON("remote", false)},
		}},
		{"daemon-fallback", []string{"demo", "x"}, map[string]any{
			"daemon_enabled": true,
			"daemon_outcome": map[string]any{"sent": false},
			"call_result":    textResultJSON("local", false),
		}},
		{"daemon-error", []string{"demo", "x"}, map[string]any{
			"daemon_enabled": true,
			"daemon_error":   "daemon down",
		}},
		{"session", []string{"demo", "x", "--session", "s1"}, map[string]any{"call_result": textResultJSON("ok", false)}},
		{"stdin-value", []string{"demo", "-"}, map[string]any{"call_result": textResultJSON("ok", false)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goResp, err := sharedGo.call(map[string]any{"fn": "tool_run", "args": map[string]any{
				"short": "demo", "argv": tc.argv[1:], "stdin": "from stdin", "fixture": map[string]any{"env": a.env(nil), "tools": tools, "settings": tc.settings},
			}})
			if err != nil {
				t.Fatalf("go: %v", err)
			}
			bloodResp, err := sharedBlood.call(map[string]any{"fn": "tool_run", "args": map[string]any{
				"short": "demo", "argv": tc.argv[1:], "stdin": "from stdin", "fixture": map[string]any{"env": b.env(nil), "tools": tools, "settings": tc.settings},
			}})
			if err != nil {
				t.Fatalf("blood: %v", err)
			}
			compareResults(t, goResp, bloodResp, repl)
		})
	}
}

func TestRunRaw(t *testing.T) {
	a := newSandbox(t, "go")
	b := newSandbox(t, "blood")
	repl := replacements(a, b)
	cases := []struct {
		name  string
		argv  []string
		shell string
	}{
		{"usage", []string{}, "/bin/sh"},
		{"true", []string{"true"}, "/bin/sh"},
		{"exit7", []string{"exit 7"}, "/bin/sh"},
		{"signal", []string{"kill -TERM $$"}, "/bin/sh"},
		{"missing-shell", []string{"true"}, "/nonexistent/bash"},
		{"dash-dash", []string{"--", "true"}, "/bin/sh"},
		{"multi-arg", []string{"true", "a b"}, "/bin/sh"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goResp, err := sharedGo.call(map[string]any{"fn": "raw_run", "args": map[string]any{
				"argv": tc.argv, "fixture": map[string]any{"env": a.env(map[string]string{"SHELL": tc.shell})},
			}})
			if err != nil {
				t.Fatalf("go: %v", err)
			}
			bloodResp, err := sharedBlood.call(map[string]any{"fn": "raw_run", "args": map[string]any{
				"argv": tc.argv, "fixture": map[string]any{"env": b.env(map[string]string{"SHELL": tc.shell}), "settings": map[string]any{"shell": tc.shell}},
			}})
			if err != nil {
				t.Fatalf("blood: %v", err)
			}
			compareResults(t, goResp, bloodResp, repl)
		})
	}
}

func TestRunFilter(t *testing.T) {
	a := newSandbox(t, "go")
	b := newSandbox(t, "blood")
	repl := replacements(a, b)
	cases := []struct {
		name  string
		argv  []string
		stdin string
	}{
		{"invalid-json", []string{"--json"}, "not json"},
		{"missing-fields", []string{"--json"}, `{"stdout":"x"}`},
		{"not-an-object", []string{"--json"}, `[]`},
		{"json-flag-required", []string{}, `{}`},
		{"unexpected-arg", []string{"--json", "x"}, `{}`},
		{"session-without-value", []string{"--json", "--session"}, `{}`},
		{"exit-code-not-a-number", []string{"--json"}, `{"command":"x","stdout":"y","exitCode":"z"}`},
		{"simple", []string{"--json", "--session", "s1"}, `{"command":"echo hi","stdout":"hi\n","stderr":"","exitCode":0}`},
		{"stderr-only", []string{"--json"}, `{"command":"x","stdout":"","stderr":"boom\n"}`},
		{"empty-stdout", []string{"--json"}, `{"command":"x","stdout":""}`},
		{"duplicate-keys", []string{"--json"}, `{"command":"a","command":"b","stdout":"s"}`},
		{"bom", []string{"--json"}, "\ufeff{\"command\":\"x\",\"stdout\":\"y\"}"},
		{"crlf", []string{"--json"}, "{\"command\":\"x\",\"stdout\":\"a\\r\\nb\",\"stderr\":\"c\\r\\n\"}"},
		{"emoji", []string{"--json"}, `{"command":"é😀","stdout":"hé😀\n","stderr":""}`},
		{"exit-plus-inf", []string{"--json"}, `{"command":"x","stdout":"y","exitCode":1e400}`},
		{"exit-negative", []string{"--json"}, `{"command":"x","stdout":"y","exitCode":-3}`},
		{"exit-huge", []string{"--json"}, `{"command":"x","stdout":"y","exitCode":1e30}`},
		{"nul-in-string", []string{"--json"}, "{\"command\":\"x\",\"stdout\":\"a\\u0000b\"}"},
		{"u2028", []string{"--json"}, "{\"command\":\"x\",\"stdout\":\"a\u2028b\u2029c\"}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goResp, err := sharedGo.call(map[string]any{"fn": "filter_run", "args": map[string]any{
				"argv": tc.argv, "stdin": tc.stdin, "fixture": map[string]any{"env": a.env(nil)},
			}})
			if err != nil {
				t.Fatalf("go: %v", err)
			}
			bloodResp, err := sharedBlood.call(map[string]any{"fn": "filter_run", "args": map[string]any{
				"argv": tc.argv, "stdin": tc.stdin, "fixture": map[string]any{"env": b.env(nil)},
			}})
			if err != nil {
				t.Fatalf("blood: %v", err)
			}
			compareResults(t, goResp, bloodResp, repl)
		})
	}
}

func TestRunInit(t *testing.T) {
	a := newSandbox(t, "go")
	b := newSandbox(t, "blood")
	dirA := filepath.Join(a.root, "work")
	dirB := filepath.Join(b.root, "work")
	for _, dir := range []string{dirA, dirB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	goResp, err := sharedGo.call(map[string]any{"fn": "init_in", "args": map[string]any{"dir": dirA}})
	if err != nil {
		t.Fatalf("go: %v", err)
	}
	bloodResp, err := sharedBlood.call(map[string]any{"fn": "init_in", "args": map[string]any{"dir": dirB}})
	if err != nil {
		t.Fatalf("blood: %v", err)
	}
	compareResults(t, goResp, bloodResp, replacements(a, b))
	// Existing files are left untouched.
	goResp, err = sharedGo.call(map[string]any{"fn": "init_in", "args": map[string]any{"dir": dirA}})
	if err != nil {
		t.Fatalf("go: %v", err)
	}
	bloodResp, err = sharedBlood.call(map[string]any{"fn": "init_in", "args": map[string]any{"dir": dirB}})
	if err != nil {
		t.Fatalf("blood: %v", err)
	}
	compareResults(t, goResp, bloodResp, replacements(a, b))
}

func TestRunBins(t *testing.T) {
	a := newSandbox(t, "go")
	b := newSandbox(t, "blood")
	for _, s := range []*sandbox{a, b} {
		for _, name := range []string{"rg", "fd"} {
			path := filepath.Join(s.bin, name)
			if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	envA := a.env(nil)
	envA["CAVE_TOOLS_SEARCH"] = "external"
	envB := b.env(nil)
	envB["CAVE_TOOLS_SEARCH"] = "external"
	goResp, err := sharedGo.call(map[string]any{"fn": "bins_run", "args": map[string]any{"fixture": map[string]any{"env": envA}}})
	if err != nil {
		t.Fatalf("go: %v", err)
	}
	bloodResp, err := sharedBlood.call(map[string]any{"fn": "bins_run", "args": map[string]any{"fixture": map[string]any{"env": envB}}})
	if err != nil {
		t.Fatalf("blood: %v", err)
	}
	compareResults(t, goResp, bloodResp, replacements(a, b))
}

func TestRunJobs(t *testing.T) {
	// One sandbox pair for every case: the CLI processes cache their SQLite
	// connection, so a new data dir per subtest would never be opened.
	a := newSandbox(t, "go")
	b := newSandbox(t, "blood")
	logA := filepath.Join(a.root, "job.log")
	logB := filepath.Join(b.root, "job.log")
	for _, path := range []string{logA, logB} {
		if err := os.WriteFile(path, []byte("a\nb\nc"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	seed := func(logPath string) []any {
		return []any{
			map[string]any{"jobId": "jobfmt1", "pid": 4242, "sessionId": "s", "command": "echo   token=ghp_abcdefghijklmnopqrstuvwxyz0123456789\n  next", "startedAt": 1700000000000, "endedAt": 1700000002000, "exitCode": 3, "state": "exited", "logPath": logPath},
			map[string]any{"jobId": "joblog1", "pid": 1, "sessionId": "s", "command": "x", "startedAt": 1700000001000, "endedAt": 1700000002000, "state": "exited", "logPath": logPath},
			map[string]any{"jobId": "joblong1", "pid": 2, "sessionId": "s", "command": "echo 😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀", "startedAt": 1700000002000, "endedAt": 1700000003000, "state": "exited", "logPath": logPath},
		}
	}
	cases := [][]string{
		{"log", "joblog1", "2"},
		{"log", "joblog1"},
		{"log", "joblog1", "0"},
		{"log", "joblog1", "abc"},
		{"log", "joblog1", "2.7"},
		{"log", "joblog1", "1e2"},
		{"log", "joblog1", "-3"},
		{"log", "joblog1", "0x2"},
		{"kill", "jobfmt1"},
		{"kill", "nope"},
		{"log", "nope"},
		{"kill"},
		{"log"},
		{},
	}
	for _, argv := range cases {
		t.Run(strings.Join(argv, "_")+"_"+fmt.Sprint(len(argv)), func(t *testing.T) {
			goResp, err := sharedGo.call(map[string]any{"fn": "jobs_run", "args": map[string]any{
				"argv": argv, "clearJobs": true, "seedJobs": seed(logA), "fixture": map[string]any{"env": a.env(nil)},
			}})
			if err != nil {
				t.Fatalf("go: %v", err)
			}
			bloodResp, err := sharedBlood.call(map[string]any{"fn": "jobs_run", "args": map[string]any{
				"argv": argv, "clearJobs": true, "seedJobs": seed(logB), "fixture": map[string]any{"env": b.env(nil)},
			}})
			if err != nil {
				t.Fatalf("blood: %v", err)
			}
			compareResults(t, goResp, bloodResp, replacements(a, b))
		})
	}
}

// compareResults compares two already-issued responses with normalization.
func compareResults(t *testing.T, goResp, bloodResp bridgeResp, repl map[string]string) {
	t.Helper()
	if goResp.OK != bloodResp.OK || goResp.Error != bloodResp.Error {
		t.Fatalf("envelope differs:\n go:    ok=%v err=%q\n blood: ok=%v err=%q", goResp.OK, goResp.Error, bloodResp.OK, bloodResp.Error)
	}
	if !goResp.OK {
		return
	}
	gotGo := normalize(canonical(t, goResp.Result), repl)
	gotBlood := normalize(canonical(t, bloodResp.Result), repl)

	encodedGo, _ := json.Marshal(gotGo)
	encodedBlood, _ := json.Marshal(gotBlood)
	if string(encodedGo) != string(encodedBlood) {
		t.Fatalf("result differs:\n go:    %s\n blood: %s", encodedGo, encodedBlood)
	}
}
