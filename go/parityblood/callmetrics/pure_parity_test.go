//go:build parityblood

package callmetrics

import (
	"encoding/json"
	"reflect"
	"testing"
)

func bothString(t *testing.T, fn string, args map[string]any) (string, string) {
	t.Helper()
	g := callString(t, sharedGo, fn, args)
	b := callString(t, sharedBlood, fn, args)
	return g, b
}

func bothBool(t *testing.T, fn string, args map[string]any) (bool, bool) {
	t.Helper()
	g := callBool(t, sharedGo, fn, args)
	b := callBool(t, sharedBlood, fn, args)
	return g, b
}

func TestParityCanonicalCallToolName(t *testing.T) {
	tools17 := []string{
		"cave__read", "cave__bash", "cave__bash_start", "cave__bash_status", "cave__bash_stop",
		"cave__grep", "cave__find", "cave__ls", "cave__write", "cave__invalidate", "cave__edit",
		"cave__apply_patch", "cave__websearch", "cave__webfetch", "cave__compress", "cave__status", "cave__configure",
	}
	cases := []string{
		"cave__bash", "cave__bash_start", "cave__bash_status", "cave-tools_cave__bash_start",
		"mcp__cave-tools__cave__bash_status", "bash_start", "  cave__read  ", "cave__nope_secret",
		"CAVE__BASH", "", "someone-elses-token-value", "read", "bash", "webfetch", "configure",
		"cave__bash_cave__nope", "cave__nope_cave__bash", "cave__bash cave__read",
		"\u0085cave__read\u0085", "\uFEFFcave__read\uFEFF", "\u00a0cave__ls\u00a0", "\u2003bash\u2029",
		"\u2028read\u2028", "\u0085", "\uFEFF", "cave__", "cave___read", "xcave__read", "cave__readx",
		"mcp__cave-tools__read", "mcp__cave-tools__cave__nope", "cave-tools_cave__read_extra",
	}
	for _, n := range tools17 {
		cases = append(cases, n, n[6:], "mcp__x__"+n, "cave-tools_"+n, "\t"+n+"\n")
	}
	for _, in := range cases {
		g, b := bothString(t, "canonical_call_tool_name", map[string]any{"tool": in})
		if g != b {
			t.Fatalf("canonicalCallToolName(%q): Go=%q Blood=%q", in, g, b)
		}
	}
	// Explicit anchor values from Go tests.
	anchors := map[string]string{
		"cave__bash": "cave__bash", "cave-tools_cave__bash_start": "cave__bash_start",
		"mcp__cave-tools__cave__bash_status": "cave__bash_status", "bash_start": "cave__bash_start",
		"  cave__read  ": "cave__read", "cave__nope_secret": "", "\uFEFFcave__read\uFEFF": "",
		"\u0085cave__read\u0085": "cave__read", "cave__nope_cave__bash": "cave__bash",
	}
	for in, want := range anchors {
		if g := callString(t, sharedGo, "canonical_call_tool_name", map[string]any{"tool": in}); g != want {
			t.Fatalf("Go anchor canonicalCallToolName(%q)=%q want %q", in, g, want)
		}
	}
}

func TestParitySanitizeCallMetricVersion(t *testing.T) {
	cases := []string{
		"", "   ", "1.2.3", " 1.2.3 ", "v1.2.3", "1.2", "1.2.3-rc.1", "1.2.3-rc.1+build.5",
		"1..2.3", ".1.2.3.", "..1..2..3..", "1-2+3abc", "01.02.03", "1.2.3.4", "1.2.3.abc",
		"1-2-3-abc", "1.2.3_", "1.2.3é", "٢.٣.٤", "1.٢.3", "\uFEFF1.2.3\uFEFF", "\u00851.2.3\u0085",
		"\u00a01.2.3\u00a0", "1.2.3+meta-1.0", "0.0.0", "000.000.000", "1.2.3-", "-1.2.3", "+1.2.3",
		"1.2.+3", "1..-..2", "1.2.3\n", "1.2.3\x00", "1.2.3/4", "1.2.3:a",
	}
	longDigits := make([]byte, 5000)
	for i := range longDigits {
		longDigits[i] = '7'
	}
	cases = append(cases, string(longDigits[:100])+".0.0", "1."+string(longDigits)+".3")
	for _, in := range cases {
		g, b := bothString(t, "sanitize_call_metric_version", map[string]any{"version": in})
		if g != b {
			t.Fatalf("sanitizeCallMetricVersion(%q): Go=%q Blood=%q", in, g, b)
		}
	}
	anchors := map[string]string{
		"1..2.3": "1..2.3", ".1.2.3.": ".1.2.3.", "1.2.3.abc": "1.2.3.abc", "1-2+3abc": "0.10.0",
		"\uFEFF1.2.3\uFEFF": "0.10.0", "\u00851.2.3\u0085": "1.2.3", "v1.2.3": "0.10.0",
	}
	for in, want := range anchors {
		g := callString(t, sharedGo, "sanitize_call_metric_version", map[string]any{"version": in})
		if g != want {
			t.Fatalf("Go anchor sanitize(%q)=%q want %q", in, g, want)
		}
	}
}

func TestParityCallHostFromClientName(t *testing.T) {
	names := []string{
		"", "opencode", "OpenCode", "OPENCODE", "codex", "Codex CLI", "cursor", "Cursor.app",
		"claude", "claude-code", "Claude Desktop", "my-codex-wrapper", "unknown", "w4i", "tasks-test",
		"claude opencode", "codex cursor", "cursor claude", "opencode codex claude",
		"cuſor", "curſor", "openco\u0130de", "\u0130cursor", "İCODEX", "Kursor", "xClAuDeY",
	}
	for _, n := range names {
		g, b := bothString(t, "call_host_from_client_name", map[string]any{"name": n})
		if g != b {
			t.Fatalf("callHostFromClientName(%q): Go=%q Blood=%q", n, g, b)
		}
	}
	anchors := map[string]string{"claude opencode": "opencode", "codex cursor": "codex", "cursor claude": "cursor", "cuſor": ""}
	for in, want := range anchors {
		if g := callString(t, sharedGo, "call_host_from_client_name", map[string]any{"name": in}); g != want {
			t.Fatalf("anchor %q got %q want %q", in, g, want)
		}
	}
}

func TestParityEnvHasAny(t *testing.T) {
	cases := []struct {
		env  map[string]any
		keys []string
		nilL bool
	}{
		{map[string]any{}, []string{"A", "B"}, false},
		{map[string]any{}, []string{"A", "B"}, true},
		{map[string]any{"A": "x"}, []string{"A"}, true},
		{map[string]any{"A": "x"}, []string{}, false},
		{map[string]any{"A": " ", "B": "\t\n"}, []string{"A", "B"}, false},
		{map[string]any{"B": "\u00a0"}, []string{"A", "B"}, false},
		{map[string]any{"B": "\u0085"}, []string{"A", "B"}, false},
		{map[string]any{"B": "\uFEFF"}, []string{"A", "B"}, false},
		{map[string]any{"A": "", "B": "yes"}, []string{"A", "B"}, false},
	}
	for _, tc := range cases {
		args := map[string]any{"env": tc.env, "keys": tc.keys}
		if tc.nilL {
			args["nil_lookup"] = true
		}
		g := callBool(t, sharedGo, "env_has_any", args)
		// Blood env_has_any takes env map; nil_lookup behaves like an empty lookup map for these keys.
		bEnv := tc.env
		if tc.nilL {
			bEnv = map[string]any{}
		}
		b := callBool(t, sharedBlood, "env_has_any", map[string]any{"env": bEnv, "keys": tc.keys})
		if g != b {
			t.Fatalf("envHasAny(%v, %v, nil=%v): Go=%v Blood=%v", tc.env, tc.keys, tc.nilL, g, b)
		}
	}
	// Anchor: U+0085 is Go space (stripped), U+FEFF is not (non-empty).
	if g := callBool(t, sharedGo, "env_has_any", map[string]any{"env": map[string]any{"B": "\u0085"}, "keys": []string{"B"}}); g {
		t.Fatal("Go envHasAny with U+0085-only value should be false")
	}
	if g := callBool(t, sharedGo, "env_has_any", map[string]any{"env": map[string]any{"B": "\uFEFF"}, "keys": []string{"B"}}); !g {
		t.Fatal("Go envHasAny with U+FEFF-only value should be true")
	}
}

func TestParityDetectCallHost(t *testing.T) {
	metas := []map[string]any{
		nil,
		{},
		{"ai.opencode/sessionID": "s1"},
		{"ai.opencode/sessionID": nil},
		{"ai.opencode/sessionID": ""},
		{"ai.opencode/sessionID": false},
		{"ai.opencode/sessionID": 0},
		{"ai.opencode/sessionID": map[string]any{}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": "opencode"}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": "codex"}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": "cursor"}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": "claude-code"}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": "other"}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": ""}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": 123}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{}},
		{"io.modelcontextprotocol/clientInfo": "claude"},
		{"io.modelcontextprotocol/clientInfo": ""},
		{"io.modelcontextprotocol/clientInfo": "nonhost-string"},
		{"io.modelcontextprotocol/clientInfo": nil},
		{"io.modelcontextprotocol/clientInfo": []string{"codex"}},
		{"clientInfo": map[string]any{"name": "cursor"}},
		{"clientInfo": map[string]any{"name": "codex"}},
		{"clientInfo": "opencode"},
		{
			"io.modelcontextprotocol/clientInfo": map[string]any{"name": "unknown-client"},
			"clientInfo":                         map[string]any{"name": "cursor"},
		},
		{
			"io.modelcontextprotocol/clientInfo": map[string]any{},
			"clientInfo":                         map[string]any{"name": "cursor"},
		},
		{
			"io.modelcontextprotocol/clientInfo": "uninformative",
			"clientInfo":                         map[string]any{"name": "cursor"},
		},
		{
			"io.modelcontextprotocol/clientInfo": nil,
			"clientInfo":                         map[string]any{"name": "codex"},
		},
		{
			"ai.opencode/sessionID":              nil,
			"io.modelcontextprotocol/clientInfo": map[string]any{"name": "cursor"},
		},
	}
	envs := []map[string]any{
		{},
		{"OPENCODE_CONFIG_DIR": "/x"},
		{"OPENCODE": "1"},
		{"CODEX_HOME": "/x"},
		{"CODEX_THREAD_ID": "t"},
		{"CURSOR_TASK_ID": "x"},
		{"CURSOR_AGENT": "a"},
		{"CLAUDE_CODE_ENTRYPOINT": "cli"},
		{"CLAUDECODE": "1"},
		{"OPENCODE": " ", "CODEX_HOME": "/x"},
		{"OPENCODE": "\u00a0", "CODEX_HOME": "/x"},
		{"OPENCODE": "\u0085", "CODEX_HOME": "/x"},
		{"OPENCODE": "\uFEFF", "CODEX_HOME": "/x"},
		{"CLAUDE_CODE_SESSION_ID": "s", "CURSOR_SESSION_ID": "c", "CODEX_CI": "1", "OPENCODE_DB": "d"},
	}
	clientNames := []string{"", "cursor", "codex", "opencode", "claude-code", "other"}
	var cases []map[string]any
	for i, m := range metas {
		e := envs[i%len(envs)]
		for _, cn := range clientNames {
			cases = append(cases, map[string]any{"meta": m, "env": e, "client_name": cn})
		}
	}
	for _, e := range envs {
		cases = append(cases, map[string]any{"meta": nil, "env": e, "client_name": ""})
	}
	for _, fn := range []string{"detect_call_host", "detect_call_host_with_client_name"} {
		for _, args := range cases {
			g, b := bothString(t, fn, args)
			if g != b {
				t.Fatalf("%s(%v) Go=%q Blood=%q", fn, truncJSON(args), g, b)
			}
		}
	}

	// Typed *mcp.Implementation values (and typed nil *mcp.Implementation) in mcp.Meta on Go side.
	implCases := []map[string]any{
		{"impl_key": "io.modelcontextprotocol/clientInfo", "impl_mode": 1, "impl_name": "opencode", "meta": map[string]any{}, "env": map[string]any{}},
		{"impl_key": "clientInfo", "impl_mode": 1, "impl_name": "claude", "meta": map[string]any{}, "env": map[string]any{}},
		{"impl_key": "clientInfo", "impl_mode": 1, "impl_name": "cursor", "meta": map[string]any{"clientInfo": "empty?"}, "env": map[string]any{}},
		{"impl_key": "clientInfo", "impl_mode": 2, "meta": map[string]any{"clientInfo": map[string]any{"name": "codex"}}, "env": map[string]any{}},
		{"impl_key": "io.modelcontextprotocol/clientInfo", "impl_mode": 2, "meta": map[string]any{}, "env": map[string]any{"CODEX_HOME": "/x"}},
	}
	for _, ic := range implCases {
		// For Blood std.json.Value (from wire JSON), *mcp.Implementation corresponds to an object
		// {"name": impl_name}, and a typed nil *mcp.Implementation overwrites the key in Go meta
		// with a non-nil interface holding nil ptr -> matches no branch -> acts as absent for that key.
		bloodMeta := deepCopyMap(t, ic["meta"].(map[string]any))
		if ic["impl_mode"] == 1 {
			bloodMeta[ic["impl_key"].(string)] = map[string]any{"name": ic["impl_name"]}
		} else if ic["impl_mode"] == 2 {
			// Go map key present with typed-nil pointer: switch matches *mcp.Implementation with info==nil -> name unchanged.
			// Blood .Null key present -> matches neither Str nor Object -> name unchanged. Equivalent!
			bloodMeta[ic["impl_key"].(string)] = nil
		}
		bargs := map[string]any{"meta": bloodMeta, "env": ic["env"]}
		if _, hasCN := ic["client_name"]; hasCN {
			bargs["client_name"] = ic["client_name"]
		}
		var g, b string
		if ic["impl_key"] != nil {
			// Test via detect_call_host_with_client_name on both to also allow client_name.
			bargs["client_name"] = ""
			g = callString(t, sharedGo, "detect_call_host_with_client_name", ic)
			b = callString(t, sharedBlood, "detect_call_host_with_client_name", bargs)
		}
		if g != b {
			t.Fatalf("impl meta case %v: Go=%q Blood=%q", ic, g, b)
		}
	}
}

func deepCopyMap(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestParityCallHostClientName(t *testing.T) {
	names := []string{"", "opencode", "cursor", "codex", "claude-code", "unknown", "cursor-cli", "codex-cli", "other", "  "}
	for _, per := range names {
		for _, init := range names {
			g, b := bothString(t, "call_host_client_name", map[string]any{"per_request": per, "init": init})
			if g != b {
				t.Fatalf("callHostClientName(%q,%q) Go=%q Blood=%q", per, init, g, b)
			}
		}
	}

	// Structural request shapes: compute the plain candidate names exposed by the mock structure.
	type structCase struct {
		extra   map[string]any
		effPer  string
		effInit string
	}
	per, init := "cursor-cli", "opencode"
	var structCases []structCase
	structCases = append(structCases, structCase{map[string]any{"nil_req": true}, "", ""})
	for _, ciMethod := range []bool{true, false} {
		for _, perPtrNil := range []bool{false, true} {
			for _, smode := range []int{0, 1, 2} {
				for _, ipNil := range []bool{false, true} {
					for _, iciNil := range []bool{false, true} {
						effPer := ""
						if ciMethod && !perPtrNil {
							effPer = per
						}
						effInit := ""
						if smode == 1 && !ipNil && !iciNil {
							effInit = init
						}
						structCases = append(structCases, structCase{
							map[string]any{
								"ci_method": ciMethod, "per_ptr_nil": perPtrNil, "session_mode": smode,
								"init_params_nil": ipNil, "init_ci_nil": iciNil,
							},
							effPer, effInit,
						})
					}
				}
			}
		}
	}
	for _, sc := range structCases {
		args := map[string]any{"per_request": per, "init": init}
		for k, v := range sc.extra {
			args[k] = v
		}
		g := callString(t, sharedGo, "call_host_client_name", args)
		b := callString(t, sharedBlood, "call_host_client_name", map[string]any{"per_request": sc.effPer, "init": sc.effInit})
		if g != b {
			t.Fatalf("struct callHostClientName args=%v: Go=%q Blood=%q (plain %q,%q)", args, g, b, sc.effPer, sc.effInit)
		}
	}
}

func TestParityCallMetricsDisabledAndDir(t *testing.T) {
	rawVals := []string{"", "off", "OFF", "Off", "oFf", " off\n", "off\u00a0", "off\u0085", "\u0085off", "\uFEFFoff", "oﬀ", "offs", "of"}
	for _, v := range rawVals {
		env := map[string]any{"CAVE_TOOLS_METRICS": v}
		g, b := bothBool(t, "call_metrics_disabled", map[string]any{"env": env})
		if g != b {
			t.Fatalf("callMetricsDisabled(%q): Go=%v Blood=%v", v, g, b)
		}
	}
	gUnset, bUnset := bothBool(t, "call_metrics_disabled", map[string]any{"env": map[string]any{}})
	if gUnset != bUnset || gUnset {
		t.Fatalf("unset disabled Go=%v Blood=%v", gUnset, bUnset)
	}

	dirEnvs := []map[string]any{
		{},
		{"CAVE_TOOLS_METRICS_DIR": "/synthetic/metrics", "CAVE_TOOLS_DATA_DIR": "/data", "HOME": "/home"},
		{"CAVE_TOOLS_METRICS_DIR": "/synthetic//m/./x/", "CAVE_TOOLS_DATA_DIR": "/data", "HOME": "/home"},
		{"CAVE_TOOLS_METRICS_DIR": "relative/../metrics", "HOME": "/home"},
		{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "/data", "HOME": "/home"},
		{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "/data/sub/..", "HOME": "/home"},
		{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "rel/data", "HOME": "/home"},
		{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "", "HOME": "/home/user/"},
		{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "", "HOME": "/"},
		{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "", "HOME": "a/.."},
		{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "", "HOME": ""},
		{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "", "HOME": "höme"},
	}
	for _, env := range dirEnvs {
		g := callString(t, sharedGo, "call_metrics_dir", map[string]any{"env": env})
		b := callString(t, sharedBlood, "call_metrics_dir", map[string]any{"env": env})
		if g != b {
			t.Fatalf("callMetricsDir(%v): Go=%q Blood=%q", env, g, b)
		}
		md := strFromAny(env["CAVE_TOOLS_METRICS_DIR"])
		dd := strFromAny(env["CAVE_TOOLS_DATA_DIR"])
		hm := strFromAny(env["HOME"])
		bPure := callString(t, sharedBlood, "call_metrics_dir_of", map[string]any{"metrics_dir": md, "data_dir": dd, "home": hm})
		if g != bPure {
			t.Fatalf("call_metrics_dir_of(%v) = %q, Go callMetricsDir=%q", env, bPure, g)
		}
	}
}

func strFromAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func TestParityMetaAndToolFromParams(t *testing.T) {
	for _, hasParams := range []bool{false, true} {
		for _, meta := range []any{nil, map[string]any{}, map[string]any{"a": 1.0, "b": "x", "nested": map[string]any{"k": true}}} {
			args := map[string]any{"has_params": hasParams, "meta": meta, "tool": "cave__bash"}
			gRaw := callRawResult(t, sharedGo, "meta_from_call_params", args)
			bRaw := callRawResult(t, sharedBlood, "meta_from_call_params", args)
			var gv, bv any
			if err := json.Unmarshal(gRaw, &gv); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(bRaw, &bv); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gv, bv) {
				t.Fatalf("metaFromCallParams(%v, %v): Go=%#v Blood=%#v", hasParams, meta, gv, bv)
			}
			gt := callString(t, sharedGo, "tool_name_from_call_params", args)
			bt := callString(t, sharedBlood, "tool_name_from_call_params", args)
			if gt != bt {
				t.Fatalf("toolNameFromCallParams(%v): Go=%q Blood=%q", hasParams, gt, bt)
			}
		}
	}
}

func TestParityCallOutcomeOK(t *testing.T) {
	for _, hasRes := range []bool{false, true} {
		for _, isErr := range []bool{false, true} {
			for _, hasErr := range []bool{false, true} {
				args := map[string]any{"has_result": hasRes, "is_error": isErr, "has_error": hasErr}
				g, b := bothBool(t, "call_outcome_ok", args)
				if g != b {
					t.Fatalf("callOutcomeOK(%v) Go=%v Blood=%v", args, g, b)
				}
			}
		}
	}
	// Non-toolCallResult or typed-nil toolCallResult -> true when no error.
	for _, extra := range []map[string]any{
		{"has_result": true, "typed_nil_result": true, "has_error": false},
		{"has_result": true, "typed_nil_result": true, "has_error": true},
		{"has_result": true, "other_result": true, "has_error": false},
		{"has_result": true, "other_result": true, "has_error": true},
	} {
		g := callBool(t, sharedGo, "call_outcome_ok", extra)
		b := callBool(t, sharedBlood, "call_outcome_ok", map[string]any{"has_result": false, "has_error": extra["has_error"]})
		if g != b {
			t.Fatalf("callOutcomeOK special %v Go=%v Blood=%v", extra, g, b)
		}
	}
}

func TestParityContextState(t *testing.T) {
	for _, attach := range []bool{false, true} {
		for _, cn := range []string{"", "cursor", "codex"} {
			args := map[string]any{
				"attach": attach, "version": "bad version", "meta": map[string]any{},
				"tool": "mcp__cave-tools__cave__bash", "client_name": cn,
				"env": map[string]any{"CAVE_TOOLS_DATA_DIR": "/tmp/d"},
			}
			gRaw := callRawResult(t, sharedGo, "context_state", args)
			bRaw := callRawResult(t, sharedBlood, "context_state", args)
			var gm, bm map[string]any
			_ = json.Unmarshal(gRaw, &gm)
			_ = json.Unmarshal(bRaw, &bm)
			if !reflect.DeepEqual(gm, bm) {
				t.Fatalf("context_state(%v): Go=%v Blood=%v", args, gm, bm)
			}
		}
	}
}

func TestParityFilterByProfile(t *testing.T) {
	baseTools := []string{
		"cave__configure", "cave__compress", "cave__status", "cave__read", "cave__write",
		"cave__edit", "cave__apply_patch", "cave__bash", "cave__bash_start", "cave__bash_status",
		"cave__bash_stop", "cave__grep", "cave__find", "cave__ls", "cave__webfetch", "cave__websearch",
		"cave__invalidate",
	}
	toolVariants := [][]string{
		baseTools,
		{},
		{"cave__configure"},
		{"cave__STATUS", "cave__Configure", "cave__compress"},
		{"cave__read", "cave__read", "custom_tool", "", "cave__status"},
	}
	profiles := [][]string{
		nil,
		{},
		{"full"}, {" FULL "}, {"\uFEFFfull\uFEFF"}, {"\u00a0FULL\u3000"}, {"\u0085full\u0085"},
		{"standard"}, {"", "bogus"}, {"bogus"}, {"full", "standard"}, {"standard", "full"},
	}
	envs := []map[string]any{
		{},
		{"CAVE_TOOLS_PROFILE": "full"},
		{"CAVE_TOOLS_PROFILE": " Standard "},
		{"CAVE_TOOLS_PROFILE": ""},
		{"CAVE_TOOLS_PROFILE": " FULL "},
	}
	for _, tv := range toolVariants {
		for _, prof := range profiles {
			for _, env := range envs {
				args := map[string]any{"tools": tv, "profiles": prof, "env": env}
				g := callStrings(t, sharedGo, "filter_by_profile", args)
				b := callStrings(t, sharedBlood, "filter_by_profile", args)
				if !reflect.DeepEqual(g, b) {
					t.Fatalf("FilterByProfile tools=%d prof=%v env=%v: Go=%v Blood=%v", len(tv), prof, env, g, b)
				}
				g2 := callStrings(t, sharedGo, "filter_tools_by_profile", args)
				b2 := callStrings(t, sharedBlood, "filter_tools_by_profile", args)
				if !reflect.DeepEqual(g2, b2) {
					t.Fatalf("FilterByProfile ToolDefinition tools=%d prof=%v env=%v: Go=%v Blood=%v", len(tv), prof, env, g2, b2)
				}
			}
		}
	}
	// Explicit non-nil empty check on Go reference itself (mirrors TestFilterByProfileReturnsNonNilEmpty).
	if got := callStrings(t, sharedGo, "filter_by_profile", map[string]any{"tools": []string{}, "profiles": []string{"standard"}}); got == nil || len(got) != 0 {
		t.Fatalf("empty filter got %#v", got)
	}
}
