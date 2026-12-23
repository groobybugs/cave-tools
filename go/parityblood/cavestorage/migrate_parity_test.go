//go:build parityblood

package cavestorage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand"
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

func writeRelFile(t *testing.T, base, rel, body string) string {
	t.Helper()
	p := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func writeBothRelFile(t *testing.T, stG, stB *testState, which, rel, body string) {
	t.Helper()
	if which == "data" {
		writeRelFile(t, stG.data, rel, body)
		writeRelFile(t, stB.data, rel, body)
	} else {
		writeRelFile(t, stG.claude, rel, body)
		writeRelFile(t, stB.claude, rel, body)
	}
}

func openOneGo(t *testing.T, g caller, inc bool) []storage.SessionStatsRow {
	t.Helper()
	var rows []storage.SessionStatsRow
	if err := g.call("list_session_stats", map[string]any{"includeEnded": inc}, &rows); err != nil {
		t.Fatalf("Go open/migrate failed: %v", err)
	}
	return rows
}

func openOneB(t *testing.T, b caller, stB *testState, inc bool) []storage.SessionStatsRow {
	t.Helper()
	var rows []storage.SessionStatsRow
	if err := b.call("list_session_stats", mergeArgs(stB.baseArgs(), map[string]any{"includeEnded": inc}), &rows); err != nil {
		t.Fatalf("Blood open/migrate failed: %v", err)
	}
	return rows
}

func TestLegacyMigrationRichEdgeParity(t *testing.T) {
	stG, stB := newState(t), newState(t)
	writeBothRelFile(t, stG, stB, "data", "lifetime.json", lifetimeFixtureJSON)

	sessions := map[string]string{
		"01-full.json":           `{"pid":101,"sessionStart":10,"updatedAt":20,"cache":{"hits":2,"misses":1,"filesTracked":5},"savings":{"totalCalls":3,"rawChars":300,"compressionSavedChars":150,"dedupSavedChars":50,"savedChars":200,"byTool":{"cave__read":{"calls":3,"rawChars":300,"savedChars":200},"\u0041":{"calls":1}}},"rtk":{"rewrites":1,"alreadyWrapped":2,"passthrough":3},"budgets":{"cave__read":{"maxLines":100,"headLines":40,"tailLines":40,"maxChars":2000}},"bounces":{"totalBounces":2,"totalWastedChars":33,"byExtension":{".go":{"totalReads":2,"bounces":2,"wastedChars":33}}}}`,
		"02-partial.json":        `{"pid":4242,"sessionStart":1,"updatedAt":2,"cache":{"hits":1,"misses":null},"savings":{"totalCalls":3}}`,
		"03-minimal.json":        `{"pid":4243}`,
		"04-strings.json":        `{"pid":4245,"cache":{"hits":"5"},"rtk":"nope"}`,
		"no-pid.json":            `{"sessionStart":1}`,
		"string-pid.json":        `{"pid":"4244"}`,
		"null-pid.json":          `{"pid":null}`,
		"bool-pid.json":          `{"pid":true}`,
		"huge-pid.json":          `{"pid":1e400}`,
		"array.json":             `[1,2]`,
		"null-root.json":         `null`,
		"broken.json":            `{`,
		"trailing.json":          `{"pid":9999} trailing`,
		"notes.txt":              `{"pid":8888}`,
		"10-dup.json":            `{"pid":777,"updatedAt":10,"savings":{"totalCalls":1}}`,
		"20-dup.json":            `{"pid":777,"updatedAt":20,"savings":{"totalCalls":2}}`,
		"90-later-sorted.json":   `{"pid":778,"updatedAt":90,"savings":{"totalCalls":90}}`,
		"05-earlier-sorted.json": `{"pid":778,"updatedAt":5,"savings":{"totalCalls":5}}`,
		"frac-pid.json":          `{"pid":42.9,"sessionStart":12.9,"cache":{"hits":-2.9}}`,
		"big-pid.json":           `{"pid":1e20}`,
		"neg-big-pid.json":       `{"pid":-1e20}`,
		"cs-1.json":              `{"pid":5101,"savings":{"totalCalls":4,"rawChars":1000,"savedChars":500}}`,
		"cs-2.json":              `{"pid":5102,"savings":{"compressionSavedChars":null,"savedChars":500}}`,
		"cs-3.json":              `{"pid":5103,"savings":{"compressionSavedChars":0,"savedChars":500}}`,
		"cs-4.json":              `{"pid":5104,"savings":{"compressionSavedChars":400,"savedChars":500}}`,
		"cs-5.json":              `{"pid":5105,"savings":{"compressionSavedChars":"400","savedChars":500}}`,
		"budgets.json":           `{"pid":6001,"budgets":{"nullcfg":null,"empty":{},"dupNull":{"maxLines":12.5,"maxLines":null},"dupBad":{"maxLines":"x","maxLines":3},"huge":{"maxLines":1e400},"floatChars":{"maxChars":1.25},"strLines":{"maxLines":"5"},"arr":[1],"\u0042":{"maxLines":7}}}`,
	}
	// Create 90-later-sorted before 05-earlier-sorted on disk to prove lexical sort.
	writeBothRelFile(t, stG, stB, "data", "sessions/90-later-sorted.json", sessions["90-later-sorted.json"])
	delete(sessions, "90-later-sorted.json")
	for name, body := range sessions {
		writeBothRelFile(t, stG, stB, "data", "sessions/"+name, body)
	}
	_ = os.Mkdir(filepath.Join(stG.data, "sessions", "dir.json"), 0o700)
	_ = os.Mkdir(filepath.Join(stB.data, "sessions", "dir.json"), 0o700)

	registry := "  /tmp/one.ts  \n\n/tmp/two.ts\n\ufeff/tmp/three.ts\n/tmp/four.ts\u0085\n\u00a0/tmp/nbsp.ts\u00a0\n\u2028/tmp/ls.ts\u2029\n  /tmp/cr.ts \r\n\u200b/tmp/zwsp.ts\n /tmp/one.ts \n"
	writeBothRelFile(t, stG, stB, "claude", "cave-tools/read-registry.txt", registry)

	archives := map[string]string{
		"archives/ab/abc123.meta.json":        `{"id":"abc123","command":"seq 1 10","sizeChars":42,"createdAt":1700000009999}`,
		"archives/ab/abc123.txt":              "content",
		"archives/ab/corrupt.meta.json":       `"nope"`,
		"archives/ab/float.meta.json":         `{"id":"fl","sizeChars":1.0}`,
		"archives/ab/exp.meta.json":           `{"id":"exp","sizeChars":1e3}`,
		"archives/ab/nulls.meta.json":         `{"id":"ok2","sizeChars":null,"createdAt":null,"command":null}`,
		"archives/ab/neg.meta.json":           `{"id":"neg","sizeChars":-5,"createdAt":-9}`,
		"archives/ab/dupnull.meta.json":       `{"id":"dup","id":null}`,
		"archives/ab/dupbad.meta.json":        `{"id":123,"id":"good"}`,
		"archives/ab/dupstr.meta.json":        `{"id":"first","id":"last"}`,
		"archives/ab/notmeta.json":            `{"id":"notmeta"}`,
		"archives/loose.txt":                  "loose",
		"archives/zz/null.meta.json":          `null`,
		"archives/z-prefix/collide.meta.json": `{"id":"collide","command":"from-z","sizeChars":1,"createdAt":1}`,
		"archives/a-prefix/collide.meta.json": `{"id":"collide","command":"from-a","sizeChars":2,"createdAt":2}`,
	}
	for rel, body := range archives {
		writeBothRelFile(t, stG, stB, "data", rel, body)
	}
	for _, st := range []*testState{stG, stB} {
		ext := filepath.Join(st.root, "external-arch-prefix")
		if err := os.MkdirAll(ext, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ext, "sym.meta.json"), []byte(`{"id":"sym1","command":"sym","sizeChars":5,"createdAt":50}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(ext, filepath.Join(st.data, "archives", "symdir")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(ext, "sym.meta.json"), filepath.Join(st.data, "archives", "symfile")); err != nil {
			t.Fatal(err)
		}
	}

	t0g := time.Now().UnixMilli()
	g := startGoClient(t, stG)
	gRowsFirst := openOneGo(t, g, true)
	t1g := time.Now().UnixMilli()

	t0b := time.Now().UnixMilli()
	b := startProbe(t)
	bRowsFirst := openOneB(t, b, stB, true)
	t1b := time.Now().UnixMilli()

	assertSessionsMatch(t, bRowsFirst, gRowsFirst)
	pairedSessions(t, g, stG, b, stB, false)
	pairedLifetime(t, g, stG, b, stB)
	pairedArchives(t, g, stG, b, stB)
	var gDumpCaller caller = g
	legacyDumpsEq := func() {
		t.Helper()
		var gd, bd string
		if err := gDumpCaller.call("dump", nil, &gd); err != nil {
			t.Fatal(err)
		}
		if err := b.call("dump", stB.baseArgs(), &bd); err != nil {
			t.Fatal(err)
		}
		if normDumpRegTime(gd, stG.data) != normDumpRegTime(bd, stB.data) {
			t.Fatalf("legacy dumps differ beyond read_registry wall timestamps")
		}
	}
	legacyDumpsEq()

	rows := pairedSessions(t, g, stG, b, stB, true)
	byPid := map[int64]storage.SessionStatsRow{}
	for _, r := range rows {
		byPid[r.Pid] = r
	}
	for _, wantPid := range []int64{101, 4242, 4243, 4245, 777, 778, 42, -9223372036854775808, 5101, 5104, 6001} {
		if _, ok := byPid[wantPid]; !ok {
			t.Fatalf("expected migrated pid %d missing (have %d sessions)", wantPid, len(rows))
		}
	}
	for _, absentPid := range []int64{9999, 8888, 4244} {
		if _, ok := byPid[absentPid]; ok {
			t.Fatalf("unexpected pid %d migrated", absentPid)
		}
	}
	if byPid[777].Savings.TotalCalls != 2 {
		t.Fatalf("filename sort collision winner wrong: totalCalls=%d want 2", byPid[777].Savings.TotalCalls)
	}
	if byPid[778].Savings.TotalCalls != 90 {
		t.Fatalf("filename sort vs creation order failed: totalCalls=%d want 90", byPid[778].Savings.TotalCalls)
	}
	if byPid[42].SessionStart != 12 || byPid[42].Cache.Hits != -2 {
		t.Fatalf("fractional legacy numbers truncation wrong: %+v", byPid[42])
	}
	if byPid[5101].Savings.CompressionSavedChars != 0 || byPid[5104].Savings.CompressionSavedChars != 400 {
		t.Fatal("compressionSavedChars num() normalization wrong")
	}
	b6 := byPid[6001].Budgets
	for _, wantKey := range []string{"nullcfg", "empty", "dupNull", "floatChars", "B"} {
		if _, ok := b6[wantKey]; !ok {
			t.Fatalf("expected budget key %q present in %+v", wantKey, b6)
		}
	}
	for _, absentKey := range []string{"dupBad", "huge", "strLines", "arr"} {
		if _, ok := b6[absentKey]; ok {
			t.Fatalf("unexpected budget key %q present in %+v", absentKey, b6)
		}
	}
	if b6["dupNull"].MaxLines != 12.5 || b6["floatChars"].MaxChars == nil || *b6["floatChars"].MaxChars != 1.25 {
		t.Fatalf("budget null/number merge wrong: %+v", b6)
	}

	archs := pairedArchives(t, g, stG, b, stB)
	archIDs := map[string]storage.ArchiveEntry{}
	for _, a := range archs {
		archIDs[a.ID] = a
	}
	for _, absent := range []string{"fl", "exp", "good", "notmeta", "first"} {
		if _, ok := archIDs[absent]; ok {
			t.Fatalf("unexpected archive id %q present", absent)
		}
	}
	for _, wantID := range []string{"abc123", "ok2", "neg", "dup", "last", "", "sym1", "collide"} {
		if _, ok := archIDs[wantID]; !ok {
			t.Fatalf("expected archive id %q missing (have %d archives)", wantID, len(archs))
		}
	}
	if archIDs["collide"].Command != "from-a" {
		t.Fatalf("sorted prefix collision expected from-a, got %q", archIDs["collide"].Command)
	}

	var grr, brr []readRegRow
	if err := g.call("read_registry_rows", nil, &grr); err != nil {
		t.Fatal(err)
	}
	if err := b.call("read_registry_rows", stB.baseArgs(), &brr); err != nil {
		t.Fatal(err)
	}
	extractPaths := func(rows []readRegRow, lo, hi int64, label string) []string {
		var ps []string
		for _, r := range rows {
			ps = append(ps, r.Path)
			if r.Hash != nil {
				t.Fatalf("%s migrated hash should be NULL: %+v", label, r)
			}
			if r.LastReadAt < lo || r.LastReadAt > hi {
				t.Fatalf("%s migrated last_read_at %d outside [%d,%d] for %q", label, r.LastReadAt, lo, hi, r.Path)
			}
		}
		return ps
	}
	gp := extractPaths(grr, t0g, t1g, "Go")
	bpPaths := extractPaths(brr, t0b, t1b, "Blood")
	wantPaths := []string{"/tmp/cr.ts", "/tmp/four.ts\u0085", "/tmp/ls.ts", "/tmp/nbsp.ts", "/tmp/one.ts", "/tmp/three.ts", "/tmp/two.ts", "\u200b/tmp/zwsp.ts"}
	sort.Strings(wantPaths)
	if !reflect.DeepEqual(gp, wantPaths) || !reflect.DeepEqual(bpPaths, wantPaths) {
		t.Fatalf("migrated read registry paths mismatch:\nGo=%q\nBlood=%q\nwant=%q", gp, bpPaths, wantPaths)
	}

	// Idempotency: adding new legacy files after marker 'done' must not re-import on reopen.
	g.close()
	_ = writeRelFile(t, stG.data, "sessions/new-after.json", `{"pid":1234567}`)
	_ = writeRelFile(t, stB.data, "sessions/new-after.json", `{"pid":1234567}`)
	_ = writeRelFile(t, stG.claude, "cave-tools/read-registry.txt", "/tmp/new-after.ts\n")
	_ = writeRelFile(t, stB.claude, "cave-tools/read-registry.txt", "/tmp/new-after.ts\n")
	gsReopen := startGoClient(t, stG)
	gDumpCaller = gsReopen
	r1 := openOneGo(t, gsReopen, true)
	r2 := openOneB(t, b, stB, true)
	assertSessionsMatch(t, r2, r1)
	assertSessionsMatch(t, r1, rows)
	legacyDumpsEq()
	lt1 := pairedLifetime(t, gsReopen, stG, b, stB)
	if lt1.BankedSessions != 2 || lt1.Calls != 10 {
		t.Fatalf("lifetime migration baseline wrong: %+v", lt1)
	}
}

func normDumpRegTime(text, dataDir string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "read_registry\t") {
			parts := strings.Split(line, "\t")
			if len(parts) == 4 {
				parts[3] = "TS"
				line = strings.Join(parts, "\t")
			}
		}
		lines[i] = line
	}
	return normDumpDir(strings.Join(lines, "\n"), dataDir)
}

func TestLegacyLifetimeVariantsParity(t *testing.T) {
	cases := []string{
		`{"calls":null,"bankedSessions":2}`,
		`{"unknown":"abc","calls":7}`,
		`null`,
		`{"calls":1e3}`,
		`{"calls":10.5}`,
		`{"calls":"12"}`,
		`{"calls":9223372036854775807}`,
		`{"calls":9223372036854775808}`,
		`{"calls":5,"calls":null}`,
		`{"calls":5,"calls":8}`,
		`{"calls":"bad","calls":9}`,
		`{"calls":9} extra`,
		`[]`,
		`{bad`,
	}
	for i, body := range cases {
		t.Run(fmt.Sprintf("case_%02d", i), func(t *testing.T) {
			stG, stB := newState(t), newState(t)
			writeBothRelFile(t, stG, stB, "data", "lifetime.json", body)
			g := startGoClient(t, stG)
			b := startProbe(t)
			openOneGo(t, g, true)
			openOneB(t, b, stB, true)
			pairedLifetime(t, g, stG, b, stB)
			pairedDumpsEqual(t, g, stG, b, stB)
		})
	}
}

func TestLegacyInsertOrIgnorePreexistingRows(t *testing.T) {
	stG, stB := newState(t), newState(t)
	for _, st := range []*testState{stG, stB} {
		if err := os.MkdirAll(st.data, 0o700); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", sqliteDSN(st.dbPath()))
		if err != nil {
			t.Fatal(err)
		}
		_, execErr := db.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
			CREATE TABLE read_registry (path TEXT PRIMARY KEY, hash TEXT, last_read_at INTEGER NOT NULL);
			INSERT INTO read_registry (path, hash, last_read_at) VALUES ('/tmp/one.ts', 'keep-me', 42);`)
		db.Close()
		if execErr != nil {
			t.Fatal(execErr)
		}
	}
	registry := "/tmp/one.ts\n/tmp/two.ts\n"
	writeBothRelFile(t, stG, stB, "claude", "cave-tools/read-registry.txt", registry)

	g := startGoClient(t, stG)
	t0g := time.Now().UnixMilli()
	openOneGo(t, g, true)
	t1g := time.Now().UnixMilli()

	b := startProbe(t)
	t0b := time.Now().UnixMilli()
	openOneB(t, b, stB, true)
	t1b := time.Now().UnixMilli()

	var grr, brr []readRegRow
	if err := g.call("read_registry_rows", nil, &grr); err != nil {
		t.Fatal(err)
	}
	if err := b.call("read_registry_rows", stB.baseArgs(), &brr); err != nil {
		t.Fatal(err)
	}
	check := func(rows []readRegRow, lo, hi int64) {
		t.Helper()
		if len(rows) != 2 {
			t.Fatalf("want 2 read_registry rows, got %+v", rows)
		}
		for _, r := range rows {
			if r.Path == "/tmp/one.ts" {
				if r.Hash == nil || *r.Hash != "keep-me" || r.LastReadAt != 42 {
					t.Fatalf("preexisting row overwritten by INSERT OR IGNORE: %+v", r)
				}
			} else if r.Path == "/tmp/two.ts" {
				if r.Hash != nil || r.LastReadAt < lo || r.LastReadAt > hi {
					t.Fatalf("migrated row wrong: %+v (window %d..%d)", r, lo, hi)
				}
			} else {
				t.Fatalf("unexpected path %q", r.Path)
			}
		}
	}
	check(grr, t0g, t1g)
	check(brr, t0b, t1b)
}

func TestLegacyMigrationSessionsNotDirAndRetryParity(t *testing.T) {
	stG, stB := newState(t), newState(t)
	for _, st := range []*testState{stG, stB} {
		if err := os.MkdirAll(st.data, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(st.data, "sessions"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g := startGoClient(t, stG)
	b := startProbe(t)
	ga := mergeArgs(stG.baseArgs(), map[string]any{"includeEnded": true})
	ba := mergeArgs(stB.baseArgs(), map[string]any{"includeEnded": true})
	goErr, bErr, failed := statusBothOn(t, g, ga, b, ba, "list_session_stats")
	if !failed {
		t.Fatal("sessions regular file should make openDB fail (Go TestLegacyMigrationSessionsPathNotDir)")
	}
	t.Logf("sessions ENOTDIR error texts: Go=%q Blood=%q", goErr, bErr)

	// Failed migration transaction must not have written the 'done' marker.
	for _, st := range []*testState{stG, stB} {
		db, err := sql.Open("sqlite", "file:"+st.dbPath()+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		var val string
		err = db.QueryRow("SELECT value FROM meta WHERE key = 'legacy_migration_v1'").Scan(&val)
		db.Close()
		if err != sql.ErrNoRows {
			t.Fatalf("expected no migration marker after failed migration on %s, got val=%q err=%v", st.root, val, err)
		}
	}

	// Remove regular file, provide real legacy sessions, and verify fresh migration succeeds.
	for _, st := range []*testState{stG, stB} {
		if err := os.Remove(filepath.Join(st.data, "sessions")); err != nil {
			t.Fatal(err)
		}
	}
	writeBothRelFile(t, stG, stB, "data", "sessions/77.json", `{"pid":77,"savings":{"savedChars":40}}`)
	g.close()
	g2 := startGoClient(t, stG)
	rowsG := openOneGo(t, g2, true)
	rowsB := openOneB(t, b, stB, true)
	assertSessionsMatch(t, rowsB, rowsG)
	if len(rowsG) != 1 || rowsG[0].Pid != 77 {
		t.Fatalf("retry migration after ENOTDIR failed: %+v vs %+v", rowsG, rowsB)
	}
	pairedDumpsEqual(t, g2, stG, b, stB)
}

func TestSeededRandomLegacyMigrationParity(t *testing.T) {
	rng := rand.New(rand.NewSource(20261223))
	const batches = 20
	const perBatch = 100
	migratedTotal := 0

	strPool := []string{"", "a", "尾", "\ufeff", "\u0085", "<>&", "x/y", "12", "a b", "deadbeef"}
	numTokens := []string{
		"0", "-0", "1", "-1", "42.9", "-2.5", "1.0", "1e3", "1e20", "-1e20", "1e400",
		"-1e400", "1e-400", "9223372036854775807", "9223372036854775808", "-9223372036854775809",
		"0.5", "1.25", "123456789012345",
	}
	sessKeys := []string{
		"pid", "sessionStart", "updatedAt", "cache", "savings", "rtk", "budgets", "bounces",
		"unknown", "hits", "byTool", "byExtension", "maxLines", "maxChars", "totalCalls", "savedChars",
	}
	lifeKeys := []string{
		"bankedSessions", "calls", "rawChars", "compressedChars", "compressionSavedChars",
		"dedupSavedChars", "savedChars", "hits", "misses", "rtkRewrites", "rtkAlreadyWrapped",
		"rtkPassthrough", "updatedAt", "totalBounces", "totalWastedChars", "unknown",
	}

	var randVal func(depth int) string
	stringGen := func() string {
		if rng.Intn(2) == 0 {
			b, _ := json.Marshal(strPool[rng.Intn(len(strPool))])
			return string(b)
		}
		s := ""
		n := rng.Intn(8)
		for i := 0; i < n; i++ {
			s += string(rune('a' + rng.Intn(26)))
		}
		b, _ := json.Marshal(s)
		return string(b)
	}

	randVal = func(depth int) string {
		switch rng.Intn(12) {
		case 0:
			return "null"
		case 1:
			if rng.Intn(2) == 0 {
				return "true"
			}
			return "false"
		case 2:
			return stringGen()
		case 3, 4, 5:
			return numTokens[rng.Intn(len(numTokens))]
		}
		if depth < 2 && rng.Intn(2) == 0 {
			n := rng.Intn(4)
			parts := make([]string, 0, n)
			for i := 0; i < n; i++ {
				parts = append(parts, stringGen()+":"+randVal(depth+1))
			}
			return "{" + strings.Join(parts, ",") + "}"
		}
		if depth < 2 && rng.Intn(3) == 0 {
			n := rng.Intn(3)
			parts := make([]string, 0, n)
			for i := 0; i < n; i++ {
				parts = append(parts, randVal(depth+1))
			}
			return "[" + strings.Join(parts, ",") + "]"
		}
		return strconv.FormatInt(rng.Int63n(200000)-100000, 10)
	}

	randSessionBody := func() string {
		switch rng.Intn(20) {
		case 0:
			return "[" + numTokens[rng.Intn(len(numTokens))] + "]"
		case 1:
			return "null"
		}
		n := rng.Intn(10)
		parts := make([]string, 0, n+1)
		if rng.Intn(10) < 8 {
			pv := numTokens[rng.Intn(len(numTokens))]
			if rng.Intn(2) == 0 {
				pv = strconv.Itoa(rng.Intn(3000) - 100)
			}
			parts = append(parts, `"pid":`+pv)
		}
		for i := 0; i < n; i++ {
			k := sessKeys[rng.Intn(len(sessKeys))]
			kb, _ := json.Marshal(k)
			parts = append(parts, string(kb)+":"+randVal(0))
		}
		body := "{" + strings.Join(parts, ",") + "}"
		if rng.Intn(12) == 0 {
			body += " trailing"
		}
		return body
	}

	randLifetimeBody := func() string {
		n := rng.Intn(8)
		parts := make([]string, 0, n)
		for i := 0; i < n; i++ {
			k := lifeKeys[rng.Intn(len(lifeKeys))]
			parts = append(parts, `"`+k+`":`+randVal(0))
		}
		body := "{" + strings.Join(parts, ",") + "}"
		if rng.Intn(8) == 0 {
			return "null"
		}
		return body
	}

	metaKeys := []string{"id", "command", "sizeChars", "createdAt"}
	randMetaBody := func() string {
		n := 1 + rng.Intn(6)
		parts := make([]string, 0, n)
		for i := 0; i < n; i++ {
			k := metaKeys[rng.Intn(len(metaKeys))]
			var v string
			if k == "id" {
				switch rng.Intn(4) {
				case 0:
					v = "null"
				case 1:
					v = stringGen()
				default:
					ids := []string{`"a"`, `"b"`, `"c"`, `"尾"`, `""`}
					v = ids[rng.Intn(len(ids))]
				}
			} else {
				v = randVal(0)
			}
			parts = append(parts, `"`+k+`":`+v)
		}
		return "{" + strings.Join(parts, ",") + "}"
	}

	for batch := 0; batch < batches; batch++ {
		t.Run(fmt.Sprintf("batch_%02d", batch), func(t *testing.T) {
			stG, stB := newState(t), newState(t)
			for i := 0; i < perBatch; i++ {
				name := fmt.Sprintf("sessions/%04d.json", i)
				body := randSessionBody()
				writeBothRelFile(t, stG, stB, "data", name, body)
			}
			writeBothRelFile(t, stG, stB, "data", "lifetime.json", randLifetimeBody())
			for j := 0; j < 12; j++ {
				prefix := fmt.Sprintf("p%d", j%4)
				fname := fmt.Sprintf("archives/%s/%02d.meta.json", prefix, j)
				writeBothRelFile(t, stG, stB, "data", fname, randMetaBody())
			}
			g := startGoClient(t, stG)
			b := startProbe(t)
			gRows := openOneGo(t, g, true)
			bRows := openOneB(t, b, stB, true)
			assertSessionsMatch(t, bRows, gRows)
			migratedTotal += len(gRows)
			pairedSessions(t, g, stG, b, stB, false)
			pairedLifetime(t, g, stG, b, stB)
			pairedArchives(t, g, stG, b, stB)
			pairedDumpsEqual(t, g, stG, b, stB)
		})
	}
	if migratedTotal == 0 {
		t.Fatal("random legacy migration produced zero sessions; fuzzer not exercising migration")
	}
	t.Logf("random legacy migration parity: %d random session files across %d batches, %d sessions migrated, plus %d random lifetime and %d random archive meta files", batches*perBatch, batches, migratedTotal, batches, batches*12)
}
