//go:build parityblood

package dispatchparity

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

var nastyStrings = []string{
	"", "a", "null", "undefined", "true", "false", "-0", "0", "1e5", "1E+5", "1e-6",
	"é", "e\u0301", "ñ", "世界", "😀", "🚀", "👨‍👩‍👧", "\r\n", "\n", "\r", "\t", "\uFEFF", "\u0085", "\u00a0", "\u2028", "\u2029",
	"\"", "\\", "\\\"", "\\\\", "<tag>&amp;", "<>&", "'quoted'", "a,b,c", "[object Object]",
	"cave__read", "cave__bash", "toString", "__proto__", "ai.opencode/sessionID", "sessionID",
	strings.Repeat("😀é", 12), "  spaces  ", "line1\nline2\nline3",
}

func randString(r *rand.Rand) string {
	if r.Intn(3) == 0 {
		// Build random rune mix including control and non-BMP characters.
		n := r.Intn(14)
		var sb strings.Builder
		for i := 0; i < n; i++ {
			switch r.Intn(6) {
			case 0:
				sb.WriteRune(rune(r.Intn(0x20)))
			case 1:
				sb.WriteRune(rune(0x4e00 + r.Intn(0x200)))
			case 2:
				sb.WriteRune(rune(0x1F600 + r.Intn(0x40)))
			case 3:
				sb.WriteByte(byte('a' + r.Intn(26)))
			case 4:
				sb.WriteString(nastyStrings[r.Intn(len(nastyStrings))])
			default:
				sb.WriteRune(rune(0x00e0 + r.Intn(0x40)))
			}
		}
		return sb.String()
	}
	return nastyStrings[r.Intn(len(nastyStrings))]
}

func randFloat(r *rand.Rand) float64 {
	switch r.Intn(8) {
	case 0:
		return math.Copysign(0, -1) // -0
	case 1:
		return math.Inf(1) // handled via json.Number/RawMessage where needed
	case 2:
		return 1e21 + float64(r.Intn(1000))
	case 3:
		return 1e-7 * (0.5 + r.Float64())
	case 4:
		return float64(r.Intn(1<<20)) / 3.0
	default:
		return r.NormFloat64() * math.Pow10(r.Intn(50)-25)
	}
}

// randJSONValue returns JSON-marshalable values; for non-finite floats returns
// json.RawMessage("1e400") so wire JSON carries overflow literal -> float64 Inf.
func randJSONValue(r *rand.Rand, depth int) any {
	switch r.Intn(9) {
	case 0:
		return nil
	case 1:
		return r.Intn(2) == 0
	case 2:
		return randString(r)
	case 3, 4:
		switch r.Intn(12) {
		case 0:
			return json.RawMessage("1e400")
		case 1:
			return json.RawMessage("-1e400")
		case 2:
			return json.RawMessage("-0")
		case 3:
			return json.RawMessage("1e21")
		case 4:
			return json.RawMessage("1e-7")
		default:
			return math.Round(r.NormFloat64()*1e8) / 1e8 * float64(1+r.Intn(1000))
		}
	case 5, 6:
		if depth >= 3 {
			return randString(r)
		}
		n := r.Intn(5)
		arr := make([]any, n)
		for i := 0; i < n; i++ {
			arr[i] = randJSONValue(r, depth+1)
		}
		return arr
	default:
		if depth >= 3 {
			return "obj-leaf"
		}
		m := map[string]any{}
		n := r.Intn(4)
		keys := []string{"a", "file_path", "path", "0", "é", "😀", "b"}
		for i := 0; i < n; i++ {
			m[keys[r.Intn(len(keys))]] = randJSONValue(r, depth+1)
		}
		return m
	}
}

func randRawJSONBytes(r *rand.Rand) []byte {
	mode := r.Intn(5)
	if mode == 0 {
		// Random raw byte soup with ASCII JSON punctuation and arbitrary high bytes.
		n := r.Intn(64)
		out := make([]byte, n)
		alphabet := []byte(`{}[]":,\0\.-01eEftnru0123456789"\\` + "\r\n\t ")
		for i := range out {
			if r.Intn(4) == 0 {
				out[i] = byte(r.Intn(256))
			} else {
				out[i] = alphabet[r.Intn(len(alphabet))]
			}
		}
		return out
	}
	if mode == 1 {
		// Random whitespace (ASCII and Unicode White_Space and non-space BOM) around JSON values.
		ws := []string{" ", "\t", "\r", "\n", "\v", "\f", "\u00a0", "\u0085", "\u2003", "\u2028", "\u3000", "\uFEFF"}
		base := []string{`{"a":1}`, `null`, `[]`, `123`, `true`, `{"x":-0.5,"y":[1,2,3]}`, `"str"`}[r.Intn(7)]
		return []byte(ws[r.Intn(len(ws))] + ws[r.Intn(len(ws))] + base + ws[r.Intn(len(ws))])
	}
	if mode == 2 {
		// Mutate a valid JSON object by random byte edits.
		base := []byte(`{"file_path":"a.txt","n":12.5,"list":[1,true,null,"é"],"nested":{"k":"v"}}`)
		b := append([]byte(nil), base...)
		edits := 1 + r.Intn(5)
		for i := 0; i < edits; i++ {
			switch r.Intn(3) {
			case 0:
				if len(b) > 0 {
					pos := r.Intn(len(b))
					b[pos] = byte(r.Intn(256))
				}
			case 1:
				pos := r.Intn(len(b) + 1)
				nb := append(b[:pos:pos], byte(r.Intn(256)))
				b = append(nb, b[pos:]...)
			case 2:
				if len(b) > 2 {
					pos := r.Intn(len(b))
					b = append(b[:pos], b[pos+1:]...)
				}
			}
		}
		return b
	}
	if mode == 3 {
		// Numbers inside strings vs outside, -0, exponent forms, long digits.
		tmpls := []string{
			`{"n":%s}`, `{"s":"%s"}`, `{"a":%s,"b":%s}`,
		}
		nums := []string{"-0", "-0.5", "0", "0.0", "1e5", "1E5", "1e-5", "1e+5", "1.50", "1.", ".5", "01", "1e", "-", "1e400"}
		pick := func() string { return nums[r.Intn(len(nums))] }
		t := tmpls[r.Intn(len(tmpls))]
		s := fmt.Sprintf(t, pick(), pick())
		if r.Intn(4) == 0 {
			s = strings.ReplaceAll(s, `"`, "")
		}
		return []byte(s)
	}
	// Long digit runs around 300 digit threshold inside and outside strings.
	nd := 295 + r.Intn(12)
	digits := strings.Repeat("7", nd)
	if r.Intn(2) == 0 {
		return []byte(`{"a":` + digits + `,"b":"-0e5"}`)
	}
	return []byte(`{"s":"` + digits + `","x":"-0.5"}`)
}

func randSchemaString(r *rand.Rand) string {
	switch r.Intn(8) {
	case 0:
		return string(randRawJSONBytes(r))
	case 1:
		props := map[string]any{}
		n := r.Intn(8)
		pool := []string{"a", "b", "c", "file_path", "0", "10", "2", "é", "😀", "\n", `"`, "\\", "__proto__"}
		for i := 0; i < n; i++ {
			props[pool[r.Intn(len(pool))]] = map[string]any{"type": "string"}
		}
		m := map[string]any{"type": "object", "properties": props}
		if r.Intn(4) == 0 {
			m["properties"] = nil
		} else if r.Intn(6) == 0 {
			m["properties"] = []any{1, 2}
		}
		b, _ := json.Marshal(m)
		return string(b)
	case 2:
		// Duplicate properties keys / duplicate inner keys to test declaration order & last-wins.
		return `{"properties":{"z":1,"a":2,"z":3},"type":"object"}`
	default:
		pool := []string{
			`{"properties":{"b":{"type":"number"},"a":{"type":"string"}}}`,
			`{"type":"object","properties":123}`,
			`{"type":"object","properties":true}`,
			`null`, `[]`, `"properties"`, `{"properties":`,
			`{"properties":{"😀":{},"é":{},"\u0000":{},"":{}}}`,
		}
		return pool[r.Intn(len(pool))]
	}
}

func runPureCases(t *testing.T, p *pair, label, fn string, inputs []map[string]any, seed int64) {
	t.Helper()
	for i, in := range inputs {
		gLine, err := p.goP.call(fn, in)
		if err != nil {
			t.Fatalf("[%s] seed=%d i=%d go transport: %v", label, seed, i, err)
		}
		bLine, err := p.bloodP.call(fn, in)
		if err != nil {
			t.Fatalf("[%s] seed=%d i=%d blood transport: %v", label, seed, i, err)
		}
		p.compared++
		if gLine != bLine {
			t.Fatalf("PURE PARITY FAIL [%s] seed=%d i=%d\ninput=%s\ngo  =%s\nblood=%s", label, seed, i, truncStr(mustJSON(in), 3000), truncStr(gLine, 3000), truncStr(bLine, 3000))
		}
		p.rawEqual++
		p.normEqual++
	}
	t.Logf("pure %s: %d cases exact raw-byte match (seed=%d)", label, len(inputs), seed)
}

func TestPureFunctionsSeededRandomParity(t *testing.T) {
	const N = 2500 // >= 2,000 seeded random inputs per pure function
	p := newPair(t, t.TempDir(), nil)
	baseSeed := int64(20261223)

	t.Run("raw_json_clean_for_daemon", func(t *testing.T) {
		seed := baseSeed + 1
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		for i := range inputs {
			inputs[i] = map[string]any{"raw_hex": hex.EncodeToString(randRawJSONBytes(r))}
		}
		runPureCases(t, p, "raw_json_clean_for_daemon", "raw_json_clean_for_daemon", inputs, seed)
	})

	t.Run("decode_call_arguments_detailed", func(t *testing.T) {
		seed := baseSeed + 2
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		for i := range inputs {
			inputs[i] = map[string]any{"raw_hex": hex.EncodeToString(randRawJSONBytes(r))}
		}
		runPureCases(t, p, "decode_call_arguments_detailed", "decode_call_arguments_detailed", inputs, seed)
	})

	t.Run("decode_call_arguments", func(t *testing.T) {
		seed := baseSeed + 3
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		for i := range inputs {
			inputs[i] = map[string]any{"raw_hex": hex.EncodeToString(randRawJSONBytes(r))}
		}
		runPureCases(t, p, "decode_call_arguments", "decode_call_arguments", inputs, seed)
	})

	t.Run("session_id_from_meta", func(t *testing.T) {
		seed := baseSeed + 4
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		for i := range inputs {
			var meta any
			if r.Intn(10) != 0 {
				m := map[string]any{}
				if r.Intn(3) != 0 {
					m["ai.opencode/sessionID"] = randJSONValue(r, 1)
				}
				if r.Intn(2) != 0 {
					m["sessionID"] = randJSONValue(r, 1)
				}
				if r.Intn(5) == 0 {
					m["other"] = randString(r)
				}
				meta = m
			}
			inputs[i] = map[string]any{"meta": meta}
		}
		runPureCases(t, p, "session_id_from_meta", "session_id_from_meta", inputs, seed)
	})

	t.Run("js_string", func(t *testing.T) {
		seed := baseSeed + 5
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		for i := range inputs {
			inputs[i] = map[string]any{"value": randJSONValue(r, 0)}
		}
		runPureCases(t, p, "js_string", "js_string", inputs, seed)
	})

	t.Run("js_number_string", func(t *testing.T) {
		seed := baseSeed + 6
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		// Raw uint64 JSON literals: parse_u64 reads exact integer bits with no float rounding.
		for i := range inputs {
			var bits uint64
			switch r.Intn(9) {
			case 0:
				bits = math.Float64bits(math.NaN())
			case 1:
				bits = math.Float64bits(math.Inf(1))
			case 2:
				bits = math.Float64bits(math.Inf(-1))
			case 3:
				bits = 0x8000000000000000 // -0
			case 4:
				bits = math.Float64bits(1e-6)
			case 5:
				bits = math.Float64bits(1e21)
			case 6:
				bits = math.Float64bits(r.NormFloat64() * math.Pow10(r.Intn(60)-30))
			default:
				bits = r.Uint64()
			}
			inputs[i] = map[string]any{"bits": json.RawMessage(strconv.FormatUint(bits, 10))}
		}
		runPureCases(t, p, "js_number_string", "js_number_string", inputs, seed)
	})

	t.Run("normalize_paths_and_clone_map", func(t *testing.T) {
		seed := baseSeed + 7
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		names := append([]string{}, allSeventeenNames...)
		names = append(names, "unknown-tool", "")
		cwds := []string{"/", "/a/b", "/tmp/x/", "", "rel", "..", "/tmp/café-😀/dir"}
		for i := range inputs {
			var args any
			if r.Intn(10) != 0 {
				m := map[string]any{}
				for k := 0; k < r.Intn(8); k++ {
					switch r.Intn(6) {
					case 0:
						m["file_path"] = randJSONValue(r, 2)
					case 1:
						m["path"] = randString(r)
					case 2:
						m["file_paths"] = randJSONValue(r, 1)
					case 3:
						m["edits"] = []any{
							map[string]any{"file_path": randJSONValue(r, 2), "old_string": "x"},
							map[string]any{"old_string": "no path"},
							"str-item", nil, 42,
						}
					default:
						m["k"+strconv.Itoa(k)] = randJSONValue(r, 2)
					}
				}
				args = m
			}
			inputs[i] = map[string]any{
				"name": names[r.Intn(len(names))],
				"args": args,
				"cwd":  cwds[r.Intn(len(cwds))],
			}
		}
		runPureCases(t, p, "normalize_paths", "normalize_paths", inputs, seed)

		cloneInputs := make([]map[string]any, N)
		for i := range cloneInputs {
			cloneInputs[i] = map[string]any{"args": inputs[i]["args"]}
		}
		runPureCases(t, p, "clone_map", "clone_map", cloneInputs, seed+100)
	})

	t.Run("absolutize", func(t *testing.T) {
		seed := baseSeed + 8
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		cwds := []string{"/", "/a/b", "/tmp/x/", "", "rel", "..", "/tmp/café-😀/dir"}
		paths := []string{"", ".", "..", "../x", "./a//b", "/abs/path", "/abs/../x", "a/b.txt", "a//b///c/", "café/😀.txt", "C:\\win\\style"}
		for i := range inputs {
			var v any
			if r.Intn(5) != 0 {
				v = paths[r.Intn(len(paths))]
			} else {
				v = randJSONValue(r, 1)
			}
			inputs[i] = map[string]any{"value": v, "cwd": cwds[r.Intn(len(cwds))]}
		}
		runPureCases(t, p, "absolutize", "absolutize", inputs, seed)
	})

	t.Run("schema_property_names", func(t *testing.T) {
		seed := baseSeed + 9
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		for i := range inputs {
			inputs[i] = map[string]any{"schema": randSchemaString(r)}
		}
		runPureCases(t, p, "schema_property_names", "schema_property_names", inputs, seed)
	})

	t.Run("uses_modern_protocol", func(t *testing.T) {
		seed := baseSeed + 10
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		kinds := []string{"call_params", "list_tools_params", "ping_params", "nil_req", "nil_params", "typed_nil_params"}
		versions := []string{"2026-07-28", "2026-07-27", "2026-07-29", "2026-07-28 ", " 2026-07-28", "2025-11-25", "2027-01-01", "9999-99-99", "", "2026-07-28\n", "2026-07-28.0", "2026-07-28T00:00:00Z", "2026-07-28é"}
		for i := range inputs {
			var meta any
			if r.Intn(8) != 0 {
				m := map[string]any{}
				if r.Intn(6) != 0 {
					if r.Intn(5) == 0 {
						m["io.modelcontextprotocol/protocolVersion"] = randJSONValue(r, 1)
					} else {
						m["io.modelcontextprotocol/protocolVersion"] = versions[r.Intn(len(versions))]
					}
				}
				meta = m
			}
			inputs[i] = map[string]any{"req_kind": kinds[r.Intn(len(kinds))], "meta": meta}
		}
		runPureCases(t, p, "uses_modern_protocol", "uses_modern_protocol", inputs, seed)
	})

	t.Run("progress_token_from_call_params", func(t *testing.T) {
		seed := baseSeed + 11
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		for i := range inputs {
			var params any
			if r.Intn(8) != 0 {
				m := map[string]any{}
				if r.Intn(8) != 0 {
					meta := map[string]any{}
					if r.Intn(5) != 0 {
						meta["progressToken"] = randJSONValue(r, 1)
					}
					if r.Intn(4) == 0 {
						meta["other"] = 1
					}
					m["_meta"] = meta
				} else {
					m["_meta"] = nil
				}
				params = m
			}
			inputs[i] = map[string]any{"params": params}
		}
		runPureCases(t, p, "progress_token_from_call_params", "progress_token_from_call_params", inputs, seed)
	})

	t.Run("zod_arguments_error", func(t *testing.T) {
		seed := baseSeed + 12
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		for i := range inputs {
			inputs[i] = map[string]any{"received": randString(r)}
		}
		// Explicit the five literal kinds too.
		for _, lit := range []string{"null", "array", "string", "boolean", "number"} {
			inputs = append(inputs, map[string]any{"received": lit})
		}
		runPureCases(t, p, "zod_arguments_error", "zod_arguments_error", inputs, seed)
	})

	t.Run("tool_call_result", func(t *testing.T) {
		seed := baseSeed + 13
		r := rand.New(rand.NewSource(seed))
		inputs := make([]map[string]any, N)
		for i := range inputs {
			blocks := make([]any, 0)
			for b := 0; b < r.Intn(4); b++ {
				switch r.Intn(3) {
				case 0:
					blocks = append(blocks, map[string]any{"type": "text", "text": randString(r)})
				case 1:
					blocks = append(blocks, map[string]any{"type": "image", "data": "aGVsbG8=", "mimeType": "image/png"})
				default:
					blocks = append(blocks, map[string]any{"type": "resource", "resource": map[string]any{
						"uri": "file:///x", "mimeType": "application/pdf", "blob": "cGRm",
					}})
				}
			}
			res := map[string]any{"content": blocks}
			if r.Intn(2) == 0 {
				res["isError"] = true
			}
			if r.Intn(3) == 0 {
				res["_meta"] = map[string]any{}
			} else if r.Intn(3) == 0 {
				res["_meta"] = map[string]any{"k": randString(r), "n": 1.5}
			}
			if r.Intn(50) == 0 {
				res["_meta"] = map[string]any{"bad": json.RawMessage("1e400")}
			}
			rt := ""
			if r.Intn(2) == 0 {
				rt = "complete"
			}
			inputs[i] = map[string]any{"result": res, "result_type": rt}
		}
		runPureCases(t, p, "tool_call_result", "tool_call_result", inputs, seed)
	})

	t.Run("is_tool_name_and_load_tool_random", func(t *testing.T) {
		seed := baseSeed + 14
		r := rand.New(rand.NewSource(seed))
		names := make([]map[string]any, 2500)
		for i := range names {
			s := randString(r)
			if r.Intn(2) == 0 {
				s = "cave__" + s
			}
			names[i] = map[string]any{"name": s}
		}
		runPureCases(t, p, "is_tool_name", "is_tool_name", names, seed)
		runPureCases(t, p, "load_tool", "load_tool", names, seed)
	})
}
