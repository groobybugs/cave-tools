//go:build parityblood

package cavestorage

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func helperCommand(ctx context.Context, st *testState, mode string, extraEnv ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Env = append(st.env(), "CAVE_STORAGE_HELPER="+mode)
	cmd.Env = append(cmd.Env, extraEnv...)
	return cmd
}

func runGoHelper(t *testing.T, st *testState, mode string, extraEnv ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := helperCommand(ctx, st, mode, extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("go helper %s timed out\nstdout:\n%s\nstderr:\n%s", mode, stdout.String(), stderr.String())
	}
	if err != nil {
		t.Fatalf("go helper %s failed: %v\nstdout:\n%s\nstderr:\n%s", mode, err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func bloodCommand(t *testing.T, ctx context.Context, st *testState, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(ctx, buildBloodProbe(t), args...)
	cmd.Env = st.env()
	return cmd
}

func runBloodOK(t *testing.T, st *testState, timeout time.Duration, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := bloodCommand(t, ctx, st, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("blood %v timed out after %s\nstdout:\n%s\nstderr:\n%s", args, timeout, stdout.String(), stderr.String())
	}
	if err != nil {
		t.Fatalf("blood %v failed: %v\nstdout:\n%s\nstderr:\n%s", args, err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func linesOf(s string) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	sort.Strings(out)
	return out
}

func containsLine(lines []string, want string) bool {
	for _, l := range lines {
		if l == want {
			return true
		}
	}
	return false
}

type readyProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader *bufio.Reader
	stderr *bytes.Buffer
}

func startReady(t *testing.T, cmd *exec.Cmd) *readyProc {
	t.Helper()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start process: %v", err)
	}
	p := &readyProc{cmd: cmd, stdin: stdin, reader: bufio.NewReader(stdout), stderr: stderr}
	t.Cleanup(func() {
		if p.cmd.Process != nil && p.cmd.ProcessState == nil {
			_ = p.cmd.Process.Kill()
			_ = p.cmd.Wait()
		}
	})
	return p
}

func (p *readyProc) waitLine(t *testing.T, want string, timeout time.Duration) {
	t.Helper()
	type res struct {
		line string
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		line, err := p.reader.ReadString('\n')
		ch <- res{strings.TrimRight(line, "\r\n"), err}
	}()
	select {
	case got := <-ch:
		if got.err != nil {
			t.Fatalf("read line failed: %v; stderr: %s", got.err, p.stderr.String())
		}
		if got.line != want {
			t.Fatalf("line = %q, want %q; stderr: %s", got.line, want, p.stderr.String())
		}
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
		t.Fatalf("timed out waiting for %q; stderr: %s", want, p.stderr.String())
	}
}

func (p *readyProc) waitExit(t *testing.T, timeout time.Duration) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill()
		<-done
		t.Fatalf("process exit timed out after %s; stderr: %s", timeout, p.stderr.String())
		return nil
	}
}

func TestProcessSchemaAndPragmasCrossReads(t *testing.T) {
	stGo := newState(t)
	stB := newState(t)
	runGoHelper(t, stGo, "go-init")
	runBloodOK(t, stB, 30*time.Second, "init")

	goDumpGo := runGoHelper(t, stGo, "go-dump")
	goDumpBlood := runGoHelper(t, stB, "go-dump")
	bloodDumpGo := runBloodOK(t, stGo, 30*time.Second, "dump")
	bloodDumpBlood := runBloodOK(t, stB, 30*time.Second, "dump")

	for _, s := range []string{goDumpGo, bloodDumpBlood} {
		for _, want := range []string{
			"pragma\tjournal_mode\twal\n",
			"pragma\tsynchronous\t1\n",
			"pragma\tbusy_timeout\t5000\n",
			"pragma\tuser_version\t0\n",
		} {
			if !strings.Contains(s, want) {
				t.Fatalf("dump missing %q", want)
			}
		}
	}
	// Byte-for-byte cross-read equality on both directions (timestamps included: both empty initially).
	if normDumpDir(goDumpGo, stGo.data) != normDumpDir(goDumpBlood, stB.data) {
		t.Fatal("Go-created DB and Blood-created DB full dumps differ")
	}
	if normDumpDir(bloodDumpGo, stGo.data) != normDumpDir(goDumpGo, stGo.data) {
		t.Fatal("Blood dump of Go DB differs from Go dump of Go DB")
	}
	if normDumpDir(goDumpBlood, stB.data) != normDumpDir(bloodDumpBlood, stB.data) {
		t.Fatal("Go dump of Blood DB differs from Blood dump of Blood DB")
	}
	if !strings.Contains(bloodDumpGo, hex.EncodeToString([]byte("sessions"))) {
		t.Fatal("Blood schema dump missing sessions table")
	}
}

func verifyEdgeRows(t *testing.T, dbPath string) {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		t.Fatalf("open %s: %v", dbPath, err)
	}
	defer db.Close()
	var largeLen int64
	if err := db.QueryRow("SELECT length(command) FROM archive_meta WHERE id = 'arch-large'").Scan(&largeLen); err != nil {
		t.Fatalf("large text: %v", err)
	}
	if largeLen <= 1048576 {
		t.Fatalf("large text length = %d, want > 1 MiB", largeLen)
	}
	var n, e, x, s int64
	if err := db.QueryRow("SELECT workdir IS NULL, ended_at IS NULL, exit_code IS NULL, signal IS NULL FROM jobs WHERE job_id = 'job-null'").Scan(&n, &e, &x, &s); err != nil {
		t.Fatalf("null job: %v", err)
	}
	if n != 1 || e != 1 || x != 1 || s != 1 {
		t.Fatalf("job-null null flags = %d/%d/%d/%d", n, e, x, s)
	}
	var emptyOK int64
	if err := db.QueryRow("SELECT (command = '' AND log_path = '') FROM jobs WHERE job_id = 'job-null'").Scan(&emptyOK); err != nil {
		t.Fatalf("empty job: %v", err)
	}
	if emptyOK != 1 {
		t.Fatal("empty string columns not empty")
	}
	var uni string
	if err := db.QueryRow("SELECT command FROM jobs WHERE job_id = 'job-unicode-尾'").Scan(&uni); err != nil {
		t.Fatalf("unicode job: %v", err)
	}
	if uni != "echo 'héllo 世界' && sleep 1" {
		t.Fatalf("unicode command = %q", uni)
	}
	var pid, start int64
	if err := db.QueryRow("SELECT pid, session_start FROM sessions WHERE pid = 9007199254740993").Scan(&pid, &start); err != nil {
		t.Fatalf("64-bit session: %v", err)
	}
	if pid != 9007199254740993 || start != 9223372036854775000 {
		t.Fatalf("64-bit session = %d/%d", pid, start)
	}
}

func TestProcessFillRoundTripAndCrossReads(t *testing.T) {
	stGo := newState(t)
	stB := newState(t)
	runGoHelper(t, stGo, "go-fill-fixture")
	runBloodOK(t, stB, 60*time.Second, "fill-fixture")

	goDumpGo := runGoHelper(t, stGo, "go-dump")
	goDumpBlood := runGoHelper(t, stB, "go-dump")
	bloodDumpGo := runBloodOK(t, stGo, 60*time.Second, "dump")
	bloodDumpBlood := runBloodOK(t, stB, 60*time.Second, "dump")

	if normDumpDir(goDumpGo, stGo.data) != normDumpDir(goDumpBlood, stB.data) {
		t.Fatalf("writer parity dumps differ (even without timestamp masking)\n--- Go-created ---\n%s\n--- Blood-created ---\n%s", goDumpGo, goDumpBlood)
	}
	if normDumpDir(bloodDumpGo, stGo.data) != normDumpDir(goDumpGo, stGo.data) {
		t.Fatal("Blood read/dump of Go DB differs")
	}
	if normDumpDir(goDumpBlood, stB.data) != normDumpDir(bloodDumpBlood, stB.data) {
		t.Fatal("Go read/dump of Blood DB differs")
	}

	goSummaryGo := runGoHelper(t, stGo, "go-api-summary")
	goSummaryBlood := runGoHelper(t, stB, "go-api-summary")
	bloodSummaryGo := runBloodOK(t, stGo, 60*time.Second, "api-summary")
	bloodSummaryBlood := runBloodOK(t, stB, 60*time.Second, "api-summary")
	if goSummaryGo != goSummaryBlood {
		t.Fatalf("Go reference summary differs on Blood DB\n--- Go DB ---\n%s\n--- Blood DB ---\n%s", goSummaryGo, goSummaryBlood)
	}
	if bloodSummaryGo != goSummaryGo || bloodSummaryBlood != goSummaryGo {
		t.Fatalf("Blood api-summary differs from Go\n--- Go ---\n%s\n--- Blood(Go DB) ---\n%s\n--- Blood(Blood DB) ---\n%s", goSummaryGo, bloodSummaryGo, bloodSummaryBlood)
	}

	verifyEdgeRows(t, stGo.dbPath())
	verifyEdgeRows(t, stB.dbPath())
}

func createGateLegacyFixture(t *testing.T, st *testState) {
	t.Helper()
	for _, dir := range []string{
		filepath.Join(st.data, "sessions"),
		filepath.Join(st.data, "archives", "ab"),
		filepath.Join(st.claude, "cave-tools"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	db, err := sql.Open("sqlite", st.dbPath())
	if err != nil {
		t.Fatalf("open old db: %v", err)
	}
	if _, err := db.Exec("CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL); INSERT INTO meta (key, value) VALUES ('old_key', 'old_value')"); err != nil {
		t.Fatalf("create old db: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close old db: %v", err)
	}
	if err := os.WriteFile(filepath.Join(st.data, "lifetime.json"), []byte(lifetimeFixtureJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	sessions := map[string]string{
		"old1.json": `{"pid":321,"sessionStart":10,"updatedAt":20,"cache":{"hits":2,"misses":1,"total":3,"hitRate":0.6666666666666666,"filesTracked":1},"savings":{"totalCalls":3,"rawChars":300,"compressedChars":100,"compressionSavedChars":150,"dedupSavedChars":50,"savedChars":200,"estimatedTokensSaved":50,"byTool":{"cave__read":{"calls":3,"rawChars":300,"compressedChars":100,"savedChars":200}}},"rtk":{"rewrites":1,"alreadyWrapped":2,"passthrough":3},"budgets":{"cave__read":{"maxLines":100,"headLines":40,"tailLines":40,"maxChars":2000}},"bounces":{"totalBounces":2,"totalWastedChars":33,"byExtension":{".go":{"totalReads":2,"bounces":2,"wastedChars":33}}}}`,
		"old2.json": `{"pid":322,"updatedAt":30,"cache":{"hits":1},"savings":{"byTool":{"t":{"calls":1}}}}`,
	}
	for name, body := range sessions {
		if err := os.WriteFile(filepath.Join(st.data, "sessions", name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	registry := " /tmp/a.ts \n\n/tmp/uni-尾.ts\n"
	if err := os.WriteFile(filepath.Join(st.claude, "cave-tools", "read-registry.txt"), []byte(registry), 0o600); err != nil {
		t.Fatal(err)
	}
	meta := `{"id":"arch1","command":"seq 1 10","sizeChars":42,"createdAt":1700000009999}`
	if err := os.WriteFile(filepath.Join(st.data, "archives", "ab", "arch1.meta.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.data, "archives", "ab", "arch1.txt"), []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProcessLegacyMigrationParity(t *testing.T) {
	stGo := newState(t)
	stB := newState(t)
	createGateLegacyFixture(t, stGo)
	createGateLegacyFixture(t, stB)

	runGoHelper(t, stGo, "go-init")
	runBloodOK(t, stB, 30*time.Second, "init")

	goDump := runGoHelper(t, stGo, "go-dump")
	bloodDump := runBloodOK(t, stB, 30*time.Second, "dump")
	if normDumpRegTime(goDump, stGo.data) != normDumpRegTime(bloodDump, stB.data) {
		t.Fatalf("migration dumps differ\n--- Go ---\n%s\n--- Blood ---\n%s", goDump, bloodDump)
	}
	for _, path := range []string{stGo.dbPath(), stB.dbPath()} {
		db, err := sql.Open("sqlite", sqliteDSN(path))
		if err != nil {
			t.Fatal(err)
		}
		var banked, calls int64
		if err := db.QueryRow("SELECT banked_sessions, calls FROM lifetime_baseline WHERE id = 1").Scan(&banked, &calls); err != nil || banked != 2 || calls != 10 {
			db.Close()
			t.Fatalf("baseline: %d/%d err=%v", banked, calls, err)
		}
		var sessions int64
		if err := db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessions); err != nil || sessions != 2 {
			db.Close()
			t.Fatalf("sessions count = %d err=%v", sessions, err)
		}
		var readCount int64
		if err := db.QueryRow("SELECT COUNT(*) FROM read_registry").Scan(&readCount); err != nil || readCount != 2 {
			db.Close()
			t.Fatalf("read_registry count = %d err=%v", readCount, err)
		}
		var archiveID, contentPath string
		if err := db.QueryRow("SELECT id, content_path FROM archive_meta").Scan(&archiveID, &contentPath); err != nil || archiveID != "arch1" || !strings.HasSuffix(contentPath, filepath.Join("archives", "ab", "arch1.txt")) {
			db.Close()
			t.Fatalf("migrated archive = %q %q err=%v", archiveID, contentPath, err)
		}
		var marker, old string
		if err := db.QueryRow("SELECT value FROM meta WHERE key = 'legacy_migration_v1'").Scan(&marker); err != nil || marker != "done" {
			db.Close()
			t.Fatalf("marker = %q err=%v", marker, err)
		}
		if err := db.QueryRow("SELECT value FROM meta WHERE key = 'old_key'").Scan(&old); err != nil || old != "old_value" {
			db.Close()
			t.Fatalf("old meta = %q err=%v", old, err)
		}
		db.Close()
	}
	// Idempotent second open in fresh processes.
	runGoHelper(t, stGo, "go-init")
	runBloodOK(t, stB, 30*time.Second, "init")
	if normDumpRegTime(runGoHelper(t, stGo, "go-dump"), stGo.data) != normDumpRegTime(goDump, stGo.data) ||
		normDumpRegTime(runBloodOK(t, stB, 30*time.Second, "dump"), stB.data) != normDumpRegTime(bloodDump, stB.data) {
		t.Fatal("second migration open changed database")
	}
}

func TestWALInteropBothDirections(t *testing.T) {
	t.Run("GoHoldsWALBloodReads", func(t *testing.T) {
		st := newState(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		p := startReady(t, helperCommand(ctx, st, "go-wal-hold"))
		p.waitLine(t, "READY", 20*time.Second)
		info, err := os.Stat(filepath.Join(st.data, "cave-tools.db-wal"))
		if err != nil || info.Size() == 0 {
			t.Fatalf("Go WAL missing/empty: %v size=%v", err, info)
		}
		out := runBloodOK(t, st, 30*time.Second, "peek-jobs")
		got := linesOf(out)
		if !containsLine(got, "go-committed-1") || !containsLine(got, "go-committed-2") || containsLine(got, "go-uncommitted") {
			t.Fatalf("Blood WAL read wrong: %v", got)
		}
		_ = p.stdin.Close()
		if err := p.waitExit(t, 15*time.Second); err != nil {
			t.Fatalf("go-wal-hold exit: %v; stderr: %s", err, p.stderr.String())
		}
	})
	t.Run("BloodHoldsWALGoReads", func(t *testing.T) {
		st := newState(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		p := startReady(t, bloodCommand(t, ctx, st, "wal-hold"))
		p.waitLine(t, "READY", 20*time.Second)
		info, err := os.Stat(filepath.Join(st.data, "cave-tools.db-wal"))
		if err != nil || info.Size() == 0 {
			t.Fatalf("Blood WAL missing/empty: %v size=%v", err, info)
		}
		got := linesOf(runGoHelper(t, st, "go-read-jobs-ro"))
		if !containsLine(got, "blood-committed-1") || !containsLine(got, "blood-committed-2") || containsLine(got, "blood-uncommitted") {
			t.Fatalf("Go WAL read of Blood rows wrong: %v", got)
		}
		_ = p.stdin.Close()
		if err := p.waitExit(t, 15*time.Second); err != nil {
			t.Fatalf("blood wal-hold exit: %v; stderr: %s", err, p.stderr.String())
		}
		got2 := linesOf(runGoHelper(t, st, "go-read-jobs"))
		if !containsLine(got2, "blood-committed-1") || containsLine(got2, "blood-uncommitted") {
			t.Fatalf("post-close Go read wrong: %v", got2)
		}
	})
}

func TestConcurrentWritersBothDirections(t *testing.T) {
	st := newState(t)
	runGoHelper(t, st, "go-init")
	const count = 3000
	prefixes := []string{"g1", "g2", "b1", "b2"}
	type writer struct {
		name string
		p    *readyProc
	}
	var writers []writer
	for i, prefix := range prefixes {
		var cmd *exec.Cmd
		if i < 2 {
			cmd = helperCommand(context.Background(), st, "go-writer", "PARITY_PREFIX="+prefix, "PARITY_COUNT="+strconv.Itoa(count), "PARITY_SLEEP_US=150")
		} else {
			cmd = bloodCommand(t, context.Background(), st, "write-many", prefix, strconv.Itoa(count))
		}
		p := startReady(t, cmd)
		p.waitLine(t, "READY", 30*time.Second)
		writers = append(writers, writer{name: prefix, p: p})
	}
	for _, w := range writers {
		if _, err := io.WriteString(w.p.stdin, "GO\n"); err != nil {
			t.Fatalf("release writer %s: %v", w.name, err)
		}
		_ = w.p.stdin.Close()
	}
	for _, w := range writers {
		if err := w.p.waitExit(t, 2*time.Minute); err != nil {
			t.Fatalf("writer %s failed: %v\nstderr: %s", w.name, err, w.p.stderr.String())
		}
		if strings.Contains(w.p.stderr.String(), "Busy") || strings.Contains(w.p.stderr.String(), "database is locked") {
			t.Fatalf("writer %s reported busy: %s", w.name, w.p.stderr.String())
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
	const wantTotal = 4 * count
	var total, distinct int64
	if err := db.QueryRow("SELECT COUNT(*), COUNT(DISTINCT job_id) FROM jobs WHERE session_id = 'parity'").Scan(&total, &distinct); err != nil {
		t.Fatal(err)
	}
	if total != wantTotal || distinct != wantTotal {
		t.Fatalf("rows total=%d distinct=%d want %d", total, distinct, wantTotal)
	}
	rows, err := db.Query("SELECT job_id FROM jobs WHERE session_id = 'parity' ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var last byte
	transitions := 0
	var goRows, bloodRows int64
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		class := id[0]
		if class == 'g' {
			goRows++
		} else if class == 'b' {
			bloodRows++
		} else {
			t.Fatalf("unexpected writer id %q", id)
		}
		if last != 0 && class != last {
			transitions++
		}
		last = class
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if goRows != 2*count || bloodRows != 2*count || transitions < 20 {
		t.Fatalf("interleave bad: go=%d blood=%d transitions=%d", goRows, bloodRows, transitions)
	}
	t.Logf("concurrent writers on one DB file: rows=%d transitions=%d go=%d blood=%d", total, transitions, goRows, bloodRows)
}

func TestCrashSafetyDeterministic(t *testing.T) {
	for i := 0; i < 20; i++ {
		tag := fmt.Sprintf("r%02d", i)
		st := newState(t)
		ctx, cancel := context.WithCancel(context.Background())
		p := startReady(t, bloodCommand(t, ctx, st, "crash-writer", tag))
		p.waitLine(t, "TX "+tag, 20*time.Second)
		if err := p.cmd.Process.Kill(); err != nil {
			cancel()
			t.Fatalf("kill -9 round %d: %v", i, err)
		}
		err := p.waitExit(t, 10*time.Second)
		cancel()
		if err == nil {
			t.Fatalf("round %d: crash writer exited normally", i)
		}
		_ = p.stdin.Close()
		out := strings.TrimSpace(runGoHelper(t, st, "go-verify-crash", "PARITY_TAG="+tag))
		if out != "integrity=ok committed=1 uncommitted=0" {
			t.Fatalf("round %d: verify = %q", i, out)
		}
	}
	t.Log("deterministic mid-transaction kill -9 rounds passed: 20/20")
}

func waitStatusOf(err error) (syscall.WaitStatus, bool) {
	ee, ok := err.(*exec.ExitError)
	if !ok {
		return 0, false
	}
	ws, ok := ee.Sys().(syscall.WaitStatus)
	return ws, ok
}

func TestCrashSafetyRandomSoak(t *testing.T) {
	seed := time.Now().UnixNano()
	if env := os.Getenv("PARITY_SEED"); env != "" {
		parsed, err := strconv.ParseInt(env, 10, 64)
		if err != nil {
			t.Fatalf("PARITY_SEED: %v", err)
		}
		seed = parsed
	}
	rng := rand.New(rand.NewSource(seed))
	t.Logf("random seed=%d", seed)
	const rounds = 6
	const goCount = 12000
	st := newState(t)
	runGoHelper(t, st, "go-init")
	for round := 0; round < rounds; round++ {
		tag := fmt.Sprintf("soak-r%02d", round)
		goPrefix := fmt.Sprintf("go-r%02d", round)
		bloodCtx, bloodCancel := context.WithCancel(context.Background())
		bloodP := startReady(t, bloodCommand(t, bloodCtx, st, "commit-loop", tag))
		bloodP.waitLine(t, "READY", 20*time.Second)
		goP := startReady(t, helperCommand(context.Background(), st, "go-writer", "PARITY_PREFIX="+goPrefix, "PARITY_COUNT="+strconv.Itoa(goCount)))
		goP.waitLine(t, "READY", 20*time.Second)
		if _, err := io.WriteString(goP.stdin, "GO\n"); err != nil {
			bloodCancel()
			t.Fatalf("round %d: release Go writer: %v", round, err)
		}
		_ = goP.stdin.Close()
		delayMs := 5 + rng.Intn(45)
		t.Logf("round=%d tag=%s kill_delay_ms=%d", round, tag, delayMs)
		time.Sleep(time.Duration(delayMs) * time.Millisecond)
		if runtime.GOOS == "linux" {
			if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", goP.cmd.Process.Pid)); err == nil {
				if i := bytes.LastIndexByte(data, ')'); i >= 0 && i+2 < len(data) {
					state := data[i+2]
					if state == 'Z' || state == 'X' {
						bloodCancel()
						_ = bloodP.cmd.Process.Kill()
						_ = bloodP.cmd.Wait()
						t.Fatalf("round %d: Go writer already exited (state %c) before Blood kill", round, state)
					}
				}
			}
		}
		if err := bloodP.cmd.Process.Kill(); err != nil {
			bloodCancel()
			t.Fatalf("round %d: kill Blood writer: %v", round, err)
		}
		errKill := bloodP.waitExit(t, 10*time.Second)
		ws, ok := waitStatusOf(errKill)
		if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
			bloodCancel()
			t.Fatalf("round %d: Blood writer was not killed by SIGKILL (exited early?): err=%v stderr=%s", round, errKill, bloodP.stderr.String())
		}
		if strings.Contains(bloodP.stderr.String(), "Busy") || strings.Contains(bloodP.stderr.String(), "database is locked") {
			bloodCancel()
			t.Fatalf("round %d: Blood writer hit unretried Busy: %s", round, bloodP.stderr.String())
		}
		bloodCancel()
		_ = bloodP.stdin.Close()
		if err := goP.waitExit(t, 2*time.Minute); err != nil {
			t.Fatalf("round %d: Go writer failed: %v\nstderr: %s", round, err, goP.stderr.String())
		}
		if strings.Contains(goP.stderr.String(), "Busy") || strings.Contains(goP.stderr.String(), "database is locked") {
			t.Fatalf("round %d: Go writer reported busy: %s", round, goP.stderr.String())
		}

		db, err := sql.Open("sqlite", sqliteDSN(st.dbPath()))
		if err != nil {
			t.Fatal(err)
		}
		var integrity string
		if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
			db.Close()
			t.Fatalf("round %d: integrity_check = %q err=%v", round, integrity, err)
		}
		var goRows, goDistinct int64
		if err := db.QueryRow("SELECT COUNT(*), COUNT(DISTINCT job_id) FROM jobs WHERE session_id = 'parity' AND job_id LIKE ?", goPrefix+"-%").Scan(&goRows, &goDistinct); err != nil || goRows != goCount || goDistinct != goCount {
			db.Close()
			t.Fatalf("round %d: Go rows=%d distinct=%d err=%v", round, goRows, goDistinct, err)
		}
		rows, err := db.Query("SELECT job_id FROM jobs WHERE session_id = 'crashloop' AND job_id LIKE ?", tag+"-%")
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
		seq := make([]int, 0)
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				db.Close()
				t.Fatal(err)
			}
			idx := strings.LastIndexByte(id, '-')
			n, err := strconv.Atoi(id[idx+1:])
			if err != nil {
				rows.Close()
				db.Close()
				t.Fatal(err)
			}
			seq = append(seq, n)
		}
		rows.Close()
		db.Close()
		if len(seq) == 0 {
			t.Fatalf("round %d: killed Blood writer committed no rows", round)
		}
		sort.Ints(seq)
		for i, v := range seq {
			if v != i {
				t.Fatalf("round %d: Blood committed row gap/duplicate at %d: got %d", round, i, v)
			}
		}
		t.Logf("round=%d blood_committed=%d integrity=%s go_rows=%d", round, len(seq), integrity, goRows)
	}
}

func treeModes(root string) (map[string]string, error) {
	out := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			rel = ""
		}
		kind := "f"
		if info.IsDir() {
			kind = "d"
		}
		out[rel] = fmt.Sprintf("%s:%04o", kind, info.Mode().Perm())
		return nil
	})
	return out, err
}

func TestFileModesParity(t *testing.T) {
	for _, mask := range []int{0o002, 0o022} {
		t.Run(fmt.Sprintf("new_clean_umask_%04o", mask), func(t *testing.T) {
			old := syscall.Umask(mask)
			defer syscall.Umask(old)
			stGo, stB := newState(t), newState(t)
			runGoHelper(t, stGo, "go-init")
			runBloodOK(t, stB, 30*time.Second, "init")
			wantNew := map[string]string{
				"":                  "d:0700",
				"cave-tools.db":     "f:0600",
				"cave-tools.db-wal": "f:0600",
				"cave-tools.db-shm": "f:0600",
			}
			gTree, err := treeModes(stGo.data)
			if err != nil {
				t.Fatal(err)
			}
			bTree, err := treeModes(stB.data)
			if err != nil {
				t.Fatal(err)
			}
			for k, want := range wantNew {
				if gTree[k] != want {
					t.Fatalf("new umask %04o Go path %q mode=%q want=%q (gTree=%v)", mask, k, gTree[k], want, gTree)
				}
			}
			if len(gTree) != len(wantNew) {
				t.Fatalf("new umask %04o Go tree size=%d want=%d (gTree=%v)", mask, len(gTree), len(wantNew), gTree)
			}
			// Blood's last close checkpoints and removes -wal/-shm; Go keeps them.
			assertExitedBloodModes(t, bTree)
		})
		t.Run(fmt.Sprintf("live_wal_umask_%04o", mask), func(t *testing.T) {
			old := syscall.Umask(mask)
			defer syscall.Umask(old)
			stGo, stB := newState(t), newState(t)
			ctxG, cancelG := context.WithCancel(context.Background())
			defer cancelG()
			pG := startReady(t, helperCommand(ctxG, stGo, "go-wal-hold"))
			pG.waitLine(t, "READY", 20*time.Second)
			ctxB, cancelB := context.WithCancel(context.Background())
			defer cancelB()
			pB := startReady(t, bloodCommand(t, ctxB, stB, "wal-hold"))
			pB.waitLine(t, "READY", 20*time.Second)

			wantLive := map[string]string{
				"":                  "d:0700",
				"cave-tools.db":     "f:0600",
				"cave-tools.db-wal": "f:0600",
				"cave-tools.db-shm": "f:0600",
			}
			gTree, err := treeModes(stGo.data)
			if err != nil {
				t.Fatal(err)
			}
			bTree, err := treeModes(stB.data)
			if err != nil {
				t.Fatal(err)
			}
			for k, want := range wantLive {
				if gTree[k] != want || bTree[k] != want {
					t.Fatalf("live umask %04o path %q Go=%q Blood=%q want=%q (gTree=%v bTree=%v)", mask, k, gTree[k], bTree[k], want, gTree, bTree)
				}
			}
			_ = pG.stdin.Close()
			_ = pB.stdin.Close()
			_ = pG.waitExit(t, 15*time.Second)
			_ = pB.waitExit(t, 15*time.Second)
		})

		t.Run(fmt.Sprintf("new_and_existing_umask_%04o", mask), func(t *testing.T) {
			old := syscall.Umask(mask)
			defer syscall.Umask(old)
			stGo, stB := newState(t), newState(t)
			runGoHelper(t, stGo, "go-init")
			runBloodOK(t, stB, 30*time.Second, "init")

			wantDirs := map[string]string{"": "d:0700", "jobs": "d:0700", "archives": "d:0700"}
			// Loosen data/jobs/archives (create jobs/archives explicitly like Go test) and db/wal files.
			for _, st := range []*testState{stGo, stB} {
				for _, dir := range []string{st.data, filepath.Join(st.data, "jobs"), filepath.Join(st.data, "archives")} {
					if err := os.MkdirAll(dir, 0o777); err != nil {
						t.Fatal(err)
					}
					if err := os.Chmod(dir, 0o777); err != nil {
						t.Fatal(err)
					}
				}
				for _, name := range []string{"cave-tools.db", "cave-tools.db-wal", "cave-tools.db-shm"} {
					p := filepath.Join(st.data, name)
					if _, err := os.Stat(p); err == nil {
						if err := os.Chmod(p, 0o666); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			runGoHelper(t, stGo, "go-init")
			runBloodOK(t, stB, 30*time.Second, "init")
			gTree, err := treeModes(stGo.data)
			if err != nil {
				t.Fatal(err)
			}
			bTree, err := treeModes(stB.data)
			if err != nil {
				t.Fatal(err)
			}
			for rel, want := range wantDirs {
				if gTree[rel] != want || bTree[rel] != want {
					t.Fatalf("existing umask %04o dir %q Go=%q Blood=%q want=%q", mask, rel, gTree[rel], bTree[rel], want)
				}
			}
			for _, common := range []string{"cave-tools.db", "cave-tools.db-wal"} {
				if gTree[common] != "f:0600" {
					t.Fatalf("existing umask %04o Go file %q mode=%q want f:0600 (gTree=%v)", mask, common, gTree[common], gTree)
				}
			}
			assertExitedBloodModes(t, bTree)
			for k, gm := range gTree {
				if bm, ok := bTree[k]; ok && bm != gm {
					t.Fatalf("common path %q mode mismatch Go=%q Blood=%q", k, gm, bm)
				}
			}
		})
	}
	t.Log("file modes parity passed under umask 0002 and 0022 (live WAL/SHM 0600, dirs 0700, loosened paths re-tightened)")
}

func assertExitedBloodModes(t *testing.T, tree map[string]string) {
	t.Helper()
	if tree["cave-tools.db"] != "f:0600" {
		t.Fatalf("Blood after exit: cave-tools.db missing or wrong mode (tree=%v)", tree)
	}
	for rel, mode := range tree {
		if mode != "f:0600" && mode != "d:0700" {
			t.Fatalf("Blood after exit: path %q mode=%q want f:0600 or d:0700 (tree=%v)", rel, mode, tree)
		}
	}
}

func TestJobUpdateDeleteParity(t *testing.T) {
	stGo := newState(t)
	stB := newState(t)
	goOut := runGoHelper(t, stGo, "go-job-ops")
	bloodOut := runBloodOK(t, stB, 30*time.Second, "job-ops")
	if goOut != bloodOut {
		t.Fatalf("job update/delete summary differs\n--- Go ---\n%s\n--- Blood ---\n%s", goOut, bloodOut)
	}
	if !strings.Contains(bloodOut, "step\tafter_delete\tmissing\n") || !strings.Contains(bloodOut, "deleted_again\tok\n") {
		t.Fatalf("job-ops output missing expected lines:\n%s", bloodOut)
	}
}

func medianInt64(vals []int64) int64 {
	sorted := append([]int64(nil), vals...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}

func parseMedianNs(out string) (int64, error) {
	re := regexp.MustCompile(`median_ns=(\d+)`)
	m := re.FindStringSubmatch(out)
	if m == nil {
		return 0, fmt.Errorf("no median_ns in %q", out)
	}
	return strconv.ParseInt(m[1], 10, 64)
}

func TestTimings(t *testing.T) {
	st := newState(t)
	runGoHelper(t, st, "go-fill-fixture")
	_ = runGoHelper(t, st, "go-dump")

	bloodOpenNs, err := parseMedianNs(runBloodOK(t, st, 60*time.Second, "bench-open-read", "31"))
	if err != nil {
		t.Fatal(err)
	}
	bloodWriteNs, err := parseMedianNs(runBloodOK(t, st, 60*time.Second, "bench-write-tx", "31"))
	if err != nil {
		t.Fatal(err)
	}

	dsn := sqliteDSN(st.dbPath())
	var openSamples []int64
	for i := 0; i < 31; i++ {
		start := time.Now()
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		if err := db.Ping(); err != nil {
			db.Close()
			t.Fatal(err)
		}
		var pid int64
		if err := db.QueryRow("SELECT pid FROM sessions ORDER BY pid LIMIT 1").Scan(&pid); err != nil {
			db.Close()
			t.Fatal(err)
		}
		db.Close()
		openSamples = append(openSamples, time.Since(start).Nanoseconds())
	}
	goOpenNs := medianInt64(openSamples)

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	var writeSamples []int64
	for i := 0; i < 31; i++ {
		start := time.Now()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO jobs (job_id, pid, session_id, command, workdir, started_at, ended_at, exit_code, signal, state, log_path) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			fmt.Sprintf("bench-go-%d", i), 31, "bench", "bench", nil, i, nil, nil, nil, "running", ""); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		writeSamples = append(writeSamples, time.Since(start).Nanoseconds())
	}
	db.Close()
	goWriteNs := medianInt64(writeSamples)
	if bloodOpenNs <= 0 || bloodWriteNs <= 0 || goOpenNs <= 0 || goWriteNs <= 0 {
		t.Fatalf("invalid timings: %d %d %d %d", bloodOpenNs, bloodWriteNs, goOpenNs, goWriteNs)
	}
	t.Logf("timings samples=31 blood_open_read_median_ns=%d go_open_read_median_ns=%d blood_write_tx_median_ns=%d go_write_tx_median_ns=%d",
		bloodOpenNs, goOpenNs, bloodWriteNs, goWriteNs)
}
