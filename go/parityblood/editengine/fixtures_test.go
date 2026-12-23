//go:build parityblood

package editengine

import (
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/tools"
)

func boolp(b bool) *bool { return &b }

func TestParityEditMatchFixtures(t *testing.T) {
	var reqs []probeReq
	add := func(r probeReq) { reqs = append(reqs, r) }

	for _, s := range []string{
		"‘’‚‛“”„‟‐‑‒–—―−     　",
		"plain ASCII",
		"‘a’ —“b”",
		"\u0085\u200b\ufeff\u2028\u2029", // NEL, ZWSP, BOM/ZWNBSP, LS, PS
		"",
		"‘’é😀—\u3000x",
	} {
		add(probeReq{Fn: "normalize_for_match", S1: s})
	}

	for _, tc := range [][2]string{
		{"aaaa", "aa"},
		{"aaaaa", "aa"},
		{"abc", ""},
		{"abc", "zzz"},
		{"", "a"},
		{"", ""},
		{"αααα", "αα"},
		{"😀😀😀", "😀😀"},
		{"a\r\nb\r\na", "a"},
		{"ababab", "abab"},
	} {
		add(probeReq{Fn: "find_occurrences", S1: tc[0], S2: tc[1]})
	}

	lineSearches := [][2]string{
		{"alpha   \nbeta\t\n", "alpha\nbeta"},
		{"foo \nfoo\t\n", "foo  "},
		{"a\nb", "a\nb\n"},
		{"a\nb\n", "a\nb\n"},
		{"", ""},
		{"a\n\nb\n", ""},
		{"   \n\t\n", "   "},
		{"foo\r\nbar\r\nbaz", "foo\nbar"},
		{"foo\r\nbar\nbaz\r\n", "foo\nbar\n"},
		{"foo \nfoo \nfoo \n", "foo\nfoo\n"},
		{"\u2018x\u2019 \n\u2018y\u2019\t\n", "'x'\n'y'"},
		{"a\u00a0\nb\u2002\n", "a\nb"},
		{"a\u0085\n", "a"}, // U+0085 is NOT JS whitespace, TrimEnd must not strip it
		{"a\ufeff\n", "a"}, // U+FEFF IS JS whitespace
	}
	for _, tc := range lineSearches {
		add(probeReq{Fn: "find_line_occurrences", S1: tc[0], S2: tc[1]})
	}

	for _, tc := range [][2]string{
		{"a\r\nb\r\nc\n", "\n"},
		{"a\nb\nc\r\n", "X"},
		{"a\r\nb\n", "F"},
		{"", "\n"},
		{"\r", "fallback"},
		{"\r\r\n", "fb"},
		{"\n\r\n\n\r\n\n", "custom"},
	} {
		add(probeReq{Fn: "line_ending", S1: tc[0], S2: tc[1]})
	}

	posCases := [][]int64{{1, 4, 7}, {}, {0, 0, 1, 1, 1, 5}, {-5, -1, 0, 10}}
	for _, pos := range posCases {
		for _, off := range []int64{-10, -1, 0, 1, 2, 4, 5, 7, 8, 10, 11} {
			add(probeReq{Fn: "count_before", Ints1: pos, I1: off})
		}
	}

	alignCases := [][2][]string{
		{[]string{"a", "b", "c"}, []string{"a", "B", "c", "d"}},
		{{"a"}, {"a"}},
		{nil, nil},
		{{}, {}},
		{{"b", "a"}, {"a", "b"}},
		{{"x", "x", "x"}, {"x", "x"}},
		{{"a", "b", "c", "d"}, {"d", "c", "b", "a"}},
		{{"1", "2", "3", "4", "5"}, {"2", "4", "5", "6", "7", "8"}},
	}
	for _, tc := range alignCases {
		add(probeReq{Fn: "align_lines", Lines1: tc[0], Lines2: tc[1]})
	}
	// 4,000,000 cell cap: (1999+1)*(1999+1) = 4,000,000 -> table path; 2001*2000 > 4M -> -1 path.
	boundaryB := make([]string, 1999)
	boundaryA := make([]string, 1999)
	for i := range boundaryB {
		boundaryB[i] = "k" + string(rune('a'+i%26))
		boundaryA[i] = boundaryB[i]
	}
	boundaryA[100] = "changed"
	add(probeReq{Fn: "align_lines", Lines1: boundaryB, Lines2: boundaryA})
	bigB := make([]string, 2000)
	bigA := make([]string, 1999)
	add(probeReq{Fn: "align_lines", Lines1: bigB, Lines2: bigA})

	regionCases := [][3]string{
		{"a\r\nb\nc", "a\nB\nc\nd", "\r\n"},
		{"a\nb", "", "\n"},
		{"a\rb\nc", "a\nB", "\n"},
		{"a\r\nb\r\nc", "x\r\ny", "\n"}, // replacement containing \r\n directly
		{"\n\n", "\n\n\n", "F"},
		{"a\r\nb", "a\nb\nextra1\nextra2", "MIX"},
		{"", "", ""},
		{"", "one", "Z"},
		{"x\r\n", "x", "\r\n"},
		{"‘x’  \r\ny", "'x'\nz", "\n"},
	}
	for _, tc := range regionCases {
		add(probeReq{Fn: "with_region_endings", S1: tc[0], S2: tc[1], S3: tc[2]})
	}

	for _, tc := range [][2]string{
		{"a\nb", "a\r\nb"},
		{"a\nb", "a\nc"},
		{"", ""},
		{"\r", ""},
		{"\r\r", "\r"},
	} {
		add(probeReq{Fn: "is_endings_only_change", S1: tc[0], S2: tc[1]})
	}

	matchViews := [][3]string{
		{"    foo\n    bar\n", "foo\nbar", "x\ny"},
		{"a\r\nb\nc\r\n", "a\r\nb\nc", "a\nB\nc\nd"},
		{"say “hello” ok", "\"hello\"", "hi"},
		{"‘x’ hello", "'x' hello", "Z"},
		{"a ‘b’ c", "a 'b' c", "X"},
		{"foo \nfoo\t\n", "foo  ", "bar"},
		{"a\nb\nc", "zzz", "y"},
		{"a\nb\nc", "a\nb\nc", "a\nb\nc"}, // endingsOnly=false, same string
		{"a\r\nb", "a\nb", "a\r\nb"},
	}
	for _, tc := range matchViews {
		add(probeReq{Fn: "match_view", S1: tc[0], S2: tc[1], S3: tc[2]})
	}

	type ceCase struct {
		src, oldS, newS string
		all             bool
	}
	ceCases := []ceCase{
		{"hello world\n", "world", "there", false},
		{"a a a", "a", "b", false},
		{"a a a", "a", "b", true},
		{"a a", "a", "b", false}, // 2 matches non-unique
		{"‘a’ and ‘a’\n", "'a'", "'b'", true},
		{"foo \nfoo\t\n", "foo  ", "bar", true},
		{"foo  \nfoo\t\nfoo\n", "foo", "bar", true},
		{"a\r\nb\r\nc\n", "b\nc", "X", false},
		{"a\r\nb\r\n", "b", "x\ny", false},
		{"a\r\nb\nc\r\n", "a\r\nb\nc", "a\nB\nc\nd", false},
		{"a\nb\n", "a\nb", "a\r\nb", false},
		{"a\r\nb\r\n", "a\r\nb", "a\nb", false},
		{"a\r\nb", "a\nb", "a\r\nb", false},
		{"\u2018hi\u2019", "'hi'", "\u2018hi\u2019", false},
		{"foo\n", "foo   ", "foo", false},
		{"x", "x", "x", false},
		{"x", "", "y", false},
		{"", "", "y", false},
		{"", "", "", false},
		{"a\r\nb\nc\r\n", "a\r\nb\nc", "a\nB\nc\nd", false},
		{"\u2018x\u2019 hello", "'x' hello", "Z", false},
		{"a \u2018b\u2019 c", "a 'b' c", "X", false},
		{"const s = \u201Chello\u201D;", "hello", "hi", false},
		{"const s = \u201Chello\u201D;", "“hello”", "bye", false},
		{"a\r\nb\r\nc", "a\rb\nc", "a\nb\nc", false}, // lone \r stays in LF view search
		{"foo\r\nfoo\r\n", "foo\r\n", "bar", true},
		{"foo\r\nfoo\r\n", "foo\n", "bar\n", true},
		{"foo\nbar\n", "foo\nbar", "foo\nbar\r", false}, // endingsOnly differs only by \r, raw match
	}
	for _, tc := range ceCases {
		add(probeReq{Fn: "compute_edit", S1: tc.src, S2: tc.oldS, S3: tc.newS, B1: tc.all})
	}
	assertParity(t, reqs)
}

func TestParityLineRangeFixtures(t *testing.T) {
	var reqs []probeReq
	add := func(r probeReq) { reqs = append(reqs, r) }

	for _, s := range []string{"", "a\nb\n", "a\rb", "a\r\nb", "a\nb\r\nc\n", "\r\n", "a\rb\r\nc"} {
		add(probeReq{Fn: "detect_eol", S1: s})
		add(probeReq{Fn: "to_lf_lines", S1: s})
		for _, eol := range []string{"\r\n", "\n", "X", ""} {
			add(probeReq{Fn: "from_lf_lines", Lines1: strings.Split(s, "\n"), S1: eol})
		}
	}
	for _, s := range []string{"alpha", "", "é😀", "with\ttab", "a\rb"} {
		add(probeReq{Fn: "line_tag", S1: s})
	}

	csLines := [][]string{
		{"a", "b", "c"},
		{"a", "b", "c", ""},
		{"a"},
		{""},
		{},
		nil,
		{"α", "😀", ""},
	}
	csRanges := [][2]int64{{1, 2}, {2, 2}, {2, 1}, {1, 1}, {0, 0}, {0, 2}, {-2, 3}, {2, -1}, {-5, -3}, {10, 20}, {4, 3}, {1, 99}}
	for _, lines := range csLines {
		for _, r := range csRanges {
			add(probeReq{Fn: "range_checksum", Lines1: lines, I1: r[0], I2: r[1]})
		}
	}

	for _, lineNo := range []int64{1, 0, -5, 12, 99999, 123456, -123456} {
		for _, line := range []string{"alpha", "", "é"} {
			add(probeReq{Fn: "format_numbered_line", I1: lineNo, S1: line, Tags: nil})
			add(probeReq{Fn: "format_numbered_line", I1: lineNo, S1: line, Tags: boolp(true)})
			add(probeReq{Fn: "format_numbered_line", I1: lineNo, S1: line, Tags: boolp(false)})
		}
	}
	winLines := [][]string{{"a", "b", "c"}, nil, {}}
	winRanges := [][2]int64{{2, 3}, {0, 9}, {1, 3}, {-5, 2}, {2, -1}, {5, 10}, {3, 1}}
	for _, ls := range winLines {
		for _, r := range winRanges {
			for _, tg := range []*bool{nil, boolp(true), boolp(false)} {
				add(probeReq{Fn: "format_numbered_window", Lines1: ls, I1: r[0], I2: r[1], Tags: tg})
			}
		}
	}

	// VerifyRangeChecksum exact fixtures from Go tests.
	c1 := tools.RangeChecksum(tools.ToLfLines("a\nb\nc"), 1, 2)
	insCS := tools.RangeChecksum(tools.ToLfLines("a\nb\nc"), 2, 1)
	for _, tc := range []struct {
		content   string
		start, en int64
		expected  string
	}{
		{"a\nb\nc", 1, 2, c1},
		{"a\nb\nc", 1, 2, c1[:4]},
		{"a\nb\nc", 1, 2, strings.ToUpper(c1)},
		{"a\nb\nc", 1, 2, "  " + strings.ToUpper(c1[:5]) + " \t"},
		{"a\nb\nc", 1, 2, "\u00a0" + c1[:6] + "\u2003"},
		{"a\nb\nc", 1, 2, "\u0085" + c1[:4]}, // NEL not trimmed by jsre.Trim
		{"a\nb\nc", 1, 2, "abc"},
		{"a\nb\nc", 1, 2, ""},
		{"a\nb\nc", 1, 2, "İab"}, // ToLowerJS("İab") = "i\u0307ab" (4 UTF-16 units) -> mismatch, not short
		{"a\nb\nc", 1, 2, "İ"},   // 1 -> 2 units -> still < 4
		{"a\nb\nc", 1, 2, "İa"},  // 3 units
		{"a\nb\nc", 1, 2, "İıa"}, // 1+1+1 -> +1 = 4 units -> mismatch
		{"a\nb\nc", 1, 2, "ffffffff"},
		{"a\nb\nc", 2, 1, "ffffffff"},
		{"a\nb\nc", 2, 1, strings.ToUpper(insCS[:4])},
		{"a\nb\nc", 0, 0, "ffff"},
		{"a\nb\nc", -2, 3, "ffff"},
		{"", 1, 0, "ffff"},
	} {
		add(probeReq{Fn: "verify_range_checksum", S1: tc.content, I1: tc.start, I2: tc.en, S2: tc.expected})
	}

	rangeEditCases := [][4]string{}
	type reT struct {
		content, repl string
		s, e          int64
	}
	reCases := []reT{
		{"a\nb\nc\n", "B", 2, 2},
		{"a\nb\n", "x", 2, 1},
		{"a\nb\nc\n", "", 2, 3},
		{"a\nb\n", "z", 5, 5},
		{"a\r\nb\r\nc\r\n", "B", 2, 2},
		{"a\nb\n", "c", 4, 3},
		{"a\nb\n", "c", 3, 2},
		{"a\nb", "c", 3, 2},
		{"", "c", 2, 1},
		{"", "c", 1, 0},
		{"\n", "c", 3, 2},
		{"a\r\nb\r\n", "x", 2, 1},
		{"a\nb\n", "z", 5, 5},
		{"a\nb\n", "c", 4, 4},
		{"1\r\n2\n3\r\n4\n", "TWO", 2, 2},
		{"1\r\n2\n3\r\n4\n", "x", 3, 2},
		{"1\r\n2\n3\r\n4\n", "x", 2, 1},
		{"1\r\n2\n3\r\n", "A\nB\nC", 2, 3},
		{"1\r\n2\n3\r\n", "", 2, 2},
		{"1\r\n2\n3\r\n", "", 1, 1},
		{"1\r\n2", "TWO", 2, 2},
		{"1\r\n2", "A\nB", 1, 1},
		{"a\nb\n", "x\n", 2, 1},
		{"a\nb\nc\n", "B\n", 2, 2},
		{"a\nb\nc\n", "b", 2, 2},
		{"a\nb\n", "", 2, 1},
		{"a\nb\nc\n", "", 2, 4},
		{"a\nb\nc\n", "", 1, 3},
		{"a\nb\n", "x", 0, 0},
		{"a\nb\n", "x", 3, 1},
		{"a\nb\n", "x", 1, 5},
		{"a\nb\n", "x", 6, 5},
		{"a\rb\rc", "X", 1, 2}, // lone CR file
		{"a\rb\r", "", 1, 1},
		{"a\nb\nc", "x\r\ny\rz", 2, 3}, // replacement with lone \r and \r\n
		{"a\nb\nc\n", "\r\n", 2, 2},
		{"a\nb\nc\n", "😀\r\né", 2, 3}, // UTF-16 ReplacedChars count
		{"a\nb\n", "x", -3, -4},
		{"a\nb\n", "x", 1, -5},
		{"a\nb\n", "x", 1, 1 << 40},
	}
	for _, tc := range reCases {
		add(probeReq{Fn: "apply_range_edit", S1: tc.content, I1: tc.s, I2: tc.e, S2: tc.repl})
	}
	fixtures := []string{"", "a", "a\n", "a\nb", "a\nb\n", "\n", "\n\n", "a\r\nb", "a\rb", "a\r", "a\r\n", "a\n\nb", "1\r\n2\n3\r\n4", "1\r\n2\n3\r\n4\n"}
	for _, f := range fixtures {
		add(probeReq{Fn: "apply_range_edit", S1: f, I1: 999, I2: 999, S2: "x"})
	}
	_ = rangeEditCases

	moveCases := []struct {
		c            string
		s, e, before int64
	}{
		{"a\nb\nc\nd\n", 2, 3, 5},
		{"a\nb\nc\n", 1, 1, 5},
		{"a\nb\nc\n", 3, 3, 1},
		{"a\nb\nc", 1, 1, 4},
		{"a\nb\nc", 3, 3, 1},
		{"a\r\nb\r\nc\r\n", 1, 1, 5},
		{"a\r\nb\r\nc", 1, 1, 4},
		{"a\nb\n", 3, 3, 1},
		{"", 1, 1, 1},
		{"a\nb\nc\n", 2, 2, 2},
		{"a\nb\nc\n", 2, 2, 3},
		{"1\r\n2\n3\r\n4\n", 2, 2, 4},
		{"1\r\n2\n3\r\n", 1, 1, 5},
		{"a\nb\nc\n", 2, 3, 4},
		{"a\nb\nc\n", 2, 3, 5},
		{"a\nb\nc\n", 1, 2, 4},
		{"a\nb\nc", 2, 2, 4},
		{"a\nb\n", 0, 1, 1},
		{"a\nb\n", 2, 1, 1},
		{"a\nb\n", 1, 4, 1},
		{"a\nb\n", 1, 1, 0},
		{"a\nb\n", 1, 1, 5},
		{"a\nb\nc\nd\n", 2, 3, 3},
		{"a\nb\nc\n", 2, 4, 1},
		{"a\rb\rc", 1, 1, 3},
		{"😀\nαβ\nγ", 1, 2, 4},
		{"😀\nαβ\nγ", 1, 2, 4},
	}
	for _, tc := range moveCases {
		add(probeReq{Fn: "apply_move_lines", S1: tc.c, I1: tc.s, I2: tc.e, I3: tc.before})
	}

	modeVals := []string{
		"", "off", "OFF", "  Hint ", "Strict", "banana", "   ",
		"\u00a0off\u2003", "off\u0085", "h\u0130nt", "HİNT", "ENFORCE", "off\n", "STRICT\t",
	}
	envs := []map[string]string{nil, {}}
	for _, v := range modeVals {
		envs = append(envs, map[string]string{"CAVE_TOOLS_MODE": v})
	}
	for _, env := range envs {
		add(probeReq{Fn: "active_edit_mode", Env: env})
	}

	assertParity(t, reqs)
}

func TestParityReplacersFixtures(t *testing.T) {
	envOn := map[string]string{}
	envOff := map[string]string{"CAVE_TOOLS_FUZZY_EDIT": "0"}
	var reqs []probeReq
	add := func(env map[string]string, fn, c, f, ns string, all bool) {
		reqs = append(reqs, probeReq{Fn: fn, Env: env, S1: c, S2: f, S3: ns, B1: all})
	}

	for _, tc := range []struct {
		c, f string
		all  bool
	}{
		{"hello world\n", "world", false},
		{"a a a", "a", false},
		{"a a a", "a", true},
		{"say “hello” ok", "\"hello\"", false},
		{"foo   \n", "foo", false},
		{"abc", "zzz", false},
		{"abc", "", false},
		{"", "x", false},
		{"  foo\n  bar\n", "foo\nbar", false},
		{"  foo\n  bar\n", "foo\nbar", true},
		{"    foo\n    bar\n", "foo\nbar", false},
		{"const   x   =   1;\n", "const x = 1;", false},
		{"if (cond) {\n  doSomethingElse();\n}\n", "if (cond) {\n  doSomething();\n}", false},
		{"line one\nline two\n", `line one\nline two`, false},
		{"  return 1;  \n", "return 1;", false},
		{"x\n  hello \t world  \ny\n", " hello  world ", false},
		{"  hello  world  ", "hello world", false}, // trimmedBoundary: Trim(find) == find -> nil -> fallback
		{"hello world", "  hello world\n", false},  // trimmed boundary finds trimmed prefix
	} {
		for _, env := range []map[string]string{envOn, envOff} {
			add(env, "find_replacement", tc.c, tc.f, "", tc.all)
		}
	}

	// Target each legacy replacer path specifically.
	targeted := [][2]string{
		// whitespaceNormalized: line equals normalized find, line contains normalized find with surroundings, multi-line block
		{"const   x   =   1;\nconst y = 2;\n", "const x = 1;"},
		{"echo start const   x   =   1; end\n", "const x = 1;"},
		{"const\tx = 1;   const\ty = 2;\n", "const x = 1; const y = 2;"},
		{"const\u00a0\u2003x\u2028=\u30001;\n", "const x = 1;"},
		// indentation flexible with NBSP / tabs and blank lines
		{"\t\tfoo(a, b)\n\t\t  bar()\n\n\tend\n", "foo(a, b)\n  bar()\nend"},
		{"x\u00a0\u00a0foo\n\u00a0\u00a0bar\n", "foo\nbar"},
		// escape normalized: escapes of all kinds and overlapping backslashes
		{"a\tb\n\"c\" $d `e` \\ f\n", "a\\tb\\n\\\"c\\\" \\$d \\`e\\` \\\\ f"},
		{"\\n real\n", "\\\\n real"},
		{"x\na\\nb\ny", "a\\\\nb"},
		// trimmed boundary
		{"xxx\n\t hello world \t\nyyy\n", "\t hello world \t"},
		{"\u00a0hello\u2003", "\u00a0hello\u2003"},
		// context aware: anchors + >=50% middle lines; also <50%
		{"start block\n  alpha\n  beta\n  gamma\nend block\n", "start block\n  alpha\n  MISSING1\n  MISSING2\nend block"},
		{"start block\n  alpha\n  beta\nend block\n", "start block\nend block"},
		{"start block\n  other\nend block\n", "start block\n\nend block"},
		// context aware trailing newline quirk and <3 lines after trim
		{"start block\n  m\nend block\n", "start block\nend block\n"},
		// multi occurrence (needs upstream miss + earlier fuzzy replacers to miss)
		{"zzzz\n", "zz"},
		// block anchor multiple candidates + single candidate threshold cases
		{"if (cond) {\n  alphaBetaGammaDelta();\n  oneTwoThreeFour();\n}\n\nif (cond) {\n  somethingElseEntirely();\n  moreOtherStuffHere();\n}\n", "if (cond) {\n  alphaBetaGammaDelt();\n  oneTwoThreeFou();\n}"},
		{"START\n  aaa\nEND\n", "START\n  bbb\nEND\n"},
		{"START\n  bbb\nEND\n", "START\n  aaa\nEND\n"},
	}
	for _, tc := range targeted {
		for _, all := range []bool{false, true} {
			for _, env := range []map[string]string{envOn, envOff} {
				add(env, "find_replacement", tc[0], tc[1], "", all)
				for _, ns := range []string{"X", "x\ny", "X\r\nY"} {
					add(env, "compute_edit_result", tc[0], tc[1], ns, all)
				}
			}
		}
	}

	// Full replacers_test.go ComputeEditResult cases.
	cer := []struct {
		env     map[string]string
		s, o, n string
		all     bool
	}{
		{envOn, "hello world\n", "world", "there", false},
		{envOn, "it’s a “test” — done\n", "it's a \"test\" - done", "it's a \"test\" - changed", false},
		{envOn, "alpha   \nbeta\t\n", "alpha\nbeta", "alpha\nGAMMA", false},
		{envOn, "    foo\n    bar\n", "foo\nbar", "x\ny", false},
		{envOff, "    foo\n    bar\n", "foo\nbar", "x\ny", false},
		{envOn, "  foo\n  bar\n  foo\n  bar\n", "foo\nbar", "x\ny", false},
		{envOff, "  foo\n  bar\n  foo\n  bar\n", "foo\nbar", "x\ny", false},
		{envOn, "a a a", "a", "b", false},
		{envOn, "foo\n", "foo   ", "foo", false},
		{envOn, "function f() {\n\treturn 1;\n}\n", "  return 1;  ", "  return 2;", false},
		{envOn, "const   x   =   1;\n", "const x = 1;", "const x = 2;", false},
		{envOn, "if (cond) {\n  doSomethingElse();\n}\n", "if (cond) {\n  doSomething();\n}", "if (cond) {\n  done();\n}", false},
		{envOn, "line one\nline two\n", `line one\nline two`, "changed", false},
		{envOff, "const   x   =   1;\n", "const x = 1;", "const x = 2;", false},
		{envOn, "abc", "", "y", false},
		{envOn, "abc", "abc", "abc", false},
		{envOn, "a\nb\n", "a\nb", "a\r\nb", false},
		// fuzzy unchanged: fuzzy span replacement equals existing source bytes
		{envOn, "foo   bar\n", "foo\\tbar", "foo   bar", false},
		// fuzzy non-unique and fuzzy multiple occurrence with replaceAll
		{envOn, "x   y\nz   w\nx   y\n", "x y", "Q", false},
		{envOn, "x   y\nz   w\nx   y\n", "x y", "Q", true},
	}
	for _, tc := range cer {
		add(tc.env, "compute_edit_result", tc.s, tc.o, tc.n, tc.all)
	}

	// Verify active edit mode env vars do not cross-contaminate fuzzy flag.
	add(map[string]string{"CAVE_TOOLS_FUZZY_EDIT": "0", "CAVE_TOOLS_MODE": "strict"},
		"compute_edit_result", "    a\n    b\n", "a\nb", "c\nd", false)
	add(map[string]string{"CAVE_TOOLS_FUZZY_EDIT": "1"},
		"compute_edit_result", "    a\n    b\n", "a\nb", "c\nd", false)
	add(map[string]string{"CAVE_TOOLS_FUZZY_EDIT": "00"},
		"find_replacement", "const  x  =  1;", "const x = 1;", "", false)

	assertParity(t, reqs)
}

func TestParityControlBytesAndUnicodeEdges(t *testing.T) {
	var reqs []probeReq
	strs := []string{
		"\x00", "a\x00b", "\x00\n\x00", "a\r\x00\nb",
		"\u0001\u0002\u0007\u000b\u000c", // \v and \f are JS whitespace; \x01 etc are not
		"a\u000bb", "a\u000cb", "x\u000b\n", "x\u000c",
		"‘\x00’", "\x00‘hi’\x00",
		"😀\x00😀", "\u2028\x00\u2029",
	}
	for _, s := range strs {
		reqs = append(reqs,
			probeReq{Fn: "normalize_for_match", S1: s},
			probeReq{Fn: "line_tag", S1: s},
			probeReq{Fn: "to_lf_lines", S1: s},
			probeReq{Fn: "detect_eol", S1: s},
			probeReq{Fn: "line_ending", S1: s, S2: "FB"},
			probeReq{Fn: "find_occurrences", S1: s, S2: "\x00"},
			probeReq{Fn: "find_line_occurrences", S1: s, S2: ""},
			probeReq{Fn: "apply_range_edit", S1: s, I1: 1, I2: 1, S2: "X"},
			probeReq{Fn: "verify_range_checksum", S1: s, I1: 1, I2: 1, S2: "ab"},
		)
		for _, oldS := range []string{"a", "‘hi’", "x"} {
			reqs = append(reqs,
				probeReq{Fn: "compute_edit", S1: s, S2: oldS, S3: "z", B1: false},
				probeReq{Fn: "find_replacement", S1: s, S2: oldS, B1: false},
				probeReq{Fn: "compute_edit_result", S1: s, S2: oldS, S3: "z", B1: false},
			)
		}
	}
	for _, env := range []map[string]string{{"CAVE_TOOLS_MODE": "off\x00"}, {"CAVE_TOOLS_MODE": "\u000boff\u000c"}, {"CAVE_TOOLS_MODE": "hi\u000bnt"}} {
		reqs = append(reqs, probeReq{Fn: "active_edit_mode", Env: env})
	}
	assertParity(t, reqs)
}

func TestParityExtremeInt64Bounds(t *testing.T) {
	vals := []int64{
		-9223372036854775808, // math.MinInt64
		-9223372036854775807,
		-1000000000000,
		-1, 0, 1, 2, 3,
		1000000000000,
		9223372036854775806,
		9223372036854775807, // math.MaxInt64
	}
	var reqs []probeReq
	for _, a := range vals {
		for _, b := range vals {
			reqs = append(reqs,
				probeReq{Fn: "range_checksum", Lines1: []string{"a", "b", "c", ""}, I1: a, I2: b},
				probeReq{Fn: "apply_range_edit", S1: "a\nb\nc\n", I1: a, I2: b, S2: "x"},
				probeReq{Fn: "apply_move_lines", S1: "a\nb\nc\n", I1: a, I2: b, I3: b},
				probeReq{Fn: "apply_move_lines", S1: "a\nb\nc\n", I1: a, I2: a, I3: b},
				probeReq{Fn: "verify_range_checksum", S1: "a\nb\nc", I1: a, I2: b, S2: "ffffffff"},
				probeReq{Fn: "format_numbered_line", I1: a, S1: "x"},
				probeReq{Fn: "format_numbered_window", Lines1: []string{"a", "b", "c"}, I1: a, I2: b},
			)
		}
	}
	assertParity(t, reqs)
}
