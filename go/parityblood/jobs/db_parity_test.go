//go:build parityblood

package jobsparity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

// resetGoJobs empties the Go-side job table and jobs directory so the fixture
// matches the probe's fresh data dir.
func resetGoJobs(t *testing.T) {
	t.Helper()
	jobs, err := storage.ListJobs(nil)
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	for _, j := range jobs {
		if err := storage.DeleteJob(j.JobID); err != nil {
			t.Fatalf("delete job: %v", err)
		}
	}
	if err := os.RemoveAll(storage.JobsDir()); err != nil {
		t.Fatalf("remove jobs dir: %v", err)
	}
	if err := os.MkdirAll(storage.JobsDir(), 0o700); err != nil {
		t.Fatalf("mkdir jobs: %v", err)
	}
}

func sortedJobIDs(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("decode job list: %v", err)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row["jobId"].(string))
	}
	sort.Strings(ids)
	return ids
}

// TestListPruneStopParity drives list_session_jobs, prune_jobs and stop_job
// over the same fixture rows in the Go and Blood databases.
func TestListPruneStopParity(t *testing.T) {
	resetGoJobs(t)
	dataDir := probeDataDir(t, "prunelist")
	workDir := t.TempDir()
	now := time.Now().UnixMilli()

	type fixture struct {
		id        string
		pid       int64
		startedAt int64
		state     string
		logBody   string
		ended     bool
		sidecar   bool
	}
	fixtures := []fixture{
		{id: "j-old-exited", startedAt: now - 10000, state: "exited", ended: true, logBody: "old\n"},
		{id: "j-old-killed", startedAt: now - 9000, state: "killed", ended: true, logBody: "old\n", sidecar: true},
		{id: "j-fresh-running", startedAt: now - 2000, state: "running", logBody: "fresh\n"},
		{id: "j-fresh-exited", startedAt: now - 1000, state: "exited", ended: true, logBody: "fresh\n"},
	}
	for _, f := range fixtures {
		f := f
		logPath := filepath.Join(storage.JobsDir(), f.id+".log")
		if err := os.WriteFile(logPath, []byte(f.logBody), 0o600); err != nil {
			t.Fatalf("write log: %v", err)
		}
		old := time.UnixMilli(now - 10000)
		if f.startedAt < now-5000 {
			if err := os.Chtimes(logPath, old, old); err != nil {
				t.Fatalf("chtimes: %v", err)
			}
		}
		var endedAt *int64
		if f.ended {
			endedAt = ptrInt64(f.startedAt + 100)
		}
		if err := storage.InsertJob(storage.JobRecord{
			JobID: f.id, Pid: deadPID(), SessionID: "prune-s", Command: "cmd",
			StartedAt: f.startedAt, EndedAt: endedAt, State: storage.JobState(f.state), LogPath: logPath,
		}); err != nil {
			t.Fatalf("insert %s: %v", f.id, err)
		}
		if f.sidecar {
			resultPath := runtime.ResultPathFor(f.id)
			if err := os.WriteFile(resultPath, []byte("{}\n"), 0o600); err != nil {
				t.Fatalf("write result: %v", err)
			}
			if err := os.Chtimes(resultPath, old, old); err != nil {
				t.Fatalf("chtimes result: %v", err)
			}
		}
	}
	orphanOld := filepath.Join(storage.JobsDir(), "j-orphan-old.log")
	orphanFresh := filepath.Join(storage.JobsDir(), "j-orphan-fresh.log")
	for _, f := range []string{orphanOld, orphanFresh} {
		if err := os.WriteFile(f, []byte("orphan\n"), 0o600); err != nil {
			t.Fatalf("write orphan: %v", err)
		}
	}
	old := time.UnixMilli(now - 10000)
	if err := os.Chtimes(orphanOld, old, old); err != nil {
		t.Fatalf("chtimes orphan: %v", err)
	}

	// Mirror the fixture into the probe's data dir.
	reqs := make([]probeRequest, 0, 12)
	for _, f := range fixtures {
		var ended any
		if f.ended {
			ended = f.startedAt + 100
		}
		reqs = append(reqs, probeRequest{Fn: "insert_job", Args: map[string]any{
			"jobId": f.id, "pid": deadPID(), "sessionId": "prune-s", "command": "cmd",
			"startedAt": f.startedAt, "endedAt": ended, "state": f.state,
			"logPath": filepath.Join(dataDir, "jobs", f.id+".log"),
		}})
	}
	reqs = append(reqs,
		probeRequest{Fn: "list_session_jobs", Args: map[string]any{"sessionId": "prune-s"}},
		probeRequest{Fn: "stop_job", Args: map[string]any{"jobId": "j-old-exited", "signal": "SIGTERM"}},
		probeRequest{Fn: "stop_job", Args: map[string]any{"jobId": "j-missing", "signal": nil}},
		probeRequest{Fn: "prune_jobs", Args: map[string]any{"maxAgeMs": 5000}},
		probeRequest{Fn: "list_jobs"},
	)
	for _, f := range fixtures {
		reqs = append(reqs, probeRequest{Fn: "file_exists", Args: map[string]any{"path": filepath.Join(dataDir, "jobs", f.id+".log")}})
	}
	reqs = append(reqs,
		probeRequest{Fn: "file_exists", Args: map[string]any{"path": filepath.Join(dataDir, "jobs", "j-orphan-old.log")}},
		probeRequest{Fn: "file_exists", Args: map[string]any{"path": filepath.Join(dataDir, "jobs", "j-orphan-fresh.log")}},
	)
	// The probe needs the same files in its data dir.
	bloodJobs := filepath.Join(dataDir, "jobs")
	if err := os.MkdirAll(bloodJobs, 0o700); err != nil {
		t.Fatalf("mkdir blood jobs: %v", err)
	}
	for _, f := range fixtures {
		path := filepath.Join(bloodJobs, f.id+".log")
		if err := os.WriteFile(path, []byte(f.logBody), 0o600); err != nil {
			t.Fatalf("write blood log: %v", err)
		}
		if f.startedAt < now-5000 {
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatalf("chtimes blood log: %v", err)
			}
		}
		if f.sidecar {
			sidecar := filepath.Join(bloodJobs, f.id+".result.json")
			if err := os.WriteFile(sidecar, []byte("{}\n"), 0o600); err != nil {
				t.Fatalf("write blood result: %v", err)
			}
			if err := os.Chtimes(sidecar, old, old); err != nil {
				t.Fatalf("chtimes blood result: %v", err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(bloodJobs, "j-orphan-old.log"), []byte("orphan\n"), 0o600); err != nil {
		t.Fatalf("write blood orphan: %v", err)
	}
	if err := os.Chtimes(filepath.Join(bloodJobs, "j-orphan-old.log"), old, old); err != nil {
		t.Fatalf("chtimes blood orphan: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bloodJobs, "j-orphan-fresh.log"), []byte("orphan\n"), 0o600); err != nil {
		t.Fatalf("write blood orphan: %v", err)
	}
	resps := runProbe(t, dataDir, workDir, reqs)
	for i := 0; i < len(fixtures); i++ {
		mustProbe(t, resps[i])
	}

	// List parity (reconciled, sorted).
	goJobs, err := runtime.ListSessionJobs("prune-s")
	if err != nil {
		t.Fatalf("ListSessionJobs: %v", err)
	}
	ids := make([]string, 0, len(goJobs))
	for _, j := range goJobs {
		ids = append(ids, j.JobID)
	}
	sort.Strings(ids)
	bloodIDs := sortedJobIDs(t, mustProbe(t, resps[len(fixtures)]))
	wantIDs, _ := json.Marshal(ids)
	gotIDs, _ := json.Marshal(bloodIDs)
	compareJSON(t, "session list ids", wantIDs, gotIDs)

	// Stop parity for an exited row and a missing row.
	goStopped, err := runtime.StopJob("j-old-exited", "SIGTERM")
	if err != nil || goStopped == nil || goStopped.State != storage.JobExited {
		t.Fatalf("StopJob(exited) = %+v, %v", goStopped, err)
	}
	bloodStopped := decodeJob(t, mustProbe(t, resps[len(fixtures)+1]))
	if bloodStopped["state"] != "exited" {
		t.Fatalf("blood StopJob(exited) = %v", bloodStopped)
	}
	if goMissing, err := runtime.StopJob("j-missing", "SIGTERM"); err != nil || goMissing != nil {
		t.Fatalf("StopJob(missing) = %+v, %v", goMissing, err)
	}
	if string(mustProbe(t, resps[len(fixtures)+2])) != "null" {
		t.Fatalf("blood StopJob(missing) = %s", mustProbe(t, resps[len(fixtures)+2]))
	}

	// Prune parity.
	goRemoved, err := runtime.PruneJobs(5000)
	if err != nil {
		t.Fatalf("PruneJobs: %v", err)
	}
	var bloodRemoved int64
	if err := json.Unmarshal(mustProbe(t, resps[len(fixtures)+3]), &bloodRemoved); err != nil {
		t.Fatalf("decode removed: %v", err)
	}
	if int64(goRemoved) != bloodRemoved || goRemoved != 2 {
		t.Fatalf("prune removed: go %d, blood %d, want 2", goRemoved, bloodRemoved)
	}
	goRemaining, err := storage.ListJobs(nil)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	goRemainingIDs := make([]string, 0, len(goRemaining))
	for _, j := range goRemaining {
		goRemainingIDs = append(goRemainingIDs, j.JobID)
	}
	sort.Strings(goRemainingIDs)
	wantRemaining, _ := json.Marshal(goRemainingIDs)
	gotRemaining, _ := json.Marshal(sortedJobIDs(t, mustProbe(t, resps[len(fixtures)+4])))
	compareJSON(t, "remaining rows", wantRemaining, gotRemaining)

	// File cleanup parity: old row files and the old orphan go, fresh ones stay.
	fileStart := len(fixtures) + 5
	for i, f := range fixtures {
		wantGone := f.startedAt < now-5000
		var bloodExists bool
		if err := json.Unmarshal(mustProbe(t, resps[fileStart+i]), &bloodExists); err != nil {
			t.Fatalf("decode exists: %v", err)
		}
		_, statErr := os.Stat(filepath.Join(storage.JobsDir(), f.id+".log"))
		goExists := statErr == nil
		if goExists == wantGone || bloodExists == wantGone {
			t.Fatalf("%s: go exists %v, blood exists %v, want gone %v", f.id, goExists, bloodExists, wantGone)
		}
	}
	var bloodOrphanOld, bloodOrphanFresh bool
	_ = json.Unmarshal(mustProbe(t, resps[fileStart+len(fixtures)]), &bloodOrphanOld)
	_ = json.Unmarshal(mustProbe(t, resps[fileStart+len(fixtures)+1]), &bloodOrphanFresh)
	if bloodOrphanOld {
		t.Fatal("blood kept the old orphan log")
	}
	if !bloodOrphanFresh {
		t.Fatal("blood pruned the fresh orphan log")
	}
	if _, err := os.Stat(orphanOld); !os.IsNotExist(err) {
		t.Fatal("go kept the old orphan log")
	}
	if _, err := os.Stat(orphanFresh); err != nil {
		t.Fatal("go pruned the fresh orphan log")
	}
}
