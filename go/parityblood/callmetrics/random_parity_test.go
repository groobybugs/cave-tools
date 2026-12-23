//go:build parityblood

package callmetrics

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const parityRandomSeed int64 = 2026122301

var randToolNames = []string{
	"cave__read", "cave__bash", "cave__bash_start", "cave__bash_status", "cave__bash_stop",
	"cave__grep", "cave__find", "cave__ls", "cave__write", "cave__invalidate", "cave__edit",
	"cave__apply_patch", "cave__websearch", "cave__webfetch", "cave__compress", "cave__status", "cave__configure",
}

var randBareTools = func() []string {
	out := make([]string, len(randToolNames))
	for i, t := range randToolNames {
		out[i] = t[6:]
	}
	return out
}()

var randWS = []string{
	" ", "\t", "\n", "\r", "\v", "\f", "\u00a0", "\u0085", "\uFEFF", "\u2000", "\u2005",
	"\u200a", "\u2028", "\u2029", "\u202f", "\u205f", "\u3000", "\u1680", "\u200b", "",
}

func randRunesPool() []rune {
	pool := []rune("abcXYZ019cave_CAVE_-+.:/ \t\n")
	pool = append(pool, []rune("éüßİſKé中😀\u00a0\u0085\uFEFF\u2028")...)
	return pool
}

var runePool = randRunesPool()

func randStringFromRunes(rng *rand.Rand, maxLen int) string {
	n := rng.Intn(maxLen + 1)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteRune(runePool[rng.Intn(len(runePool))])
	}
	return b.String()
}

func randToolLike(rng *rand.Rand) string {
	switch rng.Intn(8) {
	case 0:
		return randToolNames[rng.Intn(len(randToolNames))]
	case 1:
		return randBareTools[rng.Intn(len(randBareTools))]
	case 2:
		return "cave-tools_" + randToolNames[rng.Intn(len(randToolNames))]
	case 3:
		return "mcp__cave-tools__" + randToolNames[rng.Intn(len(randToolNames))]
	case 4:
		return "cave__" + randStringFromRunes(rng, 14)
	case 5:
		return randStringFromRunes(rng, 20)
	case 6:
		return randWS[rng.Intn(len(randWS))] + randToolLike(rng) + randWS[rng.Intn(len(randWS))]
	default:
		return randWS[rng.Intn(len(randWS))]
	}
}

func TestSeededRandomCanonicalAndVersion(t *testing.T) {
	rng := rand.New(rand.NewSource(parityRandomSeed))

	const nTool = 5000
	for i := 0; i < nTool; i++ {
		in := randToolLike(rng)
		if i%40 == 0 {
			// Larger 1-4KB strings with cave__ prefixes and suffixes mixed in.
			in = strings.Repeat("x", rng.Intn(2048)) + "cave__" + in + "cave__" + randToolLike(rng)
		}
		g := callString(t, sharedGo, "canonical_call_tool_name", map[string]any{"tool": in})
		b := callString(t, sharedBlood, "canonical_call_tool_name", map[string]any{"tool": in})
		if g != b {
			t.Fatalf("seed=%d iter=%d canonicalCallToolName(%q): Go=%q Blood=%q", parityRandomSeed, i, in, g, b)
		}
	}

	verPieces := []string{"1", "2", "3", "0", "01", "12", "a", "rc", "beta", "Z", ".", "-", "+", "..", "--", "++", " ", "\u0085", "\uFEFF", "٢", "中", "_"}
	const nVer = 5000
	for i := 0; i < nVer; i++ {
		var b strings.Builder
		parts := 1 + rng.Intn(10)
		for j := 0; j < parts; j++ {
			b.WriteString(verPieces[rng.Intn(len(verPieces))])
		}
		in := b.String()
		if i%30 == 0 {
			in = strings.Repeat("0123456789", 300) + "." + in + "." + strings.Repeat("9", 500)
		}
		g := callString(t, sharedGo, "sanitize_call_metric_version", map[string]any{"version": in})
		bl := callString(t, sharedBlood, "sanitize_call_metric_version", map[string]any{"version": in})
		if g != bl {
			t.Fatalf("seed=%d iter=%d sanitizeCallMetricVersion(%q): Go=%q Blood=%q", parityRandomSeed, i, in, g, bl)
		}
	}
}

func randMetaValue(rng *rand.Rand, depth int) any {
	switch rng.Intn(9) {
	case 0:
		return nil
	case 1:
		return true
	case 2:
		return false
	case 3:
		return float64(rng.Intn(100) - 50)
	case 4:
		return randWS[rng.Intn(len(randWS))]
	case 5:
		return "opencode"
	case 6:
		return "Codex CLI"
	case 7:
		if depth < 2 {
			return map[string]any{"name": randMetaValue(rng, depth+1), "version": "1.0"}
		}
		return []any{"x", nil}
	default:
		words := []string{"claude", "cursor", "unknown", "", "Cursor.app", "opencode-helper", "OpenAI Codex", randStringFromRunes(rng, 8)}
		return words[rng.Intn(len(words))]
	}
}

func randEnvMap(rng *rand.Rand) map[string]any {
	keys := append([]string{}, hostSignalEnvKeys...)
	keys = append(keys, "PATH", "CAVE_TOOLS_METRICS", "OTHER")
	m := map[string]any{}
	count := rng.Intn(5)
	vals := []string{"", " ", "\u00a0", "\u0085", "\uFEFF", "1", "/tmp/x", "off", "OFF", "\t"}
	for i := 0; i < count; i++ {
		k := keys[rng.Intn(len(keys))]
		m[k] = vals[rng.Intn(len(vals))]
	}
	return m
}

func TestSeededRandomHostDetection(t *testing.T) {
	rng := rand.New(rand.NewSource(parityRandomSeed + 1))

	const nEnvAny = 3000
	keysPool := []string{"A", "B", "C", "OPENCODE", "CODEX_HOME", "X", ""}
	for i := 0; i < nEnvAny; i++ {
		env := map[string]any{}
		for j := 0; j < rng.Intn(5); j++ {
			vals := []string{"", " ", "\u0085", "\uFEFF", "\u00a0", "ok", "\t\n"}
			env[keysPool[rng.Intn(len(keysPool))]] = vals[rng.Intn(len(vals))]
		}
		var keys []string
		for j := 0; j < rng.Intn(4); j++ {
			keys = append(keys, keysPool[rng.Intn(len(keysPool))])
		}
		if keys == nil {
			keys = []string{}
		}
		nilL := rng.Intn(10) == 0
		g := callBool(t, sharedGo, "env_has_any", map[string]any{"env": env, "keys": keys, "nil_lookup": nilL})
		bEnv := env
		if nilL {
			bEnv = map[string]any{}
		}
		b := callBool(t, sharedBlood, "env_has_any", map[string]any{"env": bEnv, "keys": keys})
		if g != b {
			t.Fatalf("env_has_any iter=%d g=%v b=%v", i, g, b)
		}
	}

	const nHost = 5000
	for i := 0; i < nHost; i++ {
		meta := map[string]any{}
		nKeys := rng.Intn(4)
		mkKeys := []string{"ai.opencode/sessionID", "io.modelcontextprotocol/clientInfo", "clientInfo", "other", "sessionID"}
		for j := 0; j < nKeys; j++ {
			meta[mkKeys[rng.Intn(len(mkKeys))]] = randMetaValue(rng, 0)
		}
		env := randEnvMap(rng)
		cnWords := []string{"", "cursor", "codex", "opencode", "claude-code", "unknown", "Cursor Pro"}
		cn := cnWords[rng.Intn(len(cnWords))]

		// Also occasionally inject Go *mcp.Implementation via impl_key/impl_mode.
		implKey := ""
		implMode := 0
		implName := ""
		if rng.Intn(10) == 0 {
			implKey = []string{"io.modelcontextprotocol/clientInfo", "clientInfo"}[rng.Intn(2)]
			implMode = 1 + rng.Intn(2)
			implName = cnWords[rng.Intn(len(cnWords))]
		}
		gArgs := map[string]any{"meta": meta, "env": env, "client_name": cn, "nil_lookup": rng.Intn(12) == 0}
		if implKey != "" {
			gArgs["impl_key"] = implKey
			gArgs["impl_mode"] = implMode
			gArgs["impl_name"] = implName
		}
		bMeta := deepCopyMap(t, meta)
		if implKey != "" {
			if implMode == 1 {
				bMeta[implKey] = map[string]any{"name": implName}
			} else {
				bMeta[implKey] = nil
			}
		}
		bEnv := env
		if gArgs["nil_lookup"].(bool) {
			bEnv = map[string]any{}
		}
		bArgs := map[string]any{"meta": bMeta, "env": bEnv, "client_name": cn}

		fn := "detect_call_host_with_client_name"
		if i%2 == 0 {
			fn = "detect_call_host"
			gArgs["client_name"] = ""
			bArgs["client_name"] = ""
			g := callString(t, sharedGo, fn, gArgs)
			b := callString(t, sharedBlood, fn, bArgs)
			if g != b {
				t.Fatalf("%s iter=%d args=%v bloodMeta=%v: Go=%q Blood=%q", fn, i, truncJSON(gArgs), truncJSON(bMeta), g, b)
			}
		} else {
			g := callString(t, sharedGo, fn, gArgs)
			b := callString(t, sharedBlood, fn, bArgs)
			if g != b {
				t.Fatalf("%s iter=%d gArgs=%v: Go=%q Blood=%q", fn, i, truncJSON(gArgs), g, b)
			}
		}
	}

	// call_host_from_client_name and call_host_client_name random
	frags := []string{"open", "code", "opencode", "OPENCODE", "codex", "CODEX", "cur", "sor", "cursor", "claude", "Claude", "İ", "K", "ſ", " ", "é"}
	for i := 0; i < 4000; i++ {
		var sb strings.Builder
		for j := 0; j < 1+rng.Intn(4); j++ {
			sb.WriteString(frags[rng.Intn(len(frags))])
		}
		s := sb.String()
		g, b := bothString(t, "call_host_from_client_name", map[string]any{"name": s})
		if g != b {
			t.Fatalf("client name from client %q Go=%q Blood=%q", s, g, b)
		}
		per := frags[rng.Intn(len(frags))] + frags[rng.Intn(len(frags))]
		initN := frags[rng.Intn(len(frags))] + frags[rng.Intn(len(frags))]
		gc, bc := bothString(t, "call_host_client_name", map[string]any{"per_request": per, "init": initN})
		if gc != bc {
			t.Fatalf("call_host_client_name(%q,%q) Go=%q Blood=%q", per, initN, gc, bc)
		}
	}
}

func randomJSONAny(rng *rand.Rand, depth int) any {
	if depth > 2 {
		switch rng.Intn(4) {
		case 0:
			return nil
		case 1:
			return rng.Intn(1000) - 500
		case 2:
			return rng.Intn(2) == 0
		default:
			return randStringFromRunes(rng, 10)
		}
	}
	switch rng.Intn(7) {
	case 0:
		return nil
	case 1:
		return rng.Float64() * float64(rng.Intn(2000)-1000)
	case 2:
		return rng.Intn(3) == 0
	case 3:
		return []any{randomJSONAny(rng, depth+1), randomJSONAny(rng, depth+1)}
	case 4:
		return map[string]any{randStringFromRunes(rng, 4): randomJSONAny(rng, depth+1)}
	case 5:
		return float64(rng.Int63n(1 << 40))
	default:
		return randStringFromRunes(rng, 12)
	}
}

func TestSeededRandomIsValidLineAndRecordJSON(t *testing.T) {
	rng := rand.New(rand.NewSource(parityRandomSeed + 2))
	datePool := []string{
		"2026-01-02", "2026-01-01", "1970-01-01", "1969-12-31", "0000-02-29", "2024-02-29",
		"2025-12-31", "2000-01-01", "1999-12-31", "2026-13-01", "2026-1-2",
	}
	verPool := []string{"0.7.0", "1.2.3", "1..2.3", ".1.2.3.", "1.2.3-rc+1", "bad", "", "1.2.3_", " 1.2.3", "1.2.3.4"}
	hostPool := []string{"codex", "opencode", "cursor", "claude", "unknown", "Codex", ""}
	rtPool := []string{"go", "ts", "hook", "node", ""}
	evPool := []string{"call", "register", "drain", "notify", "x", ""}
	toolPool := append([]string{"", "bash", "cave__nope"}, randToolNames...)

	const nLines = 8000
	for i := 0; i < nLines; i++ {
		var raw []byte
		mode := rng.Intn(10)
		switch mode {
		case 0, 1:
			// Pure random JSON value marshaled.
			b, _ := json.Marshal(randomJSONAny(rng, 0))
			raw = b
		case 2:
			// Manually assembled object with duplicate keys, weird numbers and spaces.
			tsText := []string{"1767315845000", "1767315845000.0", "1.767315845e12", "-0", "0", "1e400", "1e-400", "9223372036854775807", "9223372036854775808", "-9223372036854775808"}[rng.Intn(10)]
			extraDup := ""
			if rng.Intn(3) == 0 {
				extraDup = `"ts":"dup",`
			}
			raw = []byte(`{` + extraDup + `"ts":` + tsText + `,"version":"` + verPool[rng.Intn(len(verPool))] + `","host":"` + hostPool[rng.Intn(len(hostPool))] + `","runtime":"` + rtPool[rng.Intn(len(rtPool))] + `","event":"` + evPool[rng.Intn(len(evPool))] + `","ok":` + []string{"true", "false", "null"}[rng.Intn(3)] + `,"ms":` + []string{"1.5", "-0", "-1", "0", "1e-400", "1e400"}[rng.Intn(6)] + `}`)
		default:
			m := map[string]any{
				"ts":      1767315845000,
				"version": verPool[rng.Intn(len(verPool))],
				"host":    hostPool[rng.Intn(len(hostPool))],
				"runtime": rtPool[rng.Intn(len(rtPool))],
				"event":   evPool[rng.Intn(len(evPool))],
				"ok":      rng.Intn(2) == 0,
				"ms":      float64(rng.Intn(10000)) / 100.0,
			}
			if rng.Intn(2) == 0 {
				m["tool"] = toolPool[rng.Intn(len(toolPool))]
			}
			if rng.Intn(3) == 0 {
				m["lagMs"] = float64(rng.Intn(5000)) / 10.0
			}
			if rng.Intn(5) == 0 {
				m["ts"] = float64(rng.Intn(4000000000)) - 2000000000
			}
			if rng.Intn(5) == 0 {
				m["extra"] = randomJSONAny(rng, 0)
			}
			if rng.Intn(5) == 0 {
				delete(m, []string{"ts", "version", "host", "runtime", "event", "ok", "ms"}[rng.Intn(7)])
			}
			b, _ := json.Marshal(m)
			raw = b
			// Apply byte-level mutations.
			switch rng.Intn(6) {
			case 0:
				raw = append([]byte(" \r\n\t"), raw...)
				raw = append(raw, []byte(" \n")...)
			case 1:
				raw = append(raw, []byte(" trailing")...)
			case 2:
				raw = append(raw, '\n')
			case 3:
				if len(raw) > 2 {
					raw = raw[:len(raw)-2] // corrupt closing brace
				}
			case 4:
				// Insert invalid UTF-8 byte inside a string value.
				pos := bytes.Index(raw, []byte(`"version":"`))
				if pos >= 0 {
					pos += len(`"version":"`)
					raw = append(raw[:pos], append([]byte{0xff}, raw[pos:]...)...)
				}
			}
		}
		d := datePool[rng.Intn(len(datePool))]
		// Half the time compute matching date from ts by probing Go with candidate date? Use candidate date plus ts date for valid anchors:
		args := map[string]any{"line_hex": hex.EncodeToString(raw), "date_str": d}
		g := callBool(t, sharedGo, "is_valid_call_metric_line", args)
		b := callBool(t, sharedBlood, "is_valid_call_metric_line", args)
		if g != b {
			t.Fatalf("is_valid_call_metric_line iter=%d date=%q line=%q: Go=%v Blood=%v", i, d, string(raw), g, b)
		}
	}
}

func TestSeededRandomWriteAndRecordEncoding(t *testing.T) {
	rng := rand.New(rand.NewSource(parityRandomSeed + 3))
	baseDir := t.TempDir()
	const nInputs = 3000
	nonFiniteSkipped := 0

	for i := 0; i < nInputs; i++ {
		msBits := rng.Uint64()
		in := map[string]any{
			"version":       verPoolForRand(rng),
			"host":          hostPoolR(rng),
			"runtime":       []string{"go", "ts", "hook", "bad", ""}[rng.Intn(5)],
			"event":         []string{"call", "register", "drain", "notify", "bad", ""}[rng.Intn(6)],
			"ok":            rng.Intn(2) == 0,
			"ms_bits":       msBits,
			"tool":          randToolLike(rng),
			"now_unix_ms":   int64(rng.Uint64()),
			"tz_offset_sec": rng.Intn(25)*3600 - 12*3600,
		}
		// Avoid exact zero time instant for exact-byte comparisons (tested separately in ZeroNow test).
		if in["now_unix_ms"].(int64) == -62135596800000 {
			in["now_unix_ms"] = int64(-62135596800000 - 1)
		}
		// Keep versions/tools occasionally small/canonical by mixing pool strings.
		if i%3 == 0 {
			in["version"] = []string{"0.7.0", "1.2.3", "1.2.3-rc.1", "1..2.3", "bad", "", "1.2.3.abc"}[rng.Intn(7)]
		}
		if rng.Intn(3) != 0 {
			lagBits := rng.Uint64()
			in["lag_ms_bits"] = lagBits
		}

		dirGo := filepath.Join(baseDir, "go")
		dirBlood := filepath.Join(baseDir, "b")
		dirAt := filepath.Join(baseDir, "at")
		_ = os.RemoveAll(dirGo)
		_ = os.RemoveAll(dirBlood)
		_ = os.RemoveAll(dirAt)

		gArgs := copyArgs(in)
		gArgs["env"] = map[string]any{"CAVE_TOOLS_METRICS_DIR": dirGo, "CAVE_TOOLS_METRICS": ""}
		bArgs := copyArgs(in)
		bArgs["env"] = map[string]any{"CAVE_TOOLS_METRICS_DIR": dirBlood, "CAVE_TOOLS_METRICS": ""}
		gOK := callBool(t, sharedGo, "write_call_metric", gArgs)
		bOK := callBool(t, sharedBlood, "write_call_metric", bArgs)
		atOK := callBool(t, sharedBlood, "write_call_metric_at", mapWithDir(in, dirAt))

		if gOK != bOK || gOK != atOK || !gOK {
			t.Fatalf("random write iter=%d Go=%v Blood=%v At=%v", i, gOK, bOK, atOK)
		}
		if sg, sb, sa := snapshotDir(t, dirGo), snapshotDir(t, dirBlood), snapshotDir(t, dirAt); sg != sb || sg != sa {
			t.Fatalf("random write iter=%d snapshots differ:\n%s\nin=%s", i, diffSnapshotsText(sg, sb), truncJSON(in))
		}

		// Compare pure Blood build_call_metric_record and record JSON/line functions against Go file bytes.
		entries, _ := os.ReadDir(dirGo)
		rawLine, _ := os.ReadFile(filepath.Join(dirGo, entries[0].Name()))
		goLine := string(rawLine)
		bBuildArgs := copyArgs(in)
		// build_call_metric_record takes resolved now_unix_ms (Go Now for ms != zero instant is UnixMilli(now_unix_ms)).
		bPure := callString(t, sharedBlood, "build_call_metric_record", bBuildArgs)
		if bPure+"\n" != goLine {
			t.Fatalf("random build_call_metric_record mismatch iter=%d:\nGo:    %q\nBlood: %q", i, goLine, bPure+"\n")
		}

		// Also random CallMetricRecord direct encoding (finite floats only for direct Go json.Marshal parity).
		f1 := math.Float64frombits(rng.Uint64())
		f2 := math.Float64frombits(rng.Uint64())
		recArgs := map[string]any{
			"ts": int64(rng.Uint64()), "version": verPoolForRand(rng), "host": hostPoolR(rng),
			"runtime": in["runtime"], "event": in["event"], "ok": in["ok"],
			"ms": f1, "tool": randToolLike(rng),
		}
		// Replace non-finite direct floats with finite so Go json.Marshal succeeds (non-finite covered in KnownDifferences).
		if math.IsNaN(f1) || math.IsInf(f1, 0) {
			recArgs["ms"] = 1.25
		}
		if rng.Intn(2) == 0 {
			if !math.IsNaN(f2) && !math.IsInf(f2, 0) {
				recArgs["lag_ms"] = f2
			} else {
				nonFiniteSkipped++
				recArgs["lag_ms"] = 0.5
			}
		}
		gRaw := callRawResult(t, sharedGo, "marshal_call_metric_record", recArgs)
		var gm map[string]any
		if err := json.Unmarshal(gRaw, &gm); err != nil {
			t.Fatal(err)
		}
		if gm["err"] != "" {
			t.Fatalf("unexpected Go marshal error on finite record: %v rec=%v", gm["err"], recArgs)
		}
		bj := callString(t, sharedBlood, "call_metric_record_json", recArgs)
		bl := callString(t, sharedBlood, "call_metric_record_line", recArgs)
		if bj != gm["json"] || bl != gm["line"] {
			t.Fatalf("direct record json/line mismatch iter=%d:\nGo json=%s Blood json=%s\nGo line=%q Blood line=%q\nrec=%s", i, gm["json"], bj, gm["line"], bl, truncJSON(recArgs))
		}
	}

	// Extra 15,000 random finite float64 encodings to stress shortest round-trip formatting.
	for i := 0; i < 15000; i++ {
		f := math.Float64frombits(rng.Uint64())
		if math.IsNaN(f) || math.IsInf(f, 0) {
			i--
			continue
		}
		recArgs := map[string]any{"ts": 1, "version": "0.7.0", "host": "unknown", "runtime": "go", "event": "call", "ok": true, "ms": f}
		gRaw := callRawResult(t, sharedGo, "marshal_call_metric_record", recArgs)
		var gm map[string]any
		_ = json.Unmarshal(gRaw, &gm)
		bj := callString(t, sharedBlood, "call_metric_record_json", recArgs)
		if bj != gm["json"] {
			t.Fatalf("random float %v (bits %x) format mismatch:\nGo=%s\nBlood=%s", f, math.Float64bits(f), gm["json"], bj)
		}
	}
}

func mapWithDir(in map[string]any, dir string) map[string]any {
	out := copyArgs(in)
	out["dir"] = dir
	delete(out, "env")
	return out
}

func verPoolForRand(rng *rand.Rand) string {
	pool := []string{"0.7.0", "1.2.3", "1.2.3-rc.1+build", "1..2.3", ".4.5.6.", "9.9.9.abc", "not", "", "  2.3.4\n", "\u00855.6.7\u0085", "v1.0.0", "١.٢.٣"}
	return pool[rng.Intn(len(pool))]
}

func hostPoolR(rng *rand.Rand) string {
	pool := []string{"codex", "opencode", "cursor", "claude", "unknown", "Codex", "", "other"}
	return pool[rng.Intn(len(pool))]
}

func TestSeededRandomFilterByProfile(t *testing.T) {
	rng := rand.New(rand.NewSource(parityRandomSeed + 4))
	namePool := append([]string{"cave__configure", "cave__compress", "cave__status", "cave__STATUS", "cave__Read", "", "custom", "bash"}, randToolNames...)
	profPool := []string{"full", " FULL ", "\uFEFFfull", "full\u200a", "standard", "", "bogus", "FULL", "\u0085full", "\u00a0FULL\u3000"}

	const nProf = 3000
	for i := 0; i < nProf; i++ {
		nTools := rng.Intn(25)
		tools := make([]string, nTools)
		for j := 0; j < nTools; j++ {
			tools[j] = namePool[rng.Intn(len(namePool))]
		}
		nProfArgs := rng.Intn(3)
		profArgs := make([]string, nProfArgs)
		for j := 0; j < nProfArgs; j++ {
			profArgs[j] = profPool[rng.Intn(len(profPool))]
		}
		env := map[string]any{}
		if rng.Intn(2) == 0 {
			env["CAVE_TOOLS_PROFILE"] = profPool[rng.Intn(len(profPool))]
		}
		args := map[string]any{"tools": tools, "profiles": profArgs, "env": env}
		g := callStrings(t, sharedGo, "filter_by_profile", args)
		b := callStrings(t, sharedBlood, "filter_by_profile", args)
		if !reflect.DeepEqual(g, b) {
			t.Fatalf("random filter_by_profile iter=%d args=%v Go=%v Blood=%v", i, args, g, b)
		}
		g2 := callStrings(t, sharedGo, "filter_tools_by_profile", args)
		b2 := callStrings(t, sharedBlood, "filter_tools_by_profile", args)
		if !reflect.DeepEqual(g2, b2) {
			t.Fatalf("random filter_tools_by_profile iter=%d Go=%v Blood=%v", i, g2, b2)
		}
	}
}
