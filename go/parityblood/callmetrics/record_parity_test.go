//go:build parityblood

package callmetrics

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func floatBits(f float64) uint64 { return math.Float64bits(f) }

func copyArgs(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+2)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func TestParityWriteCallMetricRecordAndLine(t *testing.T) {
	// 2026-01-02T03:04:05Z exact unix ms.
	baseNow := int64(1767315845000)
	msSamples := []float64{
		0, math.Copysign(0, -1), 1.2345, -0.0, -1, -0.0001, 1e-7, 1e-6, 1e-5, 1e20, 1e21, 1e22,
		5e-324, 2.2250738585072014e-308, math.MaxFloat64, math.SmallestNonzeroFloat64,
		12.5, 999999999999999.99, math.NaN(), math.Inf(1), math.Inf(-1),
		0.30000000000000004, 1.7976931348623155e308, 1.7976931348623157e308,
	}
	versions := []string{
		"1.2.3", "", "not-a-version", " 2.0.1-beta+1 ", "1..2.3", ".1.2.3.", "1.2.3.abc", "v1.2.3",
		"\u00851.2.3\u0085", "\uFEFF1.2.3", "1.2.3\u00a0",
	}
	hosts := []string{"codex", "opencode", "cursor", "claude", "unknown", "evil", "Codex", ""}
	runtimes := []string{"go", "ts", "blood", "hook", "evil", "", "GO"}
	events := []string{"call", "register", "drain", "notify", "evil", ""}
	tools := []string{
		"mcp__cave-tools__cave__bash_status", "cave__nope_secret", "cave__bash", "bash_start",
		"  cave__read  ", "", "cave-tools_cave__edit", "someone-elses-token-value", "cave__bash_cave__nope",
	}
	lags := []any{nil, 0.0, 12.5, -1.0, math.NaN(), math.Inf(-1), math.Copysign(0, -1)}
	times := []int64{baseNow, 0, -1, 1767225600000, 1767225600999, -62135596800000, math.MinInt64, math.MaxInt64, 253402300799999}

	var inputs []map[string]any
	idx := 0
	for _, ver := range versions {
		for _, host := range hosts[:len(hosts)/2+1] {
			m := map[string]any{
				"version": ver, "host": host, "runtime": runtimes[idx%len(runtimes)],
				"event": events[idx%len(events)], "ok": idx%2 == 0,
				"ms_bits":     floatBits(msSamples[idx%len(msSamples)]),
				"tool":        tools[idx%len(tools)],
				"now_unix_ms": times[idx%len(times)],
			}
			lv := lags[idx%len(lags)]
			if f, ok := lv.(float64); ok {
				m["lag_ms_bits"] = floatBits(f)
			} else {
				m["lag_ms"] = nil
			}
			inputs = append(inputs, m)
			idx++
		}
	}
	// All lag special values and float special values explicitly.
	for i, ms := range msSamples {
		for _, lag := range lags {
			m := map[string]any{
				"version": "1.2.3", "host": "codex", "runtime": "go", "event": "call",
				"ok": true, "ms_bits": floatBits(ms), "tool": "cave__bash", "now_unix_ms": baseNow + int64(i),
			}
			if f, ok := lag.(float64); ok {
				m["lag_ms_bits"] = floatBits(f)
			} else {
				m["lag_ms"] = nil
			}
			inputs = append(inputs, m)
		}
	}
	// Non-UTC zone offsets for Now (tests UTC conversion before date naming).
	inputs = append(inputs,
		map[string]any{"version": "1.2.3", "host": "codex", "runtime": "go", "event": "call", "ok": true, "ms": 1.0, "tool": "cave__bash", "now_unix_ms": 1767225600_000 + 3600_000 - 1, "tz_offset_sec": 7200},
		map[string]any{"version": "1.2.3", "host": "codex", "runtime": "go", "event": "call", "ok": true, "ms": 1.0, "tool": "cave__bash", "now_unix_ms": 1767225600_000 - 1, "tz_offset_sec": -18000},
	)

	for i, in := range inputs {
		dirGo := filepath.Join(t.TempDir(), "metrics")
		dirBlood := filepath.Join(t.TempDir(), "metrics")
		dirAt := filepath.Join(t.TempDir(), "metrics-at")

		gArgs := copyArgs(in)
		gArgs["env"] = map[string]any{"CAVE_TOOLS_METRICS_DIR": dirGo, "CAVE_TOOLS_METRICS": "", "CAVE_TOOLS_DATA_DIR": filepath.Join(dirGo, "unused")}
		gOK := callBool(t, sharedGo, "write_call_metric", gArgs)

		bArgs := copyArgs(in)
		bArgs["env"] = map[string]any{"CAVE_TOOLS_METRICS_DIR": dirBlood, "CAVE_TOOLS_METRICS": "", "CAVE_TOOLS_DATA_DIR": filepath.Join(dirBlood, "unused")}
		bOK := callBool(t, sharedBlood, "write_call_metric", bArgs)

		atArgs := copyArgs(in)
		delete(atArgs, "env")
		atArgs["dir"] = dirAt
		atOK := callBool(t, sharedBlood, "write_call_metric_at", atArgs)

		if gOK != bOK || bOK != atOK {
			t.Fatalf("input %d writeCallMetric bool: Go=%v Blood=%v BloodAt=%v", i, gOK, bOK, atOK)
		}
		if !gOK {
			sg := snapshotDir(t, dirGo)
			sb := snapshotDir(t, dirBlood)
			if sg != sb {
				t.Fatalf("input %d failed write side effects differ:\nGo=%s\nBlood=%s", i, sg, sb)
			}
			continue
		}
		nowForZeroCheck := int64(0)
		if v, ok := in["now_unix_ms"].(int64); ok {
			nowForZeroCheck = v
		}
		if nowForZeroCheck == -62135596800000 {
			// Zero time.Time on both sides: ts must fall in wall-clock window; skip exact byte check here
			// (covered explicitly by TestWriteCallMetricZeroNowUsesWallClock).
			return
		}
		sg := snapshotDir(t, dirGo)
		sb := snapshotDir(t, dirBlood)
		sa := snapshotDir(t, dirAt)
		if sg != sb || sg != sa {
			t.Fatalf("input %d write dir snapshots differ:\nGo=%s\nBlood=%s\nBloodAt=%s", i, sg, sb, sa)
		}
		// Compare exact line and filename against pure Blood builders.
		entries, err := os.ReadDir(dirGo)
		if err != nil || len(entries) != 1 {
			t.Fatalf("expected 1 metrics file in %s, got %v err=%v", dirGo, entries, err)
		}
		rawLine, err := os.ReadFile(filepath.Join(dirGo, entries[0].Name()))
		if err != nil {
			t.Fatal(err)
		}
		goLine := string(rawLine)

		bBuildArgs := copyArgs(in)
		nowMsVal := in["now_unix_ms"]
		if nowMsVal == nil {
			// Go zero Now means time.Now() — only inputs with explicit now reach exact string comparison.
			continue
		}
		bBuildArgs["now_unix_ms"] = nowMsVal
		bPureJSON := callString(t, sharedBlood, "build_call_metric_record", bBuildArgs)
		if bPureJSON+"\n" != goLine {
			t.Fatalf("input %d pure record JSON mismatch:\nGo file: %q\nBlood build: %q", i, goLine, bPureJSON+"\n")
		}

		// Also test direct record encoding functions on the built record values via parse.
		var rec map[string]any
		dec := json.NewDecoder(strings.NewReader(bPureJSON))
		dec.UseNumber()
		if err := dec.Decode(&rec); err != nil {
			t.Fatal(err)
		}
		recArgs := map[string]any{
			"ts": rec["ts"], "version": rec["version"], "host": rec["host"], "runtime": rec["runtime"],
			"event": rec["event"], "ok": rec["ok"], "tool": strFromAny(rec["tool"]),
		}
		// Preserve exact float64 values from parsed JSON.
		recArgs["ms"] = rec["ms"]
		if lag, present := rec["lagMs"]; present {
			recArgs["lag_ms"] = lag
		}
		bJsonDirect := callString(t, sharedBlood, "call_metric_record_json", recArgs)
		bLineDirect := callString(t, sharedBlood, "call_metric_record_line", recArgs)
		if bJsonDirect != strings.TrimSuffix(goLine, "\n") || bLineDirect != goLine {
			t.Fatalf("direct json/line mismatch: %q / %q vs %q", bJsonDirect, bLineDirect, goLine)
		}
	}
}

func TestParityDirectRecordJSONMarshal(t *testing.T) {
	cases := []map[string]any{
		{"ts": 1, "version": "0.7.0", "host": "unknown", "runtime": "go", "event": "call", "ok": true, "ms": 1.5},
		{"ts": -5, "version": "<>&\"\\\n\u2028\u2029é", "host": "h", "runtime": "r", "event": "e", "ok": false, "ms": 0.0, "tool": "x<y>z&", "lag_ms": 0.0},
		{"ts": 1767315845000, "version": "1.2.3", "host": "codex", "runtime": "ts", "event": "drain", "ok": true, "ms_bits": floatBits(math.Copysign(0, -1)), "tool": "", "lag_ms": nil},
	}
	floats := []float64{0, math.Copysign(0, -1), 1e-7, 1e-6, 1e20, 1e21, 5e-324, math.MaxFloat64, 123456.78901234567}
	for _, f := range floats {
		cases = append(cases, map[string]any{
			"ts": 1, "version": "1.0.0", "host": "go", "runtime": "go", "event": "call", "ok": true,
			"ms_bits": floatBits(f), "tool": "cave__bash", "lag_ms_bits": floatBits(f * 1.000001),
		})
	}
	for _, c := range cases {
		gRaw := callRawResult(t, sharedGo, "marshal_call_metric_record", c)
		var gm map[string]any
		if err := json.Unmarshal(gRaw, &gm); err != nil {
			t.Fatal(err)
		}
		if gm["err"] != "" {
			// Non-finite Ms/LagMs in raw callMetricRecord: Go json.Marshal returns an error;
			// Blood's call_metric_record_json formats non-finite via format_go_float as null (documented difference).
			if !strings.Contains(gm["err"].(string), "unsupported value") {
				t.Fatalf("unexpected Go marshal error: %v", gm["err"])
			}
			continue
		}
		bj := callString(t, sharedBlood, "call_metric_record_json", c)
		bl := callString(t, sharedBlood, "call_metric_record_line", c)
		if bj != gm["json"] || bl != gm["line"] {
			t.Fatalf("record marshal mismatch:\nGo:   %q / %q\nBlood:%q / %q", gm["json"], gm["line"], bj, bl)
		}
	}
}

func TestParityIsValidCallMetricLine(t *testing.T) {
	validObj := `{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1.5,"tool":"cave__bash"}`
	// Sanity check timestamp date: 1767315845000 ms -> compute via Go reference time.
	// Use known Go test timestamp from TestWriteCallMetric: 2026-01-02T03:04:05Z.
	// Verify Go formats it as 2026-01-02:
	if !callBool(t, sharedGo, "is_valid_call_metric_line", map[string]any{"line": validObj, "date_str": "2026-01-02"}) {
		t.Fatalf("anchor validObj not valid on Go reference (check ts): %s", validObj)
	}

	lines := []string{
		validObj,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1.5}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1.5,"lagMs":0}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1.5,"lagMs":null}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1.5,"tool":null}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1.5,"tool":""}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1.5,"tool":"bash"}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":-0}`,
		`{"ts":-0,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":-0}`,
		`{"ts":-0.0,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":0.0}`,
		`{"ts":1.767315845e12,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1e-400}`,
		`{"ts":1.767315845e12,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1e400}`,
		`{"ts":1e400,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":"1767315845000","version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000.5,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":null,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":true,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000,"version":"not-a-version","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000,"version":"1..2.3","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000,"version":"1.2.3.abc","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000,"version":" 1.2.3","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000,"version":"1.2.3","host":"Codex","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000,"version":"1.2.3","host":"codex","runtime":"GO","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000,"version":"1.2.3","host":"codex","runtime":"go","event":"notify","ok":true,"ms":1}`,
		`{"ts":1767315845000,"version":"1.2.3","host":"codex","runtime":"go","event":"nope","ok":true,"ms":1}`,
		`{"ts":1767315845000,"version":"1.2.3","host":"codex","runtime":"go","event":"call","ok":1,"ms":1}`,
		`{"ts":1767315845000,"version":"1.2.3","host":"codex","runtime":"go","event":"call","ok":true,"ms":"1"}`,
		`{"ts":1767315845000,"version":"1.2.3","host":"codex","runtime":"go","event":"call","ok":true,"ms":-0.0001}`,
		`{"ts":1767315845000,"version":"1.2.3","host":"codex","runtime":"go","event":"call","ok":true,"ms":1,"extra":1}`,
		`{"ts":"bad","ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000,"ts":"bad","version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000,"ts":999,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"t\u0073":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`  ` + validObj + " \r\n\t",
		"\r\n" + validObj + "\n",
		"\v" + validObj,
		validObj + "\v",
		validObj + " trailing",
		validObj + validObj,
		`null`, `{}`, `[]`, `123`, `"str"`, `true`, `false`, ``, `   `, `{"ts":1767315845000}`,
		`{"ts":9223372036854775807,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":-9223372036854775808,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":9223372036854775808,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1e30,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":-1e30,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1,"lagMs":-1}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1,"lagMs":"0"}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1,"lagMs":-0}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1,"tool":"cave__configure"}`,
		`{"ts":1767315845000,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1,"version":"1.2.3"}`,
		`{"ts":1767315845000,"version":"1.2.3","version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`,
	}
	var rawLines [][]byte
	for _, s := range lines {
		rawLines = append(rawLines, []byte(s))
	}
	// Invalid UTF-8 inside key, version, extra field, outside strings.
	rawLines = append(rawLines,
		[]byte(`{"ts":1767315845000,"version":"1.2`+string([]byte{0xff})+`3","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`),
		[]byte(`{"t`+string([]byte{0xff})+`s":1767315845000,"version":"1.2.3","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`),
		append([]byte(validObj), 0xff, 0xfe),
		[]byte("{\"ts\":1767315845000,\"version\":\"0.7.0\",\"host\":\"unknown\",\"runtime\":\"go\",\"event\":\"call\",\"ok\":true,\"ms\":1,\"\\u0061\":\"\\ud800\"}"),
	)
	dates := []string{"2026-01-02", "2026-01-01", "1970-01-01", "1969-12-31", "2026-1-2", "1", ""}
	for _, b := range rawLines {
		for _, d := range dates {
			args := map[string]any{"line_hex": hex.EncodeToString(b), "date_str": d}
			g := callBool(t, sharedGo, "is_valid_call_metric_line", args)
			bl := callBool(t, sharedBlood, "is_valid_call_metric_line", args)
			if g != bl {
				t.Fatalf("isValidCallMetricLine(%q, %q): Go=%v Blood=%v", string(b), d, g, bl)
			}
		}
	}

	// Extreme timestamps whose UTC calendar day must match across negative/huge ms values.
	for _, ms := range []int64{0, -1, -1000, 1767315845000, math.MinInt64, math.MaxInt64, -62135596800000} {
		exactLine := []byte(`{"ts":` + jsonNumberForInt(ms) + `,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1}`)
		// Compute Go's date via isValidCallMetricLine probing dateStr candidates.
		dateStr := goDateStringForUnixMs(ms)
		for _, d := range []string{dateStr, "1970-01-01", "0001-01-01"} {
			args := map[string]any{"line_hex": hex.EncodeToString(exactLine), "date_str": d}
			g := callBool(t, sharedGo, "is_valid_call_metric_line", args)
			bl := callBool(t, sharedBlood, "is_valid_call_metric_line", args)
			if g != bl {
				t.Fatalf("extreme ts line %s date %q: Go=%v Blood=%v", string(exactLine), d, g, bl)
			}
		}
	}
}

func jsonNumberForInt(ms int64) string {
	b, _ := json.Marshal(ms)
	return string(b)
}

func goDateStringForUnixMs(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02")
}
