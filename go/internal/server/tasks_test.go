package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/daemon"
	callruntime "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

const newProtocol = "2026-07-28"

// requestMeta builds 2026-07-28 per-request metadata, optionally declaring
// the Tasks extension.
func requestMeta(withTasks bool) map[string]any {
	capabilities := map[string]any{}
	if withTasks {
		capabilities["extensions"] = map[string]any{tasksExtension: map[string]any{}}
	}
	return map[string]any{
		"io.modelcontextprotocol/protocolVersion":    newProtocol,
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "tasks-test", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": capabilities,
	}
}

func startTasksPipe(t *testing.T, afterMs string) *mcpPipe {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("uses POSIX shell commands")
	}
	dir := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(dir, "data"))
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	t.Setenv("CAVE_TOOLS_TASK_AFTER_MS", afterMs)
	return startMCPPipe(t)
}

func requestMetaForSession(withTasks bool, sessionID string) map[string]any {
	meta := requestMeta(withTasks)
	if sessionID != "" {
		meta["sessionID"] = sessionID
	}
	return meta
}

func bashCall(t *testing.T, pipe *mcpPipe, id int, command string, withTasks bool) map[string]any {
	t.Helper()
	return pipe.call(t, id, "tools/call", map[string]any{
		"_meta":     requestMeta(withTasks),
		"name":      "cave__bash",
		"arguments": map[string]any{"command": command},
	})
}

func bashStartCall(t *testing.T, pipe *mcpPipe, id int, command string, withTasks bool, sessionID string) map[string]any {
	t.Helper()
	return pipe.call(t, id, "tools/call", map[string]any{
		"_meta": requestMetaForSession(withTasks, sessionID),
		"name":  "cave__bash_start",
		"arguments": map[string]any{
			"command":     command,
			"description": "tasks test",
		},
	})
}

func resultOf(t *testing.T, response map[string]any) map[string]any {
	t.Helper()
	result, ok := response["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %#v", response)
	}
	return result
}

func TestRequestDeclaresTasks(t *testing.T) {
	if !requestDeclaresTasks(requestMeta(true)) {
		t.Fatal("declared extension not detected")
	}
	if requestDeclaresTasks(requestMeta(false)) {
		t.Fatal("undeclared extension detected")
	}
	if requestDeclaresTasks(nil) {
		t.Fatal("nil meta detected")
	}
}

func TestTasksDiscoverAdvertisesExtension(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	response := pipe.call(t, 1, "server/discover", map[string]any{"_meta": requestMeta(true)})
	capabilities, _ := resultOf(t, response)["capabilities"].(map[string]any)
	extensions, _ := capabilities["extensions"].(map[string]any)
	if _, ok := extensions[tasksExtension]; !ok {
		t.Fatalf("server/discover capabilities = %#v", capabilities)
	}
}

func TestTasksLegacyInitializeHidesExtension(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	init := pipe.initialize(t)
	capabilities := init["capabilities"].(map[string]any)
	if _, ok := capabilities["extensions"]; ok {
		t.Fatalf("legacy initialize advertises extensions: %#v", capabilities)
	}
}

func TestTasksLongCallBecomesTask(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	handle := resultOf(t, bashCall(t, pipe, 1, "sleep 1; echo task-done", true))
	if handle["resultType"] != "task" || handle["status"] != "working" {
		t.Fatalf("handle = %#v", handle)
	}
	taskID, _ := handle["taskId"].(string)
	if !strings.HasPrefix(taskID, "cave-") || handle["createdAt"] == nil || handle["lastUpdatedAt"] == nil {
		t.Fatalf("handle fields = %#v", handle)
	}
	if _, ok := handle["ttlMs"]; !ok {
		t.Fatalf("handle has no ttlMs: %#v", handle)
	}

	deadline := time.Now().Add(15 * time.Second)
	for id := 2; ; id++ {
		got := resultOf(t, pipe.call(t, id, "tasks/get", map[string]any{"_meta": requestMeta(true), "taskId": taskID}))
		if got["resultType"] != "complete" {
			t.Fatalf("tasks/get resultType = %#v", got)
		}
		if got["status"] == "completed" {
			inner, _ := got["result"].(map[string]any)
			if inner == nil || !strings.Contains(firstText(t, inner), "task-done") {
				t.Fatalf("completed result = %#v", got["result"])
			}
			if got["ttlMs"] == nil {
				t.Fatalf("finished task has null ttlMs: %#v", got)
			}
			return
		}
		if got["status"] != "working" || time.Now().After(deadline) {
			t.Fatalf("tasks/get = %#v", got)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestTasksUndeclaredClientGetsPlainResult(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	result := resultOf(t, bashCall(t, pipe, 1, "sleep 0.5; echo plain-done", false))
	if result["resultType"] == "task" || result["taskId"] != nil {
		t.Fatalf("undeclared client got a task: %#v", result)
	}
	if !strings.Contains(firstText(t, result), "plain-done") {
		t.Fatalf("result = %#v", result)
	}
}

func TestTasksFastCallStaysPlain(t *testing.T) {
	pipe := startTasksPipe(t, "5000")
	result := resultOf(t, bashCall(t, pipe, 1, "echo quick", true))
	if result["resultType"] == "task" || !strings.Contains(firstText(t, result), "quick") {
		t.Fatalf("fast call result = %#v", result)
	}
}

func TestTasksCancelAndUnknown(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	marker := filepath.Join(t.TempDir(), "survived")
	handle := resultOf(t, bashCall(t, pipe, 1, "sleep 2 && touch "+marker, true))
	taskID, _ := handle["taskId"].(string)
	if handle["resultType"] != "task" {
		t.Fatalf("handle = %#v", handle)
	}
	ack := resultOf(t, pipe.call(t, 2, "tasks/cancel", map[string]any{"_meta": requestMeta(true), "taskId": taskID}))
	if ack["resultType"] != "complete" {
		t.Fatalf("cancel ack = %#v", ack)
	}
	got := resultOf(t, pipe.call(t, 3, "tasks/get", map[string]any{"_meta": requestMeta(true), "taskId": taskID}))
	if got["status"] != "cancelled" {
		t.Fatalf("after cancel = %#v", got)
	}
	// The command must be killed, not left running behind a cancelled task.
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("cancelled task's command kept running")
	}

	unknown := pipe.call(t, 4, "tasks/get", map[string]any{"_meta": requestMeta(true), "taskId": "cave-missing"})
	rpcErr, _ := unknown["error"].(map[string]any)
	if rpcErr == nil || rpcErr["code"] != float64(-32602) {
		t.Fatalf("unknown task = %#v", unknown)
	}
}

// TestTasksCancelDaemonKillsCommand proves CAVE_TOOLS_DAEMON=1 propagates
// tasks/cancel from the in-process task through the daemon client cancel
// request into the daemon-side call context and command process group.
func TestTasksCancelDaemonKillsCommand(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses POSIX shell commands")
	}
	root := t.TempDir()
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(root, "data"))
	runDir := filepath.Join(root, "run")
	t.Setenv("XDG_RUNTIME_DIR", runDir)
	t.Setenv("CAVE_TOOLS_DAEMON", "1")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	t.Setenv("CAVE_TOOLS_TASK_AFTER_MS", "100")
	t.Setenv("CAVE_TOOLS_ERROR_LOG", "0")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}

	daemon.GetDaemonClient().Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemon.StartDaemon(ctx, AllTools, func(ctx context.Context, name string, args map[string]any, call *callruntime.CallContext) (types.ToolResult, error) {
			return CallTool(ctx, name, args, call)
		})
	}()
	t.Cleanup(func() {
		daemon.GetDaemonClient().Close()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("StartDaemon returned %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	path, err := daemon.SocketPath()
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Lstat(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon socket %s did not appear", path)
		}
		time.Sleep(10 * time.Millisecond)
	}

	pipe := startMCPPipe(t)
	pipe.initialize(t)
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	marker := filepath.Join(dir, "survived")
	command := fmt.Sprintf("echo $$ > '%s'; sleep 30 && touch '%s'", pidFile, marker)
	handle := resultOf(t, bashCall(t, pipe, 1, command, true))
	taskID, _ := handle["taskId"].(string)
	if handle["resultType"] != "task" || taskID == "" {
		t.Fatalf("handle = %#v", handle)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(pidFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon never started task command")
		}
		time.Sleep(10 * time.Millisecond)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscan(strings.TrimSpace(string(raw)), &pid); err != nil || pid <= 0 {
		t.Fatalf("pid file %q: %v", raw, err)
	}
	t.Cleanup(func() {
		if callruntime.IsProcessAlive(pid) {
			_ = callruntime.KillProcessGroup(pid, "SIGKILL")
		}
	})

	ack := resultOf(t, pipe.call(t, 2, "tasks/cancel", map[string]any{"_meta": requestMeta(true), "taskId": taskID}))
	if ack["resultType"] != "complete" {
		t.Fatalf("cancel ack = %#v", ack)
	}
	got := resultOf(t, pipe.call(t, 3, "tasks/get", map[string]any{"_meta": requestMeta(true), "taskId": taskID}))
	if got["status"] != "cancelled" {
		t.Fatalf("after cancel = %#v", got)
	}
	deadline = time.Now().Add(5 * time.Second)
	for callruntime.IsProcessAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if callruntime.IsProcessAlive(pid) {
		t.Fatalf("daemon-side command %d kept running after tasks/cancel", pid)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("cancelled daemon task's command kept running")
	}
}

func TestTasksDisabledByEnv(t *testing.T) {
	t.Setenv("CAVE_TOOLS_TASKS", "0")
	pipe := startTasksPipe(t, "100")
	response := pipe.call(t, 1, "server/discover", map[string]any{"_meta": requestMeta(true)})
	capabilities, _ := resultOf(t, response)["capabilities"].(map[string]any)
	if _, ok := capabilities["extensions"]; ok {
		t.Fatalf("disabled server advertises extensions: %#v", capabilities)
	}
	result := resultOf(t, bashCall(t, pipe, 2, "sleep 0.5; echo off", true))
	if result["resultType"] == "task" {
		t.Fatalf("disabled server returned a task: %#v", result)
	}
	start := resultOf(t, bashStartCall(t, pipe, 3, "echo off", true, "sess-disabled"))
	if start["resultType"] == "task" || !strings.Contains(firstText(t, start), "Background job started") {
		t.Fatalf("disabled server wrapped bash_start: %#v", start)
	}
}

func TestTasksBashStartLifecycle(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	sessionID := "sess-lifecycle"
	marker := filepath.Join(t.TempDir(), "runs")
	command := "echo run >> " + marker + "; sleep 1; echo task-done"
	handle := resultOf(t, bashStartCall(t, pipe, 1, command, true, sessionID))
	if handle["resultType"] != "task" || handle["status"] != "working" {
		t.Fatalf("bash_start handle = %#v", handle)
	}
	taskID, _ := handle["taskId"].(string)
	jobID, _ := handle["jobId"].(string)
	if taskID == "" || jobID == "" || taskID == jobID || !strings.HasPrefix(taskID, jobID+".") {
		t.Fatalf("task handle not tied to distinct jobId capability: %#v", handle)
	}
	keyInfo, err := os.Stat(filepath.Join(os.Getenv("CAVE_TOOLS_DATA_DIR"), "jobs", "tasks.key"))
	if err != nil {
		t.Fatalf("stat task key: %v", err)
	}
	if keyInfo.Mode().Perm() != 0o600 || keyInfo.Size() != 32 {
		t.Fatalf("task key mode=%04o size=%d, want 0600/32", keyInfo.Mode().Perm(), keyInfo.Size())
	}

	deadline := time.Now().Add(15 * time.Second)
	completed := false
	for id := 2; !completed; id++ {
		got := resultOf(t, pipe.call(t, id, "tasks/get", map[string]any{
			"_meta":  requestMetaForSession(true, sessionID),
			"taskId": taskID,
		}))
		if got["resultType"] != "complete" {
			t.Fatalf("tasks/get resultType = %#v", got)
		}
		switch got["status"] {
		case "completed":
			inner, _ := got["result"].(map[string]any)
			if inner == nil || !strings.Contains(firstText(t, inner), "task-done") {
				t.Fatalf("completed result = %#v", got["result"])
			}
			if got["ttlMs"] == nil {
				t.Fatalf("finished task has null ttlMs: %#v", got)
			}
			if got["jobId"] != jobID {
				t.Fatalf("tasks/get jobId = %#v, want %s", got["jobId"], jobID)
			}
			completed = true
		case "working":
			if time.Now().After(deadline) {
				t.Fatalf("task did not complete: %#v", got)
			}
			time.Sleep(100 * time.Millisecond)
		default:
			t.Fatalf("tasks/get = %#v", got)
		}
	}

	runs, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if strings.Count(string(runs), "run\n") != 1 {
		t.Fatalf("job ran %d times, want once: %q", strings.Count(string(runs), "run\n"), runs)
	}

	manual := resultOf(t, pipe.call(t, 99, "tools/call", map[string]any{
		"_meta": map[string]any{"sessionID": sessionID},
		"name":  "cave__bash_status",
		"arguments": map[string]any{
			"jobId": jobID,
		},
	}))
	if !strings.Contains(firstText(t, manual), "exited (code 0)") {
		t.Fatalf("manual status = %#v", manual)
	}
}

func TestTasksBashStartLegacyImmediate(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	result := resultOf(t, bashStartCall(t, pipe, 1, "echo legacy-done", false, "sess-legacy"))
	if result["resultType"] == "task" || result["taskId"] != nil || result["jobId"] != nil {
		t.Fatalf("legacy client got a task: %#v", result)
	}
	text := firstText(t, result)
	if !strings.Contains(text, "Background job started") || !strings.Contains(text, "jobId: ") {
		t.Fatalf("legacy start result = %#v", result)
	}
}

func TestTasksBashStartCancelAndSessionScope(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	sessionID := "sess-cancel"
	marker := filepath.Join(t.TempDir(), "survived")
	handle := resultOf(t, bashStartCall(t, pipe, 1, "sleep 2 && touch "+marker, true, sessionID))
	taskID, _ := handle["taskId"].(string)
	if handle["resultType"] != "task" || taskID == "" {
		t.Fatalf("handle = %#v", handle)
	}

	other := requestMetaForSession(true, "sess-other")
	lookup := pipe.call(t, 2, "tasks/get", map[string]any{"_meta": other, "taskId": taskID})
	if rpcErr, _ := lookup["error"].(map[string]any); rpcErr == nil || rpcErr["code"] != float64(-32602) {
		t.Fatalf("cross-session tasks/get = %#v", lookup)
	}
	denied := pipe.call(t, 3, "tasks/cancel", map[string]any{"_meta": other, "taskId": taskID})
	if rpcErr, _ := denied["error"].(map[string]any); rpcErr == nil || rpcErr["code"] != float64(-32602) {
		t.Fatalf("cross-session tasks/cancel = %#v", denied)
	}

	ack := resultOf(t, pipe.call(t, 4, "tasks/cancel", map[string]any{
		"_meta":  requestMetaForSession(true, sessionID),
		"taskId": taskID,
	}))
	if ack["resultType"] != "complete" {
		t.Fatalf("cancel ack = %#v", ack)
	}
	got := resultOf(t, pipe.call(t, 5, "tasks/get", map[string]any{
		"_meta":  requestMetaForSession(true, sessionID),
		"taskId": taskID,
	}))
	if got["status"] != "cancelled" {
		t.Fatalf("after cancel = %#v", got)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("cancelled job's command kept running")
	}
}

func TestTasksBashStartSurvivesServerRestart(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	sessionID := "sess-restart"
	handle := resultOf(t, bashStartCall(t, pipe, 1, "sleep 1; echo restart-done", true, sessionID))
	taskID, _ := handle["taskId"].(string)
	if handle["resultType"] != "task" || taskID == "" {
		t.Fatalf("handle = %#v", handle)
	}

	_ = pipe.in.Close()
	pipe.cancel()
	select {
	case <-pipe.done:
	case <-time.After(5 * time.Second):
		t.Fatal("first server did not stop")
	}
	pipe.stopped = true

	restarted := startMCPPipe(t)
	deadline := time.Now().Add(15 * time.Second)
	for id := 2; ; id++ {
		got := resultOf(t, restarted.call(t, id, "tasks/get", map[string]any{
			"_meta":  requestMetaForSession(true, sessionID),
			"taskId": taskID,
		}))
		if got["status"] == "completed" {
			inner, _ := got["result"].(map[string]any)
			if inner == nil || !strings.Contains(firstText(t, inner), "restart-done") {
				t.Fatalf("restarted completed result = %#v", got["result"])
			}
			return
		}
		if got["status"] != "working" || time.Now().After(deadline) {
			t.Fatalf("restarted tasks/get = %#v", got)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestTasksBashStartCompletionIsBounded(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	sessionID := "sess-bounded"
	handle := resultOf(t, bashStartCall(t, pipe, 1, "seq 1 2000; sleep 0.2", true, sessionID))
	taskID, _ := handle["taskId"].(string)
	if handle["resultType"] != "task" || taskID == "" {
		t.Fatalf("handle = %#v", handle)
	}
	deadline := time.Now().Add(15 * time.Second)
	for id := 2; ; id++ {
		got := resultOf(t, pipe.call(t, id, "tasks/get", map[string]any{
			"_meta":  requestMetaForSession(true, sessionID),
			"taskId": taskID,
		}))
		if got["status"] == "completed" {
			inner, _ := got["result"].(map[string]any)
			if inner == nil {
				t.Fatalf("completed result = %#v", got)
			}
			if text := firstText(t, inner); len(text) > 8000 {
				t.Fatalf("completed status not bounded: %d chars", len(text))
			}
			return
		}
		if got["status"] != "working" || time.Now().After(deadline) {
			t.Fatalf("tasks/get = %#v", got)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func startResultJobID(t *testing.T, result map[string]any) string {
	t.Helper()
	for _, line := range strings.Split(firstText(t, result), "\n") {
		if strings.HasPrefix(line, "jobId: ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "jobId: "))
		}
	}
	t.Fatalf("start result has no jobId: %#v", result)
	return ""
}

func stopJobForTest(t *testing.T, pipe *mcpPipe, jobID string) {
	t.Helper()
	_ = pipe.call(t, 999, "tools/call", map[string]any{
		"name":      "cave__bash_stop",
		"arguments": map[string]any{"jobId": jobID},
	})
}

func TestTasksBashStartRejectsForgedAndRawJobIDs(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	// Default meta: raw legacy jobs in the default session must not be reachable.
	legacy := resultOf(t, bashStartCall(t, pipe, 1, "sleep 30", false, ""))
	legacyJobID := startResultJobID(t, legacy)
	t.Cleanup(func() { stopJobForTest(t, pipe, legacyJobID) })

	handle := resultOf(t, bashStartCall(t, pipe, 2, "sleep 30", true, ""))
	taskID, _ := handle["taskId"].(string)
	rawJobID, _ := handle["jobId"].(string)
	if handle["resultType"] != "task" || taskID == "" || rawJobID == "" || taskID == rawJobID || !strings.HasPrefix(taskID, rawJobID+".") {
		t.Fatalf("handle = %#v", handle)
	}
	t.Cleanup(func() { stopJobForTest(t, pipe, rawJobID) })

	last := taskID[len(taskID)-1]
	replacement := byte('0')
	if last == '0' {
		replacement = '1'
	}
	forgedSig := taskID[:len(taskID)-1] + string(replacement)
	forgedJob := rawJobID + "x" + taskID[len(rawJobID):]
	cases := []struct {
		name   string
		taskID string
	}{
		{"raw legacy job id", legacyJobID},
		{"raw task job id", rawJobID},
		{"forged signature", forgedSig},
		{"forged job id prefix", forgedJob},
		{"forged zero signature", rawJobID + "." + strings.Repeat("0", 64)},
	}
	callID := 10
	for _, tc := range cases {
		for _, method := range []string{"tasks/get", "tasks/update", "tasks/cancel"} {
			response := pipe.call(t, callID, method, map[string]any{
				"_meta":  requestMeta(true),
				"taskId": tc.taskID,
			})
			callID++
			rpcErr, _ := response["error"].(map[string]any)
			if rpcErr == nil || rpcErr["code"] != float64(-32602) {
				t.Fatalf("%s %s = %#v, want -32602", tc.name, method, response)
			}
		}
	}

	for _, jobID := range []string{legacyJobID, rawJobID} {
		status := resultOf(t, pipe.call(t, callID, "tools/call", map[string]any{
			"_meta": requestMeta(true),
			"name":  "cave__bash_status",
			"arguments": map[string]any{
				"jobId": jobID,
			},
		}))
		callID++
		if !strings.Contains(firstText(t, status), "running") {
			t.Fatalf("rejected cancel stopped job %s: %#v", jobID, status)
		}
	}
}

func TestTasksBashStartDefaultMetaSurvivesServerRestart(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	handle := resultOf(t, bashStartCall(t, pipe, 1, "sleep 0.5; echo default-restart-done", true, ""))
	taskID, _ := handle["taskId"].(string)
	jobID, _ := handle["jobId"].(string)
	if handle["resultType"] != "task" || taskID == "" || jobID == "" || taskID == jobID {
		t.Fatalf("handle = %#v", handle)
	}

	_ = pipe.in.Close()
	pipe.cancel()
	select {
	case <-pipe.done:
	case <-time.After(5 * time.Second):
		t.Fatal("first server did not stop")
	}
	pipe.stopped = true

	restarted := startMCPPipe(t)
	deadline := time.Now().Add(15 * time.Second)
	for id := 2; ; id++ {
		got := resultOf(t, restarted.call(t, id, "tasks/get", map[string]any{
			"_meta":  requestMeta(true),
			"taskId": taskID,
		}))
		if got["status"] == "completed" {
			inner, _ := got["result"].(map[string]any)
			if inner == nil || !strings.Contains(firstText(t, inner), "default-restart-done") {
				t.Fatalf("restarted completed result = %#v", got["result"])
			}
			if got["jobId"] != jobID {
				t.Fatalf("restarted jobId = %#v, want %s", got["jobId"], jobID)
			}
			return
		}
		if got["status"] != "working" || time.Now().After(deadline) {
			t.Fatalf("default meta restarted tasks/get = %#v", got)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestTasksBashStartKeyFailureReturnsOriginalResult(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(dataDir, "jobs", "tasks.key"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAVE_TOOLS_DATA_DIR", dataDir)
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	t.Setenv("CAVE_TOOLS_TASK_AFTER_MS", "100")
	pipe := startMCPPipe(t)
	result := resultOf(t, bashStartCall(t, pipe, 1, "sleep 30", true, ""))
	if result["resultType"] == "task" || result["taskId"] != nil || result["jobId"] != nil {
		t.Fatalf("key failure returned a task handle: %#v", result)
	}
	text := firstText(t, result)
	if !strings.Contains(text, "Background job started") || !strings.Contains(text, "jobId: ") {
		t.Fatalf("key failure changed original result: %#v", result)
	}
	jobID := startResultJobID(t, result)
	t.Cleanup(func() { stopJobForTest(t, pipe, jobID) })
}
