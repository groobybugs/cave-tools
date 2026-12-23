//go:build parityblood

package structuredparity

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
)

var benchSink uint64

func callContext(env map[string]string) context.Context {
	return rt.RunWithContext[context.Context](context.Background(), &rt.CallContext{
		SessionID: "structured-bench",
		Cwd:       "/tmp",
		Env:       env,
		ClientID:  "local",
	}, func(ctx context.Context) context.Context { return ctx })
}

func benchJSONInput(target int) (string, string) {
	var b strings.Builder
	b.WriteString("[\n")
	i := 0
	if target <= 4096 {
		for {
			row := fmt.Sprintf("  {\"a\":%d}", i)
			add := len(row) + 1
			if i > 0 {
				add++
			}
			if b.Len()+add+2 > target && i >= 60 {
				break
			}
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(row)
			i++
			if b.Len() >= target && i >= 60 {
				break
			}
		}
		b.WriteString("\n]")
		return b.String(), "simple-objects"
	}
	for {
		row := fmt.Sprintf(`  {"idx":%d,"name":"row-%d","status":"ok","message":"payload","items":[1,2,3,4,5]}`, i, i)
		add := len(row) + 2
		if b.Len()+add+2 > target {
			break
		}
		if i > 0 {
			b.WriteString(",\n")
		}
		b.WriteString(row)
		i++
	}
	b.WriteString("\n]")
	return b.String(), "rich-objects"
}

func benchXMLInput(target int) string {
	n := 60
	if target > 4096 && target <= 131072 {
		n = 1000
	} else if target > 131072 {
		n = 20000
	}
	per := target / n
	padLen := per - 16
	if padLen < 1 {
		padLen = 1
	}
	pad := strings.Repeat("p", padLen)
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\"?>\n<root>\n")
	for i := 0; i < n; i++ {
		b.WriteString(fmt.Sprintf("  <i>%d:%s</i>\n", i, pad))
	}
	b.WriteString("</root>")
	return b.String()
}

func measureGo(fn func() uint64, minDur time.Duration) float64 {
	benchSink += fn() // warm up
	n := 1
	for {
		start := time.Now()
		var sum uint64
		for i := 0; i < n; i++ {
			sum += fn()
		}
		elapsed := time.Since(start)
		benchSink += sum
		if elapsed >= minDur || n >= 50_000_000 {
			return float64(elapsed.Nanoseconds()) / float64(n)
		}
		next := n * 2
		if elapsed > 0 {
			est := int(float64(n) * (float64(minDur) / float64(elapsed)))
			if est > next {
				next = est
			}
		}
		if next > 50_000_000 {
			next = 50_000_000
		}
		if next <= n {
			next = n + 1
		}
		n = next
	}
}

func measureBlood(t *testing.T, op, text, hint string, iters uint64, trials int) float64 {
	t.Helper()
	best := -1.0
	for trial := 0; trial < trials; trial++ {
		reply := runProbe(t, "bench", map[string]any{
			"op":    op,
			"text":  text,
			"hint":  hint,
			"env":   map[string]string{"CAVE_TOOLS_STRUCTURED_COMPRESSION": "on"},
			"iters": iters,
		})
		if reply.Iters != iters {
			t.Fatalf("bench %s: probe iters=%d want %d", op, reply.Iters, iters)
		}
		nsOp := float64(reply.NS) / float64(iters)
		if best < 0 || nsOp < best {
			best = nsOp
		}
	}
	return best
}

func TestBenchmarkComparison(t *testing.T) {
	on := map[string]string{"CAVE_TOOLS_STRUCTURED_COMPRESSION": "on"}
	ctx := callContext(on)
	// The toggle test runs in a child process, so the override is still unset
	// here: both sides exercise the env-variable path for IsStructuredCompressionEnabled.
	sizes := []struct {
		label  string
		target int
	}{
		{"1KB", 1024},
		{"100KB", 102400},
		{"5MB", 5 * 1024 * 1024},
	}
	type row struct {
		fn    string
		size  string
		bytes int
		lines int
		goNs  float64
		blNs  float64
	}
	var rows []row

	for _, sz := range sizes {
		jsonText, shape := benchJSONInput(sz.target)
		xmlText := benchXMLInput(sz.target)
		if _, hit := refCompress(jsonText, "kubectl get pods", on); !hit {
			t.Fatalf("JSON %s (%s) does not compress", sz.label, shape)
		}
		if _, hit := refCompress(xmlText, "", on); !hit {
			t.Fatalf("XML %s does not compress", sz.label)
		}
		var jsonIters uint64
		var jsonTrials int
		var xmlIters uint64
		var xmlTrials int
		switch sz.label {
		case "1KB":
			jsonIters, jsonTrials = 2000, 3
			xmlIters, xmlTrials = 500, 3
		case "100KB":
			jsonIters, jsonTrials = 50, 3
			xmlIters, xmlTrials = 20, 3
		default:
			jsonIters, jsonTrials = 2, 2
			xmlIters, xmlTrials = 1, 2
		}
		goJSON := measureGo(func() uint64 {
			v, hit := compression.CompressStructuredSemantic(ctx, jsonText, "kubectl get pods")
			if hit {
				return uint64(len(v)) + 1
			}
			return uint64(len(v))
		}, 100*time.Millisecond)
		blJSON := measureBlood(t, "compress", jsonText, "kubectl get pods", jsonIters, jsonTrials)
		rows = append(rows, row{fn: "compress_structured_semantic(json)", size: sz.label, bytes: len(jsonText), lines: strings.Count(jsonText, "\n") + 1, goNs: goJSON, blNs: blJSON})

		goXML := measureGo(func() uint64 {
			v, hit := compression.CompressStructuredSemantic(ctx, xmlText, "")
			if hit {
				return uint64(len(v)) + 1
			}
			return uint64(len(v))
		}, 100*time.Millisecond)
		blXML := measureBlood(t, "compress", xmlText, "", xmlIters, xmlTrials)
		rows = append(rows, row{fn: "compress_structured_semantic(xml)", size: sz.label, bytes: len(xmlText), lines: strings.Count(xmlText, "\n") + 1, goNs: goXML, blNs: blXML})
	}

	goEnabled := measureGo(func() uint64 {
		if compression.IsStructuredCompressionEnabled(ctx) {
			return 1
		}
		return 0
	}, 100*time.Millisecond)
	blEnabled := measureBlood(t, "is_enabled", "", "", 50000, 3)

	toggle := false
	goSet := measureGo(func() uint64 {
		toggle = !toggle
		compression.SetStructuredCompression(toggle)
		return 1
	}, 100*time.Millisecond)
	blSet := measureBlood(t, "set_override", "", "", 50000, 3)
	compression.SetStructuredCompression(true)

	for _, sz := range sizes {
		rows = append(rows, row{fn: "is_structured_compression_enabled", size: sz.label, bytes: 0, lines: 0, goNs: goEnabled, blNs: blEnabled})
		rows = append(rows, row{fn: "set_structured_compression", size: sz.label, bytes: 0, lines: 0, goNs: goSet, blNs: blSet})
	}
	for _, r := range rows {
		ratio := r.blNs / r.goNs
		t.Logf("BENCH fn=%s size=%s bytes=%d lines=%d go_ns_op=%.1f blood_ns_op=%.1f ratio_blood_over_go=%.2fx",
			r.fn, r.size, r.bytes, r.lines, r.goNs, r.blNs, ratio)
	}
}
