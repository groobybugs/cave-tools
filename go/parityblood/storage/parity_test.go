//go:build parityblood

package parity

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
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/storage"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("PARITY_HELPER"); mode != "" {
		if err := runHelper(mode); err != nil {
			fmt.Fprintln(os.Stderr, "helper error:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "blood-storage-bin-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdtemp:", err)
		os.Exit(1)
	}
	defer os.RemoveAll(dir)
	bin := filepath.Join(dir, "blood-storage")
	if err := buildBlood(bin); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bloodBin = bin
	os.Exit(m.Run())
}

type testState struct {
	root   string
	home   string
	data   string
	claude string
}

func newState(t *testing.T) *testState {
	t.Helper()
	root, err := os.MkdirTemp("", "blood-parity-state-*")
	if err != nil {
		t.Fatalf("mkdtemp: %v", err)
	}
	st := &testState{
		root:   root,
		home:   filepath.Join(root, "home"),
		data:   filepath.Join(root, "data"),
		claude: filepath.Join(root, "claude"),
	}
	for _, dir := range []string{st.home, st.claude} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			os.RemoveAll(root)
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	return st
}

func (s *testState) dbPath() string { return filepath.Join(s.data, "cave-tools.db") }

func (s *testState) env() []string {
	var env []string
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		switch key {
		case "HOME", "CAVE_TOOLS_DATA_DIR", "CLAUDE_CONFIG_DIR", "CAVE_TOOLS_DAEMON", "PARITY_HELPER", "PARITY_PREFIX", "PARITY_COUNT", "PARITY_TAG":
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"HOME="+s.home,
		"CAVE_TOOLS_DATA_DIR="+s.data,
		"CLAUDE_CONFIG_DIR="+s.claude,
		"CAVE_TOOLS_DAEMON=0",
	)
}

func goHelperCmd(st *testState, mode string, extraEnv ...string) *exec.Cmd {
	return helperCommand(context.Background(), st, mode, extraEnv...)
}

func helperCommand(ctx context.Context, st *testState, mode string, extraEnv ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Env = append(st.env(), "PARITY_HELPER="+mode)
	cmd.Env = append(cmd.Env, extraEnv...)
	return cmd
}

func bloodCommand(ctx context.Context, st *testState, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bloodBin, args...)
	cmd.Env = st.env()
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

func runBlood(t *testing.T, st *testState, timeout time.Duration, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := bloodCommand(ctx, st, args...)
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

func normalizeHexPath(field, dataDir string) string {
	if !strings.HasPrefix(field, "T") || dataDir == "" {
		return field
	}
	raw, err := hex.DecodeString(field[1:])
	if err != nil {
		return field
	}
	fixed := strings.ReplaceAll(string(raw), dataDir, "<DATA>")
	return "T" + hexStr(fixed)
}

func normalizeDump(text, dataDir string) string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "read_registry\t") {
			parts := strings.Split(line, "\t")
			if len(parts) == 4 {
				parts[3] = "TS"
				parts[1] = normalizeHexPath(parts[1], dataDir)
				lines[i] = strings.Join(parts, "\t")
			}
		} else if strings.HasPrefix(line, "archive_meta\t") {
			parts := strings.Split(line, "\t")
			if len(parts) == 6 {
				parts[5] = normalizeHexPath(parts[5], dataDir)
				lines[i] = strings.Join(parts, "\t")
			}
		}
		if dataDir != "" {
			lines[i] = strings.ReplaceAll(lines[i], dataDir, "<DATA>")
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func TestSchemaAndPragmas(t *testing.T) {
	stGo := newState(t)
	stBlood := newState(t)
	runGoHelper(t, stGo, "go-init")
	runBlood(t, stBlood, 30*time.Second, "init")

	goDump := runGoHelper(t, stGo, "go-dump")
	bloodDump := runBlood(t, stBlood, 30*time.Second, "dump")
	for _, want := range []string{
		"pragma\tjournal_mode\twal\n",
		"pragma\tsynchronous\t1\n",
		"pragma\tbusy_timeout\t5000\n",
		"pragma\tuser_version\t0\n",
	} {
		if !strings.Contains(goDump, want) {
			t.Fatalf("Go dump missing %q", want)
		}
		if !strings.Contains(bloodDump, want) {
			t.Fatalf("Blood dump missing %q", want)
		}
	}
	if !strings.Contains(bloodDump, hex.EncodeToString([]byte("sessions"))) {
		t.Fatalf("Blood schema dump missing sessions table")
	}
	normGo := normalizeDump(goDump, stGo.data)
	normBlood := normalizeDump(bloodDump, stBlood.data)
	if normGo != normBlood {
		t.Fatalf("schema/pragmas differ\n--- Go ---\n%s\n--- Blood ---\n%s", normGo, normBlood)
	}
}

func TestFillRoundTripAndCrossReads(t *testing.T) {
	stGo := newState(t)
	stBlood := newState(t)
	runGoHelper(t, stGo, "go-fill-fixture")
	runBlood(t, stBlood, 60*time.Second, "fill-fixture")

	goDumpGo := runGoHelper(t, stGo, "go-dump")
	goDumpBlood := runGoHelper(t, stBlood, "go-dump")
	bloodDumpGo := runBlood(t, stGo, 60*time.Second, "dump")
	bloodDumpBlood := runBlood(t, stBlood, 60*time.Second, "dump")

	normGoDB := normalizeDump(goDumpGo, stGo.data)
	normBloodDB := normalizeDump(goDumpBlood, stBlood.data)
	if normGoDB != normBloodDB {
		t.Fatalf("writer parity dumps differ\n--- Go-created ---\n%s\n--- Blood-created ---\n%s", normGoDB, normBloodDB)
	}
	if normalizeDump(bloodDumpGo, stGo.data) != normGoDB {
		t.Fatalf("Blood read of Go DB differs\n--- Go dump ---\n%s\n--- Blood dump ---\n%s", normGoDB, normalizeDump(bloodDumpGo, stGo.data))
	}
	if normalizeDump(goDumpBlood, stBlood.data) != normalizeDump(bloodDumpBlood, stBlood.data) {
		t.Fatalf("Go read of Blood DB differs\n--- Blood dump ---\n%s\n--- Go dump ---\n%s",
			normalizeDump(bloodDumpBlood, stBlood.data), normalizeDump(goDumpBlood, stBlood.data))
	}

	goSummaryGo := runGoHelper(t, stGo, "go-api-summary")
	goSummaryBlood := runGoHelper(t, stBlood, "go-api-summary")
	bloodSummaryGo := runBlood(t, stGo, 60*time.Second, "api-summary")
	bloodSummaryBlood := runBlood(t, stBlood, 60*time.Second, "api-summary")
	if goSummaryGo != goSummaryBlood {
		t.Fatalf("Go reference summary differs on Blood DB\n--- Go DB summary ---\n%s\n--- Blood DB Go summary ---\n%s", goSummaryGo, goSummaryBlood)
	}
	if bloodSummaryGo != goSummaryGo {
		t.Fatalf("Blood summary of Go DB differs from Go reference\n--- Go ---\n%s\n--- Blood ---\n%s", goSummaryGo, bloodSummaryGo)
	}
	if bloodSummaryBlood != goSummaryGo {
		t.Fatalf("Blood summary of Blood DB differs from Go reference\n--- Go ---\n%s\n--- Blood ---\n%s", goSummaryGo, bloodSummaryBlood)
	}

	verifyEdgeRows(t, stGo.dbPath())
	verifyEdgeRows(t, stBlood.dbPath())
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
		t.Fatalf("empty string columns not empty")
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

func createLegacyFixture(t *testing.T, st *testState) {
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
	// An older-schema database with only meta, missing every newer table.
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

func TestLegacyMigrationParity(t *testing.T) {
	stGo := newState(t)
	stBlood := newState(t)
	createLegacyFixture(t, stGo)
	createLegacyFixture(t, stBlood)

	runGoHelper(t, stGo, "go-init")
	runBlood(t, stBlood, 30*time.Second, "init")

	goDump := runGoHelper(t, stGo, "go-dump")
	bloodDump := runBlood(t, stBlood, 30*time.Second, "dump")
	normGo := normalizeDump(goDump, stGo.data)
	normBlood := normalizeDump(bloodDump, stBlood.data)
	if normGo != normBlood {
		t.Fatalf("migration dumps differ\n--- Go ---\n%s\n--- Blood ---\n%s", normGo, normBlood)
	}
	for _, path := range []string{stGo.dbPath(), stBlood.dbPath()} {
		db, err := sql.Open("sqlite", sqliteDSN(path))
		if err != nil {
			t.Fatal(err)
		}
		var banked, calls int64
		if err := db.QueryRow("SELECT banked_sessions, calls FROM lifetime_baseline WHERE id = 1").Scan(&banked, &calls); err != nil {
			db.Close()
			t.Fatalf("baseline: %v", err)
		}
		if banked != 2 || calls != 10 {
			db.Close()
			t.Fatalf("baseline = %d/%d, want 2/10", banked, calls)
		}
		var sessions int64
		if err := db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessions); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if sessions != 2 {
			db.Close()
			t.Fatalf("migrated sessions = %d, want 2", sessions)
		}
		var readCount int64
		if err := db.QueryRow("SELECT COUNT(*) FROM read_registry").Scan(&readCount); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if readCount != 2 {
			db.Close()
			t.Fatalf("migrated read_registry = %d, want 2", readCount)
		}
		var archiveID, contentPath string
		if err := db.QueryRow("SELECT id, content_path FROM archive_meta").Scan(&archiveID, &contentPath); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if archiveID != "arch1" || !strings.HasSuffix(contentPath, filepath.Join("archives", "ab", "arch1.txt")) {
			db.Close()
			t.Fatalf("migrated archive = %q %q", archiveID, contentPath)
		}
		var marker string
		if err := db.QueryRow("SELECT value FROM meta WHERE key = 'legacy_migration_v1'").Scan(&marker); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if marker != "done" {
			db.Close()
			t.Fatalf("legacy marker = %q", marker)
		}
		var old string
		if err := db.QueryRow("SELECT value FROM meta WHERE key = 'old_key'").Scan(&old); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if old != "old_value" {
			db.Close()
			t.Fatalf("old meta value = %q", old)
		}
		db.Close()
	}
	// Idempotent second open.
	runGoHelper(t, stGo, "go-init")
	runBlood(t, stBlood, 30*time.Second, "init")
	goDump2 := runGoHelper(t, stGo, "go-dump")
	bloodDump2 := runBlood(t, stBlood, 30*time.Second, "dump")
	if normalizeDump(goDump2, stGo.data) != normGo || normalizeDump(bloodDump2, stBlood.data) != normBlood {
		t.Fatalf("second migration open changed the database")
	}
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
	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		line, err := p.reader.ReadString('\n')
		if err != nil {
			errCh <- err
			return
		}
		lineCh <- strings.TrimRight(line, "\r\n")
	}()
	select {
	case got := <-lineCh:
		if got != want {
			t.Fatalf("line = %q, want %q; stderr: %s", got, want, p.stderr.String())
		}
	case err := <-errCh:
		t.Fatalf("read line failed: %v; stderr: %s", err, p.stderr.String())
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

func TestWALInterop(t *testing.T) {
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
		out := runBlood(t, st, 30*time.Second, "peek-jobs")
		got := linesOf(out)
		if !containsLine(got, "go-committed-1") || !containsLine(got, "go-committed-2") {
			t.Fatalf("Blood missed committed rows: %v", got)
		}
		if containsLine(got, "go-uncommitted") {
			t.Fatalf("Blood saw uncommitted row: %v", got)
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
		p := startReady(t, bloodCommand(ctx, st, "wal-hold"))
		p.waitLine(t, "READY", 20*time.Second)
		info, err := os.Stat(filepath.Join(st.data, "cave-tools.db-wal"))
		if err != nil || info.Size() == 0 {
			t.Fatalf("Blood WAL missing/empty: %v size=%v", err, info)
		}
		out := runGoHelper(t, st, "go-read-jobs-ro")
		got := linesOf(out)
		if !containsLine(got, "blood-committed-1") || !containsLine(got, "blood-committed-2") {
			t.Fatalf("Go missed committed rows: %v", got)
		}
		if containsLine(got, "blood-uncommitted") {
			t.Fatalf("Go saw uncommitted row: %v", got)
		}
		_ = p.stdin.Close()
		if err := p.waitExit(t, 15*time.Second); err != nil {
			t.Fatalf("blood wal-hold exit: %v; stderr: %s", err, p.stderr.String())
		}
		out2 := runGoHelper(t, st, "go-read-jobs")
		got2 := linesOf(out2)
		if !containsLine(got2, "blood-committed-1") || containsLine(got2, "blood-uncommitted") {
			t.Fatalf("post-close Go read wrong: %v", got2)
		}
	})
}

func TestConcurrentWriters(t *testing.T) {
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
			cmd = bloodCommand(context.Background(), st, "write-many", prefix, strconv.Itoa(count))
		}
		p := startReady(t, cmd)
		p.waitLine(t, "READY", 30*time.Second)
		writers = append(writers, writer{name: prefix, p: p})
	}
	// All four processes have opened the DB and are blocked at the barrier.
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
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		t.Fatal(err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity_check = %q", integrity)
	}
	const wantTotal = 4 * count
	var total, distinct int64
	if err := db.QueryRow("SELECT COUNT(*), COUNT(DISTINCT job_id) FROM jobs WHERE session_id = 'parity'").Scan(&total, &distinct); err != nil {
		t.Fatal(err)
	}
	if total != wantTotal || distinct != wantTotal {
		t.Fatalf("rows total=%d distinct=%d, want %d/%d", total, distinct, wantTotal, wantTotal)
	}
	for _, prefix := range prefixes {
		var n, nd int64
		if err := db.QueryRow("SELECT COUNT(*), COUNT(DISTINCT job_id) FROM jobs WHERE session_id = 'parity' AND job_id LIKE ?", prefix+"-%").Scan(&n, &nd); err != nil {
			t.Fatal(err)
		}
		if n != count || nd != count {
			t.Fatalf("prefix %s rows=%d distinct=%d, want %d/%d", prefix, n, nd, count, count)
		}
	}
	rows, err := db.Query("SELECT job_id FROM jobs WHERE session_id = 'parity' ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	var last byte
	transitions := 0
	var goRows, bloodRows int64
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		class := id[0]
		switch class {
		case 'g':
			goRows++
		case 'b':
			bloodRows++
		default:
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
	if goRows != 2*count || bloodRows != 2*count {
		t.Fatalf("commit order counts go=%d blood=%d", goRows, bloodRows)
	}
	if transitions < 20 {
		t.Fatalf("writers did not interleave: only %d Go/Blood commit-order transitions in %d rows", transitions, total)
	}
	t.Logf("concurrent writers rows=%d transitions=%d go=%d blood=%d", total, transitions, goRows, bloodRows)
}

func TestCrashSafety(t *testing.T) {
	for i := 0; i < 20; i++ {
		tag := fmt.Sprintf("r%02d", i)
		st := newState(t)
		ctx, cancel := context.WithCancel(context.Background())
		p := startReady(t, bloodCommand(ctx, st, "crash-writer", tag))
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
		want := "integrity=ok committed=1 uncommitted=0"
		if out != want {
			t.Fatalf("round %d: verify = %q, want %q", i, out, want)
		}
	}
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
		bloodP := startReady(t, bloodCommand(bloodCtx, st, "commit-loop", tag))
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
		// Confirm the Go writer is still running when Blood is killed.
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
		if err := bloodP.cmd.Process.Kill(); err != nil {
			bloodCancel()
			t.Fatalf("round %d: kill Blood writer: %v", round, err)
		}
		if err := bloodP.waitExit(t, 10*time.Second); err == nil {
			bloodCancel()
			t.Fatalf("round %d: killed Blood writer exited normally", round)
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
		if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if integrity != "ok" {
			db.Close()
			t.Fatalf("round %d: integrity_check = %q", round, integrity)
		}
		var goRows, goDistinct int64
		if err := db.QueryRow("SELECT COUNT(*), COUNT(DISTINCT job_id) FROM jobs WHERE session_id = 'parity' AND job_id LIKE ?", goPrefix+"-%").Scan(&goRows, &goDistinct); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if goRows != goCount || goDistinct != goCount {
			db.Close()
			t.Fatalf("round %d: Go rows=%d distinct=%d, want %d/%d", round, goRows, goDistinct, goCount, goCount)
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
			if idx < 0 {
				rows.Close()
				db.Close()
				t.Fatalf("round %d: bad Blood writer job id %q", round, id)
			}
			n, err := strconv.Atoi(id[idx+1:])
			if err != nil {
				rows.Close()
				db.Close()
				t.Fatalf("round %d: parse Blood writer job id %q: %v", round, id, err)
			}
			seq = append(seq, n)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			db.Close()
			t.Fatal(err)
		}
		rows.Close()
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if len(seq) == 0 {
			t.Fatalf("round %d: killed Blood writer committed no rows", round)
		}
		sort.Ints(seq)
		for i, v := range seq {
			if v != i {
				t.Fatalf("round %d: Blood committed row gap/duplicate at index %d: got %d", round, i, v)
			}
		}
		dbInfo, _ := os.Stat(st.dbPath())
		walInfo, _ := os.Stat(st.dbPath() + "-wal")
		var dbBytes, walBytes int64
		if dbInfo != nil {
			dbBytes = dbInfo.Size()
		}
		if walInfo != nil {
			walBytes = walInfo.Size()
		}
		t.Logf("round=%d blood_committed=%d integrity=%s go_rows=%d db_bytes=%d wal_bytes=%d", round, len(seq), integrity, goRows, dbBytes, walBytes)
	}
}

func treeModes(root string) (map[string]string, error) {
	out := make(map[string]string)
	var walk func(rel string) error
	walk = func(rel string) error {
		full := root
		if rel != "" {
			full = filepath.Join(root, rel)
		}
		info, err := os.Stat(full)
		if err != nil {
			return err
		}
		kind := "f"
		if info.IsDir() {
			kind = "d"
		}
		out[rel] = fmt.Sprintf("%s:%04o", kind, info.Mode().Perm())
		if info.IsDir() {
			entries, err := os.ReadDir(full)
			if err != nil {
				return err
			}
			for _, e := range entries {
				child := e.Name()
				if rel != "" {
					child = rel + "/" + child
				}
				if err := walk(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if _, err := os.Stat(root); err != nil {
		return nil, err
	}
	if err := walk(""); err != nil {
		return nil, err
	}
	return out, nil
}

func compareModeTrees(t *testing.T, label string, want, goTree, bloodTree map[string]string) {
	t.Helper()
	if len(goTree) != len(bloodTree) {
		t.Fatalf("%s: tree sizes differ go=%v blood=%v", label, goTree, bloodTree)
	}
	keys := make([]string, 0, len(want))
	for _, m := range []map[string]string{want, goTree, bloodTree} {
		for k := range m {
			found := false
			for _, prev := range keys {
				if prev == k {
					found = true
					break
				}
			}
			if !found {
				keys = append(keys, k)
			}
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if goTree[k] != bloodTree[k] {
			t.Fatalf("%s: path %q mode Go=%q Blood=%q", label, k, goTree[k], bloodTree[k])
		}
		if want != nil && goTree[k] != want[k] {
			t.Fatalf("%s: path %q mode=%q want=%q (goTree=%v bloodTree=%v)", label, k, goTree[k], want[k], goTree, bloodTree)
		}
	}
}

func loosenModes(t *testing.T, st *testState) {
	t.Helper()
	for _, dir := range []string{st.data, filepath.Join(st.data, "jobs"), filepath.Join(st.data, "archives")} {
		if dir != st.data {
			if err := os.MkdirAll(dir, 0o777); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(dir, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"cave-tools.db", "cave-tools.db-wal", "cave-tools.db-shm"} {
		path := filepath.Join(st.data, name)
		if _, err := os.Stat(path); err == nil {
			if err := os.Chmod(path, 0o666); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestFileModesParity(t *testing.T) {
	wantNew := map[string]string{
		"":                  "d:0700",
		"cave-tools.db":     "f:0600",
		"cave-tools.db-wal": "f:0600",
		"cave-tools.db-shm": "f:0600",
	}
	for _, mask := range []int{0o002, 0o022} {
		mask := mask
		t.Run(fmt.Sprintf("new_umask_%04o", mask), func(t *testing.T) {
			old := syscall.Umask(mask)
			defer syscall.Umask(old)
			stGo := newState(t)
			stBlood := newState(t)
			runGoHelper(t, stGo, "go-init")
			runBlood(t, stBlood, 30*time.Second, "init")
			goTree, err := treeModes(stGo.data)
			if err != nil {
				t.Fatalf("Go tree modes: %v", err)
			}
			bloodTree, err := treeModes(stBlood.data)
			if err != nil {
				t.Fatalf("Blood tree modes: %v", err)
			}
			// Blood's last close checkpoints and removes -wal/-shm; Go keeps them.
			compareModeTrees(t, fmt.Sprintf("new umask %04o Go", mask), wantNew, goTree, goTree)
			assertExitedBloodModes(t, bloodTree)
		})
		t.Run(fmt.Sprintf("live_umask_%04o", mask), func(t *testing.T) {
			old := syscall.Umask(mask)
			defer syscall.Umask(old)
			stBlood := newState(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p := startReady(t, bloodCommand(ctx, stBlood, "wal-hold"))
			p.waitLine(t, "READY", 20*time.Second)
			bloodTree, err := treeModes(stBlood.data)
			if err != nil {
				t.Fatalf("Blood live tree modes: %v", err)
			}
			wantLive := map[string]string{
				"":                  "d:0700",
				"cave-tools.db":     "f:0600",
				"cave-tools.db-wal": "f:0600",
				"cave-tools.db-shm": "f:0600",
			}
			for path, want := range wantLive {
				if bloodTree[path] != want {
					t.Fatalf("live umask %04o Blood path %q mode=%q want=%q (bloodTree=%v)", mask, path, bloodTree[path], want, bloodTree)
				}
			}
			_ = p.stdin.Close()
			if err := p.waitExit(t, 15*time.Second); err != nil {
				t.Fatalf("blood wal-hold exit: %v; stderr: %s", err, p.stderr.String())
			}
		})
		t.Run(fmt.Sprintf("existing_umask_%04o", mask), func(t *testing.T) {
			old := syscall.Umask(mask)
			defer syscall.Umask(old)
			stGo := newState(t)
			stBlood := newState(t)
			runGoHelper(t, stGo, "go-init")
			runBlood(t, stBlood, 30*time.Second, "init")
			loosenModes(t, stGo)
			loosenModes(t, stBlood)
			runGoHelper(t, stGo, "go-init")
			runBlood(t, stBlood, 30*time.Second, "init")
			want := map[string]string{
				"":                  "d:0700",
				"jobs":              "d:0700",
				"archives":          "d:0700",
				"cave-tools.db":     "f:0600",
				"cave-tools.db-wal": "f:0600",
				"cave-tools.db-shm": "f:0600",
			}
			goTree, err := treeModes(stGo.data)
			if err != nil {
				t.Fatalf("Go tree modes: %v", err)
			}
			bloodTree, err := treeModes(stBlood.data)
			if err != nil {
				t.Fatalf("Blood tree modes: %v", err)
			}
			compareModeTrees(t, fmt.Sprintf("existing umask %04o Go", mask), want, goTree, goTree)
			assertExitedBloodModes(t, bloodTree)
		})
	}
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
	stBlood := newState(t)
	goOut := runGoHelper(t, stGo, "go-job-ops")
	bloodOut := runBlood(t, stBlood, 30*time.Second, "job-ops")
	if goOut != bloodOut {
		t.Fatalf("job update/delete summary differs\n--- Go ---\n%s\n--- Blood ---\n%s", goOut, bloodOut)
	}
	for _, want := range []string{
		"step\tafter_delete\tmissing\n",
		"deleted_again\tok\n",
	} {
		if !strings.Contains(bloodOut, want) {
			t.Fatalf("job-ops output missing %q:\n%s", want, bloodOut)
		}
	}
}

func TestTimings(t *testing.T) {
	st := newState(t)
	runGoHelper(t, st, "go-fill-fixture")
	// Ensure WAL is materialized/checkpointed consistently before measuring.
	_ = runGoHelper(t, st, "go-dump")

	bloodOpenOut := runBlood(t, st, 60*time.Second, "bench-open-read", "31")
	bloodWriteOut := runBlood(t, st, 60*time.Second, "bench-write-tx", "31")
	bloodOpenNs, err := parseMedianNs(bloodOpenOut)
	if err != nil {
		t.Fatalf("parse blood open-read: %v (%q)", err, bloodOpenOut)
	}
	bloodWriteNs, err := parseMedianNs(bloodWriteOut)
	if err != nil {
		t.Fatalf("parse blood write-tx: %v (%q)", err, bloodWriteOut)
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
			t.Fatalf("ping: %v", err)
		}
		var pid int64
		if err := db.QueryRow("SELECT pid FROM sessions ORDER BY pid LIMIT 1").Scan(&pid); err != nil {
			db.Close()
			t.Fatalf("read: %v", err)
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
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	goWriteNs := medianInt64(writeSamples)

	if bloodOpenNs <= 0 || bloodWriteNs <= 0 || goOpenNs <= 0 || goWriteNs <= 0 {
		t.Fatalf("invalid timing: blood open=%d write=%d go open=%d write=%d", bloodOpenNs, bloodWriteNs, goOpenNs, goWriteNs)
	}
	t.Logf("timings samples=31 blood_open_read_median_ns=%d go_open_read_median_ns=%d blood_write_tx_median_ns=%d go_write_tx_median_ns=%d",
		bloodOpenNs, goOpenNs, bloodWriteNs, goWriteNs)
}

func parseMedianNs(out string) (int64, error) {
	re := regexp.MustCompile(`median_ns=(\d+)`)
	m := re.FindStringSubmatch(out)
	if m == nil {
		return 0, fmt.Errorf("no median_ns")
	}
	return strconv.ParseInt(m[1], 10, 64)
}

func medianInt64(vals []int64) int64 {
	sorted := append([]int64(nil), vals...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}

var _ = storage.JobRunning
