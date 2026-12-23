//go:build parityblood

package statsparity

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

func TestConstants(t *testing.T) {
	pe := newProbeEnv(t)
	raw := runProbe(t, pe.env, "contract_consts", nil)
	want := map[string]any{
		"defaultSession":         compression.DefaultSession,
		"defaultDeliveryKey":     compression.DefaultDeliveryKey,
		"readStub":               compression.ReadStub,
		"budgetFastPathMaxBytes": compression.BudgetFastPathMaxBytes,
	}
	assertSameJSON(t, "constants", want, raw)
}

func TestPureExactCases(t *testing.T) {
	pe := newProbeEnv(t)

	// Collapse/blank/ansi/truncate assertions from TestLineCompaction.
	spamLines := make([]string, 0, 31)
	for i := 1; i <= 30; i++ {
		spamLines = append(spamLines, "2026-08-21T10:00:00Z INFO GET /api/users 200 12ms req="+itoa(i)+" user=42")
	}
	spamLines = append(spamLines, "2026-08-21T10:00:01Z ERROR upstream refused the connection")
	spam := strings.Join(spamLines, "\n")

	inputs := []string{spam, "short\nunique\nlines\n", numericLines(50), "a\n\n\n\nb", "a\r\n\r\n\r\nb", "\x1b[31mred\x1b[0m plain", "", "a\r\n\r\nb"}
	raw := runProbe(t, pe.env, "collapse_repeated_lines", map[string]any{"inputs": inputs})
	want := make([]string, 0, len(inputs))
	for _, s := range inputs {
		want = append(want, compression.CollapseRepeatedLines(s))
	}
	assertSameJSON(t, "collapse_repeated_lines", want, raw)

	blankInputs := []string{"a\n\n\n\nb", "a\r\n\r\n\r\nb", "", "a\n\nb", "\n\n\n", "a\rb\r\n\r\n\r\nc", "a\n\r\n\n\r\nb"}
	raw = runProbe(t, pe.env, "collapse_blank_lines", map[string]any{"inputs": blankInputs})
	want = make([]string, 0, len(blankInputs))
	for _, s := range blankInputs {
		want = append(want, compression.CollapseBlankLines(s))
	}
	assertSameJSON(t, "collapse_blank_lines", want, raw)

	ansiInputs := []string{"\x1b[31mred\x1b[0m plain", "plain", "\u001b[2K\u001b[1;1Hmove", "小区\u009b31m红色\u009b0m"}
	raw = runProbe(t, pe.env, "strip_ansi", map[string]any{"inputs": ansiInputs})
	want = make([]string, 0, len(ansiInputs))
	for _, s := range ansiInputs {
		want = append(want, compression.StripAnsi(s))
	}
	assertSameJSON(t, "strip_ansi", want, raw)

	// TruncateLines JS number semantics.
	truncCases := []map[string]any{
		{"text": "a\nb\nc\nd\ne\nf", "max_lines": 4, "head_lines": 2, "tail_lines": 1},
		{"text": "a\nb\nc\nd\ne\nf", "max_lines": 4, "head_lines": 1.5, "tail_lines": 1.25},
		{"text": "a\nb\nc\nd\ne\nf", "max_lines": "Infinity", "head_lines": 1, "tail_lines": 1},
		{"text": "a\nb\nc\nd\ne\nf", "max_lines": "NaN", "head_lines": 1, "tail_lines": 1},
		{"text": "a\nb\nc\nd\ne\nf", "max_lines": 3, "head_lines": -2, "tail_lines": -1},
		{"text": "", "max_lines": 0, "head_lines": 0, "tail_lines": 0},
	}
	raw = runProbe(t, pe.env, "truncate_lines", map[string]any{"cases": truncCases})
	want = []string{
		compression.TruncateLines("a\nb\nc\nd\ne\nf", 4, 2, 1),
		compression.TruncateLines("a\nb\nc\nd\ne\nf", 4, 1.5, 1.25),
		compression.TruncateLines("a\nb\nc\nd\ne\nf", math.Inf(1), 1, 1),
		compression.TruncateLines("a\nb\nc\nd\ne\nf", math.NaN(), 1, 1),
		compression.TruncateLines("a\nb\nc\nd\ne\nf", 3, -2, -1),
		compression.TruncateLines("", 0, 0, 0),
	}
	assertSameJSON(t, "truncate_lines", want, raw)

	// TruncateChars JS number semantics and Unicode slicing.
	charCases := []map[string]any{
		{"text": "short", "max_chars": "Infinity", "head_lines": 1, "tail_lines": 1},
		{"text": "a\nb", "max_chars": -5, "head_lines": 0, "tail_lines": 0},
		{"text": "a😀b", "max_chars": 2, "head_lines": 0, "tail_lines": 0},
		{"text": "😀😀😀😀😀", "max_chars": 5, "head_lines": 1, "tail_lines": 1},
		{"text": "a\nb\nc\nd\ne\nf", "max_chars": 10, "head_lines": 1, "tail_lines": 1},
	}
	raw = runProbe(t, pe.env, "truncate_chars", map[string]any{"cases": charCases})
	want = []string{
		compression.TruncateChars("short", math.Inf(1), 1, 1),
		compression.TruncateChars("a\nb", -5, 0, 0),
		compression.TruncateChars("a😀b", 2, 0, 0),
		compression.TruncateChars("😀😀😀😀😀", 5, 1, 1),
		compression.TruncateChars("a\nb\nc\nd\ne\nf", 10, 1, 1),
	}
	assertSameJSON(t, "truncate_chars", want, raw)

	// ReductionPercent / EfficiencyMeter from TestLineCompaction.
	raw = runProbe(t, pe.env, "reduction_percent", map[string]any{"cases": []map[string]any{
		{"raw_chars": 100, "saved_chars": 25},
		{"raw_chars": 0, "saved_chars": 0},
		{"raw_chars": 10, "saved_chars": 4, "dedup_saved_chars": 10},
		{"raw_chars": -10, "saved_chars": 3},
	}})
	assertSameJSON(t, "reduction_percent", []any{
		compression.ReductionPercent(100, 25),
		compression.ReductionPercent(0, 0),
		compression.ReductionPercent(10, 4, 10),
		compression.ReductionPercent(-10, 3),
	}, raw)

	raw = runProbe(t, pe.env, "efficiency_meter", map[string]any{"cases": []map[string]any{
		{"percent": 50},
		{"percent": 50, "width": 10},
		{"percent": 0},
		{"percent": 100, "width": 5},
		{"percent": 150, "width": 5},
		{"percent": -1, "width": 5},
	}})
	assertSameJSON(t, "efficiency_meter", []any{
		compression.EfficiencyMeter(50),
		compression.EfficiencyMeter(50, 10),
		compression.EfficiencyMeter(0),
		compression.EfficiencyMeter(100, 5),
		compression.EfficiencyMeter(150, 5),
		compression.EfficiencyMeter(-1, 5),
	}, raw)

	// FitsBudget defaults and oversized text.
	raw = runProbe(t, pe.env, "fits_budget", map[string]any{"cases": []map[string]any{
		{"text": "hello\nworld", "tool": "read"},
		{"text": strings.Repeat("x", 60000), "tool": "read"},
		{"text": "hello", "tool": "no-such-tool", "max_bytes": 0},
		{"text": "", "tool": "no-such-tool", "max_bytes": 0},
	}})
	assertSameJSON(t, "fits_budget", []any{
		compression.FitsBudget("hello\nworld", "read"),
		compression.FitsBudget(strings.Repeat("x", 60000), "read"),
		compression.FitsBudget("hello", "no-such-tool", 0),
		compression.FitsBudget("", "no-such-tool", 0),
	}, raw)

	// CompactJSON / CompactJSONL / ExtractStructuredData.
	prettyJSON := "{\n  \"name\": \"cave-tools\",\n  \"version\": 3,\n  \"tags\": [\"a\", \"b\"]\n}"
	jsonInputs := []string{
		prettyJSON,
		"{ \"a\": 1 }\n{ \"b\": 2 }\n\n{ \"c\": 3 }",
		`{"a":1,"b":[2,3]}`,
		"{\n  \"msg\": \"hello   world\\n\\ttab\"\n}",
		`{"a":}`,
		"not json",
		"  [1, 2, 3]  ",
		`{"a":"\u0041"}`,
	}
	raw = runProbe(t, pe.env, "compact_json", map[string]any{"inputs": jsonInputs})
	wantOpt := make([]any, 0, len(jsonInputs))
	for _, s := range jsonInputs {
		if r := compression.CompactJSON(s); r != nil {
			wantOpt = append(wantOpt, *r)
		} else {
			wantOpt = append(wantOpt, nil)
		}
	}
	assertSameJSON(t, "compact_json", wantOpt, raw)

	raw = runProbe(t, pe.env, "compact_jsonl", map[string]any{"inputs": jsonInputs})
	wantOpt = make([]any, 0, len(jsonInputs))
	for _, s := range jsonInputs {
		if r := compression.CompactJSONL(s); r != nil {
			wantOpt = append(wantOpt, *r)
		} else {
			wantOpt = append(wantOpt, nil)
		}
	}
	assertSameJSON(t, "compact_jsonl", wantOpt, raw)

	xmlInputs := []string{
		"not json",
		"<root>  <a>1</a>\n\n  <b>2</b>  </root>",
		`{" a " :  1}`,
		"  <x   a=\"1\"  />  ",
	}
	raw = runProbe(t, pe.env, "extract_structured_data", map[string]any{"cases": []map[string]any{
		{"text": xmlInputs[0], "command_hint": "ls"},
		{"text": xmlInputs[1], "command_hint": "ls"},
		{"text": xmlInputs[2], "command_hint": "ls"},
		{"text": xmlInputs[3], "command_hint": "ls"},
	}})
	assertSameJSON(t, "extract_structured_data", []any{
		compression.ExtractStructuredData(xmlInputs[0], "ls"),
		compression.ExtractStructuredData(xmlInputs[1], "ls"),
		compression.ExtractStructuredData(xmlInputs[2], "ls"),
		compression.ExtractStructuredData(xmlInputs[3], "ls"),
	}, raw)

	// Trim, countLines, hashContent, TruncateLongOutput.
	raw = runProbe(t, pe.env, "trim", map[string]any{"inputs": []string{"  a  ", "\u00a0a\u00a0", "\ufeffa\ufeff", "\u0085a", ""}})
	assertSameJSON(t, "trim", []any{
		caveTrim("  a  "),
		caveTrim("\u00a0a\u00a0"),
		caveTrim("\ufeffa\ufeff"),
		caveTrim("\u0085a"),
		caveTrim(""),
	}, raw)

	raw = runProbe(t, pe.env, "count_lines", map[string]any{"inputs": []string{"", "a", "a\n", "a\nb", "\n\n"}})
	assertSameJSON(t, "count_lines", []any{1, 1, 2, 2, 3}, raw)

	raw = runProbe(t, pe.env, "hash_content", map[string]any{"inputs": []string{"hello", "", "héllo"}})
	assertSameJSON(t, "hash_content", []any{
		compression.HashContent([]byte("hello")),
		compression.HashContent([]byte("")),
		compression.HashContent([]byte("héllo")),
	}, raw)
}

func TestStripLeadingRtkExact(t *testing.T) {
	pe := newProbeEnv(t)
	inputs := []string{
		"rtk git status",
		"FOO=1 rtk git status",
		"FOO=1 BAR=2 rtk git status",
		`"rtk git status"`,
		"'rtk git status'",
		"rtk rtk git status",
		"git status",
		"rtk",
		"  rtk   git status  ",
		"rtk.exe ls",
		"RTK ls",
		"`rtk` ls",
		"FOO='a b' rtk ls",
		`FOO="a b" rtk ls`,
		"FOO= rtk ls",
		"rtk\tls",
		"rtk",
		"",
		"rtk --help",
	}
	raw := runProbe(t, pe.env, "strip_leading_rtk", map[string]any{"inputs": inputs})
	want := make([][2]any, 0, len(inputs))
	for _, s := range inputs {
		v, ok := compression.StripLeadingRtk(s)
		want = append(want, [2]any{v, ok})
	}
	assertSameJSON(t, "strip_leading_rtk", want, raw)
}

func TestPassthroughPrefixExact(t *testing.T) {
	pe := newProbeEnv(t)
	inputs := []string{
		"echo hi",
		"FOO=1 BAR=2 git status --long",
		"/tmp/path arg",
		"~/file arg",
		"a\\b arg",
		"C:\\foo bar",
		"echo ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"FOO=1 echo B234567890123456789012345678901234",
		"  ",
		"echo " + strings.Repeat("x", 100),
		"bearer abcdefghijklmnop",
	}
	raw := runProbe(t, pe.env, "passthrough_prefix", map[string]any{"inputs": inputs})
	// Go's passthroughPrefix is private; exercise it through
	// RewriteCommandWithRtk's passthrough accounting with a fake rtk.
	fakeDir := t.TempDir()
	writeFakeRtk(t, fakeDir)
	t.Setenv("PATH", fakeDir+":"+osGetenv("PATH"))
	t.Setenv("FAKE_RTK_EMPTY", "1")
	compression.ResetStats(goCtx())
	compression.ResetRTKAvailabilityCache()
	want := make([]string, 0, len(inputs))
	for _, input := range inputs {
		compression.ResetStats(goCtx())
		compression.RewriteCommandWithRtk(goCtx(), input, false)
		entries := compression.GetRtkTopPassthrough(goCtx())
		if len(entries) == 0 {
			want = append(want, "")
		} else {
			want = append(want, entries[0].Prefix)
		}
	}
	assertSameJSON(t, "passthrough_prefix", want, raw)
}

func assertSameJSON(t *testing.T, label string, want any, raw json.RawMessage) {
	t.Helper()
	wantBytes, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("%s: marshal want: %v", label, err)
	}
	var wantGeneric, gotGeneric any
	dec1 := json.NewDecoder(strings.NewReader(string(wantBytes)))
	dec1.UseNumber()
	if err := dec1.Decode(&wantGeneric); err != nil {
		t.Fatalf("%s: decode want: %v", label, err)
	}
	dec2 := json.NewDecoder(strings.NewReader(string(raw)))
	dec2.UseNumber()
	if err := dec2.Decode(&gotGeneric); err != nil {
		t.Fatalf("%s: decode got %s: %v", label, raw, err)
	}
	wantJSON := mustJSON(t, wantGeneric)
	gotJSON := mustJSON(t, gotGeneric)
	if wantJSON != gotJSON {
		t.Fatalf("%s mismatch:\n want %s\n  got %s", label, wantJSON, gotJSON)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	negative := n < 0
	if negative {
		n = -n
	}
	digits := make([]byte, 0, 8)
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

func numericLines(n int) string {
	lines := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		lines = append(lines, itoa(i))
	}
	return strings.Join(lines, "\n")
}
