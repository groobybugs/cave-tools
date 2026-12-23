//go:build parityblood

package cavestorage

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/storage"
)

func mustSQLBoth(t *testing.T, g caller, stGo *testState, b caller, stB *testState, q string) {
	t.Helper()
	got := pairedCall[bool](t, g, stGo, b, stB, "sql_exec", map[string]any{"query": q})
	if !got {
		t.Fatalf("sql_exec failed on one side: %s", q[:min(200, len(q))])
	}
}

func TestConcurrentPublicAPIDBlessWriters(t *testing.T) {
	st := newState(t)
	runGoHelper(t, st, "go-init")

	// Background Go writer using real storage.InsertJob.
	gwCmd := helperCommand(context.Background(), st, "go-writer", "PARITY_PREFIX=cgo", "PARITY_COUNT=1200", "PARITY_SLEEP_US=200")
	gwStdin, err := gwCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	gwOut, err := gwCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := gwCmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Read READY line.
	gwLine, err := bufio.NewReader(gwOut).ReadString('\n')
	if err != nil || strings.TrimSpace(gwLine) != "READY" {
		t.Fatalf("Go writer ready line = %q err=%v", gwLine, err)
	}
	if _, err := gwStdin.Write([]byte("GO\n")); err != nil {
		t.Fatal(err)
	}
	_ = gwStdin.Close()

	bp := startProbe(t)
	ba := func(extra map[string]any) map[string]any { return mergeArgs(st.baseArgs(), extra) }

	// Call db-less public cave.storage.insert_job and upsert_session while Go writer runs concurrently.
	for i := 0; i < 250; i++ {
		j := storage.JobRecord{
			JobID:     fmt.Sprintf("cblood-%d", i),
			Pid:       int64(5000 + i),
			SessionID: "cpar",
			Command:   "public insert concurrent",
			StartedAt: int64(i),
			State:     storage.JobRunning,
			LogPath:   "",
		}
		if err := bp.call("insert_job", ba(map[string]any{"job": j}), nil); err != nil {
			t.Fatalf("public db-less insert_job %d failed concurrently: %v", i, err)
		}
		if i%3 == 0 {
			s := storage.PersistedStats{Pid: int64(80000 + i), UpdatedAt: int64(i + 1), Savings: storage.SavingsStats{TotalCalls: int64(i)}}
			if err := bp.call("upsert_session", ba(map[string]any{"stats": s}), nil); err != nil {
				t.Fatalf("public db-less upsert_session %d failed concurrently: %v", i, err)
			}
		}
	}

	waitErr := make(chan error, 1)
	go func() { waitErr <- gwCmd.Wait() }()
	select {
	case err := <-waitErr:
		if err != nil {
			t.Fatalf("Go concurrent writer failed: %v", err)
		}
	case <-time.After(90 * time.Second):
		_ = gwCmd.Process.Kill()
		<-waitErr
		t.Fatal("Go concurrent writer timed out")
	}

	// Both engines read the same file and must see all 1200 Go + 250 Blood job rows.
	gc := startGoClient(t, st)
	gRows := func() []storage.JobRecord {
		var rows []storage.JobRecord
		if err := gc.call("list_jobs", nil, &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}()
	bRows := func() []storage.JobRecord {
		var rows []storage.JobRecord
		if err := bp.call("list_jobs", ba(map[string]any{"sessionId": nil}), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}()
	assertJobsMatch(t, bRows, gRows)
	ids := map[string]bool{}
	for _, r := range gRows {
		ids[r.JobID] = true
	}
	for i := 0; i < 1200; i++ {
		if !ids[fmt.Sprintf("cgo-%d", i)] {
			t.Fatalf("missing Go concurrent row cgo-%d", i)
		}
	}
	for i := 0; i < 250; i++ {
		if !ids[fmt.Sprintf("cblood-%d", i)] {
			t.Fatalf("missing Blood public concurrent row cblood-%d", i)
		}
	}

	db, err := sql.Open("sqlite", sqliteDSN(st.dbPath()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var integrity string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check = %q err=%v", integrity, err)
	}
	t.Logf("concurrent public db-less Blood writers + Go storage.InsertJob on one file: Go rows=1200, Blood insert_job rows=250 (+83 upserts), integrity=%s", integrity)
}

func TestLargeFiveMBSessionChildRowsLinear(t *testing.T) {
	stG, stB := newState(t), newState(t)
	g := startGoClient(t, stG)
	b := startProbe(t)
	// Initialize schema on both via real open.
	_ = pairedSessions(t, g, stG, b, stB, true)

	const nSessions = 2500
	const nTools = 20
	pad := strings.Repeat("P", 2200)

	// Batch insert sessions (unique updated_at so ORDER BY updated_at DESC is total order).
	for start := 0; start < nSessions; start += 25 {
		end := start + 25
		if end > nSessions {
			end = nSessions
		}
		var sb strings.Builder
		sb.WriteString("INSERT INTO sessions (pid, session_start, updated_at, ended_at, cache_hits, cache_misses, files_tracked, total_calls, saved_chars, budgets_json) VALUES ")
		for i := start; i < end; i++ {
			if i > start {
				sb.WriteByte(',')
			}
			pid := i + 1
			bj := fmt.Sprintf(`{"b0":{"maxLines":100,"headLines":40,"tailLines":40},"b1":{"maxLines":10.5,"headLines":2,"tailLines":3,"maxChars":99},"padcfg":{"maxLines":12.5,"pad":"%s"}}`, pad)
			fmt.Fprintf(&sb, "(%d,%d,%d,NULL,%d,%d,%d,%d,%d,%s)", pid, 1000+pid, 10000000-pid, pid%7, pid%5, pid%13, pid*2, pid*4, sqlQuote(bj))
		}
		mustSQLBoth(t, g, stG, b, stB, sb.String())
	}

	// Batch insert 50,000 tool_stats rows (~6 MB of child rows).
	toolNames := make([]string, nTools)
	for k := 0; k < nTools; k++ {
		toolNames[k] = fmt.Sprintf("tool_name_padding_%02d_%s", k, strings.Repeat("x", 50))
	}
	totalToolRows := 0
	for start := 0; start < nSessions; start += 25 {
		end := start + 25
		var sb strings.Builder
		sb.WriteString("INSERT INTO tool_stats (pid, tool_name, calls, raw_chars, compressed_chars, saved_chars) VALUES ")
		first := true
		for p := start + 1; p <= end; p++ {
			for k := 0; k < nTools; k++ {
				if !first {
					sb.WriteByte(',')
				}
				first = false
				fmt.Fprintf(&sb, "(%d,%s,%d,%d,%d,%d)", p, sqlQuote(toolNames[k]), k+1, p*10+k, p+k, p-k)
				totalToolRows++
			}
		}
		mustSQLBoth(t, g, stG, b, stB, sb.String())
	}
	if totalToolRows != 50000 {
		t.Fatalf("seeded tool rows %d", totalToolRows)
	}
	// Mark every fifth session ended to exercise lifetime summation too.
	mustSQLBoth(t, g, stG, b, stB, "UPDATE sessions SET ended_at = updated_at + 1 WHERE pid % 5 = 0")

	// Time both real public ListSessionStats implementations on the >5 MB budgets + >5 MB child-row dataset.
	t0 := time.Now()
	var gRows []storage.SessionStatsRow
	if err := g.call("list_session_stats", map[string]any{"includeEnded": true}, &gRows); err != nil {
		t.Fatal(err)
	}
	goDur := time.Since(t0)

	t1 := time.Now()
	var bRows []storage.SessionStatsRow
	if err := b.call("list_session_stats", mergeArgs(stB.baseArgs(), map[string]any{"includeEnded": true}), &bRows); err != nil {
		t.Fatal(err)
	}
	bloodDur := time.Since(t1)

	if !reflect.DeepEqual(gRows, bRows) {
		t.Fatalf("large ListSessionStats results differ (len Go=%d Blood=%d)", len(gRows), len(bRows))
	}
	if len(bRows) != nSessions || len(bRows[0].Savings.ByTool) != nTools || len(bRows[0].Budgets) != 3 {
		t.Fatalf("unexpected large result shape: sessions=%d byTool=%d budgets=%d", len(bRows), len(bRows[0].Savings.ByTool), len(bRows[0].Budgets))
	}
	pairedLifetime(t, g, stG, b, stB)
	sumBudgetBytes := func(path string) int64 {
		db, err := sql.Open("sqlite", sqliteDSN(path))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int64
		if err := db.QueryRow("SELECT COALESCE(SUM(LENGTH(budgets_json)), 0) FROM sessions").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	gsum := sumBudgetBytes(stG.dbPath())
	bsum := sumBudgetBytes(stB.dbPath())
	if gsum != bsum || bsum < 5*1024*1024 {
		t.Fatalf("budgets_json total bytes Go=%d Blood=%d, want equal and >5 MiB", gsum, bsum)
	}
	t.Logf(">5MB budgets_json total=%d bytes (>5 MiB) + 50,000 tool rows + 2,500 sessions: Go list=%s Blood list=%s (exact DeepEqual match, linear)", bsum, goDur, bloodDur)
	if bloodDur > 12*time.Second {
		t.Fatalf("Blood list_session_stats too slow (possible quadratic behavior): %s", bloodDur)
	}
}

func TestLargeFiveMBStringsAndBudgetsBothDirections(t *testing.T) {
	// Cross-direction >5 MB strings on ONE database file.
	st := newState(t)
	gs := startGoClient(t, st)
	bp := startProbe(t)
	ba := func(extra map[string]any) map[string]any { return mergeArgs(st.baseArgs(), extra) }

	bigPlain := strings.Repeat("A", 5*1024*1024) + "尾"
	bigEscapes := strings.Repeat("\"\\\n\t\r\b\f世界<>&\u2028", 230000) // > 5 MB with heavy JSON escapes and multibyte runes

	// Go writes big string -> Blood reads same file.
	if err := gs.call("record_archive", map[string]any{"entry": storage.ArchiveEntry{ID: "go-big", Command: bigPlain, SizeChars: int64(len(bigPlain)), CreatedAt: 10, ContentPath: "/big1.txt"}}, nil); err != nil {
		t.Fatal(err)
	}
	var bArch []storage.ArchiveEntry
	if err := bp.call("list_archives", ba(nil), &bArch); err != nil {
		t.Fatal(err)
	}
	if len(bArch) != 1 {
		t.Fatalf("Blood archive count = %d want 1", len(bArch))
	}
	if bArch[0].Command != bigPlain {
		t.Fatalf("Blood failed to read Go >5MB archive (len=%d want %d)", len(bArch[0].Command), len(bigPlain))
	}

	// Blood writes heavy-escape >5 MB string -> Go reads same file.
	bJob := storage.JobRecord{JobID: "b-big", Pid: 99, SessionID: "big", Command: bigEscapes, StartedAt: 20, State: storage.JobExited, LogPath: "/big.log"}
	if err := bp.call("insert_job", ba(map[string]any{"job": bJob}), nil); err != nil {
		t.Fatal(err)
	}
	var gJob *storage.JobRecord
	if err := gs.call("get_job", map[string]any{"jobId": "b-big"}, &gJob); err != nil {
		t.Fatal(err)
	}
	if gJob == nil {
		t.Fatal("Go did not find Blood big job")
	}
	if gJob.Command != bigEscapes {
		t.Fatalf("Go failed to read Blood >5MB escape-heavy job (got len=%d want %d)", len(gJob.Command), len(bigEscapes))
	}
	// Blood also reads back Go's large archive and its own job via typed public API.
	callBothOn[[]storage.ArchiveEntry](t, gs, nil, bp, ba(nil), "list_archives")
	callBothOn[*storage.JobRecord](t, gs, map[string]any{"jobId": "b-big"}, bp, ba(map[string]any{"jobId": "b-big"}), "get_job")

	// ~5 MB budgets map: byte-identical budgets_json and identical parsed maps.
	stG, stB := newState(t), newState(t)
	gg := startGoClient(t, stG)
	bb := startProbe(t)
	budgets := map[string]storage.BudgetConfig{}
	for i := 0; i < 60000; i++ {
		mc := float64(i%97) * 0.25
		b := storage.BudgetConfig{MaxLines: float64(i%2000) + 0.5, HeadLines: float64(i % 800), TailLines: float64(i % 800), MaxChars: &mc}
		if i%4 == 0 {
			b.MaxChars = nil
		}
		key := fmt.Sprintf("budget_tool_%05d_工具<&>", i)
		if i%1000 == 0 {
			key = fmt.Sprintf("budget_tool_%05d_世界<b>&\"q\"\n", i)
		}
		budgets[key] = b
	}
	stats := storage.PersistedStats{Pid: 777777, UpdatedAt: 42, Budgets: budgets}
	if err := gg.call("upsert_session", map[string]any{"stats": stats}, nil); err != nil {
		t.Fatal(err)
	}
	if err := bb.call("upsert_session", mergeArgs(stB.baseArgs(), map[string]any{"stats": stats}), nil); err != nil {
		t.Fatal(err)
	}
	var gd, bd string
	if err := gg.call("dump", nil, &gd); err != nil {
		t.Fatal(err)
	}
	if err := bb.call("dump", stB.baseArgs(), &bd); err != nil {
		t.Fatal(err)
	}
	gRaw := budgetsJSONByPID(t, gd)[777777]
	bRaw := budgetsJSONByPID(t, bd)[777777]
	t.Logf("60,000-entry budgets_json byte length Go=%d Blood=%d", len(gRaw), len(bRaw))
	if len(gRaw) < 5*1024*1024 {
		t.Fatalf("budgets_json should exceed 5 MB, got %d", len(gRaw))
	}
	if gRaw != bRaw {
		t.Fatalf("5 MB budgets_json bytes differ (Go len=%d Blood len=%d)", len(gRaw), len(bRaw))
	}
	pairedSessions(t, gg, stG, bb, stB, true)
}
