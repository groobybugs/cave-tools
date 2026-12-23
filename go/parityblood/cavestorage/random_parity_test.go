//go:build parityblood

package cavestorage

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"sort"
	"strconv"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/storage"
)

func assertJobsMatch(t *testing.T, got, want []storage.JobRecord) {
	t.Helper()
	for name, rows := range map[string][]storage.JobRecord{"Blood": got, "Go": want} {
		for i := 1; i < len(rows); i++ {
			if rows[i-1].StartedAt < rows[i].StartedAt {
				t.Fatalf("%s list_jobs violates ORDER BY started_at DESC at %d", name, i)
			}
		}
	}
	gc := append([]storage.JobRecord(nil), got...)
	wc := append([]storage.JobRecord(nil), want...)
	sort.Slice(gc, func(i, j int) bool { return gc[i].JobID < gc[j].JobID })
	sort.Slice(wc, func(i, j int) bool { return wc[i].JobID < wc[j].JobID })
	if !reflect.DeepEqual(gc, wc) {
		t.Fatalf("job rows differ (ignoring only tie order)")
	}
}

func randSessionGen(rng *rand.Rand, keyPool []string) storage.PersistedStats {
	randI64 := func() int64 {
		switch rng.Intn(10) {
		case 0:
			return 0
		case 1:
			return math.MinInt64
		case 2:
			return math.MaxInt64
		default:
			return rng.Int63n(40000000000) - 20000000000
		}
	}
	randF := func() float64 {
		choices := []float64{0, 0.5, 1.25, 12.7, -5.5, 1e-6, 1e-7, 1e20, 1e21, -0.0, float64(rng.Int63n(100000)) / 3.0}
		if rng.Intn(3) == 0 {
			return choices[rng.Intn(len(choices))]
		}
		return (rng.Float64() - 0.5) * 1e6
	}
	randKey := func() string {
		return keyPool[rng.Intn(len(keyPool))]
	}
	byTool := map[string]storage.ToolSavings{}
	for i, n := 0, rng.Intn(7); i < n; i++ {
		byTool[randKey()] = storage.ToolSavings{Calls: randI64(), RawChars: randI64(), CompressedChars: randI64(), SavedChars: randI64()}
	}
	budgets := map[string]storage.BudgetConfig{}
	for i, n := 0, rng.Intn(7); i < n; i++ {
		bc := storage.BudgetConfig{MaxLines: randF(), HeadLines: randF(), TailLines: randF()}
		if rng.Intn(2) == 0 {
			mc := randF()
			bc.MaxChars = &mc
		}
		budgets[randKey()] = bc
	}
	byExt := map[string]storage.BounceStats{}
	for i, n := 0, rng.Intn(7); i < n; i++ {
		byExt[randKey()] = storage.BounceStats{TotalReads: randI64(), Bounces: randI64(), WastedChars: randI64()}
	}
	pids := []int64{1, 2, 3, 5, 8, 13, 21, 34, 55, 89, 1001, 2002, 9007199254740993, math.MaxInt32}
	return storage.PersistedStats{
		Pid:          pids[rng.Intn(len(pids))],
		SessionStart: randI64(),
		UpdatedAt:    rng.Int63n(1000000),
		Cache: storage.CacheStats{
			Hits:         rng.Int63n(100000) - 20000,
			Misses:       rng.Int63n(100000) - 20000,
			FilesTracked: randI64(),
		},
		Savings: storage.SavingsStats{
			TotalCalls:            randI64(),
			RawChars:              randI64(),
			CompressedChars:       randI64(),
			CompressionSavedChars: randI64(),
			DedupSavedChars:       randI64(),
			SavedChars:            rng.Int63n(200001) - 100000,
			ByTool:                byTool,
		},
		Rtk: storage.RtkStats{
			Rewrites:       randI64(),
			AlreadyWrapped: randI64(),
			Passthrough:    randI64(),
		},
		Budgets: budgets,
		Bounces: storage.BounceSummary{
			TotalBounces:     randI64(),
			TotalWastedChars: randI64(),
			ByExtension:      byExt,
		},
	}
}

func randJobGen(rng *rand.Rand, id string, jobCounter *int64) storage.JobRecord {
	*jobCounter++
	uniqStarted := *jobCounter*1000 + rng.Int63n(999)
	states := []storage.JobState{storage.JobRunning, storage.JobExited, storage.JobKilled, storage.JobLost, "custom"}
	strPtrMaybe := func() *string {
		switch rng.Intn(3) {
		case 0:
			return nil
		case 1:
			return ptrStr("")
		default:
			return ptrStr("w-尾-世界")
		}
	}
	i64PtrMaybe := func() *int64 {
		switch rng.Intn(3) {
		case 0:
			return nil
		case 1:
			v := rng.Int63n(10000) - 5000
			return &v
		default:
			return int64Ptr(0)
		}
	}
	return storage.JobRecord{
		JobID:     id,
		Pid:       rng.Int63n(100000),
		SessionID: []string{"s1", "s2", "", "s-尾"}[rng.Intn(4)],
		Command:   "cmd-" + strconv.FormatInt(rng.Int63n(1000), 10) + " 尾",
		Workdir:   strPtrMaybe(),
		StartedAt: uniqStarted,
		EndedAt:   i64PtrMaybe(),
		ExitCode:  i64PtrMaybe(),
		Signal:    strPtrMaybe(),
		State:     states[rng.Intn(len(states))],
		LogPath:   "/tmp/log-" + id,
	}
}

func randUpdateArgs(rng *rand.Rand) map[string]any {
	m := map[string]any{"state": []string{"running", "exited", "killed", "lost", "custom"}[rng.Intn(5)]}
	switch rng.Intn(3) {
	case 1:
		m["endedAt"] = nil
	case 2:
		m["endedAt"] = rng.Int63n(100000)
	}
	switch rng.Intn(3) {
	case 1:
		m["exitCode"] = nil
	case 2:
		m["exitCode"] = int64(rng.Intn(200) - 100)
	}
	switch rng.Intn(3) {
	case 1:
		m["signal"] = nil
	case 2:
		m["signal"] = "SIGUSR1"
	}
	return m
}

// genOp builds args for one random operation on a fresh seeded rng.
// Returns fn name, args map, and whether duplicate insert failure is acceptable.
func genRandomOp(rng *rand.Rand, step int, keys []string, jobIDs *[]string, archIDs *[]string, jobSeq *int64) (string, map[string]any, bool) {
	switch rng.Intn(10) {
	case 0, 1, 2:
		return "upsert_session", map[string]any{"stats": randSessionGen(rng, keys)}, false
	case 3:
		pids := []int64{1, 2, 3, 5, 8, 13, 21, 34, 55, 89, 1001, 2002, 9007199254740993, math.MaxInt32, 99999999}
		pid := pids[rng.Intn(len(pids))]
		return "mark_session_ended", map[string]any{"pid": pid, "at": rng.Int63n(100000000) + 1}, false
	case 4:
		if len(*jobIDs) > 0 && rng.Intn(4) == 0 {
			jid := (*jobIDs)[rng.Intn(len(*jobIDs))]
			return "update_job_state", map[string]any{"jobId": jid, "update": randUpdateArgs(rng)}, false
		}
		jid := fmt.Sprintf("rj-%d-%d", step, *jobSeq)
		j := randJobGen(rng, jid, jobSeq)
		*jobIDs = append(*jobIDs, jid)
		return "insert_job", map[string]any{"job": j}, false
	case 5:
		jid := fmt.Sprintf("dup-%d", rng.Intn(40))
		j := randJobGen(rng, jid, jobSeq)
		j.StartedAt = rng.Int63n(50000)
		if rng.Intn(2) == 0 {
			*jobIDs = append(*jobIDs, jid)
		}
		return "insert_job", map[string]any{"job": j}, true
	case 6:
		if len(*jobIDs) > 0 && rng.Intn(2) == 0 {
			jid := (*jobIDs)[rng.Intn(len(*jobIDs))]
			return "delete_job", map[string]any{"jobId": jid}, false
		}
		jid := fmt.Sprintf("rj-%d-%d", step, *jobSeq)
		return "update_job_state", map[string]any{"jobId": jid, "update": randUpdateArgs(rng)}, false
	case 7:
		aid := fmt.Sprintf("arch-%d", rng.Intn(30))
		a := storage.ArchiveEntry{ID: aid, Command: "cmd-" + strconv.Itoa(rng.Intn(500)) + " 世界", SizeChars: rng.Int63n(100000) - 5000, CreatedAt: rng.Int63n(100000), ContentPath: "/arch/" + aid + ".txt"}
		*archIDs = append(*archIDs, aid)
		return "record_archive", map[string]any{"entry": a}, false
	case 8:
		aid := fmt.Sprintf("arch-%d", rng.Intn(35))
		return "delete_archive", map[string]any{"id": aid}, false
	default:
		return "register_read_path_at", map[string]any{
			"path": fmt.Sprintf("/tmp/p-%d-%d.ts", rng.Intn(40), rng.Intn(10)),
			"hash": nilOrStr(rng),
			"at":   rng.Int63n(1000000) + 1,
		}, false
	}
}

func nilOrStr(rng *rand.Rand) any {
	switch rng.Intn(4) {
	case 0:
		return nil
	case 1:
		return ""
	default:
		return "h" + strconv.Itoa(rng.Intn(10000))
	}
}

func TestSeededRandomOperationsPairedDifferential(t *testing.T) {
	rng := rand.New(rand.NewSource(1122334455))
	keys := []string{"", "cave__read", "工具", "<>&\b\f\u2028", ".ts", ".go", ".日本", "é🚀", "key-with-\"quote\"", "long-key-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	stG, stB := newState(t), newState(t)
	g := startGoClient(t, stG)
	b := startProbe(t)

	var jobIDs, archIDs []string
	var jobSeq int64 = 1
	const ops = 700
	for step := 0; step < ops; step++ {
		fn, args, allowDup := genRandomOp(rng, step, keys, &jobIDs, &archIDs, &jobSeq)
		ga := mergeArgs(stG.baseArgs(), args)
		ba := mergeArgs(stB.baseArgs(), args)
		if allowDup {
			_, _, _ = statusBothOn(t, g, ga, b, ba, fn)
		} else {
			ge, errG := g.callRaw(fn, ga)
			be, errB := b.callRaw(fn, ba)
			if errG != nil || errB != nil {
				t.Fatalf("step %d %s transport error: %v / %v", step, fn, errG, errB)
			}
			if !ge.OK || !be.OK {
				t.Fatalf("step %d %s failed unexpectedly: Go ok=%v (%s) Blood ok=%v (%s)", step, fn, ge.OK, ge.Error, be.OK, be.Error)
			}
		}
		// Full-table exact byte comparison after EVERY operation (unique ORDER BY keys in dump).
		pairedDumpsEqual(t, g, stG, b, stB)
		// Also exercise typed public read APIs regularly.
		if step%10 == 0 {
			inc := step%20 == 0
			pairedSessions(t, g, stG, b, stB, inc)
			pairedLifetime(t, g, stG, b, stB)
			pairedArchives(t, g, stG, b, stB)
			var gj, bj []storage.JobRecord
			_ = g.call("list_jobs", map[string]any{"sessionId": nil}, &gj)
			_ = b.call("list_jobs", mergeArgs(stB.baseArgs(), map[string]any{"sessionId": nil}), &bj)
			assertJobsMatch(t, bj, gj)
		}
	}
	t.Logf("paired random differential parity: %d random ops, exact full-DB dump equality after every op", ops)
}

func TestSeededRandomInterleavedWritersOneDB(t *testing.T) {
	rng := rand.New(rand.NewSource(99887766))
	keys := []string{"", "a", "尾", "<>", ".ts", "🚀"}
	st := newState(t)
	gs := startGoClient(t, st)
	bp := startProbe(t)
	ba := func(extra map[string]any) map[string]any { return mergeArgs(st.baseArgs(), extra) }

	var jobIDs, archIDs []string
	var jobSeq int64 = 1
	const ops = 400
	var goOps, bloodOps int
	for step := 0; step < ops; step++ {
		fn, args, allowDup := genRandomOp(rng, step, keys, &jobIDs, &archIDs, &jobSeq)
		var c caller
		var cargs map[string]any
		if rng.Intn(2) == 0 {
			c = gs
			cargs = args
			goOps++
		} else {
			c = bp
			cargs = ba(args)
			bloodOps++
		}
		env, err := c.callRaw(fn, cargs)
		if err != nil {
			t.Fatalf("shared step %d %s transport error: %v", step, fn, err)
		}
		if !allowDup && !env.OK {
			t.Fatalf("shared step %d write %s failed unexpectedly: %s", step, fn, env.Error)
		}
		// Both engines read the SAME file right after write and must produce byte-identical dumps.
		var gd, bd string
		if err := gs.call("dump", nil, &gd); err != nil {
			t.Fatalf("Go read/dump of shared DB failed at %d: %v", step, err)
		}
		if err := bp.call("dump", ba(nil), &bd); err != nil {
			t.Fatalf("Blood read/dump of shared DB failed at %d: %v", step, err)
		}
		if gd != bd {
			t.Fatalf("shared DB read-back dump mismatch at interleaved step %d (writer fn=%s)\nGo len=%d Blood len=%d", step, fn, len(gd), len(bd))
		}
	}
	t.Logf("one-file interleaved random writers: %d ops (Go=%d Blood=%d), byte-identical cross-engine dump after every op", ops, goOps, bloodOps)
}

func TestMarshalBudgetsNonfiniteParity(t *testing.T) {
	pc := startProbe(t)
	// buildArgs encodes a Go budget map for Blood pd_budget_map_in (using tagged strings for nonfinite floats).
	encF := func(v float64) any {
		if math.IsNaN(v) {
			return "NaN"
		}
		if math.IsInf(v, 1) {
			return "Inf"
		}
		if math.IsInf(v, -1) {
			return "-Inf"
		}
		return v
	}
	budgetsArgs := func(m map[string]storage.BudgetConfig) map[string]any {
		out := map[string]any{}
		for k, b := range m {
			entry := map[string]any{"maxLines": encF(b.MaxLines), "headLines": encF(b.HeadLines), "tailLines": encF(b.TailLines)}
			if b.MaxChars != nil {
				entry["maxChars"] = encF(*b.MaxChars)
			}
			out[k] = entry
		}
		return out
	}
	fixed := map[string]storage.BudgetConfig{
		"":     {MaxLines: math.NaN(), HeadLines: math.Inf(1), TailLines: math.Inf(-1), MaxChars: &[]float64{math.NaN()}[0]},
		"尾<>&": {MaxLines: 1e-6, HeadLines: math.Copysign(0, -1), TailLines: 1e21, MaxChars: ptrFloatTest(12.7)},
		"a":    {MaxLines: -0.0, HeadLines: 0, TailLines: -1.5},
	}
	want, err := json.Marshal(fixed)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	mustProbe(t, pc, "marshal_budgets", budgetsArgs(fixed), &got)
	if got != string(want) {
		t.Fatalf("fixed marshal_budgets mismatch:\nGo:    %s\nBlood: %s", string(want), got)
	}

	rng := rand.New(rand.NewSource(555666777))
	keyPool := []string{"", "a", "工具", "<>&\b\f\u2028", "z", "\u00a0", "tail"}
	randF := func() float64 {
		switch rng.Intn(8) {
		case 0:
			return math.NaN()
		case 1:
			return math.Inf(1)
		case 2:
			return math.Inf(-1)
		case 3:
			return math.Copysign(0, -1)
		case 4:
			return float64(rng.Intn(1000)-500) / 8.0
		default:
			return math.Float64frombits(rng.Uint64())
		}
	}
	const trials = 1500
	for i := 0; i < trials; i++ {
		m := map[string]storage.BudgetConfig{}
		for j := 0; j < rng.Intn(8); j++ {
			b := storage.BudgetConfig{MaxLines: randF(), HeadLines: randF(), TailLines: randF()}
			if rng.Intn(2) == 0 {
				mc := randF()
				b.MaxChars = &mc
			}
			m[keyPool[rng.Intn(len(keyPool))]] = b
		}
		wantRaw, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("trial %d Go marshal: %v", i, err)
		}
		var got string
		mustProbe(t, pc, "marshal_budgets", budgetsArgs(m), &got)
		if got != string(wantRaw) {
			t.Fatalf("random map trial %d marshal_budgets mismatch:\nGo:    %s\nBlood: %s", i, string(wantRaw), got)
		}
	}
	t.Logf("marshal_budgets parity passed fixed nonfinite/escaping map + %d random maps", trials)
}

func ptrFloatTest(v float64) *float64 { return &v }
