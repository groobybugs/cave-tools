//go:build parityblood

package dispatchparity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestParallel16WorkersParity runs 16 parallel workers inside "scope { fork { ... } }"
// in the Blood probe (root provides std.sys.Env.Snapshot) against 16 concurrent Go
// goroutines calling real Go callTool, mixing real tools across multiple rounds,
// then compares results, per-bucket final statistics and persisted SQLite stats rows.
func TestParallel16WorkersParity(t *testing.T) {
	cwd := t.TempDir()
	_ = os.WriteFile(filepath.Join(cwd, "shared.txt"), []byte("shared alpha\nshared beta\ncafé shared 😀\n"), 0o600)
	for i := 0; i < 16; i++ {
		_ = os.WriteFile(filepath.Join(cwd, fmt.Sprintf("w%d.txt", i)), []byte(fmt.Sprintf("worker %d line 1\nworker %d line 2\n", i, i)), 0o600)
	}

	p := newPair(t, cwd, nil)
	pids := make([]any, 16)
	for i := 0; i < 16; i++ {
		pids[i] = 910000 + i
	}

	runParallelBatch := func(round int, pidBase int) {
		workers := make([]any, 16)
		for i := 0; i < 16; i++ {
			var name string
			var argsVal any
			switch (i + round) % 8 {
			case 0:
				name = "cave__read"
				argsVal = map[string]any{"file_path": fmt.Sprintf("w%d.txt", i), "line_numbers": i%2 == 0, "force": i%2 == 1}
			case 1:
				name = "cave__read"
				argsVal = map[string]any{"file_path": "shared.txt", "offset": 1, "limit": 2}
			case 2:
				name = "cave__ls"
				argsVal = map[string]any{"path": ".", "limit": 5, "offset": (round % 3) + 1}
			case 3:
				name = "cave__grep"
				argsVal = map[string]any{"pattern": "line", "path": fmt.Sprintf("w%d.txt", i), "limit": 10}
			case 4:
				name = "cave__bash"
				argsVal = map[string]any{"command": fmt.Sprintf("printf 'w%d round %d\\n'", i, round), "description": "parallel echo"}
			case 5:
				name = "cave__compress"
				argsVal = map[string]any{"text": fmt.Sprintf("alpha %d\nbeta %d\ngamma %d\n", i, round, i+round), "structured": false}
			case 6:
				name = "cave__edit"
				argsVal = map[string]any{"path": fmt.Sprintf("w%d.txt", i)}
			default:
				name = "cave__compress"
				argsVal = map[string]any{"text": "ok", "structured": false}
			}
			workers[i] = map[string]any{
				"name":  name,
				"args":  argsVal,
				"state": "present",
				"partial": map[string]any{
					"session_id": fmt.Sprintf("par-s-%d-r%d-p%d", i, round, pidBase),
					"cwd":        cwd,
					"env":        map[string]any{"PATH": "<PATH>"},
					"client_id":  "par-client",
					"client_pid": pidBase + i,
				},
			}
		}
		pargs := map[string]any{"workers": workers, "has_process_env": false}
		gL, err := p.goP.call("parallel_16", substituteTokens(deepCopyMap(pargs), p.goEnv).(map[string]any))
		if err != nil {
			t.Fatalf("round %d go parallel_16 error: %v", round, err)
		}
		bL, err := p.bloodP.call("parallel_16", substituteTokens(deepCopyMap(pargs), p.bloodEnv).(map[string]any))
		if err != nil {
			t.Fatalf("round %d blood parallel_16 error: %v", round, err)
		}
		if gL != bL {
			gm := decodeParallelOuts(t, gL)
			bm := decodeParallelOuts(t, bL)
			for w := 0; w < 16; w++ {
				if gm[w] != bm[w] {
					t.Fatalf("parallel round %d worker %d mismatch\nworker=%s\ngo  =%s\nblood=%s", round, w, mustJSON(workers[w]), gm[w], bm[w])
				}
			}
			t.Fatalf("parallel round %d outer mismatch:\ngo=%s\nblood=%s", round, truncStr(gL, 1500), truncStr(bL, 1500))
		}
	}

	// 6 rounds of 16 truly parallel calls (96 parallel real-tool calls total),
	// followed by a 4-round stats-heavy batch whose buckets share client PIDs.
	for round := 0; round < 6; round++ {
		runParallelBatch(round, 910000)
	}
	for round := 0; round < 4; round++ {
		runParallelBatch(round, 910000)
	}

	stArgs := withProcessEnv(map[string]any{"pids": pids, "include_local": true, "include_db_rows": true}, standardProcessEnv(nil))
	stG, err := p.goP.call("stats", substituteTokens(deepCopyMap(stArgs), p.goEnv).(map[string]any))
	if err != nil {
		t.Fatal(err)
	}
	stB, err := p.bloodP.call("stats", substituteTokens(deepCopyMap(stArgs), p.bloodEnv).(map[string]any))
	if err != nil {
		t.Fatal(err)
	}
	if err := compareStatsLines(stG, stB); err != nil {
		t.Fatalf("parallel final statistics mismatch: %v\ngo=%s\nblood=%s", err, truncStr(stG, 2500), truncStr(stB, 2500))
	}

	// Verify all 16 worker buckets recorded non-trivial call savings (non-vacuous proof).
	var parsedSt struct {
		Result struct {
			Buckets []struct {
				Savings struct {
					TotalCalls int64 `json:"totalCalls"`
					RawChars   int64 `json:"rawChars"`
				} `json:"savings"`
			} `json:"buckets"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stB), &parsedSt); err != nil {
		t.Fatal(err)
	}
	nonZeroBuckets := 0
	for _, b := range parsedSt.Result.Buckets {
		if b.Savings.TotalCalls > 0 || b.Savings.RawChars > 0 {
			nonZeroBuckets++
		}
	}
	if nonZeroBuckets != 16 {
		t.Fatalf("expected all 16 worker stats buckets non-zero, got %d", nonZeroBuckets)
	}
	t.Logf("16-worker parallel scope/fork + Env.Snapshot parity PASS: 10x16=160 parallel tool calls raw-identical; all 16 per-worker stats buckets non-zero (%d/16) and SQLite rows match Go BuildStats", nonZeroBuckets)
}

func decodeParallelOuts(t *testing.T, line string) map[int]string {
	t.Helper()
	var outer struct {
		OK     bool `json:"ok"`
		Result struct {
			Results []struct {
				Worker int    `json:"worker"`
				Out    string `json:"out"`
			} `json:"results"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &outer); err != nil || !outer.OK {
		t.Fatalf("bad parallel response: %s", line)
	}
	out := map[int]string{}
	for _, r := range outer.Result.Results {
		out[r.Worker] = r.Out
	}
	return out
}
