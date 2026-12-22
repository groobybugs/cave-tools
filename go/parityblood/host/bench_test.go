//go:build parityblood

package hostparity

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

func medianDuration(values []time.Duration) time.Duration {
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted)%2 == 1 {
		return sorted[len(sorted)/2]
	}
	return (sorted[len(sorted)/2-1] + sorted[len(sorted)/2]) / 2
}

func formatMillis(values []time.Duration) string {
	parts := make([]string, len(values))
	for i, value := range values {
		parts[i] = fmt.Sprintf("%.3f", float64(value)/float64(time.Millisecond))
	}
	return strings.Join(parts, ",")
}

func measureColdStart(t *testing.T, label, bin string, runs int) []time.Duration {
	t.Helper()
	durations := make([]time.Duration, 0, runs)
	for i := 0; i < runs; i++ {
		env := mcpEnv(t)
		env["PARITY_MCP_ENV"] = "hello-mcp-env"
		start := time.Now()
		client := startMCPClient(t, fmt.Sprintf("%s-cold-%d", label, i), bin, env)
		if err := client.Send(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params": map[string]any{
				"protocolVersion": "2025-06-18",
				"capabilities":    map[string]any{},
				"clientInfo":      map[string]any{"name": "bench", "version": "0"},
			},
		}); err != nil {
			t.Fatalf("%s cold start %d: initialize write: %v", label, i, err)
		}
		resp, line := client.Recv(5 * time.Second)
		elapsed := time.Since(start)
		if resp["result"] == nil {
			t.Fatalf("%s cold start %d: bad initialize response %s", label, i, line)
		}
		durations = append(durations, elapsed)
		client.Close()
	}
	return durations
}

func measureTrueCalls(t *testing.T, label string, client *mcpClient, runs int) []time.Duration {
	t.Helper()
	durations := make([]time.Duration, 0, runs)
	for i := 0; i < runs; i++ {
		start := time.Now()
		resp, _ := client.ToolCall(100+i, "cave__bash", map[string]any{"command": "true", "description": "true"})
		elapsed := time.Since(start)
		if got := extractToolText(t, resp); got != "(no output)" {
			t.Fatalf("%s true call %d text = %q", label, i, got)
		}
		durations = append(durations, elapsed)
	}
	return durations
}

func TestBenchColdStartAndTrueCalls(t *testing.T) {
	const runs = 30

	goCold := measureColdStart(t, "go", goBinary, runs)
	bloodCold := measureColdStart(t, "blood", bloodBin, runs)
	goColdMedian := medianDuration(goCold)
	bloodColdMedian := medianDuration(bloodCold)
	goColdStats := summarizeLatencies(goCold)
	bloodColdStats := summarizeLatencies(bloodCold)
	t.Logf("cold_start initialize response go n=%d median=%.3fms p90=%.3fms p99=%.3fms all=[%s]", runs, float64(goColdMedian)/float64(time.Millisecond), float64(goColdStats.P90)/float64(time.Millisecond), float64(goColdStats.P99)/float64(time.Millisecond), formatMillis(goCold))
	t.Logf("cold_start initialize response blood n=%d median=%.3fms p90=%.3fms p99=%.3fms all=[%s]", runs, float64(bloodColdMedian)/float64(time.Millisecond), float64(bloodColdStats.P90)/float64(time.Millisecond), float64(bloodColdStats.P99)/float64(time.Millisecond), formatMillis(bloodCold))

	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)
	goTrue := measureTrueCalls(t, "go", goClient, runs)
	bloodTrue := measureTrueCalls(t, "blood", bloodClient, runs)
	goTrueMedian := medianDuration(goTrue)
	bloodTrueMedian := medianDuration(bloodTrue)
	goTrueStats := summarizeLatencies(goTrue)
	bloodTrueStats := summarizeLatencies(bloodTrue)
	t.Logf("tools/call cave__bash true go n=%d median=%.3fms p90=%.3fms p99=%.3fms all=[%s]", runs, float64(goTrueMedian)/float64(time.Millisecond), float64(goTrueStats.P90)/float64(time.Millisecond), float64(goTrueStats.P99)/float64(time.Millisecond), formatMillis(goTrue))
	t.Logf("tools/call cave__bash true blood n=%d median=%.3fms p90=%.3fms p99=%.3fms all=[%s]", runs, float64(bloodTrueMedian)/float64(time.Millisecond), float64(bloodTrueStats.P90)/float64(time.Millisecond), float64(bloodTrueStats.P99)/float64(time.Millisecond), formatMillis(bloodTrue))
}
