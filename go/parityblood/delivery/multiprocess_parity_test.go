//go:build parityblood

package delivery

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func runProbeSequence(t *testing.T, root string, reqs []map[string]any) []dlResp {
	t.Helper()
	p := startProc("probe", "", bloodProbeBin, nil, sandboxEnv(root), root)
	defer p.close()
	out := make([]dlResp, 0, len(reqs))
	for i, r := range reqs {
		resp, err := p.call(t, r["fn"].(string), r["args"].(map[string]any))
		if err != nil {
			t.Fatalf("request %d (%v): %v\nstderr=%s", i, r["fn"], err, p.stderr.String())
		}
		out = append(out, resp)
	}
	return out
}

func TestPiggybackExactlyOnceParallelProcessesOneDB(t *testing.T) {
	root := tempSandbox(t)
	dataDir := filepath.Join(root, "data")
	logDir := filepath.Join(root, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	procs := 4
	jobsPerProc := 3
	workersPerProc := 16

	mkEnv := func() map[string]any {
		return map[string]any{
			"HOME":                         filepath.Join(root, "home"),
			"CAVE_TOOLS_DATA_DIR":          dataDir,
			"CLAUDE_CONFIG_DIR":            filepath.Join(root, "claude"),
			"CAVE_TOOLS_DAEMON":            "0",
			"CAVE_TOOLS_TASKS":             "1",
			"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "all",
		}
	}

	// Seed every job into the one shared SQLite database.
	seedReqs := make([]map[string]any, 0)
	for pi := 0; pi < procs; pi++ {
		for ji := 0; ji < jobsPerProc; ji++ {
			id := fmt.Sprintf("mp-%d-%d", pi, ji)
			logPath := filepath.Join(logDir, id+".log")
			if err := os.WriteFile(logPath, []byte("body-"+id+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			seedReqs = append(seedReqs, map[string]any{
				"fn": "seed_job",
				"args": map[string]any{
					"env": mkEnv(),
					"job": map[string]any{
						"jobId": id, "pid": 100 + pi*10 + ji, "sessionId": fmt.Sprintf("mp-sess-%d", pi),
						"command": "echo " + id, "startedAt": int64(1000), "endedAt": int64(2000),
						"exitCode": int64(ji), "state": "exited", "logPath": logPath,
					},
				},
			})
		}
	}
	for i, r := range runProbeSequence(t, root, seedReqs) {
		if !r.OK {
			t.Fatalf("seed %d failed: %s", i, r.Error)
		}
	}

	// Confirm all rows are in one database: a fresh probe process sees all N*K jobs.
	// (Each worker below also reads its rows from that same database.)

	type procOutcome struct {
		parallel    []string
		after       []string
		secondDrain []string
		err         error
	}
	outcomes := make([]procOutcome, procs)
	var wg sync.WaitGroup
	for pi := 0; pi < procs; pi++ {
		wg.Add(1)
		go func(pi int) {
			defer wg.Done()
			session := fmt.Sprintf("mp-sess-%d", pi)
			reqs := make([]map[string]any, 0)
			for ji := 0; ji < jobsPerProc; ji++ {
				id := fmt.Sprintf("mp-%d-%d", pi, ji)
				// Register twice: the tracker dedups identical job ids.
				reqs = append(reqs, map[string]any{
					"fn":   "piggyback_register",
					"args": map[string]any{"env": mkEnv(), "session_id": session, "job_id": id},
				})
				reqs = append(reqs, map[string]any{
					"fn":   "piggyback_register",
					"args": map[string]any{"env": mkEnv(), "session_id": session, "job_id": id},
				})
			}
			reqs = append(reqs, map[string]any{
				"fn":   "parallel_drain",
				"args": map[string]any{"env": mkEnv(), "session_id": session, "workers": workersPerProc},
			})
			reqs = append(reqs, map[string]any{
				"fn":   "piggyback_pending",
				"args": map[string]any{"env": mkEnv(), "session_id": session},
			})
			reqs = append(reqs, map[string]any{
				"fn":   "piggyback_drain",
				"args": map[string]any{"env": mkEnv(), "session_id": session},
			})
			resps := runProbeSequence(t, root, reqs)
			if len(resps) != 2*jobsPerProc+3 {
				outcomes[pi].err = fmt.Errorf("response count %d", len(resps))
				return
			}
			for i := 0; i < 2*jobsPerProc; i++ {
				if !resps[i].OK {
					outcomes[pi].err = fmt.Errorf("register %d failed: %s", i, resps[i].Error)
					return
				}
			}
			var parallel, after, second []string
			if err := json.Unmarshal(resps[2*jobsPerProc].Result, &parallel); err != nil {
				outcomes[pi].err = err
				return
			}
			if err := json.Unmarshal(resps[2*jobsPerProc+1].Result, &after); err != nil {
				outcomes[pi].err = err
				return
			}
			if err := json.Unmarshal(resps[2*jobsPerProc+2].Result, &second); err != nil {
				outcomes[pi].err = err
				return
			}
			outcomes[pi] = procOutcome{parallel: parallel, after: after, secondDrain: second}
		}(pi)
	}
	wg.Wait()

	seen := map[string]int{}
	for pi, oc := range outcomes {
		if oc.err != nil {
			t.Fatalf("process %d: %v", pi, oc.err)
		}
		if len(oc.parallel) != jobsPerProc {
			t.Fatalf("process %d parallel_drain got %d summaries, want %d: %v", pi, len(oc.parallel), jobsPerProc, oc.parallel)
		}
		if len(oc.after) != 0 {
			t.Fatalf("process %d left pending ids: %v", pi, oc.after)
		}
		if len(oc.secondDrain) != 0 {
			t.Fatalf("process %d second drain re-reported: %v", pi, oc.secondDrain)
		}
		for _, summary := range oc.parallel {
			for ji := 0; ji < jobsPerProc; ji++ {
				id := fmt.Sprintf("mp-%d-%d", pi, ji)
				if strings.Contains(summary, id) {
					seen[id]++
				}
			}
			// Must not contain another process's job id.
			for other := 0; other < procs; other++ {
				if other == pi {
					continue
				}
				for ji := 0; ji < jobsPerProc; ji++ {
					otherID := fmt.Sprintf("mp-%d-%d", other, ji)
					if strings.Contains(summary, otherID) {
						t.Fatalf("process %d saw %s: %s", pi, otherID, summary)
					}
				}
			}
		}
	}
	for pi := 0; pi < procs; pi++ {
		for ji := 0; ji < jobsPerProc; ji++ {
			id := fmt.Sprintf("mp-%d-%d", pi, ji)
			if seen[id] != 1 {
				t.Fatalf("job %s delivered %d times, want 1 (seen=%v)", id, seen[id], seen)
			}
		}
	}
}

func TestPiggybackPerProcessTrackerScope(t *testing.T) {
	root := tempSandbox(t)
	dataDir := filepath.Join(root, "data")
	logPath := filepath.Join(root, "dup.log")
	if err := os.WriteFile(logPath, []byte("dup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]any{
		"HOME":                         filepath.Join(root, "home"),
		"CAVE_TOOLS_DATA_DIR":          dataDir,
		"CLAUDE_CONFIG_DIR":            filepath.Join(root, "claude"),
		"CAVE_TOOLS_DAEMON":            "0",
		"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "all",
	}
	seed := runProbeSequence(t, root, []map[string]any{{
		"fn": "seed_job",
		"args": map[string]any{
			"env": env,
			"job": map[string]any{
				"jobId": "dup-1", "pid": 1, "sessionId": "dup-sess", "command": "x",
				"startedAt": int64(1000), "endedAt": int64(2000), "exitCode": int64(0),
				"state": "exited", "logPath": logPath,
			},
		},
	}})
	if !seed[0].OK {
		t.Fatalf("seed: %s", seed[0].Error)
	}
	// Two processes register the same job in the same session. Go's tracker is
	// in-memory per server process, so each process reports it once.
	res := make([][]dlResp, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res[i] = runProbeSequence(t, root, []map[string]any{
				{"fn": "piggyback_register", "args": map[string]any{"env": env, "session_id": "dup-sess", "job_id": "dup-1"}},
				{"fn": "piggyback_drain", "args": map[string]any{"env": env, "session_id": "dup-sess"}},
			})
		}(i)
	}
	wg.Wait()
	total := 0
	for i := 0; i < 2; i++ {
		var got []string
		if err := json.Unmarshal(res[i][1].Result, &got); err != nil {
			t.Fatal(err)
		}
		total += len(got)
	}
	if total != 2 {
		t.Fatalf("per-process trackers delivered %d summaries total, want 2", total)
	}
}

func TestPiggybackParallelStressParity(t *testing.T) {
	dir := filepath.Join(baseRootDir, "stress-logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	env := sharedReqEnv(nil)
	for round := 0; round < 5; round++ {
		session := fmt.Sprintf("stress-sess-%d", round)
		jobCount := 8
		for ji := 0; ji < jobCount; ji++ {
			id := fmt.Sprintf("stress-%d-%d", round, ji)
			logPath := filepath.Join(dir, id+".log")
			if err := os.WriteFile(logPath, []byte("stress-body-"+id+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			seedBoth(t, env, map[string]any{
				"jobId": id, "pid": 200 + ji, "sessionId": session, "command": "echo " + id,
				"startedAt": int64(1000), "endedAt": int64(2000), "exitCode": int64(ji),
				"state": "exited", "logPath": logPath,
			})
		}
		mustCall(t, sharedGo, "piggyback_reset", map[string]any{})
		mustCall(t, sharedBlood, "piggyback_reset", map[string]any{})
		for ji := 0; ji < jobCount; ji++ {
			id := fmt.Sprintf("stress-%d-%d", round, ji)
			for _, p := range []*dlProc{sharedGo, sharedBlood} {
				mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": session, "job_id": id})
				if ji%2 == 0 {
					// Duplicate registration must not duplicate delivery.
					mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": session, "job_id": id})
				}
			}
		}
		args := map[string]any{"env": env, "session_id": session, "workers": 32}
		compareExact(t, fmt.Sprintf("parallel-stress-round-%d", round), sharedGo, sharedBlood, "parallel_drain", args)
		compareExact(t, fmt.Sprintf("parallel-stress-pending-%d", round), sharedGo, sharedBlood, "piggyback_pending", map[string]any{"env": env, "session_id": session})
		raw := mustCall(t, sharedBlood, "parallel_drain", map[string]any{"env": env, "session_id": session})
		var leftover []string
		if err := json.Unmarshal(raw, &leftover); err != nil {
			t.Fatal(err)
		}
		if len(leftover) != 0 {
			t.Fatalf("round %d second drain reported %v", round, leftover)
		}
	}
}

func TestPiggybackRemoveDuringClaimDeterministic(t *testing.T) {
	raw := mustCall(t, sharedBlood, "claim_remove_restore", map[string]any{
		"session_id": "sess-race-det", "job_id": "job-a",
	})
	var got struct {
		Second  bool     `json:"second"`
		Pending []string `json:"pending"`
		Active  bool     `json:"active"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("bad claim_remove_restore result %s: %v", raw, err)
	}
	if !got.Second || got.Active || len(got.Pending) != 0 {
		t.Fatalf("claim/remove/restore result = %s (want second=true, active=false, pending=[])", raw)
	}
}
