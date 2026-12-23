//go:build parityblood

package cliui

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/tools/applypatch"
	"github.com/groobybugs/cave-tools/go/internal/tools/bash"
	"github.com/groobybugs/cave-tools/go/internal/tools/bashstart"
	"github.com/groobybugs/cave-tools/go/internal/tools/bashstatus"
	"github.com/groobybugs/cave-tools/go/internal/tools/bashstop"
	"github.com/groobybugs/cave-tools/go/internal/tools/compress"
	"github.com/groobybugs/cave-tools/go/internal/tools/configure"
	"github.com/groobybugs/cave-tools/go/internal/tools/edit"
	"github.com/groobybugs/cave-tools/go/internal/tools/find"
	"github.com/groobybugs/cave-tools/go/internal/tools/grep"
	"github.com/groobybugs/cave-tools/go/internal/tools/invalidate"
	"github.com/groobybugs/cave-tools/go/internal/tools/ls"
	"github.com/groobybugs/cave-tools/go/internal/tools/read"
	"github.com/groobybugs/cave-tools/go/internal/tools/status"
	"github.com/groobybugs/cave-tools/go/internal/tools/webfetch"
	"github.com/groobybugs/cave-tools/go/internal/tools/websearch"
	"github.com/groobybugs/cave-tools/go/internal/tools/write"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

// toolJSON is the probe's ToolDefinition encoding.
func toolJSON(tool types.ToolDefinition) map[string]any {
	return map[string]any{
		"name":        tool.Name,
		"inputSchema": string(tool.InputSchema),
		"description": tool.Description,
		"annotations": string(tool.Annotations),
	}
}

// fullRegistry is the production tool order from server.ToolNames.
func fullRegistry() []types.ToolDefinition {
	return []types.ToolDefinition{
		read.Tool, bash.Tool, bashstart.Tool, bashstatus.Tool, bashstop.Tool,
		grep.Tool, find.Tool, ls.Tool, write.Tool, invalidate.Tool, edit.Tool,
		applypatch.Tool, websearch.Tool, webfetch.Tool, compress.Tool,
		status.Tool, configure.Tool,
	}
}

func toolListJSON(tools []types.ToolDefinition) []any {
	out := make([]any, 0, len(tools))
	for _, tool := range tools {
		out = append(out, toolJSON(tool))
	}
	return out
}

// ── sandbox ───────────────────────────────────────────────────────

type sandbox struct {
	root   string
	home   string
	data   string
	claude string
	tmp    string
	run    string
	bin    string
}

func newSandbox(t *testing.T, label string) *sandbox {
	t.Helper()
	root := t.TempDir()
	s := &sandbox{
		root:   root,
		home:   filepath.Join(root, "home"),
		data:   filepath.Join(root, "data"),
		claude: filepath.Join(root, "claude"),
		tmp:    filepath.Join(root, "tmp"),
		run:    filepath.Join(root, "run"),
		bin:    filepath.Join(root, "bin"),
	}
	for _, dir := range []string{s.home, s.data, s.claude, s.tmp, s.run, s.bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("sandbox %s: %v", label, err)
		}
	}
	return s
}

// env builds the complete environment map sent to both sides (every key is
// always present so the Blood probe's persistent Env.Test cannot leak state).
func (s *sandbox) env(extra map[string]string) map[string]any {
	values := map[string]string{
		"PATH":                  s.bin + ":" + basePathEnv,
		"HOME":                  s.home,
		"TMPDIR":                s.tmp,
		"CAVE_TOOLS_DATA_DIR":   s.data,
		"CLAUDE_CONFIG_DIR":     s.claude,
		"XDG_RUNTIME_DIR":       s.run,
		"NO_COLOR":              "",
		"FORCE_COLOR":           "",
		"CAVE_TOOLS_ASCII":      "",
		"CAVE_TOOLS_STATUS_RTK": "",
		"CAVE_RAW":              "",
		"CAVE_TOOLS_DAEMON":     "0",
		"CAVE_TOOLS_PROFILE":    "",
		"TERM":                  "dumb",
		"LANG":                  "C",
		"USER":                  "tester",
		"SHELL":                 "/bin/sh",
	}
	for key, value := range extra {
		values[key] = value
	}
	out := map[string]any{}
	for key, value := range values {
		out[key] = value
	}
	return out
}

// fakeBin writes an executable stub into the sandbox bin dir.
func (s *sandbox) fakeBin(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(s.bin, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("fake bin %s: %v", name, err)
	}
	return path
}

// replacements maps both sandbox roots to one placeholder.
func replacements(a, b *sandbox) map[string]string {
	out := map[string]string{}
	if a != nil {
		out[a.root] = "<ROOT>"
	}
	if b != nil && (a == nil || b.root != a.root) {
		out[b.root] = "<ROOT>"
	}
	return out
}

// ── simple formatters ────────────────────────────────────────────

func TestJoinCommandArgs(t *testing.T) {
	cases := [][]string{
		{"git", "log", "--oneline", "-n", "3"},
		{"echo", "it's", ""},
		{"printf", "%s|", "a b"},
		{"a", "b c", "d'e'f", "$HOME", "`x`"},
		{},
	}
	for _, argv := range cases {
		compare(t, "join_command_args", map[string]any{"argv": argv}, nil)
	}
	compare(t, "join_command_args", map[string]any{"argv": []string{"dir", "x"}, "platform": "win32"}, nil)
	compare(t, "join_command_args", map[string]any{"argv": []string{"dir", "x"}, "platform": "linux"}, nil)
}

func TestParseBoolean(t *testing.T) {
	for _, value := range []string{"true", "1", "false", "0", "maybe", "", "TRUE"} {
		compare(t, "parse_boolean", map[string]any{"flag": "force", "value": value}, nil)
	}
}

func TestJsToNumber(t *testing.T) {
	values := []string{
		"", " ", "12", "-12.5", "+3", ".5", "5.", "1e3", "1E-3", "0x10", "0X10",
		"0b11", "0o17", "0x", "Infinity", "+Infinity", "-Infinity", "infinity",
		"12abc", "1_000", " 42 ", "\u00a042", "0x1p3", "nan", "1e400", "-1e400",
		"\ufeff7", "0b2", "0o8", "00x10",
	}
	for _, value := range values {
		compare(t, "js_to_number", map[string]any{"value": value}, nil)
	}
}

func TestFormatCompact(t *testing.T) {
	cases := []struct {
		n      int64
		digits int64
	}{
		{0, 0}, {999, 0}, {1000, 1}, {1500, 1}, {9999, 1}, {10000, 1}, {14500, 1},
		{999999, 1}, {1000000, 1}, {87525037, 1}, {1000000000, 1}, {1500000000, 1},
		{9500, 1}, {9999, 1}, {1000, 0}, {1499, 1}, {1500, 0},
		{-999, 0}, {-1500, 1}, {-1500000, 1}, {-1250000, 0}, {math.MinInt64, 1},
	}
	for _, tc := range cases {
		compare(t, "format_compact", map[string]any{"n": tc.n, "digits": tc.digits}, nil)
	}
}

func TestJsNumberToString(t *testing.T) {
	values := []float64{0, -0, 1, -1, 0.1, 1.5, 1e21, 1e20, 1e-7, 1e-6, 123456789, 1.0 / 3.0, math.MaxFloat64, math.SmallestNonzeroFloat64}
	for _, value := range values {
		compare(t, "js_number_to_string", map[string]any{"value": floatArg(value)}, nil)
	}
}

func TestGoFormatG(t *testing.T) {
	values := []float64{0, -0, 1, 1000000, 123456, 0.0001, 0.00001, 1e21, 1.5, -2.5, math.MaxFloat64, math.SmallestNonzeroFloat64, 0.1}
	for _, value := range values {
		compare(t, "go_format_g", map[string]any{"x": value}, nil)
	}
}

func TestJsToFixed(t *testing.T) {
	cases := []struct {
		x      float64
		digits int64
	}{
		{0, 0}, {0, 1}, {14.5, 0}, {15.5, 0}, {48.2, 0}, {48.2, 1}, {87.9, 1},
		{0.05, 1}, {0.15, 1}, {1.005, 1}, {-0.4, 0}, {-1.25, 1}, {1e21, 0},
		{math.NaN(), 0}, {math.Inf(1), 0}, {math.Inf(-1), 1}, {123.456, 1},
		{2.5, 0}, {-2.5, 0}, {0.5, 0}, {1.45, 1}, {9.95, 1},
	}
	for _, tc := range cases {
		compare(t, "js_to_fixed", map[string]any{"x": floatArg(tc.x), "digits": tc.digits}, nil)
	}
}

func TestJsMathRound(t *testing.T) {
	values := []float64{0.5, -0.5, 1.5, 2.5, -1.5, 0.49999999999999994, 1e18, -1e18, math.NaN(), math.Inf(1), 1234.5678}
	for _, value := range values {
		compare(t, "js_math_round", map[string]any{"value": floatArg(value)}, nil)
	}
}

func TestPadEndAndUTF16(t *testing.T) {
	cases := []struct {
		value string
		width int64
	}{
		{"abc", 5}, {"abc", 3}, {"abcdef", 3}, {"😀", 3}, {"a😀b", 6}, {"héllo", 8}, {"", 2},
	}
	for _, tc := range cases {
		compare(t, "pad_end_js", map[string]any{"value": tc.value, "width": tc.width}, nil)
		compare(t, "utf16_length", map[string]any{"value": tc.value}, nil)
		compare(t, "utf16_encode", map[string]any{"value": tc.value}, nil)
	}
	for _, tc := range []struct {
		value      string
		start, end int64
	}{
		{"a😀b", 0, 2}, {"a😀b", 1, 3}, {"a😀b", 0, 3}, {"a😀b", 0, 99}, {"héllo", 1, 3}, {"", 0, 2}, {"abc", 2, 1},
	} {
		compare(t, "utf16_slice", map[string]any{"value": tc.value, "start": tc.start, "end": tc.end}, nil)
	}
}

func TestJsSlice(t *testing.T) {
	for _, tc := range []struct {
		value string
		end   int64
	}{{"abcdef", 3}, {"a😀b", 0}, {"a😀b", 1}, {"a😀b", 2}, {"a😀b", 3}, {"a😀b", 4}, {"abc", 99}, {"héllo", 2}} {
		compare(t, "js_slice", map[string]any{"value": tc.value, "end": tc.end}, nil)
	}
}

func TestPadVisibleLen(t *testing.T) {
	cases := []struct {
		value string
		width int64
		right bool
	}{
		{"abc", 5, false}, {"abc", 5, true}, {"abcdef", 3, false},
		{"\x1b[38;5;203mabc\x1b[0m", 5, false}, {"\x1b[1mab\x1b[0m", 4, true},
		{"😀", 3, false}, {"héllo", 6, false}, {"", 2, false},
	}
	for _, tc := range cases {
		compare(t, "pad", map[string]any{"value": tc.value, "width": tc.width, "right": tc.right}, nil)
		compare(t, "visible_len", map[string]any{"value": tc.value}, nil)
	}
}

func TestFirstSentence(t *testing.T) {
	for _, description := range []string{
		"Demo tool.", "Demo tool. More text.", "No dot", "A. B. C.", "dot at end.",
		"Unicode héllo. Next", "Emoji 😀. Next", "Tab.\tNext", "Newline.\nNext", "",
	} {
		compare(t, "first_sentence", map[string]any{"description": description}, nil)
	}
}

func TestAgeStringAt(t *testing.T) {
	now := int64(1700000000000)
	for _, last := range []int64{0, -5, now - 1000, now - 30000, now - 90000, now - 7200000, now + 5000} {
		compare(t, "age_string_at", map[string]any{"lastUpdate": last, "now": now}, nil)
	}
}

func TestColoredMeter(t *testing.T) {
	cases := []struct {
		percent float64
		width   int64
		color   bool
		ascii   string
	}{
		{0, 10, false, "1"}, {100, 10, false, "1"}, {50, 10, false, "1"},
		{50, 10, true, "1"}, {0, 10, true, "1"}, {75, 10, true, "1"},
		{math.NaN(), 10, false, "1"}, {math.NaN(), 10, true, "1"},
		{-5, 10, false, "1"}, {150, 10, false, "1"}, {33.3, 22, false, "1"},
		{50, 10, true, "0"},
	}
	for _, tc := range cases {
		compare(t, "colored_meter", map[string]any{
			"percent": floatArg(tc.percent), "width": tc.width, "color": tc.color,
			"env": map[string]any{"CAVE_TOOLS_ASCII": tc.ascii},
		}, nil)
	}
}

func TestBase64ByteLength(t *testing.T) {
	for _, data := range []string{"", "YQ==", "YWI=", "YWJj", "Y W J j", "YQ", "YQ===", "=", "!!!!", "YWJjZA==", "_-"} {
		compare(t, "base64_byte_length", map[string]any{"data": data}, nil)
	}
}

func TestDecimalMulAdd(t *testing.T) {
	for _, tc := range []struct {
		dec      string
		mul, add int64
	}{{"0", 16, 15}, {"123", 10, 7}, {"999", 2, 1}, {"1", 2, 0}, {"18446744073709551615", 10, 3}} {
		compare(t, "decimal_mul_add", map[string]any{"dec": tc.dec, "mul": tc.mul, "add": tc.add}, nil)
	}
}

func TestBigDigitsToF64(t *testing.T) {
	for _, tc := range []struct {
		digits string
		base   int64
	}{{"ff", 16}, {"10", 2}, {"777", 8}, {"0", 16}, {"", 16}, {"zz", 16}, {"123456789012345678901234567890", 16}} {
		compare(t, "big_digits_to_f64", map[string]any{"digits": tc.digits, "base": tc.base}, nil)
	}
}

func TestTrimZeroFraction(t *testing.T) {
	for _, value := range []string{"", "1.0", "1.00", "1.5", "10", ".0", "0.0"} {
		compare(t, "trim_zero_fraction", map[string]any{"value": value}, nil)
	}
}

func TestJsStringifyStr(t *testing.T) {
	for _, value := range []string{"plain", "quote\"here", "back\\slash", "tab\there", "newline\nhere", "control\x01x", "héllo", "😀", "<>&", "u2028\u2028u2029\u2029", "\u0001\u001f"} {
		compare(t, "js_stringify_str", map[string]any{"value": value}, nil)
	}
}

// ── tool schema driven ──────────────────────────────────────────

func TestToolHelp(t *testing.T) {
	for _, tool := range fullRegistry() {
		compare(t, "tool_help", map[string]any{"tool": toolJSON(tool)}, nil)
	}
}

func TestGeneralHelp(t *testing.T) {
	compare(t, "general_help", map[string]any{"tools": toolListJSON(fullRegistry())}, nil)
}

func TestParseToolArgs(t *testing.T) {
	cases := []struct {
		tool  types.ToolDefinition
		argv  []string
		stdin string
	}{
		{read.Tool, []string{"/x/file.ts", "--line-numbers", "--limit", "20", "--force=false"}, ""},
		{read.Tool, []string{"/f", "--limit", "0x10", "--offset", "0b11"}, ""},
		{read.Tool, []string{"/f", "--limit", "10", "--limit", "20"}, ""},
		{read.Tool, []string{"--help"}, ""},
		{read.Tool, []string{"/f", "--session", "abc"}, ""},
		{read.Tool, nil, ""},
		{read.Tool, []string{"/f", "--bogus", "1"}, ""},
		{read.Tool, []string{"/f", "--limit", "abc"}, ""},
		{read.Tool, []string{"/f", "--force=maybe"}, ""},
		{read.Tool, []string{"/f", "--limit"}, ""},
		{read.Tool, []string{"/f", "--session"}, ""},
		{status.Tool, []string{"extra"}, ""},
		{edit.Tool, []string{"--edits", "nope"}, ""},
		{edit.Tool, []string{"--edits", `{"a":1}`}, ""},
		{compress.Tool, []string{"-", "-"}, "text"},
		{write.Tool, []string{"/f", "-"}, "from stdin"},
		{bash.Tool, []string{"--timeout", "5000", "git", "log", "--oneline", "-n", "3"}, ""},
		{bash.Tool, []string{"--session", "s1", "--", "echo", "--timeout"}, ""},
		{bash.Tool, []string{"--command", "x", "--", "y"}, ""},
		{bash.Tool, []string{"echo", "hi"}, ""},
		{bash.Tool, []string{"it's here", "a b"}, ""},
		{read.Tool, []string{"/f", "--mode", "signatures"}, ""},
		{read.Tool, []string{"/f", "--mode=aggressive", "--force", "true"}, ""},
		{read.Tool, []string{"/f", "--force", "false"}, ""},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("case%d", i), func(t *testing.T) {
			compare(t, "parse_tool_args", map[string]any{
				"tool": toolJSON(tc.tool), "argv": tc.argv, "stdin": tc.stdin,
			}, nil)
		})
	}
	compare(t, "parse_tool_args", map[string]any{
		"tool": toolJSON(write.Tool), "argv": []string{"/f", "-"}, "stdin": "x", "stdinError": true,
	}, nil)
}

func TestCoerce(t *testing.T) {
	cases := []struct {
		tool  types.ToolDefinition
		flag  string
		value string
	}{
		{read.Tool, "limit", "20"}, {read.Tool, "limit", "0x10"}, {read.Tool, "limit", "abc"},
		{read.Tool, "limit", "1e2"}, {read.Tool, "limit", "Infinity"}, {read.Tool, "limit", "  "},
		{read.Tool, "force", "true"}, {read.Tool, "force", "0"}, {read.Tool, "force", "maybe"},
		{edit.Tool, "edits", `[{"old":"a","new":"b"}]`}, {edit.Tool, "edits", "nope"},
		{applypatch.Tool, "patchText", `{"a":1}`}, {applypatch.Tool, "patchText", `[1]`},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("case%d", i), func(t *testing.T) {
			compare(t, "coerce", map[string]any{"tool": toolJSON(tc.tool), "flag": tc.flag, "value": tc.value}, nil)
		})
	}
}

func TestFormatResult(t *testing.T) {
	results := []map[string]any{
		{"blocks": []any{
			map[string]any{"kind": "text", "text": "hello"},
			map[string]any{"kind": "text", "text": "world"},
			map[string]any{"kind": "image", "data": "YWJjZA==", "mimeType": "image/png"},
			map[string]any{"kind": "resource", "uri": "file:///x", "mimeType": "", "blob": "YWJjZA=="},
			map[string]any{"kind": "resource", "uri": "file:///y", "mimeType": "text/plain", "blob": "YQ=="},
		}},
		{"blocks": []any{}},
		{"blocks": []any{map[string]any{"kind": "image", "data": "", "mimeType": "image/jpeg"}}},
		{"blocks": []any{map[string]any{"kind": "text", "text": "x"}}, "isError": true},
	}
	for _, result := range results {
		compare(t, "format_result", map[string]any{"result": result}, nil)
	}
}

// ── renderer ────────────────────────────────────────────────────

func statusSample() map[string]any {
	return map[string]any{
		"rtkAvailable": true, "reductionPct": 48.2, "hitRatePct": 82.1,
		"cacheHits": 410, "cacheMisses": 90, "filesTracked": 12,
		"rtkRewrites": 12, "rtkAlreadyWrapped": 3, "rtkPassthrough": 40,
		"totalCalls": 128, "rawChars": 4800000, "compressedChars": 2400000,
		"compressionSavedChars": 2400000, "dedupSavedChars": 900000,
		"savedChars": 3300000, "tokensSaved": 825000, "liveSessions": 2,
		"endedSessions": 5, "lastUpdate": 0, "hasData": true,
		"budgets": []any{
			map[string]any{"name": "bash", "maxLines": 200, "headLines": 80, "tailLines": 40},
			map[string]any{"name": "read", "maxLines": 200, "headLines": 80, "tailLines": 40},
		},
		"byTool": []any{
			map[string]any{"name": "bash", "calls": 40, "rawChars": 1000000, "savedChars": 620000},
			map[string]any{"name": "read", "calls": 55, "rawChars": 800000, "savedChars": 300000},
			map[string]any{"name": "longtoolname", "calls": 3, "rawChars": 100, "savedChars": 50},
		},
		"rtkGain": map[string]any{
			"totalCommands": 10362, "totalInput": 99500000, "totalOutput": 12000000,
			"totalSaved": 87500000, "avgSavingsPct": 87.9, "totalTimeMs": 30000000, "avgTimeMs": 2900,
		},
	}
}

func TestRenderStatus(t *testing.T) {
	variants := []struct {
		name  string
		input map[string]any
		env   map[string]string
	}{
		{"plain", statusSample(), map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1", "FORCE_COLOR": ""}},
		{"verbose", mergeMap(statusSample(), map[string]any{"verbose": true}), map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1", "FORCE_COLOR": ""}},
		{"colored", statusSample(), map[string]string{"FORCE_COLOR": "1", "NO_COLOR": "", "CAVE_TOOLS_ASCII": ""}},
		{"unicode", statusSample(), map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "", "FORCE_COLOR": ""}},
		{"empty", map[string]any{"hasData": false, "budgets": []any{map[string]any{"name": "bash", "maxLines": 200, "headLines": 80, "tailLines": 40}}}, map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1", "FORCE_COLOR": ""}},
		{"empty-skipped", map[string]any{"hasData": false, "rtkGainSkipped": true}, map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1", "FORCE_COLOR": ""}},
		{"no-gain", mergeMap(statusSample(), map[string]any{"rtkGain": nil}), map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1", "FORCE_COLOR": ""}},
		{"rtk-offline", mergeMap(statusSample(), map[string]any{"rtkAvailable": false}), map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1", "FORCE_COLOR": ""}},
		{"fractional-budgets", mergeMap(statusSample(), map[string]any{
			"verbose": true,
			"budgets": []any{map[string]any{"name": "frac", "maxLines": 12.7, "headLines": 2.5, "tailLines": 1.25}},
		}), map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1", "FORCE_COLOR": ""}},
	}
	for _, variant := range variants {
		t.Run(variant.name, func(t *testing.T) {
			compareAcceptStatusLine(t, "render_status", map[string]any{"input": variant.input, "env": variant.env}, nil)
		})
	}
}

// floatArg encodes non-finite floats as the string sentinels both sides read.
func floatArg(x float64) any {
	switch {
	case math.IsNaN(x):
		return "NaN"
	case math.IsInf(x, 1):
		return "Infinity"
	case math.IsInf(x, -1):
		return "-Infinity"
	}
	return x
}

func mergeMap(base map[string]any, extra map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range base {
		out[key] = value
	}
	for key, value := range extra {
		out[key] = value
	}
	return out
}

// compareAsym sends different args to each side but compares the results.
func compareAsym(t *testing.T, goArgs, bloodArgs map[string]any) {
	t.Helper()
	goResp, err := sharedGo.call(goArgs)
	if err != nil {
		t.Fatalf("go: %v", err)
	}
	bloodResp, err := sharedBlood.call(bloodArgs)
	if err != nil {
		t.Fatalf("blood: %v", err)
	}
	if goResp.OK != bloodResp.OK || goResp.Error != bloodResp.Error {
		t.Fatalf("envelope differs:\n go:    ok=%v err=%q\n blood: ok=%v err=%q", goResp.OK, goResp.Error, bloodResp.OK, bloodResp.Error)
	}
	if !goResp.OK {
		return
	}
	gotGo := canonical(t, goResp.Result)
	gotBlood := canonical(t, bloodResp.Result)
	encodedGo, _ := json.Marshal(gotGo)
	encodedBlood, _ := json.Marshal(gotBlood)
	if string(encodedGo) != string(encodedBlood) {
		t.Fatalf("result differs:\n go:    %s\n blood: %s", encodedGo, encodedBlood)
	}
}

// ── seeded random cases ─────────────────────────────────────────

func TestSeededRandomPure(t *testing.T) {
	rng := rand.New(rand.NewSource(20261223))
	alphabet := []rune("ab h1.-+eExXoObB_ \t\né😀'\"$`|&;")
	randomText := func(max int) string {
		n := rng.Intn(max)
		var builder strings.Builder
		for i := 0; i < n; i++ {
			builder.WriteRune(alphabet[rng.Intn(len(alphabet))])
		}
		return builder.String()
	}
	randomFloat := func() float64 {
		switch rng.Intn(5) {
		case 0:
			return rng.Float64() * 200
		case 1:
			return (rng.Float64() - 0.5) * 2e6
		case 2:
			return float64(rng.Intn(2000)) / 8
		case 3:
			return math.Float64frombits(rng.Uint64())
		default:
			return rng.Float64() * 1e-3
		}
	}
	for i := 0; i < 120; i++ {
		text := randomText(24)
		compare(t, "js_to_number", map[string]any{"value": text}, nil)
		compare(t, "first_sentence", map[string]any{"description": text}, nil)
		compare(t, "pad_end_js", map[string]any{"value": text, "width": rng.Intn(12)}, nil)
		compare(t, "utf16_length", map[string]any{"value": text}, nil)
		compare(t, "utf16_slice", map[string]any{"value": text, "start": rng.Intn(10), "end": rng.Intn(20)}, nil)
		compare(t, "js_slice", map[string]any{"value": text, "end": rng.Intn(20)}, nil)
		compare(t, "base64_byte_length", map[string]any{"data": text}, nil)
		compare(t, "js_stringify_str", map[string]any{"value": text}, nil)
		compare(t, "trim_zero_fraction", map[string]any{"value": text}, nil)
	}
	for i := 0; i < 300; i++ {
		x := randomFloat()
		compare(t, "js_to_fixed", map[string]any{"x": x, "digits": rng.Intn(2)}, nil)
		if rounded := x * 100; math.Abs(rounded) < 1e15 {
			compare(t, "js_math_round", map[string]any{"value": floatArg(rounded)}, nil)
		}
		compare(t, "js_number_to_string", map[string]any{"value": floatArg(x)}, nil)
		compare(t, "go_format_g", map[string]any{"x": floatArg(x)}, nil)
	}
	for i := 0; i < 200; i++ {
		n := int64(rng.Uint64())
		if rng.Intn(2) == 0 {
			n = rng.Int63n(1_000_000_000)
		}
		compare(t, "format_compact", map[string]any{"n": n, "digits": rng.Intn(3)}, nil)
	}
	longHex := strings.Repeat("f", 300) + "0" + strings.Repeat("a", 64)
	compare(t, "big_digits_to_f64", map[string]any{"digits": longHex, "base": 16}, nil)
	compare(t, "big_digits_to_f64", map[string]any{"digits": strings.Repeat("1", 2048), "base": 2}, nil)
	compare(t, "big_digits_to_f64", map[string]any{"digits": strings.Repeat("7", 700), "base": 8}, nil)
	compare(t, "big_digits_to_f64", map[string]any{"digits": "8000000000000000", "base": 16}, nil)
	compare(t, "big_digits_to_f64", map[string]any{"digits": "ffffffffffffffff", "base": 16}, nil)
	compare(t, "big_digits_to_f64", map[string]any{"digits": "10000000000000001", "base": 16}, nil)
	for i := 0; i < 100; i++ {
		digits := rng.Intn(24)
		var builder strings.Builder
		for j := 0; j < digits; j++ {
			builder.WriteByte("0123456789abcdef"[rng.Intn(16)])
		}
		compare(t, "big_digits_to_f64", map[string]any{"digits": builder.String(), "base": 16}, nil)
	}
}

func TestReadAllStdinNodeDecoder(t *testing.T) {
	cases := []string{
		"61ff62",           // a <invalid> b
		"efbbbf61",         // BOM kept
		"0d0a",             // CRLF
		"68c3a9f09f9880",   // hé😀
		"f09f",             // truncated emoji
		"eda080",           // surrogate encoding
		"c0af", "f4908080", // overlong / out of range
		"e282ac41", // €A
		"ff", "80", "e282",
		strings.Repeat("hé😀\r\n\x01", 64),
	}
	for _, hexText := range cases {
		compare(t, "read_all_stdin", map[string]any{"hex": hexText}, nil)
	}
}
