//go:build parityblood

// Seeding helpers for the shared SQLite schema. No Node is used: rows are
// written through the Go storage API and direct SQLite for tool_errors, which
// the reference schema shares with the Blood implementation.
package e2e

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/groobybugs/cave-tools/go/internal/storage"
)

// mainSchemaSQL mirrors go/internal/storage/db.go schemaSQL so this test
// process can seed multiple independent sandboxes directly without the
// storage package's process-global connection cache.
const mainSchemaSQL = `
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS lifetime_baseline (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  banked_sessions INTEGER NOT NULL DEFAULT 0,
  calls INTEGER NOT NULL DEFAULT 0,
  raw_chars INTEGER NOT NULL DEFAULT 0,
  compressed_chars INTEGER NOT NULL DEFAULT 0,
  compression_saved_chars INTEGER NOT NULL DEFAULT 0,
  dedup_saved_chars INTEGER NOT NULL DEFAULT 0,
  saved_chars INTEGER NOT NULL DEFAULT 0,
  hits INTEGER NOT NULL DEFAULT 0,
  misses INTEGER NOT NULL DEFAULT 0,
  rtk_rewrites INTEGER NOT NULL DEFAULT 0,
  rtk_already_wrapped INTEGER NOT NULL DEFAULT 0,
  rtk_passthrough INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0,
  total_bounces INTEGER NOT NULL DEFAULT 0,
  total_wasted_chars INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS sessions (
  pid INTEGER PRIMARY KEY,
  session_start INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  ended_at INTEGER,
  cache_hits INTEGER NOT NULL DEFAULT 0,
  cache_misses INTEGER NOT NULL DEFAULT 0,
  files_tracked INTEGER NOT NULL DEFAULT 0,
  total_calls INTEGER NOT NULL DEFAULT 0,
  raw_chars INTEGER NOT NULL DEFAULT 0,
  compressed_chars INTEGER NOT NULL DEFAULT 0,
  compression_saved_chars INTEGER NOT NULL DEFAULT 0,
  dedup_saved_chars INTEGER NOT NULL DEFAULT 0,
  saved_chars INTEGER NOT NULL DEFAULT 0,
  rtk_rewrites INTEGER NOT NULL DEFAULT 0,
  rtk_already_wrapped INTEGER NOT NULL DEFAULT 0,
  rtk_passthrough INTEGER NOT NULL DEFAULT 0,
  total_bounces INTEGER NOT NULL DEFAULT 0,
  total_wasted_chars INTEGER NOT NULL DEFAULT 0,
  budgets_json TEXT NOT NULL DEFAULT '{}'
);
CREATE TABLE IF NOT EXISTS tool_stats (
  pid INTEGER NOT NULL,
  tool_name TEXT NOT NULL,
  calls INTEGER NOT NULL DEFAULT 0,
  raw_chars INTEGER NOT NULL DEFAULT 0,
  compressed_chars INTEGER NOT NULL DEFAULT 0,
  saved_chars INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (pid, tool_name)
);
CREATE TABLE IF NOT EXISTS bounce_stats (
  pid INTEGER NOT NULL,
  extension TEXT NOT NULL,
  total_reads INTEGER NOT NULL DEFAULT 0,
  bounces INTEGER NOT NULL DEFAULT 0,
  wasted_chars INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (pid, extension)
);
CREATE TABLE IF NOT EXISTS read_registry (
  path TEXT PRIMARY KEY,
  hash TEXT,
  last_read_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS archive_meta (
  id TEXT PRIMARY KEY,
  command TEXT NOT NULL,
  size_chars INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  content_path TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_ended_at ON sessions(ended_at);
CREATE INDEX IF NOT EXISTS idx_archive_created_at ON archive_meta(created_at);
CREATE TABLE IF NOT EXISTS jobs (
  job_id TEXT PRIMARY KEY,
  pid INTEGER NOT NULL,
  session_id TEXT NOT NULL DEFAULT 'default',
  command TEXT NOT NULL,
  workdir TEXT,
  started_at INTEGER NOT NULL,
  ended_at INTEGER,
  exit_code INTEGER,
  signal TEXT,
  state TEXT NOT NULL DEFAULT 'running',
  log_path TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_jobs_started_at ON jobs(started_at);
`

// seededToolError is one deterministic tool_errors row.
type seededToolError struct {
	ID              string  `json:"id"`
	CreatedAt       int64   `json:"createdAt"`
	Tool            string  `json:"tool"`
	Outcome         string  `json:"outcome"`
	ReasonCode      string  `json:"reasonCode"`
	ElapsedMS       int64   `json:"elapsedMs"`
	Mode            string  `json:"mode"`
	Operation       *string `json:"operation"`
	BatchIndex      *int64  `json:"batchIndex"`
	Agent           string  `json:"agent"`
	SessionHash     string  `json:"sessionHash"`
	FileHash        *string `json:"fileHash"`
	ArgKeys         string  `json:"argKeys"`
	ArgTypes        string  `json:"argTypes"`
	ArgCount        int64   `json:"argCount"`
	UnknownArgCount int64   `json:"unknownArgCount"`
	ErrorKind       *string `json:"errorKind"`
}

// fixedToolErrorRows is a deterministic three-row error log: one not_found
// read, one soft edit failure and one soft grep failure.
func fixedToolErrorRows() []seededToolError {
	operation := func(value string) *string { return &value }
	fileHash := func(value string) *string { return &value }
	return []seededToolError{
		{
			ID: "11111111-1111-4111-8111-111111111111", CreatedAt: 1700000000000,
			Tool: "cave__read", Outcome: "soft", ReasonCode: "not_found", ElapsedMS: 3,
			Mode: "default", Operation: operation("full"), Agent: "unknown",
			SessionHash: "0123456789abcdef", FileHash: fileHash("1111111111111111"),
			ArgKeys: `["file_path"]`, ArgTypes: `{"file_path":"string"}`, ArgCount: 1,
		},
		{
			ID: "22222222-2222-4222-8222-222222222222", CreatedAt: 1700000001000,
			Tool: "cave__edit", Outcome: "soft", ReasonCode: "unknown", ElapsedMS: 4,
			Mode: "default", Operation: operation("string"), Agent: "unknown",
			SessionHash: "0123456789abcdef", FileHash: fileHash("2222222222222222"),
			ArgKeys: `["file_path","new_string","old_string"]`, ArgTypes: `{"file_path":"string","new_string":"string","old_string":"string"}`,
			ArgCount: 3,
		},
		{
			ID: "33333333-3333-4333-8333-333333333333", CreatedAt: 1700000002000,
			Tool: "cave__grep", Outcome: "soft", ReasonCode: "unknown", ElapsedMS: 5,
			Mode: "default", Agent: "unknown", SessionHash: "0123456789abcdef",
			FileHash: fileHash("3333333333333333"), ArgKeys: `["path","pattern"]`,
			ArgTypes: `{"path":"string","pattern":"string"}`, ArgCount: 2,
		},
	}
}

// fixedJob returns the deterministic seeded job used by CLI format tests.
func fixedJob(logPath string) storage.JobRecord {
	endedAt := int64(1700000004000)
	exitCode := int64(3)
	return storage.JobRecord{
		JobID:     "jobfixed",
		Pid:       4242,
		SessionID: "seed",
		Command:   "echo   token=ghp_abcdefghijklmnopqrstuvwxyz0123456789  hi",
		StartedAt: 1700000000000,
		EndedAt:   &endedAt,
		ExitCode:  &exitCode,
		State:     storage.JobExited,
		LogPath:   logPath,
	}
}

// fixedKilledJob is a second deterministic recorded job in killed state.
func fixedKilledJob(logPath string) storage.JobRecord {
	endedAt := int64(1700000006000)
	signal := "SIGTERM"
	return storage.JobRecord{
		JobID:     "jobkilled",
		Pid:       4243,
		SessionID: "seed",
		Command:   "sleep 30",
		StartedAt: 1700000005000,
		EndedAt:   &endedAt,
		Signal:    &signal,
		State:     storage.JobKilled,
		LogPath:   logPath,
	}
}

// writeJobLog creates a job log file inside the side's data dir.
func writeJobLog(t *testing.T, s *side, name, content string) string {
	t.Helper()
	dir := filepath.Join(s.data, "jobs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir jobs: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write job log: %v", err)
	}
	return path
}

// seedJob inserts the deterministic exited job into a side's database.
func seedJob(t *testing.T, s *side) {
	t.Helper()
	logPath := writeJobLog(t, s, "jobfixed.log", "line1\nline2\nline3\n")
	if err := insertJobDB(t, s.data, fixedJob(logPath)); err != nil {
		t.Fatalf("InsertJob: %v", err)
	}
}

// seedTwoJobs inserts the deterministic exited and killed jobs.
func seedTwoJobs(t *testing.T, s *side) {
	t.Helper()
	log1 := writeJobLog(t, s, "jobfixed.log", "line1\nline2\nline3\n")
	if err := insertJobDB(t, s.data, fixedJob(log1)); err != nil {
		t.Fatalf("InsertJob fixed: %v", err)
	}
	log2 := writeJobLog(t, s, "jobkilled.log", "killed line\n")
	if err := insertJobDB(t, s.data, fixedKilledJob(log2)); err != nil {
		t.Fatalf("InsertJob killed: %v", err)
	}
}

// seedArchive records one archive with its content file.
func seedArchive(t *testing.T, s *side, id, command, content string) storage.ArchiveEntry {
	t.Helper()
	dir := filepath.Join(s.data, "archives", "bl")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir archives: %v", err)
	}
	path := filepath.Join(dir, id)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write archive content: %v", err)
	}
	entry := storage.ArchiveEntry{
		ID:          id,
		Command:     command,
		SizeChars:   int64(len(content)),
		CreatedAt:   1700000010000,
		ContentPath: path,
	}
	db := openSideDB(t, s.data)
	if _, err := db.Exec(mainSchemaSQL); err != nil {
		t.Fatalf("ensure main schema: %v", err)
	}
	if _, err := db.Exec("INSERT OR REPLACE INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES (?, ?, ?, ?, ?)",
		entry.ID, entry.Command, entry.SizeChars, entry.CreatedAt, entry.ContentPath); err != nil {
		t.Fatalf("RecordArchive: %v", err)
	}
	return entry
}

// fixedSession returns a deterministic live session row with budgets. The pid
// is the current test process so pruning considers it live.
func fixedSession() storage.PersistedStats {
	maxChars := float64(321)
	return storage.PersistedStats{
		Pid:          int64(os.Getpid()),
		SessionStart: 1700000000000,
		UpdatedAt:    1700000008000,
		Cache: storage.CacheStats{
			Hits: 3, Misses: 1, Total: 4, HitRate: 0.75, FilesTracked: 2,
		},
		Savings: storage.SavingsStats{
			TotalCalls:            4,
			RawChars:              1000,
			CompressedChars:       500,
			CompressionSavedChars: 400,
			DedupSavedChars:       100,
			SavedChars:            500,
			EstimatedTokensSaved:  125,
			ByTool: map[string]storage.ToolSavings{
				"bash": {Calls: 3, RawChars: 800, CompressedChars: 400, SavedChars: 400},
				"read": {Calls: 1, RawChars: 200, CompressedChars: 100, SavedChars: 100},
			},
		},
		Rtk: storage.RtkStats{Rewrites: 2, AlreadyWrapped: 1, Passthrough: 3},
		Budgets: map[string]storage.BudgetConfig{
			"bash": {MaxLines: 50, HeadLines: 20, TailLines: 20, MaxChars: &maxChars},
			"read": {MaxLines: 200, HeadLines: 80, TailLines: 80},
		},
		Bounces: storage.BounceSummary{
			TotalBounces:     1,
			TotalWastedChars: 25,
			ByExtension:      map[string]storage.BounceStats{".ts": {TotalReads: 2, Bounces: 1, WastedChars: 25}},
		},
	}
}

// seedSession inserts one deterministic session row.
func seedSession(t *testing.T, s *side) {
	t.Helper()
	db := openSideDB(t, s.data)
	if _, err := db.Exec(mainSchemaSQL); err != nil {
		t.Fatalf("ensure main schema: %v", err)
	}
	stats := fixedSession()
	budgets, err := json.Marshal(stats.Budgets)
	if err != nil {
		t.Fatalf("marshal budgets: %v", err)
	}
	if _, err := db.Exec(`INSERT OR REPLACE INTO sessions (
  pid, session_start, updated_at, ended_at,
  cache_hits, cache_misses, files_tracked,
  total_calls, raw_chars, compressed_chars, compression_saved_chars,
  dedup_saved_chars, saved_chars, rtk_rewrites, rtk_already_wrapped,
  rtk_passthrough, total_bounces, total_wasted_chars, budgets_json
) VALUES (?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		stats.Pid, stats.SessionStart, stats.UpdatedAt,
		stats.Cache.Hits, stats.Cache.Misses, stats.Cache.FilesTracked,
		stats.Savings.TotalCalls, stats.Savings.RawChars, stats.Savings.CompressedChars,
		stats.Savings.CompressionSavedChars, stats.Savings.DedupSavedChars,
		stats.Savings.SavedChars, stats.Rtk.Rewrites, stats.Rtk.AlreadyWrapped,
		stats.Rtk.Passthrough, stats.Bounces.TotalBounces, stats.Bounces.TotalWastedChars,
		string(budgets)); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	for name, tool := range stats.Savings.ByTool {
		if _, err := db.Exec("INSERT OR REPLACE INTO tool_stats (pid, tool_name, calls, raw_chars, compressed_chars, saved_chars) VALUES (?, ?, ?, ?, ?, ?)",
			stats.Pid, name, tool.Calls, tool.RawChars, tool.CompressedChars, tool.SavedChars); err != nil {
			t.Fatalf("insert tool_stats %s: %v", name, err)
		}
	}
}

// insertJobDB inserts a deterministic job row directly into SQLite.
func insertJobDB(t *testing.T, dataDir string, job storage.JobRecord) error {
	t.Helper()
	db := openSideDB(t, dataDir)
	if _, err := db.Exec(mainSchemaSQL); err != nil {
		return err
	}
	var workdir, endedAt, exitCode, signal any
	if job.Workdir != nil {
		workdir = *job.Workdir
	}
	if job.EndedAt != nil {
		endedAt = *job.EndedAt
	}
	if job.ExitCode != nil {
		exitCode = *job.ExitCode
	}
	if job.Signal != nil {
		signal = *job.Signal
	}
	_, err := db.Exec(`INSERT INTO jobs (job_id, pid, session_id, command, workdir, started_at, ended_at, exit_code, signal, state, log_path)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.JobID, job.Pid, job.SessionID, job.Command, workdir,
		job.StartedAt, endedAt, exitCode, signal, string(job.State), job.LogPath)
	return err
}

// openSideDB opens a side's cave-tools.db for seeding or assertions.
func openSideDB(t *testing.T, dataDir string) *sql.DB {
	t.Helper()
	path := filepath.Join(dataDir, "cave-tools.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite %s: %v", path, err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// toolErrorsSchemaSQL is the shared tool_errors DDL (idempotent).
const toolErrorsSchemaSQL = `
CREATE TABLE IF NOT EXISTS tool_errors (
  id TEXT PRIMARY KEY,
  created_at INTEGER NOT NULL,
  tool TEXT NOT NULL,
  outcome TEXT NOT NULL,
  reason_code TEXT NOT NULL,
  elapsed_ms INTEGER NOT NULL,
  mode TEXT NOT NULL DEFAULT 'unknown',
  operation TEXT,
  batch_index INTEGER,
  agent TEXT NOT NULL DEFAULT 'unknown',
  session_hash TEXT NOT NULL,
  file_hash TEXT,
  arg_keys TEXT NOT NULL DEFAULT '[]',
  arg_types TEXT NOT NULL DEFAULT '{}',
  arg_count INTEGER NOT NULL DEFAULT 0,
  unknown_arg_count INTEGER NOT NULL DEFAULT 0,
  error_kind TEXT
);
CREATE INDEX IF NOT EXISTS idx_tool_errors_created_at ON tool_errors(created_at);
CREATE INDEX IF NOT EXISTS idx_tool_errors_tool ON tool_errors(tool);
`

// seedToolErrors writes deterministic rows into the shared tool_errors table.
func seedToolErrors(t *testing.T, s *side, rows []seededToolError) {
	t.Helper()
	db := openSideDB(t, s.data)
	if _, err := db.Exec(toolErrorsSchemaSQL); err != nil {
		t.Fatalf("create tool_errors schema: %v", err)
	}
	stmt, err := db.Prepare(`INSERT OR IGNORE INTO tool_errors (
  id, created_at, tool, outcome, reason_code, elapsed_ms, mode, operation,
  batch_index, agent, session_hash, file_hash, arg_keys, arg_types, arg_count,
  unknown_arg_count, error_kind
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatalf("prepare tool_errors insert: %v", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, r := range rows {
		var batch any
		if r.BatchIndex != nil {
			batch = *r.BatchIndex
		}
		var op, fileHash, kind any
		if r.Operation != nil {
			op = *r.Operation
		}
		if r.FileHash != nil {
			fileHash = *r.FileHash
		}
		if r.ErrorKind != nil {
			kind = *r.ErrorKind
		}
		if _, err := stmt.Exec(
			r.ID, r.CreatedAt, r.Tool, r.Outcome, r.ReasonCode, r.ElapsedMS,
			r.Mode, op, batch, r.Agent, r.SessionHash, fileHash,
			r.ArgKeys, r.ArgTypes, r.ArgCount, r.UnknownArgCount, kind,
		); err != nil {
			t.Fatalf("insert tool error %s: %v", r.ID, err)
		}
	}
}

// seedSharedState populates one side/shared database with every row group
// exercised by seeded CLI and state-interop cases.
func seedSharedState(t *testing.T, s *side) {
	t.Helper()
	seedTwoJobs(t, s)
	seedArchive(t, s, "archfixed", "printf archived", "line1\nline2\nline3\n")
	seedSession(t, s)
	seedToolErrors(t, s, fixedToolErrorRows())
}

// countToolErrorRows reads the tool_errors row count directly (0 when absent).
func countToolErrorRows(t *testing.T, dataDir string) int64 {
	t.Helper()
	path := filepath.Join(dataDir, "cave-tools.db")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return 0
	}
	u := url.URL{Scheme: "file", Path: path}
	query := u.Query()
	query.Set("mode", "ro")
	query.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatalf("open db for count: %v", err)
	}
	defer func() { _ = db.Close() }()
	var count int64
	if err := db.QueryRow("SELECT COUNT(*) FROM tool_errors").Scan(&count); err != nil {
		// Missing table means zero rows for a failed best-effort logger.
		return 0
	}
	return count
}

// waitToolErrorRows polls until count reaches want or three seconds elapse.
func waitToolErrorRows(t *testing.T, dataDir string, want int64) int64 {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		count := countToolErrorRows(t, dataDir)
		if count >= want || time.Now().After(deadline) {
			return count
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// jobDBRow mirrors the persisted jobs columns read directly.
type jobDBRow struct {
	JobID    string
	Pid      int64
	State    string
	ExitCode *int64
	LogPath  string
}

// readJobsDB reads jobs directly from the shared SQLite schema.
func readJobsDB(t *testing.T, dataDir string) []jobDBRow {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "cave-tools.db"))
	if err != nil {
		t.Fatalf("open jobs db: %v", err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query("SELECT job_id, pid, state, exit_code, log_path FROM jobs ORDER BY started_at DESC")
	if err != nil {
		t.Fatalf("query jobs: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []jobDBRow
	for rows.Next() {
		var row jobDBRow
		var exit sql.NullInt64
		if err := rows.Scan(&row.JobID, &row.Pid, &row.State, &exit, &row.LogPath); err != nil {
			t.Fatalf("scan job: %v", err)
		}
		if exit.Valid {
			value := exit.Int64
			row.ExitCode = &value
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("jobs rows: %v", err)
	}
	return out
}

// readArchiveRowsDB reads archives directly from SQLite.
func readArchiveRowsDB(t *testing.T, dataDir string) []storage.ArchiveEntry {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "cave-tools.db"))
	if err != nil {
		t.Fatalf("open archives db: %v", err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query("SELECT id, command, size_chars, created_at, content_path FROM archive_meta ORDER BY created_at DESC")
	if err != nil {
		t.Fatalf("query archives: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []storage.ArchiveEntry
	for rows.Next() {
		var entry storage.ArchiveEntry
		if err := rows.Scan(&entry.ID, &entry.Command, &entry.SizeChars, &entry.CreatedAt, &entry.ContentPath); err != nil {
			t.Fatalf("scan archive: %v", err)
		}
		out = append(out, entry)
	}
	return out
}

// sessionRowsDB mirrors the persisted session budgets/columns used by tests.
type sessionRowsDB struct {
	Pid         int64
	Budgets     map[string]storage.BudgetConfig
	ByTool      map[string]storage.ToolSavings
	TotalCalls  int64
	RawChars    int64
	CacheHits   int64
	CacheMisses int64
	EndedAt     *int64
}

// readSessionsDB reads sessions/tool_stats/budgets directly from SQLite.
func readSessionsDB(t *testing.T, dataDir string) []sessionRowsDB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "cave-tools.db"))
	if err != nil {
		t.Fatalf("open sessions db: %v", err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query("SELECT pid, total_calls, raw_chars, cache_hits, cache_misses, budgets_json, ended_at FROM sessions ORDER BY pid")
	if err != nil {
		t.Fatalf("query sessions: %v", err)
	}
	var out []sessionRowsDB
	for rows.Next() {
		var row sessionRowsDB
		var budgetsJSON string
		var ended sql.NullInt64
		if err := rows.Scan(&row.Pid, &row.TotalCalls, &row.RawChars, &row.CacheHits, &row.CacheMisses, &budgetsJSON, &ended); err != nil {
			_ = rows.Close()
			t.Fatalf("scan session: %v", err)
		}
		if ended.Valid {
			value := ended.Int64
			row.EndedAt = &value
		}
		row.Budgets = map[string]storage.BudgetConfig{}
		if err := json.Unmarshal([]byte(budgetsJSON), &row.Budgets); err != nil {
			_ = rows.Close()
			t.Fatalf("decode budgets %q: %v", budgetsJSON, err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("sessions rows: %v", err)
	}
	_ = rows.Close()
	for i := range out {
		byToolRows, err := db.Query("SELECT tool_name, calls, raw_chars, compressed_chars, saved_chars FROM tool_stats WHERE pid = ?", out[i].Pid)
		if err != nil {
			t.Fatalf("query tool_stats: %v", err)
		}
		out[i].ByTool = map[string]storage.ToolSavings{}
		for byToolRows.Next() {
			var name string
			var s storage.ToolSavings
			if err := byToolRows.Scan(&name, &s.Calls, &s.RawChars, &s.CompressedChars, &s.SavedChars); err != nil {
				_ = byToolRows.Close()
				t.Fatalf("scan tool_stats: %v", err)
			}
			out[i].ByTool[name] = s
		}
		_ = byToolRows.Close()
	}
	return out
}

// hasBudget reports whether any session row carries the given budget.
func hasBudget(rows []sessionRowsDB, tool string, maxLines, maxChars float64) bool {
	for _, row := range rows {
		budget, ok := row.Budgets[tool]
		if !ok || budget.MaxChars == nil {
			continue
		}
		if budget.MaxLines == maxLines && *budget.MaxChars == maxChars {
			return true
		}
	}
	return false
}

// resultSidecarPath returns the durable result sidecar path for a job.
func resultSidecarPath(dataDir, jobID string) string {
	return filepath.Join(dataDir, "jobs", jobID+".result.json")
}

// jobIDFromStart extracts the "jobId: ..." line from bash_start output.
func jobIDFromStart(t *testing.T, result outcome) string {
	t.Helper()
	for _, line := range strings.Split(result.stdout, "\n") {
		if value, ok := strings.CutPrefix(line, "jobId: "); ok && value != "" {
			return value
		}
	}
	t.Fatalf("bash_start output has no jobId: stdout=%q stderr=%q", result.stdout, result.stderr)
	return ""
}
