package server

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"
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

func bashCall(t *testing.T, pipe *mcpPipe, id int, command string, withTasks bool) map[string]any {
	t.Helper()
	return pipe.call(t, id, "tools/call", map[string]any{
		"_meta":     requestMeta(withTasks),
		"name":      "cave__bash",
		"arguments": map[string]any{"command": command},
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
}
