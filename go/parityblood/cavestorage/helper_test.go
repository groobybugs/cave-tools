//go:build parityblood

package cavestorage

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/storage"
	_ "modernc.org/sqlite"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("CAVE_STORAGE_HELPER"); mode != "" {
		if err := runHelperMode(mode); err != nil {
			fmt.Fprintln(os.Stderr, "helper error:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "getwd:", err)
		os.Exit(1)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	blood, err := findBlood()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "cave-storage-probe-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdtemp:", err)
		os.Exit(1)
	}
	bin := filepath.Join(dir, "blood-storage-probe")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	cmd := exec.CommandContext(ctx, blood, "build", "probes/storage.blood", "-o", bin)
	cmd.Dir = filepath.Join(root, "blood", "cave")
	out, err := cmd.CombinedOutput()
	cancel()
	if err != nil {
		_ = os.RemoveAll(dir)
		fmt.Fprintf(os.Stderr, "blood build probes/storage.blood failed: %v\n%s", err, out)
		os.Exit(1)
	}
	builtBloodProbe = bin
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func sqliteDSN(path string) string {
	u := url.URL{Scheme: "file", Path: path}
	q := u.Query()
	for _, p := range []string{"journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(5000)"} {
		q.Add("_pragma", p)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func hexStr(s string) string { return hex.EncodeToString([]byte(s)) }

func f64Text(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "null"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func optI64Text(v *int64) string {
	if v == nil {
		return "N"
	}
	return "I" + strconv.FormatInt(*v, 10)
}

func optStrText(v *string) string {
	if v == nil {
		return "N"
	}
	return "S" + hexStr(*v)
}

func jobLine(j storage.JobRecord) string {
	return fmt.Sprintf("job\t%s\t%d\t%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s",
		hexStr(j.JobID), j.Pid, hexStr(j.SessionID), hexStr(j.Command), optStrText(j.Workdir),
		j.StartedAt, optI64Text(j.EndedAt), optI64Text(j.ExitCode), optStrText(j.Signal),
		hexStr(string(j.State)), hexStr(j.LogPath))
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

type schemaPragmas struct {
	JournalMode string   `json:"journalMode"`
	Synchronous int64    `json:"synchronous"`
	BusyTimeout int64    `json:"busyTimeout"`
	UserVersion int64    `json:"userVersion"`
	Tables      []string `json:"tables"`
	Indexes     []string `json:"indexes"`
}

type readRegRow struct {
	Path       string  `json:"path"`
	Hash       *string `json:"hash"`
	LastReadAt int64   `json:"last_read_at"`
}

func goSchemaPragmas() (schemaPragmas, error) {
	if _, err := storage.ListSessionStats(true); err != nil {
		return schemaPragmas{}, err
	}
	db, err := sql.Open("sqlite", sqliteDSN(storage.DBPath()))
	if err != nil {
		return schemaPragmas{}, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var out schemaPragmas
	out.Tables = []string{}
	out.Indexes = []string{}
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&out.JournalMode); err != nil {
		return schemaPragmas{}, err
	}
	if err := db.QueryRow("PRAGMA synchronous").Scan(&out.Synchronous); err != nil {
		return schemaPragmas{}, err
	}
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&out.BusyTimeout); err != nil {
		return schemaPragmas{}, err
	}
	if err := db.QueryRow("PRAGMA user_version").Scan(&out.UserVersion); err != nil {
		return schemaPragmas{}, err
	}
	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		return schemaPragmas{}, err
	}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return schemaPragmas{}, err
		}
		out.Tables = append(out.Tables, s)
	}
	if err := rows.Close(); err != nil {
		return schemaPragmas{}, err
	}
	irows, err := db.Query("SELECT name FROM sqlite_master WHERE type = 'index' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		return schemaPragmas{}, err
	}
	for irows.Next() {
		var s string
		if err := irows.Scan(&s); err != nil {
			irows.Close()
			return schemaPragmas{}, err
		}
		out.Indexes = append(out.Indexes, s)
	}
	if err := irows.Close(); err != nil {
		return schemaPragmas{}, err
	}
	return out, nil
}

func goReadRegistryRows() ([]readRegRow, error) {
	if _, err := storage.ListSessionStats(true); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqliteDSN(storage.DBPath()))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.Query("SELECT path, hash, last_read_at FROM read_registry ORDER BY path")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]readRegRow, 0)
	for rows.Next() {
		var r readRegRow
		if err := rows.Scan(&r.Path, &r.Hash, &r.LastReadAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func encodeValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "N"
	case int64:
		return "I" + strconv.FormatInt(x, 10)
	case float64:
		return "R" + f64Text(x)
	case string:
		return "T" + hexStr(x)
	case []byte:
		return "B" + hexStr(string(x))
	case bool:
		if x {
			return "I1"
		}
		return "I0"
	default:
		return "T" + hexStr(fmt.Sprint(x))
	}
}

func dumpQuery(db *sql.DB, label, query string, out *strings.Builder) error {
	rows, err := db.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		out.WriteString(label)
		for _, v := range vals {
			out.WriteByte('\t')
			out.WriteString(encodeValue(v))
		}
		out.WriteByte('\n')
	}
	return rows.Err()
}

func dumpDB(path string) (string, error) {
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return "", err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return "", err
	}
	var out strings.Builder
	var jm string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&jm); err != nil {
		return "", err
	}
	fmt.Fprintf(&out, "pragma\tjournal_mode\t%s\n", jm)
	var sync int64
	if err := db.QueryRow("PRAGMA synchronous").Scan(&sync); err != nil {
		return "", err
	}
	fmt.Fprintf(&out, "pragma\tsynchronous\t%d\n", sync)
	var busy int64
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil {
		return "", err
	}
	fmt.Fprintf(&out, "pragma\tbusy_timeout\t%d\n", busy)
	var uv int64
	if err := db.QueryRow("PRAGMA user_version").Scan(&uv); err != nil {
		return "", err
	}
	fmt.Fprintf(&out, "pragma\tuser_version\t%d\n", uv)
	queries := []struct{ label, sql string }{
		{"schema", "SELECT type, name, tbl_name, sql FROM sqlite_schema ORDER BY type, name"},
		{"meta", "SELECT key, value FROM meta ORDER BY key"},
		{"lifetime_baseline", "SELECT id, banked_sessions, calls, raw_chars, compressed_chars, compression_saved_chars, dedup_saved_chars, saved_chars, hits, misses, rtk_rewrites, rtk_already_wrapped, rtk_passthrough, updated_at, total_bounces, total_wasted_chars FROM lifetime_baseline ORDER BY id"},
		{"sessions", "SELECT pid, session_start, updated_at, ended_at, cache_hits, cache_misses, files_tracked, total_calls, raw_chars, compressed_chars, compression_saved_chars, dedup_saved_chars, saved_chars, rtk_rewrites, rtk_already_wrapped, rtk_passthrough, total_bounces, total_wasted_chars, budgets_json FROM sessions ORDER BY pid"},
		{"tool_stats", "SELECT pid, tool_name, calls, raw_chars, compressed_chars, saved_chars FROM tool_stats ORDER BY pid, tool_name"},
		{"bounce_stats", "SELECT pid, extension, total_reads, bounces, wasted_chars FROM bounce_stats ORDER BY pid, extension"},
		{"read_registry", "SELECT path, hash, last_read_at FROM read_registry ORDER BY path"},
		{"archive_meta", "SELECT id, command, size_chars, created_at, content_path FROM archive_meta ORDER BY id"},
		{"jobs", "SELECT job_id, pid, session_id, command, workdir, started_at, ended_at, exit_code, signal, state, log_path FROM jobs ORDER BY job_id"},
	}
	for _, q := range queries {
		if err := dumpQuery(db, q.label, q.sql, &out); err != nil {
			return "", fmt.Errorf("%s: %w", q.label, err)
		}
	}
	return out.String(), nil
}

func largeText() string {
	return strings.Repeat("A", 1048600) + "large-尾"
}

func fixtureSessionA() storage.PersistedStats {
	byTool := map[string]storage.ToolSavings{
		"cave__read": {Calls: 5, RawChars: 500, CompressedChars: 200, SavedChars: 300},
		"cave__grep": {Calls: 4, RawChars: 400, CompressedChars: 200, SavedChars: 200},
		"":           {},
		"工具":         {Calls: 1, RawChars: 2, CompressedChars: 3, SavedChars: 4},
	}
	maxRead := 4000.0
	maxUni := -5.5
	budgets := map[string]storage.BudgetConfig{
		"cave__read":    {MaxLines: 2000, HeadLines: 800, TailLines: 800, MaxChars: &maxRead},
		"":              {},
		"工具":            {MaxLines: 12.7, HeadLines: 2.5, TailLines: 1.25, MaxChars: &maxUni},
		"noMax":         {MaxLines: 100, HeadLines: 40, TailLines: 40},
		"<&>\b\f\u2028": {MaxLines: 1e-6, HeadLines: math.Copysign(0, -1), TailLines: 1e20},
	}
	byExt := map[string]storage.BounceStats{
		".ts": {TotalReads: 2, Bounces: 1, WastedChars: 25},
		"":    {},
		".日本": {TotalReads: 1, Bounces: 2, WastedChars: 3},
	}
	return storage.PersistedStats{
		Pid:          101,
		SessionStart: 1700000000100,
		UpdatedAt:    1700000000200,
		Cache:        storage.CacheStats{Hits: 3, Misses: 1, FilesTracked: 2},
		Savings: storage.SavingsStats{
			TotalCalls: 9, RawChars: 900, CompressedChars: 400,
			CompressionSavedChars: 300, DedupSavedChars: 200, SavedChars: 500,
			ByTool: byTool,
		},
		Rtk:     storage.RtkStats{Rewrites: 2, AlreadyWrapped: 1, Passthrough: 3},
		Budgets: budgets,
		Bounces: storage.BounceSummary{TotalBounces: 1, TotalWastedChars: 25, ByExtension: byExt},
	}
}

func fixtureSessionB() storage.PersistedStats {
	return storage.PersistedStats{
		Pid:          9007199254740993,
		SessionStart: 9223372036854775000,
		UpdatedAt:    1700000000300,
		Cache:        storage.CacheStats{Hits: 4000000001, Misses: 7, FilesTracked: 3000000000},
		Savings: storage.SavingsStats{
			TotalCalls: 9000000000, RawChars: 50000000000, CompressedChars: 40000000000,
			CompressionSavedChars: 10000000000, DedupSavedChars: 20000000000, SavedChars: 1234567890123,
		},
		Rtk:     storage.RtkStats{Rewrites: 5000000000, AlreadyWrapped: 4000000001, Passthrough: 3000000002},
		Bounces: storage.BounceSummary{TotalBounces: 4000000003, TotalWastedChars: 5000000004},
	}
}

const lifetimeFixtureJSON = `{"bankedSessions":2,"calls":10,"rawChars":100,"compressedChars":40,"compressionSavedChars":5,"dedupSavedChars":7,"savedChars":60,"hits":5,"misses":1,"rtkRewrites":3,"rtkAlreadyWrapped":4,"rtkPassthrough":2,"updatedAt":1000,"totalBounces":1,"totalWastedChars":25}`

func ptrStr(s string) *string { return &s }
func int64Ptr(v int64) *int64 { return &v }

func runFillFixture() error {
	dataDir := storage.CaveToolsDataDir()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dataDir, "lifetime.json"), []byte(lifetimeFixtureJSON), 0o600); err != nil {
		return err
	}
	if err := storage.UpsertSessionStats(fixtureSessionA()); err != nil {
		return fmt.Errorf("upsert A: %w", err)
	}
	if err := storage.UpsertSessionStats(fixtureSessionB()); err != nil {
		return fmt.Errorf("upsert B: %w", err)
	}
	if _, err := storage.MarkSessionEnded(9007199254740993, 1700000000400); err != nil {
		return fmt.Errorf("mark ended: %w", err)
	}
	archives := []storage.ArchiveEntry{
		{ID: "arch-empty", Command: "", SizeChars: 0, CreatedAt: 1700000000010, ContentPath: ""},
		{ID: "arch-unicode-尾", Command: "seq 1 300 | grep 世界", SizeChars: 5000000000, CreatedAt: 1700000000015, ContentPath: "/fixture/archives/arch-unicode.txt"},
		{ID: "arch-large", Command: largeText(), SizeChars: 1234567890123, CreatedAt: 1700000000020, ContentPath: "/fixture/archives/arch-large.txt"},
	}
	for _, a := range archives {
		if err := storage.RecordArchive(a); err != nil {
			return fmt.Errorf("archive %s: %w", a.ID, err)
		}
	}
	jobs := []storage.JobRecord{
		{JobID: "job-null", Pid: 77, SessionID: "s1", Command: "", StartedAt: 9223372036854775001, State: storage.JobRunning, LogPath: ""},
		{JobID: "job-unicode-尾", Pid: 78, SessionID: "s2", Command: "echo 'héllo 世界' && sleep 1", Workdir: ptrStr("/tmp/work/日本語"), StartedAt: 1700000000500, EndedAt: int64Ptr(1700000000600), ExitCode: int64Ptr(137), Signal: ptrStr("SIGKILL"), State: storage.JobExited, LogPath: "/tmp/job-尾.log"},
		{JobID: "job-empty-workdir", Pid: 79, SessionID: "s1", Command: "", Workdir: ptrStr(""), StartedAt: 1700000000510, State: storage.JobKilled, LogPath: ""},
	}
	for _, j := range jobs {
		if err := storage.InsertJob(j); err != nil {
			return fmt.Errorf("job %s: %w", j.JobID, err)
		}
	}
	type rr struct {
		p  string
		h  *string
		at int64
	}
	rrs := []rr{
		{"/tmp/unicode-尾.ts", ptrStr("deadbeef"), 1700000000700},
		{"/tmp/no-hash.ts", nil, 1700000000710},
		{"/tmp/empty-hash.ts", ptrStr(""), 1700000000720},
		{"", ptrStr("e3b0c442"), 1700000000730},
	}
	for _, r := range rrs {
		storage.RegisterReadPath(r.p, r.h)
	}
	db, err := sql.Open("sqlite", sqliteDSN(storage.DBPath()))
	if err != nil {
		return err
	}
	defer db.Close()
	for _, r := range rrs {
		if _, err := db.Exec("UPDATE read_registry SET last_read_at = ? WHERE path = ?", r.at, r.p); err != nil {
			return err
		}
	}
	return nil
}

func apiSummary() (string, error) {
	sessions, err := storage.ListSessionStats(true)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, s := range sessions {
		p := s.PersistedStats
		fmt.Fprintf(&out, "session\t%d\t%s\t%d\t%d\t%d\t%d\t%d\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n",
			p.Pid, optI64Text(s.EndedAt), p.SessionStart, p.UpdatedAt,
			p.Cache.Hits, p.Cache.Misses, p.Cache.Total, f64Text(p.Cache.HitRate), p.Cache.FilesTracked,
			p.Savings.TotalCalls, p.Savings.RawChars, p.Savings.CompressedChars,
			p.Savings.CompressionSavedChars, p.Savings.DedupSavedChars, p.Savings.SavedChars,
			p.Savings.EstimatedTokensSaved,
			p.Rtk.Rewrites, p.Rtk.AlreadyWrapped, p.Rtk.Passthrough,
			p.Bounces.TotalBounces, p.Bounces.TotalWastedChars)
		for _, k := range sortedKeys(p.Savings.ByTool) {
			t := p.Savings.ByTool[k]
			fmt.Fprintf(&out, "tool\t%d\t%s\t%d\t%d\t%d\t%d\n", p.Pid, hexStr(k), t.Calls, t.RawChars, t.CompressedChars, t.SavedChars)
		}
		for _, k := range sortedKeys(p.Budgets) {
			b := p.Budgets[k]
			mc := "N"
			if b.MaxChars != nil {
				mc = f64Text(*b.MaxChars)
			}
			fmt.Fprintf(&out, "budget\t%d\t%s\t%s\t%s\t%s\t%s\n", p.Pid, hexStr(k), f64Text(b.MaxLines), f64Text(b.HeadLines), f64Text(b.TailLines), mc)
		}
		for _, k := range sortedKeys(p.Bounces.ByExtension) {
			b := p.Bounces.ByExtension[k]
			fmt.Fprintf(&out, "bounce\t%d\t%s\t%d\t%d\t%d\n", p.Pid, hexStr(k), b.TotalReads, b.Bounces, b.WastedChars)
		}
	}
	live, err := storage.ListSessionStats(false)
	if err != nil {
		return "", err
	}
	for _, s := range live {
		fmt.Fprintf(&out, "live\t%d\n", s.Pid)
	}
	lt, err := storage.GetLifetimeStats()
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&out, "lifetime\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n",
		lt.BankedSessions, lt.Calls, lt.RawChars, lt.CompressedChars, lt.CompressionSavedChars,
		lt.DedupSavedChars, lt.SavedChars, lt.Hits, lt.Misses, lt.RtkRewrites,
		lt.RtkAlreadyWrapped, lt.RtkPassthrough, lt.UpdatedAt, lt.TotalBounces, lt.TotalWastedChars)
	archives, err := storage.ListArchives()
	if err != nil {
		return "", err
	}
	for _, a := range archives {
		fmt.Fprintf(&out, "archive\t%s\t%d\t%d\t%d\t%s\n", hexStr(a.ID), len(a.Command), a.SizeChars, a.CreatedAt, hexStr(a.ContentPath))
	}
	atot, err := storage.ArchiveStats()
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&out, "atot\t%d\t%d\n", atot.Count, atot.TotalChars)
	jobs, err := storage.ListJobs(nil)
	if err != nil {
		return "", err
	}
	for _, j := range jobs {
		out.WriteString(jobLine(j))
		out.WriteByte('\n')
	}
	running, err := storage.ListRunningJobs()
	if err != nil {
		return "", err
	}
	for _, j := range running {
		fmt.Fprintf(&out, "running\t%s\n", hexStr(j.JobID))
	}
	sid := "s1"
	filtered, err := storage.ListJobs(&sid)
	if err != nil {
		return "", err
	}
	for _, j := range filtered {
		fmt.Fprintf(&out, "sessjob\t%s\n", hexStr(j.JobID))
	}
	before, err := storage.ListJobsEndedBefore(1700000000550)
	if err != nil {
		return "", err
	}
	for _, j := range before {
		fmt.Fprintf(&out, "endedbefore\t%s\n", hexStr(j.JobID))
	}
	for _, id := range []string{"job-null", "missing"} {
		j, err := storage.GetJob(id)
		if err != nil {
			return "", err
		}
		if j == nil {
			fmt.Fprintf(&out, "getjob\t%s\tmissing\n", id)
		} else {
			fmt.Fprintf(&out, "getjob\t%s\tfound\n", id)
		}
	}
	return out.String(), nil
}

func jobOpsSummary() (string, error) {
	var out strings.Builder
	pushStep := func(label string) error {
		j, err := storage.GetJob("op1")
		if err != nil {
			return err
		}
		if j == nil {
			fmt.Fprintf(&out, "step\t%s\tmissing\n", label)
			return nil
		}
		fmt.Fprintf(&out, "step\t%s\t%s\n", label, jobLine(*j))
		return nil
	}
	if err := storage.InsertJob(storage.JobRecord{
		JobID: "op1", Pid: 55, SessionID: "jobs-op", Command: "cmd-尾", Workdir: ptrStr("/w"),
		StartedAt: 10, EndedAt: int64Ptr(111), ExitCode: int64Ptr(7), Signal: ptrStr("SIGTERM"),
		State: storage.JobRunning, LogPath: "/tmp/op1.log",
	}); err != nil {
		return "", err
	}
	if err := pushStep("after_insert"); err != nil {
		return "", err
	}
	if err := storage.UpdateJobState("op1", storage.JobUpdate{State: storage.JobExited}); err != nil {
		return "", err
	}
	if err := pushStep("state_only"); err != nil {
		return "", err
	}
	if err := storage.UpdateJobState("op1", storage.JobUpdate{
		State: storage.JobKilled, EndedAt: storage.Null[int64](), Signal: storage.Null[string](),
	}); err != nil {
		return "", err
	}
	if err := pushStep("null_ended_signal"); err != nil {
		return "", err
	}
	if err := storage.UpdateJobState("op1", storage.JobUpdate{
		State: storage.JobRunning, EndedAt: storage.Some[int64](333),
		ExitCode: storage.Some[int64](9), Signal: storage.Some("SIGUSR1"),
	}); err != nil {
		return "", err
	}
	if err := pushStep("set_all"); err != nil {
		return "", err
	}
	if err := storage.UpdateJobState("op1", storage.JobUpdate{
		State: storage.JobExited, ExitCode: storage.Null[int64](),
	}); err != nil {
		return "", err
	}
	if err := pushStep("mixed_unset_null"); err != nil {
		return "", err
	}
	if err := storage.DeleteJob("op1"); err != nil {
		return "", err
	}
	if err := pushStep("after_delete"); err != nil {
		return "", err
	}
	if err := storage.DeleteJob("op1"); err != nil {
		return "", err
	}
	out.WriteString("deleted_again\tok\n")
	return out.String(), nil
}

// --- Interactive Go reference JSON-line server ---

func serverReply(w io.Writer, result any, err error) {
	var payload []byte
	if err != nil {
		payload, _ = json.Marshal(map[string]any{"ok": false, "error": err.Error()})
	} else {
		raw, mErr := json.Marshal(result)
		if mErr != nil {
			payload, _ = json.Marshal(map[string]any{"ok": false, "error": mErr.Error()})
		} else {
			payload, _ = json.Marshal(struct {
				OK     bool            `json:"ok"`
				Result json.RawMessage `json:"result"`
			}{OK: true, Result: raw})
		}
	}
	payload = append(payload, '\n')
	_, _ = w.Write(payload)
}

func rawMapField(m map[string]json.RawMessage, key string) (json.RawMessage, bool) {
	r, ok := m[key]
	return r, ok
}

func parseGoJobUpdate(raw json.RawMessage) (storage.JobUpdate, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return storage.JobUpdate{}, err
	}
	var u storage.JobUpdate
	if s, ok := fields["state"]; ok {
		if err := json.Unmarshal(s, &u.State); err != nil {
			return u, err
		}
	}
	if r, ok := fields["endedAt"]; ok {
		if string(r) == "null" {
			u.EndedAt = storage.Null[int64]()
		} else {
			var v int64
			if err := json.Unmarshal(r, &v); err != nil {
				return u, err
			}
			u.EndedAt = storage.Some(v)
		}
	}
	if r, ok := fields["exitCode"]; ok {
		if string(r) == "null" {
			u.ExitCode = storage.Null[int64]()
		} else {
			var v int64
			if err := json.Unmarshal(r, &v); err != nil {
				return u, err
			}
			u.ExitCode = storage.Some(v)
		}
	}
	if r, ok := fields["signal"]; ok {
		if string(r) == "null" {
			u.Signal = storage.Null[string]()
		} else {
			var v string
			if err := json.Unmarshal(r, &v); err != nil {
				return u, err
			}
			u.Signal = storage.Some(v)
		}
	}
	return u, nil
}

func runGoJSONServer() error {
	reader := bufio.NewReaderSize(os.Stdin, 1024*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) == 0 && err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		trimmed := bytesTrimSpace(line)
		if len(trimmed) > 0 {
			handleGoServerLine(trimmed)
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func handleGoServerLine(line []byte) {
	var req struct {
		Fn   string          `json:"fn"`
		Args json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal(line, &req); err != nil {
		serverReply(os.Stdout, nil, err)
		return
	}
	args := map[string]json.RawMessage{}
	if len(req.Args) > 0 {
		_ = json.Unmarshal(req.Args, &args)
	}
	argStr := func(k, def string) string {
		r, ok := rawMapField(args, k)
		if !ok {
			return def
		}
		var s string
		if json.Unmarshal(r, &s) != nil {
			return def
		}
		return s
	}
	argI64 := func(k string, def int64) int64 {
		r, ok := rawMapField(args, k)
		if !ok {
			return def
		}
		var v int64
		if json.Unmarshal(r, &v) != nil {
			return def
		}
		return v
	}
	argBool := func(k string, def bool) bool {
		r, ok := rawMapField(args, k)
		if !ok {
			return def
		}
		var b bool
		if json.Unmarshal(r, &b) != nil {
			return def
		}
		return b
	}
	optI64Arg := func(k string) *int64 {
		r, ok := rawMapField(args, k)
		if !ok || string(r) == "null" {
			return nil
		}
		var v int64
		if json.Unmarshal(r, &v) != nil {
			return nil
		}
		return &v
	}
	optStrArg := func(k string) *string {
		r, ok := rawMapField(args, k)
		if !ok || string(r) == "null" {
			return nil
		}
		var s string
		if json.Unmarshal(r, &s) != nil {
			return nil
		}
		return &s
	}

	switch req.Fn {
	case "cave_tools_data_dir":
		serverReply(os.Stdout, storage.CaveToolsDataDir(), nil)
	case "derived_paths":
		serverReply(os.Stdout, goDerivedPaths(), nil)
	case "schema_pragmas":
		sp, err := goSchemaPragmas()
		serverReply(os.Stdout, sp, err)
	case "dump":
		if _, err := storage.ListSessionStats(true); err != nil {
			serverReply(os.Stdout, nil, err)
			return
		}
		s, err := dumpDB(storage.DBPath())
		serverReply(os.Stdout, s, err)
	case "upsert_session":
		var st storage.PersistedStats
		err := json.Unmarshal(args["stats"], &st)
		if err == nil {
			err = storage.UpsertSessionStats(st)
		}
		serverReply(os.Stdout, true, err)
	case "list_session_stats":
		rows, err := storage.ListSessionStats(argBool("includeEnded", false))
		serverReply(os.Stdout, rows, err)
	case "mark_session_ended":
		pid := argI64("pid", 0)
		var changed bool
		var err error
		if at := optI64Arg("at"); at != nil {
			changed, err = storage.MarkSessionEnded(pid, *at)
		} else {
			changed, err = storage.MarkSessionEnded(pid)
		}
		serverReply(os.Stdout, changed, err)
	case "get_lifetime_stats":
		lt, err := storage.GetLifetimeStats()
		serverReply(os.Stdout, lt, err)
	case "register_read_path":
		storage.RegisterReadPath(argStr("path", ""), optStrArg("hash"))
		serverReply(os.Stdout, true, nil)
	case "register_read_path_at":
		// Deterministic timestamp via direct SQL after real RegisterReadPath side effects.
		p, h := argStr("path", ""), optStrArg("hash")
		storage.RegisterReadPath(p, h)
		db, err := sql.Open("sqlite", sqliteDSN(storage.DBPath()))
		if err == nil {
			_, err = db.Exec("UPDATE read_registry SET last_read_at = ? WHERE path = ?", argI64("at", 0), p)
			db.Close()
		}
		serverReply(os.Stdout, true, err)
	case "read_registry_rows":
		rows, err := goReadRegistryRows()
		serverReply(os.Stdout, rows, err)
	case "record_archive":
		var a storage.ArchiveEntry
		err := json.Unmarshal(args["entry"], &a)
		if err == nil {
			err = storage.RecordArchive(a)
		}
		serverReply(os.Stdout, true, err)
	case "list_archives":
		arr, err := storage.ListArchives()
		serverReply(os.Stdout, arr, err)
	case "archive_stats":
		at, err := storage.ArchiveStats()
		serverReply(os.Stdout, at, err)
	case "delete_archive":
		err := storage.DeleteArchive(argStr("id", ""))
		serverReply(os.Stdout, true, err)
	case "insert_job":
		var j storage.JobRecord
		err := json.Unmarshal(args["job"], &j)
		if err == nil {
			err = storage.InsertJob(j)
		}
		serverReply(os.Stdout, true, err)
	case "update_job_state":
		u, err := parseGoJobUpdate(args["update"])
		if err == nil {
			err = storage.UpdateJobState(argStr("jobId", ""), u)
		}
		serverReply(os.Stdout, true, err)
	case "get_job":
		j, err := storage.GetJob(argStr("jobId", ""))
		serverReply(os.Stdout, j, err)
	case "list_jobs":
		arr, err := storage.ListJobs(optStrArg("sessionId"))
		serverReply(os.Stdout, arr, err)
	case "list_running_jobs":
		arr, err := storage.ListRunningJobs()
		serverReply(os.Stdout, arr, err)
	case "delete_job":
		err := storage.DeleteJob(argStr("jobId", ""))
		serverReply(os.Stdout, true, err)
	case "list_jobs_ended_before":
		arr, err := storage.ListJobsEndedBefore(argI64("cutoffMs", 0))
		serverReply(os.Stdout, arr, err)
	case "sql_exec":
		db, err := sql.Open("sqlite", sqliteDSN(storage.DBPath()))
		if err != nil {
			serverReply(os.Stdout, false, nil)
			return
		}
		_, execErr := db.Exec(argStr("query", ""))
		db.Close()
		serverReply(os.Stdout, execErr == nil, nil)
	default:
		serverReply(os.Stdout, nil, fmt.Errorf("unknown go server fn %q", req.Fn))
	}
}

func runHelperMode(mode string) error {
	switch mode {
	case "json":
		return runGoJSONServer()
	case "go-fill-fixture":
		if err := runFillFixture(); err != nil {
			return err
		}
		fmt.Println("ok")
		return nil
	case "go-init":
		sessions, err := storage.ListSessionStats(true)
		if err != nil {
			return err
		}
		fmt.Printf("ok sessions=%d\n", len(sessions))
		return nil
	case "go-dump":
		text, err := dumpDB(storage.DBPath())
		if err != nil {
			return err
		}
		_, err = io.WriteString(os.Stdout, text)
		return err
	case "go-api-summary":
		text, err := apiSummary()
		if err != nil {
			return err
		}
		_, err = io.WriteString(os.Stdout, text)
		return err
	case "go-read-jobs":
		jobs, err := storage.ListJobs(nil)
		if err != nil {
			return err
		}
		for _, j := range jobs {
			fmt.Println(j.JobID)
		}
		return nil
	case "go-writer":
		prefix := os.Getenv("PARITY_PREFIX")
		count, err := strconv.Atoi(os.Getenv("PARITY_COUNT"))
		if err != nil {
			return err
		}
		sleepUs, _ := strconv.Atoi(os.Getenv("PARITY_SLEEP_US"))
		if _, err := storage.ListJobs(nil); err != nil {
			return fmt.Errorf("open db: %w", err)
		}
		fmt.Println("READY")
		if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
			return fmt.Errorf("read barrier: %w", err)
		}
		for i := 0; i < count; i++ {
			err := storage.InsertJob(storage.JobRecord{
				JobID: fmt.Sprintf("%s-%d", prefix, i), Pid: 1, SessionID: "parity",
				Command: "write-many", StartedAt: int64(i), State: storage.JobRunning, LogPath: "",
			})
			if err != nil {
				return fmt.Errorf("write %d: %w", i, err)
			}
			if sleepUs > 0 {
				time.Sleep(time.Duration(sleepUs) * time.Microsecond)
			}
		}
		fmt.Printf("ok writes=%d\n", count)
		return nil
	case "go-job-ops":
		text, err := jobOpsSummary()
		if err != nil {
			return err
		}
		_, err = io.WriteString(os.Stdout, text)
		return err
	case "go-wal-hold":
		if err := storage.InsertJob(storage.JobRecord{
			JobID: "go-committed-1", Pid: 11, SessionID: "wal", Command: "committed-1",
			StartedAt: 100, State: storage.JobRunning,
		}); err != nil {
			return err
		}
		if err := storage.InsertJob(storage.JobRecord{
			JobID: "go-committed-2", Pid: 12, SessionID: "wal", Command: "committed-2",
			StartedAt: 101, State: storage.JobRunning,
		}); err != nil {
			return err
		}
		db, err := sql.Open("sqlite", sqliteDSN(storage.DBPath()))
		if err != nil {
			return err
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if err := db.Ping(); err != nil {
			return err
		}
		if _, err := db.Exec("PRAGMA wal_autocheckpoint=0"); err != nil {
			return err
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO jobs (job_id, pid, session_id, command, workdir, started_at, ended_at, exit_code, signal, state, log_path) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			"go-uncommitted", 13, "wal", "uncommitted", nil, 102, nil, nil, nil, "running", ""); err != nil {
			return err
		}
		fmt.Println("READY")
		_, _ = io.ReadAll(os.Stdin)
		_ = tx.Rollback()
		return nil
	case "go-read-jobs-ro":
		db, err := sql.Open("sqlite", "file:"+storage.DBPath()+"?_pragma=busy_timeout(5000)")
		if err != nil {
			return err
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		rows, err := db.Query("SELECT job_id FROM jobs ORDER BY job_id")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			fmt.Println(id)
		}
		return rows.Err()
	case "go-verify-crash":
		tag := os.Getenv("PARITY_TAG")
		if _, err := storage.ListJobs(nil); err != nil {
			return fmt.Errorf("storage.ListJobs: %w", err)
		}
		db, err := sql.Open("sqlite", sqliteDSN(storage.DBPath()))
		if err != nil {
			return err
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if err := db.Ping(); err != nil {
			return err
		}
		var integrity string
		if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
			return fmt.Errorf("integrity_check: %w", err)
		}
		var committed int64
		if err := db.QueryRow("SELECT COUNT(*) FROM jobs WHERE job_id = ?", "committed-"+tag).Scan(&committed); err != nil {
			return err
		}
		var uncommitted int64
		if err := db.QueryRow("SELECT COUNT(*) FROM jobs WHERE job_id LIKE ?", "uncommitted-"+tag+"-%").Scan(&uncommitted); err != nil {
			return err
		}
		fmt.Printf("integrity=%s committed=%d uncommitted=%d\n", integrity, committed, uncommitted)
		return nil
	default:
		return fmt.Errorf("unknown helper mode %q", mode)
	}
}
