//go:build parityblood

package dispatchparity

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"testing"
)

func exactJSONPad(prefix, suffix string, target int) string {
	fill := target - len(prefix) - len(suffix)
	if fill < 0 {
		fill = 0
	}
	return prefix + strings.Repeat("x", fill) + suffix
}

func lineTextOf(target int) string {
	unit := "benchmark line content with é and 0123456789 repeated text\n"
	reps := target/len(unit) + 1
	s := strings.Repeat(unit, reps)
	return s[:target]
}

type benchSpec struct {
	kind     string
	name     string
	build    func(size int, cwd string) map[string]any
	itersFor func(size int) uint64
}

func medianFloat(vals []float64) float64 {
	s := append([]float64(nil), vals...)
	sort.Float64s(s)
	return s[len(s)/2]
}

func TestBenchmarksPublicFunctionsVsGo(t *testing.T) {
	cwd := t.TempDir()
	// Create 1KB/100KB/5MB files for call_tool(cave__read) benchmark.
	sizes := []int{1024, 102400, 5242880}
	for _, sz := range sizes {
		_ = os.WriteFile(fmt.Sprintf("%s/file-%d.bin.txt", cwd, sz), []byte(lineTextOf(sz)), 0o600)
	}
	p := newPair(t, cwd, nil)

	mkPartial := func() map[string]any {
		return map[string]any{
			"session_id": "bench-s", "cwd": cwd,
			"env": map[string]any{"PATH": "<PATH>", "CAVE_TOOLS_DAEMON": "0"},
		}
	}
	specs := []benchSpec{
		{"is_tool_name", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"text": "", "args": map[string]any{}, "name": "cave__unknown_" + strings.Repeat("x", size)}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 20
			}
			if size > 10000 {
				return 100
			}
			return 200
		}},
		{"load_tool", "cave__nope", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{}, "name": "cave__unknown_" + strings.Repeat("x", size)}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 20
			}
			if size > 10000 {
				return 100
			}
			return 200
		}},
		{"tool_definition_for", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{}, "name": "cave__read"}
		}, func(size int) uint64 { return 1000 }},
		{"all_tools", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{}, "name": "cave__read"}
		}, func(size int) uint64 { return 200 }},
		{"tool_names", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{}, "name": "cave__read"}
		}, func(size int) uint64 { return 2000 }},
		{"listed_tools", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"text": strings.Repeat(" ", size/2) + "full" + strings.Repeat(" ", size/2), "args": map[string]any{}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 20
			}
			if size > 10000 {
				return 50
			}
			return 200
		}},
		{"list_tools_for_request", "cave__read", func(size int, cwd string) map[string]any {
			pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": strings.Repeat(" ", size/2) + "full" + strings.Repeat(" ", size/2)})
			return map[string]any{"args": map[string]any{}, "process_env": pe}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 20
			}
			if size > 10000 {
				return 50
			}
			return 200
		}},
		{"normalize_paths", "cave__edit", func(size int, cwd string) map[string]any {
			obj := map[string]any{
				"file_path": strings.Repeat("p", size/2),
				"edits": []any{
					map[string]any{"file_path": "rel/a.txt", "old_string": strings.Repeat("o", size/4), "new_string": strings.Repeat("n", size/4)},
				},
			}
			return map[string]any{"args": obj}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 5
			}
			if size > 10000 {
				return 30
			}
			return 100
		}},
		{"absolutize", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"text": strings.Repeat("ab/", size/3) + "c.txt"}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 20
			}
			if size > 10000 {
				return 100
			}
			return 200
		}},
		{"clone_map", "cave__edit", func(size int, cwd string) map[string]any {
			obj := map[string]any{"file_path": "rel/a.txt", "payload": strings.Repeat("z", size)}
			return map[string]any{"args": obj}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 5
			}
			if size > 10000 {
				return 30
			}
			return 100
		}},
		{"schema_property_names", "cave__read", func(size int, cwd string) map[string]any {
			s := exactJSONPad(`{"type":"object","properties":{"file_path":{"description":"`, `"}}}`, size)
			return map[string]any{"text": s, "args": map[string]any{}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 5
			}
			if size > 10000 {
				return 30
			}
			return 100
		}},
		{"resolve_call_context", "cave__read", func(size int, cwd string) map[string]any {
			env := map[string]any{}
			chunk := size / 20
			if chunk < 8 {
				chunk = 8
			}
			for i := 0; i < 20; i++ {
				env[fmt.Sprintf("K%02d", i)] = strings.Repeat("v", chunk)
			}
			return map[string]any{"partial": map[string]any{"cwd": cwd, "env": env}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 50
			}
			if size > 10000 {
				return 200
			}
			return 500
		}},
		{"js_string", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": strings.Repeat("a", size)}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 20
			}
			if size > 10000 {
				return 100
			}
			return 200
		}},
		{"js_number_string", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{}, "size": size}
		}, func(size int) uint64 { return 10000 }},
		{"process_cwd", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{}}
		}, func(size int) uint64 { return 10000 }},
		{"init_dispatch", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{}}
		}, func(size int) uint64 { return 2000 }},
		{"session_id_from_meta", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{"sessionID": strings.Repeat("s", size)}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 1000
			}
			if size > 10000 {
				return 5000
			}
			return 20000
		}},
		{"progress_token_from_call_params", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{"_meta": map[string]any{"progressToken": strings.Repeat("t", size)}}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 1000
			}
			if size > 10000 {
				return 5000
			}
			return 20000
		}},
		{"uses_modern_protocol", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28" + strings.Repeat("x", size)}}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 5000
			}
			return 100000
		}},
		{"raw_json_clean_for_daemon", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"text": exactJSONPad(`{"pad":"`, `","n":12}`, size)}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 100
			}
			if size > 10000 {
				return 300
			}
			return 1000
		}},
		{"zod_arguments_error", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"text": strings.Repeat("a", size)}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 50
			}
			if size > 10000 {
				return 200
			}
			return 1000
		}},
		{"decode_call_arguments_detailed", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"text": exactJSONPad(`{"pad":"`, `","file_path":"rel.txt"}`, size)}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 5
			}
			if size > 10000 {
				return 30
			}
			return 100
		}},
		{"tool_call_result_json", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.Repeat("t", size)}}}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 30
			}
			if size > 10000 {
				return 150
			}
			return 500
		}},
		{"tool_call_result", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.Repeat("t", size)}}}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 30
			}
			if size > 10000 {
				return 150
			}
			return 500
		}},
		{"call_tool", "cave__compress", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{"text": lineTextOf(size), "structured": false, "action": "compress"}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 3
			}
			if size > 10000 {
				return 5
			}
			return 20
		}},
		{"decode_call_arguments", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"text": exactJSONPad(`{"pad":"`, `","file_path":"rel.txt"}`, size)}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 5
			}
			if size > 10000 {
				return 30
			}
			return 100
		}},
		{"wire_json", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.Repeat("t", size)}}}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 30
			}
			if size > 10000 {
				return 150
			}
			return 500
		}},
		{"call_tool_with_env_state", "cave__compress", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{"text": lineTextOf(size), "structured": false, "action": "compress"}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 3
			}
			if size > 10000 {
				return 5
			}
			return 20
		}},
		{"call_tool_go", "cave__compress", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{"text": lineTextOf(size), "structured": false, "action": "compress"}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 3
			}
			if size > 10000 {
				return 5
			}
			return 20
		}},
		{"call_tool_default", "cave__compress", func(size int, cwd string) map[string]any {
			return map[string]any{"args": map[string]any{"text": lineTextOf(size), "structured": false, "action": "compress"}}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 3
			}
			if size > 10000 {
				return 5
			}
			return 20
		}},
		{"call_tool_read_file", "cave__read", func(size int, cwd string) map[string]any {
			return map[string]any{"kind": "call_tool", "args": map[string]any{"file_path": fmt.Sprintf("file-%d.bin.txt", size), "force": true}, "name": "cave__read"}
		}, func(size int) uint64 {
			if size > 1000000 {
				return 5
			}
			if size > 10000 {
				return 10
			}
			return 30
		}},
	}

	type benchRow struct {
		Kind         string    `json:"kind"`
		SizeLabel    string    `json:"size_label"`
		SizeBytes    int       `json:"size_bytes"`
		Itters       uint64    `json:"iters"`
		GoNsOp       float64   `json:"go_ns_per_op"`
		BloodNsOp    float64   `json:"blood_ns_per_op"`
		Ratio        float64   `json:"ratio_blood_over_go"`
		GoSamples    []float64 `json:"go_samples_ns"`
		BloodSamples []float64 `json:"blood_samples_ns"`
	}

	sizeLabels := map[int]string{1024: "1KB", 102400: "100KB", 5242880: "5MB"}
	var rows []benchRow

	runPairSample := func(spec benchSpec, size int, iters uint64) (float64, float64, string) {
		parts := spec.build(size, cwd)
		obj := parts["args"]
		text := strVal(parts, "text")
		name := spec.name
		if nv, ok := parts["name"].(string); ok {
			name = nv
		}
		partial := parts["partial"]
		if partial == nil {
			partial = mkPartial()
		}
		pe := parts["process_env"]
		if pe == nil {
			pe = standardProcessEnv(nil)
		}
		kind := spec.kind
		if k2, ok := parts["kind"].(string); ok {
			kind = k2
		}
		szForFn := size
		if sv, ok := parts["size"].(int); ok {
			szForFn = sv
		}
		bargs := map[string]any{
			"kind": kind, "text": text, "size": szForFn, "iters": iters,
			"name": name, "args": obj, "partial": partial, "process_env": pe,
		}
		gLine, err := p.goP.call("bench", substituteTokens(deepCopyMap(bargs), p.goEnv).(map[string]any))
		if err != nil {
			t.Fatalf("bench go %s size %d: %v", spec.kind, size, err)
		}
		bLine, err := p.bloodP.call("bench", substituteTokens(deepCopyMap(bargs), p.bloodEnv).(map[string]any))
		if err != nil {
			t.Fatalf("bench blood %s size %d: %v", spec.kind, size, err)
		}
		var gr, br struct {
			Result struct {
				TotalNS   uint64 `json:"total_ns"`
				InputHash string `json:"input_hash"`
				Iters     uint64 `json:"iters"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(gLine), &gr); err != nil || gr.Result.Iters == 0 {
			t.Fatalf("parse go bench result: %v (%s)", err, truncStr(gLine, 500))
		}
		if err := json.Unmarshal([]byte(bLine), &br); err != nil || br.Result.Iters == 0 {
			t.Fatalf("parse blood bench result: %v", err)
		}
		if gr.Result.InputHash != br.Result.InputHash {
			t.Fatalf("bench input hash mismatch for %s size %d: go=%s blood=%s", spec.kind, size, gr.Result.InputHash, br.Result.InputHash)
		}
		return float64(gr.Result.TotalNS) / float64(gr.Result.Iters), float64(br.Result.TotalNS) / float64(br.Result.Iters), gr.Result.InputHash
	}

	for _, spec := range specs {
		for _, sz := range sizes {
			iters := spec.itersFor(sz)
			// Warmup on both sides (compile cached regexes, open stats DB, etc.).
			runPairSample(spec, sz, 1)
			gSamples := make([]float64, 5)
			bSamples := make([]float64, 5)
			for r := 0; r < 5; r++ {
				g, b, _ := runPairSample(spec, sz, iters)
				gSamples[r] = g
				bSamples[r] = b
			}
			gMed := medianFloat(gSamples)
			bMed := medianFloat(bSamples)
			ratio := 0.0
			if gMed > 0 {
				ratio = bMed / gMed
			}
			gsR := make([]float64, len(gSamples))
			bsR := make([]float64, len(bSamples))
			for i := range gSamples {
				gsR[i] = math.Round(gSamples[i]*100) / 100
				bsR[i] = math.Round(bSamples[i]*100) / 100
			}
			rows = append(rows, benchRow{
				Kind: spec.kind, SizeLabel: sizeLabels[sz], SizeBytes: sz, Itters: iters,
				GoNsOp: math.Round(gMed*100) / 100, BloodNsOp: math.Round(bMed*100) / 100, Ratio: math.Round(ratio*100) / 100,
				GoSamples: gsR, BloodSamples: bsR,
			})
			t.Logf("BENCH|%-30s|%6s|%8d|%12.0f|%12.0f|%7.2f", spec.kind, sizeLabels[sz], iters, gMed, bMed, ratio)
		}
	}
	out, _ := json.MarshalIndent(rows, "", "  ")
	_ = os.WriteFile("/tmp/opencode/bench_results.json", out, 0o644)
}
