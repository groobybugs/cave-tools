//go:build parityblood

package jobsparity

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

// TestGetJobBenchmark200 measures 200 consecutive get_job calls: Go's shared
// package db, the Blood probe opening the database per call ("before"), and
// the Blood probe reusing one connection ("after"). Numbers are reported, not
// asserted: timing assertions are flaky on shared machines.
func TestGetJobBenchmark200(t *testing.T) {
	resetGoJobs(t)
	if err := storage.InsertJob(storage.JobRecord{
		JobID: "bench-job", Pid: deadPID(), SessionID: "bench", Command: "bench",
		StartedAt: 1, State: storage.JobRunning, LogPath: runtime.LogPathFor("bench-job"),
	}); err != nil {
		t.Fatalf("insert bench job: %v", err)
	}
	// Warm Go's connection.
	if _, err := storage.GetJob("bench-job"); err != nil {
		t.Fatalf("warm: %v", err)
	}
	const n = 200
	start := time.Now()
	for i := 0; i < n; i++ {
		if _, err := storage.GetJob("bench-job"); err != nil {
			t.Fatalf("get job: %v", err)
		}
	}
	goElapsed := time.Since(start)

	dataDir := probeDataDir(t, "bench")
	resps := runProbe(t, dataDir, tempRoot, []probeRequest{
		{Fn: "insert_job", Args: map[string]any{
			"jobId": "bench-job", "pid": deadPID(), "sessionId": "bench", "command": "bench",
			"startedAt": 1, "state": "running", "logPath": ""}},
		{Fn: "bench_get_job", Args: map[string]any{"n": n, "mode": "open", "jobId": "bench-job"}},
		{Fn: "bench_get_job", Args: map[string]any{"n": n, "mode": "shared", "jobId": "bench-job"}},
	})
	mustProbe(t, resps[0])
	for _, idx := range []int{1, 2} {
		var parsed struct {
			NS int64 `json:"ns"`
		}
		if err := json.Unmarshal(mustProbe(t, resps[idx]), &parsed); err != nil {
			t.Fatalf("decode bench: %v", err)
		}
		if parsed.NS <= 0 {
			t.Fatalf("bench %d gave %d ns", idx, parsed.NS)
		}
		if idx == 1 {
			t.Logf("200 get_job calls: go(shared)=%v blood(open per call)=%v", goElapsed, time.Duration(parsed.NS))
		} else {
			t.Logf("200 get_job calls: blood(one connection)=%v", time.Duration(parsed.NS))
		}
	}
	_ = os.RemoveAll(dataDir)
}
