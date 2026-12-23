//go:build parityblood

package dispatchparity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

var allSeventeenNames = []string{
	"cave__read", "cave__bash", "cave__bash_start", "cave__bash_status",
	"cave__bash_stop", "cave__grep", "cave__find", "cave__ls",
	"cave__write", "cave__invalidate", "cave__edit", "cave__apply_patch",
	"cave__websearch", "cave__webfetch", "cave__compress", "cave__status",
	"cave__configure",
}

func TestToolListOrderAndSchemasExactBytes(t *testing.T) {
	p := newPair(t, "", nil)

	if _, _, err := p.compareRaw("tool_names", map[string]any{}, false); err != nil {
		t.Fatal(err)
	}
	// Pin ToolNames order explicitly on the test side too (TestToolListOrder).
	tnLine, err := p.goP.call("tool_names", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var tnResp struct {
		Result []string `json:"result"`
	}
	_ = json.Unmarshal([]byte(tnLine), &tnResp)
	for i, name := range allSeventeenNames {
		if tnResp.Result[i] != name {
			t.Fatalf("ToolNames[%d] = %q, want %q", i, tnResp.Result[i], name)
		}
	}
	if _, _, err := p.compareRaw("all_tools", map[string]any{}, false); err != nil {
		t.Fatal(err)
	}

	explicitProfiles := []string{
		"full", "standard", "", "bogus", " FULL ", "\tFULL\r\n",
		"FULL\u00a0", "\uFEFFfull\uFEFF", "\u0085full\u0085",
		" Standard ", "Full", "fUlL", "ful", "fullx",
	}
	for _, prof := range explicitProfiles {
		for _, envProf := range []string{"", "standard"} {
			m := withProcessEnv(map[string]any{
				"profile":     []string{prof},
				"has_profile": true,
			}, standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": envProf}))
			if _, _, err := p.compareRaw("listed_tools", m, false); err != nil {
				t.Fatalf("profile %q env %q: %v", prof, envProf, err)
			}
		}
	}
	// Variadic profile[0] wins and variadic empty uses env.
	mMulti := withProcessEnv(map[string]any{
		"profile":     []string{"standard", "full"},
		"has_profile": true,
	}, standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"}))
	if _, _, err := p.compareRaw("listed_tools", mMulti, false); err != nil {
		t.Fatal(err)
	}
	for _, envProf := range []string{"full", "standard", "", " FULL ", "bogus"} {
		pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": envProf})
		m1 := withProcessEnv(map[string]any{"profile": []string{}, "has_profile": false}, pe)
		if _, _, err := p.compareRaw("listed_tools", m1, false); err != nil {
			t.Fatal(err)
		}
		m2 := withProcessEnv(map[string]any{}, pe)
		if _, _, err := p.compareRaw("list_tools_for_request", m2, false); err != nil {
			t.Fatal(err)
		}
	}

	// LoadTool / IsToolName for all 17 + non-own / malformed names.
	lookupNames := append([]string{}, allSeventeenNames...)
	lookupNames = append(lookupNames, "toString", "__proto__", "constructor", "hasOwnProperty",
		"cave__nope", "", "CAVE__READ", " cave__read", "cave__read ", "cave__read\ncave__bash", "cavé__read", "😀")
	for _, name := range lookupNames {
		if _, _, err := p.compareRaw("is_tool_name", map[string]any{"name": name}, false); err != nil {
			t.Fatalf("is_tool_name %q: %v", name, err)
		}
		if _, _, err := p.compareRaw("load_tool", map[string]any{"name": name}, false); err != nil {
			t.Fatalf("load_tool %q: %v", name, err)
		}
	}

	// schema_property_names on every real schema and adversarial schemas.
	allLine, err := p.goP.call("all_tools", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var allResp struct {
		Result []struct {
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(allLine), &allResp); err != nil {
		t.Fatal(err)
	}
	schemas := []string{
		"", " ", "null", "[]", `"x"`, "1", "true", "{", "{bad",
		`{"type":"object"}`,
		`{"type":"object","properties":null}`,
		`{"type":"object","properties":{}}`,
		`{"type":"object","properties":[]}`,
		`{"type":"object","properties":"ab"}`,
		`{"type":"object","properties":{"b":1,"a":2,"é":3,"😀":{"type":"string"},"0":1,"10":1,"2":1}}`,
		`{"properties":{"x":1},"properties":{"y":2}}`,
		`{"properties":{"a":1,"a":2,"b":3}}`,
	}
	for _, tdef := range allResp.Result {
		schemas = append(schemas, string(tdef.InputSchema))
	}
	for _, s := range schemas {
		if _, _, err := p.compareRaw("schema_property_names", map[string]any{"schema": s}, false); err != nil {
			t.Fatalf("schema_property_names(%q): %v", truncStr(s, 120), err)
		}
	}
}

func baseArgsForTool(name, cwd string) map[string]any {
	switch name {
	case "cave__read":
		return map[string]any{"file_path": "note.txt"}
	case "cave__bash":
		return map[string]any{"command": "printf '%s' \"$CAVE_TOOLS_TEST_ENV\"", "description": "env probe"}
	case "cave__bash_start":
		// Non-spawning invalid/missing variants only in exact matrix; valid spawn tested with jobId tokens.
		return map[string]any{"description": "missing command"}
	case "cave__bash_status":
		return map[string]any{"jobId": "nonexistent-job-id-12345"}
	case "cave__bash_stop":
		return map[string]any{"jobId": "nonexistent-job-id-12345"}
	case "cave__grep":
		return map[string]any{"pattern": "needle", "path": "."}
	case "cave__find":
		return map[string]any{"pattern": "*.txt", "path": "."}
	case "cave__ls":
		return map[string]any{"path": "."}
	case "cave__write":
		return map[string]any{"file_path": "w-out.txt", "content": "héllo 😀\nsecond\r\n"}
	case "cave__invalidate":
		return map[string]any{"file_paths": []any{"note.txt", "", "/abs/b.txt", nil}}
	case "cave__edit":
		return map[string]any{"file_path": "edit-target.txt", "old_string": "alpha", "new_string": "beta"}
	case "cave__apply_patch":
		return map[string]any{"patchText": "*** Begin Patch\n*** Update File: patch-me.txt\n@@\n-old line\n+new line\n*** End Patch"}
	case "cave__websearch":
		return map[string]any{"query": ""} // pre-budget validation error (never internet/budget)
	case "cave__webfetch":
		return map[string]any{"url": "http://127.0.0.1:1/unused-local-closed-port"}
	case "cave__compress":
		return map[string]any{"text": "line1\nline2\nline3\n", "structured": false}
	case "cave__status":
		return map[string]any{}
	case "cave__configure":
		return map[string]any{"action": "reset_stats"}
	}
	return map[string]any{}
}

func extraArgVariantsForTool(name string) []any {
	switch name {
	case "cave__read":
		return []any{
			map[string]any{"file_path": nil},
			map[string]any{"file_path": 123},
			map[string]any{"file_path": ""},
			map[string]any{"file_path": ""},
			map[string]any{"path": "note.txt"},
			map[string]any{"file_path": "missing-\U0001F600.txt"},
			map[string]any{"file_path": "note.txt", "offset": json.RawMessage("1e400")},
			map[string]any{"file_path": "note.txt", "force": true, "limit": json.RawMessage("1e400")},
			map[string]any{"file_path": "note.txt", "offset": -3, "limit": "abc", "unknownArg": true},
			map[string]any{"file_path": "note.txt", "mode": "invalid-mode", "line_numbers": true},
			map[string]any{"file_path": "unicode.txt", "line_numbers": true, "mode": "signatures"},
		}
	case "cave__bash":
		return []any{
			map[string]any{"command": nil, "description": "x"},
			map[string]any{"command": 42, "description": "x"},
			map[string]any{"cmd": "printf hi", "description": "alias"},
			map[string]any{"command": "exit 7", "description": "nonzero"},
			map[string]any{"command": "printf '%s' \"$CAVE_TOOLS_TEST_ENV\"", "description": "env"},
			map[string]any{"command": "printf 'a\\nb\\n'", "description": "out", "workdir": "sub"},
			map[string]any{"command": "printf hi", "description": 123, "timeout": "bad", "allowFailure": "yes"},
		}
	case "cave__bash_start":
		return []any{
			map[string]any{"command": 123, "description": "x"},
			map[string]any{"command": nil},
			map[string]any{"cmd": "true", "description": "x"},
		}
	case "cave__bash_status":
		return []any{
			map[string]any{},
			map[string]any{"jobId": 123},
			map[string]any{"jobId": nil},
			map[string]any{"wait": "bad", "tail_lines": -1, "cursor": -2},
		}
	case "cave__bash_stop":
		return []any{
			map[string]any{},
			map[string]any{"jobId": 99},
			map[string]any{"jobId": "nonexistent-job-id-12345", "signal": "BADSIG"},
		}
	case "cave__grep":
		return []any{
			map[string]any{},
			map[string]any{"pattern": "["},
			map[string]any{"pattern": "needle", "path": 123},
			map[string]any{"pattern": "NEEDLE", "ignoreCase": true, "literal": true, "path": "sub"},
			map[string]any{"pattern": "é😀", "context": 1},
		}
	case "cave__find":
		return []any{
			map[string]any{},
			map[string]any{"pattern": 123},
			map[string]any{"pattern": "*.txt", "path": "sub", "limit": 2},
			map[string]any{"pattern": "*", "hidden": true},
		}
	case "cave__ls":
		return []any{
			map[string]any{},
			map[string]any{"path": nil},
			map[string]any{"path": 123},
			map[string]any{"path": "sub", "limit": 2, "offset": 1},
			map[string]any{"path": "does-not-exist-dir"},
			map[string]any{"path": "<CWD>"},
		}
	case "cave__write":
		return []any{
			map[string]any{},
			map[string]any{"file_path": nil},
			map[string]any{"file_path": "w2.txt", "truncate": true},
			map[string]any{"file_path": "w3.txt", "content": 42},
			map[string]any{"path": "w4.txt", "content": "x"},
		}
	case "cave__invalidate":
		return []any{
			map[string]any{},
			map[string]any{"file_paths": nil},
			map[string]any{"file_paths": "note.txt"},
			map[string]any{"file_paths": []any{"a.txt", "", nil, 5}},
		}
	case "cave__edit":
		return []any{
			map[string]any{},
			map[string]any{"path": "edit-target.txt", "old_string": "alpha", "new_string": "z"},
			map[string]any{"file_path": "edit-target.txt", "old_string": "alpha", "new_string": "beta", "edits": []any{map[string]any{"old_string": "a", "new_string": "b"}}},
			map[string]any{"file_path": "edit-target.txt", "edits": "not-array"},
			map[string]any{"file_path": "edit-target.txt", "edits": []any{"bad-item", nil, map[string]any{"file_path": "rel2.txt", "start_line": 1, "end_line": 1, "content": "x"}}},
			map[string]any{"file_path": "edit-target.txt", "start_line": 1, "end_line": 1, "content": "gamma"},
			map[string]any{"file_path": "edit-target.txt", "start_line": 1, "end_line": 1, "insert_before": 2},
			map[string]any{"file_path": "edit-target.txt", "delete": true, "start_line": 1, "end_line": 1},
			map[string]any{"file_path": "edit-target.txt", "old_string": "alpha", "new_string": "x", "expected_hash": "deadbeefdeadbeef"},
			map[string]any{"file_path": "edit-target.txt", "start_line": 1, "end_line": 1, "content": "x", "expected_range_checksum": "1-1:deadbeef"},
			map[string]any{"file_path": 123},
		}
	case "cave__apply_patch":
		return []any{
			map[string]any{},
			map[string]any{"patchText": 123},
			map[string]any{"patchText": "not a patch"},
			map[string]any{"patchText": "*** Begin Patch\n*** Add File: added.txt\n+hello\n*** End Patch"},
		}
	case "cave__websearch":
		return []any{
			map[string]any{},
			map[string]any{"query": nil},
			map[string]any{"provider": "exa"},
			map[string]any{"query": ""},
		}
	case "cave__webfetch":
		return []any{
			map[string]any{},
			map[string]any{"url": "not-a-valid-url-scheme"},
			map[string]any{"url": "http://127.0.0.1:1/", "format": "bogus-format"},
		}
	case "cave__compress":
		return []any{
			map[string]any{"text": "a\nb\nc\n"},
			map[string]any{"text": 123},
			map[string]any{"text": nil},
			map[string]any{"action": "expand", "archive_id": "missing-archive-id"},
			map[string]any{"action": "expand"},
		}
	case "cave__status":
		return []any{
			map[string]any{"unknown": 1},
		}
	case "cave__configure":
		return []any{
			map[string]any{},
			map[string]any{"action": "unknown-action"},
			map[string]any{"action": "set_budget", "tool_name": "bash", "max_lines": 10, "head_lines": 3, "tail_lines": 3, "max_chars": 50},
		}
	}
	return nil
}

func TestCallToolArgumentMatrixAllTools(t *testing.T) {
	for _, profile := range []string{"full", "standard"} {
		t.Run("profile_"+profile, func(t *testing.T) {
			cwd := t.TempDir()
			mkFixtures := func() {
				_ = os.MkdirAll(filepath.Join(cwd, "sub"), 0o755)
				_ = os.WriteFile(filepath.Join(cwd, "note.txt"), []byte("one\ntwo\nneedle\n"), 0o600)
				_ = os.WriteFile(filepath.Join(cwd, "unicode.txt"), []byte("é😀\r\nneedle two\n"), 0o600)
				_ = os.WriteFile(filepath.Join(cwd, "edit-target.txt"), []byte("alpha\nsecond\nthird\n"), 0o600)
				_ = os.WriteFile(filepath.Join(cwd, "patch-me.txt"), []byte("old line\ncontext\n"), 0o600)
				_ = os.WriteFile(filepath.Join(cwd, "sub", "a.txt"), []byte("needle in sub\n"), 0o600)
				_ = os.WriteFile(filepath.Join(cwd, ".hidden"), []byte("h\n"), 0o600)
			}
			mkFixtures()
			pe := standardProcessEnv(map[string]string{
				"CAVE_TOOLS_PROFILE":  profile,
				"CAVE_TOOLS_TEST_ENV": "process-value",
			})

			// Build batches of calls per tool and state, using a FRESH pair per batch
			// so in-memory stats and error log start identical and compare cleanly.
			type batchItem struct {
				args map[string]any
			}
			batches := []struct {
				label string
				items []batchItem
			}{}

			for _, name := range allSeventeenNames {
				if name == "cave__bash_start" {
					continue // covered by TestBashStartArgumentParity with jobId/pid normalization
				}
				var batch []map[string]any
				states := []string{"present", "undefined", "null"}
				for _, st := range states {
					for _, variant := range []string{"main", "go", "default"} {
						if variant == "default" && st != "present" {
							// CallTool derives state from nil map itself; still exercise args nil with CallTool below.
							continue
						}
						m := map[string]any{
							"name":        name,
							"args":        baseArgsForTool(name, cwd),
							"state":       st,
							"variant":     variant,
							"partial":     map[string]any{"session_id": "s1", "cwd": cwd, "env": map[string]any{}},
							"process_env": pe,
						}
						if variant == "default" {
							m["variant"] = "default"
						}
						batch = append(batch, m)
					}
				}
				// explicit present with nil args
				batch = append(batch, map[string]any{
					"name": name, "args": nil, "state": "present", "variant": "main",
					"partial": map[string]any{"session_id": "s1", "cwd": cwd, "env": map[string]any{}}, "process_env": pe,
				})
				for _, extra := range extraArgVariantsForTool(name) {
					batch = append(batch, map[string]any{
						"name": name, "args": extra, "state": "present", "variant": "main",
						"partial": map[string]any{"session_id": "s1", "cwd": cwd, "env": map[string]any{}}, "process_env": pe,
					})
				}
				// Convert batch into items and run via fresh pair per chunk to isolate stats/error logs.
				items := make([]batchItem, 0, len(batch))
				for _, b := range batch {
					items = append(items, batchItem{args: b})
				}
				batches = append(batches, struct {
					label string
					items []batchItem
				}{label: name, items: items})
			}

			for _, b := range batches {
				// Fresh pair per tool so file mutations and error logs/stats are compared cleanly.
				bcwd := filepath.Join(cwd, "run-"+b.label)
				_ = os.MkdirAll(bcwd, 0o755)
				// Mirror fixture files into bcwd (fresh isolated cwd per tool).
				for _, fn := range []string{"note.txt", "unicode.txt", "edit-target.txt", "patch-me.txt", ".hidden"} {
					data, _ := os.ReadFile(filepath.Join(cwd, fn))
					_ = os.WriteFile(filepath.Join(bcwd, fn), data, 0o600)
				}
				_ = os.MkdirAll(filepath.Join(bcwd, "sub"), 0o755)
				subData, _ := os.ReadFile(filepath.Join(cwd, "sub", "a.txt"))
				_ = os.WriteFile(filepath.Join(bcwd, "sub", "a.txt"), subData, 0o600)

				pair := newPair(t, bcwd, nil)
				var steps []seqStep
				for i, it := range b.items {
					// Rewrite cwd in partial to bcwd.
					a := deepCopyMap(it.args)
					pm := a["partial"].(map[string]any)
					pm["cwd"] = bcwd
					steps = append(steps, seqStep{
						name: fmt.Sprintf("%s-%d", b.label, i),
						fn:   "call_tool",
						args: a,
					})
				}
				statsArgs := withProcessEnv(map[string]any{
					"pids":            []any{},
					"include_local":   true,
					"include_db_rows": true,
				}, pe)
				errLogArgs := withProcessEnv(map[string]any{}, pe)
				if err := pair.compareSequence(b.label, steps, statsArgs, errLogArgs, true); err != nil {
					t.Fatalf("profile %s tool batch %s: %v", profile, b.label, err)
				}
			}
		})
	}
}

func TestCallToolSessionCwdEnvAndPartialDefaults(t *testing.T) {
	cwd := t.TempDir()
	_ = os.MkdirAll(filepath.Join(cwd, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(cwd, "shared.txt"), []byte("one\ntwo\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "sub", "inner.txt"), []byte("inner\n"), 0o600)

	p := newPair(t, cwd, map[string]string{"CAVE_TOOLS_TEST_ENV": "proc-default"})
	pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_TEST_ENV": "process-value", "CAVE_TOOLS_MODE": "full"})

	partials := []map[string]any{
		{"is_nil": true},
		{"session_id": "s", "cwd": "", "env_is_nil": true, "client_id": ""},
		{"session_id": "s", "cwd": cwd, "env": map[string]any{}, "client_id": "daemon-conn"},
		{"session_id": "s", "cwd": cwd, "env": map[string]any{"CAVE_TOOLS_TEST_ENV": "call-value"}, "client_id": "daemon-conn"},
		{"session_id": "s", "cwd": cwd, "env": map[string]any{}, "client_id": "daemon-conn", "session_namespace": "cli-shared"},
		{"session_id": "s", "cwd": cwd, "env": map[string]any{}, "client_id": "daemon-conn", "session_namespace": "local"},
		{"session_id": "s", "cwd": "sub", "env": map[string]any{}, "client_id": "local"},
		{"session_id": "é😀-session", "cwd": cwd, "env": map[string]any{}, "client_id": "dé", "session_namespace": "名"},
	}

	for idx, part := range partials {
		for _, name := range []string{"cave__read", "cave__bash", "cave__ls"} {
			argsVal := any(map[string]any{"file_path": "shared.txt"})
			if name == "cave__bash" {
				argsVal = map[string]any{"command": `printf '%s' "$CAVE_TOOLS_TEST_ENV"`, "description": "env"}
			} else if name == "cave__ls" {
				argsVal = map[string]any{"path": "."}
			}
			m := map[string]any{
				"name":        name,
				"args":        argsVal,
				"state":       "present",
				"partial":     part,
				"env_omitted": part["env_is_nil"] == true || part["is_nil"] == true,
			}
			m = withProcessEnv(m, pe)
			// Repeat twice to exercise read dedup session caching and namespace.
			for rep := 0; rep < 3; rep++ {
				if err := p.compareIsolated("call_tool", m, false); err != nil {
					t.Fatalf("partial %d tool %s rep %d: %v", idx, name, rep, err)
				}
			}
		}
	}
}

func TestCallToolErrorLogObservationParity(t *testing.T) {
	cwd := t.TempDir()
	_ = os.WriteFile(filepath.Join(cwd, "f.txt"), []byte("line1\nline2\n"), 0o600)

	// Subagent env detector check in both non-subagent and subagent process envs.
	for _, subagentEnv := range []map[string]string{
		{},
		{"CLAUDE_CODE_SUBAGENT": "1"},
		{"CAVE_TOOLS_FORCE_FRESH": "true"},
	} {
		pp := newPair(t, cwd, nil)
		peBase := standardProcessEnv(subagentEnv)
		steps := []seqStep{
			// Secret-like unknown tool name must be sanitized to unknown_tool in error log.
			{name: "unknown-secret", args: map[string]any{"name": "cave__sk-ant-fake0000111122223333", "args": map[string]any{"path": "rel"}, "state": "present", "partial": map[string]any{"session_id": "sec", "cwd": cwd, "env": subagentEnvMap(subagentEnv, "CAVE_TOOLS_MODE", "hint")}, "process_env": peBase}},
			// Nil args TypeError -> errorKind TypeError
			{name: "null-ls", args: map[string]any{"name": "cave__ls", "args": nil, "state": "null", "partial": map[string]any{"session_id": "sec", "cwd": cwd, "env": map[string]any{"CAVE_TOOLS_MODE": "hint"}}, "process_env": peBase}},
			// Soft error with edits[2] batch index text or invalid args
			{name: "edit-err", args: map[string]any{"name": "cave__edit", "args": map[string]any{"path": "f.txt", "old_string": "x", "new_string": "y"}, "state": "present", "partial": map[string]any{"session_id": "sec", "cwd": cwd, "env": map[string]any{"CAVE_TOOLS_MODE": "hint"}}, "process_env": peBase}},
			// Error log disabled for caller env -> not recorded
			{name: "disabled-errlog", args: map[string]any{"name": "cave__nope", "args": map[string]any{}, "state": "present", "partial": map[string]any{"session_id": "sec", "cwd": cwd, "env": map[string]any{"CAVE_TOOLS_ERROR_LOG": "0"}}, "process_env": peBase}},
			// Non-subagent client with different session
			{name: "missing-read-soft", args: map[string]any{"name": "cave__read", "args": map[string]any{"file_path": "missing-file.txt", "limit": 5}, "state": "present", "partial": map[string]any{"session_id": "sec2", "cwd": cwd, "env": map[string]any{}, "client_id": "c2"}, "process_env": peBase}},
		}
		statsArgs := withProcessEnv(map[string]any{"pids": []any{}, "include_local": true, "include_db_rows": false}, peBase)
		errLogArgs := withProcessEnv(map[string]any{}, peBase)
		if err := pp.compareSequence("error-log-parity", steps, statsArgs, errLogArgs, false); err != nil {
			t.Fatalf("subagent case %v: %v", subagentEnv, err)
		}
	}
}

func TestResolveCallContextParity(t *testing.T) {
	cwd := t.TempDir()
	p := newPair(t, cwd, nil)
	partials := []map[string]any{
		{"is_nil": true},
		{"session_id": "s", "cwd": "", "env_is_nil": true, "client_id": ""},
		{"session_id": "s", "cwd": cwd, "env_is_nil": true, "client_id": ""},
		{"session_id": "s", "cwd": cwd, "env": map[string]any{}, "client_id": "c1"},
		{"session_id": "s", "cwd": cwd, "env": map[string]any{"A": "1", "é": "😀"}, "client_id": "c2", "session_namespace": "ns"},
		{"session_id": "s2", "cwd": "rel", "env": map[string]any{"B": "2"}, "client_id": "c3", "client_pid": 4242},
	}
	pe := standardProcessEnv(map[string]string{"CUSTOM_PROC_VAR": "proc-value", "CAVE_TOOLS_PROFILE": "full"})
	for i, part := range partials {
		for _, envOmit := range []bool{false, true} {
			pc := deepCopyMap(part)
			if pc["is_nil"] != true {
				pc["env_is_nil"] = envOmit
			}
			m := withProcessEnv(map[string]any{
				"partial": pc, "env_omitted": envOmit,
			}, pe)
			if _, _, err := p.compareRaw("resolve_call_context", m, true); err != nil {
				t.Fatalf("resolve_call_context case %d env_omitted=%v: %v", i, envOmit, err)
			}
		}
	}
}

func subagentEnvMap(base map[string]string, k, v string) map[string]any {
	m := map[string]any{}
	for k2, v2 := range base {
		m[k2] = v2
	}
	if v != "" {
		m[k] = v
	}
	return m
}
