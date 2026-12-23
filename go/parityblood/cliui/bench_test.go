//go:build parityblood

package cliui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// benchOp times one case inside each implementation and returns nanoseconds.
func benchOp(t *testing.T, client *procClient, caseName, text string, n, digits, iterations int64) int64 {
	t.Helper()
	resp, err := client.call(map[string]any{"fn": "bench", "args": map[string]any{
		"case": caseName, "text": text, "n": n, "digits": digits, "iterations": iterations,
	}})
	if err != nil {
		t.Fatalf("bench %s: %v", caseName, err)
	}
	var ns int64
	if err := jsonUnmarshal(resp.Result, &ns); err != nil {
		t.Fatalf("bench %s result %s: %v", caseName, resp.Result, err)
	}
	return ns
}

func jsonUnmarshal(raw []byte, out any) error {
	return json.Unmarshal(raw, out)
}

// benchPlainText builds a text of roughly size bytes with multi-byte characters.
func benchPlainText(size int) string {
	unit := "héllo wörld. 😀 second sentence.\n"
	var builder strings.Builder
	builder.Grow(size + len(unit))
	for builder.Len() < size {
		builder.WriteString(unit)
	}
	return builder.String()
}

// benchSchema builds a valid tool schema of roughly size bytes.
func benchSchema(size int) string {
	var builder strings.Builder
	builder.WriteString(`{"type":"object","properties":{`)
	index := 0
	for builder.Len() < size-64 {
		if index > 0 {
			builder.WriteString(",")
		}
		fmt.Fprintf(&builder, `"p%d":{"type":"string","description":"Field number %d.","default":"v%d"}`, index, index, index)
		index++
	}
	builder.WriteString(`},"required":["p0"]}`)
	return builder.String()
}

var benchSizes = []struct {
	name string
	size int
}{
	{"1KB", 1024},
	{"100KB", 100 * 1024},
	{"5MB", 5 * 1024 * 1024},
}

var benchTextCases = []string{
	"first_sentence", "base64_byte_length", "js_slice", "visible_len", "pad",
	"js_stringify_str", "trim_zero_fraction",
}

var benchSchemaCases = []string{"parse_tool_schema", "tool_help", "parse_tool_args"}

var benchScalarCases = []string{
	"format_compact", "js_to_fixed", "go_format_g", "js_math_round", "js_number_to_string",
}

func iterationsFor(size int) int64 {
	switch {
	case size <= 2048:
		return 2000
	case size <= 200*1024:
		return 200
	default:
		return 4
	}
}

func TestBenchmarkReport(t *testing.T) {
	for _, size := range benchSizes {
		plain := benchPlainText(size.size)
		schema := benchSchema(size.size)
		for _, caseName := range benchTextCases {
			iterations := iterationsFor(size.size)
			goNs := benchOp(t, sharedGo, caseName, plain, 123456789, 1, iterations)
			bloodNs := benchOp(t, sharedBlood, caseName, plain, 123456789, 1, iterations)
			t.Logf("%-18s %-6s go=%10s blood=%10s ratio=%.2f", caseName, size.name, perOp(goNs, iterations), perOp(bloodNs, iterations), ratio(bloodNs, goNs))
		}
		numeric := strings.Repeat("7", size.size)
		{
			iterations := iterationsFor(size.size)
			goNs := benchOp(t, sharedGo, "js_to_number", numeric, 123456789, 1, iterations)
			bloodNs := benchOp(t, sharedBlood, "js_to_number", numeric, 123456789, 1, iterations)
			t.Logf("%-18s %-6s go=%10s blood=%10s ratio=%.2f", "js_to_number", size.name, perOp(goNs, iterations), perOp(bloodNs, iterations), ratio(bloodNs, goNs))
		}
		for _, caseName := range benchSchemaCases {
			iterations := iterationsFor(size.size)
			goNs := benchOp(t, sharedGo, caseName, schema, 123456789, 1, iterations)
			bloodNs := benchOp(t, sharedBlood, caseName, schema, 123456789, 1, iterations)
			t.Logf("%-18s %-6s go=%10s blood=%10s ratio=%.2f", caseName, size.name, perOp(goNs, iterations), perOp(bloodNs, iterations), ratio(bloodNs, goNs))
		}
	}
	for _, caseName := range benchScalarCases {
		iterations := int64(100000)
		goNs := benchOp(t, sharedGo, caseName, "", 123456789, 1, iterations)
		bloodNs := benchOp(t, sharedBlood, caseName, "", 123456789, 1, iterations)
		t.Logf("%-18s %-6s go=%10s blood=%10s ratio=%.2f", caseName, "scalar", perOp(goNs, iterations), perOp(bloodNs, iterations), ratio(bloodNs, goNs))
	}
}

func perOp(ns, iterations int64) string {
	per := float64(ns) / float64(iterations)
	switch {
	case per >= 1e6:
		return fmt.Sprintf("%.2fms", per/1e6)
	case per >= 1e3:
		return fmt.Sprintf("%.2fus", per/1e3)
	}
	return fmt.Sprintf("%.0fns", per)
}

func ratio(bloodNs, goNs int64) float64 {
	if goNs <= 0 {
		return 0
	}
	return float64(bloodNs) / float64(goNs)
}
