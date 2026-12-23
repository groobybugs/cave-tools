//go:build parityblood

package dispatchparity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func dispatchDefaultCall(t *testing.T, p *pair, name string, args map[string]any, pe map[string]string) (string, bool) {
	t.Helper()
	req := withProcessEnv(map[string]any{
		"name":    name,
		"args":    args,
		"state":   "present",
		"partial": map[string]any{"session_id": "default", "cwd": "<CWD>", "env": map[string]any{}},
		"variant": "main",
	}, pe)
	raw, err := p.bloodP.call("call_tool", substituteTokens(req, p.bloodEnv).(map[string]any))
	if err != nil {
		t.Fatalf("blood call_tool %s: %v", name, err)
	}
	var outer struct {
		OK     bool `json:"ok"`
		Result struct {
			Wire string `json:"wire"`
			Err  string `json:"error"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &outer); err != nil || !outer.OK {
		t.Fatalf("decode blood response %s: %v raw=%s", name, err, raw)
	}
	if outer.Result.Err != "" {
		t.Fatalf("%s call error: %s", name, outer.Result.Err)
	}
	var wire struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal([]byte(outer.Result.Wire), &wire); err != nil || len(wire.Content) == 0 {
		t.Fatalf("decode wire %s: %v wire=%s", name, err, outer.Result.Wire)
	}
	return wire.Content[0].Text, wire.IsError
}

// TestDefaultBuiltinDispatch covers default-mode tool calls with no external
// rg/fd on PATH: built-in grep/find and status's single search line.
func TestDefaultBuiltinDispatch(t *testing.T) {
	cwd := t.TempDir()
	_ = os.MkdirAll(filepath.Join(cwd, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("alpha\nneedle here\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "sub", "b.md"), []byte("markdown needle\n"), 0o600)
	p := newPair(t, cwd, map[string]string{"CAVE_TOOLS_SEARCH": "", "CAVE_TOOLS_PROFILE": "full"})
	pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full", "PATH": "", "CAVE_TOOLS_SEARCH": ""})

	text, isErr := dispatchDefaultCall(t, p, "cave__grep", map[string]any{"pattern": "needle", "path": "a.txt"}, pe)
	if isErr || text != "a.txt:2: needle here" {
		t.Fatalf("default grep = isErr=%v text=%q", isErr, text)
	}
	text, isErr = dispatchDefaultCall(t, p, "cave__find", map[string]any{"pattern": "*.md", "path": "."}, pe)
	if isErr || text != "sub/b.md" {
		t.Fatalf("default find = isErr=%v text=%q", isErr, text)
	}
	text, isErr = dispatchDefaultCall(t, p, "cave__status", map[string]any{}, pe)
	if isErr {
		t.Fatalf("default status error: %s", text)
	}
	if got := strings.Count(text, "search: built-in search in use (rg: bgrep, fd: bfd)"); got != 1 {
		t.Fatalf("default status built-in line count = %d\n%s", got, text)
	}
}
