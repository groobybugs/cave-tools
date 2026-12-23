//go:build parityblood

package statsparity

import (
	"context"
	"math"
	"math/rand"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

const randomCount = 2500

func randomString(rng *rand.Rand, alphabet []string, maxParts int) string {
	n := rng.Intn(maxParts + 1)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(alphabet[rng.Intn(len(alphabet))])
	}
	return b.String()
}

func randomTextBlock(rng *rand.Rand, maxLines int) string {
	n := rng.Intn(maxLines + 1)
	lines := make([]string, 0, n)
	for i := 0; i < n; i++ {
		switch rng.Intn(6) {
		case 0:
			lines = append(lines, "")
		case 1:
			lines = append(lines, "line "+itoa(rng.Intn(1000)))
		case 2:
			lines = append(lines, "ERROR request failed req="+itoa(rng.Intn(100)))
		case 3:
			lines = append(lines, "2026-01-01T00:00:00Z INFO id="+itoa(rng.Intn(100)))
		case 4:
			lines = append(lines, "😀 unicode 中文 "+itoa(rng.Intn(10)))
		default:
			lines = append(lines, randomString(rng, []string{"a", "b", "1", " ", "\t", "é", "😀"}, 12))
		}
	}
	return strings.Join(lines, "\n")
}

func randomF64Bound(rng *rand.Rand) any {
	switch rng.Intn(12) {
	case 0:
		return "Infinity"
	case 1:
		return "-Infinity"
	case 2:
		return "NaN"
	case 3:
		return 0
	case 4:
		return -0.0
	case 5:
		return float64(rng.Intn(15))
	case 6:
		return -float64(rng.Intn(15))
	case 7:
		return float64(rng.Intn(1000)) / 100.0
	case 8:
		return float64(rng.Intn(1000)+1) / -100.0
	case 9:
		return 1e20
	case 10:
		return -1e20
	default:
		return float64(rng.Intn(200))
	}
}

func randomF64(rng *rand.Rand) float64 {
	switch rng.Intn(8) {
	case 0:
		return math.Inf(1)
	case 1:
		return math.Inf(-1)
	case 2:
		return math.NaN()
	case 3:
		return 0
	case 4:
		return float64(rng.Intn(20))
	case 5:
		return -float64(rng.Intn(20))
	case 6:
		return float64(rng.Intn(2000)) / 100.0
	default:
		return float64(rng.Intn(200))
	}
}

func TestRandomPureFunctionsParity(t *testing.T) {
	pe := newProbeEnv(t)
	ctx := context.Background()
	compression.SetBudget(ctx, "bash", 50, 15, 35, numberPtr(6000))
	compression.SetBudget(ctx, "grep", 60, 30, 30, numberPtr(6000))
	compression.SetBudget(ctx, "web", 120, 60, 60, numberPtr(8000))
	compression.SetBudget(ctx, "read", 200, 100, 100, nil)
	compression.SetBudget(ctx, "find", 120, 60, 60, nil)
	compression.SetBudget(ctx, "ls", 60, 30, 30, nil)

	rng := rand.New(rand.NewSource(20260821))

	// strip_ansi
	ansiAlphabet := []string{"\x1b[31m", "\x1b[0m", "\x1b[2K", "\x1b[1;1H", "\u009b31m", "\u009b0m", "a", "é", "😀", " ", "\n", "\x1b", "[12;34m", "m"}
	inputs := make([]string, 0, randomCount)
	want := make([]string, 0, randomCount)
	for i := 0; i < randomCount; i++ {
		s := randomString(rng, ansiAlphabet, 30)
		inputs = append(inputs, s)
		want = append(want, compression.StripAnsi(s))
	}
	raw := runProbe(t, pe.env, "strip_ansi", map[string]any{"inputs": inputs})
	assertSameJSON(t, "random strip_ansi", want, raw)

	// collapse_blank_lines
	blankAlphabet := []string{"a", "b", "\r", "\n", "\r\n", "\n\n", "\n\n\n", "😀", "中文", "\x00", "\u2028"}
	inputs = inputs[:0]
	want = want[:0]
	for i := 0; i < randomCount; i++ {
		s := randomString(rng, blankAlphabet, 40)
		inputs = append(inputs, s)
		want = append(want, compression.CollapseBlankLines(s))
	}
	raw = runProbe(t, pe.env, "collapse_blank_lines", map[string]any{"inputs": inputs})
	assertSameJSON(t, "random collapse_blank_lines", want, raw)

	// collapse_repeated_lines
	inputs = inputs[:0]
	want = want[:0]
	for i := 0; i < randomCount; i++ {
		s := randomTextBlock(rng, 30)
		inputs = append(inputs, s)
		want = append(want, compression.CollapseRepeatedLines(s))
	}
	raw = runProbe(t, pe.env, "collapse_repeated_lines", map[string]any{"inputs": inputs})
	assertSameJSON(t, "random collapse_repeated_lines", want, raw)

	// truncate_lines
	cases := make([]map[string]any, 0, randomCount)
	want = want[:0]
	for i := 0; i < randomCount; i++ {
		text := randomTextBlock(rng, 12)
		maxLines := randomF64(rng)
		head := randomF64(rng)
		tail := randomF64(rng)
		cases = append(cases, map[string]any{
			"text": text, "max_lines": headOrSpecial(maxLines), "head_lines": headOrSpecial(head), "tail_lines": headOrSpecial(tail),
		})
		want = append(want, compression.TruncateLines(text, maxLines, head, tail))
	}
	raw = runProbe(t, pe.env, "truncate_lines", map[string]any{"cases": cases})
	assertSameJSON(t, "random truncate_lines", want, raw)

	// truncate_long_output
	inputs = inputs[:0]
	want = want[:0]
	for i := 0; i < randomCount; i++ {
		var s string
		if i%2 == 0 {
			lines := make([]string, 0, 600)
			for j := 0; j < 560+rng.Intn(60); j++ {
				lines = append(lines, "row "+itoa(j))
			}
			s = strings.Join(lines, "\n")
		} else {
			s = randomTextBlock(rng, 80)
		}
		inputs = append(inputs, s)
		want = append(want, compression.TruncateLongOutput(s))
	}
	raw = runProbe(t, pe.env, "truncate_long_output", map[string]any{"inputs": inputs})
	assertSameJSON(t, "random truncate_long_output", want, raw)

	// truncate_chars
	cases = cases[:0]
	want = want[:0]
	for i := 0; i < randomCount; i++ {
		text := randomTextBlock(rng, 15)
		maxChars := randomF64(rng)
		head := randomF64(rng)
		tail := randomF64(rng)
		cases = append(cases, map[string]any{
			"text": text, "max_chars": headOrSpecial(maxChars), "head_lines": headOrSpecial(head), "tail_lines": headOrSpecial(tail),
		})
		want = append(want, compression.TruncateChars(text, maxChars, head, tail))
	}
	raw = runProbe(t, pe.env, "truncate_chars", map[string]any{"cases": cases})
	assertSameJSON(t, "random truncate_chars", want, raw)

	// compact_json / compact_jsonl
	jsonAlphabet := []string{"{", "}", "[", "]", `"a"`, `"b c"`, "1", "0", "-2", "1.5", "1e3", ",", ":", " ", "\n", "\t", "true", "false", "null", `"\\n"`, `"é"`}
	inputs = inputs[:0]
	rawWant := make([]any, 0, randomCount)
	for i := 0; i < randomCount; i++ {
		var s string
		switch i % 4 {
		case 0:
			s = randomString(rng, jsonAlphabet, 25)
		case 1:
			s = "{\n  \"a\": " + itoa(rng.Intn(100)) + ",\n  \"b\": [1, 2, 3]\n}"
		case 2:
			s = "{ \"x\": 1 }\n{ \"y\": " + itoa(rng.Intn(10)) + " }\n"
		default:
			s = `{"key": "` + strings.Repeat("x", rng.Intn(8)) + `"}`
		}
		inputs = append(inputs, s)
		if r := compression.CompactJSON(s); r != nil {
			rawWant = append(rawWant, *r)
		} else {
			rawWant = append(rawWant, nil)
		}
	}
	raw = runProbe(t, pe.env, "compact_json", map[string]any{"inputs": inputs})
	assertSameJSON(t, "random compact_json", rawWant, raw)

	rawWant = rawWant[:0]
	for _, s := range inputs {
		if r := compression.CompactJSONL(s); r != nil {
			rawWant = append(rawWant, *r)
		} else {
			rawWant = append(rawWant, nil)
		}
	}
	raw = runProbe(t, pe.env, "compact_jsonl", map[string]any{"inputs": inputs})
	assertSameJSON(t, "random compact_jsonl", rawWant, raw)

	// extract_structured_data
	cases = cases[:0]
	want = want[:0]
	for i := 0; i < randomCount; i++ {
		var text string
		switch i % 4 {
		case 0:
			text = "<root>  <a>" + itoa(rng.Intn(10)) + "</a>\n\n  <b>2</b>  </root>"
		case 1:
			text = "{\n  \"a\": [1, 2, 3]\n}"
		case 2:
			text = "{ \"a\": 1 }\n{ \"b\": 2 }\n"
		default:
			text = randomString(rng, []string{"<", ">", " ", "\n", "a", "1", "é", "&"}, 25)
		}
		hint := randomString(rng, []string{"ls", "cat", "jq", "echo"}, 2)
		cases = append(cases, map[string]any{"text": text, "command_hint": hint})
		want = append(want, compression.ExtractStructuredData(text, hint))
	}
	raw = runProbe(t, pe.env, "extract_structured_data", map[string]any{"cases": cases})
	assertSameJSON(t, "random extract_structured_data", want, raw)

	// strip_leading_rtk
	cmdtokens := []string{"rtk", "RTK", "Rtk", "rtk.exe", ".exe", "FOO=1", `A="x y"`, `B='z'`, "C=", "git", "status", " ", "  ", "\t", "\n", `"rtk`, `rtk"`, "`rtk`", "'rtk'", "--flag", "é", "中文", "😀", "K=1", "\u00a0", "\u2028", "\u2029", "\u3000", "\u2003", "\ufeff", "\u0085"}
	inputs = inputs[:0]
	wantPair := make([][2]any, 0, randomCount)
	for i := 0; i < randomCount; i++ {
		s := randomString(rng, cmdtokens, 12)
		inputs = append(inputs, s)
		v, ok := compression.StripLeadingRtk(s)
		wantPair = append(wantPair, [2]any{v, ok})
	}
	raw = runProbe(t, pe.env, "strip_leading_rtk", map[string]any{"inputs": inputs})
	assertSameJSON(t, "random strip_leading_rtk", wantPair, raw)

	// hash_content
	inputs = inputs[:0]
	want = want[:0]
	for i := 0; i < randomCount; i++ {
		s := randomString(rng, []string{"a", "b", "é", "😀", "中文", "\n", "\x00"}, 40)
		inputs = append(inputs, s)
		want = append(want, compression.HashContent([]byte(s)))
	}
	raw = runProbe(t, pe.env, "hash_content", map[string]any{"inputs": inputs})
	assertSameJSON(t, "random hash_content", want, raw)

	// reduction_percent
	cases = cases[:0]
	wantF := make([]float64, 0, randomCount)
	for i := 0; i < randomCount; i++ {
		rawChars := int64(rng.Intn(2000) - 500)
		savedChars := int64(rng.Intn(2000) - 500)
		dedup := int64(rng.Intn(1000) - 100)
		if i%3 == 0 {
			cases = append(cases, map[string]any{"raw_chars": rawChars, "saved_chars": savedChars, "dedup_saved_chars": dedup})
			wantF = append(wantF, compression.ReductionPercent(rawChars, savedChars, dedup))
		} else if i%3 == 1 {
			cases = append(cases, map[string]any{"raw_chars": rawChars, "saved_chars": savedChars})
			wantF = append(wantF, compression.ReductionPercent(rawChars, savedChars))
		} else {
			cases = append(cases, map[string]any{"raw_chars": rawChars, "saved_chars": savedChars, "dedup_saved_chars": 0})
			wantF = append(wantF, compression.ReductionPercent(rawChars, savedChars))
		}
	}
	raw = runProbe(t, pe.env, "reduction_percent", map[string]any{"cases": cases})
	assertSameJSON(t, "random reduction_percent", wantF, raw)

	// efficiency_meter
	cases = cases[:0]
	want = want[:0]
	for i := 0; i < randomCount; i++ {
		pct := (float64(rng.Intn(2200)) - 100.0) / 10.0
		if i%17 == 0 {
			pct = math.Inf(1)
		} else if i%19 == 0 {
			pct = math.Inf(-1)
		}
		width := rng.Intn(40)
		if i%2 == 0 {
			cases = append(cases, map[string]any{"percent": headOrSpecial(pct), "width": width})
			want = append(want, compression.EfficiencyMeter(pct, width))
		} else {
			cases = append(cases, map[string]any{"percent": headOrSpecial(pct)})
			want = append(want, compression.EfficiencyMeter(pct))
		}
	}
	raw = runProbe(t, pe.env, "efficiency_meter", map[string]any{"cases": cases})
	assertSameJSON(t, "random efficiency_meter", want, raw)

	// fits_budget / budgeted_text
	tools := []string{"bash", "read", "grep", "web", "find", "ls", "no-such-tool"}
	fitsCases := make([]map[string]any, 0, randomCount)
	fitsWant := make([]bool, 0, randomCount)
	budCases := make([]map[string]any, 0, randomCount)
	budWant := make([]string, 0, randomCount)
	for i := 0; i < randomCount; i++ {
		text := randomTextBlock(rng, 60)
		tool := tools[rng.Intn(len(tools))]
		if i%2 == 0 {
			limit := rng.Intn(2000)
			fitsCases = append(fitsCases, map[string]any{"text": text, "tool": tool, "max_bytes": limit})
			fitsWant = append(fitsWant, compression.FitsBudget(text, tool, limit))
		} else {
			fitsCases = append(fitsCases, map[string]any{"text": text, "tool": tool})
			fitsWant = append(fitsWant, compression.FitsBudget(text, tool))
		}
		budCases = append(budCases, map[string]any{"text": text, "tool": tool})
		budWant = append(budWant, compression.BudgetedText(text, tool))
	}
	raw = runProbe(t, pe.env, "fits_budget", map[string]any{"cases": fitsCases})
	assertSameJSON(t, "random fits_budget", fitsWant, raw)
	raw = runProbe(t, pe.env, "budgeted_text", map[string]any{"cases": budCases})
	assertSameJSON(t, "random budgeted_text", budWant, raw)
}

func headOrSpecial(v f64) any {
	if math.IsNaN(v) {
		return "NaN"
	}
	if math.IsInf(v, 1) {
		return "Infinity"
	}
	if math.IsInf(v, -1) {
		return "-Infinity"
	}
	return v
}

type f64 = float64
