//go:build parityblood

package dispatchparity

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestSmokeDispatchParity(t *testing.T) {
	cwd := t.TempDir()
	_ = os.WriteFile(filepath.Join(cwd, "note.txt"), []byte("one\ntwo\n"), 0o600)
	p := newPair(t, cwd, nil)

	for _, profile := range []string{"full", "standard", "", " FULL ", "bogus", "\tFULL\n"} {
		m := map[string]any{"profile": []string{profile}, "has_profile": true}
		m = withProcessEnv(m, standardProcessEnv(nil))
		if _, _, err := p.compareRaw("listed_tools", m, false); err != nil {
			t.Fatal(err)
		}
	}
	// Env-driven profile (no explicit variadic profile argument).
	for _, envProf := range []string{"full", "standard", "", " FULL "} {
		m := withProcessEnv(map[string]any{"profile": []string{}, "has_profile": false}, standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": envProf}))
		if _, _, err := p.compareRaw("listed_tools", m, false); err != nil {
			t.Fatal(err)
		}
		m2 := withProcessEnv(map[string]any{}, standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": envProf}))
		if _, _, err := p.compareRaw("list_tools_for_request", m2, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := p.compareRaw("all_tools", map[string]any{}, false); err != nil {
		t.Fatal(err)
	}

	// Pure helpers smoke
	if _, _, err := p.compareRaw("decode_call_arguments_detailed", map[string]any{
		"raw_hex": hex.EncodeToString([]byte(` {"a":1,"s":"é😀","neg":-0,"exp":1.5} `)),
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.compareRaw("session_id_from_meta", map[string]any{
		"meta": map[string]any{"sessionID": float64(123.5)},
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.compareRaw("zod_arguments_error", map[string]any{"received": "array"}, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.compareRaw("uses_modern_protocol", map[string]any{
		"req_kind": "call_params",
		"meta":     map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"},
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.compareRaw("progress_token_from_call_params", map[string]any{
		"params": map[string]any{"_meta": map[string]any{"progressToken": "tok-1"}},
	}, false); err != nil {
		t.Fatal(err)
	}

	// Real tools through callTool
	calls := []map[string]any{
		{"name": "cave__ls", "args": map[string]any{"path": "."}, "state": "present",
			"partial": map[string]any{"session_id": "s1", "cwd": cwd, "env": map[string]any{}}},
		{"name": "cave__read", "args": map[string]any{"file_path": "note.txt"}, "state": "present",
			"partial": map[string]any{"session_id": "s1", "cwd": cwd, "env": map[string]any{}}},
		{"name": "cave__bash", "args": map[string]any{"command": "printf hi", "description": "smoke"}, "state": "present",
			"partial": map[string]any{"session_id": "s1", "cwd": cwd, "env": map[string]any{"PATH": "/usr/bin:/bin"}}},
		{"name": "cave__nope", "args": map[string]any{}, "state": "present",
			"partial": map[string]any{"session_id": "s1", "cwd": cwd, "env": map[string]any{}}},
		{"name": "cave__ls", "args": nil, "state": "undefined",
			"partial": map[string]any{"session_id": "s1", "cwd": cwd, "env": map[string]any{}}},
	}
	for i, c := range calls {
		m := withProcessEnv(c, standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"}))
		if _, _, err := p.compareRaw("call_tool", m, false); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	t.Logf("smoke compared=%d rawEqual=%d normEqual=%d", p.compared, p.rawEqual, p.normEqual)
}
