//go:build parityblood

package statsparity

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

type benchReply struct {
	NS       uint64 `json:"ns"`
	Iters    int64  `json:"iters"`
	Checksum int64  `json:"checksum"`
}

func makeLogText(size int) string {
	var b strings.Builder
	for i := 0; b.Len() < size; i++ {
		if i%5 == 4 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "2026-08-21T10:00:00Z INFO GET /api/users 200 12ms req=%d user=42\n", i)
	}
	s := b.String()
	if len(s) > size {
		s = s[:size]
	}
	return s
}

func makeJSONText(size int) string {
	var b strings.Builder
	b.WriteString("{\n  \"items\": [")
	for i := 0; b.Len() < size-32; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "\n    {\"id\": %d, \"name\": \"row %d\"}", i, i)
	}
	b.WriteString("\n  ]")
	for b.Len() < size-1 {
		b.WriteByte(' ')
	}
	b.WriteString("\n}")
	return b.String()
}

func makeJSONLText(size int) string {
	var b strings.Builder
	for i := 0; b.Len() < size-8; i++ {
		fmt.Fprintf(&b, "{ \"id\": %d, \"name\": \"row %d\" }\n", i, i)
	}
	s := b.String()
	if len(s) > size {
		s = s[:size]
	}
	return s
}

func makeXMLText(size int) string {
	var b strings.Builder
	b.WriteString("<root>\n")
	for i := 0; b.Len() < size-16; i++ {
		fmt.Fprintf(&b, "  <row id=\"%d\">  value %d  </row>\n", i, i)
	}
	b.WriteString("</root>")
	return b.String()
}

func benchInputFor(op string, size int) string {
	switch op {
	case "compact_json":
		return makeJSONText(size)
	case "compact_jsonl":
		return makeJSONLText(size)
	case "extract_structured_data":
		return makeXMLText(size)
	default:
		return makeLogText(size)
	}
}

func benchIters(op string, size int) int64 {
	if size <= 1024 {
		if op == "apply_budget" || op == "get_file_hash" || op == "update_file_cache" {
			return 200
		}
		return 2000
	}
	if size <= 100*1024 {
		if op == "apply_budget" || op == "get_file_hash" || op == "update_file_cache" {
			return 20
		}
		return 100
	}
	return 3
}

func goBenchOnce(ctx context.Context, op, text, path string) int64 {
	switch op {
	case "strip_ansi":
		return int64(len(compression.StripAnsi(text)))
	case "collapse_blank_lines":
		return int64(len(compression.CollapseBlankLines(text)))
	case "collapse_repeated_lines":
		return int64(len(compression.CollapseRepeatedLines(text)))
	case "truncate_lines":
		return int64(len(compression.TruncateLines(text, 500, 200, 100)))
	case "truncate_long_output":
		return int64(len(compression.TruncateLongOutput(text)))
	case "truncate_chars":
		return int64(len(compression.TruncateChars(text, 6000, 15, 35)))
	case "compact_json":
		if r := compression.CompactJSON(text); r != nil {
			return int64(len(*r))
		}
		return 0
	case "compact_jsonl":
		if r := compression.CompactJSONL(text); r != nil {
			return int64(len(*r))
		}
		return 0
	case "extract_structured_data":
		return int64(len(compression.ExtractStructuredData(text, "ls")))
	case "fits_budget":
		if compression.FitsBudget(text, "bash") {
			return 1
		}
		return 0
	case "budgeted_text":
		return int64(len(compression.BudgetedText(text, "bash")))
	case "apply_budget":
		return int64(len(compression.ApplyBudget(ctx, text, "bash")))
	case "hash_content":
		return int64(len(compression.HashContent([]byte(text))))
	case "strip_leading_rtk":
		v, ok := compression.StripLeadingRtk(text)
		n := int64(len(v))
		if ok {
			n++
		}
		return n
	case "get_file_hash":
		if h := compression.GetFileHash(path); h != nil {
			return int64(len(*h))
		}
		return 0
	case "update_file_cache":
		m := 1.0
		compression.UpdateFileCache(ctx, path, "bench", compression.FileCacheUpdate{
			Content: []byte(text),
			MtimeMs: &m,
		})
		return int64(len(text))
	case "redact_secrets":
		return int64(len(compression.RedactSecrets(text)))
	case "collapse_repetition":
		return int64(len(compression.CollapseRepetition(text)))
	case "archive_handle":
		if compression.ArchiveHandle(text, "", "bench:archive") != "" {
			return 1
		}
		return 0
	}
	return 0
}

func TestBenchmarkComparison(t *testing.T) {
	if os.Getenv("STATS_BENCH") != "1" {
		t.Skip("set STATS_BENCH=1 to run the Blood/Go benchmark comparison")
	}
	pe := newProbeEnv(t)
	ctx := context.Background()
	sizes := []int{1024, 100 * 1024, 5 * 1024 * 1024}
	ops := []string{
		"strip_ansi",
		"collapse_blank_lines",
		"collapse_repeated_lines",
		"truncate_lines",
		"truncate_long_output",
		"truncate_chars",
		"compact_json",
		"compact_jsonl",
		"extract_structured_data",
		"fits_budget",
		"budgeted_text",
		"apply_budget",
		"hash_content",
		"strip_leading_rtk",
		"get_file_hash",
		"update_file_cache",
		"redact_secrets",
		"collapse_repetition",
		"archive_handle",
	}
	for _, size := range sizes {
		filePath := filepath.Join(t.TempDir(), fmt.Sprintf("bench-%d.txt", size))
		fileText := makeLogText(size)
		if err := os.WriteFile(filePath, []byte(fileText), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, op := range ops {
			text := benchInputFor(op, size)
			if op == "get_file_hash" {
				text = fileText
			}
			iters := benchIters(op, size)
			if op == "apply_budget" {
				compression.ResetStats(ctx)
			}
			raw := runProbe(t, pe.env, "bench", map[string]any{
				"op": op, "text": text, "tool": "bash", "iters": iters, "path": filePath,
			})
			var br benchReply
			decodeValue(t, raw, &br)
			if br.Iters != iters {
				t.Fatalf("%s/%d: iters = %d, want %d", op, size, br.Iters, iters)
			}

			if op == "apply_budget" {
				compression.ResetStats(ctx)
			}
			checksum := int64(0)
			start := time.Now()
			for i := int64(0); i < iters; i++ {
				checksum += goBenchOnce(ctx, op, text, filePath)
			}
			goNS := time.Since(start).Nanoseconds()
			if checksum != br.Checksum {
				t.Fatalf("%s/%d: checksum mismatch go=%d blood=%d", op, size, checksum, br.Checksum)
			}
			bloodPer := float64(br.NS) / float64(iters)
			goPer := float64(goNS) / float64(iters)
			ratio := 0.0
			if goPer > 0 {
				ratio = bloodPer / goPer
			}
			fmt.Printf("BENCH op=%-24s size=%-7d iters=%-4d blood_ns=%-12d go_ns=%-12d blood_ns_per_op=%-12.1f go_ns_per_op=%-12.1f ratio=%.2f\n",
				op, size, iters, br.NS, goNS, bloodPer, goPer, ratio)
		}
	}
}
