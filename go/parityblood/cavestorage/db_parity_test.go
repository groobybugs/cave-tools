//go:build parityblood

package cavestorage

import (
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/storage"
)

func mergeArgs(base map[string]any, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func callBothOn[T any](t *testing.T, g caller, ga map[string]any, b caller, ba map[string]any, fn string) T {
	t.Helper()
	var want, got T
	if err := g.call(fn, ga, &want); err != nil {
		t.Fatalf("Go %s failed: %v", fn, err)
	}
	if err := b.call(fn, ba, &got); err != nil {
		t.Fatalf("Blood %s failed: %v", fn, err)
	}
	if !reflect.DeepEqual(got, want) {
		wj, _ := json.MarshalIndent(want, "", "  ")
		gj, _ := json.MarshalIndent(got, "", "  ")
		t.Fatalf("%s mismatch\n--- Go ---\n%s\n--- Blood ---\n%s", fn, string(wj), string(gj))
	}
	return got
}

func statusBothOn(t *testing.T, g caller, ga map[string]any, b caller, ba map[string]any, fn string) (string, string, bool) {
	t.Helper()
	ge, err := g.callRaw(fn, ga)
	if err != nil {
		t.Fatalf("Go %s transport error: %v", fn, err)
	}
	be, err := b.callRaw(fn, ba)
	if err != nil {
		t.Fatalf("Blood %s transport error: %v", fn, err)
	}
	if ge.OK != be.OK {
		t.Fatalf("%s success mismatch: Go ok=%v (%s / %s), Blood ok=%v (%s / %s)",
			fn, ge.OK, ge.Error, string(ge.Result), be.OK, be.Error, string(be.Result))
	}
	return ge.Error, be.Error, !ge.OK
}

func normDumpDir(text, dataDir string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "archive_meta\t") {
			parts := strings.Split(line, "\t")
			if len(parts) == 6 && strings.HasPrefix(parts[5], "T") {
				if raw, err := hex.DecodeString(parts[5][1:]); err == nil {
					fixed := strings.ReplaceAll(string(raw), dataDir, "<DATA>")
					parts[5] = "T" + hex.EncodeToString([]byte(fixed))
					line = strings.Join(parts, "\t")
				}
			}
		}
		if dataDir != "" {
			line = strings.ReplaceAll(line, dataDir, "<DATA>")
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

func budgetsJSONByPID(t *testing.T, dumpText string) map[int64]string {
	t.Helper()
	out := map[int64]string{}
	for _, line := range strings.Split(dumpText, "\n") {
		if !strings.HasPrefix(line, "sessions\t") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 20 {
			t.Fatalf("short sessions dump line: %s", line)
		}
		pid, err := strconv.ParseInt(strings.TrimPrefix(fields[1], "I"), 10, 64)
		if err != nil {
			t.Fatalf("bad pid in dump %q: %v", fields[1], err)
		}
		raw, err := hex.DecodeString(strings.TrimPrefix(fields[len(fields)-1], "T"))
		if err != nil {
			t.Fatalf("bad budgets hex: %v", err)
		}
		out[pid] = string(raw)
	}
	return out
}

func sqlQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// Paired helpers compare a Go reference process on stGo against a Blood probe on stB.
func pairedCall[T any](t *testing.T, g caller, stGo *testState, b caller, stB *testState, fn string, extra map[string]any) T {
	t.Helper()
	return callBothOn[T](t, g, mergeArgs(stGo.baseArgs(), extra), b, mergeArgs(stB.baseArgs(), extra), fn)
}

// Go's SQL ORDER BY uses a single non-unique key (updated_at / created_at / started_at DESC)
// with no secondary tie-breaker; bsqlite and modernc.org/sqlite may order ties differently.
// Verify primary sort-key monotonicity on both and compare exact rows by unique primary key.
func assertSessionsMatch(t *testing.T, got, want []storage.SessionStatsRow) {
	t.Helper()
	for name, rows := range map[string][]storage.SessionStatsRow{"Blood": got, "Go": want} {
		for i := 1; i < len(rows); i++ {
			if rows[i-1].UpdatedAt < rows[i].UpdatedAt {
				t.Fatalf("%s list_session_stats violates ORDER BY updated_at DESC at %d: %d < %d", name, i, rows[i-1].UpdatedAt, rows[i].UpdatedAt)
			}
		}
	}
	gc := append([]storage.SessionStatsRow(nil), got...)
	wc := append([]storage.SessionStatsRow(nil), want...)
	sort.Slice(gc, func(i, j int) bool { return gc[i].Pid < gc[j].Pid })
	sort.Slice(wc, func(i, j int) bool { return wc[i].Pid < wc[j].Pid })
	if !reflect.DeepEqual(gc, wc) {
		t.Fatalf("session rows differ (ignoring only tie order)")
	}
}

func assertArchivesMatch(t *testing.T, got, want []storage.ArchiveEntry, dataG, dataB string) {
	t.Helper()
	for name, rows := range map[string][]storage.ArchiveEntry{"Blood": got, "Go": want} {
		for i := 1; i < len(rows); i++ {
			if rows[i-1].CreatedAt < rows[i].CreatedAt {
				t.Fatalf("%s list_archives violates ORDER BY created_at DESC at %d", name, i)
			}
		}
	}
	norm := func(in []storage.ArchiveEntry, dir string) []storage.ArchiveEntry {
		out := make([]storage.ArchiveEntry, len(in))
		copy(out, in)
		for i := range out {
			out[i].ContentPath = strings.ReplaceAll(out[i].ContentPath, dir, "<DATA>")
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return out
	}
	if !reflect.DeepEqual(norm(got, dataB), norm(want, dataG)) {
		t.Fatalf("archive rows differ")
	}
}

func pairedSessions(t *testing.T, g caller, stGo *testState, b caller, stB *testState, inc bool) []storage.SessionStatsRow {
	var gr, br []storage.SessionStatsRow
	if err := g.call("list_session_stats", map[string]any{"includeEnded": inc}, &gr); err != nil {
		t.Fatal(err)
	}
	if err := b.call("list_session_stats", mergeArgs(stB.baseArgs(), map[string]any{"includeEnded": inc}), &br); err != nil {
		t.Fatal(err)
	}
	assertSessionsMatch(t, br, gr)
	return gr
}

func pairedLifetime(t *testing.T, g caller, stGo *testState, b caller, stB *testState) storage.LifetimeStats {
	return pairedCall[storage.LifetimeStats](t, g, stGo, b, stB, "get_lifetime_stats", nil)
}

func pairedArchives(t *testing.T, g caller, stGo *testState, b caller, stB *testState) []storage.ArchiveEntry {
	var gr, br []storage.ArchiveEntry
	if err := g.call("list_archives", nil, &gr); err != nil {
		t.Fatal(err)
	}
	if err := b.call("list_archives", stB.baseArgs(), &br); err != nil {
		t.Fatal(err)
	}
	assertArchivesMatch(t, br, gr, stGo.data, stB.data)
	return gr
}

func pairedJobs(t *testing.T, g caller, stGo *testState, b caller, stB *testState, sid *string) []storage.JobRecord {
	return pairedCall[[]storage.JobRecord](t, g, stGo, b, stB, "list_jobs", map[string]any{"sessionId": sid})
}

func pairedDumpsEqual(t *testing.T, g caller, stGo *testState, b caller, stB *testState) string {
	t.Helper()
	var gd, bd string
	ga := map[string]any{}
	if err := g.call("dump", ga, &gd); err != nil {
		t.Fatalf("Go dump: %v", err)
	}
	if err := b.call("dump", stB.baseArgs(), &bd); err != nil {
		t.Fatalf("Blood dump: %v", err)
	}
	if normDumpDir(gd, stGo.data) != normDumpDir(bd, stB.data) {
		t.Fatalf("dumps differ\n--- Go ---\n%s\n--- Blood ---\n%s", normDumpDir(gd, stGo.data), normDumpDir(bd, stB.data))
	}
	return gd
}

func TestSchemaPragmasAndInitParity(t *testing.T) {
	stGo := newState(t)
	stB := newState(t)
	gc := startGoClient(t, stGo)
	bc := startProbe(t)

	var spGoVal, spBVal schemaPragmas
	if err := gc.call("schema_pragmas", map[string]any{}, &spGoVal); err != nil {
		t.Fatal(err)
	}
	if err := bc.call("schema_pragmas", stB.baseArgs(), &spBVal); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(spBVal, spGoVal) {
		t.Fatalf("schema pragmas differ:\nGo=%+v\nBlood=%+v", spGoVal, spBVal)
	}
	if spBVal.JournalMode != "wal" || spBVal.Synchronous != 1 || spBVal.BusyTimeout != 5000 || spBVal.UserVersion != 0 {
		t.Fatalf("unexpected pragmas: %+v", spBVal)
	}
	wantTables := []string{"archive_meta", "bounce_stats", "jobs", "lifetime_baseline", "meta", "read_registry", "sessions", "tool_stats"}
	wantIndexes := []string{"idx_archive_created_at", "idx_jobs_started_at", "idx_sessions_ended_at"}
	if !reflect.DeepEqual(spBVal.Tables, wantTables) || !reflect.DeepEqual(spBVal.Indexes, wantIndexes) {
		t.Fatalf("tables/indexes mismatch: %+v", spBVal)
	}
	var dumpGo, dumpB string
	if err := gc.call("dump", nil, &dumpGo); err != nil {
		t.Fatal(err)
	}
	if err := bc.call("dump", stB.baseArgs(), &dumpB); err != nil {
		t.Fatal(err)
	}
	if normDumpDir(dumpGo, stGo.data) != normDumpDir(dumpB, stB.data) {
		t.Fatalf("init dumps differ")
	}
	wantFrag := "T" + hex.EncodeToString([]byte("legacy_migration_v1")) + "\tT" + hex.EncodeToString([]byte("done"))
	if !strings.Contains(dumpB, wantFrag) {
		t.Fatalf("legacy marker missing in Blood dump: %s", wantFrag)
	}
}

func TestCrossDirectionBidirectionalOneDB(t *testing.T) {
	st := newState(t)
	gs := startGoClient(t, st)
	bp := startProbe(t)
	ba := func(extra map[string]any) map[string]any {
		return mergeArgs(st.baseArgs(), extra)
	}
	bothShared := func() {
		t.Helper()
		callBothOn[[]storage.SessionStatsRow](t, gs, map[string]any{"includeEnded": true}, bp, ba(map[string]any{"includeEnded": true}), "list_session_stats")
		callBothOn[[]storage.SessionStatsRow](t, gs, map[string]any{"includeEnded": false}, bp, ba(map[string]any{"includeEnded": false}), "list_session_stats")
		callBothOn[storage.LifetimeStats](t, gs, nil, bp, ba(nil), "get_lifetime_stats")
		callBothOn[[]storage.ArchiveEntry](t, gs, nil, bp, ba(nil), "list_archives")
		callBothOn[storage.ArchiveTotals](t, gs, nil, bp, ba(nil), "archive_stats")
		callBothOn[[]storage.JobRecord](t, gs, nil, bp, ba(nil), "list_jobs")
		callBothOn[[]storage.JobRecord](t, gs, map[string]any{"sessionId": "s1"}, bp, ba(map[string]any{"sessionId": "s1"}), "list_jobs")
		callBothOn[[]storage.JobRecord](t, gs, nil, bp, ba(nil), "list_running_jobs")
		// Full DB dump must be identical byte-for-byte on the same file.
		callBothOn[string](t, gs, nil, bp, ba(nil), "dump")
	}

	// Go writes on shared DB -> Blood reads same DB.
	for _, s := range []storage.PersistedStats{fixtureSessionA(), fixtureSessionB()} {
		if err := gs.call("upsert_session", map[string]any{"stats": s}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := gs.call("mark_session_ended", map[string]any{"pid": fixtureSessionA().Pid, "at": int64(1700000000555)}, nil); err != nil {
		t.Fatal(err)
	}
	if err := gs.call("record_archive", map[string]any{"entry": storage.ArchiveEntry{ID: "go-a", Command: "go wrote", SizeChars: 42, CreatedAt: 1234, ContentPath: "/p/go-a.txt"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := gs.call("insert_job", map[string]any{"job": storage.JobRecord{JobID: "go-j1", Pid: 11, SessionID: "s1", Command: "sleep", StartedAt: 500, State: storage.JobRunning, LogPath: "/l/1"}}, nil); err != nil {
		t.Fatal(err)
	}
	bothShared()

	// Blood writes on the SAME database file -> Go (existing and fresh process) reads it.
	bloodStats := fixtureSessionA()
	bloodStats.Pid = 777
	bloodStats.UpdatedAt = 1700000000800
	bloodStats.Savings.ByTool = map[string]storage.ToolSavings{"blood-tool-尾": {Calls: 77, RawChars: 999, CompressedChars: 111, SavedChars: 888}}
	if err := bp.call("upsert_session", ba(map[string]any{"stats": bloodStats}), nil); err != nil {
		t.Fatalf("Blood upsert on Go DB: %v", err)
	}
	if err := bp.call("record_archive", ba(map[string]any{"entry": storage.ArchiveEntry{ID: "b-arch", Command: "blood wrote 世界", SizeChars: 777, CreatedAt: 1300, ContentPath: "/p/b-arch.txt"}}), nil); err != nil {
		t.Fatal(err)
	}
	if err := bp.call("insert_job", ba(map[string]any{"job": storage.JobRecord{JobID: "b-j1", Pid: 22, SessionID: "s2", Command: "echo 尾", StartedAt: 600, State: "exited", Workdir: ptrStr(""), EndedAt: int64Ptr(700), ExitCode: int64Ptr(0), LogPath: "/l/b"}}), nil); err != nil {
		t.Fatal(err)
	}
	if err := bp.call("register_read_path_at", ba(map[string]any{"path": "/tmp/blood-reg.ts", "hash": "abc", "at": int64(1700000000900)}), nil); err != nil {
		t.Fatal(err)
	}
	bothShared()

	// Fresh Go helper process opens Blood-modified DB from scratch and sees identical rows.
	gsFresh := startGoClient(t, st)
	var freshRows, origRows []storage.SessionStatsRow
	if err := gsFresh.call("list_session_stats", map[string]any{"includeEnded": true}, &freshRows); err != nil {
		t.Fatal(err)
	}
	if err := gs.call("list_session_stats", map[string]any{"includeEnded": true}, &origRows); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(freshRows, origRows) {
		t.Fatalf("fresh Go open of Blood-modified DB differs")
	}

	// Interleave writers on the one file: alternating Go and Blood write turns.
	pids := []int64{1001, 1002, 1003}
	for round := 0; round < 30; round++ {
		pid := pids[round%len(pids)]
		s := fixtureSessionA()
		s.Pid = pid
		s.UpdatedAt = int64(1700000010000 + round)
		s.Savings.TotalCalls = int64(round * 13)
		s.Savings.SavedChars = int64(round*7 - 50)
		s.Savings.ByTool = map[string]storage.ToolSavings{string(rune('a' + round%4)): {Calls: int64(round), SavedChars: int64(round * 2)}}
		jobID := "interleave-" + strconv.Itoa(round)
		if round%2 == 0 {
			if err := gs.call("upsert_session", map[string]any{"stats": s}, nil); err != nil {
				t.Fatal(err)
			}
			if err := gs.call("insert_job", map[string]any{"job": storage.JobRecord{JobID: jobID, Pid: pid, SessionID: "iw", Command: "go", StartedAt: int64(round), State: storage.JobRunning, LogPath: "l"}}, nil); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := bp.call("upsert_session", ba(map[string]any{"stats": s}), nil); err != nil {
				t.Fatal(err)
			}
			if err := bp.call("insert_job", ba(map[string]any{"job": storage.JobRecord{JobID: jobID, Pid: pid, SessionID: "iw", Command: "blood", StartedAt: int64(round), State: storage.JobRunning, LogPath: "l"}}), nil); err != nil {
				t.Fatal(err)
			}
		}
		bothShared()
	}
}

func TestSessionUpsertMarkEndedAndLifetimeEdges(t *testing.T) {
	stGo := newState(t)
	stB := newState(t)
	ltJSON := lifetimeFixtureJSON
	for _, dir := range []string{stGo.data, stB.data} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "lifetime.json"), []byte(ltJSON), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g := startGoClient(t, stGo)
	b := startProbe(t)

	// Roundtrip + child map replacement + nil budgets "{}".
	s := fixtureSessionA()
	pairedCall[bool](t, g, stGo, b, stB, "upsert_session", map[string]any{"stats": s})
	s.Savings.ByTool = map[string]storage.ToolSavings{"only": {Calls: 1}}
	s.Bounces.ByExtension = map[string]storage.BounceStats{}
	pairedCall[bool](t, g, stGo, b, stB, "upsert_session", map[string]any{"stats": s})
	rows := pairedSessions(t, g, stGo, b, stB, true)
	if len(rows) != 1 || len(rows[0].Savings.ByTool) != 1 || len(rows[0].Bounces.ByExtension) != 0 {
		t.Fatalf("child tables accumulated: %+v", rows)
	}
	sNil := storage.PersistedStats{Pid: 55}
	pairedCall[bool](t, g, stGo, b, stB, "upsert_session", map[string]any{"stats": sNil})
	dump := pairedDumpsEqual(t, g, stGo, b, stB)
	byPID := budgetsJSONByPID(t, dump)
	if byPID[55] != "{}" {
		t.Fatalf("nil budgets_json = %q, want {}", byPID[55])
	}

	// EstimatedTokensSaved rounding half away from zero for negatives and positives.
	pids := []int64{900, 901, 902, 903, 904, 905, 906, 907, 908, 909, 910}
	savedVals := []int64{-11, -10, -7, -6, -2, -1, 0, 1, 2, 3, 6}
	for i, sv := range savedVals {
		st := storage.PersistedStats{Pid: pids[i], Savings: storage.SavingsStats{SavedChars: sv}}
		pairedCall[bool](t, g, stGo, b, stB, "upsert_session", map[string]any{"stats": st})
	}
	rows = pairedSessions(t, g, stGo, b, stB, true)
	byPidRow := map[int64]storage.SessionStatsRow{}
	for _, r := range rows {
		byPidRow[r.Pid] = r
	}
	for i, sv := range savedVals {
		wantEst := int64(math.Round(float64(sv) / 4.0))
		if got := byPidRow[pids[i]].Savings.EstimatedTokensSaved; got != wantEst {
			t.Fatalf("savedChars=%d estimatedTokens=%d want %d", sv, got, wantEst)
		}
	}

	// Explicit MarkSessionEnded semantics (first true, second false, upsert COALESCE keeps it).
	pid := int64(4242)
	pairedCall[bool](t, g, stGo, b, stB, "upsert_session", map[string]any{"stats": storage.PersistedStats{Pid: pid}})
	if !pairedCall[bool](t, g, stGo, b, stB, "mark_session_ended", map[string]any{"pid": pid, "at": int64(123456)}) {
		t.Fatal("first MarkSessionEnded reported false")
	}
	if pairedCall[bool](t, g, stGo, b, stB, "mark_session_ended", map[string]any{"pid": pid, "at": int64(999999)}) {
		t.Fatal("second MarkSessionEnded reported true")
	}
	pairedCall[bool](t, g, stGo, b, stB, "upsert_session", map[string]any{"stats": storage.PersistedStats{Pid: pid, UpdatedAt: 5}})
	if pairedCall[bool](t, g, stGo, b, stB, "mark_session_ended", map[string]any{"pid": int64(987654), "at": int64(1)}) {
		t.Fatal("MarkSessionEnded on missing pid reported true")
	}
	for _, r := range pairedSessions(t, g, stGo, b, stB, true) {
		if r.Pid == pid && (r.EndedAt == nil || *r.EndedAt != 123456) {
			t.Fatalf("ended_at not preserved: %+v", r)
		}
	}

	// Default current-time MarkSessionEnded(pid) verified inside measured wall windows.
	t0g := time.Now().UnixMilli()
	var gChanged bool
	if err := g.call("mark_session_ended", map[string]any{"pid": int64(55), "at": nil}, &gChanged); err != nil {
		t.Fatal(err)
	}
	t1g := time.Now().UnixMilli()
	t0b := time.Now().UnixMilli()
	var bChanged bool
	if err := b.call("mark_session_ended", mergeArgs(stB.baseArgs(), map[string]any{"pid": int64(55), "at": nil}), &bChanged); err != nil {
		t.Fatal(err)
	}
	t1b := time.Now().UnixMilli()
	if !gChanged || !bChanged {
		t.Fatalf("default MarkSessionEnded on live pid 55 changed Go=%v Blood=%v", gChanged, bChanged)
	}
	var gRows, bRows []storage.SessionStatsRow
	_ = g.call("list_session_stats", map[string]any{"includeEnded": true}, &gRows)
	_ = b.call("list_session_stats", mergeArgs(stB.baseArgs(), map[string]any{"includeEnded": true}), &bRows)
	findEnded := func(rows []storage.SessionStatsRow, wantPid int64) int64 {
		for _, r := range rows {
			if r.Pid == wantPid {
				if r.EndedAt == nil {
					t.Fatalf("pid %d ended_at nil", wantPid)
				}
				return *r.EndedAt
			}
		}
		t.Fatalf("pid %d missing", wantPid)
		return 0
	}
	gts := findEnded(gRows, 55)
	bts := findEnded(bRows, 55)
	if gts < t0g || gts > t1g || bts < t0b || bts > t1b {
		t.Fatalf("default MarkSessionEnded timestamps outside windows: Go=%d in [%d,%d], Blood=%d in [%d,%d]", gts, t0g, t1g, bts, t0b, t1b)
	}

	// Lifetime baseline + ended sessions sum (live excluded) and exact expected values from Go tests.
	ended := storage.PersistedStats{
		Pid:       420042,
		UpdatedAt: 2000,
		Cache:     storage.CacheStats{Hits: 2, Misses: 2},
		Savings: storage.SavingsStats{
			TotalCalls: 4, RawChars: 200, CompressedChars: 80,
			CompressionSavedChars: 90, DedupSavedChars: 30, SavedChars: 120,
		},
		Rtk:     storage.RtkStats{Rewrites: 1, AlreadyWrapped: 1},
		Bounces: storage.BounceSummary{TotalBounces: 3, TotalWastedChars: 9},
	}
	// Separate clean states for exact lifetime sum assertion.
	lsGo, lsB := newState(t), newState(t)
	lt1 := `{"bankedSessions":2,"calls":10,"rawChars":100,"compressedChars":40,"savedChars":60,"hits":5,"misses":1,"rtkRewrites":3,"rtkPassthrough":2,"updatedAt":1000,"totalBounces":1,"totalWastedChars":25}`
	for _, dir := range []string{lsGo.data, lsB.data} {
		_ = os.MkdirAll(dir, 0o700)
		if err := os.WriteFile(filepath.Join(dir, "lifetime.json"), []byte(lt1), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g2 := startGoClient(t, lsGo)
	b2 := startProbe(t)
	pairedCall[bool](t, g2, lsGo, b2, lsB, "upsert_session", map[string]any{"stats": ended})
	pairedCall[bool](t, g2, lsGo, b2, lsB, "mark_session_ended", map[string]any{"pid": ended.Pid, "at": int64(2500)})
	gotLT := pairedLifetime(t, g2, lsGo, b2, lsB)
	wantLT := storage.LifetimeStats{
		BankedSessions: 3, Calls: 14, RawChars: 300, CompressedChars: 120,
		CompressionSavedChars: 90, DedupSavedChars: 30, SavedChars: 180,
		Hits: 7, Misses: 3, RtkRewrites: 4, RtkAlreadyWrapped: 1, RtkPassthrough: 2,
		UpdatedAt: 2000, TotalBounces: 4, TotalWastedChars: 34,
	}
	if gotLT != wantLT {
		t.Fatalf("lifetime sum = %+v, want %+v", gotLT, wantLT)
	}
	// Missing baseline row falls back to zero baseline + ended sums.
	pairedCall[bool](t, g2, lsGo, b2, lsB, "sql_exec", map[string]any{"query": "DELETE FROM lifetime_baseline"})
	ltZeroBase := pairedLifetime(t, g2, lsGo, b2, lsB)
	wantZeroBase := wantLT
	wantZeroBase.BankedSessions = 1
	wantZeroBase.Calls = 4
	wantZeroBase.RawChars = 200
	wantZeroBase.CompressedChars = 80
	wantZeroBase.CompressionSavedChars = 90
	wantZeroBase.DedupSavedChars = 30
	wantZeroBase.SavedChars = 120
	wantZeroBase.Hits = 2
	wantZeroBase.Misses = 2
	wantZeroBase.RtkRewrites = 1
	wantZeroBase.RtkAlreadyWrapped = 1
	wantZeroBase.RtkPassthrough = 0
	wantZeroBase.TotalBounces = 3
	wantZeroBase.TotalWastedChars = 9
	if ltZeroBase != wantZeroBase {
		t.Fatalf("missing baseline lifetime = %+v, want %+v", ltZeroBase, wantZeroBase)
	}
}

func TestBudgetsJSONEdgeCasesParity(t *testing.T) {
	stGo, stB := newState(t), newState(t)
	g := startGoClient(t, stGo)
	b := startProbe(t)
	pairedCall[bool](t, g, stGo, b, stB, "upsert_session", map[string]any{"stats": storage.PersistedStats{Pid: 5}})

	edges := []string{
		`{"cave__read":{"maxLines":2000,"headLines":800,"tailLines":800,"maxChars":4000},"cave__bash":{"maxLines":100,"headLines":40,"tailLines":40}}`,
		`{"a":null}`,
		`{"a":{},"b":{"maxLines":null,"headLines":2.5}}`,
		`{"\u0041":{"maxLines":1.5,"maxChars":0}}`,
		`{"<>&":{"maxLines":-0,"tailLines":1e-7,"maxChars":-5.5}}`,
		`{"a":{"maxLines":12.5,"maxLines":null}}`,
		`{"a":{"maxChars":5.5,"maxChars":null}}`,
		`{"a":{"maxChars":null,"maxChars":5.5}}`,
		`{"a":{"maxLines":"bad","maxLines":12}}`,
		`{"a":{"maxLines":12,"maxLines":"bad"}}`,
		`{"a":{"maxLines":2},"a":{"maxLines":3}}`,
		`{"a":{"maxLines":2},"a":{"maxLines":"bad"}}`,
		`{"a":{"maxLines":1e-400}}`,
		`{"a":{"maxLines":1e400}}`,
		`{"a":{"maxChars":1e400}}`,
		`{"a":{"maxLines":true}}`,
		`{"a":{"maxChars":"12"}}`,
		`{"a":[1,2]}`,
		`{"a":42}`,
		`{"a":"x"}`,
		`{"a":{"maxLines":1,"unknown":{"nested":[1,2]}}}`,
		`null`,
		`{}`,
		`[]`,
		`[1]`,
		`123`,
		`"abc"`,
		`true`,
		``,
		`{broken`,
		`{"a":{}} trailing`,
		`{"a":{"maxLines":0.1,"headLines":0.2,"tailLines":0.3,"maxChars":1.7976931348623157e308}}`,
	}
	for i, raw := range edges {
		q := "UPDATE sessions SET budgets_json = " + sqlQuote(raw) + " WHERE pid = 5"
		pairedCall[bool](t, g, stGo, b, stB, "sql_exec", map[string]any{"query": q})
		got := pairedSessions(t, g, stGo, b, stB, true)
		if len(got) != 1 {
			t.Fatalf("edge %d: want 1 session, got %d", i, len(got))
		}
		// Also verify direct Go expectation spot cases.
		switch raw {
		case `{"a":null}`:
			v, ok := got[0].Budgets["a"]
			if !ok || v.MaxLines != 0 || v.MaxChars != nil {
				t.Fatalf("null budget entry not kept as zero config: %+v", got[0].Budgets)
			}
		case `{"\u0041":{"maxLines":1.5,"maxChars":0}}`:
			v, ok := got[0].Budgets["A"]
			if !ok || v.MaxLines != 1.5 || v.MaxChars == nil || *v.MaxChars != 0 {
				t.Fatalf("escaped budget key or zero maxChars wrong: %+v", got[0].Budgets)
			}
		case `{"a":{"maxLines":12.5,"maxLines":null}}`:
			if got[0].Budgets["a"].MaxLines != 12.5 {
				t.Fatalf("null scalar no-op lost maxLines: %+v", got[0].Budgets["a"])
			}
		}
	}
	// Raw budgets_json bytes must also match Go byte-for-byte for nonfinite upsert via map.
	pairedDumpsEqual(t, g, stGo, b, stB)
}

func TestJobsThreeStateAndFiltersParity(t *testing.T) {
	stGo, stB := newState(t), newState(t)
	g := startGoClient(t, stGo)
	b := startProbe(t)

	j1 := storage.JobRecord{JobID: "j1", Pid: 11, SessionID: "s1", Command: "sleep 5", Workdir: ptrStr("/tmp/work"), StartedAt: 1000, State: storage.JobRunning, LogPath: "/tmp/j1.log"}
	j2 := storage.JobRecord{JobID: "j2", Pid: 12, SessionID: "s2", Command: "true", StartedAt: 2000, EndedAt: int64Ptr(2500), ExitCode: int64Ptr(0), Signal: ptrStr("SIGTERM"), State: storage.JobExited, LogPath: "/tmp/j2.log"}
	j3 := storage.JobRecord{JobID: "j3-empty-sess", Pid: 13, SessionID: "", Command: "", StartedAt: 1500, State: "paused", LogPath: ""}
	for _, j := range []storage.JobRecord{j1, j2, j3} {
		pairedCall[bool](t, g, stGo, b, stB, "insert_job", map[string]any{"job": j})
	}
	// Duplicate insert fails on both.
	goDupMsg, bDupMsg, failed := statusBothOn(t, g, mergeArgs(stGo.baseArgs(), map[string]any{"job": j1}), b, mergeArgs(stB.baseArgs(), map[string]any{"job": j1}), "insert_job")
	if !failed {
		t.Fatal("duplicate InsertJob did not fail")
	}
	t.Logf("duplicate insert error texts: Go=%q Blood=%q", goDupMsg, bDupMsg)

	gotJ1 := pairedCall[*storage.JobRecord](t, g, stGo, b, stB, "get_job", map[string]any{"jobId": "j1"})
	if gotJ1 == nil || gotJ1.Workdir == nil || *gotJ1.Workdir != "/tmp/work" || gotJ1.EndedAt != nil {
		t.Fatalf("GetJob j1 wrong: %+v", gotJ1)
	}
	if pairedCall[*storage.JobRecord](t, g, stGo, b, stB, "get_job", map[string]any{"jobId": "nope"}) != nil {
		t.Fatal("missing job should be nil")
	}
	pairedJobs(t, g, stGo, b, stB, nil)
	pairedJobs(t, g, stGo, b, stB, ptrStr("s1"))
	pairedJobs(t, g, stGo, b, stB, ptrStr(""))
	pairedJobs(t, g, stGo, b, stB, ptrStr("missing"))
	pairedCall[[]storage.JobRecord](t, g, stGo, b, stB, "list_running_jobs", nil)

	// Exhaustive 3^3 combinations of optional update fields checked against an independent model.
	type optCombo struct {
		name string
		kind int // 0=unset, 1=null, 2=some
	}
	kinds := []optCombo{{"unset", 0}, {"null", 1}, {"some", 2}}
	_ = kinds[0].name
	triples := [][3]optCombo{}
	for _, e := range kinds {
		for _, x := range kinds {
			for _, s := range kinds {
				triples = append(triples, [3]optCombo{e, x, s})
			}
		}
	}
	model := storage.JobRecord{}
	for idx, tr := range triples {
		jobID := "combo-" + strconv.Itoa(idx)
		baseJob := j2
		baseJob.JobID = jobID
		baseJob.StartedAt = 10000 + int64(idx)*10
		pairedCall[bool](t, g, stGo, b, stB, "insert_job", map[string]any{"job": baseJob})
		model = baseJob

		updArgs := map[string]any{"state": "killed"}
		expState := storage.JobState("killed")
		model.State = expState

		if tr[0].kind != 0 {
			updArgs["endedAt"] = nil
			model.EndedAt = nil
			if tr[0].kind == 2 {
				v := int64(3000 + idx)
				updArgs["endedAt"] = v
				model.EndedAt = &v
			}
		}
		if tr[1].kind != 0 {
			updArgs["exitCode"] = nil
			model.ExitCode = nil
			if tr[1].kind == 2 {
				v := int64(10 + idx)
				updArgs["exitCode"] = v
				model.ExitCode = &v
			}
		}
		if tr[2].kind != 0 {
			updArgs["signal"] = nil
			model.Signal = nil
			if tr[2].kind == 2 {
				v := "SIGUSR" + strconv.Itoa(1+idx%2)
				updArgs["signal"] = v
				model.Signal = &v
			}
		}
		pairedCall[bool](t, g, stGo, b, stB, "update_job_state", map[string]any{"jobId": jobID, "update": updArgs})
		got := pairedCall[*storage.JobRecord](t, g, stGo, b, stB, "get_job", map[string]any{"jobId": jobID})
		if !reflect.DeepEqual(got, &model) {
			t.Fatalf("triple %v job model mismatch:\ngot  %+v\nwant %+v", tr, got, model)
		}
	}

	// State-only update preserves completion fields.
	pairedCall[bool](t, g, stGo, b, stB, "update_job_state", map[string]any{"jobId": "j2", "update": map[string]any{"state": storage.JobLost}})
	j2After := pairedCall[*storage.JobRecord](t, g, stGo, b, stB, "get_job", map[string]any{"jobId": "j2"})
	if j2After == nil || j2After.State != storage.JobLost || j2After.EndedAt == nil || j2After.ExitCode == nil || j2After.Signal == nil {
		t.Fatalf("state-only update erased fields: %+v", j2After)
	}

	// ListJobsEndedBefore uses started_at < cutoff and state != 'running' (Go oddity preserved).
	pairedCall[[]storage.JobRecord](t, g, stGo, b, stB, "list_jobs_ended_before", map[string]any{"cutoffMs": int64(1500)})
	pairedCall[[]storage.JobRecord](t, g, stGo, b, stB, "list_jobs_ended_before", map[string]any{"cutoffMs": int64(2000)})
	pairedCall[[]storage.JobRecord](t, g, stGo, b, stB, "list_jobs_ended_before", map[string]any{"cutoffMs": int64(2001)})
	// Insert a 'running' row with non-null ended_at: must still be excluded by state != 'running'.
	pairedCall[bool](t, g, stGo, b, stB, "insert_job", map[string]any{"job": storage.JobRecord{JobID: "running-ended", Pid: 1, SessionID: "s1", Command: "", StartedAt: 10, EndedAt: int64Ptr(20), State: storage.JobRunning, LogPath: ""}})
	for _, j := range pairedCall[[]storage.JobRecord](t, g, stGo, b, stB, "list_jobs_ended_before", map[string]any{"cutoffMs": int64(100)}) {
		if j.JobID == "running-ended" {
			t.Fatal("running job included in ListJobsEndedBefore")
		}
	}

	// DeleteJob idempotent and missing-job update is a no-op.
	pairedCall[bool](t, g, stGo, b, stB, "delete_job", map[string]any{"jobId": "j1"})
	pairedCall[bool](t, g, stGo, b, stB, "delete_job", map[string]any{"jobId": "j1"})
	pairedCall[bool](t, g, stGo, b, stB, "update_job_state", map[string]any{"jobId": "missing-job", "update": map[string]any{"state": "lost"}})
	pairedDumpsEqual(t, g, stGo, b, stB)
}

func TestArchivesAndRegisterReadPathParity(t *testing.T) {
	stGo, stB := newState(t), newState(t)
	g := startGoClient(t, stGo)
	b := startProbe(t)

	pairedCall[storage.ArchiveTotals](t, g, stGo, b, stB, "archive_stats", nil)
	entries := []storage.ArchiveEntry{
		{ID: "aa1", Command: "seq 1 300", SizeChars: 100, CreatedAt: 1000, ContentPath: "/tmp/aa/aa1.txt"},
		{ID: "bb2", Command: "ls", SizeChars: 250, CreatedAt: 2000, ContentPath: "/tmp/bb/bb2.txt"},
		{ID: "尾-<>&", Command: "unicode \u2028 cmd", SizeChars: 0, CreatedAt: 2001, ContentPath: ""},
	}
	for _, e := range entries {
		pairedCall[bool](t, g, stGo, b, stB, "record_archive", map[string]any{"entry": e})
	}
	pairedCall[bool](t, g, stGo, b, stB, "record_archive", map[string]any{"entry": storage.ArchiveEntry{ID: "aa1", Command: "replaced", SizeChars: 200, CreatedAt: 3000, ContentPath: "/tmp/aa/aa1.txt"}})
	gotArch := pairedArchives(t, g, stGo, b, stB)
	if len(gotArch) != 3 || gotArch[0].ID != "aa1" || gotArch[0].SizeChars != 200 || gotArch[1].ID != "尾-<>&" {
		t.Fatalf("archive order/replace wrong: %+v", gotArch)
	}
	at := pairedCall[storage.ArchiveTotals](t, g, stGo, b, stB, "archive_stats", nil)
	if at.Count != 3 {
		t.Fatalf("archive count %d want 3", at.Count)
	}
	pairedCall[bool](t, g, stGo, b, stB, "delete_archive", map[string]any{"id": "aa1"})
	pairedCall[bool](t, g, stGo, b, stB, "delete_archive", map[string]any{"id": "missing-archive"})
	pairedDumpsEqual(t, g, stGo, b, stB)

	// Deterministic-timestamp register_read_path_at on shared paired states.
	type rrCall struct {
		path string
		hash *string
		at   int64
	}
	seq := []rrCall{
		{"/tmp/a.ts", nil, 1000},
		{"/tmp/a.ts", ptrStr("abc123"), 2000},
		{"/tmp/a.ts", nil, 3000},
		{"/tmp/a.ts", ptrStr(""), 4000},
		{"/tmp/a.ts", nil, 5000},
		{"/tmp/unicode-尾", ptrStr("d34db33f"), 6000},
		{"", ptrStr("empty-path"), 7000},
	}
	for _, s := range seq {
		pairedCall[bool](t, g, stGo, b, stB, "register_read_path_at", map[string]any{"path": s.path, "hash": s.hash, "at": s.at})
	}
	rows := pairedCall[[]readRegRow](t, g, stGo, b, stB, "read_registry_rows", nil)
	if len(rows) != 3 {
		t.Fatalf("read_registry count = %d, want 3 (conflict upsert)", len(rows))
	}
	for _, r := range rows {
		if r.Path == "/tmp/a.ts" {
			if r.Hash == nil || *r.Hash != "" || r.LastReadAt != 5000 {
				t.Fatalf("hash COALESCE/empty hash semantics wrong: %+v", r)
			}
		}
	}
	pairedDumpsEqual(t, g, stGo, b, stB)

	// Real wall-clock RegisterReadPath (public API) stamps current ms and preserves hashes.
	_ = g.call("register_read_path", map[string]any{"path": "/tmp/wall.ts", "hash": "h1"}, nil)
	_ = b.call("register_read_path", mergeArgs(stB.baseArgs(), map[string]any{"path": "/tmp/wall.ts", "hash": "h1"}), nil)
	t0g := time.Now().UnixMilli()
	_ = g.call("register_read_path", map[string]any{"path": "/tmp/wall.ts", "hash": nil}, nil)
	t1g := time.Now().UnixMilli()
	t0b := time.Now().UnixMilli()
	_ = b.call("register_read_path", mergeArgs(stB.baseArgs(), map[string]any{"path": "/tmp/wall.ts", "hash": nil}), nil)
	t1b := time.Now().UnixMilli()
	var grr, brr []readRegRow
	if err := g.call("read_registry_rows", nil, &grr); err != nil {
		t.Fatal(err)
	}
	if err := b.call("read_registry_rows", stB.baseArgs(), &brr); err != nil {
		t.Fatal(err)
	}
	checkWall := func(rows []readRegRow, lo, hi int64, label string) {
		t.Helper()
		found := false
		for _, r := range rows {
			if r.Path == "/tmp/wall.ts" {
				found = true
				if r.Hash == nil || *r.Hash != "h1" {
					t.Fatalf("%s hash not preserved after nil hash read: %+v", label, r)
				}
				if r.LastReadAt < lo || r.LastReadAt > hi {
					t.Fatalf("%s last_read_at %d outside measured window [%d, %d]", label, r.LastReadAt, lo, hi)
				}
			}
		}
		if !found {
			t.Fatalf("%s missing wall.ts row", label)
		}
	}
	checkWall(grr, t0g, t1g, "Go")
	checkWall(brr, t0b, t1b, "Blood")

	// Advisory error swallowing: CAVE_TOOLS_DATA_DIR points at a regular file -> open fails, RegisterReadPath must not fail.
	badGo, badB := newState(t), newState(t)
	for _, st := range []*testState{badGo, badB} {
		if err := os.WriteFile(st.data, []byte("not a dir"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gbad := startGoClient(t, badGo)
	bbad := startProbe(t)
	if _, _, failedList := statusBothOn(t, gbad, badGo.baseArgs(), bbad, badB.baseArgs(), "list_session_stats"); !failedList {
		t.Fatal("open on regular-file data dir unexpectedly succeeded")
	}
	if !pairedCall[bool](t, gbad, badGo, bbad, badB, "register_read_path", map[string]any{"path": "/tmp/advisory.ts", "hash": "h"}) {
		t.Fatal("advisory RegisterReadPath returned false instead of silent ok")
	}
}

func TestInvalidUTF8LegacyRegistryParity(t *testing.T) {
	stG, stB := newState(t), newState(t)
	rawLine := append([]byte("/tmp/bad"), 0xff)
	rawLine = append(rawLine, []byte(".ts\n")...)
	for _, st := range []*testState{stG, stB} {
		p := filepath.Join(st.claude, "cave-tools", "read-registry.txt")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, rawLine, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g := startGoClient(t, stG)
	b := startProbe(t)
	openOneGo(t, g, true)
	openOneB(t, b, stB, true)
	var grr, brr []readRegRow
	if err := g.call("read_registry_rows", nil, &grr); err != nil {
		t.Fatal(err)
	}
	if err := b.call("read_registry_rows", stB.baseArgs(), &brr); err != nil {
		t.Fatal(err)
	}
	if len(grr) != 1 || len(brr) != 1 {
		t.Fatalf("expected 1 row each, got %d and %d", len(grr), len(brr))
	}
	wantPath := "/tmp/bad\ufffd.ts"
	if grr[0].Path != wantPath || brr[0].Path != wantPath {
		t.Fatalf("invalid-UTF8 legacy registry paths differ: Go=%q (hex %x) Blood=%q (hex %x)", grr[0].Path, []byte(grr[0].Path), brr[0].Path, []byte(brr[0].Path))
	}
	t.Logf("invalid UTF-8 legacy registry parity: input hex=%x -> both Go and Blood path hex=%x", rawLine, []byte(brr[0].Path))
}

func TestTieOrderDocumentedDifference(t *testing.T) {
	stG, stB := newState(t), newState(t)
	g := startGoClient(t, stG)
	b := startProbe(t)
	// Two distinct rows with identical ORDER BY key created_at=2000.
	for _, a := range []storage.ArchiveEntry{
		{ID: "bb2", Command: "b", SizeChars: 1, CreatedAt: 2000, ContentPath: "/bb2.txt"},
		{ID: "尾", Command: "c", SizeChars: 1, CreatedAt: 2000, ContentPath: "/c.txt"},
	} {
		pairedCall[bool](t, g, stG, b, stB, "record_archive", map[string]any{"entry": a})
	}
	var ga, ba []storage.ArchiveEntry
	if err := g.call("list_archives", nil, &ga); err != nil {
		t.Fatal(err)
	}
	if err := b.call("list_archives", stB.baseArgs(), &ba); err != nil {
		t.Fatal(err)
	}
	ids := func(rows []storage.ArchiveEntry) []string {
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	t.Logf("TIE ORDER input: two archives createdAt=2000 ids bb2,尾 -> Go ListArchives order=%v, Blood ListArchives order=%v", ids(ga), ids(ba))
	assertArchivesMatch(t, ba, ga, stB.data, stG.data)
}
