//go:build parityblood

package errorsparity

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

var errRunePool = []rune("abcdeXYZ019 _-./\\'\"`$*?[](){}^+|~@#%&=:,;\n\t\réüñ€✓😀🦀🚀\u00a0\u0085\ufeff\u2000\u2028\u3000\u202f")
var keywordPool = []string{
	"expected_hash mismatch", "expected_range_checksum mismatch", "hash failed", "checksum failed",
	"old_string is not unique", "old_string not found", "edits overlap", "cannot mix move and range",
	"file changed after it was read", "strict: proof", "file not found", "path not found", "unknown job",
	"unknown archive", "no such file", "no such directory", "does not exist", "not a directory",
	"[exit: 1]", "[timed out", "[killed by signal", "not found", "enoent", "is required", "must be a",
	"invalid", "malformed", "missing", "out of range", "expected", "usage:", "file_paths",
	"not valid utf-8", "permission denied", "eacces", "too large", "binary", "request failed",
	"http 500", "status 404", "cloudflare", "timed out", "network", "fetch", "exit:", "non-zero",
	"command failed", "exited(", "already exists", "ambiguous", "multiple matches", "response too large",
	"network error", "edits[2]:", "Edits[0]:", "edits[12]:", "error:", "Error: ", "ERROR: ",
	"expected_hash must be hex", "edits array is empty", "strict proof", "unknown tool",
	"cannot read properties of undefined", "not a function", "changed after it was read",
}

func randUnicode(r *rand.Rand, maxRunes int) string {
	n := r.Intn(maxRunes + 1)
	var sb strings.Builder
	for i := 0; i < n; i++ {
		sb.WriteRune(errRunePool[r.Intn(len(errRunePool))])
	}
	return sb.String()
}

func randKeywordText(r *rand.Rand, maxParts int) string {
	n := r.Intn(maxParts + 1)
	var sb strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteRune(errRunePool[r.Intn(len(errRunePool))])
		}
		sb.WriteString(keywordPool[r.Intn(len(keywordPool))])
	}
	return sb.String()
}

func TestToolErrorConstants(t *testing.T) {
	if runtime.ToolErrorQueueCap != 256 || runtime.ToolErrorMaxRows != 5000 || runtime.ToolErrorRetentionDays != 7 {
		t.Fatalf("Go constants changed: %d %d %d", runtime.ToolErrorQueueCap, runtime.ToolErrorMaxRows, runtime.ToolErrorRetentionDays)
	}
}

func TestClassifySoftReasonCode(t *testing.T) {
	type cs struct{ tool, text string }
	cases := []cs{
		{"cave__ls", "Path not found or not a directory: /x"},
		{"cave__websearch", "Error: query is required"},
		{"cave__read", "Offset 5 is out of range"},
		{"cave__bash", "out\n\n[exit: 1]"},
		{"cave__bash_status", "done [timed out after 3s]"},
		{"cave__webfetch", "Error: Request failed with status 500"},
		{"cave__websearch", "network error"},
		{"cave__read", "Error: File is not valid UTF-8: f"},
		{"cave__edit", "Error: expected_hash mismatch — file changed since read. Re-run cave__read."},
		{"cave__edit", "Error: expected_range_checksum mismatch for lines 3-5. Re-read with cave__read."},
		{"cave__edit", "Error: edits[2]: checksum failed"},
		{"cave__edit", "Error: edits[0]: hash failed"},
		{"cave__edit", "Error: old_string is not unique (2+ matches). Add more context."},
		{"cave__edit", "Error: edits[4]: old_string is not unique after prior edits."},
		{"cave__edit", "Error: edits overlap. Merge them into one edit."},
		{"cave__edit", "Error: cannot mix move and range edits in one batch."},
		{"cave__edit", "Error: old_string not found — new_string already present, edit already applied?"},
		{"cave__edit", "Error: edits[1]: old_string not found in file."},
		{"cave__edit", "Error: file_path is required"},
		{"cave__edit", "Error: edits array is empty"},
		{"cave__edit", "Error: expected_hash must be at least 8 hex characters"},
		{"cave__edit", "Error: edits[1]: start_line and end_line must be integers"},
		{"cave__edit", "Error: expected_hash mismatch — file changed.\nexpected: abcd\nactual: ef12\nnote: file not found fallback"},
		{"cave__ls", ""},
		{"cave__ls", "   \n\t"},
		{"cave__ls", "Error: something totally novel"},
		{"cave__ls", "  error : EDITS[3]:   Expected_Range_Checksum Mismatch"},
		{"cave__edit", "ERROR: error: edits[2]: strict: bad proof"},
		{"cave__edit", "prefix edits[2]: expected_hash mismatch"},
		{"cave__ls", "file not found but permission denied later"},
		{"cave__bash", "command failed"},
		{"cave__read", "e is not in [32m"},
		{"cave__ls", "😀 not found"},
	}
	reqs := make([]probeRequest, 0, len(cases)+2600)
	for _, c := range cases {
		reqs = append(reqs, req("classify_soft_reason_code", map[string]any{"tool": c.tool, "text": c.text}))
	}
	r := rand.New(rand.NewSource(20261223))
	tools := []string{"cave__edit", "cave__bash", "cave__bash_status", "cave__webfetch", "cave__websearch", "cave__ls", "other", ""}
	randCases := make([]cs, 2600)
	for i := range randCases {
		text := randKeywordText(r, 5) + randUnicode(r, 8)
		if i%3 == 0 {
			text = randUnicode(r, 4) + "error: " + text
		}
		randCases[i] = cs{tools[r.Intn(len(tools))], text}
		reqs = append(reqs, req("classify_soft_reason_code", map[string]any{"tool": randCases[i].tool, "text": randCases[i].text}))
	}
	replies := runProbeLines(t, reqs)
	for i, c := range cases {
		want := string(runtime.ClassifySoftReasonCode(c.tool, c.text))
		got := mustStr(t, replies[i])
		if got != want {
			t.Fatalf("case %d tool=%q text=%q: blood=%q go=%q", i, c.tool, c.text, got, want)
		}
	}
	for i, c := range randCases {
		want := string(runtime.ClassifySoftReasonCode(c.tool, c.text))
		got := mustStr(t, replies[len(cases)+i])
		if got != want {
			t.Fatalf("random %d tool=%q text=%q: blood=%q go=%q", i, c.tool, c.text, got, want)
		}
	}
}

func TestParseBatchIndex(t *testing.T) {
	cases := []string{
		"Error: edits[12]: checksum failed", "edits[0]: hash failed", "note: see edits[3] later", "",
		"  error : edits[7]: x", "EDITS[1]: x", "edits[0000000000000000000002]: x",
		"edits[9007199254740991]: x", "edits[9007199254740992]: x", "edits[18446744073709551615]: x",
		"edits[999999999999999999999999999999]: x", "edits[]: x", "edits[1]:", "edits[1]",
		"\u00a0edits[5]: x", "\ufefferror: edits[6]: x",
	}
	r := rand.New(rand.NewSource(20261224))
	randTexts := make([]string, 2200)
	for i := range randTexts {
		digits := ""
		n := r.Intn(22)
		for j := 0; j < n; j++ {
			digits += string(rune('0' + r.Intn(10)))
		}
		prefix := []string{"", "Error: ", " error : ", "  ", "\u00a0", "note: "}[r.Intn(6)]
		body := []string{"edits[" + digits + "]:", "Edits[" + digits + "]:", "edits[" + digits + "]", "see edits[" + digits + "]:", randUnicode(r, 3)}[r.Intn(5)]
		randTexts[i] = prefix + body + randUnicode(r, 5)
	}
	reqs := make([]probeRequest, 0, len(cases)+len(randTexts))
	for _, text := range append(append([]string{}, cases...), randTexts...) {
		reqs = append(reqs, req("parse_batch_index", map[string]any{"text": text}))
	}
	replies := runProbeLines(t, reqs)
	all := append(append([]string{}, cases...), randTexts...)
	for i, text := range all {
		want := runtime.ParseBatchIndex(text)
		got := mustOptI64(t, replies[i])
		if (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Fatalf("case %d text=%q: blood=%v go=%v", i, text, got, want)
		}
	}
}

func TestClassifyThrownReasonCodeAndKind(t *testing.T) {
	type cs struct{ name, message string }
	cases := []cs{
		{"TypeError", "Cannot read properties of undefined (reading 'edits')"},
		{"Error", "Unknown tool: cave__x"}, {"CloudflareChallengeError", "challenge"},
		{"Error", "File changed after it was read: f"}, {"Error", "weird boom"},
		{"error", "INVALID arguments"}, {"Error", "must be a string"}, {"Error", "out of range"},
		{"Error", "expected value"}, {"Error", "not a function"}, {"Error", "missing"},
		{"Error", "malformed json"}, {"Error", "cannot read property x of null"},
		{"Error", "☁cloudflare☁"}, {"Error", "Unknown tool"}, {"Error", ""},
	}
	r := rand.New(rand.NewSource(20261225))
	randCases := make([]cs, 2200)
	for i := range randCases {
		randCases[i] = cs{keywordPool[r.Intn(len(keywordPool))], keywordPool[r.Intn(len(keywordPool))] + randUnicode(r, 5)}
	}
	reqs := make([]probeRequest, 0, len(cases)+len(randCases))
	for _, c := range append(append([]cs{}, cases...), randCases...) {
		reqs = append(reqs, req("classify_thrown_reason_code", map[string]any{"tool": "cave__edit", "name": c.name, "message": c.message}))
	}
	replies := runProbeLines(t, reqs)
	all := append(append([]cs{}, cases...), randCases...)
	for i, c := range all {
		want := string(runtime.ClassifyThrownReasonCode("cave__edit", c.name, c.message))
		got := mustStr(t, replies[i])
		if got != want {
			t.Fatalf("case %d name=%q message=%q: blood=%q go=%q", i, c.name, c.message, got, want)
		}
	}

	kinds := []any{"Error", "TypeError", "RangeError", "SyntaxError", "ReferenceError", "CloudflareChallengeError", "WeirdCustom", "", nil, 123, true, []any{"Error"}, map[string]any{"name": "Error"}}
	r2 := rand.New(rand.NewSource(20261226))
	for i := 0; i < 400; i++ {
		kinds = append(kinds, randUnicode(r2, 12))
	}
	kindReqs := make([]probeRequest, len(kinds))
	for i, k := range kinds {
		kindReqs[i] = req("normalize_thrown_kind", map[string]any{"name": k})
	}
	kindReplies := runProbeLines(t, kindReqs)
	for i, k := range kinds {
		want := runtime.NormalizeThrownKind(k)
		got := mustStr(t, kindReplies[i])
		if got != want {
			t.Fatalf("kind %d %#v: blood=%q go=%q", i, k, got, want)
		}
	}
}

func TestSanitizers(t *testing.T) {
	known := []string{"cave__ls", "cave__read", "cave__edit"}
	runtime.SetKnownToolNames(known)
	t.Cleanup(func() { runtime.SetKnownToolNames(nil) })
	names := []any{"cave__ls", "cave__edit", "cave__evil", "", 123, nil, true, []any{"cave__ls"}, map[string]any{}}
	r := rand.New(rand.NewSource(20261227))
	for i := 0; i < 500; i++ {
		names = append(names, randUnicode(r, 10))
	}
	reqs := []probeRequest{req("set_known_tool_names", map[string]any{"names": known})}
	for _, n := range names {
		reqs = append(reqs, req("sanitize_tool_name", map[string]any{"name": n}))
	}
	replies := runProbeLines(t, reqs)
	if !mustBool(t, replies[0]) {
		t.Fatal("set_known_tool_names failed")
	}
	for i, n := range names {
		want := runtime.SanitizeToolName(n)
		got := mustStr(t, replies[i+1])
		if got != want {
			t.Fatalf("sanitize_tool_name %d %#v: blood=%q go=%q", i, n, got, want)
		}
	}

	modes := []any{"off", "hint", "enforce", "strict", "weird", "", " OFF ", nil, 0, true, []any{"off"}}
	for i := 0; i < 500; i++ {
		modes = append(modes, randUnicode(r, 8))
	}
	modeReqs := make([]probeRequest, len(modes))
	for i, m := range modes {
		modeReqs[i] = req("sanitize_mode", map[string]any{"raw": m})
	}
	modeReplies := runProbeLines(t, modeReqs)
	for i, m := range modes {
		want := runtime.SanitizeMode(m)
		got := mustStr(t, modeReplies[i])
		if got != want {
			t.Fatalf("sanitize_mode %d %#v: blood=%q go=%q", i, m, got, want)
		}
	}
}

func randomJSONValue(r *rand.Rand) any {
	switch r.Intn(6) {
	case 0:
		return nil
	case 1:
		return r.Intn(2) == 0
	case 2:
		return float64(r.Intn(1000) - 500)
	case 3:
		return randUnicode(r, 8)
	case 4:
		n := r.Intn(4)
		arr := make([]any, n)
		for i := range arr {
			arr[i] = randUnicode(r, 4)
		}
		return arr
	default:
		m := map[string]any{}
		for i := 0; i < r.Intn(3); i++ {
			m[randUnicode(r, 3)] = randUnicode(r, 3)
		}
		return m
	}
}

func TestSummarizeArgs(t *testing.T) {
	curated := []struct {
		args  map[string]any
		props []string
	}{
		{map[string]any{"file_path": "f", "limit": 3, "bogus": 1, "__sessionId": "s"}, []string{"file_path", "limit"}},
		{nil, []string{"path"}},
		{map[string]any{}, []string{}},
		{map[string]any{"__x": 1, "__y": nil}, []string{"__x"}},
		{map[string]any{"a": []any{}, "b": map[string]any{}, "c": true, "d": nil}, []string{"a", "b", "c", "d"}},
	}
	r := rand.New(rand.NewSource(20261228))
	keysPool := []string{"file_path", "path", "limit", "offset", "edits", "query", "é", "😀", "__sessionId", "__internal", "unknown", "A"}
	randCases := make([]struct {
		args  map[string]any
		props []string
	}, 2200)
	for i := range randCases {
		args := map[string]any{}
		for j := 0; j < r.Intn(8); j++ {
			args[keysPool[r.Intn(len(keysPool))]] = randomJSONValue(r)
		}
		nprops := r.Intn(6)
		props := make([]string, nprops)
		for j := range props {
			props[j] = keysPool[r.Intn(len(keysPool))]
		}
		randCases[i] = struct {
			args  map[string]any
			props []string
		}{args, props}
	}
	reqs := make([]probeRequest, 0, len(curated)+len(randCases))
	for _, c := range curated {
		reqs = append(reqs, req("summarize_args", map[string]any{"args": c.args, "schema_props": c.props}))
	}
	for _, c := range randCases {
		reqs = append(reqs, req("summarize_args", map[string]any{"args": c.args, "schema_props": c.props}))
	}
	replies := runProbeLines(t, reqs)
	for i, c := range curated {
		var probeSummary struct {
			Keys         []string          `json:"keys"`
			Types        map[string]string `json:"types"`
			Count        int64             `json:"count"`
			UnknownCount int64             `json:"unknownCount"`
		}
		raw, _ := json.Marshal(replies[i].Result)
		if err := json.Unmarshal(raw, &probeSummary); err != nil {
			t.Fatalf("decode summary: %v", err)
		}
		want := runtime.SummarizeArgs(c.args, c.props)
		if strings.Join(probeSummary.Keys, ",") != strings.Join(want.Keys, ",") || probeSummary.Count != want.Count || probeSummary.UnknownCount != want.UnknownCount || len(probeSummary.Types) != len(want.Types) {
			t.Fatalf("curated %d: blood=%+v go=%+v", i, probeSummary, want)
		}
		for k, v := range want.Types {
			if probeSummary.Types[k] != v {
				t.Fatalf("curated %d type %q: blood=%q go=%q", i, k, probeSummary.Types[k], v)
			}
		}
	}
	for i, c := range randCases {
		var probeSummary struct {
			Keys         []string          `json:"keys"`
			Types        map[string]string `json:"types"`
			Count        int64             `json:"count"`
			UnknownCount int64             `json:"unknownCount"`
		}
		raw, _ := json.Marshal(replies[len(curated)+i].Result)
		if err := json.Unmarshal(raw, &probeSummary); err != nil {
			t.Fatalf("decode summary: %v", err)
		}
		want := runtime.SummarizeArgs(c.args, c.props)
		if strings.Join(probeSummary.Keys, ",") != strings.Join(want.Keys, ",") || probeSummary.Count != want.Count || probeSummary.UnknownCount != want.UnknownCount || len(probeSummary.Types) != len(want.Types) {
			t.Fatalf("random %d: blood=%+v go=%+v", i, probeSummary, want)
		}
		for k, v := range want.Types {
			if probeSummary.Types[k] != v {
				t.Fatalf("random %d type %q: blood=%q go=%q", i, k, probeSummary.Types[k], v)
			}
		}
	}
}

func TestDeriveOperation(t *testing.T) {
	curated := []struct {
		tool string
		args map[string]any
	}{
		{"cave__edit", map[string]any{"edits": []any{}}},
		{"cave__edit", map[string]any{"delete": true}},
		{"cave__edit", map[string]any{"delete": false, "insert_before": 3}},
		{"cave__edit", map[string]any{"insert_before": nil}},
		{"cave__edit", map[string]any{"start_line": nil}},
		{"cave__edit", map[string]any{"end_line": 1}},
		{"cave__edit", map[string]any{"old_string": "x"}},
		{"cave__edit", map[string]any{"old_string": ""}},
		{"cave__edit", map[string]any{}},
		{"cave__edit", map[string]any{"edits": []byte("abc")}},
		{"cave__read", map[string]any{"offset": 2}},
		{"cave__read", map[string]any{"limit": nil}},
		{"cave__read", map[string]any{}},
		{"cave__ls", map[string]any{"path": "x"}},
		{"cave__edit", nil},
	}
	r := rand.New(rand.NewSource(20261229))
	tools := []string{"cave__edit", "cave__read", "cave__ls", "other", ""}
	keysPool := []string{"edits", "delete", "insert_before", "start_line", "end_line", "old_string", "offset", "limit", "path"}
	randomCases := make([]struct {
		tool string
		args map[string]any
	}, 2400)
	for i := range randomCases {
		args := map[string]any{}
		for j := 0; j < r.Intn(5); j++ {
			args[keysPool[r.Intn(len(keysPool))]] = randomJSONValue(r)
		}
		randomCases[i] = struct {
			tool string
			args map[string]any
		}{tools[r.Intn(len(tools))], args}
	}
	reqs := make([]probeRequest, 0, len(curated)+len(randomCases))
	for _, c := range curated {
		reqs = append(reqs, req("derive_operation", map[string]any{"tool": c.tool, "args": c.args}))
	}
	for _, c := range randomCases {
		reqs = append(reqs, req("derive_operation", map[string]any{"tool": c.tool, "args": c.args}))
	}
	replies := runProbeLines(t, reqs)
	all := append(append([]struct {
		tool string
		args map[string]any
	}{}, curated...), randomCases...)
	for i, c := range all {
		want := runtime.DeriveOperation(c.tool, c.args)
		got := mustOptStr(t, replies[i])
		if (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Fatalf("case %d tool=%q args=%#v: blood=%v go=%v", i, c.tool, c.args, got, want)
		}
	}
}

func TestHashes(t *testing.T) {
	r := rand.New(rand.NewSource(20261230))
	sessions := []string{"", "test-session", "é😀\u00a0", strings.Repeat("abc", 300)}
	for i := 0; i < 800; i++ {
		sessions = append(sessions, randUnicode(r, 80))
	}
	reqs := make([]probeRequest, len(sessions))
	for i, s := range sessions {
		reqs[i] = req("session_hash_for", map[string]any{"session_id": s})
	}
	replies := runProbeLines(t, reqs)
	for i, s := range sessions {
		want := runtime.SessionHashFor(s)
		got := mustStr(t, replies[i])
		if got != want {
			t.Fatalf("session hash %d %q: blood=%q go=%q", i, s, got, want)
		}
		if len(got) != 16 {
			t.Fatalf("session hash len = %d", len(got))
		}
	}

	fileCases := []map[string]any{
		nil,
		{},
		{"path": ""},
		{"file_path": "/nope/secret/f.txt"},
		{"file_path": "b", "path": "a"},
		{"file_paths": []any{"b", "a", 3, nil, ""}},
		{"edits": []any{map[string]any{"file_path": "z"}, nil, 5, map[string]any{"file_path": ""}, map[string]any{"file_path": "a"}}},
		{"file_path": "é", "path": "😀", "file_paths": []any{"z"}},
		{"file_path": 123, "path": true, "file_paths": "not-array", "edits": map[string]any{}},
	}
	randFiles := make([]map[string]any, 2000)
	for i := range randFiles {
		m := map[string]any{}
		if r.Intn(2) == 0 {
			m["file_path"] = randUnicode(r, 12)
		}
		if r.Intn(2) == 0 {
			m["path"] = randUnicode(r, 12)
		}
		if r.Intn(3) == 0 {
			arr := make([]any, r.Intn(4))
			for j := range arr {
				arr[j] = randUnicode(r, 6)
			}
			m["file_paths"] = arr
		}
		if r.Intn(3) == 0 {
			arr := make([]any, r.Intn(3))
			for j := range arr {
				if r.Intn(4) == 0 {
					arr[j] = nil
				} else {
					arr[j] = map[string]any{"file_path": randUnicode(r, 6)}
				}
			}
			m["edits"] = arr
		}
		randFiles[i] = m
	}
	allFiles := append(append([]map[string]any{}, fileCases...), randFiles...)
	freqs := make([]probeRequest, len(allFiles))
	for i, m := range allFiles {
		freqs[i] = req("file_hash_for", map[string]any{"args": m})
	}
	freplies := runProbeLines(t, freqs)
	for i, m := range allFiles {
		want := runtime.FileHashFor(m)
		got := mustOptStr(t, freplies[i])
		if (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Fatalf("file hash %d %#v: blood=%v go=%v", i, m, got, want)
		}
	}
}

func TestLoggingEnabled(t *testing.T) {
	values := []string{"", "0", "false", "FALSE", "off", "OFF", "no", "No", "1", "true", "yes", " on ", "\u00a0off\u00a0", "\u0085off\u0085", "\t\n 0 \r", "wat"}
	for _, v := range values {
		t.Run("caller "+strings.ReplaceAll(v, "\n", "\\n"), func(t *testing.T) {
			env := map[string]string{"CAVE_TOOLS_ERROR_LOG": v}
			probeReply := runProbeEnv(t, "is_tool_error_logging_enabled", map[string]any{"env": env}, map[string]string{"CAVE_TOOLS_ERROR_LOG": "0"})
			want := runtime.IsToolErrorLoggingEnabled(env)
			got := mustBool(t, probeReply)
			if got != want {
				t.Fatalf("caller env %q: blood=%v go=%v", v, got, want)
			}
		})
		t.Run("process "+strings.ReplaceAll(v, "\n", "\\n"), func(t *testing.T) {
			t.Setenv("CAVE_TOOLS_ERROR_LOG", v)
			env := map[string]string{}
			probeReply := runProbeEnv(t, "is_tool_error_logging_enabled", map[string]any{"env": env}, map[string]string{"CAVE_TOOLS_ERROR_LOG": v})
			want := runtime.IsToolErrorLoggingEnabled(nil)
			got := mustBool(t, probeReply)
			if got != want {
				t.Fatalf("process env %q: blood=%v go=%v", v, got, want)
			}
		})
	}
	// Empty caller value wins over a disabling process env.
	t.Setenv("CAVE_TOOLS_ERROR_LOG", "0")
	env := map[string]string{"CAVE_TOOLS_ERROR_LOG": ""}
	if got := mustBool(t, runProbeEnv(t, "is_tool_error_logging_enabled", map[string]any{"env": env}, map[string]string{"CAVE_TOOLS_ERROR_LOG": "0"})); got != runtime.IsToolErrorLoggingEnabled(env) || !got {
		t.Fatalf("caller empty override: blood=%v go=%v", got, runtime.IsToolErrorLoggingEnabled(env))
	}
}

func TestFirstTextAndUTF16AndValidUTF8(t *testing.T) {
	results := []any{
		nil,
		map[string]any{},
		map[string]any{"content": "not-array"},
		map[string]any{"content": []any{}},
		map[string]any{"content": []any{map[string]any{"type": "image", "data": "x"}}},
		map[string]any{"content": []any{map[string]any{"type": "image"}, map[string]any{"type": "text", "text": "hello"}}},
		map[string]any{"content": []any{map[string]any{"type": "text", "text": 42}, map[string]any{"type": "text", "text": "second"}}},
		map[string]any{"content": []any{map[string]any{"type": "text", "text": "a😀b"}}},
		map[string]any{"content": []any{"not-object", map[string]any{"type": "text", "text": ""}}},
		map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.Repeat("😀", 600)}}},
	}
	r := rand.New(rand.NewSource(20261231))
	randResults := make([]any, 600)
	for i := range randResults {
		blocks := make([]any, r.Intn(5))
		for j := range blocks {
			if r.Intn(5) == 0 {
				blocks[j] = "junk"
			} else if r.Intn(3) == 0 {
				blocks[j] = map[string]any{"type": "image", "data": "xx"}
			} else if r.Intn(4) == 0 {
				blocks[j] = map[string]any{"type": "text", "text": r.Intn(100)}
			} else {
				blocks[j] = map[string]any{"type": "text", "text": randUnicode(r, 30)}
			}
		}
		randResults[i] = map[string]any{"content": blocks}
	}
	allResults := append(append([]any{}, results...), randResults...)
	limits := []int{1000, 0, 1, 2, 3, 5, 1000}
	reqs := make([]probeRequest, 0, len(allResults)*len(limits))
	type tc struct {
		res any
		max int
	}
	var tcs []tc
	for _, res := range allResults {
		for _, limit := range limits {
			reqs = append(reqs, req("first_text", map[string]any{"result": res, "max_chars": limit}))
			tcs = append(tcs, tc{res, limit})
		}
	}
	replies := runProbeLines(t, reqs)
	for i, c := range tcs {
		want := goFirstText(c.res, c.max)
		got := mustStr(t, replies[i])
		if got != want {
			t.Fatalf("first_text %d max=%d: blood=%q go=%q", i, c.max, got, want)
		}
	}

	// Direct UTF-16 slice comparison.
	slices := []string{"", "abc", "a😀b", strings.Repeat("😀", 10), "éü😀"}
	sreqs := []probeRequest{}
	var sargs [][2]any
	for i := 0; i < 500; i++ {
		s := randUnicode(r, 12)
		for _, end := range []int{0, 1, 2, 3, 4, 7, r.Intn(25)} {
			sreqs = append(sreqs, req("js_slice_utf16", map[string]any{"s": s, "end": end}))
			sargs = append(sargs, [2]any{s, end})
		}
	}
	for _, s := range slices {
		for _, end := range []int{0, 1, 2, 3, 4} {
			sreqs = append(sreqs, req("js_slice_utf16", map[string]any{"s": s, "end": end}))
			sargs = append(sargs, [2]any{s, end})
		}
	}
	sreplies := runProbeLines(t, sreqs)
	for i, a := range sargs {
		s := a[0].(string)
		end := a[1].(int)
		want := goJSSliceUTF16(s, end)
		got := mustStr(t, sreplies[i])
		if got != want {
			t.Fatalf("js_slice_utf16 %q %d: blood=%q go=%q", s, end, got, want)
		}
	}

	// strings.ToValidUTF8 parity on raw bytes.
	var hexCases []string
	rawCases := [][]byte{
		{}, []byte("hello"), []byte("café"), {0xff, 0xff}, {0xff, 'a'}, {0xe2, 0x82}, {0xe2, 0x82, 'a'},
		{0x80, 0x80}, {0xed, 0xa0, 0x80}, {0xf0, 0x9f, 0x98}, {0xc0, 0x80}, {0xff, 0xe2, 0x82},
		{0xe2, 0x82, 0xff}, {0xff, 0xef, 0xbf, 0xbd}, {0xed, 0xa0, 0x80, 'a'},
	}
	for i := 0; i < 1500; i++ {
		n := r.Intn(20)
		b := make([]byte, n)
		for j := range b {
			switch i % 4 {
			case 0:
				b[j] = byte(r.Intn(256))
			case 1:
				b[j] = byte(0x80 + r.Intn(0x80))
			case 2:
				b[j] = []byte("abcé😀")[r.Intn(len([]byte("abcé😀")))]
			default:
				b[j] = byte(0xc0 + r.Intn(0x40))
			}
		}
		rawCases = append(rawCases, b)
	}
	for _, b := range rawCases {
		hexCases = append(hexCases, hexOf(b))
	}
	ureqs := make([]probeRequest, len(hexCases))
	for i, h := range hexCases {
		ureqs[i] = req("to_valid_utf8", map[string]any{"hex": h})
	}
	ureplies := runProbeLines(t, ureqs)
	for i, b := range rawCases {
		want := strings.ToValidUTF8(string(b), "\uFFFD")
		got := mustStr(t, ureplies[i])
		if got != want {
			t.Fatalf("to_valid_utf8 %x: blood=%q go=%q", b, got, want)
		}
	}

	// stripErrorPrefix parity
	pre := []string{"", "error: x", "  ERROR :  y", "Error:error:z", "e: x", " error:x\n", "error:é", "x error: y"}
	preReqs := make([]probeRequest, len(pre))
	for i, s := range pre {
		preReqs[i] = req("strip_error_prefix", map[string]any{"text": s})
	}
	preReplies := runProbeLines(t, preReqs)
	for i, s := range pre {
		want := goStripErrorPrefix(s)
		got := mustStr(t, preReplies[i])
		if got != want {
			t.Fatalf("strip_error_prefix %q: blood=%q go=%q", s, got, want)
		}
	}
}

func hexOf(b []byte) string {
	const hexdigits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = hexdigits[v>>4]
		out[i*2+1] = hexdigits[v&15]
	}
	return string(out)
}
