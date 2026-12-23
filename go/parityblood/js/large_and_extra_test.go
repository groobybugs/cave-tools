//go:build parityblood

package jsparity

import (
	"encoding/json"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/groobybugs/cave-tools/go/internal/jsjson"
	"github.com/groobybugs/cave-tools/go/internal/jsre"
)

func fnv1a64(data []byte) uint64 {
	h := uint64(14695981039346656037)
	for _, b := range data {
		h ^= uint64(b)
		h *= 1099511628211
	}
	return h
}

func splitFNV(parts []string) string {
	h := uint64(14695981039346656037)
	for _, p := range parts {
		for i := 0; i < len(p); i++ {
			h ^= uint64(p[i])
			h *= 1099511628211
		}
		h ^= 0
		h *= 1099511628211
	}
	return strconv.FormatUint(h, 10)
}

func intSliceEq(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type largeReply struct {
	OK         bool     `json:"ok"`
	Error      string   `json:"error"`
	IsMatch    bool     `json:"is_match"`
	FindIndex  []int    `json:"find_index"`
	Sub        []int    `json:"sub"`
	MatchCount int      `json:"match_count"`
	FirstIdx   []int    `json:"first_idx"`
	LastIdx    []int    `json:"last_idx"`
	ReplLen    int      `json:"repl_len"`
	ReplHash   string   `json:"repl_hash"`
	SplitCount int      `json:"split_count"`
	SplitHash  string   `json:"split_hash"`
	Results    []string `json:"results"`
}

func TestLargeInputsParityAndPerf(t *testing.T) {
	const target = 5 << 20 // 5,242,880 bytes (5 MiB)
	mkBlock := func(unit string, _ byte) string {
		s := strings.Repeat(unit, target/len(unit)+2)
		s = s[:target]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		return s
	}

	textBlock := "line one word\nline two\u00a0more  words\ttabbed  text \r\nplain ascii segment with spaces and\r\n\n\nquotes \"x\" and values=12345 ;\n"
	bearerBlock := "prefix Authorization: Be" + "arer abcdef1234567890ABCDEF " + strings.Repeat("z", 60) + " end\r\n"
	blankBlock := "a\r\nb\n\nc\n\n\n" + strings.Repeat("w", 20) + "\n"

	cases := []struct {
		name  string
		src   string
		flags string
		input string
		repl  string
	}{
		{"ws-plus", `\s+`, "g", mkBlock(textBlock, 'x'), "_"},
		{"bearer-redact", `(bearer\s+)([a-zA-Z0-9\-_.]{8,})`, "gi", mkBlock(bearerBlock, 'z'), `${1}[REDACTED:$2]`},
		{"blank-lines", `(\r?\n){3,}`, "g", mkBlock(blankBlock, 'w'), "\n\n"},
		{"env-anchors-m", `^[A-Za-z_][A-Za-z0-9_]*\s*=\s*\S+`, "gm", mkBlock("FOO=bar BAZ=qux\nHELLO = world123\nvalue not anchor\n", 'x'), "$0!"},
		{"nested-plus-bomb", `(a+)+b`, "", strings.Repeat("a", target) + "c", "$1"},
		{"many-a-bomb", `a+a+a+a+a+b`, "", strings.Repeat("a", target) + "c", "x"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.input) < 5_000_000 {
				t.Fatalf("input smaller than 5 MB: %d", len(tc.input))
			}
			gre, err := jsre.Compile(tc.src, tc.flags)
			if err != nil {
				t.Fatalf("Go compile %q: %v", tc.src, err)
			}

			gStart := time.Now()
			wantMatch := gre.MatchString(tc.input)
			wantFI := gre.FindStringIndex(tc.input)
			wantSub := gre.FindStringSubmatchIndex(tc.input)
			rows := gre.FindAllStringSubmatchIndex(tc.input, -1)
			wantFirst, wantLast := []int(nil), []int(nil)
			if len(rows) > 0 {
				wantFirst = rows[0]
				wantLast = rows[len(rows)-1]
			}
			wantRepl := gre.ReplaceAllString(tc.input, tc.repl)
			wantReplLen := len(wantRepl)
			wantReplHash := strconv.FormatUint(fnv1a64([]byte(wantRepl)), 10)
			wantParts := gre.Split(tc.input, -1)
			wantSplitCount := len(wantParts)
			wantSplitHash := splitFNV(wantParts)
			goDur := time.Since(gStart)

			t0 := time.Now()
			raw := runProbeRaw(t, "re_large", map[string]any{
				"src": tc.src, "flags": tc.flags, "input": tc.input, "repl": tc.repl,
			})
			bloodWall := time.Since(t0)
			var got largeReply
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("decode re_large reply: %v (%s)", err, string(raw[:min(len(raw), 500)]))
			}
			if got.OK != true {
				t.Fatalf("re_large inner ok=false: %s", got.Error)
			}
			if got.IsMatch != wantMatch {
				t.Fatalf("%s: is_match got %v want %v", tc.src, got.IsMatch, wantMatch)
			}
			if !intSliceEq(got.FindIndex, wantFI) {
				t.Fatalf("%s: find_index got %v want %v", tc.src, got.FindIndex, wantFI)
			}
			if !intSliceEq(got.Sub, wantSub) {
				t.Fatalf("%s: sub got %v want %v", tc.src, got.Sub, wantSub)
			}
			if got.MatchCount != len(rows) {
				t.Fatalf("%s: match_count got %d want %d", tc.src, got.MatchCount, len(rows))
			}
			if !intSliceEq(got.FirstIdx, wantFirst) || !intSliceEq(got.LastIdx, wantLast) {
				t.Fatalf("%s: first/last idx got %v/%v want %v/%v", tc.src, got.FirstIdx, got.LastIdx, wantFirst, wantLast)
			}
			if got.ReplLen != wantReplLen || got.ReplHash != wantReplHash {
				t.Fatalf("%s: replace_all mismatch: got len=%d hash=%s want len=%d hash=%s", tc.src, got.ReplLen, got.ReplHash, wantReplLen, wantReplHash)
			}
			if got.SplitCount != wantSplitCount || got.SplitHash != wantSplitHash {
				t.Fatalf("%s: split mismatch: got count=%d hash=%s want count=%d hash=%s", tc.src, got.SplitCount, got.SplitHash, wantSplitCount, wantSplitHash)
			}
			if bloodWall > 60*time.Second {
				t.Fatalf("Blood large-input call too slow (%v) — quadratic behavior suspected", bloodWall)
			}
			t.Logf("input bytes=%d Go compute=%v Blood(incl JSON+hash+find_all)=%v matches=%d", len(tc.input), goDur.Round(time.Millisecond), bloodWall.Round(time.Millisecond), got.MatchCount)
		})
	}
}

func runProbeRaw(t *testing.T, fn string, args map[string]any) json.RawMessage {
	t.Helper()
	lines := runProbeLines(t, []map[string]any{{"fn": fn, "args": args}})
	return lines[0]
}

func genRandomClass(rng *rand.Rand) string {
	pieces := []string{
		`a`, `b`, `z`, `0`, `9`, ` `, `-`, `--`, `&`, `&&`, `[`, `]`, `^`, `.`, `/`, `é`, `Σ`, `😀`,
		`\d`, `\D`, `\w`, `\W`, `\s`, `\S`, `\b`, `\t`, `\n`, `\r`, `\v`, `\f`, `\\`, `\]`, `\[`, `\-`, `\^`,
		`\u00a0`, `\uD800`, `\uD7FF`, `\uE000`, `\x41`, `\x2d`, `\uD800-\uDFFF`, `[:alpha:]`, `[:^digit:]`, `[:alnum:]`, `[:bogus:]`,
	}
	n := rng.Intn(8)
	var sb strings.Builder
	sb.WriteByte('[')
	if rng.Intn(3) == 0 {
		sb.WriteByte('^')
	}
	if rng.Intn(4) == 0 {
		sb.WriteByte(']')
	}
	for i := 0; i < n; i++ {
		p := pieces[rng.Intn(len(pieces))]
		if strings.Contains(p, "-") && !strings.HasPrefix(p, "\\") && rng.Intn(2) == 0 {
			p += pieces[rng.Intn(len(pieces))]
		}
		sb.WriteString(p)
		if rng.Intn(5) == 0 {
			sb.WriteByte('-')
		}
	}
	sb.WriteByte(']')
	return sb.String()
}

func TestRandomClassAndFlagPatternsParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0xABCD1234))
	cases := make([]suiteCase, 0, 4000)
	for i := 0; i < 4000; i++ {
		var sb strings.Builder
		parts := 1 + rng.Intn(3)
		for j := 0; j < parts; j++ {
			switch rng.Intn(4) {
			case 0, 1:
				sb.WriteString(genRandomClass(rng))
			case 2:
				sb.WriteString(`\` + string("dDwWsSbB"[rng.Intn(8)]))
			default:
				sb.WriteString(string("abc xyz"[rng.Intn(7)]))
			}
			if rng.Intn(3) == 0 {
				qs := []string{"*", "+", "?", "*?", "+?", "??", "{0,2}", "{1,3}?"}
				sb.WriteString(qs[rng.Intn(len(qs))])
			}
		}
		fl := []string{"", "g", "i", "m", "s", "u", "gi", "imsu"}[rng.Intn(8)]
		src := sb.String()
		inputs := append(baseInputPool(), genClassInputs(rng, 40)...)
		cases = append(cases, suiteCase{Src: src, Flags: fl, Inputs: inputs})
	}
	got := runReSuite(t, cases, 15)
	accepted := 0
	for i, c := range cases {
		if got[i].OK {
			accepted++
		}
		comparePatternSuite(t, c, got[i])
	}
	t.Logf("Random class/escape/boundary full method parity: %d patterns (%d compiled)", len(cases), accepted)
}

func genClassInputs(rng *rand.Rand, n int) []string {
	chars := []string{"a", "b", "c", "0", "9", "-", "&", "[", "]", "^", "\\", " ", "\t", "\n", "\r", "\v", "\f", "\u00a0", "é", "Σ", "١", "😀", "ſ", "K"}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		var sb strings.Builder
		l := rng.Intn(14)
		for j := 0; j < l; j++ {
			sb.WriteString(chars[rng.Intn(len(chars))])
		}
		out = append(out, sb.String())
	}
	return out
}

func TestFloatFormattingAndRoundTripParity(t *testing.T) {
	rng := rand.New(rand.NewSource(314159))
	numTexts := make([]string, 0, 20000)
	for i := 0; i < 12000; i++ {
		var f float64
		switch i % 4 {
		case 0:
			f = math.Float64frombits(rng.Uint64())
		case 1:
			f = (rng.Float64() - 0.5) * math.Pow10(rng.Intn(60)-30)
		case 2:
			// Boundaries around powers of 10 / 1e-6 / 1e21.
			p := math.Pow10(rng.Intn(40) - 20)
			f = p * (1 + (rng.Float64()-0.5)*1e-15)
		default:
			f = math.Float64frombits(rng.Uint64() & 0xFFFFFFFFFFFFF) // subnormals
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			f = 1.25
		}
		switch i % 3 {
		case 0:
			numTexts = append(numTexts, strconv.FormatFloat(f, 'e', -1, 64))
		case 1:
			numTexts = append(numTexts, strconv.FormatFloat(f, 'f', -1, 64))
		default:
			numTexts = append(numTexts, strconv.FormatFloat(f, 'g', -1, 64))
		}
	}
	// Also subnormal exact underflows/overflows strings.
	numTexts = append(numTexts, "4.9406564584124654e-324", "2.4703282292062327e-324", "1e-323", "-4.9e-324")

	gotStrings := make([]string, 0, len(numTexts))
	for start := 0; start < len(numTexts); start += 2000 {
		end := start + 2000
		if end > len(numTexts) {
			end = len(numTexts)
		}
		pr := runProbe(t, "stringify_numbers", map[string]any{"inputs": numTexts[start:end]})
		if !pr.OK {
			t.Fatalf("stringify_numbers failed: %s", pr.Error)
		}
		var vals []string
		if err := json.Unmarshal(pr.Values, &vals); err != nil {
			t.Fatal(err)
		}
		gotStrings = append(gotStrings, vals...)
	}
	for i, nt := range numTexts {
		want, err := json.Marshal(stringifyGoNumberText(nt))
		if err != nil {
			t.Fatalf("marshal %q: %v", nt, err)
		}
		if gotStrings[i] != string(want) {
			t.Fatalf("float format mismatch on %q: Blood %s Go %s", nt, gotStrings[i], string(want))
		}
	}

	// Round-trip through jsjson.Parse -> Stringify -> float64 exact bits.
	parseInputs := append([]string{}, numTexts...)
	for start := 0; start < len(parseInputs); start += 2000 {
		end := start + 2000
		if end > len(parseInputs) {
			end = len(parseInputs)
		}
		pr := runProbe(t, "jsjson_parse", map[string]any{"inputs": parseInputs[start:end]})
		if !pr.OK {
			t.Fatal(pr.Error)
		}
		var rows []struct {
			OK        bool            `json:"ok"`
			Value     json.RawMessage `json:"value"`
			Stringify string          `json:"stringify"`
		}
		if err := json.Unmarshal(pr.Results, &rows); err != nil {
			t.Fatal(err)
		}
		for j, row := range rows {
			in := parseInputs[start+j]
			if !row.OK {
				t.Fatalf("Parse rejected number literal %q", in)
			}
			v, err := strconv.ParseFloat(in, 64)
			if err != nil && !strings.Contains(err.Error(), "value out of range") {
				t.Fatalf("Go ParseFloat(%q): %v", in, err)
			}
			if math.IsInf(v, 0) {
				// Parse returns float64 Inf; StringifyValue converts to null.
				if row.Stringify != "null" {
					t.Fatalf("overflow literal %q stringify = %s, want null", in, row.Stringify)
				}
				continue
			}
			var f float64
			if err := json.Unmarshal([]byte(row.Stringify), &f); err != nil {
				t.Fatalf("decode stringify %q for %q: %v", row.Stringify, in, err)
			}
			if math.Float64bits(f) != math.Float64bits(v) {
				t.Fatalf("Parse round-trip bits mismatch for %q: got %v (%x), want %v (%x)", in, f, math.Float64bits(f), v, math.Float64bits(v))
			}
		}
	}
	t.Logf("Float formatting & Parse float64 round-trip verified on %d literals", len(numTexts))
}

func TestManyRandomInputsOnCorePatterns(t *testing.T) {
	// >= 2,000 seeded random pure-function inputs tested across multiple patterns and flags.
	rng := rand.New(rand.NewSource(5150))
	inputs := genClassInputs(rng, 5000)
	pats := []patternCase{
		{Src: `\s+`, Flags: "g"},
		{Src: `(bearer\s+)([a-zA-Z0-9\-_.]{8,})`, Flags: "gi"},
		{Src: `^(\s*)(export\s+)?(async\s+)?function\s+(\w+)`, Flags: ""},
		{Src: `\bcat\b`, Flags: "i"},
		{Src: `[\u00a0\u2000-\u200a]`, Flags: ""},
		{Src: `(?:a|ab)*?b`, Flags: ""},
		{Src: `\d+|\w+`, Flags: ""},
		{Src: `(?P<tok>[a-z]+)(?:[-_](\d+))?`, Flags: ""},
	}
	cases := make([]suiteCase, 0, len(pats))
	for _, p := range pats {
		cases = append(cases, suiteCase{Src: p.Src, Flags: p.Flags, Inputs: inputs})
	}
	got := runReSuite(t, cases, 2)
	for i, c := range cases {
		comparePatternSuite(t, c, got[i])
	}
	t.Logf("Checked 5,000 seeded random inputs across %d core patterns", len(pats))
}

func stringifyGoNumberText(nt string) any {
	return jsjson.StringifyValue(json.Number(nt))
}
