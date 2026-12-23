//go:build parityblood

package jsvalparity

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"time"
)

const readDispatch = `switch fn {
	case "string_to_number":
		return jsvalRefBits(jsStringToNumber(text))
	case "js_number":
		return jsvalRefBits(jsNumber(v))
	case "js_number_undefined":
		return jsvalRefBits(jsNumber(v))
	case "js_string_undefined":
		return jsvalRefStr(jsString(v))
	case "js_number_to_string":
		return jsvalRefStr(jsNumberString(math.Float64frombits(bits)))
	case "js_is_falsy":
		return jsvalRefBool(isFalsy(v))
	case "is_decimal_literal":
		return jsvalRefBool(isDecimalLiteral(text))
	case "parse_radix_float":
		return jsvalRefBits(parseRadixFloat(text, int(radix)))
	case "parse_radix_u64":
		n, err := strconv.ParseUint(text, int(radix), 64)
		return jsvalRefOptU64(n, err == nil)
	}`

const grepDispatch = `switch fn {
	case "string_to_number":
		return jsvalRefBits(stringToNumber(text))
	case "string_to_number_u64":
		return jsvalRefBits(stringToNumber(text))
	case "js_number":
		return jsvalRefBits(jsNumber(v))
	case "js_number_u64":
		return jsvalRefBits(jsNumber(v))
	case "js_string":
		return jsvalRefStr(jsString(v))
	case "js_truthy":
		return jsvalRefBool(jsTruthy(v))
	case "js_number_to_string":
		return jsvalRefStr(jsNumberString(math.Float64frombits(bits)))
	}`

const bashDispatch = `switch fn {
	case "string_to_number":
		return jsvalRefBits(stringToNumber(text))
	case "string_to_number_u64":
		return jsvalRefBits(stringToNumber(text))
	case "js_number":
		return jsvalRefBits(jsNumber(v))
	case "js_number_u64":
		return jsvalRefBits(jsNumber(v))
	case "js_string":
		return jsvalRefStr(jsString(v))
	case "js_truthy":
		return jsvalRefBool(jsTruthy(v))
	case "js_number_to_string":
		return jsvalRefStr(jsNumberString(math.Float64frombits(bits)))
	}`

const bashstatusDispatch = `switch fn {
	case "string_to_number":
		return jsvalRefBits(stringToNumber(text))
	case "string_to_number_u64":
		return jsvalRefBits(stringToNumber(text))
	case "js_number_u64":
		return jsvalRefBits(jsNumber(v))
	case "js_string":
		return jsvalRefStr(jsString(v))
	case "js_number_to_string":
		return jsvalRefStr(jsNumberString(math.Float64frombits(bits)))
	}`

const webfetchDispatch = `switch fn {
	case "string_to_number_u64":
		return jsvalRefBits(numberFromString(text))
	case "js_number_u64":
		return jsvalRefBits(jsNumber(v))
	case "js_string_undefined":
		return jsvalRefStr(jsString(v))
	case "js_truthy":
		return jsvalRefBool(jsTruthy(v))
	case "js_number_to_string":
		return jsvalRefStr(jsNumberToString(math.Float64frombits(bits)))
	}`

const editDispatch = `switch fn {
	case "js_string":
		return jsvalRefStr(jsStringValue(v))
	case "js_number_to_string":
		return jsvalRefStr(jsNumberString(math.Float64frombits(bits)))
	}`

const compressionDispatch = `switch fn {
	case "js_number_to_string_json":
		return jsvalRefStr(jsNumberString(math.Float64frombits(bits)))
	case "js_number_to_string":
		return jsvalRefStr(jsNumberToString(math.Float64frombits(bits)))
	case "js_number_truthy":
		return jsvalRefBool(jsNumberTruthy(math.Float64frombits(bits)))
	}`

const runtimeDispatch = `switch fn {
	case "js_number_to_string":
		return jsvalRefStr(jsNumberString(math.Float64frombits(bits)))
	case "decode_utf8_replace":
		return jsvalRefStr(DecodeUTF8Replace(raw))
	case "decode_utf8_go":
		return jsvalRefStr(string([]rune(string(raw))))
	}`

const serverDispatch = `switch fn {
	case "js_string":
		return jsvalRefStr(jsString(v))
	case "js_number_to_string":
		return jsvalRefStr(jsNumberString(math.Float64frombits(bits)))
	}`

var edgeNumberStrings = []string{
	"", " ", "\t\n\r", "\uFEFF", "\uFEFF1\uFEFF", "\u00A02\u2028", "\u00853", "3\u0085",
	"0", "-0", "+0", "0.0", "-0.0", "+0.0", "00", "0001", "1", "-1", "+1", "1.", ".5", "+.5", "-.5", "1.5",
	"1e3", "1E3", "1e+3", "1e-3", "1e999", "-1e999", "+1e999", "1E999", "1e-999", "-1e-999", "1e308", "1e309", "-1e309", "1e-323", "1e-324", "5e-324", "4.9e-324", "2e-324", "-5e-324",
	"1.7976931348623157e308", "1.7976931348623159e308",
	strings.Repeat("9", 309), strings.Repeat("9", 400), "1" + strings.Repeat("0", 400), "-1" + strings.Repeat("0", 400),
	"1_000", "1,000", "1 2", "0x10", "0X10", "0x", "0X", "0x0", "0xffffffffffffffff", "0x10000000000000000", "0xffffffffffffffffffffffff", "0x+10", "0x-10", "0x1g", "0x 10",
	"0o10", "0O17", "0o", "0o777777777777777777777", "0o1777777777777777777777", "0o2000000000000000000000", "0o+10", "0o8",
	"0b10", "0B101", "0b", "0b1111111111111111111111111111111111111111111111111111111111111111", "0b10000000000000000000000000000000000000000000000000000000000000000", "0b+10", "0b2",
	"Infinity", "+Infinity", "-Infinity", "Inf", "inf", "NaN", "nan", "0xInfinity",
	"1e", "1e+", "e3", "+", "-", ".", "+.", "-.", "true", "false", "null", "abc", "12abc", "0x10000000000000000px",
}

var edgeFloatBits = []uint64{
	0x0000000000000000, 0x8000000000000000, 0x0000000000000001, 0x8000000000000001,
	0x000fffffffffffff, 0x0010000000000000, 0x7fefffffffffffff, 0xffefffffffffffff,
	0x7ff0000000000000, 0xfff0000000000000, 0x7ff8000000000000, 0x7ff8000000000001, 0xfff8000000000000,
	0x3ff0000000000000, 0xbff0000000000000, 0x4341c37937e08000, 0x0000000000000002,
}

var edgeJSONValues = []string{
	"null", "true", "false",
	"0", "-0", "1", "-1", "1.5", "1e20", "1e21", "1e-6", "1e-7", "1e999", "-1e999", "1e-999", "-1e-999",
	"9007199254740993", "18446744073709551616", "5e-324", "2e-324",
	`""`, `"0"`, `"0x10"`, `"1e999"`, `"a,b"`, `" "`, `"\uFEFF"`, `"\u0085"`, `"[object Object]"`, `"😀"`,
	`[]`, `[null]`, `[1]`, `["7"]`, `[1,2]`, `["a",1,null,[2,null]]`,
	`{}`, `{"a":1}`, `{"x":[1e999,-0,"z"]}`,
}

func randomDigits(rng *rand.Rand, n int, alphabet string) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteByte(alphabet[rng.Intn(len(alphabet))])
	}
	return b.String()
}

func decorateSpace(rng *rand.Rand, s string) string {
	spaces := []string{"", " ", "\t", "\uFEFF", "\u00A0", "\u2028", "\u0085"}
	return spaces[rng.Intn(len(spaces))] + s + spaces[rng.Intn(len(spaces))]
}

func randomNumericString(rng *rand.Rand) string {
	switch rng.Intn(12) {
	case 0, 1, 2:
		sign := ""
		switch rng.Intn(3) {
		case 0:
			sign = "-"
		case 1:
			sign = "+"
		}
		intDigits := randomDigits(rng, rng.Intn(25), "0123456789")
		frac := ""
		if rng.Intn(2) == 0 {
			frac = "." + randomDigits(rng, rng.Intn(20), "0123456789")
		}
		if intDigits == "" && frac == "" {
			intDigits = "0"
		}
		exp := ""
		if rng.Intn(2) == 0 {
			esign := []string{"", "+", "-"}[rng.Intn(3)]
			exp = "e" + esign + randomDigits(rng, 1+rng.Intn(4), "0123456789")
		}
		return decorateSpace(rng, sign+intDigits+frac+exp)
	case 3, 4:
		prefix := []string{"0x", "0X", "0b", "0B", "0o", "0O"}[rng.Intn(6)]
		digits := randomDigits(rng, rng.Intn(32), "0123456789abcdefABCDEF")
		if rng.Intn(5) == 0 {
			digits = "+" + digits
		}
		if rng.Intn(7) == 0 {
			digits += "g"
		}
		return decorateSpace(rng, prefix+digits)
	case 5:
		return []string{"Infinity", "+Infinity", "-Infinity", "inf", "NaN", "nan"}[rng.Intn(6)]
	case 6:
		return []string{"1_000", "1,000", "12abc", "1e", "1e+", "0x", "0b", "0o", "+", "-", ".", "+.", "0x+10", "1 2"}[rng.Intn(13)]
	default:
		return decorateSpace(rng, randomDigits(rng, rng.Intn(20), "0123456789+-.eExXbBoO_ ,\t"))
	}
}

func randomJSONString(rng *rand.Rand) string {
	pool := []string{"", "a", "0", "1e999", "a,b", "[object Object]", " ", "\uFEFF", "\u0085", "é", "😀", "null", "true"}
	if rng.Intn(2) == 0 {
		return pool[rng.Intn(len(pool))]
	}
	return randomDigits(rng, rng.Intn(12), "abcXYZ019 .-_é")
}

func randomJSONNumberText(rng *rand.Rand) string {
	pool := []string{"0", "-0", "1", "-1", "1.5", "0.1", "1e20", "1e21", "1e-6", "1e-7", "1e999", "-1e999", "1e-999", "-1e-999", "9007199254740993", "18446744073709551616", "123456789.123", "3.141592653589793", "5e-324", "2e-324"}
	if rng.Intn(2) == 0 {
		return pool[rng.Intn(len(pool))]
	}
	return strconv.FormatFloat(rng.Float64()*1000-500, 'g', -1, 64)
}

func randomJSONText(rng *rand.Rand, depth int) string {
	switch rng.Intn(10) {
	case 0:
		return "null"
	case 1:
		return "true"
	case 2:
		return "false"
	case 3, 4:
		return randomJSONNumberText(rng)
	case 5, 6, 7:
		b, _ := json.Marshal(randomJSONString(rng))
		return string(b)
	case 8:
		if depth < 2 {
			n := rng.Intn(4)
			parts := make([]string, n)
			for i := range parts {
				parts[i] = randomJSONText(rng, depth+1)
			}
			return "[" + strings.Join(parts, ",") + "]"
		}
		return `"leaf"`
	default:
		if depth < 2 {
			n := rng.Intn(4)
			parts := make([]string, n)
			for i := range parts {
				key, _ := json.Marshal([]string{"a", "b", "k", "x", "é"}[rng.Intn(5)])
				parts[i] = string(key) + ":" + randomJSONText(rng, depth+1)
			}
			return "{" + strings.Join(parts, ",") + "}"
		}
		return `"leaf"`
	}
}

func numericStringRequests(ops []string, texts []string) [][]byte {
	lines := make([][]byte, 0, len(ops)*len(texts))
	for _, text := range texts {
		for _, op := range ops {
			var args map[string]any
			if op == "string_to_number" || op == "string_to_number_u64" {
				args = map[string]any{"text": text}
			} else {
				args = map[string]any{"value": text}
			}
			req := map[string]any{"fn": op, "args": args}
			raw, _ := json.Marshal(req)
			lines = append(lines, raw)
		}
	}
	return lines
}

func valueRequests(ops []string, values []string) [][]byte {
	lines := make([][]byte, 0, len(ops)*len(values))
	for _, value := range values {
		for _, op := range ops {
			req := map[string]any{"fn": op, "args": map[string]any{"value": json.RawMessage(value)}}
			raw, _ := json.Marshal(req)
			lines = append(lines, raw)
		}
	}
	return lines
}

func bitsRequests(ops []string, bits []uint64) [][]byte {
	lines := make([][]byte, 0, len(ops)*len(bits))
	for _, b := range bits {
		for _, op := range ops {
			req := map[string]any{"fn": op, "args": map[string]any{"bits": strconv.FormatUint(b, 10)}}
			raw, _ := json.Marshal(req)
			lines = append(lines, raw)
		}
	}
	return lines
}

func hexRequests(ops []string, hexes []string) [][]byte {
	lines := make([][]byte, 0, len(ops)*len(hexes))
	for _, hx := range hexes {
		for _, op := range ops {
			req := map[string]any{"fn": op, "args": map[string]any{"hex": hx}}
			raw, _ := json.Marshal(req)
			lines = append(lines, raw)
		}
	}
	return lines
}

func TestNumericStringParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5eed15))
	texts := append([]string{}, edgeNumberStrings...)
	for i := 0; i < 20000; i++ {
		texts = append(texts, randomNumericString(rng))
	}

	comparePkg(t, "read-numeric", "tools/read", "read", readDispatch,
		numericStringRequests([]string{"string_to_number", "js_number", "js_number_undefined", "is_decimal_literal"}, texts))
	comparePkg(t, "grep-numeric", "tools/grep", "grep", grepDispatch,
		numericStringRequests([]string{"string_to_number_u64", "js_number_u64"}, texts))
	comparePkg(t, "bashstatus-numeric", "tools/bashstatus", "bashstatus", bashstatusDispatch,
		numericStringRequests([]string{"string_to_number_u64", "js_number_u64"}, texts))
	comparePkg(t, "web-numeric", "tools/webfetch", "webfetch", webfetchDispatch,
		numericStringRequests([]string{"string_to_number_u64", "js_number_u64"}, texts))
	comparePkg(t, "bash-numeric", "tools/bash", "bash", bashDispatch,
		numericStringRequests([]string{"string_to_number_u64"}, texts))
	t.Logf("numeric string cases: %d inputs per function family", len(texts))
}

func TestRadixParserParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5eed16))
	lines := [][]byte{}
	radixes := []uint64{2, 8, 16}
	edge := []string{"", "+1", "-1", "0", "1", "ff", "FF", "7777777777777777777777", "1777777777777777777777", "2000000000000000000000", "100000000000000000000000", "g", "2", "8", "_", "+"}
	for _, radix := range radixes {
		for _, text := range edge {
			for _, op := range []string{"parse_radix_float", "parse_radix_u64"} {
				req := map[string]any{"fn": op, "args": map[string]any{"text": text, "radix": strconv.FormatUint(radix, 10)}}
				raw, _ := json.Marshal(req)
				lines = append(lines, raw)
			}
		}
	}
	for i := 0; i < 20000; i++ {
		radix := radixes[rng.Intn(len(radixes))]
		alphabet := "0123456789abcdefABCDEF+-xg_"
		text := randomDigits(rng, rng.Intn(24), alphabet)
		for _, op := range []string{"parse_radix_float", "parse_radix_u64"} {
			req := map[string]any{"fn": op, "args": map[string]any{"text": text, "radix": strconv.FormatUint(radix, 10)}}
			raw, _ := json.Marshal(req)
			lines = append(lines, raw)
		}
	}
	comparePkg(t, "read-radix", "tools/read", "read", readDispatch, lines)
	t.Logf("radix parser cases: %d", len(lines))
}

func TestJSONValueParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5eed17))
	values := append([]string{}, edgeJSONValues...)
	for i := 0; i < 20000; i++ {
		values = append(values, randomJSONText(rng, 0))
	}

	comparePkg(t, "read-values", "tools/read", "read", readDispatch,
		valueRequests([]string{"js_string_undefined", "js_number_undefined", "js_is_falsy"}, values))
	nonNullValues := make([]string, 0, len(values))
	for _, value := range values {
		if value != "null" {
			nonNullValues = append(nonNullValues, value)
		}
	}
	comparePkg(t, "read-value-canonical-number", "tools/read", "read", readDispatch,
		valueRequests([]string{"js_number"}, nonNullValues))
	comparePkg(t, "grep-values", "tools/grep", "grep", grepDispatch,
		valueRequests([]string{"js_string", "js_number_u64", "js_truthy"}, values))
	comparePkg(t, "web-values", "tools/webfetch", "webfetch", webfetchDispatch,
		valueRequests([]string{"js_string_undefined", "js_number_u64", "js_truthy"}, values))
	comparePkg(t, "edit-values", "tools/edit", "edit", editDispatch,
		valueRequests([]string{"js_string"}, values))
	t.Logf("JSON value cases: %d values per function family", len(values))
}

func TestNumberToStringParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5eed18))
	bits := append([]uint64{}, edgeFloatBits...)
	for i := 0; i < 20000; i++ {
		switch i % 5 {
		case 0:
			bits = append(bits, rng.Uint64())
		case 1:
			v := math.Pow(10, float64(rng.Intn(60)-30)) * (1 + rng.Float64())
			bits = append(bits, math.Float64bits(v))
		case 2:
			v := float64(rng.Int63n(1<<53)) / float64(1<<53)
			bits = append(bits, math.Float64bits(v))
		case 3:
			boundaries := []float64{0, math.Copysign(0, -1), 1e-7, 1e-6, 1e20, 1e21, math.MaxFloat64, math.SmallestNonzeroFloat64, 1.0 / 3.0, 9007199254740992}
			v := boundaries[rng.Intn(len(boundaries))] * float64(1-rng.Intn(3))
			bits = append(bits, math.Float64bits(v))
		case 4:
			v := float64(int64(rng.Uint64()))
			bits = append(bits, math.Float64bits(v))
		}
	}
	comparePkg(t, "read-number-string", "tools/read", "read", readDispatch,
		bitsRequests([]string{"js_number_to_string"}, bits))
	comparePkg(t, "runtime-number-string", "runtime", "runtime", runtimeDispatch,
		bitsRequests([]string{"js_number_to_string"}, bits))
	comparePkg(t, "compression-number-string", "compression", "compression", compressionDispatch,
		bitsRequests([]string{"js_number_to_string", "js_number_to_string_json", "js_number_truthy"}, bits))
	comparePkg(t, "server-number-string", "server", "server", serverDispatch,
		bitsRequests([]string{"js_number_to_string"}, bits))
	t.Logf("number_to_string cases: %d float bit patterns", len(bits))
}

func TestUTF8DecoderParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5eed19))
	raws := [][]byte{
		{},
		[]byte("hello"),
		[]byte("café € 😀"),
		{0xe2, 0x82},
		{0xf0, 0x9f, 0x98},
		{0x80, 0x80},
		{0xff, 'a'},
		{0xc0, 0x80},
		{0xed, 0xa0, 0x80},
		{0xf4, 0x90, 0x80, 0x80},
		{0xe2, 0x28, 0xa1},
		{'a', 0x80, 'b'},
		{0xef, 0xbb, 0xbf, 0x41},
		{0xf0, 0x9f, 0x98, 0x80},
	}
	for i := 0; i < 20000; i++ {
		n := rng.Intn(20)
		b := make([]byte, n)
		switch i % 4 {
		case 0:
			for j := range b {
				b[j] = byte(rng.Intn(256))
			}
		case 1:
			pieces := [][]byte{{0x00}, {0x7f}, {0x80}, {0xff}, {0xc0, 0x80}, {0xe2, 0x82}, {0xf0, 0x9f}, {0xf0, 0x9f, 0x98}, {0xed, 0xa0, 0x80}, []byte("é"), []byte("😀")}
			for j := 0; j < n; j++ {
				piece := pieces[rng.Intn(len(pieces))]
				b = append(b[:j], append(piece, b[j:]...)...)
				j += len(piece) - 1
			}
		case 2:
			for j := range b {
				b[j] = byte(rng.Intn(128))
			}
		default:
			for j := range b {
				if rng.Intn(2) == 0 {
					b[j] = byte(0x80 + rng.Intn(128))
				} else {
					b[j] = byte(rng.Intn(256))
				}
			}
		}
		raws = append(raws, b)
	}
	hexes := make([]string, len(raws))
	for i, b := range raws {
		hexes[i] = hex.EncodeToString(b)
	}
	comparePkg(t, "runtime-utf8", "runtime", "runtime", runtimeDispatch,
		hexRequests([]string{"decode_utf8_go", "decode_utf8_replace"}, hexes))
	t.Logf("utf8 decoder cases: %d byte slices", len(hexes))
}

func TestServerEncodingParity(t *testing.T) {
	values := append([]string{}, edgeJSONValues...)
	comparePkg(t, "server-values", "server", "server", serverDispatch,
		valueRequests([]string{"js_string"}, values))
}

// TestLargeInputsLinear exercises 5 MB inputs through the shared string parser
// and the shared Go-style UTF-8 decoder. Both Go references are linear here,
// so a quadratic Blood implementation would blow up the test time.
func TestLargeInputsLinear(t *testing.T) {
	const size = 5 * 1024 * 1024
	decimal := strings.Repeat("1234567890", size/10)
	raw := []byte(strings.Repeat("a", size))
	for i := 0; i+3 < len(raw); i += 1024 {
		raw[i] = 0xf0
		raw[i+1] = 0x9f
		raw[i+2] = 0x98
	}
	hexText := hex.EncodeToString(raw)
	start := time.Now()
	comparePkg(t, "large-number", "tools/read", "read", readDispatch,
		[][]byte{
			encodeRequest(t, "string_to_number", map[string]any{"text": decimal}),
		})
	comparePkg(t, "large-string", "tools/grep", "grep", grepDispatch,
		[][]byte{
			encodeRequest(t, "js_string", map[string]any{"value": decimal}),
		})
	comparePkg(t, "large-utf8", "runtime", "runtime", runtimeDispatch,
		[][]byte{
			encodeRequest(t, "decode_utf8_go", map[string]any{"hex": hexText}),
		})
	t.Logf("5 MB large-input parity completed in %s", time.Since(start))
}
