//go:build parityblood

package daemonparity

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
	"github.com/groobybugs/cave-tools/go/internal/tools/bash"
	"github.com/groobybugs/cave-tools/go/internal/tools/grep"
	"github.com/groobybugs/cave-tools/go/internal/tools/read"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

func realToolDefs() []types.ToolDefinition {
	return []types.ToolDefinition{read.Tool, bash.Tool, grep.Tool}
}

func realToolCall(ctx context.Context, tool string, args map[string]any, call *runtime.CallContext) (types.ToolResult, error) {
	td, ok := map[string]types.ToolDefinition{
		"cave__read": read.Tool,
		"cave__bash": bash.Tool,
		"cave__grep": grep.Tool,
	}[tool]
	if !ok || td.Handler == nil {
		return types.ToolResult{}, fmt.Errorf("Unknown tool: %s", tool)
	}
	return td.Handler(ctx, args)
}

func runDBSeedRole() {
	dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
	livePid, _ := strconv.ParseInt(os.Getenv("SEED_LIVE_PID"), 10, 64)
	if dataDir == "" || livePid <= 0 {
		fmt.Fprintln(os.Stderr, "db_seed missing env")
		os.Exit(2)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir data:", err)
		os.Exit(2)
	}
	if _, err := storage.ListSessionStats(true); err != nil {
		fmt.Fprintln(os.Stderr, "init schema:", err)
		os.Exit(2)
	}
	db, err := sql.Open("sqlite", storage.DBPath())
	if err != nil {
		fmt.Fprintln(os.Stderr, "sql open:", err)
		os.Exit(2)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA busy_timeout = 10000"); err != nil {
		fmt.Fprintln(os.Stderr, "pragma:", err)
		os.Exit(2)
	}
	now := time.Now().UnixMilli()
	cols := "pid, session_start, updated_at, ended_at, cache_hits, cache_misses, files_tracked, total_calls, raw_chars, compressed_chars, compression_saved_chars, dedup_saved_chars, saved_chars, rtk_rewrites, rtk_already_wrapped, rtk_passthrough, total_bounces, total_wasted_chars, budgets_json"
	ins := fmt.Sprintf("INSERT INTO sessions (%s) VALUES (?, ?, ?, NULL, 0, 0, 0, ?, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, '{}')", cols)
	if _, err := db.Exec(ins, int64(99999991), now-3600000, now-3600000, 3); err != nil {
		fmt.Fprintln(os.Stderr, "seed dead session:", err)
		os.Exit(2)
	}
	if _, err := db.Exec(ins, livePid, now-1800000, now-1800000, 1); err != nil {
		fmt.Fprintln(os.Stderr, "seed live session:", err)
		os.Exit(2)
	}

	// Jobs: one old completed job (older than 24h cutoff, non-running state), one recent job.
	wd := dataDir
	endedOld := now - 48*3600*1000
	code0 := int64(0)
	oldLog := filepath.Join(dataDir, "jobs", "seed-old.log")
	oldRes := runtime.ResultPathFor("seed-old-job")
	oldJob := storage.JobRecord{
		JobID: "seed-old-job", Pid: 99999992, SessionID: "seed", Command: "echo old", Workdir: &wd,
		StartedAt: now - 48*3600*1000, EndedAt: &endedOld, ExitCode: &code0, State: storage.JobState("completed"), LogPath: oldLog,
	}
	if err := storage.InsertJob(oldJob); err != nil {
		fmt.Fprintln(os.Stderr, "insert old job:", err)
		os.Exit(2)
	}
	_ = os.MkdirAll(filepath.Dir(oldLog), 0o700)
	_ = os.MkdirAll(filepath.Dir(oldRes), 0o700)
	_ = os.WriteFile(oldLog, []byte("old log content\n"), 0o600)
	_ = os.WriteFile(oldRes, []byte("old result content\n"), 0o600)

	newLog := filepath.Join(dataDir, "jobs", "seed-new.log")
	newRes := runtime.ResultPathFor("seed-new-job")
	newJob := storage.JobRecord{
		JobID: "seed-new-job", Pid: livePid, SessionID: "seed", Command: "echo new", Workdir: &wd,
		StartedAt: now, ExitCode: &code0, State: storage.JobState("completed"), LogPath: newLog,
	}
	if err := storage.InsertJob(newJob); err != nil {
		fmt.Fprintln(os.Stderr, "insert new job:", err)
		os.Exit(2)
	}
	_ = os.WriteFile(newLog, []byte("new log content\n"), 0o600)
	_ = os.WriteFile(newRes, []byte("new result content\n"), 0o600)

	// Archives via real compression.StoreArchive; make one older than 24h in archive_meta.
	oldID, oldContentPath, err := compression.StoreArchive("seed-old-archive-body-abcdef0123456789", "seed-old-cmd")
	if err != nil {
		fmt.Fprintln(os.Stderr, "store old archive:", err)
		os.Exit(2)
	}
	if _, err := db.Exec("UPDATE archive_meta SET created_at = ? WHERE id = ?", now-48*3600*1000, oldID); err != nil {
		fmt.Fprintln(os.Stderr, "age old archive:", err)
		os.Exit(2)
	}
	newAID, newContentPath, err := compression.StoreArchive("seed-new-archive-body-9876543210zyxwv", "seed-new-cmd")
	if err != nil {
		fmt.Fprintln(os.Stderr, "store new archive:", err)
		os.Exit(2)
	}

	paths := []string{oldLog, oldRes, newLog, newRes, oldContentPath, newContentPath}
	relPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		relPaths = append(relPaths, strings.ReplaceAll(p, dataDir, "<DATA>"))
	}
	manifest := map[string]any{
		"oldID": oldID, "newID": newAID, "paths": relPaths,
	}
	mb, _ := json.Marshal(manifest)
	_ = os.WriteFile(filepath.Join(dataDir, "seed_manifest.json"), mb, 0o600)
	fmt.Println("ok")
}

var dbTimeCols = map[string]bool{
	"session_start": true, "updated_at": true, "started_at": true, "ended_at": true, "created_at": true,
}

var allTables = []string{"sessions", "tool_stats", "bounce_stats", "jobs", "archive_meta"}

func dumpTablesNorm(dataDir string, tables []string) (string, error) {
	dbPath := filepath.Join(dataDir, "cave-tools.db")
	if _, err := os.Stat(dbPath); err != nil {
		return "", err
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return "", err
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA busy_timeout = 10000"); err != nil {
		return "", err
	}
	var sections []string
	for _, tbl := range tables {
		rows, err := db.Query("SELECT * FROM " + tbl)
		if err != nil {
			return "", err
		}
		cols, err := rows.Columns()
		if err != nil {
			rows.Close()
			return "", err
		}
		var lines []string
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return "", err
			}
			parts := make([]string, len(cols))
			for i, c := range cols {
				v := vals[i]
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				var s string
				if v == nil {
					s = "NULL"
				} else if dbTimeCols[c] {
					s = "TS"
				} else if c == "budgets_json" {
					bs, _ := v.(string)
					s = canonicalJSON([]byte(bs))
				} else {
					s = fmt.Sprintf("%v", v)
					s = strings.ReplaceAll(s, dataDir, "<DATA>")
				}
				parts[i] = c + "=" + s
			}
			lines = append(lines, strings.Join(parts, "|"))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return "", err
		}
		sort.Strings(lines)
		sections = append(sections, tbl+"{"+strings.Join(lines, "\n")+"}")
	}
	return strings.Join(sections, "\n"), nil
}

func queryIntSingle(dataDir, q string, args ...any) (int64, error) {
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "cave-tools.db"))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	_ = db.QueryRow("PRAGMA busy_timeout = 5000").Err()
	var out int64
	err = db.QueryRow(q, args...).Scan(&out)
	return out, err
}

func artifactPresenceMap(dataDir string) map[string]bool {
	raw, err := os.ReadFile(filepath.Join(dataDir, "seed_manifest.json"))
	if err != nil {
		return nil
	}
	var m struct {
		Paths []string `json:"paths"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	out := map[string]bool{}
	for _, rel := range m.Paths {
		p := strings.ReplaceAll(rel, "<DATA>", dataDir)
		_, err := os.Stat(p)
		out[rel] = err == nil
	}
	return out
}
