//go:build parityblood

package errorsparity

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

var knownTools = []string{
	"cave__read", "cave__bash", "cave__bash_start", "cave__bash_status",
	"cave__bash_stop", "cave__grep", "cave__find", "cave__ls", "cave__write",
	"cave__invalidate", "cave__edit", "cave__apply_patch", "cave__websearch",
	"cave__webfetch", "cave__compress", "cave__status", "cave__configure",
}

func setupGoToolErrors(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("CAVE_TOOLS_DATA_DIR", dir)
	t.Setenv("CAVE_TOOLS_ERROR_LOG", "")
	t.Setenv("CAVE_TOOLS_MODE", "")
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	runtime.SetKnownToolNames(knownTools)
	runtime.SetSubagentDetector(nil)
	runtime.ResetToolErrorStateForTests()
	goAutoFlushDisabledForTests = true
	t.Cleanup(func() {
		runtime.ResetToolErrorStateForTests()
		runtime.SetSubagentDetector(nil)
		goAutoFlushDisabledForTests = false
	})
}

func probeSetupReqs() []probeRequest {
	return []probeRequest{
		req("reset_tool_error_state_for_tests", nil),
		req("set_known_tool_names", map[string]any{"names": knownTools}),
		req("set_subagent_detector", map[string]any{"enabled": false}),
		req("set_auto_flush_disabled", map[string]any{"disabled": true}),
	}
}

type thrownSpec struct {
	name    string
	message string
}

type observeSpec struct {
	tool       string
	args       map[string]any
	schema     []string
	session    string
	startedAt  int64
	env        map[string]string
	resultText *string
	isError    bool
	resultMap  map[string]any
	thrown     *thrownSpec
	batchIndex *int64
}

func runGoObserve(t *testing.T, spec observeSpec) {
	t.Helper()
	opts := runtime.ObserveToolCallOptions{
		Tool:        spec.tool,
		Args:        spec.args,
		SchemaProps: spec.schema,
		SessionID:   spec.session,
		StartedAt:   spec.startedAt,
		Env:         spec.env,
		BatchIndex:  spec.batchIndex,
	}
	if spec.thrown != nil {
		opts.Thrown = &runtime.ThrownError{Name: spec.thrown.name, Message: spec.thrown.message}
	} else if spec.resultMap != nil {
		opts.Result = spec.resultMap
	} else if spec.resultText != nil {
		opts.Result = types.ToolResult{
			Content: []types.Content{types.Text(*spec.resultText)},
			IsError: spec.isError,
		}
	}
	runtime.ObserveToolCall(context.Background(), opts)
}

func probeObserveReq(spec observeSpec) probeRequest {
	args := map[string]any{
		"tool":         spec.tool,
		"args":         spec.args,
		"schema_props": spec.schema,
		"session_id":   spec.session,
		"started_at":   spec.startedAt,
		"env":          spec.env,
		"batch_index":  spec.batchIndex,
	}
	if spec.thrown != nil {
		args["thrown"] = map[string]any{"name": spec.thrown.name, "message": spec.thrown.message}
		args["result"] = nil
	} else if spec.resultMap != nil {
		args["result"] = spec.resultMap
	} else if spec.resultText != nil {
		args["result"] = map[string]any{
			"content": []any{map[string]any{"type": "text", "text": *spec.resultText}},
			"isError": spec.isError,
		}
	} else {
		args["result"] = nil
	}
	return req("observe_tool_call", args)
}

func strPtr(s string) *string { return &s }

func decodeRecords(t *testing.T, r probeReply) []runtime.ToolErrorRecord {
	t.Helper()
	var rows []runtime.ToolErrorRecord
	if err := json.Unmarshal(r.Result, &rows); err != nil {
		t.Fatalf("decode records: %v (%s)", err, string(r.Result))
	}
	return rows
}

func decodeCounts(t *testing.T, r probeReply) runtime.ToolErrorCounts {
	t.Helper()
	var c runtime.ToolErrorCounts
	if err := json.Unmarshal(r.Result, &c); err != nil {
		t.Fatalf("decode counts: %v (%s)", err, string(r.Result))
	}
	return c
}

func checkUUIDv4(t *testing.T, label, id string) {
	t.Helper()
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		t.Fatalf("%s: not a UUID: %q", label, id)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("%s: non-lowercase-hex UUID char: %q", label, id)
		}
	}
	if id[14] != '4' {
		t.Fatalf("%s: UUID version = %c, want 4 (%q)", label, id[14], id)
	}
	if !strings.ContainsRune("89ab", rune(id[19])) {
		t.Fatalf("%s: UUID variant = %c (%q)", label, id[19], id)
	}
}

func normalizeRecord(r runtime.ToolErrorRecord) runtime.ToolErrorRecord {
	r.ID = ""
	r.CreatedAt = 0
	r.ElapsedMs = 0
	return r
}

func assertRecordsParity(t *testing.T, label string, goRows, bloodRows []runtime.ToolErrorRecord) {
	t.Helper()
	if len(goRows) != len(bloodRows) {
		t.Fatalf("%s: row count blood=%d go=%d", label, len(bloodRows), len(goRows))
	}
	for i := range goRows {
		checkUUIDv4(t, fmt.Sprintf("%s go[%d]", label, i), goRows[i].ID)
		checkUUIDv4(t, fmt.Sprintf("%s blood[%d]", label, i), bloodRows[i].ID)
		if goRows[i].CreatedAt <= 0 || bloodRows[i].CreatedAt <= 0 {
			t.Fatalf("%s[%d]: createdAt not set", label, i)
		}
		if goRows[i].ElapsedMs < 0 || bloodRows[i].ElapsedMs < 0 {
			t.Fatalf("%s[%d]: negative elapsedMs", label, i)
		}
		g := normalizeRecord(goRows[i])
		b := normalizeRecord(bloodRows[i])
		if !reflect.DeepEqual(g, b) {
			gb, _ := json.Marshal(g)
			bb, _ := json.Marshal(b)
			t.Fatalf("%s row %d mismatch\nblood=%s\ngo=%s", label, i, bb, gb)
		}
	}
}

func assertCountsParity(t *testing.T, label string, goCounts, bloodCounts runtime.ToolErrorCounts) {
	t.Helper()
	if goCounts.Total != bloodCounts.Total ||
		!reflect.DeepEqual(goCounts.ByCode, bloodCounts.ByCode) ||
		!reflect.DeepEqual(goCounts.ByTool, bloodCounts.ByTool) {
		t.Fatalf("%s: counts blood=%+v go=%+v", label, bloodCounts, goCounts)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %o, want %o", path, got, want)
	}
}

func TestObserveToolCallSinkParity(t *testing.T) {
	goDir := t.TempDir()
	bloodDir := t.TempDir()
	setupGoToolErrors(t, goDir)
	started := time.Now().UnixMilli() - 5
	future := time.Now().UnixMilli() + 100000

	specs := []observeSpec{
		{
			tool: "cave__ls", args: map[string]any{"path": "/x"}, schema: []string{"path"},
			session: "test-session", startedAt: started,
			resultText: strPtr("Path not found or not a directory: /x"), isError: true,
		},
		{
			tool: "cave__ls", session: "test-session", startedAt: started,
			thrown: &thrownSpec{name: "Error", message: "Unknown tool: cave__nope"},
		},
		{
			tool: "cave__ls", args: map[string]any{"path": "/x"}, schema: []string{"path"},
			session: "test-session", startedAt: started,
			thrown: &thrownSpec{name: "", message: "null"},
		},
		{
			tool: "cave__ls", args: map[string]any{"path": "/ok"}, schema: []string{"path"},
			session: "test-session", startedAt: started,
			resultText: strPtr("ok"), isError: false,
		},
		{
			tool: "cave__edit", args: map[string]any{"file_path": "f", "edits": []any{map[string]any{}, map[string]any{}, map[string]any{}}},
			schema: []string{"file_path", "edits"}, session: "test-session", startedAt: started,
			resultText: strPtr("Error: edits[2]: old_string is not unique (2+ matches)."), isError: true,
		},
		{
			tool: "cave__ls", args: map[string]any{"path": "/y"}, schema: []string{"path"},
			session: "test-session", startedAt: started,
			env:        map[string]string{"CAVE_TOOLS_MODE": "enforce", "CAVE_TOOLS_ERROR_LOG": "1"},
			resultText: strPtr("Path not found"), isError: true,
		},
		{
			tool: "cave__ls", args: map[string]any{"path": "/y"}, schema: []string{"path"},
			session: "test-session", startedAt: started,
			env:        map[string]string{"CAVE_TOOLS_MODE": "weird"},
			resultText: strPtr("Path not found"), isError: true,
		},
		{
			tool: "cave__ls", args: map[string]any{"path": "/z", "bogus": "secret-value", "__hidden": 1},
			schema: []string{"path"}, session: "s-session", startedAt: started,
			resultText: strPtr("Path not found"), isError: true,
		},
		{
			tool: "cave__ls", args: map[string]any{"path": "/disabled"}, schema: []string{"path"},
			session: "test-session", startedAt: started,
			env:        map[string]string{"CAVE_TOOLS_ERROR_LOG": "0"},
			resultText: strPtr("Path not found"), isError: true,
		},
		{
			tool: "cave__ls", args: map[string]any{"path": "/future"}, schema: []string{"path"},
			session: "future-session", startedAt: future,
			resultText: strPtr("Path not found"), isError: true,
		},
		{
			tool: "cave__read", args: map[string]any{"file_path": "/a", "file_paths": []any{"/b", "/a"}},
			schema: []string{"file_path", "file_paths"}, session: "test-session", startedAt: started,
			resultText: strPtr("Error: not found"), isError: true,
		},
		{
			tool: "cave__edit", args: map[string]any{"file_path": "f"},
			schema: []string{"file_path"}, session: "test-session", startedAt: started,
			batchIndex: ptrI64(7),
			resultText: strPtr("Error: edits[2]: hash failed"), isError: true,
		},
		{
			tool: "cave__ls", session: "test-session", startedAt: started,
			thrown: &thrownSpec{name: "TypeError", message: "Cannot read properties of undefined (reading 'edits')"},
		},
		{
			tool: "cave__ls", args: map[string]any{"path": "/sub"}, schema: []string{"path"},
			session: "test-session", startedAt: started,
			resultMap: map[string]any{
				"content": []any{
					map[string]any{"type": "image", "data": "xx"},
					map[string]any{"type": "text", "text": "Path not found from map"},
				},
				"isError": true,
			},
		},
	}

	for _, sp := range specs {
		runGoObserve(t, sp)
	}
	runtime.FlushToolErrorQueue()
	goRows := runtime.ListToolErrors(50)
	goCounts := runtime.CountToolErrors()
	goDepth := runtime.ToolErrorQueueDepthForTests()

	reqs := probeSetupReqs()
	for _, sp := range specs {
		reqs = append(reqs, probeObserveReq(sp))
	}
	reqs = append(reqs,
		req("flush_tool_error_queue", nil),
		req("tool_error_queue_depth_for_tests", nil),
		req("list_tool_errors", map[string]any{"limit": 50}),
		req("count_tool_errors", nil),
		req("tool_errors_db_path", nil),
	)
	replies := runProbeLinesEnv(t, reqs, map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
	base := len(probeSetupReqs()) + len(specs)
	_ = mustBool(t, replies[base])
	bloodDepth := mustI64(t, replies[base+1])
	bloodRows := decodeRecords(t, replies[base+2])
	bloodCounts := decodeCounts(t, replies[base+3])
	bloodPath := mustStr(t, replies[base+4])

	if goDepth != 0 || bloodDepth != 0 {
		t.Fatalf("queue depth after flush go=%d blood=%d", goDepth, bloodDepth)
	}
	if len(goRows) != 12 || len(bloodRows) != 12 {
		t.Fatalf("rows go=%d blood=%d, want 12", len(goRows), len(bloodRows))
	}
	assertRecordsParity(t, "observe", goRows, bloodRows)
	assertCountsParity(t, "observe", goCounts, bloodCounts)
	if bloodPath != filepath.Join(bloodDir, "cave-tools.db") {
		t.Fatalf("blood db path = %q", bloodPath)
	}
	if runtime.ToolErrorsDBPath() != filepath.Join(goDir, "cave-tools.db") {
		t.Fatalf("go db path = %q", runtime.ToolErrorsDBPath())
	}
	for i := range goRows {
		if goRows[i].SessionHash == runtime.SessionHashFor("future-session") {
			if goRows[i].ElapsedMs != 0 || bloodRows[i].ElapsedMs != 0 {
				t.Fatalf("future start not clamped: go=%d blood=%d", goRows[i].ElapsedMs, bloodRows[i].ElapsedMs)
			}
		}
	}
	entries, err := os.ReadDir(bloodDir)
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("secret-value")
	for _, entry := range entries {
		path := filepath.Join(bloodDir, entry.Name())
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if bytes.Contains(data, secret) || bytes.Contains(data, []byte("bogus")) {
			t.Fatalf("secret leaked into %s", path)
		}
	}
}

func TestQueueBoundAndBoundedFlush(t *testing.T) {
	t.Run("queue cap 256", func(t *testing.T) {
		goDir := t.TempDir()
		bloodDir := t.TempDir()
		setupGoToolErrors(t, goDir)
		started := time.Now().UnixMilli()
		specs := make([]observeSpec, 300)
		for i := range specs {
			specs[i] = observeSpec{
				tool: "cave__ls", args: map[string]any{"path": fmt.Sprintf("/n%d", i)},
				schema: []string{"path"}, session: fmt.Sprintf("s-%03d", i), startedAt: started,
				resultText: strPtr("Path not found"), isError: true,
			}
		}
		for _, sp := range specs {
			runGoObserve(t, sp)
		}
		if depth := runtime.ToolErrorQueueDepthForTests(); depth != 256 {
			t.Fatalf("go depth = %d, want 256", depth)
		}
		runtime.FlushToolErrorQueue()
		goRows := runtime.ListToolErrors(500)
		goCounts := runtime.CountToolErrors()

		reqs := probeSetupReqs()
		for _, sp := range specs {
			reqs = append(reqs, probeObserveReq(sp))
		}
		reqs = append(reqs,
			req("tool_error_queue_depth_for_tests", nil),
			req("flush_tool_error_queue", nil),
			req("tool_error_queue_depth_for_tests", nil),
			req("list_tool_errors", map[string]any{"limit": 500}),
			req("count_tool_errors", nil),
		)
		replies := runProbeLinesEnv(t, reqs, map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
		base := len(probeSetupReqs()) + len(specs)
		depthBefore := mustI64(t, replies[base])
		_ = mustBool(t, replies[base+1])
		depthAfter := mustI64(t, replies[base+2])
		bloodRows := decodeRecords(t, replies[base+3])
		bloodCounts := decodeCounts(t, replies[base+4])
		if depthBefore != 256 || depthAfter != 0 {
			t.Fatalf("blood depth before=%d after=%d, want 256/0", depthBefore, depthAfter)
		}
		if len(goRows) != 256 || len(bloodRows) != 256 {
			t.Fatalf("rows go=%d blood=%d, want 256", len(goRows), len(bloodRows))
		}
		assertRecordsParity(t, "queue-cap", goRows, bloodRows)
		assertCountsParity(t, "queue-cap", goCounts, bloodCounts)
	})

	t.Run("bounded batches", func(t *testing.T) {
		goDir := t.TempDir()
		bloodDir := t.TempDir()
		setupGoToolErrors(t, goDir)
		started := time.Now().UnixMilli()
		specs := make([]observeSpec, 120)
		for i := range specs {
			specs[i] = observeSpec{
				tool: "cave__ls", args: map[string]any{"path": fmt.Sprintf("/b%d", i)},
				schema: []string{"path"}, session: fmt.Sprintf("b-%03d", i), startedAt: started,
				resultText: strPtr("Path not found"), isError: true,
			}
		}
		for _, sp := range specs {
			runGoObserve(t, sp)
		}
		runtime.FlushToolErrorQueue(1)
		goDepth1 := runtime.ToolErrorQueueDepthForTests()
		goTotal1 := runtime.CountToolErrors().Total
		runtime.FlushToolErrorQueue()
		goDepth2 := runtime.ToolErrorQueueDepthForTests()
		goTotal2 := runtime.CountToolErrors().Total
		goRows := runtime.ListToolErrors(500)

		reqs := probeSetupReqs()
		for _, sp := range specs {
			reqs = append(reqs, probeObserveReq(sp))
		}
		reqs = append(reqs,
			req("flush_tool_error_queue", map[string]any{"max_batches": 1}),
			req("tool_error_queue_depth_for_tests", nil),
			req("count_tool_errors", nil),
			req("flush_tool_error_queue", nil),
			req("tool_error_queue_depth_for_tests", nil),
			req("count_tool_errors", nil),
			req("list_tool_errors", map[string]any{"limit": 500}),
		)
		replies := runProbeLinesEnv(t, reqs, map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
		base := len(probeSetupReqs()) + len(specs)
		_ = mustBool(t, replies[base])
		bloodDepth1 := mustI64(t, replies[base+1])
		bloodCounts1 := decodeCounts(t, replies[base+2])
		_ = mustBool(t, replies[base+3])
		bloodDepth2 := mustI64(t, replies[base+4])
		bloodCounts2 := decodeCounts(t, replies[base+5])
		bloodRows := decodeRecords(t, replies[base+6])
		if goDepth1 != 70 || bloodDepth1 != 70 || goTotal1 != 50 || bloodCounts1.Total != 50 {
			t.Fatalf("after one batch go=(%d,%d) blood=(%d,%d)", goDepth1, goTotal1, bloodDepth1, bloodCounts1.Total)
		}
		if goDepth2 != 0 || bloodDepth2 != 0 || goTotal2 != 120 || bloodCounts2.Total != 120 {
			t.Fatalf("after drain go=(%d,%d) blood=(%d,%d)", goDepth2, goTotal2, bloodDepth2, bloodCounts2.Total)
		}
		assertRecordsParity(t, "bounded", goRows, bloodRows)
	})
}

func openSQLite(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("sql open: %v", err)
	}
	db.SetMaxOpenConns(1)
	return db
}

func TestPruneAndRetentionParity(t *testing.T) {
	t.Run("retention via flush", func(t *testing.T) {
		goDir := t.TempDir()
		bloodDir := t.TempDir()
		setupGoToolErrors(t, goDir)
		started := time.Now().UnixMilli()
		oldSpec := observeSpec{
			tool: "cave__ls", args: map[string]any{"path": "/old"}, schema: []string{"path"},
			session: "old", startedAt: started, resultText: strPtr("Path not found"), isError: true,
		}
		newSpec := observeSpec{
			tool: "cave__ls", args: map[string]any{"path": "/new"}, schema: []string{"path"},
			session: "new", startedAt: started, resultText: strPtr("Path not found"), isError: true,
		}
		runGoObserve(t, oldSpec)
		runtime.FlushToolErrorQueue()
		goDB := openSQLite(t, filepath.Join(goDir, "cave-tools.db"))
		oldStamp := time.Now().UnixMilli() - 8*24*60*60*1000
		if _, err := goDB.Exec("UPDATE tool_errors SET created_at = ?", oldStamp); err != nil {
			t.Fatalf("update go db: %v", err)
		}
		goDB.Close()
		runGoObserve(t, newSpec)
		runtime.FlushToolErrorQueue()
		goRows := runtime.ListToolErrors(10)
		if len(goRows) != 1 || goRows[0].SessionHash != runtime.SessionHashFor("new") {
			t.Fatalf("go rows after retention = %+v", goRows)
		}

		sess := startProbeSession(t, map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
		for _, r := range probeSetupReqs() {
			_ = sess.call(r.Fn, r.Args)
		}
		_ = sess.call("observe_tool_call", probeObserveReq(oldSpec).Args)
		_ = sess.call("flush_tool_error_queue", nil)
		bdb := openSQLite(t, filepath.Join(bloodDir, "cave-tools.db"))
		if _, err := bdb.Exec("UPDATE tool_errors SET created_at = ?", oldStamp); err != nil {
			t.Fatalf("update blood db: %v", err)
		}
		bdb.Close()
		_ = sess.call("observe_tool_call", probeObserveReq(newSpec).Args)
		_ = sess.call("flush_tool_error_queue", nil)
		bloodRows := decodeRecords(t, sess.call("list_tool_errors", map[string]any{"limit": 10}))
		if len(bloodRows) != 1 || bloodRows[0].SessionHash != runtime.SessionHashFor("new") {
			t.Fatalf("blood rows after retention = %+v", bloodRows)
		}
		assertRecordsParity(t, "retention", goRows, bloodRows)
	})

	t.Run("direct prune old rows", func(t *testing.T) {
		goDir := t.TempDir()
		bloodDir := t.TempDir()
		seedSchemas(t, goDir, bloodDir)
		now := time.Now().UnixMilli()
		goPath := filepath.Join(goDir, "cave-tools.db")
		bloodPath := filepath.Join(bloodDir, "cave-tools.db")
		for _, path := range []string{goPath, bloodPath} {
			db := openSQLite(t, path)
			if _, err := db.Exec("DELETE FROM tool_errors"); err != nil {
				t.Fatal(err)
			}
			for _, row := range []struct {
				id string
				at int64
			}{
				{"old1", now - 8*24*60*60*1000},
				{"old2", now - 30*24*60*60*1000},
				{"new1", now - 2000},
				{"new2", now - 1000},
			} {
				if _, err := db.Exec("INSERT INTO tool_errors (id, created_at, tool, outcome, reason_code, elapsed_ms, mode, agent, session_hash, arg_keys, arg_types) VALUES (?, ?, 'cave__ls', 'soft', 'unknown', 1, 'default', 'unknown', 'aaaa', '[]', '{}')", row.id, row.at); err != nil {
					t.Fatalf("insert %s: %v", row.id, err)
				}
			}
			db.Close()
		}
		goDB := openSQLite(t, goPath)
		if err := runtime.PruneToolErrors(goDB, now); err != nil {
			t.Fatalf("go prune: %v", err)
		}
		goDB.Close()
		goRows := runtime.ListToolErrors(10)
		if len(goRows) != 2 || goRows[0].ID != "new2" || goRows[1].ID != "new1" {
			t.Fatalf("go rows after prune = %+v", goRows)
		}
		replies := runProbeLinesEnv(t, []probeRequest{
			req("prune_tool_errors_path", map[string]any{"db_path": bloodPath, "now_millis": now}),
			req("list_tool_errors", map[string]any{"limit": 10}),
		}, map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
		if !mustBool(t, replies[0]) {
			t.Fatal("blood prune failed")
		}
		bloodRows := decodeRecords(t, replies[1])
		if len(bloodRows) != 2 || bloodRows[0].ID != "new2" || bloodRows[1].ID != "new1" {
			t.Fatalf("blood rows after prune = %+v", bloodRows)
		}
	})

	t.Run("row cap 5000", func(t *testing.T) {
		goDir := t.TempDir()
		bloodDir := t.TempDir()
		seedSchemas(t, goDir, bloodDir)
		now := time.Now().UnixMilli()
		goPath := filepath.Join(goDir, "cave-tools.db")
		bloodPath := filepath.Join(bloodDir, "cave-tools.db")
		for _, path := range []string{goPath, bloodPath} {
			seedBulkRows(t, path, now, 5005)
		}
		goDB := openSQLite(t, goPath)
		if err := runtime.PruneToolErrors(goDB, now); err != nil {
			t.Fatalf("go prune cap: %v", err)
		}
		goStats := queryBulkStats(t, goDB)
		goDB.Close()
		if goStats != [3]int64{5000, 1, 0} {
			t.Fatalf("go bulk stats = %v", goStats)
		}
		replies := runProbeLinesEnv(t, []probeRequest{
			req("prune_tool_errors_path", map[string]any{"db_path": bloodPath, "now_millis": now}),
		}, map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
		if !mustBool(t, replies[0]) {
			t.Fatal("blood prune cap failed")
		}
		bloodDB := openSQLite(t, bloodPath)
		bloodStats := queryBulkStats(t, bloodDB)
		bloodDB.Close()
		if bloodStats != goStats {
			t.Fatalf("bulk stats blood=%v go=%v", bloodStats, goStats)
		}
	})
}

func seedSchemas(t *testing.T, goDir, bloodDir string) {
	t.Helper()
	setupGoToolErrors(t, goDir)
	started := time.Now().UnixMilli()
	spec := observeSpec{
		tool: "cave__ls", args: map[string]any{"path": "/seed"}, schema: []string{"path"},
		session: "seed", startedAt: started, resultText: strPtr("Path not found"), isError: true,
	}
	runGoObserve(t, spec)
	runtime.FlushToolErrorQueue()
	replies := runProbeLinesEnv(t, append(probeSetupReqs(),
		probeObserveReq(spec),
		req("flush_tool_error_queue", nil),
	), map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
	_ = replies
}

func seedBulkRows(t *testing.T, path string, now int64, n int) {
	t.Helper()
	db := openSQLite(t, path)
	if _, err := db.Exec("DELETE FROM tool_errors"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare("INSERT INTO tool_errors (id, created_at, tool, outcome, reason_code, elapsed_ms, mode, agent, session_hash, arg_keys, arg_types) VALUES (?, ?, 'cave__ls', 'soft', 'unknown', 1, 'default', 'unknown', 'aaaa', '[]', '{}')")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if _, err := stmt.Exec(fmt.Sprintf("bulk-%d", i), now-int64(i)); err != nil {
			t.Fatalf("bulk insert %d: %v", i, err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	db.Close()
}

// queryBulkStats returns [count, has bulk-0, has bulk-5000].
func queryBulkStats(t *testing.T, db *sql.DB) [3]int64 {
	t.Helper()
	var stats [3]int64
	if err := db.QueryRow("SELECT COUNT(*) FROM tool_errors").Scan(&stats[0]); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM tool_errors WHERE id = 'bulk-0'").Scan(&stats[1]); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM tool_errors WHERE id = 'bulk-5000'").Scan(&stats[2]); err != nil {
		t.Fatal(err)
	}
	return stats
}

func TestOwnerOnlyAndSymlinkSafety(t *testing.T) {
	t.Run("owner only modes", func(t *testing.T) {
		goDir := filepath.Join(t.TempDir(), "data")
		bloodDir := filepath.Join(t.TempDir(), "data")
		os.MkdirAll(goDir, 0o755)
		os.MkdirAll(bloodDir, 0o755)
		os.Chmod(goDir, 0o755)
		os.Chmod(bloodDir, 0o755)
		setupGoToolErrors(t, goDir)
		started := time.Now().UnixMilli()
		spec := observeSpec{
			tool: "cave__ls", args: map[string]any{"path": "/perm"}, schema: []string{"path"},
			session: "perm", startedAt: started, resultText: strPtr("Path not found"), isError: true,
		}
		runGoObserve(t, spec)
		runtime.FlushToolErrorQueue()
		assertMode(t, goDir, 0o700)
		assertMode(t, filepath.Join(goDir, "cave-tools.db"), 0o600)

		replies := runProbeLinesEnv(t, append(probeSetupReqs(),
			probeObserveReq(spec),
			req("flush_tool_error_queue", nil),
			req("count_tool_errors", nil),
		), map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
		counts := decodeCounts(t, replies[len(replies)-1])
		if counts.Total != 1 {
			t.Fatalf("blood total = %d", counts.Total)
		}
		assertMode(t, bloodDir, 0o700)
		assertMode(t, filepath.Join(bloodDir, "cave-tools.db"), 0o600)
		for _, sidecar := range []string{"cave-tools.db-wal", "cave-tools.db-shm"} {
			p := filepath.Join(bloodDir, sidecar)
			if _, err := os.Stat(p); err == nil {
				assertMode(t, p, 0o600)
			}
		}
	})

	t.Run("symlink db refused", func(t *testing.T) {
		goDir := t.TempDir()
		bloodDir := t.TempDir()
		started := time.Now().UnixMilli()
		spec := observeSpec{
			tool: "cave__ls", args: map[string]any{"path": "/sym"}, schema: []string{"path"},
			session: "sym", startedAt: started, resultText: strPtr("Path not found"), isError: true,
		}
		// Go
		setupGoToolErrors(t, goDir)
		target := filepath.Join(goDir, "real-target.db")
		if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(goDir, "cave-tools.db")); err != nil {
			t.Fatal(err)
		}
		runGoObserve(t, spec)
		runtime.FlushToolErrorQueue()
		if got := runtime.CountToolErrors().Total; got != 0 {
			t.Fatalf("go total = %d, want 0", got)
		}
		if data, _ := os.ReadFile(target); string(data) != "x" {
			t.Fatalf("go target modified: %q", data)
		}
		// Blood
		target2 := filepath.Join(bloodDir, "real-target.db")
		if err := os.WriteFile(target2, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target2, filepath.Join(bloodDir, "cave-tools.db")); err != nil {
			t.Fatal(err)
		}
		replies := runProbeLinesEnv(t, append(probeSetupReqs(),
			probeObserveReq(spec),
			req("flush_tool_error_queue", nil),
			req("count_tool_errors", nil),
		), map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
		if counts := decodeCounts(t, replies[len(replies)-1]); counts.Total != 0 {
			t.Fatalf("blood total = %d, want 0", counts.Total)
		}
		if data, _ := os.ReadFile(target2); string(data) != "x" {
			t.Fatalf("blood target modified: %q", data)
		}
	})

	t.Run("dangling symlink target never created", func(t *testing.T) {
		goDir := t.TempDir()
		bloodDir := t.TempDir()
		started := time.Now().UnixMilli()
		spec := observeSpec{
			tool: "cave__ls", args: map[string]any{"path": "/dangle"}, schema: []string{"path"},
			session: "dangle", startedAt: started, resultText: strPtr("Path not found"), isError: true,
		}
		setupGoToolErrors(t, goDir)
		goGhost := filepath.Join(goDir, "no-such-target.db")
		if err := os.Symlink(goGhost, filepath.Join(goDir, "cave-tools.db")); err != nil {
			t.Fatal(err)
		}
		runGoObserve(t, spec)
		runtime.FlushToolErrorQueue()
		if _, err := os.Stat(goGhost); !os.IsNotExist(err) {
			t.Fatalf("go dangling target created: %v", err)
		}
		if got := runtime.CountToolErrors().Total; got != 0 {
			t.Fatalf("go total = %d", got)
		}

		bloodGhost := filepath.Join(bloodDir, "no-such-target.db")
		if err := os.Symlink(bloodGhost, filepath.Join(bloodDir, "cave-tools.db")); err != nil {
			t.Fatal(err)
		}
		replies := runProbeLinesEnv(t, append(probeSetupReqs(),
			probeObserveReq(spec),
			req("flush_tool_error_queue", nil),
			req("count_tool_errors", nil),
		), map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
		if counts := decodeCounts(t, replies[len(replies)-1]); counts.Total != 0 {
			t.Fatalf("blood total = %d", counts.Total)
		}
		if _, err := os.Stat(bloodGhost); !os.IsNotExist(err) {
			t.Fatalf("blood dangling target created: %v", err)
		}
	})
}

func TestLockedStoreDefers(t *testing.T) {
	goDir := t.TempDir()
	bloodDir := t.TempDir()
	setupGoToolErrors(t, goDir)
	started := time.Now().UnixMilli()
	spec := observeSpec{
		tool: "cave__ls", args: map[string]any{"path": "/locked"}, schema: []string{"path"},
		session: "locked", startedAt: started, resultText: strPtr("Path not found"), isError: true,
	}
	goPath := filepath.Join(goDir, "cave-tools.db")
	goLock := openSQLite(t, goPath)
	if _, err := goLock.Exec("BEGIN EXCLUSIVE"); err != nil {
		t.Fatalf("go lock: %v", err)
	}
	start := time.Now()
	runGoObserve(t, spec)
	runtime.FlushToolErrorQueue()
	goElapsed := time.Since(start)
	goDepth := runtime.ToolErrorQueueDepthForTests()
	if goElapsed > 2*time.Second {
		t.Fatalf("go flush blocked for %v", goElapsed)
	}
	if goDepth != 1 {
		t.Fatalf("go deferred depth = %d, want 1", goDepth)
	}
	if _, err := goLock.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	goLock.Close()
	runtime.FlushToolErrorQueue()
	goRows := runtime.ListToolErrors(10)
	if len(goRows) != 1 {
		t.Fatalf("go rows after unlock = %d", len(goRows))
	}

	bloodPath := filepath.Join(bloodDir, "cave-tools.db")
	bloodLock := openSQLite(t, bloodPath)
	if _, err := bloodLock.Exec("BEGIN EXCLUSIVE"); err != nil {
		t.Fatalf("blood lock: %v", err)
	}
	sess := startProbeSession(t, map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
	for _, r := range probeSetupReqs() {
		_ = sess.call(r.Fn, r.Args)
	}
	startB := time.Now()
	_ = sess.call("observe_tool_call", probeObserveReq(spec).Args)
	_ = sess.call("flush_tool_error_queue", nil)
	bloodElapsed := time.Since(startB)
	bloodDepth := mustI64(t, sess.call("tool_error_queue_depth_for_tests", nil))
	if bloodElapsed > 2*time.Second {
		t.Fatalf("blood flush blocked for %v", bloodElapsed)
	}
	if bloodDepth != 1 {
		t.Fatalf("blood deferred depth = %d, want 1", bloodDepth)
	}
	if _, err := bloodLock.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	bloodLock.Close()
	_ = sess.call("flush_tool_error_queue", nil)
	bloodRows := decodeRecords(t, sess.call("list_tool_errors", map[string]any{"limit": 10}))
	if len(bloodRows) != 1 {
		t.Fatalf("blood rows after unlock = %d", len(bloodRows))
	}
	assertRecordsParity(t, "locked", goRows, bloodRows)
}

func TestNoCrossDirContamination(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	bloodA := t.TempDir()
	bloodB := t.TempDir()
	started := time.Now().UnixMilli()
	specA := observeSpec{
		tool: "cave__ls", args: map[string]any{"path": "/a"}, schema: []string{"path"},
		session: "a", startedAt: started, resultText: strPtr("Path not found"), isError: true,
	}
	specB := observeSpec{
		tool: "cave__ls", args: map[string]any{"path": "/b"}, schema: []string{"path"},
		session: "b", startedAt: started, resultText: strPtr("Path not found"), isError: true,
	}
	setupGoToolErrors(t, dirA)
	runGoObserve(t, specA)
	t.Setenv("CAVE_TOOLS_DATA_DIR", dirB)
	runGoObserve(t, specB)
	runtime.FlushToolErrorQueue()
	t.Setenv("CAVE_TOOLS_DATA_DIR", dirA)
	goRowsA := runtime.ListToolErrors(10)
	goCountA := runtime.CountToolErrors()
	t.Setenv("CAVE_TOOLS_DATA_DIR", dirB)
	goRowsB := runtime.ListToolErrors(10)
	goCountB := runtime.CountToolErrors()
	if len(goRowsA) != 1 || len(goRowsB) != 1 {
		t.Fatalf("go rows A=%d B=%d", len(goRowsA), len(goRowsB))
	}

	sess := startProbeSession(t, map[string]string{"CAVE_TOOLS_DATA_DIR": bloodA})
	for _, r := range probeSetupReqs() {
		_ = sess.call(r.Fn, r.Args)
	}
	_ = sess.call("observe_tool_call", probeObserveReq(specA).Args)
	_ = sess.call("set_env", map[string]any{"env": map[string]any{"CAVE_TOOLS_DATA_DIR": bloodB}})
	_ = sess.call("observe_tool_call", probeObserveReq(specB).Args)
	_ = sess.call("flush_tool_error_queue", nil)
	_ = sess.call("set_env", map[string]any{"env": map[string]any{"CAVE_TOOLS_DATA_DIR": bloodA}})
	bloodRowsA := decodeRecords(t, sess.call("list_tool_errors", map[string]any{"limit": 10}))
	bloodCountA := decodeCounts(t, sess.call("count_tool_errors", nil))
	_ = sess.call("set_env", map[string]any{"env": map[string]any{"CAVE_TOOLS_DATA_DIR": bloodB}})
	bloodRowsB := decodeRecords(t, sess.call("list_tool_errors", map[string]any{"limit": 10}))
	bloodCountB := decodeCounts(t, sess.call("count_tool_errors", nil))
	if len(bloodRowsA) != 1 || len(bloodRowsB) != 1 {
		t.Fatalf("blood rows A=%d B=%d", len(bloodRowsA), len(bloodRowsB))
	}
	assertRecordsParity(t, "dirA", goRowsA, bloodRowsA)
	assertRecordsParity(t, "dirB", goRowsB, bloodRowsB)
	assertCountsParity(t, "dirA", goCountA, bloodCountA)
	assertCountsParity(t, "dirB", goCountB, bloodCountB)
}

func TestSubagentAgentHintParity(t *testing.T) {
	goDir := t.TempDir()
	bloodDir := t.TempDir()
	setupGoToolErrors(t, goDir)
	started := time.Now().UnixMilli()
	specA := observeSpec{
		tool: "cave__ls", args: map[string]any{"path": "/agent-a"}, schema: []string{"path"},
		session: "agent-a", startedAt: started, resultText: strPtr("Path not found"), isError: true,
	}
	specB := observeSpec{
		tool: "cave__ls", args: map[string]any{"path": "/agent-b"}, schema: []string{"path"},
		session: "agent-b", startedAt: started, resultText: strPtr("Path not found"), isError: true,
	}
	runtime.SetSubagentDetector(func(context.Context) bool { return true })
	runGoObserve(t, specA)
	runtime.SetSubagentDetector(nil)
	runGoObserve(t, specB)
	runtime.FlushToolErrorQueue()
	goRows := runtime.ListToolErrors(10)
	if len(goRows) != 2 || goRows[0].Agent != "unknown" || goRows[1].Agent != "subagent" {
		t.Fatalf("go agent rows = %+v", goRows)
	}

	reqs := probeSetupReqs()
	reqs = append(reqs,
		req("set_subagent_detector", map[string]any{"enabled": true}),
		probeObserveReq(specA),
		req("set_subagent_detector", map[string]any{"enabled": false}),
		probeObserveReq(specB),
		req("flush_tool_error_queue", nil),
		req("list_tool_errors", map[string]any{"limit": 10}),
	)
	replies := runProbeLinesEnv(t, reqs, map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
	bloodRows := decodeRecords(t, replies[len(replies)-1])
	if len(bloodRows) != 2 || bloodRows[0].Agent != "unknown" || bloodRows[1].Agent != "subagent" {
		t.Fatalf("blood agent rows = %+v", bloodRows)
	}
	assertRecordsParity(t, "subagent", goRows, bloodRows)
}

func TestListToolErrorsLimits(t *testing.T) {
	goDir := t.TempDir()
	bloodDir := t.TempDir()
	setupGoToolErrors(t, goDir)
	started := time.Now().UnixMilli()
	if rows := runtime.ListToolErrors(); len(rows) != 0 {
		t.Fatalf("go empty list = %d", len(rows))
	}
	if counts := runtime.CountToolErrors(); counts.Total != 0 || len(counts.ByCode) != 0 || len(counts.ByTool) != 0 {
		t.Fatalf("go empty counts = %+v", counts)
	}
	specs := make([]observeSpec, 3)
	for i := range specs {
		specs[i] = observeSpec{
			tool: "cave__ls", args: map[string]any{"path": fmt.Sprintf("/lim%d", i)}, schema: []string{"path"},
			session: fmt.Sprintf("lim-%d", i), startedAt: started, resultText: strPtr("Path not found"), isError: true,
		}
		runGoObserve(t, specs[i])
	}
	runtime.FlushToolErrorQueue()
	type limitCase struct {
		provided bool
		value    int
	}
	limits := []limitCase{{false, 0}, {true, 0}, {true, -5}, {true, 1}, {true, 2}, {true, 500}, {true, 600}, {true, 20}}
	reqs := probeSetupReqs()
	reqs = append(reqs,
		req("list_tool_errors", nil),
		req("count_tool_errors", nil),
	)
	for _, sp := range specs {
		reqs = append(reqs, probeObserveReq(sp))
	}
	reqs = append(reqs, req("flush_tool_error_queue", nil))
	for _, lim := range limits {
		if lim.provided {
			reqs = append(reqs, req("list_tool_errors", map[string]any{"limit": lim.value}))
		} else {
			reqs = append(reqs, req("list_tool_errors", nil))
		}
	}
	replies := runProbeLinesEnv(t, reqs, map[string]string{"CAVE_TOOLS_DATA_DIR": bloodDir})
	base := len(probeSetupReqs())
	emptyRows := decodeRecords(t, replies[base])
	if len(emptyRows) != 0 {
		t.Fatalf("blood empty list = %d", len(emptyRows))
	}
	emptyCounts := decodeCounts(t, replies[base+1])
	if emptyCounts.Total != 0 || len(emptyCounts.ByCode) != 0 || len(emptyCounts.ByTool) != 0 {
		t.Fatalf("blood empty counts = %+v", emptyCounts)
	}
	listBase := base + 2 + len(specs) + 1
	for i, lim := range limits {
		var goRows []runtime.ToolErrorRecord
		if lim.provided {
			goRows = runtime.ListToolErrors(lim.value)
		} else {
			goRows = runtime.ListToolErrors()
		}
		bloodRows := decodeRecords(t, replies[listBase+i])
		if len(goRows) != len(bloodRows) {
			t.Fatalf("limit %+v: blood=%d go=%d", lim, len(bloodRows), len(goRows))
		}
		assertRecordsParity(t, fmt.Sprintf("limit-%d-%d", i, lim.value), goRows, bloodRows)
	}
}
