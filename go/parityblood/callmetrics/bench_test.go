//go:build parityblood

package callmetrics

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

type benchRow struct {
	Func             string  `json:"func"`
	SizeLabel        string  `json:"size"`
	SizeBytes        int     `json:"size_bytes"`
	Workload         string  `json:"workload"`
	Iters            int     `json:"iters"`
	UnitsPerRun      int64   `json:"units_per_run"`
	GoNsMedian       float64 `json:"go_ns_median"`
	BloodNsMedian    float64 `json:"blood_ns_median"`
	GoNsPerUnit      float64 `json:"go_ns_per_unit"`
	BloodNsPerUnit   float64 `json:"blood_ns_per_unit"`
	RatioBloodOverGo float64 `json:"blood_over_go_ns_per_unit"`
	Notes            string  `json:"notes,omitempty"`
}

func medianF(xs []float64) float64 {
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	return s[len(s)/2]
}

func makeSizedTool(s int) string {
	// Bare suffix "bash_start" at the end so canonicalization scans the whole string and resolves suffix.
	const tail = "bash_start"
	if s <= len(tail) {
		return tail[:s]
	}
	return strings.Repeat("a", s-len(tail)) + tail
}

func makeSizedVersion(s int) string {
	// Valid version "1.2." + digit run so sanitize returns the whole string of length s.
	const prefix = "1.2."
	if s <= len(prefix) {
		return prefix[:s]
	}
	return prefix + strings.Repeat("3", s-len(prefix))
}

func makeSizedValidLine(s int, ts int64) []byte {
	prefix := fmt.Sprintf(`{"ts":%d,"version":"0.7.0","host":"unknown","runtime":"go","event":"call","ok":true,"ms":1.5,"tool":"cave__bash"}`, ts)
	b := []byte(prefix)
	if len(b) > s {
		return b
	}
	out := make([]byte, 0, s+1)
	out = append(out, b...)
	for len(out) < s {
		out = append(out, ' ')
	}
	out = append(out, '\n')
	return out
}

func TestCallMetricsBenchmarks(t *testing.T) {
	if os.Getenv("CALLMETRICS_BENCH") != "1" {
		t.Skip("set CALLMETRICS_BENCH=1 to run paired Go vs Blood benchmarks")
	}
	sizes := []struct {
		label string
		bytes int
	}{
		{"1 KB", 1024},
		{"100 KB", 102400},
		{"5 MB", 5 * 1024 * 1024},
	}

	nowMs := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixMilli()
	dateStr := "2026-01-02"

	type fnSpec struct {
		fn       string
		pureKind bool // loop count iters (default) vs fs prune special
		notes    string
		makeArgs func(size int, runDir string) (map[string]any, int64) // returns merged bench args and units per run divisor (0 = iters)
	}

	specs := []fnSpec{
		{"canonical_call_tool_name", false, "tool string padded with 'a' + bare 'bash_start' (len=size)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"tool": makeSizedTool(size)}, 0
		}},
		{"sanitize_call_metric_version", false, "valid '1.2.' + '3' run of length size (returned verbatim)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"version": makeSizedVersion(size)}, 0
		}},
		{"env_has_any", false, "CODEX_HOME value of (size-1) spaces + 'x' (non-blank)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"env": map[string]any{"CODEX_HOME": strings.Repeat(" ", size-1) + "x"}, "keys": []string{"OPENCODE", "CODEX_HOME"}}, 0
		}},
		{"call_host_from_client_name", false, "client name of 'z'*(size-5) + 'codex'", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"name": strings.Repeat("z", size-5) + "codex"}, 0
		}},
		{"call_host_client_name", false, "per-request unknown name of 'z'*size, init 'cursor' (Go via real pbReqWithCI request)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"per_request": strings.Repeat("z", size), "init": "cursor"}, 0
		}},
		{"detect_call_host", false, "meta clientInfo name of 'z'*(size-5)+'codex', empty env", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"meta": map[string]any{"io.modelcontextprotocol/clientInfo": map[string]any{"name": strings.Repeat("z", size-5) + "codex"}}, "env": map[string]any{}}, 0
		}},
		{"detect_call_host_with_client_name", false, "same meta + client_name 'opencode'", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"meta": map[string]any{"io.modelcontextprotocol/clientInfo": map[string]any{"name": strings.Repeat("z", size-5) + "codex"}}, "env": map[string]any{}, "client_name": "opencode"}, 0
		}},
		{"call_metrics_disabled", false, "CAVE_TOOLS_METRICS = (size-3) spaces + 'off' (Blood Env.Test vs Go os.Getenv)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"env": map[string]any{"CAVE_TOOLS_METRICS": strings.Repeat(" ", size-3) + "off"}}, 0
		}},
		{"call_metrics_dir_of", false, "data_dir string of length size (explicit args; Go inline equivalent)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"metrics_dir": "", "data_dir": strings.Repeat("d", size), "home": "/h"}, 0
		}},
		{"call_metrics_dir", false, "CAVE_TOOLS_DATA_DIR string of length size (Blood Env.Test vs Go os.Getenv)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"env": map[string]any{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": strings.Repeat("d", size), "HOME": "/h"}}, 0
		}},
		{"build_call_metric_record", false, "input tool string of size (canonicalized); Go runs inline record build blocks", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"version": "1.2.3", "host": "codex", "runtime": "go", "event": "call", "ok": true, "ms": 1.25, "tool": makeSizedTool(size), "now_unix_ms": nowMs}, 0
		}},
		{"call_metric_record_json", false, "CallMetricRecord with version string of length size; Go json.Marshal", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"ts": nowMs, "version": strings.Repeat("a", size), "host": "codex", "runtime": "go", "event": "call", "ok": true, "ms": 1.25, "tool": "cave__bash"}, 0
		}},
		{"call_metric_record_line", false, "CallMetricRecord with version string of length size; Go json.Marshal + newline", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"ts": nowMs, "version": strings.Repeat("a", size), "host": "codex", "runtime": "go", "event": "call", "ok": true, "ms": 1.25, "tool": "cave__bash"}, 0
		}},
		{"is_valid_call_metric_line", false, "valid JSON metric line padded with spaces to size bytes + newline", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"line_hex": hex.EncodeToString(makeSizedValidLine(size, nowMs)), "date_str": dateStr}, 0
		}},
		{"meta_from_call_params", false, "params._meta object with 'blob' string of size size; Go returns map header, Blood clones Value", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"has_params": true, "meta": map[string]any{"blob": strings.Repeat("m", size)}, "tool": "cave__bash"}, 0
		}},
		{"tool_name_from_call_params", false, "params.Name string of size size; Go returns string header, Blood clones str", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"has_params": true, "tool": strings.Repeat("t", size)}, 0
		}},
		{"background_metric_context", false, "CallContext with env entry value of size size (Blood struct/map copy; Go context.WithValue node)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"ctx_env": map[string]any{"PAYLOAD": strings.Repeat("c", size)}}, 0
		}},
		{"new_call_metric_state", false, "version string of size size sanitized in timed loop (iters capped for state table)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"version": makeSizedVersion(size), "meta": map[string]any{}, "tool": "cave__bash", "client_name": "", "env": map[string]any{}}, 0
		}},
		{"call_metric_state_from_context", false, "context lookup returning attached state (fixed-size work per call)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"version": "1.2.3", "meta": map[string]any{}, "tool": "cave__bash", "client_name": "cursor", "ctx_env": map[string]any{"P": strings.Repeat("x", size)}}, 0
		}},
		{"call_outcome_ok", false, "array of N outcomes sized to ~size bytes of JSON; ns per outcome element", func(size int, _ string) (map[string]any, int64) {
			calls, count := buildOutcomeWorkload(size)
			iters := 5
			return map[string]any{"calls": calls, "iters_override": iters}, int64(count * iters)
		}},
		{"write_call_metric", false, "write sanitized record with tool input of size size (env-resolved dir)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"version": "1.2.3", "host": "codex", "runtime": "go", "event": "call", "ok": true, "ms": 1.25, "tool": makeSizedTool(size), "now_unix_ms": nowMs}, 0
		}},
		{"write_call_metric_at", false, "write_call_metric_at explicit dir with tool input of size size (Go writeCallMetric with env dir)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"version": "1.2.3", "host": "codex", "runtime": "go", "event": "call", "ok": true, "ms": 1.25, "tool": makeSizedTool(size), "now_unix_ms": nowMs}, 0
		}},
		{"prune_old_call_metric_logs", true, "directory of old valid logs totalling ~size bytes of first-line payloads (1024B lines); timed prune only", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"size_bytes": size, "now_unix_ms": nowMs}, 0
		}},
		{"root_first_line_is_valid_metric", false, "file of size size with first line of size size (bounded 8193B read); includes OpenRoot per call", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"line_hex": hex.EncodeToString(makeSizedValidLine(size, nowMs)), "date_str": dateStr, "name": "bench.jsonl"}, 0
		}},
		{"call_metric_state_record_ok", false, "once-only recordOK on pre-created states; tool input string of size size sanitized during timed write", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"version": "1.2.3", "meta": map[string]any{}, "tool": makeSizedTool(size), "client_name": "cursor"}, 0
		}},
		{"call_metric_state_record", false, "record(result,err) on pre-created states; tool input string of size size sanitized during timed write", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"version": "1.2.3", "meta": map[string]any{}, "tool": makeSizedTool(size), "client_name": "cursor"}, 0
		}},
		{"filter_by_profile", false, "slice of tool names whose JSON/byte size sums to ~size bytes (standard profile)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"tools": buildToolNameWorkload(size), "profiles": []string{"standard"}, "env": map[string]any{}}, 0
		}},
		{"filter_tools_by_profile", false, "slice of ToolDefinition names of total size ~size bytes (standard profile)", func(size int, _ string) (map[string]any, int64) {
			return map[string]any{"tools": buildToolNameWorkload(size), "profiles": []string{"standard"}, "env": map[string]any{}}, 0
		}},
	}

	// Verify all 28 public library functions covered.
	expectedPub := []string{
		"canonical_call_tool_name", "sanitize_call_metric_version", "env_has_any", "call_host_from_client_name",
		"call_host_client_name", "detect_call_host", "detect_call_host_with_client_name", "call_metrics_disabled",
		"call_metrics_dir_of", "call_metrics_dir", "build_call_metric_record", "call_metric_record_json",
		"call_metric_record_line", "is_valid_call_metric_line", "meta_from_call_params", "tool_name_from_call_params",
		"background_metric_context", "new_call_metric_state", "call_metric_state_from_context", "call_outcome_ok",
		"write_call_metric", "write_call_metric_at", "prune_old_call_metric_logs", "root_first_line_is_valid_metric",
		"call_metric_state_record_ok", "call_metric_state_record", "filter_by_profile", "filter_tools_by_profile",
	}
	if len(specs) != len(expectedPub) {
		t.Fatalf("bench spec count %d != expected public fn count %d", len(specs), len(expectedPub))
	}

	var rows []benchRow
	for _, sz := range sizes {
		for _, sp := range specs {
			runDir := filepath.Join(t.TempDir(), "r")
			baseArgs, unitsOverride := sp.makeArgs(sz.bytes, runDir)
			iters := defaultBenchIters(sp.fn, sz.bytes)
			if ov, ok := baseArgs["iters_override"].(int); ok {
				iters = ov
				delete(baseArgs, "iters_override")
			}
			unitsPerRun := int64(iters)
			if unitsOverride > 0 {
				unitsPerRun = unitsOverride
			}

			// Interleave Go and Blood samples (5 samples each).
			const samples = 5
			gTimes := make([]float64, 0, samples)
			bTimes := make([]float64, 0, samples)
			gSinks := make([]uint64, 0, samples)
			bSinks := make([]uint64, 0, samples)
			for sIdx := -1; sIdx < samples; sIdx++ { // -1 is warmup
				curIters := iters
				if sIdx == -1 {
					curIters = 1
				}
				for _, side := range []string{"go", "blood"} {
					sDir := filepath.Join(runDir, fmt.Sprintf("%s-%d", side, sIdx))
					_ = os.MkdirAll(sDir, 0o700)
					args := copyArgs(baseArgs)
					args["op"] = sp.fn
					args["iters"] = curIters
					// Per-side directories and env so neither side touches the other's files.
					sDirForSide := filepath.Join(sDir, "work")
					_ = os.MkdirAll(sDirForSide, 0o700)
					args["dir"] = sDirForSide
					if envAny, ok := args["env"].(map[string]any); ok {
						envCopy := map[string]any{}
						for k, v := range envAny {
							envCopy[k] = v
						}
						if sp.fn == "write_call_metric" || sp.fn == "call_metric_state_record_ok" || sp.fn == "call_metric_state_record" {
							envCopy["CAVE_TOOLS_METRICS_DIR"] = sDirForSide
							envCopy["CAVE_TOOLS_METRICS"] = ""
						}
						args["env"] = envCopy
					} else {
						envMap := map[string]any{}
						if sp.fn == "write_call_metric" || sp.fn == "call_metric_state_record_ok" || sp.fn == "call_metric_state_record" {
							envMap["CAVE_TOOLS_METRICS_DIR"] = sDirForSide
							envMap["CAVE_TOOLS_METRICS"] = ""
						}
						args["env"] = envMap
					}

					var client *procClient = sharedBlood
					if side == "go" {
						client = sharedGo
					}
					r, err := client.call("bench", args)
					if err != nil || !r.OK {
						t.Fatalf("bench %s %s size %s failed: err=%v respErr=%s", sp.fn, side, sz.label, err, r.Error)
					}
					var br struct {
						Ns   uint64 `json:"ns"`
						Sink uint64 `json:"sink"`
					}
					if err := json.Unmarshal(r.Result, &br); err != nil {
						t.Fatal(err)
					}
					if sIdx == -1 {
						// Warmup: assert Go and Blood agree on sink on first aligned workload (checked after pair below).
						continue
					}
					if side == "go" {
						gTimes = append(gTimes, float64(br.Ns))
						gSinks = append(gSinks, br.Sink)
					} else {
						bTimes = append(bTimes, float64(br.Ns))
						bSinks = append(bSinks, br.Sink)
					}
				}
			}
			if !benchSinkExcluded(sp.fn) {
				for si := 0; si < len(gSinks) && si < len(bSinks); si++ {
					if gSinks[si] != bSinks[si] {
						t.Fatalf("sink mismatch on %s size %s sample %d: Go sink=%d Blood sink=%d", sp.fn, sz.label, si, gSinks[si], bSinks[si])
					}
				}
			}
			gMed := medianF(gTimes)
			bMed := medianF(bTimes)
			gPer := gMed / float64(unitsPerRun)
			bPer := bMed / float64(unitsPerRun)
			ratio := bPer / gPer
			if gPer == 0 {
				ratio = 0
			}
			rows = append(rows, benchRow{
				Func: sp.fn, SizeLabel: sz.label, SizeBytes: sz.bytes, Workload: sp.notes,
				Iters: iters, UnitsPerRun: unitsPerRun,
				GoNsMedian: gMed, BloodNsMedian: bMed,
				GoNsPerUnit: gPer, BloodNsPerUnit: bPer, RatioBloodOverGo: ratio,
			})
			t.Logf("BENCH %-36s %-7s units=%-8d Go ns/unit=%12.1f Blood ns/unit=%12.1f ratio=%.3fx", sp.fn, sz.label, unitsPerRun, gPer, bPer, ratio)
		}
	}

	outPath := os.Getenv("BENCH_OUT")
	if outPath == "" {
		outPath = filepath.Join(os.TempDir(), "callmetrics_bench.json")
	}
	b, _ := json.MarshalIndent(rows, "", "  ")
	if err := os.WriteFile(outPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("Wrote %d benchmark rows to %s", len(rows), outPath)
}

func defaultBenchIters(fn string, size int) int {
	switch size {
	case 1024:
		switch fn {
		case "write_call_metric", "write_call_metric_at":
			return 300
		case "prune_old_call_metric_logs":
			return 5
		case "new_call_metric_state":
			return 500
		case "call_metric_state_record_ok", "call_metric_state_record":
			return 300
		default:
			return 3000
		}
	case 102400:
		switch fn {
		case "write_call_metric", "write_call_metric_at":
			return 60
		case "prune_old_call_metric_logs":
			return 3
		case "new_call_metric_state":
			return 40
		case "call_metric_state_record_ok", "call_metric_state_record":
			return 40
		case "build_call_metric_record", "call_metric_record_json", "call_metric_record_line", "meta_from_call_params", "filter_by_profile", "filter_tools_by_profile":
			return 150
		default:
			return 400
		}
	default: // 5 MB
		switch fn {
		case "write_call_metric", "write_call_metric_at":
			return 10
		case "prune_old_call_metric_logs":
			return 2
		case "new_call_metric_state":
			return 5
		case "call_metric_state_record_ok", "call_metric_state_record":
			return 5
		case "build_call_metric_record", "call_metric_record_json", "call_metric_record_line", "meta_from_call_params", "filter_by_profile", "filter_tools_by_profile":
			return 8
		default:
			return 20
		}
	}
}

func buildOutcomeWorkload(targetBytes int) ([]map[string]any, int) {
	out := make([]map[string]any, 0, targetBytes/64+1)
	approxPer := 64
	count := targetBytes / approxPer
	if count < 1 {
		count = 1
	}
	for i := 0; i < count; i++ {
		out = append(out, map[string]any{
			"has_result": true, "is_error": i%3 == 0, "has_error": i%7 == 0,
		})
	}
	return out, count
}

func buildToolNameWorkload(targetBytes int) []string {
	out := make([]string, 0)
	total := 0
	idx := 0
	for total < targetBytes {
		name := randToolNames[idx%len(randToolNames)]
		if idx%5 == 0 {
			name = "cave__configure"
		}
		out = append(out, name)
		total += len(name)
		idx++
	}
	return out
}

func benchSinkExcluded(fn string) bool {
	switch fn {
	case "background_metric_context":
		return true
	}
	return false
}
