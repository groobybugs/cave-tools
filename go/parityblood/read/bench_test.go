//go:build parityblood

package readparity

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/read"
)

type benchJob struct {
	Key         string
	Fn          string
	Label       string
	SizeBytes   int
	N           int
	Text        string
	Text2       string
	Hex         string
	Hex2        string
	Path        string
	Lines       []string
	Offset      float64
	Limit       float64
	LineNumbers bool
	NVal        float64
	Value       json.RawMessage
	ArgsObj     json.RawMessage
	Number      string
	NumText     string
	KeyName     string
	Start       float64
	End         float64
	Truncated   bool
	ByBytes     bool
	ErrMsg      string
	NotFound    bool
	Op          string
	Args        map[string]any
	ArgsList    []map[string]any
	Ctx         map[string]any
}

type benchResult struct {
	Fn      string
	Label   string
	GoNs    float64
	BloodNs float64
}

func median3f(a, b, c float64) float64 {
	vals := []float64{a, b, c}
	sort.Float64s(vals)
	return vals[1]
}

func benchNFor(sizeBytes int, perByteNs float64, minN, maxN int) int {
	estNs := 40.0 + perByteNs*float64(sizeBytes)
	n := int(30000000.0 / estNs) // target ~30ms per timed rep
	if n < minN {
		n = minN
	}
	if n > maxN {
		n = maxN
	}
	return n
}

func scaledText(size int) string {
	unit := "alpha beta gamma café 世界 🙂 delta 0123456789 abcdefghijklmnopqrstuvwxyz\n"
	var b strings.Builder
	for b.Len() < size {
		b.WriteString(unit)
	}
	out := b.String()[:size]
	for !utf8.ValidString(out) {
		out = out[:len(out)-1]
	}
	return out
}

func scaledASCII(size int) string {
	unit := "abcdefghij0123456789"
	var b strings.Builder
	b.Grow(size + len(unit))
	for b.Len() < size {
		b.WriteString(unit)
	}
	return b.String()[:size]
}

func scaledPath(size int) string {
	seg := "src/compression/read_tool_alpha/"
	var b strings.Builder
	b.WriteByte('/')
	for b.Len()+len(seg) < size-20 {
		b.WriteString(seg)
	}
	rem := size - b.Len() - 4
	if rem < 1 {
		rem = 1
	}
	b.WriteString(strings.Repeat("x", rem))
	b.WriteString(".txt")
	return b.String()[:size]
}

func scaledHexBytes(size int, seed int) string {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(32 + (i*7+seed)%95)
	}
	return hex.EncodeToString(b)
}

func scaledCode(size int) string {
	unit := "// comment line in code file\nexport function computeValue(input: number): number {\n  const scaled = input * 2 + 1;\n  return scaled;\n}\n\n"
	var b strings.Builder
	for b.Len() < size {
		b.WriteString(unit)
	}
	out := b.String()[:size]
	for !utf8.ValidString(out) {
		out = out[:len(out)-1]
	}
	return out
}

func TestBenchmarkPublicFunctions(t *testing.T) {
	if os.Getenv("READ_RUN_BENCH") != "1" {
		t.Skip("set READ_RUN_BENCH=1 to run full public function benchmarks")
	}
	resetBoth(t)
	bdir := t.TempDir()
	sizes := []int{1024, 100 * 1024, 5 * 1024 * 1024}
	labels := map[int]string{1024: "1KB", 100 * 1024: "100KB", 5 * 1024 * 1024: "5MB"}

	filesText := map[int]string{}
	filesTS := map[int]string{}
	for _, sz := range sizes {
		pTxt := filepath.Join(bdir, fmt.Sprintf("data-%d.txt", sz))
		mustWriteBytes(t, pTxt, []byte(scaledText(sz)))
		filesText[sz] = pTxt
		pTS := filepath.Join(bdir, fmt.Sprintf("data-%d.ts", sz))
		mustWriteText(t, pTS, scaledCode(sz))
		filesTS[sz] = pTS
	}
	sugDir := filepath.Join(bdir, "sug")
	for i := 0; i < 200; i++ {
		mustWriteText(t, filepath.Join(sugDir, fmt.Sprintf("entry-file-%03d.txt", i)), "x")
	}

	jobs := []benchJob{}
	addPure := func(fn string, sz int, label string, setup func(j *benchJob)) {
		j := benchJob{Key: fmt.Sprintf("%s/%s", fn, label), Fn: fn, Label: label, SizeBytes: sz}
		switch sz {
		case 1024:
			j.N = benchNFor(sz, 1.5, 20, 200000)
		case 100 * 1024:
			j.N = benchNFor(sz, 1.0, 10, 50000)
		case 5 * 1024 * 1024:
			j.N = benchNFor(sz, 0.8, 3, 2000)
		default:
			j.N = 50000
		}
		if setup != nil {
			setup(&j)
		}
		jobs = append(jobs, j)
	}

	for _, sz := range sizes {
		lbl := labels[sz]
		txt := scaledText(sz)
		ascii := scaledASCII(sz)
		pth := scaledPath(sz)
		lines := strings.Split(scaledText(sz), "\n")

		addPure("utf16_len", sz, lbl, func(j *benchJob) { j.Text = txt })
		addPure("utf16_prefix", sz, lbl, func(j *benchJob) { j.Text = txt; j.NVal = float64(sz / 2) })
		addPure("utf8_valid", sz, lbl, func(j *benchJob) { j.Hex = hex.EncodeToString([]byte(txt)) })
		addPure("decode_utf8_strict", sz, lbl, func(j *benchJob) { j.Hex = hex.EncodeToString([]byte(txt)) })
		addPure("is_binary_header", sz, lbl, func(j *benchJob) { j.Hex = scaledHexBytes(sz, 1); j.Text2 = ".txt" })
		addPure("bytes_start_with", sz, lbl, func(j *benchJob) {
			j.Hex = scaledHexBytes(sz, 1)
			prefix := make([]byte, 64)
			for i := range prefix {
				prefix[i] = byte(32 + (i*7+1)%95)
			}
			j.Hex2 = hex.EncodeToString(prefix)
		})
		addPure("detect_image_magic", sz, lbl, func(j *benchJob) { j.Hex = scaledHexBytes(sz, 1) })
		addPure("is_incomplete_utf8_tail", sz, lbl, func(j *benchJob) {
			// Input slice of length min(sz, 3) for semantic content; also benchmark full-size slice separately below.
			j.Hex = hex.EncodeToString([]byte{0xf0, 0x9f, 0x98})
		})
		addPure("validate_utf8_chunk", sz, lbl, func(j *benchJob) {
			j.Hex = hex.EncodeToString([]byte(scaledASCII(sz)))
			j.Hex2 = "" // empty pending -> full-chunk UTF-8 validation each call
		})
		addPure("lossy_per_byte", sz, lbl, func(j *benchJob) {
			raw := make([]byte, sz)
			for i := range raw {
				if i%13 == 0 {
					raw[i] = 0xff
				} else {
					raw[i] = byte('a' + i%26)
				}
			}
			j.Hex = hex.EncodeToString(raw)
		})
		addPure("trim_space_is_empty", sz, lbl, func(j *benchJob) { j.Text = "   " + ascii + "   " })
		addPure("node_extname", sz, lbl, func(j *benchJob) { j.Text = pth })
		addPure("node_dirname", sz, lbl, func(j *benchJob) { j.Text = pth })
		addPure("node_basename", sz, lbl, func(j *benchJob) { j.Text = pth })
		addPure("path_clean_posix", sz, lbl, func(j *benchJob) { j.Text = strings.ReplaceAll(pth, "/", "/./")[:sz] })
		addPure("filepath_join", sz, lbl, func(j *benchJob) { j.Text = pth[:sz/2]; j.Text2 = pth[sz/2:] })
		addPure("string_to_number", sz, lbl, func(j *benchJob) { j.Text = strings.Repeat("1234567890", sz/10+1)[:sz] })
		addPure("is_decimal_literal", sz, lbl, func(j *benchJob) { j.Text = strings.Repeat("1234567890", sz/10+1)[:sz] })
		addPure("parse_radix_float", sz, lbl, func(j *benchJob) {
			j.Text = strings.Repeat("0123456789abcdef", sz/16+1)[:sz]
			j.Text2 = "16"
		})
		addPure("js_string", sz, lbl, func(j *benchJob) {
			vb, _ := json.Marshal(txt)
			j.Value = vb
		})
		addPure("js_number", sz, lbl, func(j *benchJob) {
			vb, _ := json.Marshal(strings.Repeat("123", sz/3+1)[:sz])
			j.Value = vb
		})
		addPure("is_falsy", sz, lbl, func(j *benchJob) { vb, _ := json.Marshal(txt); j.Value = vb })
		addPure("json_number_f64", sz, lbl, func(j *benchJob) { j.NumText = strings.Repeat("123456789", sz/9+1)[:sz] })
		addPure("arg", sz, lbl, func(j *benchJob) {
			ab, _ := json.Marshal(map[string]any{"file_path": txt, "offset": 3})
			j.ArgsObj = ab
			j.KeyName = "file_path"
		})
		addPure("arg_or_null", sz, lbl, func(j *benchJob) {
			ab, _ := json.Marshal(map[string]any{"file_path": txt})
			j.ArgsObj = ab
			j.KeyName = "file_path"
		})
		addPure("truncation_hint", sz, lbl, func(j *benchJob) { j.Text = txt; j.Truncated = true; j.ByBytes = true })

		addPure("select_lines", sz, lbl+"-noln", func(j *benchJob) {
			j.Lines = lines
			j.Offset = 1
			j.Limit = 200
			j.LineNumbers = false
		})
		addPure("select_lines", sz, lbl+"-numbered", func(j *benchJob) {
			j.Lines = lines
			j.Offset = 1
			j.Limit = 200
			j.LineNumbers = true
		})

		tp := filesText[sz]
		addPure("read_header", sz, lbl, func(j *benchJob) { j.Path = tp; j.NVal = float64(sz) })
		addPure("read_file_all", sz, lbl, func(j *benchJob) { j.Path = tp })
		addPure("read_utf8_strict_snapshot", sz, lbl, func(j *benchJob) { j.Path = tp })
		addPure("read_bounded_slice", sz, lbl, func(j *benchJob) { j.Path = tp; j.Offset = 10; j.Limit = 50 })
		addPure("eval_symlinks", sz, lbl, func(j *benchJob) { j.Path = tp })

		// Size-independent scalar helpers (measured per size label to show size independence).
		addPure("image_mime", sz, lbl, func(j *benchJob) { j.Text = ".png"; j.Text2 = ".zip" })
		addPure("is_binary_ext", sz, lbl, func(j *benchJob) { j.Text = ".zip"; j.Text2 = ".txt" })
		addPure("js_number_string", sz, lbl, func(j *benchJob) { j.Number = "123456789.125" })
		addPure("js_slice_bounds", sz, lbl, func(j *benchJob) { j.Start = -3.0; j.End = 197.0; j.NVal = 1000 })
		addPure("js_integer", sz, lbl, func(j *benchJob) { j.NumText = "12345.678" })
		addPure("go_float_to_int", sz, lbl, func(j *benchJob) { j.NumText = "12345.678" })
		addPure("go_math_max", sz, lbl, func(j *benchJob) { j.NVal = 12.5 })
		addPure("go_math_min", sz, lbl, func(j *benchJob) { j.NVal = 12.5 })
		addPure("go_errno_text", sz, lbl, func(j *benchJob) { j.NVal = 2 })
		addPure("go_errno_text_full", sz, lbl, func(j *benchJob) { j.NVal = 62 })
		addPure("node_error_message_for", sz, lbl, func(j *benchJob) { j.Text = pth; j.Op = "open" })
		addPure("suggest_paths", sz, lbl+"-existing-dir", func(j *benchJob) {
			j.Path = filepath.Join(sugDir, "entry-file-0")
			j.N = benchNFor(sz, 20, 2, 1000)
		})
		addPure("format_read_error", sz, lbl+"-missing", func(j *benchJob) {
			j.Path = filepath.Join(sugDir, "entry-missing-xyz.txt")
			j.NotFound = true
			j.ErrMsg = "no such file or directory"
			j.N = benchNFor(sz, 20, 2, 1000)
		})
	}
	// sniff_image_mime on PNG files of each size (public function).
	for _, sz := range sizes {
		sz2 := sz
		lbl := labels[sz]
		addPure("sniff_image_mime", sz, lbl, func(j *benchJob) { j.Path = filesText[sz2]; j.Text2 = ".png"; j.N = benchNFor(sz, 0.5, 5, 10000) })
	}
	jobs = append(jobs,
		benchJob{Key: "definition/scalar", Fn: "definition", Label: "scalar", N: 100000},
		benchJob{Key: "text_result/scalar", Fn: "text_result", Label: "scalar", N: 20000, Text: "hello world"},
		benchJob{Key: "error_result/scalar", Fn: "error_result", Label: "scalar", N: 20000, Text: "hello world"},
	)

	overlayPath, _ := buildOverlayFile(t, goBenchOverlaySource, `
	"encoding/hex"
	"errors"
	"io/fs"
	"math"
	"strconv"
	"syscall"
	"time"
	"unicode/utf8"
`)
	jobsPath := filepath.Join(bdir, "jobs.json")
	jobData, err := json.Marshal(jobs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jobsPath, jobData, 0o600); err != nil {
		t.Fatal(err)
	}

	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	goBenchCmd := exec.Command("go", "test", "-overlay="+overlayPath, "-count=1", "-run=^TestBloodGoBenchRunner$", "-v", "./internal/tools/read")
	goBenchCmd.Dir = filepath.Join(root, "go")
	goBenchCmd.Env = append(append([]string{}, nestedGoEnv...), "BENCH_JOBS="+jobsPath)
	goOut, err := goBenchCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go bench overlay failed: %v\n%s", err, string(goOut))
	}
	goSamples := map[string][]float64{}
	for _, line := range strings.Split(string(goOut), "\n") {
		if !strings.HasPrefix(line, "GOBENCH|") {
			continue
		}
		parts := strings.Split(line, "|")
		var n, total float64
		fmt.Sscanf(parts[2], "%f", &n)
		fmt.Sscanf(parts[3], "%f", &total)
		goSamples[parts[1]] = append(goSamples[parts[1]], total/n)
	}
	goNs := map[string]float64{}
	for k, vals := range goSamples {
		if len(vals) == 3 {
			goNs[k] = median3f(vals[0], vals[1], vals[2])
		}
	}

	results := []benchResult{}
	for _, j := range jobs {
		bloodNs := runBloodPureBench(t, j)
		if _, ok := goNs[j.Key]; !ok {
			t.Fatalf("missing Go benchmark sample for %s", j.Key)
		}
		results = append(results, benchResult{Fn: j.Fn, Label: j.Label, GoNs: goNs[j.Key], BloodNs: bloodNs})
	}

	// Handle benchmarks.
	type hjob struct {
		label    string
		args     map[string]any
		argsList []map[string]any
		n        int
	}
	hjobs := []hjob{}
	cleanEnv := map[string]string{
		"HOME": bdir, "CAVE_TOOLS_DATA_DIR": filepath.Join(bdir, "data"),
		"CLAUDE_CONFIG_DIR": filepath.Join(bdir, "claude"), "CAVE_TOOLS_DAEMON": "0",
	}
	hctx := map[string]any{"cwd": bdir, "env": cleanEnv, "client_id": "bench-client"}
	for _, sz := range sizes {
		lbl := labels[sz]
		tp := filesText[sz]
		ts := filesTS[sz]
		hjobs = append(hjobs,
			hjob{label: "full-force/" + lbl, args: map[string]any{"file_path": tp, "force": true, "__sessionId": "bh-force-" + lbl}, n: benchNFor(sz, 2.5, 5, 5000)},
			hjob{label: "numbered-force/" + lbl, args: map[string]any{"file_path": tp, "force": true, "line_numbers": true, "__sessionId": "bh-ln-" + lbl}, n: benchNFor(sz, 3.0, 5, 5000)},
			hjob{label: "dedup-stub/" + lbl, args: map[string]any{"file_path": tp, "__sessionId": "bh-stub-" + lbl}, n: benchNFor(sz, 0.2, 100, 20000)},
			hjob{label: "signatures-force/" + lbl, args: map[string]any{"file_path": ts, "force": true, "mode": "signatures", "__sessionId": "bh-sig-" + lbl}, n: benchNFor(sz, 8.0, 2, 2000)},
			hjob{label: "aggressive-force/" + lbl, args: map[string]any{"file_path": ts, "force": true, "mode": "aggressive", "__sessionId": "bh-agg-" + lbl}, n: benchNFor(sz, 6.0, 2, 2000)},
		)
		rargs := []map[string]any{}
		for k := 0; k < 1024; k++ {
			rargs = append(rargs, map[string]any{
				"file_path": tp, "offset": (k % 400) + 1, "limit": (k % 37) + 2 + (k / 400),
				"__sessionId": "bh-rot-shared-" + lbl,
			})
		}
		hjobs = append(hjobs, hjob{label: "rotating-full/" + lbl, argsList: rargs, n: 4096})
	}

	bp := newIsolatedProbe(t)
	for _, hj := range hjobs {
		cfc, call := buildCallEnv(hctx)
		goCtx := context.Background()
		if cfc.hasCall {
			goCtx = contextWithCallContext(call)
		}
		runGoOnce := func(count int) float64 {
			t0 := time.Now()
			for i := 0; i < count; i++ {
				if len(hj.argsList) > 0 {
					_, _ = read.Tool.Handler(goCtx, hj.argsList[i%len(hj.argsList)])
				} else {
					_, _ = read.Tool.Handler(goCtx, hj.args)
				}
			}
			return float64(time.Since(t0).Nanoseconds()) / float64(count)
		}
		_ = runGoOnce(5)
		goSamplesH := []float64{runGoOnce(hj.n), runGoOnce(hj.n), runGoOnce(hj.n)}

		// Blood in separate fresh probe per job so warmup/cache state matches Go reset cache.
		bpJob := newIsolatedProbe(t)
		warmReq := map[string]any{"fn": "time_handle", "iterations": 5, "ctx": hctx}
		if len(hj.argsList) > 0 {
			warmReq = map[string]any{"fn": "time_handle_many", "iterations": min(hj.n, len(hj.argsList)), "ctx": hctx, "args_list": hj.argsList}
		} else {
			warmReq["args"] = hj.args
		}
		bpJob.callResult(t, warmReq)
		samples := []float64{}
		for r := 0; r < 3; r++ {
			var raw json.RawMessage
			if len(hj.argsList) > 0 {
				raw = bpJob.callResult(t, map[string]any{"fn": "time_handle_many", "iterations": hj.n, "ctx": hctx, "args_list": hj.argsList})
			} else {
				raw = bpJob.callResult(t, map[string]any{"fn": "time_handle", "iterations": hj.n, "ctx": hctx, "args": hj.args})
			}
			var obj struct{ Ns, Mix float64 }
			if err := json.Unmarshal(raw, &obj); err != nil {
				t.Fatalf("decode blood handle time: %v", err)
			}
			samples = append(samples, obj.Ns/float64(hj.n))
		}
		bpJob.close()
		results = append(results, benchResult{Fn: "handle", Label: hj.label, GoNs: median3f(goSamplesH[0], goSamplesH[1], goSamplesH[2]), BloodNs: median3f(samples[0], samples[1], samples[2])})
	}
	_ = bp

	fmt.Println("\n=== BENCHMARK RESULTS (ns/op, median of 3) ===")
	fmt.Printf("%-26s %-24s %14s %14s %10s\n", "function", "input", "go_ns", "blood_ns", "ratio_b/g")
	for _, r := range results {
		ratio := r.BloodNs / r.GoNs
		fmt.Printf("%-26s %-24s %14.1f %14.1f %10.2f\n", r.Fn, r.Label, r.GoNs, r.BloodNs, ratio)
	}
}

func contextWithCallContext(call *rt.CallContext) context.Context {
	return rt.RunWithContext(context.Background(), call, func(ctx context.Context) context.Context { return ctx })
}

func runBloodPureBench(t *testing.T, j benchJob) float64 {
	t.Helper()
	req := map[string]any{
		"fn": "time_pure", "pure_fn": j.Fn, "iterations": j.N,
		"text": j.Text, "text2": j.Text2, "path": j.Path,
		"lines": j.Lines, "offset": j.Offset, "limit": j.Limit, "line_numbers": j.LineNumbers,
		"n": j.NVal, "number": j.Number, "num_text": j.NumText, "key": j.KeyName,
		"start": j.Start, "end": j.End, "truncated": j.Truncated, "by_bytes": j.ByBytes,
		"err_msg": j.ErrMsg, "not_found": j.NotFound, "op": j.Op,
	}
	if len(j.Hex) > 0 {
		req["text"] = j.Hex
	}
	if len(j.Hex2) > 0 {
		req["text2"] = j.Hex2
	}
	if j.Value != nil {
		req["value"] = j.Value
	}
	if j.ArgsObj != nil {
		req["args_obj"] = j.ArgsObj
	}
	warm := copyMap(req)
	warm["iterations"] = max(1, min(j.N, 50))
	sharedProbe.callResult(t, warm)

	samples := []float64{}
	for r := 0; r < 3; r++ {
		raw := sharedProbe.callResult(t, req)
		var obj struct{ Ns, Mix float64 }
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("decode blood pure time for %s: %v raw=%s", j.Key, err, string(raw))
		}
		if obj.Ns == 0 || obj.Mix == 0 {
			t.Fatalf("suspicious zero benchmark sample/mix for %s: ns=%v mix=%v", j.Key, obj.Ns, obj.Mix)
		}
		samples = append(samples, obj.Ns/float64(j.N))
	}
	return median3f(samples[0], samples[1], samples[2])
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

const goBenchOverlaySource = `
var (
	ovSinkStr   string
	ovSinkF     float64
	ovSinkI     int
	ovSinkB     bool
	ovSinkBytes []byte
	ovSinkSel   selectResult
	ovSinkAny   any
)

type ovBenchJob struct {
	Key         string
	Fn          string
	Label       string
	SizeBytes   int
	N           int
	Text        string
	Text2       string
	Hex         string
	Hex2        string
	Path        string
	Lines       []string
	Offset      float64
	Limit       float64
	LineNumbers bool
	NVal        float64
	Value       json.RawMessage
	ArgsObj     json.RawMessage
	Number      string
	NumText     string
	KeyName     string
	Start       float64
	End         float64
	Truncated   bool
	ByBytes     bool
	ErrMsg      string
	NotFound    bool
	Op          string
}

func ovLossyPerByte(b []byte) string {
	var sb strings.Builder
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if r == utf8.RuneError && size == 1 {
			sb.WriteString("\uFFFD")
			b = b[1:]
		} else {
			sb.Write(b[:size])
			b = b[size:]
		}
	}
	return sb.String()
}

func runGoPureBench(j ovBenchJob, n int) int64 {
	start := time.Now()
	switch j.Fn {
	case "node_extname":
		for i := 0; i < n; i++ {
			ovSinkStr = nodeExtname(j.Text)
		}
	case "node_dirname":
		for i := 0; i < n; i++ {
			ovSinkStr = rt.NodeDirname(j.Text)
		}
	case "node_basename":
		for i := 0; i < n; i++ {
			ovSinkStr = rt.NodeBasename(j.Text)
		}
	case "path_clean_posix":
		for i := 0; i < n; i++ {
			ovSinkStr = filepath.Clean(j.Text)
		}
	case "filepath_join":
		for i := 0; i < n; i++ {
			ovSinkStr = filepath.Join(j.Text, j.Text2)
		}
	case "eval_symlinks":
		for i := 0; i < n; i++ {
			s, _ := filepath.EvalSymlinks(j.Path)
			ovSinkStr = s
		}
	case "js_number_string":
		v, _ := strconv.ParseFloat(j.Number, 64)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkStr = jsNumberString(v)
		}
		return time.Since(st).Nanoseconds()
	case "utf16_prefix":
		k := int(j.NVal)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkStr = utf16Prefix(j.Text, k)
		}
		return time.Since(st).Nanoseconds()
	case "utf16_len":
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkI = utf16Len(j.Text)
		}
		return time.Since(st).Nanoseconds()
	case "utf8_valid":
		raw, _ := hex.DecodeString(j.Hex)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkB = utf8.Valid(raw)
		}
		return time.Since(st).Nanoseconds()
	case "decode_utf8_strict":
		raw, _ := hex.DecodeString(j.Hex)
		st := time.Now()
		for i := 0; i < n; i++ {
			s, ok := decodeUTF8Strict(raw)
			ovSinkStr = s
			ovSinkB = ok
		}
		return time.Since(st).Nanoseconds()
	case "is_binary_header":
		raw, _ := hex.DecodeString(j.Hex)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkB = isBinaryHeader(raw, j.Text2)
		}
		return time.Since(st).Nanoseconds()
	case "bytes_start_with":
		raw, _ := hex.DecodeString(j.Hex)
		pref, _ := hex.DecodeString(j.Hex2)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkB = startsWith(raw, pref)
		}
		return time.Since(st).Nanoseconds()
	case "detect_image_magic":
		raw, _ := hex.DecodeString(j.Hex)
		st := time.Now()
		for i := 0; i < n; i++ {
			s, ok := detectImageMagic(raw)
			ovSinkStr = s
			ovSinkB = ok
		}
		return time.Since(st).Nanoseconds()
	case "is_incomplete_utf8_tail":
		raw, _ := hex.DecodeString(j.Hex)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkB = isIncompleteUTF8Tail(raw)
		}
		return time.Since(st).Nanoseconds()
	case "validate_utf8_chunk":
		raw, _ := hex.DecodeString(j.Hex)
		pend, _ := hex.DecodeString(j.Hex2)
		st := time.Now()
		for i := 0; i < n; i++ {
			c, ok := validateUTF8Chunk(raw, pend)
			ovSinkBytes = c
			ovSinkB = ok
		}
		return time.Since(st).Nanoseconds()
	case "lossy_per_byte":
		raw, _ := hex.DecodeString(j.Hex)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkStr = ovLossyPerByte(raw)
		}
		return time.Since(st).Nanoseconds()
	case "select_lines":
		lines := j.Lines
		off, lim, ln := j.Offset, j.Limit, j.LineNumbers
		st := time.Now()
		for i := 0; i < n; i++ {
			s, err := selectLines(lines, off, lim, ln)
			ovSinkSel = s
			ovSinkB = err == nil
		}
		return time.Since(st).Nanoseconds()
	case "read_bounded_slice":
		off, lim := j.Offset, j.Limit
		st := time.Now()
		for i := 0; i < n; i++ {
			h, s, err := readBoundedSlice(j.Path, off, lim)
			ovSinkStr = h
			ovSinkSel = s
			ovSinkB = err == nil
		}
		return time.Since(st).Nanoseconds()
	case "read_utf8_strict_snapshot":
		for i := 0; i < n; i++ {
			s, h, err := readUtf8StrictSnapshot(j.Path)
			ovSinkStr = s
			ovSinkF = float64(len(h))
			ovSinkB = err == nil
		}
	case "read_file_all":
		for i := 0; i < n; i++ {
			b, _ := os.ReadFile(j.Path)
			ovSinkBytes = b
		}
	case "read_header":
		mb := int(j.NVal)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkBytes = readHeader(j.Path, mb)
		}
		return time.Since(st).Nanoseconds()
	case "sniff_image_mime":
		ext := j.Text2
		st := time.Now()
		for i := 0; i < n; i++ {
			s, ok := sniffImageMime(j.Path, ext)
			ovSinkStr = s
			ovSinkB = ok
		}
		return time.Since(st).Nanoseconds()
	case "suggest_paths":
		for i := 0; i < n; i++ {
			ovSinkStr = rt.SuggestPaths(j.Path, "")
		}
	case "format_read_error":
		var err error
		if j.NotFound {
			err = &fs.PathError{Op: "open", Path: j.Path, Err: syscall.ENOENT}
		} else {
			err = errors.New(j.ErrMsg)
		}
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkStr = formatReadError(err, j.Path, "")
		}
		return time.Since(st).Nanoseconds()
	case "node_error_message_for":
		pe := &fs.PathError{Op: j.Op, Path: j.Text, Err: syscall.EISDIR}
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkStr = nodeErrorMessage(pe)
		}
		return time.Since(st).Nanoseconds()
	case "is_decimal_literal":
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkB = isDecimalLiteral(j.Text)
		}
		return time.Since(st).Nanoseconds()
	case "string_to_number":
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkF = jsStringToNumber(j.Text)
		}
		return time.Since(st).Nanoseconds()
	case "parse_radix_float":
		radix := 16
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkF = parseRadixFloat(j.Text, radix)
		}
		return time.Since(st).Nanoseconds()
	case "js_string":
		var val any
		_ = json.Unmarshal(j.Value, &val)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkStr = jsString(val)
		}
		return time.Since(st).Nanoseconds()
	case "js_number":
		var val any
		_ = json.Unmarshal(j.Value, &val)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkF = jsNumber(val)
		}
		return time.Since(st).Nanoseconds()
	case "is_falsy":
		var val any
		_ = json.Unmarshal(j.Value, &val)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkB = isFalsy(val)
		}
		return time.Since(st).Nanoseconds()
	case "arg":
		var am map[string]any
		_ = json.Unmarshal(j.ArgsObj, &am)
		st := time.Now()
		for i := 0; i < n; i++ {
			v := am[j.KeyName]
			ovSinkB = v != nil
		}
		return time.Since(st).Nanoseconds()
	case "arg_or_null":
		var am map[string]any
		_ = json.Unmarshal(j.ArgsObj, &am)
		st := time.Now()
		for i := 0; i < n; i++ {
			v := am[j.KeyName]
			ovSinkB = v != nil
		}
		return time.Since(st).Nanoseconds()
	case "json_number_f64":
		num := json.Number(j.NumText)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkF = jsNumber(num)
		}
		return time.Since(st).Nanoseconds()
	case "is_binary_ext":
		st := time.Now()
		for i := 0; i < n; i++ {
			_, ok := binaryExtensions[j.Text]
			ovSinkB = ok
		}
		return time.Since(st).Nanoseconds()
	case "image_mime":
		st := time.Now()
		for i := 0; i < n; i++ {
			m := imageMIME[j.Text]
			ovSinkStr = m
		}
		return time.Since(st).Nanoseconds()
	case "truncation_hint":
		sel := selectResult{body: j.Text, lastReadLine: 200, truncated: j.Truncated, truncatedByBytes: j.ByBytes}
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkStr = truncationHint(sel)
		}
		return time.Since(st).Nanoseconds()
	case "text_result":
		st := time.Now()
		for i := 0; i < n; i++ {
			r := textResult(j.Text)
			ovSinkI = len(r.Content)
		}
		return time.Since(st).Nanoseconds()
	case "error_result":
		st := time.Now()
		for i := 0; i < n; i++ {
			r := errorResult(j.Text)
			ovSinkI = len(r.Content)
		}
		return time.Since(st).Nanoseconds()
	case "trim_space_is_empty":
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkB = strings.TrimSpace(j.Text) == ""
		}
		return time.Since(st).Nanoseconds()
	case "js_slice_bounds":
		l := int(j.NVal)
		st := time.Now()
		for i := 0; i < n; i++ {
			a, b := jsSliceBounds(j.Start, j.End, l)
			ovSinkI = a + b
		}
		return time.Since(st).Nanoseconds()
	case "js_integer":
		v, _ := strconv.ParseFloat(j.NumText, 64)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkI = int(jsInteger(v))
		}
		return time.Since(st).Nanoseconds()
	case "go_float_to_int":
		v, _ := strconv.ParseFloat(j.NumText, 64)
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkI = int(v)
		}
		return time.Since(st).Nanoseconds()
	case "go_math_max":
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkF = math.Max(j.NVal, j.NVal-1.0)
		}
		return time.Since(st).Nanoseconds()
	case "go_math_min":
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkF = math.Min(j.NVal, j.NVal-1.0)
		}
		return time.Since(st).Nanoseconds()
	case "go_errno_text", "go_errno_text_full":
		code := syscall.Errno(int(j.NVal))
		st := time.Now()
		for i := 0; i < n; i++ {
			ovSinkStr = code.Error()
		}
		return time.Since(st).Nanoseconds()
	case "definition":
		st := time.Now()
		for i := 0; i < n; i++ {
			d := Tool
			ovSinkStr = d.Name
		}
		return time.Since(st).Nanoseconds()
	}
	return time.Since(start).Nanoseconds()
}

func TestBloodGoBenchRunner(t *testing.T) {
	path := os.Getenv("BENCH_JOBS")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var jobs []ovBenchJob
	if err := json.Unmarshal(raw, &jobs); err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		// Warmup.
		_ = runGoPureBench(j, max(1, min(j.N, 50)))
		for r := 0; r < 3; r++ {
			ns := runGoPureBench(j, j.N)
			fmt.Printf("GOBENCH|%s|%d|%d\n", j.Key, j.N, ns)
		}
	}
}
`
