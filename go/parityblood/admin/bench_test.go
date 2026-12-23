//go:build parityblood

package adminparity

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/tools/compress"
	"github.com/groobybugs/cave-tools/go/internal/tools/configure"
	"github.com/groobybugs/cave-tools/go/internal/tools/status"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

type benchReply struct {
	NS       uint64 `json:"ns"`
	Iters    uint64 `json:"iters"`
	Checksum int64  `json:"checksum"`
}

func makeBenchLog(size int) string {
	var b strings.Builder
	for i := 0; b.Len() < size; i++ {
		if i%5 == 4 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "2026-12-23T10:00:00Z INFO GET /api/users/%d 200 12ms req=%d user=42\n", i, i)
	}
	s := b.String()
	if len(s) > size {
		s = s[:size]
	}
	return s
}

func benchIters(tool string, size int) int {
	switch tool {
	case "definition":
		return 20000
	case "status":
		return 500
	case "compress":
		if size <= 1024 {
			return 500
		}
		if size <= 100*1024 {
			return 10
		}
		return 1
	default:
		if size <= 1024 {
			return 300
		}
		if size <= 100*1024 {
			return 3
		}
		return 1
	}
}

func callGoBench(tool, which, text string) (int64, int) {
	ctx := context.Background()
	switch tool {
	case "definition":
		var defName, schema, desc string
		switch which {
		case "compress":
			defName, schema, desc = compress.Tool.Name, string(compress.Tool.InputSchema), compress.Tool.Description
		case "status":
			defName, schema, desc = status.Tool.Name, string(status.Tool.InputSchema), status.Tool.Description
		default:
			defName, schema, desc = configure.Tool.Name, string(configure.Tool.InputSchema), configure.Tool.Description
		}
		return int64(len(defName) + len(schema) + len(desc)), 0
	case "compress":
		result, err := compress.Tool.Handler(ctx, map[string]any{"text": text})
		if err != nil {
			return -1, 1
		}
		return resultChecksum(result), 0
	case "status":
		result, err := status.Tool.Handler(ctx, map[string]any{})
		if err != nil {
			return -1, 1
		}
		return resultChecksum(result), 0
	default:
		result, err := configure.Tool.Handler(ctx, map[string]any{
			"action": "set_budget", "tool_name": text,
			"max_lines": "40", "head_lines": "10", "tail_lines": "10",
		})
		if err != nil {
			return -1, 1
		}
		return resultChecksum(result), 0
	}
}

func resultChecksum(r types.ToolResult) int64 {
	if len(r.Content) == 1 {
		if t, ok := r.Content[0].(types.TextContent); ok {
			return int64(len(t.Text))
		}
	}
	return 0
}

func medianFloat(vals []float64) float64 {
	sort.Float64s(vals)
	return vals[len(vals)/2]
}

// TestBenchmarks compares each public Blood function (definition and handle)
// against its Go reference at 1 KB, 100 KB and 5 MB input sizes and logs the
// nanoseconds per operation.
func TestBenchmarks(t *testing.T) {
	se := newScenarioEnv(t, false, nil)
	sizes := []int{1024, 100 * 1024, 5 * 1024 * 1024}
	t.Logf("%-10s %-10s %8s %14s %14s %8s", "function", "input", "iters", "blood_ns/op", "go_ns/op", "ratio")

	for _, which := range []string{"compress", "status", "configure"} {
		for _, size := range sizes {
			iters := benchIters("definition", size)
			req := probeRequest{Fn: "bench", Args: map[string]any{
				"tool": "definition", "which": which, "iters": iters,
			}}
			bloodVals := []float64{}
			for rep := 0; rep < 3; rep++ {
				replies := runBloodProbe(t, se, []probeRequest{req})
				var br benchReply
				if err := json.Unmarshal(replies[0].Value, &br); err != nil {
					t.Fatalf("decode blood bench: %v", err)
				}
				bloodVals = append(bloodVals, float64(br.NS)/float64(br.Iters))
			}
			goVals := []float64{}
			for rep := 0; rep < 3; rep++ {
				start := time.Now()
				checksum := int64(0)
				for i := 0; i < iters; i++ {
					c, _ := callGoBench("definition", which, "")
					checksum += c
				}
				_ = checksum
				goVals = append(goVals, float64(time.Since(start).Nanoseconds())/float64(iters))
			}
			bmed := medianFloat(bloodVals)
			gmed := medianFloat(goVals)
			t.Logf("%-10s %-10s %8d %14.1f %14.1f %8.2f", "definition:"+which, "n/a", iters, bmed, gmed, bmed/gmed)
		}
	}

	for _, tool := range []string{"compress", "status", "configure"} {
		for _, size := range sizes {
			iters := benchIters(tool, size)
			text := makeBenchLog(size)
			if tool == "configure" {
				text = strings.Repeat("bench_tool_name_", size/16+1)
				if len(text) > size {
					text = text[:size]
				}
			}
			// status ignores its arguments; the payload still carries the input.
			benchText := text
			if tool == "status" {
				benchText = makeBenchLog(size)
			}
			req := probeRequest{Fn: "bench", Args: map[string]any{
				"tool": tool, "text": benchText, "iters": iters,
			}}
			reps := 3
			if size > 1024*1024 {
				reps = 2
			}
			bloodVals := []float64{}
			for rep := 0; rep < reps; rep++ {
				replies := runBloodProbe(t, se, []probeRequest{req})
				var br benchReply
				if err := json.Unmarshal(replies[0].Value, &br); err != nil {
					t.Fatalf("decode blood bench %s: %v", tool, err)
				}
				bloodVals = append(bloodVals, float64(br.NS)/float64(br.Iters))
			}
			goVals := []float64{}
			for rep := 0; rep < reps; rep++ {
				var goText string
				if tool == "configure" {
					goText = text
				} else if tool == "compress" {
					goText = text
				}
				start := time.Now()
				checksum := int64(0)
				for i := 0; i < iters; i++ {
					c, _ := callGoBench(tool, "", goText)
					checksum += c
				}
				_ = checksum
				goVals = append(goVals, float64(time.Since(start).Nanoseconds())/float64(iters))
			}
			bmed := medianFloat(bloodVals)
			gmed := medianFloat(goVals)
			label := fmt.Sprintf("%d", size)
			t.Logf("%-10s %-10s %8d %14.1f %14.1f %8.2f", tool+".handle", label, iters, bmed, gmed, bmed/gmed)
		}
	}
}
