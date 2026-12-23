//go:build parityblood

package errorsparity

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

var benchSink uint64

func makeBenchText(op string, size int) string {
	repeatTo := func(unit string, want int) string {
		if want <= 0 {
			return ""
		}
		n := want / len(unit)
		out := strings.Repeat(unit, n)
		if len(out) < want {
			out += strings.Repeat("x", want-len(out))
		}
		return out[:want]
	}
	switch op {
	case "parse_batch_index":
		prefix := "Error: edits[12]: "
		if size <= len(prefix) {
			return strings.Repeat("x", size)
		}
		return strings.Repeat(" ", size-len(prefix)) + prefix
	case "classify_soft_reason_code", "classify_thrown_reason_code", "is_tool_error_logging_enabled":
		suffix := "not found"
		if size <= len(suffix) {
			return strings.Repeat("x", size)
		}
		return strings.Repeat("x", size-len(suffix)) + suffix
	case "orca_redact_secrets":
		return repeatTo("Authorization: Bearer supersecret123456 ", size)
	case "strip_job_log_header":
		prefix := "# cave-job bench\n# command: x\n# started: now\n\n"
		if size <= len(prefix) {
			return prefix[:size]
		}
		return prefix + repeatTo("line body\n", size-len(prefix))
	case "read_orca_tail", "build_orca_notification_body", "notify_orca_job_done":
		return repeatTo("log line with some content\n", size)
	default:
		return repeatTo("abcdefghij", size)
	}
}

func benchIters(op string, size int) uint64 {
	if op == "notify_orca_job_done" {
		return 1
	}
	switch op {
	case "list_tool_errors", "count_tool_errors", "prune_tool_errors", "flush_tool_error_queue",
		"reset_tool_error_state_for_tests", "set_auto_flush_disabled_for_tests", "tool_error_queue_depth_for_tests":
		if size >= 5*1024*1024 {
			return 2
		}
		return 5
	}
	if size <= 1024 {
		return 100
	}
	if size <= 100*1024 {
		return 10
	}
	return 2
}

func benchTrials(op string, size int) int {
	if op == "notify_orca_job_done" {
		return 1
	}
	if size <= 1024 {
		return 2
	}
	return 1
}

func setupGoBenchRow(t *testing.T) {
	t.Helper()
	goAutoFlushDisabledForTests = true
	rt.ResetToolErrorStateForTests()
	rt.SetKnownToolNames(knownTools)
	rt.ObserveToolCall(context.Background(), rt.ObserveToolCallOptions{
		Tool: "cave__ls", Args: map[string]any{"path": "/bench"}, SchemaProps: []string{"path"},
		SessionID: "bench", StartedAt: time.Now().UnixMilli(),
		Result: types.ToolResult{Content: []types.Content{types.Text("Path not found")}, IsError: true},
	})
	rt.FlushToolErrorQueue()
}

func benchGoOnce(op, text, logPath string, db *sql.DB, now int64) uint64 {
	switch op {
	case "set_known_tool_names":
		rt.SetKnownToolNames([]string{text})
		return 1
	case "sanitize_tool_name":
		return uint64(len(rt.SanitizeToolName(text)))
	case "sanitize_mode":
		return uint64(len(rt.SanitizeMode(text)))
	case "is_tool_error_logging_enabled":
		env := map[string]string{"CAVE_TOOLS_ERROR_LOG": text}
		if rt.IsToolErrorLoggingEnabled(env) {
			return 1
		}
		return 0
	case "parse_batch_index":
		if v := rt.ParseBatchIndex(text); v != nil {
			return uint64(*v)
		}
		return 0
	case "classify_soft_reason_code":
		return uint64(len(rt.ClassifySoftReasonCode("cave__edit", text)))
	case "normalize_thrown_kind":
		return uint64(len(rt.NormalizeThrownKind(text)))
	case "classify_thrown_reason_code":
		return uint64(len(rt.ClassifyThrownReasonCode("cave__edit", "Error", text)))
	case "summarize_args":
		lines := strings.Split(text, "\n")
		key := ""
		if len(lines) > 0 {
			key = lines[0]
		}
		summary := rt.SummarizeArgs(map[string]any{key: "v"}, lines)
		return uint64(summary.Count) + uint64(len(summary.Keys))
	case "derive_operation":
		v := rt.DeriveOperation("cave__edit", map[string]any{"file_path": text})
		if v != nil {
			return uint64(len(*v))
		}
		return 0
	case "session_hash_for":
		return uint64(len(rt.SessionHashFor(text)))
	case "file_hash_for":
		v := rt.FileHashFor(map[string]any{"file_path": text})
		if v != nil {
			return uint64(len(*v))
		}
		return 0
	case "set_subagent_detector":
		rt.SetSubagentDetector(func(context.Context) bool { return false })
		return 1
	case "to_valid_utf8":
		return uint64(len(strings.ToValidUTF8(text, "\uFFFD")))
	case "first_text":
		result := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": true}
		return uint64(len(goFirstText(result)))
	case "tool_errors_db_path":
		return uint64(len(rt.ToolErrorsDBPath()))
	case "tool_result_is_error":
		result := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": true}
		if goResultIsErrorObject(result) {
			return 1
		}
		return 0
	case "prune_tool_errors":
		if err := rt.PruneToolErrors(db, now); err != nil {
			return 0
		}
		return 1
	case "flush_tool_error_queue":
		rt.FlushToolErrorQueue(1)
		return 1
	case "observe_tool_call":
		result := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": true}
		rt.ObserveToolCall(context.Background(), rt.ObserveToolCallOptions{
			Tool: "cave__ls", Args: map[string]any{"file_path": text}, SchemaProps: []string{"path"},
			SessionID: "bench", StartedAt: time.Now().UnixMilli(), Result: result,
		})
		return 1
	case "list_tool_errors":
		return uint64(len(rt.ListToolErrors(20)))
	case "count_tool_errors":
		return uint64(rt.CountToolErrors().Total)
	case "reset_tool_error_state_for_tests":
		rt.ResetToolErrorStateForTests()
		return 1
	case "tool_error_queue_depth_for_tests":
		return uint64(rt.ToolErrorQueueDepthForTests())
	case "set_auto_flush_disabled_for_tests":
		goAutoFlushDisabledForTests = true
		return 1
	case "orca_redact_secrets":
		return uint64(len(goOrcaRedactSecrets(text)))
	case "orca_notify_enabled":
		if goOrcaNotifyEnabled() {
			return 1
		}
		return 0
	case "orca_job_succeeded":
		if goOrcaJobSucceeded(ptrI64(0), nil) {
			return 1
		}
		return 0
	case "orca_output_mode":
		return uint64(len(goOrcaOutputMode()))
	case "valid_orca_terminal_handle":
		if goValidOrcaTerminalHandle(text) {
			return 1
		}
		return 0
	case "allowlisted_orca_command":
		return uint64(len(goAllowlistedOrcaCommand(text)))
	case "orca_truncation_hint":
		return uint64(len(goOrcaTruncationHint(text)))
	case "strip_job_log_header":
		lines := strings.Split(text, "\n")
		return uint64(len(goStripJobLogHeader(lines)))
	case "scrub_orca_paths":
		return uint64(len(goScrubOrcaPaths(text, logPath)))
	case "truncate_orca_runes":
		out, cut := goTruncateOrcaRunes(text, 240)
		if cut {
			return uint64(len(out)) + 1
		}
		return uint64(len(out))
	case "read_orca_tail":
		out, cut := goReadOrcaTail(logPath)
		if cut {
			return uint64(len(out)) + 1
		}
		return uint64(len(out))
	case "build_orca_notification_body":
		return uint64(len(goBuildOrcaNotificationBody("job-bench", logPath, ptrI64(0), nil)))
	case "notify_orca_job_done":
		goNotifyOrcaJobDone("job-bench", logPath, ptrI64(0), nil)
		return 1
	}
	panic("unknown bench op " + op)
}

func measureGoBench(fn func() uint64, minDur time.Duration) float64 {
	benchSink += fn()
	n := 1
	for {
		start := time.Now()
		var sum uint64
		for i := 0; i < n; i++ {
			sum += fn()
		}
		elapsed := time.Since(start)
		benchSink += sum
		if elapsed >= minDur || n >= 50_000_000 {
			return float64(elapsed.Nanoseconds()) / float64(n)
		}
		next := n * 2
		if elapsed > 0 {
			est := int(float64(n) * (float64(minDur) / float64(elapsed)))
			if est > next {
				next = est
			}
		}
		if next > 50_000_000 {
			next = 50_000_000
		}
		if next <= n {
			next = n + 1
		}
		n = next
	}
}

type benchReply struct {
	NS       uint64 `json:"ns"`
	Iters    uint64 `json:"iters"`
	Checksum uint64 `json:"checksum"`
}

func measureBloodBench(t *testing.T, op, text, logPath string, env map[string]string, iters uint64, trials int) float64 {
	t.Helper()
	best := -1.0
	for trial := 0; trial < trials; trial++ {
		r := runProbeLinesEnv(t, []probeRequest{req("bench", map[string]any{
			"op": op, "text": text, "log_path": logPath, "iters": iters,
		})}, env)[0]
		var br benchReply
		if err := json.Unmarshal(r.Result, &br); err != nil {
			t.Fatalf("decode bench reply: %v (%s)", err, string(r.Result))
		}
		if br.Iters != iters {
			t.Fatalf("bench %s: probe iters=%d want %d", op, br.Iters, iters)
		}
		nsOp := float64(br.NS) / float64(iters)
		if best < 0 || nsOp < best {
			best = nsOp
		}
	}
	return best
}

func TestBenchmarkComparison(t *testing.T) {
	ops := []string{
		"set_known_tool_names", "sanitize_tool_name", "sanitize_mode", "is_tool_error_logging_enabled",
		"parse_batch_index", "classify_soft_reason_code", "normalize_thrown_kind", "classify_thrown_reason_code",
		"summarize_args", "derive_operation", "session_hash_for", "file_hash_for", "set_subagent_detector",
		"to_valid_utf8", "first_text", "tool_errors_db_path", "tool_result_is_error",
		"prune_tool_errors", "flush_tool_error_queue", "observe_tool_call", "list_tool_errors",
		"count_tool_errors", "reset_tool_error_state_for_tests", "tool_error_queue_depth_for_tests",
		"set_auto_flush_disabled_for_tests",
		"orca_redact_secrets", "orca_notify_enabled", "orca_job_succeeded", "orca_output_mode",
		"valid_orca_terminal_handle", "allowlisted_orca_command", "orca_truncation_hint", "strip_job_log_header",
		"scrub_orca_paths", "truncate_orca_runes", "read_orca_tail", "build_orca_notification_body",
		"notify_orca_job_done",
	}
	sizes := []struct {
		label  string
		target int
	}{
		{"1KB", 1024},
		{"100KB", 102400},
		{"5MB", 5 * 1024 * 1024},
	}
	for _, op := range ops {
		for _, sz := range sizes {
			func() {
				dataDir := isolateEnv(t)
				root := filepath.Dir(dataDir)
				extraEnv := map[string]string{
					"CAVE_TOOLS_DATA_DIR":          dataDir,
					"CAVE_TOOLS_ORCA_NOTIFY":       "1",
					"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "all",
					"CAVE_TOOLS_JOB_NOTIFY":        "",
					"CAVE_TOOLS_JOB_NOTIFY_MODE":   "",
					"CAVE_TOOLS_ERROR_LOG":         "",
				}
				t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
				t.Setenv("CAVE_TOOLS_JOB_NOTIFY_OUTPUT", "all")
				t.Setenv("CAVE_TOOLS_JOB_NOTIFY", "")
				t.Setenv("CAVE_TOOLS_JOB_NOTIFY_MODE", "")
				t.Setenv("CAVE_TOOLS_ERROR_LOG", "")
				goAutoFlushDisabledForTests = true
				rt.ResetToolErrorStateForTests()
				rt.SetKnownToolNames(knownTools)
				rt.SetSubagentDetector(nil)
				defer func() {
					rt.ResetToolErrorStateForTests()
					rt.SetSubagentDetector(nil)
				}()

				text := makeBenchText(op, sz.target)
				logPath := filepath.Join(root, "jobs", "job.log")
				if op == "read_orca_tail" || op == "build_orca_notification_body" || op == "notify_orca_job_done" {
					if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(logPath, []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if op == "sanitize_tool_name" {
					rt.SetKnownToolNames([]string{text})
				}
				if op == "notify_orca_job_done" {
					fake := writeFakeOrca(t, root, "orca-ide")
					t.Setenv("ORCA_CLI_COMMAND", fake)
					t.Setenv("ORCA_TERMINAL_HANDLE", "term_bench")
					extraEnv["ORCA_CLI_COMMAND"] = fake
					extraEnv["ORCA_TERMINAL_HANDLE"] = "term_bench"
				}
				var db *sql.DB
				now := time.Now().UnixMilli()
				if op == "list_tool_errors" || op == "count_tool_errors" || op == "prune_tool_errors" {
					setupGoBenchRow(t)
				}
				if op == "prune_tool_errors" {
					db = openSQLite(t, rt.ToolErrorsDBPath())
					defer db.Close()
				}
				iters := benchIters(op, sz.target)
				goNs := measureGoBench(func() uint64 {
					return benchGoOnce(op, text, logPath, db, now)
				}, 20*time.Millisecond)
				blNs := measureBloodBench(t, op, text, logPath, extraEnv, iters, benchTrials(op, sz.target))
				ratio := blNs / goNs
				t.Logf("BENCH fn=%s size=%s bytes=%d go_ns_op=%.1f blood_ns_op=%.1f ratio_blood_over_go=%.2fx blood_iters=%d",
					op, sz.label, sz.target, goNs, blNs, ratio, iters)
			}()
		}
	}
}
