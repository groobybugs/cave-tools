//go:build parityblood

package perfparity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/tools/applypatch"
	"github.com/groobybugs/cave-tools/go/internal/tools/bash"
	"github.com/groobybugs/cave-tools/go/internal/tools/edit"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

var benchSink int64

type benchRow struct {
	name        string
	size        string
	iters       int
	goMedianNs  float64
	goP95Ns     float64
	blMedianNs  float64
	blP95Ns     float64
	ratio       float64
	extraNs     float64
	bloodPeakKB int64
	goPeakKB    int64
}

func envInt(name string, fallback int) int {
	if v := os.Getenv(name); v != "" {
		n, err := strconv.Atoi(v)
		if err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func nearestRankP95(samples []float64) float64 {
	s := append([]float64(nil), samples...)
	sort.Float64s(s)
	idx := int(float64(len(s))*0.95 + 0.999999)
	if idx < 1 {
		idx = 1
	}
	if idx > len(s) {
		idx = len(s)
	}
	return s[idx-1]
}

func median(samples []float64) float64 {
	s := append([]float64(nil), samples...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

func readVmHWMKB(pid int) int64 {
	path := "/proc/self/status"
	if pid > 0 {
		path = fmt.Sprintf("/proc/%d/status", pid)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return -1
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				n, _ := strconv.ParseInt(fields[1], 10, 64)
				return n
			}
		}
	}
	return -1
}

func loadAvg() string {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "?"
	}
	fields := strings.Fields(string(b))
	if len(fields) >= 3 {
		return strings.Join(fields[:3], " ")
	}
	return strings.TrimSpace(string(b))
}

type pureCase struct {
	name     string
	benchFn  string
	payload  string
	extraArg string
	goOp     func(iters int, payload, extraArg string) int64
}

func measurePurePair(t *testing.T, samples int, c pureCase) benchRow {
	t.Helper()
	session := startProbeSession(t)
	ctx := ctxWithEnv(map[string]string{})
	// Calibrate one iteration for each side and pick the iteration count so a
	// sample spends roughly 20-40ms without exploding on 5 MB inputs.
	goOne := c.goOp(1, c.payload, c.extraArg)
	req := map[string]any{
		"f": "bench", "bench_fn": c.benchFn, "s1": c.payload, "s2": c.extraArg, "i1": 1,
	}
	reply := session.call(t, req)
	var pilot struct {
		NS   int64 `json:"ns"`
		Sink int64 `json:"sink"`
	}
	if err := json.Unmarshal(reply.Value, &pilot); err != nil {
		t.Fatalf("%s pilot: %v", c.name, err)
	}
	worst := goOne
	if pilot.NS > worst {
		worst = pilot.NS
	}
	iters := 1
	if worst > 0 {
		targetNs := int64(25 * time.Millisecond)
		iters = int(targetNs / worst)
		if iters < 1 {
			iters = 1
		}
	}
	if iters > 2000 {
		iters = 2000
	}
	if c.benchFn == "apply_budget_save" || c.benchFn == "save_pending_stats" {
		if iters > 20 {
			iters = 20
		}
	}
	req["i1"] = iters
	// Warm up both sides outside the sample list.
	session.call(t, req)
	c.goOp(iters, c.payload, c.extraArg)

	goSamples := make([]float64, 0, samples)
	blSamples := make([]float64, 0, samples)
	for i := 0; i < samples; i++ {
		bloodFirst := i%2 == 0
		runBlood := func() {
			reply := session.call(t, req)
			var v struct {
				NS   int64 `json:"ns"`
				Sink int64 `json:"sink"`
			}
			if err := json.Unmarshal(reply.Value, &v); err != nil {
				t.Fatalf("%s blood bench decode: %v", c.name, err)
			}
			benchSink += v.Sink
			blSamples = append(blSamples, float64(v.NS)/float64(iters))
		}
		runGo := func() {
			start := time.Now()
			benchSink += c.goOp(iters, c.payload, c.extraArg)
			goSamples = append(goSamples, float64(time.Since(start).Nanoseconds())/float64(iters))
		}
		if bloodFirst {
			runBlood()
			runGo()
		} else {
			runGo()
			runBlood()
		}
	}
	_ = ctx
	row := benchRow{
		name:        c.name,
		size:        humanSize(len(c.payload)),
		iters:       iters,
		goMedianNs:  median(goSamples),
		goP95Ns:     nearestRankP95(goSamples),
		blMedianNs:  median(blSamples),
		blP95Ns:     nearestRankP95(blSamples),
		bloodPeakKB: readVmHWMKB(session.cmd.Process.Pid),
		goPeakKB:    readVmHWMKB(0),
	}
	row.ratio = row.blMedianNs / row.goMedianNs
	row.extraNs = row.blMedianNs - row.goMedianNs
	return row
}

func humanSize(n int) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%dMB", n/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%dKB", n/1024)
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func goPureOp(benchFn string, iters int, payload, extraArg string, ctx context.Context) int64 {
	var sink int64
	switch benchFn {
	case "redact_secrets":
		for i := 0; i < iters; i++ {
			sink += int64(len(compression.RedactSecrets(payload)))
		}
	case "aggressive_compress":
		for i := 0; i < iters; i++ {
			sink += int64(len(compression.AggressiveCompress(payload, extraArg)))
		}
	case "extract_signatures":
		for i := 0; i < iters; i++ {
			sink += int64(len(compression.ExtractSignatures(payload, extraArg)))
		}
	case "format_signatures":
		for i := 0; i < iters; i++ {
			sink += int64(len(compression.FormatSignatures(payload, extraArg)))
		}
	case "apply_budget":
		for i := 0; i < iters; i++ {
			sink += int64(len(compression.ApplyBudget(ctx, payload, extraArg)))
		}
	case "apply_budget_save":
		for i := 0; i < iters; i++ {
			sink += int64(len(compression.ApplyBudget(ctx, payload, extraArg)))
		}
	case "extract_structured_data":
		for i := 0; i < iters; i++ {
			sink += int64(len(compression.ExtractStructuredData(payload, extraArg)))
		}
	case "compress_structured_semantic":
		for i := 0; i < iters; i++ {
			text, ok := compression.CompressStructuredSemantic(ctx, payload, extraArg)
			sink += int64(len(text))
			if ok {
				sink++
			}
		}
	case "filter_shell_output":
		for i := 0; i < iters; i++ {
			out := bash.FilterShellOutput(ctx, bash.ShellOutput{Command: extraArg, Stdout: payload})
			sink += int64(len(out.Stdout) + len(out.Stderr))
		}
	case "compress_with_codebook":
		for i := 0; i < iters; i++ {
			text, legend, refs := compression.CompressWithCodebook(payload)
			sink += int64(len(text) + len(legend) + len(refs))
		}
	case "save_pending_stats":
		for i := 0; i < iters; i++ {
			_ = compression.RedactSecrets("")
			sink++
		}
	default:
		panic("unknown bench fn " + benchFn)
	}
	return sink
}

type toolBenchArgs struct {
	tool     string
	dir      string
	filePath string
	original string
	argsMap  map[string]any
	argsJSON string
	handler  types.ToolDefinition
}

func measureToolPair(t *testing.T, samples int, b toolBenchArgs) benchRow {
	t.Helper()
	session := startProbeSession(t)
	env := map[string]string{
		"HOME":                os.Getenv("HOME"),
		"CAVE_TOOLS_DATA_DIR": os.Getenv("CAVE_TOOLS_DATA_DIR"),
		"CLAUDE_CONFIG_DIR":   os.Getenv("CLAUDE_CONFIG_DIR"),
		"CAVE_TOOLS_DAEMON":   "0",
	}
	ctx := toolCtx(b.dir, env)
	writeOriginal := func() {
		if err := os.WriteFile(b.filePath, []byte(b.original), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	req := map[string]any{
		"f": "bench_tool", "tool": b.tool, "s1": b.argsJSON, "s3": b.dir,
	}
	type toolReply struct {
		NS     int64           `json:"ns"`
		Result json.RawMessage `json:"result"`
	}
	runBlood := func() (int64, json.RawMessage) {
		writeOriginal()
		reply := session.call(t, req)
		var v toolReply
		if err := json.Unmarshal(reply.Value, &v); err != nil {
			t.Fatalf("%s blood tool bench decode: %v", b.tool, err)
		}
		return v.NS, v.Result
	}
	runGo := func() (int64, json.RawMessage) {
		writeOriginal()
		start := time.Now()
		result, err := b.handler.Handler(ctx, b.argsMap)
		ns := time.Since(start).Nanoseconds()
		if err != nil {
			t.Fatalf("%s go tool handler: %v", b.tool, err)
		}
		raw, _ := json.Marshal(result)
		return ns, raw
	}
	// Warm up and verify both produce the same file and result.
	_, blResult := runBlood()
	blFile, _ := os.ReadFile(b.filePath)
	_, goResult := runGo()
	goFile, _ := os.ReadFile(b.filePath)
	if string(blFile) != string(goFile) {
		t.Fatalf("%s warmup file mismatch: go=%d bytes blood=%d bytes", b.tool, len(goFile), len(blFile))
	}
	if !reflectJSONEqual(t, blResult, goResult) {
		t.Fatalf("%s warmup result mismatch\n blood: %s\n   go: %s", b.tool, truncateBytes(blResult, 500), truncateBytes(goResult, 500))
	}
	goSamples := make([]float64, 0, samples)
	blSamples := make([]float64, 0, samples)
	for i := 0; i < samples; i++ {
		if i%2 == 0 {
			ns, _ := runBlood()
			blSamples = append(blSamples, float64(ns))
			ns, _ = runGo()
			goSamples = append(goSamples, float64(ns))
		} else {
			ns, _ := runGo()
			goSamples = append(goSamples, float64(ns))
			ns, _ = runBlood()
			blSamples = append(blSamples, float64(ns))
		}
	}
	// Restore original so callers can inspect.
	writeOriginal()
	row := benchRow{
		name:        b.tool,
		size:        humanSize(len(b.original)),
		iters:       1,
		goMedianNs:  median(goSamples),
		goP95Ns:     nearestRankP95(goSamples),
		blMedianNs:  median(blSamples),
		blP95Ns:     nearestRankP95(blSamples),
		bloodPeakKB: readVmHWMKB(session.cmd.Process.Pid),
		goPeakKB:    readVmHWMKB(0),
	}
	row.ratio = row.blMedianNs / row.goMedianNs
	row.extraNs = row.blMedianNs - row.goMedianNs
	return row
}

func reflectJSONEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	va := decodeJSON(t, a)
	vb := decodeJSON(t, b)
	return reflect.DeepEqual(va, vb)
}

func logRow(t *testing.T, r benchRow) {
	t.Helper()
	t.Logf("BENCH|%s|%s|iters=%d|go_med_ns=%.0f|go_p95_ns=%.0f|blood_med_ns=%.0f|blood_p95_ns=%.0f|ratio=%.2fx|extra_ns=%.0f|blood_peak_kb=%d|go_peak_kb=%d",
		r.name, r.size, r.iters, r.goMedianNs, r.goP95Ns, r.blMedianNs, r.blP95Ns, r.ratio, r.extraNs, r.bloodPeakKB, r.goPeakKB)
}

func TestPairedBenchmarks(t *testing.T) {
	if os.Getenv("RUN_PERF_BENCH") == "" {
		t.Skip("set RUN_PERF_BENCH=1 to run the paired Blood-vs-Go benchmarks")
	}
	samples := envInt("RUN_PERF_SAMPLES", 10)
	if samples < 10 {
		t.Fatalf("RUN_PERF_SAMPLES=%d, need at least 10", samples)
	}
	t.Logf("PERF|flags=%s|samples=%d|loadavg_start=%s|go_version=go1.26.3", strings.Join(buildFlags, " "), samples, loadAvg())

	ctx := ctxWithEnv(map[string]string{})
	sizes := []int{1024, 100 * 1024, 5 * 1024 * 1024}
	rows := []benchRow{}

	pure := func(name, benchFn, payload, extra string) benchRow {
		c := pureCase{
			name: name, benchFn: benchFn, payload: payload, extraArg: extra,
			goOp: func(iters int, p, e string) int64 {
				return goPureOp(benchFn, iters, p, e, ctx)
			},
		}
		row := measurePurePair(t, samples, c)
		logRow(t, row)
		return row
	}

	for _, size := range sizes {
		sz := humanSize(size)
		mixed := realisticPayload(size)
		source := realisticSource(size, ".ts")
		jsonDoc := realisticJSON(size)
		rows = append(rows, pure("redact_secrets/"+sz, "redact_secrets", mixed, ""))
		rows = append(rows, pure("aggressive_compress/"+sz, "aggressive_compress", source, ".ts"))
		rows = append(rows, pure("extract_signatures/"+sz, "extract_signatures", source, ".ts"))
		rows = append(rows, pure("format_signatures/"+sz, "format_signatures", source, ".ts"))
		rows = append(rows, pure("apply_budget/"+sz, "apply_budget", mixed, "bash"))
		rows = append(rows, pure("extract_structured_data/"+sz, "extract_structured_data", jsonDoc, ""))
		rows = append(rows, pure("compress_structured_semantic/"+sz, "compress_structured_semantic", jsonDoc, ""))
		rows = append(rows, pure("filter_shell_output/"+sz, "filter_shell_output", jsonDoc, "cat data.json"))
	}

	// Statistics save: one apply_budget + synchronous stats save in Blood vs
	// Go's ApplyBudget, which schedules the save in the background.
	{
		payload := realisticPayload(1024)
		rows = append(rows, pure("apply_budget+save_pending_stats/1KB", "apply_budget_save", payload, "bash"))
	}

	// apply_patch on 1 MB and 5 MB files.
	for _, size := range []int{1024 * 1024, 5 * 1024 * 1024} {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "file.ts")
		f := makeLargeFile(size)
		patch := buildPatch(filePath, f, 5)
		args := map[string]any{"patchText": patch}
		argsJSON, _ := json.Marshal(args)
		row := measureToolPair(t, samples, toolBenchArgs{
			tool: "apply_patch", dir: dir, filePath: filePath, original: f.content,
			argsMap: args, argsJSON: string(argsJSON), handler: applypatch.Tool,
		})
		logRow(t, row)
		rows = append(rows, row)
	}

	// edit on large files (1 MB and 5 MB).
	for _, size := range []int{1024 * 1024, 5 * 1024 * 1024} {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "file.ts")
		f := makeLargeFile(size)
		idx := len(f.lines) * 4 / 5
		oldLine := f.lines[idx]
		newLine := "EDITED " + strings.TrimSpace(oldLine)
		args := map[string]any{"file_path": filePath, "old_string": oldLine, "new_string": newLine}
		argsJSON, _ := json.Marshal(args)
		row := measureToolPair(t, samples, toolBenchArgs{
			tool: "edit", dir: dir, filePath: filePath, original: f.content,
			argsMap: args, argsJSON: string(argsJSON), handler: edit.Tool,
		})
		logRow(t, row)
		rows = append(rows, row)
	}

	// Rank by time lost against Go (median Blood - median Go).
	sorted := append([]benchRow(nil), rows...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].extraNs > sorted[j].extraNs })
	t.Logf("PERF|rank_by_extra_ns:")
	for i, r := range sorted {
		t.Logf("RANK|%d|%s|%s|extra_ns=%.0f|ratio=%.2fx|go=%.0f|blood=%.0f", i+1, r.name, r.size, r.extraNs, r.ratio, r.goMedianNs, r.blMedianNs)
	}
	t.Logf("PERF|loadavg_end=%s", loadAvg())
}

// TestScalingBenchmark reports time at 1, 2 and 4 MB and fails if a fixed
// operation grows superlinearly (4x input should stay well under 8x time).
func TestScalingBenchmark(t *testing.T) {
	if os.Getenv("RUN_PERF_SCALING") == "" {
		t.Skip("set RUN_PERF_SCALING=1 to run the 1/2/4 MB scaling benchmark")
	}
	ctx := ctxWithEnv(map[string]string{})
	t.Logf("SCALE|flags=%s|loadavg_start=%s", strings.Join(buildFlags, " "), loadAvg())
	sizes := []int{1024 * 1024, 2 * 1024 * 1024, 4 * 1024 * 1024}
	type scaleRow struct {
		size       string
		goNs, blNs float64
	}
	checkGrowth := func(name string, rows []scaleRow) {
		t.Helper()
		if len(rows) != 3 {
			t.Fatalf("%s: expected 3 sizes", name)
		}
		growth := rows[2].blNs / rows[0].blNs
		t.Logf("SCALE|%s|1MB_blood=%.0f|2MB_blood=%.0f|4MB_blood=%.0f|4MB_over_1MB=%.2fx|1MB_go=%.0f|2MB_go=%.0f|4MB_go=%.0f",
			name, rows[0].blNs, rows[1].blNs, rows[2].blNs, growth, rows[0].goNs, rows[1].goNs, rows[2].goNs)
		if growth > 8.0 {
			t.Fatalf("%s superlinear growth: 4MB/1MB blood time ratio %.2fx (>8x)", name, growth)
		}
	}
	for _, op := range []struct {
		name    string
		benchFn string
		kind    string
		ext     string
	}{
		{"redact_secrets", "redact_secrets", "mixed", ""},
		{"aggressive_compress", "aggressive_compress", "source", ".ts"},
		{"extract_signatures", "extract_signatures", "source", ".ts"},
		{"format_signatures", "format_signatures", "source", ".ts"},
		{"apply_budget", "apply_budget", "mixed", "bash"},
		{"extract_structured_data", "extract_structured_data", "json", ""},
		{"compress_structured_semantic", "compress_structured_semantic", "json", ""},
		{"filter_shell_output", "filter_shell_output", "json", "cat data.json"},
	} {
		rows := make([]scaleRow, 0, 3)
		for _, size := range sizes {
			var payload string
			switch op.kind {
			case "mixed":
				payload = realisticPayload(size)
			case "source":
				payload = realisticSource(size, op.ext)
			case "json":
				payload = realisticJSON(size)
			}
			c := pureCase{
				name: op.name, benchFn: op.benchFn, payload: payload, extraArg: op.ext,
				goOp: func(iters int, p, e string) int64 { return goPureOp(op.benchFn, iters, p, e, ctx) },
			}
			row := measurePurePair(t, 3, c)
			rows = append(rows, scaleRow{size: humanSize(size), goNs: row.goMedianNs, blNs: row.blMedianNs})
		}
		checkGrowth(op.name, rows)
	}
	for _, toolName := range []string{"apply_patch", "edit"} {
		rows := make([]scaleRow, 0, 3)
		for _, size := range sizes {
			dir := t.TempDir()
			filePath := filepath.Join(dir, "file.ts")
			f := makeLargeFile(size)
			var args map[string]any
			if toolName == "apply_patch" {
				args = map[string]any{"patchText": buildPatch(filePath, f, 5)}
			} else {
				idx := len(f.lines) * 4 / 5
				oldLine := f.lines[idx]
				args = map[string]any{"file_path": filePath, "old_string": oldLine, "new_string": "EDITED " + strings.TrimSpace(oldLine)}
			}
			argsJSON, _ := json.Marshal(args)
			handler := applypatch.Tool
			if toolName == "edit" {
				handler = edit.Tool
			}
			row := measureToolPair(t, 3, toolBenchArgs{
				tool: toolName, dir: dir, filePath: filePath, original: f.content,
				argsMap: args, argsJSON: string(argsJSON), handler: handler,
			})
			rows = append(rows, scaleRow{size: humanSize(size), goNs: row.goMedianNs, blNs: row.blMedianNs})
		}
		checkGrowth(toolName, rows)
	}
	t.Logf("SCALE|loadavg_end=%s", loadAvg())
}
