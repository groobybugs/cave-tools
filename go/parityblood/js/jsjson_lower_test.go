//go:build parityblood

package jsparity

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/jsjson"
	"github.com/groobybugs/cave-tools/go/internal/jsre"
)

func TestIsSpaceExhaustive(t *testing.T) {
	const batch = 20000
	for start := 0; start <= 0x10FFFF; start += batch {
		end := start + batch - 1
		if end > 0x10FFFF {
			end = 0x10FFFF
		}
		inputs := make([]string, 0, end-start+1)
		for r := start; r <= end; r++ {
			inputs = append(inputs, strconv.Itoa(r))
		}
		pr := runProbe(t, "is_space", map[string]any{"inputs": inputs})
		if !pr.OK {
			t.Fatalf("is_space probe failed: %s", pr.Error)
		}
		got := decodeBoolArray(t, pr.Values)
		if len(got) != len(inputs) {
			t.Fatalf("got %d values, want %d", len(got), len(inputs))
		}
		for i, b := range got {
			want := jsre.IsSpace(rune(start + i))
			if b != want {
				t.Fatalf("is_space(U+%04X) = %v, want %v", start+i, b, want)
			}
		}
	}
}

func TestWhitespaceFunctionsParity(t *testing.T) {
	curated := []string{
		"", " ", "abc", "  abc  ", "\u00a0abc\u00a0", "\ufeff abc \ufeff", "\u0085abc\u0085",
		"\u2028abc\u2029", "\v\fabc\t", "\u3000abc\u3000", "\u2000abc\u200a", "\u1680abc\u1680",
		"a b", "\n\rabc\n\r", "  a   b  ", " a", "a ", "\u00a0a\u00a0b\ufeff", "a\u0085b", "a\nb\rc",
		"a\u2028b\u2029c", "\t\v\f a \t", "\u200b a \u200b",
	}
	rng := rand.New(rand.NewSource(0xC0FFEE))
	alphabet := []string{
		" ", "\t", "\n", "\v", "\f", "\r", "\u00a0", "\u1680", "\u2028", "\u2029", "\u202f", "\u205f",
		"\u3000", "\ufeff", "\u0085", "\u200b", "a", "B", "1", "-", "_", "é", "😀", "Σ", "\u2000", "\u200a", "\u2060",
	}
	inputs := append([]string{}, curated...)
	for i := 0; i < 5000; i++ {
		n := rng.Intn(40)
		var b strings.Builder
		for j := 0; j < n; j++ {
			b.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		inputs = append(inputs, b.String())
	}

	gotTrim := runProbeStrings(t, "trim", inputs)
	gotStart := runProbeStrings(t, "trim_start", inputs)
	gotEnd := runProbeStrings(t, "trim_end", inputs)
	gotSplitRaw := make([]json.RawMessage, 0, len(inputs))
	for start := 0; start < len(inputs); start += 500 {
		end := start + 500
		if end > len(inputs) {
			end = len(inputs)
		}
		pr := runProbe(t, "split_ws", map[string]any{"inputs": inputs[start:end]})
		if !pr.OK {
			t.Fatalf("split_ws failed: %s", pr.Error)
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(pr.Values, &rows); err != nil {
			t.Fatalf("decode split rows: %v", err)
		}
		gotSplitRaw = append(gotSplitRaw, rows...)
	}
	for i, in := range inputs {
		if gotTrim[i] != jsre.Trim(in) {
			t.Fatalf("Trim(%q) = %q, want %q", in, gotTrim[i], jsre.Trim(in))
		}
		if gotStart[i] != jsre.TrimStart(in) {
			t.Fatalf("TrimStart(%q) = %q, want %q", in, gotStart[i], jsre.TrimStart(in))
		}
		if gotEnd[i] != jsre.TrimEnd(in) {
			t.Fatalf("TrimEnd(%q) = %q, want %q", in, gotEnd[i], jsre.TrimEnd(in))
		}
		var gotParts []string
		if err := json.Unmarshal(gotSplitRaw[i], &gotParts); err != nil {
			t.Fatalf("decode split[%d]: %v", i, err)
		}
		wantParts := jsre.SplitWS(in)
		if len(gotParts) != len(wantParts) {
			t.Fatalf("SplitWS(%q) = %q, want %q", in, gotParts, wantParts)
		}
		for j := range gotParts {
			if gotParts[j] != wantParts[j] {
				t.Fatalf("SplitWS(%q)[%d] = %q, want %q", in, j, gotParts[j], wantParts[j])
			}
		}
	}
}

func TestToLowerJSFixturesAndExhaustive(t *testing.T) {
	caveDir := filepath.Join(repoRoot, "blood", "cave")
	_ = caveDir
	goJSTestdata := filepath.Join(repoRoot, "go", "internal", "jsre", "testdata")

	// lower_node.txt and lower_sequences.txt fixtures from Go tests.
	nodeMap := readLowerFixtureMap(t, filepath.Join(goJSTestdata, "lower_node.txt"))
	if len(nodeMap) != 1488 {
		t.Fatalf("lower_node map size = %d, want 1488", len(nodeMap))
	}
	seqIn, seqWant := readLowerSequences(t, filepath.Join(goJSTestdata, "lower_sequences.txt"))
	if len(seqIn) < 1000 {
		t.Fatalf("lower_sequences rows = %d, want >= 1000", len(seqIn))
	}
	seqGot := runProbeStrings(t, "to_lower_js", seqIn)
	for i, g := range seqGot {
		if g != jsre.ToLowerJS(seqIn[i]) {
			t.Fatalf("fixture sequence %d: input hex %x\n got %q\nwant %q (go %q)", i, seqIn[i], g, seqWant[i], jsre.ToLowerJS(seqIn[i]))
		}
	}

	// Exhaustive single code point sweep against Go jsre.ToLowerJS.
	const batch = 10000
	for start := 0; start <= 0x10FFFF; start += batch {
		end := start + batch
		if end > 0x10FFFF+1 {
			end = 0x10FFFF + 1
		}
		inputs := make([]string, 0, end-start)
		for r := start; r < end; r++ {
			if r >= 0xD800 && r <= 0xDFFF {
				continue
			}
			inputs = append(inputs, string(rune(r)))
		}
		got := runProbeStrings(t, "to_lower_js", inputs)
		for i, g := range got {
			want := jsre.ToLowerJS(inputs[i])
			if g != want {
				t.Fatalf("ToLowerJS(%q) = %q, want %q", inputs[i], g, want)
			}
		}
	}

	// Exhaustive Final_Sigma contexts (cased before / after, ignorable in between).
	for _, prefix := range []string{"A", ""} {
		for start := 0; start <= 0x10FFFF; start += batch {
			end := start + batch
			if end > 0x10FFFF+1 {
				end = 0x10FFFF + 1
			}
			inputs := make([]string, 0, end-start)
			for r := start; r < end; r++ {
				if r >= 0xD800 && r <= 0xDFFF {
					continue
				}
				inputs = append(inputs, prefix+string(rune(r))+"\u03a3")
			}
			got := runProbeStrings(t, "to_lower_js", inputs)
			for i, g := range got {
				want := jsre.ToLowerJS(inputs[i])
				if g != want {
					t.Fatalf("ToLowerJS context %q = %q, want %q", inputs[i], g, want)
				}
			}
		}
	}

	// Random mixed strings including multiple sigmas and case-ignorable runs.
	rng := rand.New(rand.NewSource(42))
	pool := []string{"A", "B", "a", "z", "Σ", "σ", "ς", "İ", ".", "'", ":", "\u00b7", "\u0307", "\u200d", "\u1c89", "\ua7cb", "é", "中", "\u200b", " ", "\u0295"}
	mixed := make([]string, 0, 5000)
	for i := 0; i < 5000; i++ {
		n := 1 + rng.Intn(30)
		var b strings.Builder
		for j := 0; j < n; j++ {
			b.WriteString(pool[rng.Intn(len(pool))])
		}
		mixed = append(mixed, b.String())
	}
	mixedGot := runProbeStrings(t, "to_lower_js", mixed)
	for i, g := range mixedGot {
		if want := jsre.ToLowerJS(mixed[i]); g != want {
			t.Fatalf("random lower %q = %q, want %q", mixed[i], g, want)
		}
	}
}

func readLowerFixtureMap(t *testing.T, path string) map[rune]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[rune]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		cp, err := strconv.ParseInt(parts[0], 16, 32)
		if err != nil {
			t.Fatalf("parse cp: %v", err)
		}
		b, err := hex.DecodeString(parts[1])
		if err != nil {
			t.Fatalf("decode hex: %v", err)
		}
		out[rune(cp)] = string(b)
	}
	return out
}

func readLowerSequences(t *testing.T, path string) ([]string, []string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var in, want []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p := strings.Split(line, "\t")
		if len(p) != 2 {
			continue
		}
		bi, err1 := hex.DecodeString(p[0])
		bw, err2 := hex.DecodeString(p[1])
		if err1 != nil || err2 != nil {
			t.Fatal("bad hex in sequences")
		}
		in = append(in, string(bi))
		want = append(want, string(bw))
	}
	return in, want
}

func TestSyntaxErrorMessageParity(t *testing.T) {
	fixtureBytes, err := os.ReadFile(filepath.Join(repoRoot, "go", "internal", "jsjson", "testdata", "v8_errors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Input   string `json:"input"`
			Message string `json:"message"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(fixtureBytes, &fixture); err != nil {
		t.Fatal(err)
	}
	inputs := make([]string, 0, len(fixture.Cases)+30000)
	for _, tc := range fixture.Cases {
		inputs = append(inputs, tc.Input)
	}

	// Valid JSON cases from jsjson_test.go.
	inputs = append(inputs,
		"null", "true", "false", "0", "-0", "1.5e10", `"text"`, "[]", "{}",
		`{"a":[1,{"b":"c"}],"d":null}`, " \n\t[1,2,3] \r\n", `"\uD800"`,
		`"\ud83d\ude00"`, `"escaped \\ \" \/ \b \f \n \r \t"`, "123456789012345678901234567890",
	)

	// Seeded random mutations + random byte/unicode token strings.
	rng := rand.New(rand.NewSource(0x5eed))
	alphabet := []string{
		"{", "}", "[", "]", ",", ":", `"`, "\\", " ", "0", "1", "2", "3", "4", "5", "6", "7", "8", "9",
		".", "e", "E", "+", "-", "t", "f", "n", "N", "u", "x", "é", "😀", "\n", "\t", "\r", "\x01", "\ufeff", "\u2028",
	}
	docs := []string{
		`{"a":1,"b":[true,false,null],"c":"x"}`,
		`[1,2,3,{"a":[4,5]},6]`,
		`{"nested":{"deep":{"deeper":[1,2,{"k":"v"}]}}}`,
		`["😀","é",123,"\u0041","\n"]`,
		`{"a":"` + strings.Repeat("x", 60) + `","b":1}`,
	}
	for i := 0; i < 25000; i++ {
		var s string
		if i%2 == 0 {
			base := []rune(docs[i%len(docs)])
			edits := 1 + rng.Intn(4)
			for e := 0; e < edits; e++ {
				at := rng.Intn(len(base) + 1)
				mode := rng.Intn(3)
				switch mode {
				case 0:
					ch := []rune(alphabet[rng.Intn(len(alphabet))])
					next := make([]rune, 0, len(base)+len(ch))
					next = append(next, base[:at]...)
					next = append(next, ch...)
					next = append(next, base[at:]...)
					base = next
				case 1:
					if len(base) > 0 {
						idx := at
						if idx >= len(base) {
							idx = len(base) - 1
						}
						base = append(base[:idx], base[idx+1:]...)
					}
				default:
					if len(base) > 0 {
						idx := at
						if idx >= len(base) {
							idx = len(base) - 1
						}
						base[idx] = []rune(alphabet[rng.Intn(len(alphabet))])[0]
					}
				}
			}
			s = string(base)
		} else {
			n := rng.Intn(60)
			var b strings.Builder
			for j := 0; j < n; j++ {
				b.WriteString(alphabet[rng.Intn(len(alphabet))])
			}
			s = b.String()
		}
		inputs = append(inputs, s)
	}
	// Deep nesting contexts.
	for _, n := range []int{50, 500, 2000, 10000} {
		inputs = append(inputs, strings.Repeat("[", n), strings.Repeat("[", n)+"x", strings.Repeat("{\"a\":", n)+"1"+strings.Repeat("}", n))
	}

	got := runProbeStrings(t, "syntax_error_message", inputs)
	for i, in := range inputs {
		want := jsjson.SyntaxErrorMessage(in)
		if got[i] != want {
			t.Fatalf("SyntaxErrorMessage(%q) mismatch:\n got: %q\nwant: %q", in, got[i], want)
		}
	}
}

func TestParseAndStringifyParity(t *testing.T) {
	curated := []string{
		"null", "true", "false", "0", "-0", "1.5e10", `"text"`, "[]", "{}",
		`{"a":[1,{"b":"c"}],"d":null}`, " \n\t[1,2,3] \r\n", `"\uD800"`,
		`"\ud83d\ude00"`, `"escaped \\ \" \/ \b \f \n \r \t"`, "123456789012345678901234567890",
		"1e400", "-1e400", "1e309", "1e-400", "-1e-400", "-0.0", "0.0", "9007199254740993", "9007199254740995",
		`{"a":[1e400,{"b":-1e400}],"c":"x"}`, "{} x", "{} {}", "[1e400]x", "", "01", "-01", "1.",
		".5", "1e", "1e+", "-", "+1", "0x10", "NaN", "Infinity", "undefined", "1 2", "{} \n\t\r",
		"{}\v", "{}\f", "\u00a0{}", "[1,]", `{"a":1,}`, `{,}`, `{'a':1}`, `"\x41"`, `"\u12g4"`, "\"a\nb\"",
		`"\uDC00"`, `"\uD800\uDC00"`, `"\uD800\u0041"`, `"\uD83D\uDE00"`, `"\ud800\udc00"`, `{"b":2,"a":1,"b":3}`,
		"<>&\u2028\u2029", `"<>&\u2028\u2029"`, `{"<tag>&\u2028":"\u2029"}`,
		"1e-6", "1e-7", "1e20", "1e21", "5e-324", "1.7976931348623157e308", "1.7976931348623159e308", "2.2250738585072014e-308",
	}
	// Powers of ten and boundary literals.
	for e := -330; e <= 330; e += 3 {
		curated = append(curated, fmt.Sprintf("1e%d", e), fmt.Sprintf("-1e%d", e), fmt.Sprintf("1.2345678901234567e%d", e))
	}
	// Deep nesting around Go's maxNestingDepth (10000).
	for _, d := range []int{10, 500, 9999, 10000, 10001} {
		curated = append(curated, strings.Repeat("[", d)+"1"+strings.Repeat("]", d))
		curated = append(curated, strings.Repeat("[", d))
	}

	rng := rand.New(rand.NewSource(777))
	inputs := append([]string{}, curated...)
	for i := 0; i < 8000; i++ {
		switch rng.Intn(3) {
		case 0:
			inputs = append(inputs, randomJSONDoc(rng, 0))
		case 1:
			// Random numeric literal variations.
			var b strings.Builder
			if rng.Intn(2) == 0 {
				b.WriteByte('-')
			}
			nd := 1 + rng.Intn(25)
			for j := 0; j < nd; j++ {
				b.WriteByte(byte('0' + rng.Intn(10)))
			}
			if rng.Intn(2) == 0 {
				b.WriteByte('.')
				nd2 := 1 + rng.Intn(20)
				for j := 0; j < nd2; j++ {
					b.WriteByte(byte('0' + rng.Intn(10)))
				}
			}
			if rng.Intn(2) == 0 {
				b.WriteByte('e')
				switch rng.Intn(3) {
				case 0:
					b.WriteByte('+')
				case 1:
					b.WriteByte('-')
				}
				b.WriteString(strconv.Itoa(rng.Intn(400)))
			}
			inputs = append(inputs, b.String())
		default:
			// Mutated valid JSON.
			doc := []byte(randomJSONDoc(rng, 0))
			if len(doc) > 0 {
				at := rng.Intn(len(doc))
				doc[at] = "{}[],:\"0e.\\ "[rng.Intn(11)]
			}
			inputs = append(inputs, string(doc))
		}
	}

	type parseRes struct {
		OK        bool            `json:"ok"`
		Value     json.RawMessage `json:"value"`
		Stringify string          `json:"stringify"`
		Error     string          `json:"error"`
	}
	for start := 0; start < len(inputs); start += 200 {
		end := start + 200
		if end > len(inputs) {
			end = len(inputs)
		}
		skipValue := false
		for _, s := range inputs[start:end] {
			if strings.Count(s, "[")+strings.Count(s, "{") > 200 {
				skipValue = true
				break
			}
		}
		pr := runProbe(t, "jsjson_parse", map[string]any{"inputs": inputs[start:end], "skip_value": skipValue})
		if !pr.OK {
			t.Fatalf("jsjson_parse probe failed: %s", pr.Error)
		}
		var rows []parseRes
		if err := json.Unmarshal(pr.Results, &rows); err != nil {
			t.Fatalf("decode parse results: %v", err)
		}
		if len(rows) != end-start {
			t.Fatalf("parse result count %d != %d", len(rows), end-start)
		}
		for i, row := range rows {
			in := inputs[start+i]
			wantVal, wantErr := jsjson.Parse(in)
			if row.OK != (wantErr == nil) {
				t.Fatalf("Parse(%q) ok=%v (err=%v), Go err=%v (row err %q)", in, row.OK, row.Error, wantErr, row.Error)
			}
			if !row.OK {
				continue
			}
			if !skipValue {
				gotVal, err := decodeJSONWithNumbers(row.Value)
				if err != nil {
					t.Fatalf("decode Blood value for %q: %v (raw %s)", in, err, string(row.Value))
				}
				if diff := compareJSONFloats(wantVal, gotVal); diff != "" {
					t.Fatalf("Parse(%q) value mismatch: %s\nGo: %#v\nBlood json: %s", in, diff, wantVal, string(row.Value))
				}
			}
			wantBytes, err := json.Marshal(jsjson.StringifyValue(wantVal))
			if err != nil {
				t.Fatalf("Go json.Marshal StringifyValue(%q): %v", in, err)
			}
			if row.Stringify != string(wantBytes) {
				t.Fatalf("StringifyValue marshal for %q:\n got: %s\nwant: %s", in, row.Stringify, string(wantBytes))
			}
		}
	}

	// Direct json.Number tokens including NaN/Infinity strings and non-range failures.
	numTexts := []string{"NaN", "nan", "Infinity", "inf", "-Infinity", "abc", "", "0", "-0", "1e400", "-1e400", "1e-4000", "-1e-4000", "1.5", "100", "1e20", "1e21"}
	gotNum := runProbeStrings(t, "stringify_numbers", numTexts)
	_ = gotNum // stringify_numbers returns values via Values field; decode manually below.
	pr := runProbe(t, "stringify_numbers", map[string]any{"inputs": numTexts})
	if err := json.Unmarshal(pr.Values, &gotNum); err != nil {
		t.Fatal(err)
	}
	for i, nt := range numTexts {
		// Go json.Number semantics in StringifyValue: numberValue -> ParseFloat -> 0 on non-range error.
		f := numberValueGoLike(json.Number(nt))
		wantBytes, err := json.Marshal(jsjson.StringifyValue(f))
		if err != nil {
			t.Fatalf("marshal number %q: %v", nt, err)
		}
		if gotNum[i] != string(wantBytes) {
			t.Fatalf("StringifyValue(Number(%q)) = %s, want %s", nt, gotNum[i], string(wantBytes))
		}
	}
}

func numberValueGoLike(n json.Number) float64 {
	v, err := strconv.ParseFloat(string(n), 64)
	if err != nil {
		var numErr *strconv.NumError
		if errors.As(err, &numErr) && errors.Is(numErr.Err, strconv.ErrRange) {
			return v
		}
		return 0
	}
	return v
}

func compareJSONFloats(want, got any) string {
	switch w := want.(type) {
	case nil:
		if got != nil {
			return fmt.Sprintf("got %T(%v), want nil", got, got)
		}
		return ""
	case bool:
		g, ok := got.(bool)
		if !ok || g != w {
			return fmt.Sprintf("bool got %v want %v", got, w)
		}
		return ""
	case string:
		g, ok := got.(string)
		if !ok || g != w {
			return fmt.Sprintf("string got %q want %q", got, w)
		}
		return ""
	case float64:
		g, ok := got.(float64)
		if !ok {
			return fmt.Sprintf("number type got %T(%v), want float64 %v", got, got, w)
		}
		if math.Float64bits(g) != math.Float64bits(w) {
			return fmt.Sprintf("float64 bits got %x (%v) want %x (%v)", math.Float64bits(g), g, math.Float64bits(w), w)
		}
		return ""
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return fmt.Sprintf("slice got %T len %v want len %d", got, got, len(w))
		}
		for i := range w {
			if d := compareJSONFloats(w[i], g[i]); d != "" {
				return fmt.Sprintf("[%d]: %s", i, d)
			}
		}
		return ""
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok || len(g) != len(w) {
			return fmt.Sprintf("map got %T len %v want len %d", got, got, len(w))
		}
		for k, wv := range w {
			gv, exists := g[k]
			if !exists {
				return fmt.Sprintf("missing key %q", k)
			}
			if d := compareJSONFloats(wv, gv); d != "" {
				return fmt.Sprintf("key %q: %s", k, d)
			}
		}
		return ""
	default:
		return fmt.Sprintf("unhandled type %T", want)
	}
}

func randomJSONDoc(rng *rand.Rand, depth int) string {
	if depth > 5 {
		return strconv.Itoa(rng.Intn(1000000))
	}
	switch rng.Intn(8) {
	case 0:
		return "null"
	case 1:
		return "true"
	case 2:
		return "false"
	case 3:
		// Float number with random exponent.
		f := math.Float64frombits(rng.Uint64())
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "1.5"
		}
		return strconv.FormatFloat(f, 'g', -1, 64)
	case 4:
		n := rng.Intn(20)
		var b strings.Builder
		for j := 0; j < n; j++ {
			b.WriteByte(byte('0' + rng.Intn(10)))
		}
		if n == 0 {
			return "0"
		}
		return b.String()
	case 5:
		// Random string with escapes.
		var sb strings.Builder
		sb.WriteByte('"')
		for j := 0; j < rng.Intn(15); j++ {
			switch rng.Intn(10) {
			case 0:
				sb.WriteString(`\n`)
			case 1:
				sb.WriteString(`\"`)
			case 2:
				sb.WriteString(`\u00e9`)
			case 3:
				sb.WriteString(`\uD83D\uDE00`)
			default:
				r := rune('a' + rng.Intn(26))
				if rng.Intn(4) == 0 {
					r = rune(0x400 + rng.Intn(100))
				}
				sb.WriteRune(r)
			}
		}
		sb.WriteByte('"')
		return sb.String()
	case 6:
		n := rng.Intn(5)
		parts := make([]string, n)
		for i := range parts {
			parts[i] = randomJSONDoc(rng, depth+1)
		}
		return "[" + strings.Join(parts, ",") + "]"
	default:
		n := rng.Intn(5)
		keys := []string{`"a"`, `"b"`, `"<k>"`, `"10"`, `"2"`, `"é"`}
		parts := make([]string, 0, n)
		for i := 0; i < n; i++ {
			parts = append(parts, keys[rng.Intn(len(keys))]+":"+randomJSONDoc(rng, depth+1))
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
}

var _ = bytes.TrimSpace
