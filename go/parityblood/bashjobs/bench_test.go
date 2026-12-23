//go:build parityblood

package bashjobsparity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type benchReply struct {
	NS   int64  `json:"ns"`
	Sink uint64 `json:"sink"`
}

func runBenchBoth(t *testing.T, d sideDirs, target string, inner map[string]any, iters int) (goNS, bloodNS int64, goSink, bloodSink uint64) {
	t.Helper()
	req := map[string]any{
		"fn": "bench",
		"args": map[string]any{
			"target": target,
			"iters":  iters,
			"args":   inner,
		},
	}
	goResps, bloodResps := runBoth(t, d, []map[string]any{req})
	var g, b benchReply
	if err := json.Unmarshal(mustResult(t, goResps[0]), &g); err != nil {
		t.Fatalf("decode go bench %s: %v", target, err)
	}
	if err := json.Unmarshal(mustResult(t, bloodResps[0]), &b); err != nil {
		t.Fatalf("decode blood bench %s: %v", target, err)
	}
	if g.NS <= 0 || b.NS <= 0 {
		t.Fatalf("non-positive bench ns %s: go=%d blood=%d", target, g.NS, b.NS)
	}
	return g.NS, b.NS, g.Sink, b.Sink
}

func benchIters(target, size string) int {
	if len(target) >= 10 && target[:10] == "definition" {
		return 10000
	}
	switch target {
	case "handle_start":
		switch size {
		case "1KB":
			return 1000
		case "100KB":
			return 50
		default:
			return 5
		}
	case "handle_status":
		switch size {
		case "1KB":
			return 100
		case "100KB":
			return 50
		default:
			return 10
		}
	default:
		switch size {
		case "1KB":
			return 500
		case "100KB":
			return 100
		default:
			return 5
		}
	}
}

func benchLogData(size int) string {
	unit := "0123456789ablmnopqrstuvwxyz\n"
	var b strings.Builder
	b.Grow(size + len(unit))
	for b.Len() < size {
		b.WriteString(unit)
	}
	return b.String()[:size]
}

func TestPublicFunctionBenchmarks(t *testing.T) {
	sizes := []struct {
		name string
		n    int
	}{
		{"1KB", 1024},
		{"100KB", 100 * 1024},
		{"5MB", 5 * 1024 * 1024},
	}
	type row struct {
		fn      string
		size    string
		iters   int
		goNS    int64
		bloodNS int64
	}
	var rows []row
	for _, sz := range sizes {
		d := newSideDirs(t, "bench-"+sz.name)
		logPath := filepath.Join(d.shared, "bench.log")
		if err := os.WriteFile(logPath, []byte(benchLogData(sz.n)), 0o600); err != nil {
			t.Fatalf("write bench log %s: %v", sz.name, err)
		}
		jobID := "j-bench-" + sz.name
		setup := []map[string]any{
			req("fixture_insert_jobs", map[string]any{"jobs": []any{map[string]any{
				"jobId": jobID, "pid": 4242, "sessionId": "bench", "command": "cmd",
				"startedAt": 1000, "endedAt": 5000, "exitCode": 0, "state": "exited", "logPath": logPath,
			}}}),
		}
		goSetup, bloodSetup := runBoth(t, d, setup)
		compareResponses(t, "bench setup "+sz.name, goSetup, bloodSetup)

		big := strings.Repeat("x", sz.n)
		cases := []struct {
			target string
			inner  map[string]any
		}{
			{"definition_start", map[string]any{}},
			{"definition_status", map[string]any{}},
			{"definition_stop", map[string]any{}},
			{"handle_start", map[string]any{"command": big, "description": "d", "workdir": "/definitely/not/here"}},
			{"handle_status", map[string]any{"jobId": jobID}},
			{"handle_stop", map[string]any{"signal": big, "jobId": "j-x"}},
		}
		for _, c := range cases {
			iters := benchIters(c.target, sz.name)
			goNS, bloodNS, goSink, bloodSink := runBenchBoth(t, d, c.target, c.inner, iters)
			rows = append(rows, row{c.target, sz.name, iters, goNS, bloodNS})
			goPer := float64(goNS) / float64(iters)
			bloodPer := float64(bloodNS) / float64(iters)
			t.Logf("BENCH fn=%-20s size=%-5s iters=%-5d go_ns_per_op=%12.1f blood_ns_per_op=%12.1f blood_over_go=%.2fx go_sink=%d blood_sink=%d",
				c.target, sz.name, iters, goPer, bloodPer, bloodPer/goPer, goSink, bloodSink)
		}
	}
	for _, r := range rows {
		if r.goNS <= 0 || r.bloodNS <= 0 {
			t.Fatalf("bad row %+v", r)
		}
	}
}
