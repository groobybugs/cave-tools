//go:build parityblood

package redactparity

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

var benchSink int

type benchReplyValue struct {
	Ns   int64 `json:"ns"`
	Sink int64 `json:"sink"`
}

func parseBenchReply(t *testing.T, pr probeReply) int64 {
	t.Helper()
	var v benchReplyValue
	if err := json.Unmarshal(pr.Value, &v); err != nil {
		t.Fatalf("decode bench value %s: %v", string(pr.Value), err)
	}
	return v.Ns
}

type sizeFixture struct {
	name string
	n    int
}

var benchSizes = []sizeFixture{
	{name: "1KB", n: 1024},
	{name: "100KB", n: 100 * 1024},
	{name: "5MB", n: 5 * 1024 * 1024},
}

func padToSize(s string, size int) string {
	if len(s) >= size {
		return s[:size]
	}
	return s + strings.Repeat("x", size-len(s))
}

func repeatToSize(unit string, size int) string {
	if len(unit) == 0 {
		return strings.Repeat("x", size)
	}
	count := size/len(unit) + 1
	s := strings.Repeat(unit, count)
	return s[:size]
}

func benchLogPayload(size int) string {
	unit := "2026-02-01T00:00:00Z GET /api/v1/alpha/bravo status=200 bytes=1234 dur=12ms\n"
	return repeatToSize(unit, size)
}

func benchSecretPayload(size int) string {
	first := "bearer abcdefgh12345678\n"
	last := "token=ghp_abcdefghijklmnopqrstuvwxyz0123456789\n"
	unit := "2026-02-01T00:00:00Z GET /api/v1/alpha/bravo status=200 bytes=1234 dur=12ms\n"
	if size <= len(first)+len(last)+len(unit) {
		return padToSize(first+last, size)
	}
	middle := size - len(first) - len(last)
	return first + repeatToSize(unit, middle) + last
}

func benchCodePayload(size int) string {
	unit := "export function handleRequest(id: string, count: number): Promise<void> { return; } // filler " + strings.Repeat("z", 900) + "\n"
	return repeatToSize(unit, size)
}

func benchAggressivePayload(size int) string {
	unit := "const value = \"https://example.com//x\"; // comment " + strings.Repeat("y", 950) + "\n"
	return repeatToSize(unit, size)
}

func benchMarkerishPayload(size int) string {
	if size <= 3 {
		return "…"
	}
	return "… " + strings.Repeat("1", size-3)
}

func benchCodebookDoc(size int) string {
	lines := 16
	per := size / lines
	if per < 20 {
		per = 20
	}
	parts := make([]string, lines)
	for i := 0; i < lines; i++ {
		prefix := fmt.Sprintf("boilerplate line %02d ", i)
		body := strings.Repeat("abcdefghij", per/10+1)
		parts[i] = padToSize(prefix+body, per)
	}
	return padToSize(strings.Join(parts, "\n"), size)
}

func benchIters(size int) int {
	if size <= 1024 {
		return 200
	}
	if size <= 100*1024 {
		return 40
	}
	return 3
}

func benchCodebookIters(size int) int {
	if size <= 1024 {
		return 50
	}
	if size <= 100*1024 {
		return 10
	}
	return 1
}

func measurePure(t *testing.T, baseReq map[string]any, iters int, goOp func()) (goNs int64, bloodNs int64) {
	t.Helper()
	return measurePureWithSetup(t, baseReq, iters, func() {}, goOp)
}

func measurePureWithSetup(t *testing.T, baseReq map[string]any, iters int, setup func(), goOp func()) (goNs int64, bloodNs int64) {
	t.Helper()
	warm := map[string]any{}
	for k, v := range baseReq {
		warm[k] = v
	}
	warm["i1"] = int64(1)
	timed := map[string]any{}
	for k, v := range baseReq {
		timed[k] = v
	}
	timed["i1"] = int64(iters)
	replies := runProbeLines(t, []map[string]any{warm, timed})
	bloodNs = parseBenchReply(t, replies[1])
	setup()
	goOp() // warm-up outside the timer
	start := time.Now()
	for i := 0; i < iters; i++ {
		goOp()
	}
	goNs = time.Since(start).Nanoseconds()
	return goNs, bloodNs
}

func logBench(t *testing.T, fn string, size string, iters int, goNs, bloodNs int64) {
	t.Helper()
	goPer := float64(goNs) / float64(iters)
	bloodPer := float64(bloodNs) / float64(iters)
	ratio := bloodPer / goPer
	t.Logf("BENCH fn=%-28s size=%-5s iters=%-6d go_ns_per_op=%12.1f blood_ns_per_op=%12.1f blood_over_go=%.2fx",
		fn, size, iters, goPer, bloodPer, ratio)
}

func TestPublicBenchmarks(t *testing.T) {
	if os.Getenv("RUN_REDACT_BENCH") == "" {
		t.Skip("set RUN_REDACT_BENCH=1 to run Blood-vs-Go benchmarks")
	}

	for _, sf := range benchSizes {
		logPayload := benchLogPayload(sf.n)
		secretPayload := benchSecretPayload(sf.n)
		codePayload := benchCodePayload(sf.n)
		aggressivePayload := benchAggressivePayload(sf.n)
		markerish := benchMarkerishPayload(sf.n)
		iters := benchIters(sf.n)

		// RedactSecrets (clean and secret-bearing).
		for _, variant := range []struct {
			name    string
			payload string
		}{
			{"redact_secrets(clean)", logPayload},
			{"redact_secrets(secrets)", secretPayload},
		} {
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "redact_secrets", "s1": variant.payload}),
				iters, func() {
					r := compression.RedactSecrets(variant.payload)
					benchSink += len(r)
				})
			logBench(t, variant.name, sf.name, iters, goNs, bloodNs)
		}

		// ClassifyCommand.
		{
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "classify_command", "s1": logPayload}),
				iters, func() {
					r := compression.ClassifyCommand(logPayload)
					benchSink += len(r)
				})
			logBench(t, "classify_command", sf.name, iters, goNs, bloodNs)
		}

		// RepetitionMarker (scalar input derived from size).
		{
			repIters := 100000
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "repetition_marker", "i2": int64(sf.n)}),
				repIters, func() {
					r := compression.RepetitionMarker(sf.n)
					benchSink += len(r)
				})
			logBench(t, "repetition_marker", sf.name, repIters, goNs, bloodNs)
		}

		// IsRepetitionMarker.
		{
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "is_repetition_marker", "s1": markerish}),
				iters, func() {
					if compression.IsRepetitionMarker(markerish) {
						benchSink++
					}
				})
			logBench(t, "is_repetition_marker", sf.name, iters, goNs, bloodNs)
		}

		// CollapseRepetition.
		{
			repPayload := repeatToSize("the same log line repeats a lot and must shrink\n", sf.n)
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "collapse_repetition", "s1": repPayload}),
				iters, func() {
					r := compression.CollapseRepetition(repPayload)
					benchSink += len(r)
				})
			logBench(t, "collapse_repetition", sf.name, iters, goNs, bloodNs)
		}

		// ExtractSignatures.
		{
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "extract_signatures", "s1": codePayload, "s2": ".ts"}),
				iters, func() {
					r := compression.ExtractSignatures(codePayload, ".ts")
					benchSink += len(r)
				})
			logBench(t, "extract_signatures", sf.name, iters, goNs, bloodNs)
		}

		// FormatSignature with a large params string.
		{
			params := strings.Repeat("a", sf.n)
			sig := compression.Signature{
				Kind: compression.SigFn, Name: "loadUser", Params: params,
				ReturnType: "Promise<User>", IsAsync: true, IsExported: true, Indent: 2,
			}
			formatIters := iters
			if sf.n >= 5*1024*1024 {
				formatIters = 2
			}
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{
					"bench_fn": "format_signature", "sig_kind": string(sig.Kind),
					"sig_name": sig.Name, "sig_params": sig.Params, "sig_return_type": sig.ReturnType,
					"sig_is_async": sig.IsAsync, "sig_is_exported": sig.IsExported,
					"sig_indent": int64(sig.Indent),
				}),
				formatIters, func() {
					r := compression.FormatSignature(sig)
					benchSink += len(r)
				})
			logBench(t, "format_signature", sf.name, formatIters, goNs, bloodNs)
		}

		// FormatSignatures.
		{
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "format_signatures", "s1": codePayload, "s2": ".ts"}),
				iters, func() {
					r := compression.FormatSignatures(codePayload, ".ts")
					benchSink += len(r)
				})
			logBench(t, "format_signatures", sf.name, iters, goNs, bloodNs)
		}

		// AggressiveCompress.
		{
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "aggressive_compress", "s1": aggressivePayload, "s2": ".ts"}),
				iters, func() {
					r := compression.AggressiveCompress(aggressivePayload, ".ts")
					benchSink += len(r)
				})
			logBench(t, "aggressive_compress", sf.name, iters, goNs, bloodNs)
		}
	}

	// Standalone Codebook methods, with fresh local codebooks.
	for _, sf := range benchSizes {
		doc := benchCodebookDoc(sf.n)
		docs := []string{doc, doc, doc}
		query := doc
		cbIters := benchCodebookIters(sf.n)
		legendIters := 1000

		// Codebook.add_file
		{
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "codebook_local_add_file", "lines1": []string{doc}}),
				cbIters, func() {
					cb := compression.Codebook{}
					cb.AddFile("", doc)
					benchSink += cb.Size()
				})
			logBench(t, "Codebook.add_file", sf.name, cbIters, goNs, bloodNs)
		}

		// Codebook.compress
		{
			cb := compression.Codebook{}
			for _, d := range docs {
				cb.AddFile("", d)
			}
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "codebook_local_compress", "lines1": docs, "s1": query}),
				cbIters, func() {
					text, refs := cb.Compress(query)
					benchSink += len(text) + len(refs)
				})
			logBench(t, "Codebook.compress", sf.name, cbIters, goNs, bloodNs)
		}

		// Codebook.format_legend
		{
			cb := compression.Codebook{}
			for _, d := range docs {
				cb.AddFile("", d)
			}
			_, refs := cb.Compress(query)
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "codebook_local_format_legend", "lines1": docs, "s1": query}),
				legendIters, func() {
					legend := cb.FormatLegend(refs)
					benchSink += len(legend)
				})
			logBench(t, "Codebook.format_legend", sf.name, legendIters, goNs, bloodNs)
		}

		// Codebook.size
		{
			cb := compression.Codebook{}
			for _, d := range docs {
				cb.AddFile("", d)
			}
			goNs, bloodNs := measurePure(t,
				makeReq("bench", map[string]any{"bench_fn": "codebook_local_size", "lines1": docs, "s1": query}),
				legendIters, func() {
					benchSink += cb.Size()
				})
			logBench(t, "Codebook.size", sf.name, legendIters, goNs, bloodNs)
		}
	}

	// Process-wide codebook functions in one aligned sequence.
	type globalStep struct {
		name      string
		size      string
		iters     int
		req       map[string]any
		goOp      func()
		bloodOnly bool
	}
	steps := []globalStep{
		{name: "reset_codebook", bloodOnly: true, req: makeReq("reset_codebook", nil)},
	}
	for _, sf := range benchSizes {
		doc := benchCodebookDoc(sf.n)
		addIters := benchCodebookIters(sf.n)
		addStep := globalStep{
			name: "AddCodebookFile", size: sf.name, iters: addIters,
			req: makeReq("bench", map[string]any{"bench_fn": "add_codebook_file", "s1": "doc.ts", "s2": doc}),
			goOp: func() {
				compression.AddCodebookFile("doc.ts", doc)
			},
		}
		steps = append(steps, addStep)
		steps = append(steps, globalStep{
			name: "GetCodebookSize", size: sf.name, iters: 10000,
			req:  makeReq("bench", map[string]any{"bench_fn": "get_codebook_size"}),
			goOp: func() { benchSink += compression.GetCodebookSize() },
		})
		compressIters := benchIters(sf.n)
		if sf.n >= 5*1024*1024 {
			compressIters = 2
		}
		steps = append(steps, globalStep{
			name: "CompressWithCodebook", size: sf.name, iters: compressIters,
			req: makeReq("bench", map[string]any{"bench_fn": "compress_with_codebook", "s1": doc}),
			goOp: func() {
				text, legend, refs := compression.CompressWithCodebook(doc)
				benchSink += len(text) + len(legend) + len(refs)
			},
		})
	}
	reqs := make([]map[string]any, len(steps))
	for i, st := range steps {
		req := map[string]any{}
		for k, v := range st.req {
			req[k] = v
		}
		if !st.bloodOnly {
			req["i1"] = int64(st.iters)
		}
		reqs[i] = req
	}
	replies := runProbeLines(t, reqs)
	for i, st := range steps {
		if st.bloodOnly {
			continue
		}
		bloodNs := parseBenchReply(t, replies[i])
		start := time.Now()
		for k := 0; k < st.iters; k++ {
			st.goOp()
		}
		goNs := time.Since(start).Nanoseconds()
		logBench(t, st.name, st.size, st.iters, goNs, bloodNs)
	}
}
