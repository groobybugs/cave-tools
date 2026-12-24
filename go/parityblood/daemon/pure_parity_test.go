//go:build parityblood

package daemonparity

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func runBothBatch(t *testing.T, env map[string]string, reqs []map[string]any, check func(idx int, g, b probeResp)) {
	t.Helper()
	gp := newGoOps(t, env)
	bp := newBloodProbe(t, env)
	defer gp.close()
	defer bp.close()

	// Chunk by count and approximate serialized byte size so neither pipe buffer can fill
	// while both sides write.
	const maxItems = 24
	const maxBytes = 16 * 1024
	i := 0
	for i < len(reqs) {
		j := i
		accBytes := 0
		for j < len(reqs) && (j-i) < maxItems {
			sz := len(mustMarshal(t, reqs[j])) + 64
			if j > i && accBytes+sz > maxBytes {
				break
			}
			accBytes += sz
			j++
		}
		sub := reqs[i:j]
		gr := gp.callBatch(sub)
		br := bp.callBatch(sub)
		for k := range sub {
			check(i+k, gr[k], br[k])
		}
		i = j
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func cmpExact(t *testing.T, what string, g, b probeResp) {
	t.Helper()
	if g.OK != b.OK {
		t.Fatalf("%s: ok mismatch go=%v (%s) blood=%v (%s); goRes=%s bloodRes=%s", what, g.OK, g.Error, b.OK, b.Error, string(g.Result), string(b.Result))
	}
	if !g.OK {
		if g.Error != b.Error {
			t.Fatalf("%s: error text mismatch go=%q blood=%q", what, g.Error, b.Error)
		}
		return
	}
	gc := canonicalJSON(g.Result)
	bc := canonicalJSON(b.Result)
	if gc != bc {
		t.Fatalf("%s: result mismatch\n  go:    %s\n  blood: %s", what, truncateStr(gc, 1000), truncateStr(bc, 1000))
	}
}

func TestPureDaemonEnabledParity(t *testing.T) {
	env := newIsolatedEnv(t, "enabled").Env
	vals := []string{"", "0", "false", "OFF", " off ", "\t", "1", "true", "on", "yes", " 2 ", "FALSE", "False", "\u00a01\u00a0", "\ufeffoff\u2003", "off\x85", "00", "none"}
	r := rand.New(rand.NewSource(1001))
	alphabet := []rune{'0', '1', '2', 'f', 'F', 'o', 'O', 'n', 'N', 't', 'T', 'r', 'u', 'e', ' ', '\t', '\n', '\u00a0', '\u2003', 'x', '-'}
	for i := 0; i < 3000; i++ {
		n := r.Intn(10)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			sb.WriteRune(alphabet[r.Intn(len(alphabet))])
		}
		vals = append(vals, sb.String())
	}
	reqs := make([]map[string]any, 0, len(vals)+4)
	for _, v := range vals {
		reqs = append(reqs, map[string]any{"fn": "daemon_enabled", "args": map[string]any{"env": map[string]string{"CAVE_TOOLS_DAEMON": v}}})
	}
	reqs = append(reqs, map[string]any{"fn": "daemon_enabled", "args": map[string]any{"env": map[string]any{}}})
	runBothBatch(t, env, reqs, func(i int, g, b probeResp) {
		cmpExact(t, fmt.Sprintf("daemon_enabled case %d", i), g, b)
	})

	// Process-env path (Go no-arg variadic): each env in its own subprocess pair.
	for _, pv := range []string{"1", "0", "off", "", " true ", "\u00a0ON\u00a0", "OFF", "\x00unset"} {
		e := newIsolatedEnv(t, "enabled-proc")
		env2 := e.With(map[string]string{"CAVE_TOOLS_DAEMON": pv})
		gp := newGoOps(t, env2)
		bp := newBloodProbe(t, env2)
		g := gp.call("daemon_enabled", map[string]any{"no_arg": true})
		b := bp.call("daemon_enabled", map[string]any{"no_arg": true})
		gp.close()
		bp.close()
		cmpExact(t, "daemon_enabled no-arg "+pv, g, b)
	}
}

func TestPurePathCleanJoinDirParity(t *testing.T) {
	env := newIsolatedEnv(t, "path").Env
	r := rand.New(rand.NewSource(2002))
	pieces := []string{"/", "//", "a", "b", ".", "..", "...", " ", "\u00e9", "\U0001F600", "c.d"}
	var paths []string
	for _, s := range []string{"", "/", "//", ".", "..", "a/", "/a/b/", "a/../../b", "a//b", "./x", "///a///b///", "a/..", "..", "../.."} {
		paths = append(paths, s)
	}
	for i := 0; i < 5000; i++ {
		n := r.Intn(8)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			sb.WriteString(pieces[r.Intn(len(pieces))])
		}
		paths = append(paths, sb.String())
	}
	var reqs []map[string]any
	for _, p := range paths {
		reqs = append(reqs, map[string]any{"fn": "posix_clean", "args": map[string]any{"p": p}})
		reqs = append(reqs, map[string]any{"fn": "posix_dir", "args": map[string]any{"p": p}})
	}
	for i := 0; i < 3000; i++ {
		k := 1 + r.Intn(5)
		parts := make([]string, k)
		for j := 0; j < k; j++ {
			parts[j] = paths[r.Intn(len(paths))]
		}
		reqs = append(reqs, map[string]any{"fn": "posix_join", "args": map[string]any{"parts": parts}})
	}
	runBothBatch(t, env, reqs, func(i int, g, b probeResp) {
		cmpExact(t, fmt.Sprintf("path req %d %v", i, reqs[i]["args"]), g, b)
	})
}

func TestPureUTF16LenParity(t *testing.T) {
	env := newIsolatedEnv(t, "utf16").Env
	r := rand.New(rand.NewSource(3003))
	var reqs []map[string]any
	for i := 0; i < 3000; i++ {
		n := r.Intn(40)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			var cp rune
			switch r.Intn(4) {
			case 0:
				cp = rune(r.Intn(0xD800))
			case 1:
				cp = rune(0xD800 + r.Intn(0x800))
			case 2:
				cp = rune(0x10000 + r.Intn(0x10000))
			default:
				cp = rune(0x20 + r.Intn(0x7f-0x20))
			}
			sb.WriteRune(cp)
		}
		s := sb.String()
		if !utf8.ValidString(s) {
			continue
		}
		reqs = append(reqs, map[string]any{"fn": "js_len", "args": map[string]any{"s": s}})
	}
	runBothBatch(t, env, reqs, func(i int, g, b probeResp) {
		cmpExact(t, fmt.Sprintf("js_len %d", i), g, b)
	})
}

func TestPureFloatFormatParity(t *testing.T) {
	env := newIsolatedEnv(t, "float").Env
	r := rand.New(rand.NewSource(4004))
	bitsList := []uint64{
		0, 0x8000000000000000, 0x3ff0000000000000, 0x7ff0000000000000, 0xfff0000000000000,
		0x7ff8000000000000, 0x7ff0000000000001, 1, 0x8000000000000001, 0x7fefffffffffffff,
		0x3eb0c6f7a0b5ed8d, // ~1e-6
	}
	for i := 0; i < 6000; i++ {
		bitsList = append(bitsList, r.Uint64())
	}
	// Also well-behaved decimal floats for mtime/g checks
	for i := 0; i < 3000; i++ {
		f := float64(r.Int63n(2000000000)) / float64(1+r.Intn(1000))
		bitsList = append(bitsList, math.Float64bits(f))
	}
	var reqs []map[string]any
	for _, b := range bitsList {
		reqs = append(reqs, map[string]any{"fn": "format_fixed_f64", "args": map[string]any{"bits": b}})
		reqs = append(reqs, map[string]any{"fn": "format_go_g_f64", "args": map[string]any{"bits": b}})
	}
	runBothBatch(t, env, reqs, func(i int, g, b probeResp) {
		if !g.OK || !b.OK {
			t.Fatalf("float format failed at %d", i)
		}
		var gs, bs string
		_ = json.Unmarshal(g.Result, &gs)
		_ = json.Unmarshal(b.Result, &bs)
		if gs != bs {
			t.Fatalf("float mismatch req %d (%v): go=%q blood=%q", i, reqs[i]["args"], gs, bs)
		}
	})

	// mtime format with normalized sec/nsec
	var mreqs []map[string]any
	for i := 0; i < 4000; i++ {
		sec := r.Int63n(4000000000) - 1000000000
		if i%3 == 0 {
			sec = 1700000000 + r.Int63n(1000000)
		}
		nsec := r.Int63n(1000000000)
		mreqs = append(mreqs, map[string]any{"fn": "format_mtime_ms", "args": map[string]any{"sec": sec, "nsec": nsec}})
	}
	runBothBatch(t, env, mreqs, func(i int, g, b probeResp) {
		cmpExact(t, fmt.Sprintf("format_mtime_ms %d %v", i, mreqs[i]["args"]), g, b)
	})
}

func TestPureParseFloatParity(t *testing.T) {
	env := newIsolatedEnv(t, "pf").Env
	specials := []string{
		"NaN", "nan", "NAN", "+NaN", "-NaN", "Inf", "inf", "+Inf", "-Inf", "Infinity", "infinity", "+infinity", "-infinity",
		"0x1p2", "0x1.8p-1", "0X1P+4", "0x10", "0x.8p0", "0x1.p1", "0x_1p0", "0x1_2p3", "0x1p1_0",
		"1_000", "_1", "1_", "1__0", ".5", "1.", "+1", "-0", "+0", "1e400", "-1e400", "1e-400", "1e-324", "2e-324",
		" 1", "1 ", "\t1", "1\n", "", "+", "-", ".", "1e", "1e+", "0b10", "010", "0x1p", "0x1p+", "abc", "1.2.3",
	}
	r := rand.New(rand.NewSource(5005))
	chars := []byte("0123456789.eE+-xXpP_ abcINnfFtTyY")
	for i := 0; i < 4000; i++ {
		n := r.Intn(12)
		b := make([]byte, n)
		for j := range b {
			b[j] = chars[r.Intn(len(chars))]
		}
		specials = append(specials, string(b))
	}
	reqs := make([]map[string]any, 0, len(specials))
	for _, s := range specials {
		reqs = append(reqs, map[string]any{"fn": "parse_go_float", "args": map[string]any{"s": s}})
	}
	runBothBatch(t, env, reqs, func(i int, g, b probeResp) {
		cmpExact(t, fmt.Sprintf("parse_go_float %q", specials[i]), g, b)
	})
}

func randJSONToken(r *rand.Rand, depth int) string {
	if depth <= 0 {
		switch r.Intn(8) {
		case 0:
			return "null"
		case 1:
			return "true"
		case 2:
			return "false"
		case 3:
			return fmt.Sprintf("%d", r.Int63n(200000)-100000)
		case 4:
			return strconv.FormatFloat(r.NormFloat64()*math.Pow(10, float64(r.Intn(60)-30)), 'g', -1, 64)
		case 5:
			b, _ := json.Marshal(randomText(r))
			return string(b)
		default:
			pools := []string{"0", "-0", "1e2", "1.0", "1.5", "1e400", "-1e400", "9223372036854775807", "-9223372036854775808", "9223372036854775808", "0.0001", "1e-7"}
			return pools[r.Intn(len(pools))]
		}
	}
	switch r.Intn(10) {
	case 0, 1:
		n := r.Intn(4)
		parts := make([]string, n)
		for i := range parts {
			parts[i] = randJSONToken(r, depth-1)
		}
		sep := ","
		if r.Intn(3) == 0 {
			sep = ", "
		}
		return "[" + strings.Join(parts, sep) + "]"
	case 2, 3, 4:
		n := r.Intn(5)
		keys := []string{"id", "method", "pid", "buildId", "a", "type", "text", "cwd", "A", "B", "x"}
		var members []string
		for i := 0; i < n; i++ {
			k := keys[r.Intn(len(keys))]
			kb, _ := json.Marshal(k)
			sp1 := " "
			if r.Intn(2) == 0 {
				sp1 = ""
			}
			members = append(members, string(kb)+sp1+":"+sp1+randJSONToken(r, depth-1))
		}
		return "{" + strings.Join(members, ",") + "}"
	default:
		return randJSONToken(r, 0)
	}
}

func randomText(r *rand.Rand) string {
	runes := []rune("abc<>*&\\\"/\n\t\r\b\f\u0000\u001f\u00a0\u2028\u2029\u4e2d\U0001F680")
	n := r.Intn(14)
	var sb strings.Builder
	for i := 0; i < n; i++ {
		sb.WriteRune(runes[r.Intn(len(runes))])
	}
	return sb.String()
}

func TestPureRequestHelpersParity(t *testing.T) {
	env := newIsolatedEnv(t, "reqhelpers").Env
	r := rand.New(rand.NewSource(6006))
	raws := []string{
		"", "null", "true", "false", "123", "-0", "1e2", "1.0", "1.5", "1e400", "0x10", "+1", ".5", "1.", " 12", "12 ",
		"NaN", "Inf", "Infinity", "9223372036854775808", "-9223372036854775809", `"hello"`, `"\u00a0x"`, `""`, `"a\"b"`,
		`{"a":1,"a":2}`, `{"A":"x","B":null}`, `{"A":1}`, `[1,2]`, `{"a": 1}`, `{"a":"\ud800"}`,
	}
	for i := 0; i < 5000; i++ {
		raws = append(raws, randJSONToken(r, 3))
	}
	var reqs []map[string]any
	fns := []string{"request_value_string", "request_session_id", "request_method", "request_string_ok", "request_integer", "decode_env", "decode_args"}
	for _, raw := range raws {
		for _, fn := range fns {
			reqs = append(reqs, map[string]any{"fn": fn, "args": map[string]any{"raw": raw}})
		}
	}
	runBothBatch(t, env, reqs, func(i int, g, b probeResp) {
		cmpExact(t, fmt.Sprintf("req %d fn=%v raw=%q", i, reqs[i]["fn"], truncateStr(argStrFromMap(reqs[i], "raw"), 120)), g, b)
	})
}

func argStrFromMap(m map[string]any, key string) string {
	a, _ := m["args"].(map[string]any)
	return argStr(a, key)
}

func TestPureSetEnvParity(t *testing.T) {
	env := newIsolatedEnv(t, "setenv").Env
	r := rand.New(rand.NewSource(7007))
	var reqs []map[string]any
	for i := 0; i < 3000; i++ {
		n := r.Intn(8)
		es := make([]string, 0, n)
		keys := []string{"A", "AB", "PATH", "CAVE_TOOLS_DAEMON_BUILD_FILE", "", "A=B", "k"}
		for j := 0; j < n; j++ {
			k := keys[r.Intn(len(keys))]
			es = append(es, k+"="+randomText(r))
		}
		key := keys[r.Intn(len(keys))]
		val := randomText(r)
		reqs = append(reqs, map[string]any{"fn": "set_env", "args": map[string]any{"env": es, "key": key, "value": val}})
	}
	runBothBatch(t, env, reqs, func(i int, g, b probeResp) {
		cmpExact(t, fmt.Sprintf("set_env %d", i), g, b)
	})
}

func TestPureDecodeToolResultParity(t *testing.T) {
	env := newIsolatedEnv(t, "dtr").Env
	r := rand.New(rand.NewSource(8008))
	raws := []string{
		"", "null", `{}`, `{"content":null}`, `{"content":[]}`, `{"content":[{"type":"text","text":"hi"}],"isError":true,"_meta":{"a":1}}`,
		`{"content":[{"type":"image","data":"aGk=","mimeType":"image/png"}]}`,
		`{"content":[{"type":"resource","resource":{"uri":"file:///x","mimeType":"application/pdf","blob":"aGk="}}]}`,
		`{"content":[{"type":"audio","data":"aGk="}]}`, `{"content":[null]}`, `{"content":[{}]}`,
		`{"content":"x"}`, `{"content":[1]}`, `{"content":[{"type":5}]}`, `{"isError":"x"}`, `{"_meta":[]}`, `{"_meta":{"x":"y"}}`,
		`{"content":[{"type":"text","text":null}]}`, `{"content":[{"type":"resource","resource":null}]}`,
		`{"content":[{"type":"text","text":"x"}],"isError":false,"_meta":{}}`,
	}
	for i := 0; i < 4000; i++ {
		raws = append(raws, randJSONToken(r, 4))
	}
	// Also random structured tool results likely to succeed decoding:
	for i := 0; i < 2000; i++ {
		n := r.Intn(4)
		blocks := []string{}
		typesPool := []string{"text", "image", "resource", "audio", "weird", ""}
		for j := 0; j < n; j++ {
			ty := typesPool[r.Intn(len(typesPool))]
			m := map[string]any{"type": ty}
			if r.Intn(10) != 0 {
				m["text"] = randomText(r)
			}
			if r.Intn(8) == 0 {
				delete(m, "type")
			}
			b, _ := json.Marshal(m)
			blocks = append(blocks, string(b))
		}
		envelope := map[string]any{"content": strings.Join(blocks, ",")}
		rawObj := "{" + `"content":[` + strings.Join(blocks, ",") + `]`
		if r.Intn(4) != 0 {
			if r.Intn(2) == 0 {
				rawObj += `,"isError":true`
			}
			if r.Intn(3) == 0 {
				rawObj += `,"_meta":{"k":"` + "v" + `"}`
			}
		}
		rawObj += "}"
		_ = envelope
		raws = append(raws, rawObj)
	}
	var reqs []map[string]any
	for _, raw := range raws {
		reqs = append(reqs, map[string]any{"fn": "decode_tool_result", "args": map[string]any{"raw": raw}})
	}
	runBothBatch(t, env, reqs, func(i int, g, b probeResp) {
		cmpExact(t, fmt.Sprintf("decode_tool_result %d raw=%s", i, truncateStr(raws[i], 300)), g, b)
	})
}

func TestIdleDurationParity(t *testing.T) {
	cases := []string{
		"", "0", "-1", "150", "0.5", "1.5", "1e3", "0x10", "0x1p4", "1_000", "NaN", "nan", "Inf", "-Inf", "+Infinity",
		"1e30", "1e-400", " 250 ", "\u00a0200\u00a0", "\u0085200", "100.75", "abc", "10ms", "0x1.8p1", "0x_10p1",
	}
	for _, c := range cases {
		ie := newIsolatedEnv(t, "idle")
		env := ie.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": c})
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		g := gp.call("idle_ns", map[string]any{})
		b := bp.call("idle_ns", map[string]any{})
		gp.close()
		bp.close()
		cmpExact(t, fmt.Sprintf("idle_ns %q", c), g, b)
	}
}

func TestIdleDurationRandomParity(t *testing.T) {
	e := newIsolatedEnv(t, "idle-rand")
	gp := newGoOps(t, e.Env)
	bp := newBloodProbe(t, e.Env)
	defer gp.close()
	defer bp.close()
	r := rand.New(rand.NewSource(9091))
	alphabet := []rune("0123456789.eE+-xXpP_ NaNInfity\t\u00a0")
	var reqs []map[string]any
	for i := 0; i < 3000; i++ {
		n := r.Intn(18)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			sb.WriteRune(alphabet[r.Intn(len(alphabet))])
		}
		v := sb.String()
		if i%97 == 0 {
			v = fmt.Sprintf("%g", math.Float64frombits(r.Uint64()))
		}
		if i%131 == 0 {
			v = strconv.FormatInt(r.Int63n(2000000)-1000, 10)
		}
		reqs = append(reqs, map[string]any{"fn": "idle_ns", "args": map[string]any{"has_val": true, "val": v}})
	}
	runBothBatch(t, e.Env, reqs, func(i int, g, b probeResp) {
		cmpExact(t, fmt.Sprintf("idle_ns random %d val=%q", i, reqs[i]["args"].(map[string]any)["val"]), g, b)
	})
}
