//go:build parityblood

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	testPresetKeyHex = "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"
	testFixedTimeNS  = "1700000000123456789"
)

func tasksEnv(after string) map[string]string {
	env := map[string]string{
		"CAVE_TOOLS_TASKS":           "1",
		"CAVE_MCP_FIXED_TIME_NS":     testFixedTimeNS,
		"CAVE_MCP_DETERMINISTIC_IDS": "1",
	}
	if after != "" {
		env["CAVE_TOOLS_TASK_AFTER_MS"] = after
	}
	return env
}

func taskRequestMeta(withTasks bool, sessionID string) string {
	caps := `{}`
	if withTasks {
		caps = `{"extensions":{"io.modelcontextprotocol/tasks":{}}}`
	}
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"tasks-test","version":"1"},"io.modelcontextprotocol/clientCapabilities":` + caps
	if sessionID != "" {
		meta += `,"sessionID":` + quoteJSON(sessionID)
	}
	return meta + `}`
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func bashCallLine(id any, command string, delayMs float64, withTasks bool, sessionID string) string {
	idJSON, _ := json.Marshal(id)
	return `{"jsonrpc":"2.0","id":` + string(idJSON) + `,"method":"tools/call","params":{` + taskRequestMeta(withTasks, sessionID) + `,"name":"cave__bash","arguments":{"text":` + quoteJSON(command) + `,"delay_ms":` + jsonNumber(delayMs) + `}}}`
}

func bashStartLine(id any, jobID string, withTasks bool, sessionID string, fail bool) string {
	idJSON, _ := json.Marshal(id)
	return `{"jsonrpc":"2.0","id":` + string(idJSON) + `,"method":"tools/call","params":{` + taskRequestMeta(withTasks, sessionID) + `,"name":"cave__bash_start","arguments":{"jobId":` + quoteJSON(jobID) + `,"start_fail":` + boolJSON(fail) + `}}}`
}

func jsonNumber(f float64) string {
	b, _ := json.Marshal(f)
	return string(b)
}

func boolJSON(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func tasksGetLine(id any, taskID string, withTasks bool, sessionID string) string {
	idJSON, _ := json.Marshal(id)
	return `{"jsonrpc":"2.0","id":` + string(idJSON) + `,"method":"tasks/get","params":{` + taskRequestMeta(withTasks, sessionID) + `,"taskId":` + quoteJSON(taskID) + `}}`
}

func tasksCancelLine(id any, taskID string, withTasks bool, sessionID string) string {
	idJSON, _ := json.Marshal(id)
	return `{"jsonrpc":"2.0","id":` + string(idJSON) + `,"method":"tasks/cancel","params":{` + taskRequestMeta(withTasks, sessionID) + `,"taskId":` + quoteJSON(taskID) + `}}`
}

func tasksUpdateLine(id any, taskID string, withTasks bool, sessionID string) string {
	idJSON, _ := json.Marshal(id)
	return `{"jsonrpc":"2.0","id":` + string(idJSON) + `,"method":"tasks/update","params":{` + taskRequestMeta(withTasks, sessionID) + `,"taskId":` + quoteJSON(taskID) + `,"inputResponses":{"a":1}}}`
}

func TestMCPTasksErrorsAndDisabled(t *testing.T) {
	p := newMCPPair(t, map[string]string{"CAVE_TOOLS_TASKS": "1"})
	p.initLegacy("2025-06-18")
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":2,"method":"tasks/get","params":[]}`,
		`{"jsonrpc":"2.0","id":3,"method":"tasks/get","params":{"taskId":123}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tasks/update","params":{}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tasks/cancel","params":{}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tasks/get","params":{"taskId":"nope","_meta":{"sessionID":"s1"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tasks/get","params":{"taskId":"missing"}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tasks/update","params":{"taskId":"missing"}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tasks/cancel","params":{"taskId":"missing"}}`,
	} {
		p.step(raw)
	}
	p.finishClean()

	// Disabled: extension not advertised, tasks methods absent, declared client gets plain results.
	p2 := newMCPPair(t, map[string]string{"CAVE_TOOLS_TASKS": "0"})
	p2.initLegacy("2025-06-18")
	discover := p2.step(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	if strings.Contains(discover, `"extensions"`) {
		t.Fatalf("disabled discover advertised extensions: %s", discover)
	}
	p2.step(bashCallLine(2, "quick", 0, true, ""))
	p2.step(bashStartLine(3, "job-disabled", true, "sess-disabled", false))
	p2.step(`{"jsonrpc":"2.0","id":4,"method":"tasks/get","params":{"taskId":"x"}}`)
	p2.finishClean()
}

func TestMCPTasksInMemoryLifecycle(t *testing.T) {
	p := newMCPPair(t, tasksEnv("100"))
	p.initLegacy("2025-06-18")

	// Fast call stays plain even for a task-declaring client.
	fast := p.step(bashCallLine("fast", "quick", 0, true, "sessA"))
	if strings.Contains(fast, `"resultType":"task"`) || !strings.Contains(fast, `"text":"quick"`) {
		t.Fatalf("fast task-eligible call = %s", fast)
	}
	// Non-eligible tool stays plain.
	nonEligible := p.step(`{"jsonrpc":"2.0","id":"ne","method":"tools/call","params":{` + taskRequestMeta(true, "sessA") + `,"name":"fixture_slow","arguments":{"delay_ms":0,"label":"plain"}}}`)
	if strings.Contains(nonEligible, `"resultType":"task"`) || !strings.Contains(nonEligible, `"text":"plain"`) {
		t.Fatalf("non-eligible task call = %s", nonEligible)
	}
	// Undeclared client stays plain.
	plain := p.step(bashCallLine("plain", "no-task", 0, false, "sessA"))
	if strings.Contains(plain, `"resultType":"task"`) || !strings.Contains(plain, `"text":"no-task"`) {
		t.Fatalf("undeclared client result = %s", plain)
	}

	// Long call becomes a task after 100ms.
	handle := p.step(bashCallLine("t1", "task-finished", 350, true, "sessA"))
	if !strings.Contains(handle, `"resultType":"task"`) || !strings.Contains(handle, `"taskId":"cave-00000000000000000000000000000001"`) || !strings.Contains(handle, `"status":"working"`) || !strings.Contains(handle, `"ttlMs":null`) || !strings.Contains(handle, `"pollIntervalMs":2000`) {
		t.Fatalf("task handle = %s", handle)
	}
	tid1 := "cave-00000000000000000000000000000001"
	working := p.step(tasksGetLine("g1", tid1, true, "sessA"))
	if !strings.Contains(working, `"status":"working"`) || !strings.Contains(working, `"pollIntervalMs":2000`) || !strings.Contains(working, `"ttlMs":null`) {
		t.Fatalf("tasks/get working = %s", working)
	}
	// Session scoping and modern meta on tasks/get.
	p.step(tasksGetLine("g2", tid1, true, "other"))
	p.step(tasksGetLine("g2l", tid1, false, "sessA"))
	time.Sleep(480 * time.Millisecond)
	completed := p.step(tasksGetLine("g3", tid1, true, "sessA"))
	if !strings.Contains(completed, `"status":"completed"`) || !strings.Contains(completed, `"text":"task-finished"`) || !strings.Contains(completed, `"ttlMs":3600000`) {
		t.Fatalf("completed task = %s", completed)
	}
	p.step(tasksUpdateLine("u1", tid1, true, "sessA"))
	p.step(tasksUpdateLine("u2", tid1, false, "sessA"))
	p.step(tasksCancelLine("c1", tid1, true, "sessA"))
	still := p.step(tasksGetLine("g4", tid1, false, "sessA"))
	if !strings.Contains(still, `"status":"completed"`) {
		t.Fatalf("cancelled completed task changed status: %s", still)
	}
	p.finishClean()
}

func TestMCPTasksFailureCancelAndThreshold(t *testing.T) {
	p := newMCPPair(t, tasksEnv("100"))
	p.initLegacy("2025-06-18")
	// Promoted failure task.
	raw := `{"jsonrpc":"2.0","id":"tf","method":"tools/call","params":{` + taskRequestMeta(true, "sessA") + `,"name":"cave__bash","arguments":{"text":"x","delay_ms":220,"fail_protocol":"boom-task"}}}`
	handle := p.step(raw)
	if !strings.Contains(handle, `"taskId":"cave-00000000000000000000000000000001"`) {
		t.Fatalf("fail handle = %s", handle)
	}
	tid := "cave-00000000000000000000000000000001"
	time.Sleep(340 * time.Millisecond)
	failed := p.step(tasksGetLine("gf", tid, true, "sessA"))
	if !strings.Contains(failed, `"status":"failed"`) || !strings.Contains(failed, `"code":-32603`) || !strings.Contains(failed, `"message":"boom-task"`) {
		t.Fatalf("failed task = %s", failed)
	}

	// Running task cancelled via tasks/cancel.
	raw2 := `{"jsonrpc":"2.0","id":"tc","method":"tools/call","params":{` + taskRequestMeta(true, "sessA") + `,"name":"cave__bash","arguments":{"text":"should-not","delay_ms":5000}}}`
	handle2 := p.step(raw2)
	if !strings.Contains(handle2, `"taskId":"cave-00000000000000000000000000000002"`) {
		t.Fatalf("cancel handle = %s", handle2)
	}
	tid2 := "cave-00000000000000000000000000000002"
	p.step(tasksCancelLine("ca", tid2, true, "sessA"))
	p.step(tasksCancelLine("ca2", tid2, true, "sessA"))
	cancelled := p.step(tasksGetLine("gc", tid2, true, "sessA"))
	if !strings.Contains(cancelled, `"status":"cancelled"`) {
		t.Fatalf("cancelled task = %s", cancelled)
	}

	// Request cancelled before promotion threshold: plain error result and no task minted.
	raw3 := `{"jsonrpc":"2.0","id":"pre","method":"tools/call","params":{` + taskRequestMeta(true, "sessA") + `,"name":"cave__bash","arguments":{"text":"early","delay_ms":400}}}`
	p.sendBoth(raw3)
	time.Sleep(25 * time.Millisecond)
	p.sendBoth(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"pre"}}`)
	gs, bs := p.recvBoth(3 * time.Second)
	compareRawLine(t, "pre-promotion cancel", gs, bs)
	if !strings.Contains(gs, `"context canceled"`) {
		t.Fatalf("pre-promotion cancel response = %s", gs)
	}
	// Threshold 0 still yields a task handle for an eligible call.
	p2 := newMCPPair(t, tasksEnv("0"))
	p2.initLegacy("2025-06-18")
	h0 := p2.step(bashCallLine("z", "zero", 300, true, "s"))
	if !strings.Contains(h0, `"resultType":"task"`) || !strings.Contains(h0, `"taskId":"cave-00000000000000000000000000000001"`) {
		t.Fatalf("zero threshold handle = %s", h0)
	}
	p2.finishClean()
	p.finishClean()
}

func TestMCPJobBackedTasks(t *testing.T) {
	extra := tasksEnv("100")
	extra["CAVE_MCP_PRESET_KEY_HEX"] = testPresetKeyHex
	p := newMCPPair(t, extra)
	// Verify both sides wrote the 0600, 32-byte capabilities key file.
	for _, side := range []procSide{p.goS, p.blood} {
		path := filepath.Join(side.dataDir, "jobs", "tasks.key")
		deadline := time.Now().Add(3 * time.Second)
		var info os.FileInfo
		var err error
		for {
			info, err = os.Stat(path)
			if err == nil || time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("%s tasks.key: %v (stderr=%q)", side.pc.label, err, side.pc.errBuf.String())
		}
		if info.Mode().Perm() != 0o600 || info.Size() != 32 {
			t.Fatalf("%s tasks.key mode=%04o size=%d", side.pc.label, info.Mode().Perm(), info.Size())
		}
		jobsInfo, err := os.Stat(filepath.Join(side.dataDir, "jobs"))
		if err != nil || jobsInfo.Mode().Perm() != 0o700 {
			t.Fatalf("%s jobs dir: info=%v err=%v", side.pc.label, jobsInfo, err)
		}
	}
	p.initLegacy("2025-06-18")
	handle := p.step(bashStartLine(1, "job-alpha", true, "js", false))
	if !strings.Contains(handle, `"resultType":"task"`) || !strings.Contains(handle, `"jobId":"job-alpha"`) || !strings.Contains(handle, `"status":"working"`) {
		t.Fatalf("job handle = %s", handle)
	}
	var hresp struct {
		Result struct {
			TaskID string `json:"taskId"`
			JobID  string `json:"jobId"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(handle), &hresp); err != nil {
		t.Fatal(err)
	}
	taskID := hresp.Result.TaskID
	if !strings.HasPrefix(taskID, "job-alpha.") || len(taskID) != len("job-alpha.")+64 || hresp.Result.JobID != "job-alpha" {
		t.Fatalf("unexpected job task id %q", taskID)
	}
	// Working snapshot, session ownership, raw jobId rejection.
	p.step(tasksGetLine("g1", taskID, true, "js"))
	p.step(tasksGetLine("g2", taskID, true, "other"))
	p.step(tasksGetLine("g3", "job-alpha", true, "js"))
	p.step(tasksUpdateLine("u1", taskID, true, "js"))

	// Change job state to exited via fixture tool; status result is rendered like bash_status.
	p.step(`{"jsonrpc":"2.0","id":"set","method":"tools/call","params":{"name":"fixture_job_set","arguments":{"jobId":"job-alpha","state":"exited"}}}`)
	exited := p.step(tasksGetLine("g4", taskID, true, "js"))
	if !strings.Contains(exited, `"status":"completed"`) || !strings.Contains(exited, `"text":"status for job-alpha state exited"`) || !strings.Contains(exited, `"ttlMs":3601500`) {
		t.Fatalf("exited job task = %s", exited)
	}
	// Other job states: killed, lost, unknown.
	for i, state := range []string{"killed", "lost", "weird"} {
		jobID := "job-" + state
		h := p.step(bashStartLine(100+i, jobID, true, "js", false))
		var hr struct {
			Result struct {
				TaskID string `json:"taskId"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(h), &hr); err != nil || hr.Result.TaskID == "" {
			t.Fatalf("job %s handle: %s err=%v", jobID, h, err)
		}
		p.step(`{"jsonrpc":"2.0","id":"set-` + state + `","method":"tools/call","params":{"name":"fixture_job_set","arguments":{"jobId":` + quoteJSON(jobID) + `,"state":` + quoteJSON(state) + `}}}`)
		got := p.step(tasksGetLine("get-"+state, hr.Result.TaskID, true, "js"))
		switch state {
		case "killed":
			if !strings.Contains(got, `"status":"cancelled"`) {
				t.Fatalf("killed job task = %s", got)
			}
		case "lost":
			if !strings.Contains(got, `"status":"failed"`) || !strings.Contains(got, `"message":"Background job lost: job-lost"`) {
				t.Fatalf("lost job task = %s", got)
			}
		default:
			if !strings.Contains(got, `"status":"failed"`) || !strings.Contains(got, `"message":"Unknown job state: weird"`) {
				t.Fatalf("weird job task = %s", got)
			}
		}
	}
	// Cancel running job task stops the job.
	h := p.step(bashStartLine("jc", "job-cancelme", true, "js", false))
	var jr struct {
		Result struct {
			TaskID string `json:"taskId"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(h), &jr); err != nil {
		t.Fatal(err)
	}
	p.step(tasksCancelLine("c1", jr.Result.TaskID, true, "js"))
	p.step(tasksGetLine("g2", jr.Result.TaskID, true, "js"))
	// Start failure keeps original error result; undeclared client gets plain result.
	fail := p.step(bashStartLine("jf", "job-fail", true, "js", true))
	if !strings.Contains(fail, `"isError":true`) || !strings.Contains(fail, `"text":"start failed"`) {
		t.Fatalf("start_fail result = %s", fail)
	}
	p.step(bashStartLine("jl", "job-legacy", false, "js", false))

	// Capability key failure (directory where tasks.key belongs) returns original direct result.
	for _, side := range []procSide{p.goS, p.blood} {
		keyPath := filepath.Join(side.dataDir, "jobs", "tasks.key")
		_ = os.RemoveAll(keyPath)
		if err := os.MkdirAll(keyPath, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// This pair already loaded the preset key successfully; fresh pair without preset key exercises failure.
	p2extra := map[string]string{"CAVE_TOOLS_TASKS": "1", "CAVE_MCP_FIXED_TIME_NS": testFixedTimeNS, "CAVE_MCP_DETERMINISTIC_IDS": "1"}
	p2 := newMCPPair(t, p2extra)
	p2.initLegacy("2025-06-18")
	for _, side := range []procSide{p2.goS, p2.blood} {
		keyPath := filepath.Join(side.dataDir, "jobs", "tasks.key")
		if err := os.MkdirAll(keyPath, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	keyFail := p2.step(bashStartLine("kf", "job-keyfail", true, "js", false))
	if !strings.Contains(keyFail, `"text":"Background job started\njobId: job-keyfail"`) || strings.Contains(keyFail, `"resultType":"task"`) {
		t.Fatalf("key failure result = %s", keyFail)
	}
	p2.finishClean()
	p.finishClean()
}
