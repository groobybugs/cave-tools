//go:build parityblood

package webparity

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/tools/websearch"
)

func timeGo(iterations int, body func()) time.Duration {
	start := time.Now()
	for i := 0; i < iterations; i++ {
		body()
	}
	return time.Since(start)
}

func bloodBench(t *testing.T, fn string, size int, iterations int) time.Duration {
	t.Helper()
	reply := runProbe(t, "bench", map[string]any{"fn": fn, "size": size, "iters": iterations})
	if !reply.OK {
		t.Fatalf("bench %s failed: %s", fn, reply.Error)
	}
	var value struct {
		NS    uint64 `json:"ns"`
		Iters uint64 `json:"iters"`
	}
	if err := json.Unmarshal(reply.Value, &value); err != nil {
		t.Fatalf("decode bench: %v", err)
	}
	return time.Duration(value.NS)
}

func benchSizes() []int { return []int{1024, 102400, 5000000} }

func benchIters(size int) int {
	switch {
	case size <= 1024:
		return 200
	case size <= 102400:
		return 20
	default:
		return 2
	}
}

func TestBenchmarkSelectProvider(t *testing.T) {
	ctx := callCtx(map[string]string{})
	for _, size := range benchSizes() {
		query := strings.Repeat("abc hello ", size/10+1)[:size]
		iterations := benchIters(size)
		goTime := timeGo(iterations, func() { _ = websearch.SelectProvider(ctx, query, "") })
		bloodTime := bloodBench(t, "select_provider", size, iterations)
		t.Logf("select_provider size=%d iters=%d go=%s blood=%s ratio=%.2f", size, iterations, goTime, bloodTime, float64(bloodTime)/float64(goTime))
	}
}

func TestBenchmarkParseResponse(t *testing.T) {
	for _, size := range benchSizes() {
		text := strings.Repeat("x", size)
		body := `{"result":{"content":[{"type":"text","text":"` + text + `"}]}}`
		iterations := benchIters(size)
		goTime := timeGo(iterations, func() { _, _ = websearch.ParseWebsearchResponse(body) })
		bloodTime := bloodBench(t, "parse_response", size, iterations)
		t.Logf("parse_websearch_response size=%d iters=%d go=%s blood=%s ratio=%.2f", size, iterations, goTime, bloodTime, float64(bloodTime)/float64(goTime))
	}
}

// TestBenchmarkHTML covers the HTML converter, which Go keeps private: the Go
// column is the whole webfetch handler (fetch + convert + budget), the Blood
// column the whole Blood handler. Both fetch the same bytes from the fixture
// server; the Blood handler does not yet run the compression lane's budget.
func TestBenchmarkHTML(t *testing.T) {
	server := newFetchServer(t)
	for _, size := range benchSizes() {
		url := server.URL + "/sized?bytes=" + strconv.Itoa(size) + "&type=html"
		iterations := 1
		if size <= 102400 {
			iterations = benchIters(size)
		}
		goTime := timeGo(iterations, func() { _, _ = webfetchGo(t, url, nil) })
		cases := make([]map[string]any, iterations)
		for i := range cases {
			cases[i] = map[string]any{
				"args": map[string]any{"url": url, "redact_secrets": false},
				"env":  map[string]string{},
			}
		}
		bloodTime := timeGo(1, func() { _ = runProbe(t, "webfetch_handler_batch", map[string]any{"cases": cases}) })
		t.Logf("webfetch_handler(html) size=%d iters=%d go=%s blood=%s ratio=%.2f", size, iterations, goTime, bloodTime, float64(bloodTime)/float64(goTime))
	}
	for _, size := range benchSizes() {
		iterations := benchIters(size)
		bloodTime := bloodBench(t, "decode_utf8", size, iterations)
		t.Logf("decode_text_decoder size=%d iters=%d blood=%s", size, iterations, bloodTime)
	}
}
