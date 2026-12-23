//go:build parityblood

package dispatchparity

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestUnicodeCRLFBOMInvalidUTF8PureParity(t *testing.T) {
	p := newPair(t, t.TempDir(), nil)

	rawByteInputs := [][]byte{
		nil,
		{},
		[]byte("   \r\n\t  "),
		[]byte("\uFEFF{\"a\":1}"), // UTF-8 BOM is NOT unicode.White_Space -> bytes.TrimSpace keeps it -> zod number
		[]byte("\u0085{\"a\":1}"), // NEL IS unicode.White_Space -> trimmed -> object
		[]byte("\u00a0\u2003{\"a\":1}\u3000\u2028\u2029"),
		[]byte("{\"s\":\"-0 1e5 -0.5\",\"n\":-0,\"m\":1.50,\"e\":1e0}"),
		[]byte("{\"s\":\"escaped quote \\\" -0 \\\\ 1e5\"}"),
		[]byte("{\"s\":\"backslash at end of string\\\\\"}"),
		[]byte("{\"s\":\"lone surrogate \\ud800 and \\udfff and pair \\ud83d\\ude00\"}"),
		[]byte("{\"s\":\"é😀\r\n世界\"}"),
		// Invalid UTF-8 inside strings (Go encoding/json replaces invalid bytes with U+FFFD).
		{'{', '"', 's', '"', ':', '"', 0xff, 0xfe, 'x', '"', '}'},
		{'{', '"', 's', '"', ':', '"', 0xe2, 0x82, '"', '}', ' '},  // truncated 3-byte sequence before quote
		{'{', '"', 's', '"', ':', '"', 0xed, 0xa0, 0x80, '"', '}'}, // raw UTF-8 encoded surrogate bytes (invalid UTF-8)
		// Invalid UTF-8 at trim boundaries -> DecodeRune RuneError size 1 -> TrimSpace stops immediately.
		{0xe2, 0x80, '{', '"', 'a', '"', ':', '1', '}'},
		{0xe3, 0x80, '{', '"', 'a', '"', ':', '1', '}'},
		{'{', '"', 'a', '"', ':', '1', '}', 0xc2},
		{'{', '"', 'a', '"', ':', '1', '}', 0xe2, 0x80},
		// Escaped backslash before invalid byte and quote handling outside strings.
		{'{', '"', 's', '"', ':', '"', '\\', 0xff, '"', '}', ' ', '1'},
		{'n', 'u', 'l', 'l', 0xff},
		{'n', 0xff, 'u', 'l', 'l'},
		[]byte(`{"a":"\\","b":"-0"}`),
		[]byte(`{"a":"\\\\","b":"-0"}`),
	}
	for i, raw := range rawByteInputs {
		h := hex.EncodeToString(raw)
		for _, fn := range []string{"raw_json_clean_for_daemon", "decode_call_arguments_detailed", "decode_call_arguments"} {
			if _, _, err := p.compareRaw(fn, map[string]any{"raw_hex": h}, false); err != nil {
				t.Fatalf("raw case %d (%x) fn=%s: %v", i, raw, fn, err)
			}
		}
	}

	// Direct nasty strings for jsString / sessionIDFromMeta / zodArgumentsError / normalizePaths.
	jsVals := []any{
		"é😀\r\n\uFEFF\u0085\u2028\u2029<>&\"\\",
		[]any{nil, "a", nil, []any{nil, 1, true}, map[string]any{"x": 1}, "é😀"},
		[]any{[]any{[]any{nil, "x"}, nil}, 2.5},
		json.RawMessage("1e400"), json.RawMessage("-1e400"), json.RawMessage("-0"), json.RawMessage("1e21"), json.RawMessage("1e-7"),
	}
	for i, v := range jsVals {
		if _, _, err := p.compareRaw("js_string", map[string]any{"value": v}, false); err != nil {
			t.Fatalf("js_string %d: %v", i, err)
		}
		meta := map[string]any{"sessionID": v, "ai.opencode/sessionID": nil}
		if _, _, err := p.compareRaw("session_id_from_meta", map[string]any{"meta": meta}, false); err != nil {
			t.Fatalf("session_id_from_meta %d: %v", i, err)
		}
	}

	for _, recv := range []string{"null", "array", "string", "boolean", "number", "é😀\"\\<>&\r\n\u2028\u2029\uFEFF", "\x00\x1f"} {
		if _, _, err := p.compareRaw("zod_arguments_error", map[string]any{"received": recv}, false); err != nil {
			t.Fatalf("zod received %q: %v", recv, err)
		}
	}

	cwd := "/tmp/café-😀-世界"
	pathArgs := []map[string]any{
		{"file_path": "é😀/../世界/./x.txt", "path": "sub\\win.txt", "edits": []any{
			map[string]any{"file_path": "é/😀.txt", "content": "é😀"},
			map[string]any{"file_path": ""},
			map[string]any{"file_path": nil},
			map[string]any{"file_path": 123},
		}},
		{"file_paths": []any{"é.txt", "😀/a", "\r\n", "  spaced  ", "\uFEFFbom.txt"}},
	}
	for _, name := range allSeventeenNames {
		for _, a := range pathArgs {
			if _, _, err := p.compareRaw("normalize_paths", map[string]any{"name": name, "args": a, "cwd": cwd}, false); err != nil {
				t.Fatalf("normalize_paths %s: %v", name, err)
			}
		}
	}
}

func TestUnicodeInvalidUTF8FileToolsParity(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "cwd-café-😀")
	_ = os.MkdirAll(cwd, 0o755)

	// File with UTF-8 BOM + CRLF + accents + emoji.
	_ = os.WriteFile(filepath.Join(cwd, "bom-crlf.txt"), append([]byte{0xEF, 0xBB, 0xBF}, []byte("línea uno\r\n😀😀😀 línea dos\r\ntercera\r\n")...), 0o600)
	// File with invalid UTF-8 bytes mixed with valid text and accents.
	_ = os.WriteFile(filepath.Join(cwd, "invalid-bytes.txt"), []byte{'l', '1', ' ', 0xff, 0xfe, ' ', 'x', '\n', 'l', '2', ' ', 0xc3, ' ', 0xe2, 0x82, '\n', 'é', ' ', 'n', 'e', 'e', 'd', 'l', 'e', '\n'}, 0o600)
	// Binary file with NUL byte.
	_ = os.WriteFile(filepath.Join(cwd, "with-nul.bin"), []byte{'a', 0x00, 'b', '\n', 0xff, 0x00, '\n'}, 0o600)
	// Directory entry whose filename itself has invalid UTF-8 bytes (Linux allows arbitrary non-NUL bytes).
	_ = os.WriteFile(filepath.Join(cwd, string([]byte{'b', 'a', 'd', 0xff, 0xfe, '.', 't', 'x', 't'})), []byte("badname content\n"), 0o600)

	pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"})
	part := map[string]any{"session_id": "u8", "cwd": cwd, "env": map[string]any{"PATH": "<PATH>"}}

	steps := []seqStep{
		{args: seqCall("cave__read", map[string]any{"file_path": "bom-crlf.txt"}, "present", part, pe)},
		{args: seqCall("cave__read", map[string]any{"file_path": "bom-crlf.txt", "line_numbers": true, "force": true}, "present", part, pe)},
		{args: seqCall("cave__read", map[string]any{"file_path": "invalid-bytes.txt"}, "present", part, pe)},
		{args: seqCall("cave__read", map[string]any{"file_path": "invalid-bytes.txt", "line_numbers": true}, "present", part, pe)},
		{args: seqCall("cave__read", map[string]any{"file_path": "with-nul.bin"}, "present", part, pe)},
		{args: seqCall("cave__find", map[string]any{"pattern": "*.txt"}, "present", part, pe), sortWireLines: true},
		{args: seqCall("cave__grep", map[string]any{"pattern": "needle", "path": "invalid-bytes.txt"}, "present", part, pe)},
		{args: seqCall("cave__edit", map[string]any{"file_path": "bom-crlf.txt", "old_string": "línea dos", "new_string": "LÍNEA DOS 🚀"}, "present", part, pe)},
		{args: seqCall("cave__read", map[string]any{"file_path": "bom-crlf.txt", "line_numbers": true, "force": true}, "present", part, pe)},
		{args: seqCall("cave__edit", map[string]any{"file_path": "bom-crlf.txt", "start_line": 2, "end_line": 2, "content": "ranged 😀\r\nextra", "line_numbers": true}, "present", part, pe)},
	}
	must := map[int]string{
		0: "línea uno",
		2: "n",
	}
	// First run everything except ls on invalid-UTF-8 filename strictly byte-for-byte.
	runRichSequence(t, "unicode-invalid-utf8-files", cwd, steps, must, false, []any{}, pe)

	// Separately compare ls on directory containing invalid-UTF-8 filename: decoded result
	// must be deeply identical, and record exact wire-escape difference for report.
	p := newPair(t, cwd, nil)
	lsM := seqCall("cave__ls", map[string]any{"path": "."}, "present", part, pe)
	gl, err := p.goP.call("call_tool", substituteTokens(lsM, p.goEnv).(map[string]any))
	if err != nil {
		t.Fatal(err)
	}
	bl, err := p.bloodP.call("call_tool", substituteTokens(lsM, p.bloodEnv).(map[string]any))
	if err != nil {
		t.Fatal(err)
	}
	gw, _, _, _ := callWireParts(gl)
	bw, _, _, _ := callWireParts(bl)
	var gv, bv any
	if json.Unmarshal([]byte(gw), &gv) != nil || json.Unmarshal([]byte(bw), &bv) != nil {
		t.Fatal("wire JSON failed to parse")
	}
	if !reflect.DeepEqual(gv, bv) {
		t.Fatalf("ls decoded tool result differs on invalid-UTF-8 filename:\ngo=%s\nblood=%s", gw, bw)
	}
	if gw == bw {
		t.Logf("ls invalid-UTF-8 filename wire bytes identical too: %s", gw)
	} else {
		t.Logf("KNOWN WIRE ESCAPE DIFF ls on invalid-UTF-8 filename (input %s):\ninput=%s\ngo wire  =%s\nblood wire=%s\ndecoded results are reflect.DeepEqual", cwd, mustJSON(lsM["args"]), gw, bw)
		if err := os.MkdirAll("/tmp/opencode", 0o755); err == nil {
			_ = os.WriteFile("/tmp/opencode/ls_wire_escape_evidence.json", []byte(mustJSON(map[string]any{
				"input": lsM["args"], "go_wire": gw, "blood_wire": bw,
			})), 0o644)
		}
	}
}
