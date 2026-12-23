//go:build parityblood

package delivery

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildEnv(root string, extra map[string]string) []string {
	base := sandboxEnv(root)
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if _, override := extra[key]; override {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range extra {
		out = append(out, k+"="+v)
	}
	return out
}

type mcpClient struct {
	proc *dlProc
}

func startMCPClient(t *testing.T, root string, extra map[string]string) *mcpClient {
	t.Helper()
	env := buildEnv(root, extra)
	p := startProc("mcp-blood", "", bloodProbeBin, []string{"--mcp"}, env, root)
	return &mcpClient{proc: p}
}

func (c *mcpClient) close() {
	c.proc.close()
}

func (c *mcpClient) sendJSON(t *testing.T, payload map[string]any) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	c.proc.mu.Lock()
	defer c.proc.mu.Unlock()
	if _, err := c.proc.stdin.Write(append(raw, '\n')); err != nil {
		t.Fatalf("mcp write: %v stderr=%q", err, c.proc.stderr.String())
	}
}

func (c *mcpClient) readJSON(t *testing.T) map[string]any {
	t.Helper()
	select {
	case line, ok := <-c.proc.lines:
		if !ok {
			t.Fatalf("mcp closed; stderr=%q", c.proc.stderr.String())
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("bad mcp line %q: %v", line, err)
		}
		return msg
	case <-time.After(20 * time.Second):
		t.Fatalf("mcp timeout; stderr=%q", c.proc.stderr.String())
	}
	return nil
}

func idString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return fmt.Sprintf("%.0f", x)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func (c *mcpClient) callID(t *testing.T, id, method string, params any) map[string]any {
	t.Helper()
	payload := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	c.sendJSON(t, payload)
	for {
		msg := c.readJSON(t)
		if _, isNotif := msg["method"]; isNotif {
			continue
		}
		if idString(msg["id"]) == idString(id) {
			return msg
		}
		t.Fatalf("unexpected mcp message while waiting for %v: %v", id, msg)
	}
}

func (c *mcpClient) notify(t *testing.T, method string, params any) {
	t.Helper()
	payload := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		payload["params"] = params
	}
	c.sendJSON(t, payload)
}

func (c *mcpClient) initLegacy(t *testing.T) {
	t.Helper()
	resp := c.callID(t, "init", "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "delivery-test", "version": "1"},
	})
	if resp["error"] != nil {
		t.Fatalf("initialize error: %v", resp["error"])
	}
	c.notify(t, "notifications/initialized", nil)
}

func toolParams(name string, args map[string]any, meta map[string]any) map[string]any {
	params := map[string]any{"name": name, "arguments": args}
	if meta != nil {
		params["_meta"] = meta
	}
	return params
}

func (c *mcpClient) callTool(t *testing.T, id, name string, args map[string]any, meta map[string]any) map[string]any {
	t.Helper()
	return c.callID(t, id, "tools/call", toolParams(name, args, meta))
}

func (c *mcpClient) callToolParallel(t *testing.T, prefix, name string, count int, meta func(i int) map[string]any, args func(i int) map[string]any) map[string]map[string]any {
	t.Helper()
	ids := make([]string, count)
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("%s-%d", prefix, i)
		ids[i] = id
		var callMeta map[string]any
		if meta != nil {
			callMeta = meta(i)
		}
		var callArgs map[string]any
		if args != nil {
			callArgs = args(i)
		}
		raw, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": id, "method": "tools/call",
			"params": toolParams(name, callArgs, callMeta),
		})
		if err != nil {
			t.Fatal(err)
		}
		c.proc.mu.Lock()
		_, werr := c.proc.stdin.Write(append(raw, '\n'))
		c.proc.mu.Unlock()
		if werr != nil {
			t.Fatalf("parallel write: %v stderr=%q", werr, c.proc.stderr.String())
		}
	}
	out := map[string]map[string]any{}
	for len(out) < count {
		msg := c.readJSON(t)
		if _, isNotif := msg["method"]; isNotif {
			continue
		}
		out[idString(msg["id"])] = msg
	}
	return out
}

func resultOf(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	if resp == nil {
		t.Fatal("nil response")
	}
	if e, ok := resp["error"]; ok && e != nil {
		t.Fatalf("unexpected JSON-RPC error: %v", e)
	}
	r, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result object: %v", resp)
	}
	return r
}

func errorOf(t *testing.T, resp map[string]any) (float64, string) {
	t.Helper()
	e, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected JSON-RPC error, got: %v", resp)
	}
	code, _ := e["code"].(float64)
	msg, _ := e["message"].(string)
	return code, msg
}

func contentTexts(t *testing.T, result map[string]any) []string {
	t.Helper()
	raw, ok := result["content"].([]any)
	if !ok {
		t.Fatalf("result has no content array: %v", result)
	}
	out := make([]string, 0, len(raw))
	for i, item := range raw {
		block, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("content[%d] not object: %v", i, item)
		}
		if block["type"] != "text" {
			out = append(out, fmt.Sprintf("<%v>", block["type"]))
			continue
		}
		text, _ := block["text"].(string)
		out = append(out, text)
	}
	return out
}

func parseJobLines(t *testing.T, text string) (string, string) {
	t.Helper()
	var jobID, logPath string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "jobId: ") {
			jobID = strings.TrimSpace(strings.TrimPrefix(line, "jobId: "))
		}
		if strings.HasPrefix(line, "logPath: ") {
			logPath = strings.TrimSpace(strings.TrimPrefix(line, "logPath: "))
		}
	}
	if jobID == "" {
		t.Fatalf("no jobId in result text: %q", text)
	}
	return jobID, logPath
}

func waitLogContains(t *testing.T, logPath, substr string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if data, err := os.ReadFile(logPath); err == nil && strings.Contains(string(data), substr) {
			return
		}
		if time.Now().After(deadline) {
			data, _ := os.ReadFile(logPath)
			t.Fatalf("log %s never contained %q; body=%q", logPath, substr, string(data))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitTaskDone(t *testing.T, c *mcpClient, prefix string, taskID, session string, tasks bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for i := 0; ; i++ {
		resp := c.callID(t, fmt.Sprintf("%s-get-%d", prefix, i), "tasks/get", map[string]any{
			"_meta":  tasksMetaFor(tasks, session),
			"taskId": taskID,
		})
		got := resultOf(t, resp)
		if got["status"] == "completed" {
			return got
		}
		if got["status"] != "working" || time.Now().After(deadline) {
			t.Fatalf("tasks/get = %v", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func tasksMeta(session string) map[string]any {
	return tasksMetaFor(true, session)
}

func tasksMetaFor(withTasks bool, session string) map[string]any {
	caps := map[string]any{}
	if withTasks {
		caps["extensions"] = map[string]any{"io.modelcontextprotocol/tasks": map[string]any{}}
	}
	meta := map[string]any{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "tasks-test", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": caps,
	}
	if session != "" {
		meta["sessionID"] = session
	}
	return meta
}

func TestMCPPiggybackRealJobs(t *testing.T) {
	root := tempSandbox(t)
	dataDir := filepath.Join(root, "data")
	c := startMCPClient(t, root, map[string]string{
		"DELIVERY_PROBE_PIGGYBACK":     "1",
		"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "all",
	})
	defer c.close()
	c.initLegacy(t)

	startJob := func(id, session, command string, meta map[string]any) (string, string) {
		if meta == nil {
			meta = map[string]any{"sessionID": session}
		}
		res := resultOf(t, c.callTool(t, id, "cave__bash_start", map[string]any{"command": command, "description": "probe"}, meta))
		texts := contentTexts(t, res)
		if len(texts) != 1 {
			t.Fatalf("start result = %v", texts)
		}
		return parseJobLines(t, texts[0])
	}

	// 1. Completion with redacted bounded tail, session isolation and exactly-once under parallel calls.
	jobA, logA := startJob("s1", "sess-a", "printf 'Authorization: Bearer supersecret123456789\\nkept-tail\\n'; exit 7", nil)
	waitLogContains(t, logA, "[cave-job exit=7]")

	// Another session does not see or consume sess-a's pending job.
	otherRes := resultOf(t, c.callTool(t, "other1", "cave__read", map[string]any{"text": "other"}, map[string]any{"sessionID": "sess-b"}))
	if got := contentTexts(t, otherRes); len(got) != 1 || got[0] != "other" {
		t.Fatalf("other session result = %v", got)
	}

	parallel := c.callToolParallel(t, "par", "cave__read", 16,
		func(i int) map[string]any { return map[string]any{"sessionID": "sess-a"} },
		func(i int) map[string]any { return map[string]any{"text": fmt.Sprintf("read-%d", i)} })
	notified := 0
	var completionBlock string
	for id, resp := range parallel {
		res := resultOf(t, resp)
		texts := contentTexts(t, res)
		if len(texts) == 2 {
			notified++
			if notified > 1 {
				t.Fatalf("multiple parallel calls received the notice: %v", parallel)
			}
			completionBlock = texts[1]
			if !strings.HasPrefix(texts[0], "read-") {
				t.Fatalf("content[0] changed: %v", texts)
			}
		} else if len(texts) != 1 {
			t.Fatalf("unexpected content %s: %v", id, texts)
		}
	}
	if notified != 1 {
		t.Fatalf("parallel calls delivered notice %d times, want 1", notified)
	}
	if !strings.HasPrefix(completionBlock, "[cave-job completed]\n") ||
		!strings.Contains(completionBlock, "cave job "+jobA+" exited with exit code 7") ||
		!strings.Contains(completionBlock, "kept-tail") ||
		!strings.Contains(completionBlock, "REDACTED") {
		t.Fatalf("completion block = %q", completionBlock)
	}
	dataDir = filepath.Join(root, "data")
	for _, forbidden := range []string{"supersecret123456789", "printf", logA, dataDir, "# cave-job", "# command:"} {
		if forbidden != "" && strings.Contains(completionBlock, forbidden) {
			t.Fatalf("completion block leaked %q: %q", forbidden, completionBlock)
		}
	}
	// Follow-up has no notice.
	follow := resultOf(t, c.callTool(t, "follow", "cave__read", map[string]any{"text": "again"}, map[string]any{"sessionID": "sess-a"}))
	if got := contentTexts(t, follow); len(got) != 1 {
		t.Fatalf("follow-up re-reported: %v", got)
	}

	// 2. Missing log -> header only.
	jobMissing, logMissing := startJob("s2", "sess-a", "printf gone", nil)
	waitLogContains(t, logMissing, "[cave-job exit=0]")
	if err := os.Remove(logMissing); err != nil {
		t.Fatal(err)
	}
	missRes := resultOf(t, c.callTool(t, "missing-read", "cave__read", map[string]any{"text": "r"}, map[string]any{"sessionID": "sess-a"}))
	missTexts := contentTexts(t, missRes)
	if len(missTexts) != 2 || missTexts[1] != "[cave-job completed]\ncave job "+jobMissing+" exited with exit code 0" {
		t.Fatalf("missing log notice = %v", missTexts)
	}

	// 3. A tool-level error result still carries the notice.
	jobErr, logErr := startJob("s3", "sess-a", "printf err-body", nil)
	waitLogContains(t, logErr, "[cave-job exit=0]")
	errRes := resultOf(t, c.callTool(t, "err-read", "cave__read", map[string]any{"text": "tool-failed", "is_error": true}, map[string]any{"sessionID": "sess-a"}))
	if errRes["isError"] != true {
		t.Fatalf("error result lost isError: %v", errRes)
	}
	errTexts := contentTexts(t, errRes)
	if len(errTexts) != 2 || !strings.Contains(errTexts[1], jobErr) || !strings.Contains(errTexts[1], "err-body") {
		t.Fatalf("error result notice = %v", errTexts)
	}

	// 4. A failed tool call (protocol error) carries no notice and leaves the job pending for the next call.
	jobFail, logFail := startJob("s4", "sess-a", "printf proto-body", nil)
	waitLogContains(t, logFail, "[cave-job exit=0]")
	failResp := c.callTool(t, "proto-fail", "cave__read", map[string]any{"fail_protocol": "boom"}, map[string]any{"sessionID": "sess-a"})
	code, msg := errorOf(t, failResp)
	if code != -32603 || msg != "boom" {
		t.Fatalf("protocol error = %v %q", code, msg)
	}
	afterFail := resultOf(t, c.callTool(t, "after-fail", "cave__read", map[string]any{"text": "ok"}, map[string]any{"sessionID": "sess-a"}))
	afterFailTexts := contentTexts(t, afterFail)
	if len(afterFailTexts) != 2 || !strings.Contains(afterFailTexts[1], jobFail) {
		t.Fatalf("pending job after failed carrier = %v", afterFailTexts)
	}

	// 4b. A cancelled tool call carries no notice and leaves the job pending.
	jobCancelCarrier, logCancelCarrier := startJob("s4b", "sess-a", "printf cancel-body", nil)
	waitLogContains(t, logCancelCarrier, "[cave-job exit=0]")
	c.sendJSON(t, map[string]any{
		"jsonrpc": "2.0", "id": "slow-cancel", "method": "tools/call",
		"params": toolParams("cave__read", map[string]any{"text": "slow", "delay_ms": 5000}, map[string]any{"sessionID": "sess-a"}),
	})
	time.Sleep(50 * time.Millisecond)
	c.notify(t, "notifications/cancelled", map[string]any{"requestId": "slow-cancel", "reason": "test"})
	var cancelResp map[string]any
	for {
		msg := c.readJSON(t)
		if _, isNotif := msg["method"]; isNotif {
			continue
		}
		if idString(msg["id"]) == "slow-cancel" {
			cancelResp = msg
			break
		}
		t.Fatalf("unexpected message while waiting for cancelled call: %v", msg)
	}
	if code, msg := errorOf(t, cancelResp); code != -32603 || msg != "context canceled" {
		t.Fatalf("cancelled carrier error = %v %q", code, msg)
	}
	afterCancelCarrier := resultOf(t, c.callTool(t, "after-cancel-carrier", "cave__read", map[string]any{"text": "ok"}, map[string]any{"sessionID": "sess-a"}))
	afterCancelTexts := contentTexts(t, afterCancelCarrier)
	if len(afterCancelTexts) != 2 || !strings.Contains(afterCancelTexts[1], jobCancelCarrier) {
		t.Fatalf("pending job after cancelled carrier = %v", afterCancelTexts)
	}

	// 5. Explicit bash_status with jobId removes the job without reporting it.
	jobStatus, logStatus := startJob("s5", "sess-a", "printf checked", nil)
	waitLogContains(t, logStatus, "[cave-job exit=0]")
	statusRes := resultOf(t, c.callTool(t, "status-check", "cave__bash_status", map[string]any{"jobId": jobStatus}, map[string]any{"sessionID": "sess-a"}))
	if got := contentTexts(t, statusRes); len(got) != 1 || strings.Contains(got[0], "[cave-job completed]") {
		t.Fatalf("explicit status response = %v", got)
	}
	afterStatus := resultOf(t, c.callTool(t, "after-status", "cave__read", map[string]any{"text": "ok"}, map[string]any{"sessionID": "sess-a"}))
	if got := contentTexts(t, afterStatus); len(got) != 1 {
		t.Fatalf("checked job re-reported: %v", got)
	}

	// 6. Explicit bash_stop removes the job; killed jobs are never reported.
	jobStop, _ := startJob("s6", "sess-a", "sleep 5", nil)
	stopRes := resultOf(t, c.callTool(t, "stop", "cave__bash_stop", map[string]any{"jobId": jobStop}, map[string]any{"sessionID": "sess-a"}))
	if got := contentTexts(t, stopRes); len(got) != 1 || strings.Contains(got[0], "[cave-job completed]") {
		t.Fatalf("stop response = %v", got)
	}
	afterStop := resultOf(t, c.callTool(t, "after-stop", "cave__read", map[string]any{"text": "ok"}, map[string]any{"sessionID": "sess-a"}))
	if got := contentTexts(t, afterStop); len(got) != 1 {
		t.Fatalf("stopped job reported: %v", got)
	}

	// 7. Host auto-disabled for codex: no registration, no notification.
	codexMeta := map[string]any{
		"sessionID":                          "codex-sess",
		"io.modelcontextprotocol/clientInfo": map[string]any{"name": "codex", "version": "1"},
	}
	_, logCodex := startJob("s7", "codex-sess", "printf codex-body", codexMeta)
	waitLogContains(t, logCodex, "[cave-job exit=0]")
	codexRead := resultOf(t, c.callTool(t, "codex-read", "cave__read", map[string]any{"text": "ok"}, codexMeta))
	if got := contentTexts(t, codexRead); len(got) != 1 {
		t.Fatalf("codex auto got a piggyback notice: %v", got)
	}

	// 8. Required command output contains shell exit even when log is empty?
	// Start a job that fails so header reports nonzero exit code.
	jobExit, logExit := startJob("s8", "sess-a", "exit 9", nil)
	waitLogContains(t, logExit, "[cave-job exit=9]")
	exitRead := resultOf(t, c.callTool(t, "exit-read", "cave__read", map[string]any{"text": "ok"}, map[string]any{"sessionID": "sess-a"}))
	exitTexts := contentTexts(t, exitRead)
	if len(exitTexts) != 2 || !strings.Contains(exitTexts[1], "cave job "+jobExit+" exited with exit code 9") {
		t.Fatalf("nonzero exit notice = %v", exitTexts)
	}
	_ = dataDir
}

func TestMCPJobTasksRealJobs(t *testing.T) {
	root := tempSandbox(t)
	dataDir := filepath.Join(root, "data")
	c := startMCPClient(t, root, map[string]string{
		"DELIVERY_PROBE_PIGGYBACK": "0",
		"CAVE_TOOLS_TASKS":         "1",
		"CAVE_TOOLS_TASK_AFTER_MS": "100",
	})
	c.initLegacy(t)

	// 1. Job-backed task lifecycle through the real runtime and JobTaskHost.Live.
	startResp := c.callTool(t, "bs1", "cave__bash_start", map[string]any{
		"command": "sleep 0.4; printf task-done", "description": "task test",
	}, tasksMeta("task-sess"))
	handle := resultOf(t, startResp)
	if handle["resultType"] != "task" || handle["status"] != "working" {
		t.Fatalf("bash_start task handle = %v", handle)
	}
	taskID, _ := handle["taskId"].(string)
	jobID, _ := handle["jobId"].(string)
	if taskID == "" || jobID == "" || taskID == jobID || !strings.HasPrefix(taskID, jobID+".") || len(taskID) != len(jobID)+1+64 {
		t.Fatalf("task handle ids = %v", handle)
	}
	if _, ok := handle["ttlMs"]; !ok {
		t.Fatalf("task handle missing ttlMs: %v", handle)
	}
	if handle["pollIntervalMs"] != float64(2000) {
		t.Fatalf("task handle pollIntervalMs = %v", handle["pollIntervalMs"])
	}

	// Cross-session and forged/raw ids are rejected.
	crossID := c.callID(t, "cross1", "tasks/get", map[string]any{"_meta": tasksMeta("other-sess"), "taskId": taskID})
	if code, msg := errorOf(t, crossID); code != -32602 || !strings.Contains(msg, "Unknown task:") {
		t.Fatalf("cross-session tasks/get = %v %q", code, msg)
	}
	last := taskID[len(taskID)-1]
	replacement := byte('0')
	if last == '0' {
		replacement = '1'
	}
	forged := taskID[:len(taskID)-1] + string(replacement)
	for _, bad := range []string{jobID, forged, "cave-missing"} {
		for _, method := range []string{"tasks/get", "tasks/update", "tasks/cancel"} {
			resp := c.callID(t, fmt.Sprintf("bad-%s-%s", method, bad), method, map[string]any{
				"_meta": tasksMeta("task-sess"), "taskId": bad,
			})
			if code, _ := errorOf(t, resp); code != -32602 {
				t.Fatalf("%s %q = %v, want -32602", method, bad, resp)
			}
		}
	}
	upd := resultOf(t, c.callID(t, "upd1", "tasks/update", map[string]any{"_meta": tasksMeta("task-sess"), "taskId": taskID, "inputResponses": map[string]any{"a": float64(1)}}))
	if upd["resultType"] != "complete" {
		t.Fatalf("tasks/update ack = %v", upd)
	}

	got := waitTaskDone(t, c, "jobtask", taskID, "task-sess", true)
	if got["jobId"] != jobID {
		t.Fatalf("completed task jobId = %v, want %s", got["jobId"], jobID)
	}
	if ttl, ok := got["ttlMs"].(float64); !ok || ttl < 3600000 {
		t.Fatalf("completed task ttlMs = %v", got["ttlMs"])
	}
	inner, ok := got["result"].(map[string]any)
	if !ok {
		t.Fatalf("completed task result = %v", got["result"])
	}
	innerTexts := contentTexts(t, inner)
	if len(innerTexts) != 1 || !strings.Contains(innerTexts[0], "task-done") || !strings.Contains(innerTexts[0], "exited (code 0)") {
		t.Fatalf("completed status view = %v", innerTexts)
	}
	// Cancelling a finished job task succeeds and keeps it completed.
	ack := resultOf(t, c.callID(t, "cancel-done", "tasks/cancel", map[string]any{"_meta": tasksMeta("task-sess"), "taskId": taskID}))
	if ack["resultType"] != "complete" {
		t.Fatalf("cancel completed ack = %v", ack)
	}
	still := resultOf(t, c.callID(t, "get-done", "tasks/get", map[string]any{"_meta": tasksMeta("task-sess"), "taskId": taskID}))
	if still["status"] != "completed" {
		t.Fatalf("completed task changed after cancel: %v", still)
	}

	// 2. Job with a missing log still completes the task with "(log empty)".
	missingHandle := resultOf(t, c.callTool(t, "bs2", "cave__bash_start", map[string]any{"command": "printf gone"}, tasksMeta("task-sess")))
	missingTaskID, _ := missingHandle["taskId"].(string)
	missingJobID, _ := missingHandle["jobId"].(string)
	missingLog := filepath.Join(dataDir, "jobs", missingJobID+".log")
	waitLogContains(t, missingLog, "[cave-job exit=0]")
	if err := os.Remove(missingLog); err != nil {
		t.Fatal(err)
	}
	missingDone := waitTaskDone(t, c, "missing", missingTaskID, "task-sess", true)
	missingInner := missingDone["result"].(map[string]any)
	missingTexts := contentTexts(t, missingInner)
	if len(missingTexts) != 1 || !strings.Contains(missingTexts[0], "(log empty)") {
		t.Fatalf("missing log status = %v", missingTexts)
	}

	// 3. Cross-session cancel is denied; owner cancel stops a running real job.
	marker := filepath.Join(root, "survived")
	runHandle := resultOf(t, c.callTool(t, "bs3", "cave__bash_start", map[string]any{
		"command": "sleep 5 && touch '" + marker + "'",
	}, tasksMeta("task-sess")))
	runTaskID, _ := runHandle["taskId"].(string)
	deny := c.callID(t, "cancel-other", "tasks/cancel", map[string]any{"_meta": tasksMeta("other-sess"), "taskId": runTaskID})
	if code, _ := errorOf(t, deny); code != -32602 {
		t.Fatalf("cross-session cancel = %v", deny)
	}
	stillWorking := resultOf(t, c.callID(t, "get-run", "tasks/get", map[string]any{"_meta": tasksMeta("task-sess"), "taskId": runTaskID}))
	if stillWorking["status"] != "working" {
		t.Fatalf("cross-session cancel changed job: %v", stillWorking)
	}
	cancelRun := resultOf(t, c.callID(t, "cancel-run", "tasks/cancel", map[string]any{"_meta": tasksMeta("task-sess"), "taskId": runTaskID}))
	if cancelRun["resultType"] != "complete" {
		t.Fatalf("cancel running ack = %v", cancelRun)
	}
	cancelled := resultOf(t, c.callID(t, "get-cancelled", "tasks/get", map[string]any{"_meta": tasksMeta("task-sess"), "taskId": runTaskID}))
	if cancelled["status"] != "cancelled" {
		t.Fatalf("cancelled task status = %v", cancelled)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("cancelled job command kept running")
	}

	// 4. Slow cave__bash becomes an in-memory task; fast/undeclared stay plain.
	slowHandle := resultOf(t, c.callTool(t, "slow1", "cave__bash", map[string]any{"delay_ms": 400, "text": "slow-done"}, tasksMeta("mem-sess")))
	if slowHandle["resultType"] != "task" || slowHandle["status"] != "working" {
		t.Fatalf("slow cave__bash handle = %v", slowHandle)
	}
	slowTaskID, _ := slowHandle["taskId"].(string)
	if !strings.HasPrefix(slowTaskID, "cave-") {
		t.Fatalf("in-memory task id = %q", slowTaskID)
	}
	slowDone := waitTaskDone(t, c, "slow", slowTaskID, "mem-sess", true)
	slowInner := slowDone["result"].(map[string]any)
	if texts := contentTexts(t, slowInner); len(texts) != 1 || texts[0] != "slow-done" {
		t.Fatalf("slow task result = %v", texts)
	}

	fast := resultOf(t, c.callTool(t, "fast1", "cave__bash", map[string]any{"delay_ms": 0, "text": "quick"}, tasksMeta("mem-sess")))
	if fast["resultType"] == "task" {
		t.Fatalf("fast call became a task: %v", fast)
	}
	if texts := contentTexts(t, fast); len(texts) != 1 || texts[0] != "quick" {
		t.Fatalf("fast call result = %v", texts)
	}
	plain := resultOf(t, c.callTool(t, "plain1", "cave__bash", map[string]any{"delay_ms": 150, "text": "plain"}, map[string]any{"sessionID": "mem-sess"}))
	if plain["resultType"] == "task" {
		t.Fatalf("undeclared call became a task: %v", plain)
	}
	if texts := contentTexts(t, plain); len(texts) != 1 || texts[0] != "plain" {
		t.Fatalf("undeclared call result = %v", texts)
	}

	// Cancel a running in-memory task.
	cancelHandle := resultOf(t, c.callTool(t, "slow2", "cave__bash", map[string]any{"delay_ms": 5000, "text": "should-not"}, tasksMeta("mem-sess")))
	cancelTaskID, _ := cancelHandle["taskId"].(string)
	if cancelHandle["resultType"] != "task" {
		t.Fatalf("cancel handle = %v", cancelHandle)
	}
	ack2 := resultOf(t, c.callID(t, "cancel-mem", "tasks/cancel", map[string]any{"_meta": tasksMeta("mem-sess"), "taskId": cancelTaskID}))
	if ack2["resultType"] != "complete" {
		t.Fatalf("cancel mem ack = %v", ack2)
	}
	gotCancel := resultOf(t, c.callID(t, "get-mem-cancel", "tasks/get", map[string]any{"_meta": tasksMeta("mem-sess"), "taskId": cancelTaskID}))
	if gotCancel["status"] != "cancelled" {
		t.Fatalf("cancelled mem task = %v", gotCancel)
	}

	// 5. Restart server with the same data dir: persisted job-backed task survives.
	c.close()
	restarted := startMCPClient(t, root, map[string]string{
		"DELIVERY_PROBE_PIGGYBACK": "0",
		"CAVE_TOOLS_TASKS":         "1",
		"CAVE_TOOLS_TASK_AFTER_MS": "100",
	})
	defer restarted.close()
	restarted.initLegacy(t)
	resumed := resultOf(t, restarted.callID(t, "restart-get", "tasks/get", map[string]any{"_meta": tasksMeta("task-sess"), "taskId": taskID}))
	if resumed["status"] != "completed" || resumed["jobId"] != jobID {
		t.Fatalf("restarted tasks/get = %v", resumed)
	}
	resumedInner := resumed["result"].(map[string]any)
	resumedTexts := contentTexts(t, resumedInner)
	if len(resumedTexts) != 1 || !strings.Contains(resumedTexts[0], "task-done") {
		t.Fatalf("restarted result = %v", resumedTexts)
	}

	// Delete the job row from the shared database (as job pruning does): the valid
	// capability now resolves to unknown, and raw/unknown ids stay unknown.
	delResps := runProbeSequence(t, root, []map[string]any{{
		"fn": "delete_job",
		"args": map[string]any{
			"env": map[string]any{
				"HOME": filepath.Join(root, "home"), "CAVE_TOOLS_DATA_DIR": dataDir,
				"CLAUDE_CONFIG_DIR": filepath.Join(root, "claude"), "CAVE_TOOLS_DAEMON": "0",
			},
			"job_id": jobID,
		},
	}})
	if !delResps[0].OK {
		t.Fatalf("delete_job failed: %s", delResps[0].Error)
	}
	pruned := restarted.callID(t, "pruned-get", "tasks/get", map[string]any{"_meta": tasksMeta("task-sess"), "taskId": taskID})
	if code, msg := errorOf(t, pruned); code != -32602 || !strings.Contains(msg, "Unknown task:") {
		t.Fatalf("tasks/get after job row deletion = %v %q", code, msg)
	}

	// 6. CAVE_TOOLS_TASKS=0 disables the extension and task wrapping.
	offRoot := tempSandbox(t)
	off := startMCPClient(t, offRoot, map[string]string{
		"DELIVERY_PROBE_PIGGYBACK": "0",
		"CAVE_TOOLS_TASKS":         "0",
		"CAVE_TOOLS_TASK_AFTER_MS": "100",
	})
	defer off.close()
	off.initLegacy(t)
	discover := resultOf(t, off.callID(t, "disc", "server/discover", map[string]any{"_meta": tasksMeta("s")}))
	caps, _ := discover["capabilities"].(map[string]any)
	if _, has := caps["extensions"]; has {
		t.Fatalf("disabled discover advertised extensions: %v", caps)
	}
	taskCall := resultOf(t, off.callTool(t, "off1", "cave__bash", map[string]any{"delay_ms": 0, "text": "off"}, tasksMeta("s")))
	if taskCall["resultType"] == "task" {
		t.Fatalf("disabled server returned a task: %v", taskCall)
	}
	startOff := resultOf(t, off.callTool(t, "off2", "cave__bash_start", map[string]any{"command": "printf off-done"}, tasksMeta("s")))
	if startOff["resultType"] == "task" || !strings.Contains(firstText(t, startOff), "Background job started") {
		t.Fatalf("disabled server wrapped bash_start: %v", startOff)
	}
}

func firstText(t *testing.T, result map[string]any) string {
	t.Helper()
	texts := contentTexts(t, result)
	if len(texts) == 0 {
		return ""
	}
	return texts[0]
}
