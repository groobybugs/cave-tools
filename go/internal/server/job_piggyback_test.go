package server

import (
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	callruntime "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

var piggyJobIDRE = regexp.MustCompile(`(?m)^jobId: (\S+)$`)
var piggyLogPathRE = regexp.MustCompile(`(?m)^logPath: (\S+)$`)

func startPiggybackPipe(t *testing.T, env map[string]string) *mcpPipe {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("piggyback tests use POSIX shell commands")
	}
	for _, key := range []string{
		"CAVE_TOOLS_JOB_NOTIFY",
		"CAVE_TOOLS_JOB_PIGGYBACK",
		"CAVE_TOOLS_JOB_NOTIFY_MODE",
		"CAVE_TOOLS_JOB_NOTIFY_OUTPUT",
		"OPENCODE",
		"OPENCODE_CONFIG_DIR",
		"OPENCODE_DB",
		"OPENCODE_DB_PATH",
		"CODEX_HOME",
		"CODEX_THREAD_ID",
		"CODEX_SANDBOX",
		"CODEX_CI",
		"CURSOR_TASK_ID",
		"CURSOR_AGENT",
		"CURSOR_SESSION_ID",
		"CURSOR_TRACE_ID",
		"CLAUDECODE",
		"CLAUDE_CODE_ENTRYPOINT",
		"CLAUDE_CODE_SESSION_ID",
		"CLAUDE_CODE_SUBAGENT",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("CAVE_TOOLS_DAEMON", "0")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	t.Setenv("CAVE_TOOLS_METRICS", "off")
	t.Setenv("CAVE_TOOLS_TASKS", "1")
	for key, value := range env {
		t.Setenv(key, value)
	}
	pipe := startMCPPipe(t)
	pipe.initialize(t)
	return pipe
}

func piggySession(t *testing.T, suffix string) string {
	t.Helper()
	return "pig-" + strings.ReplaceAll(t.Name(), "/", "-") + "-" + suffix
}

func piggyMeta(sessionID, host string) map[string]any {
	meta := map[string]any{"sessionID": sessionID}
	switch host {
	case "opencode":
		meta["ai.opencode/sessionID"] = sessionID
	case "codex":
		meta["io.modelcontextprotocol/clientInfo"] = map[string]any{"name": "codex", "version": "1"}
	case "cursor":
		meta["io.modelcontextprotocol/clientInfo"] = map[string]any{"name": "cursor", "version": "1"}
	}
	return meta
}

func piggyCall(t *testing.T, pipe *mcpPipe, id int, name string, args map[string]any, meta map[string]any) (map[string]any, []map[string]any) {
	t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	if meta != nil {
		params["_meta"] = meta
	}
	pipe.write(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params":  params,
	})
	var notifications []map[string]any
	for {
		message := pipe.read(t)
		if rawID, ok := message["id"].(float64); ok && int(rawID) == id {
			return message, notifications
		}
		if method, _ := message["method"].(string); method == "notifications/progress" {
			notifications = append(notifications, message)
			continue
		}
		t.Fatalf("unexpected MCP frame while waiting for id %d: %#v", id, message)
	}
}

func piggyTexts(t *testing.T, result map[string]any) []string {
	t.Helper()
	rawContent, ok := result["content"].([]any)
	if !ok {
		t.Fatalf("result content = %#v", result)
	}
	texts := make([]string, len(rawContent))
	for i, raw := range rawContent {
		block, ok := raw.(map[string]any)
		if !ok || block["type"] != "text" {
			t.Fatalf("content[%d] = %#v", i, raw)
		}
		text, _ := block["text"].(string)
		texts[i] = text
	}
	return texts
}

func piggyStartJob(t *testing.T, pipe *mcpPipe, id int, sessionID, host, command string) (string, string) {
	t.Helper()
	response, _ := piggyCall(t, pipe, id, "cave__bash_start", map[string]any{
		"command":     command,
		"description": "piggyback test job",
	}, piggyMeta(sessionID, host))
	result := resultOf(t, response)
	if result["isError"] == true {
		t.Fatalf("bash_start failed: %#v", result)
	}
	text := strings.Join(piggyTexts(t, result), "\n")
	jobMatch := piggyJobIDRE.FindStringSubmatch(text)
	if jobMatch == nil {
		t.Fatalf("no jobId in start result: %q", text)
	}
	logMatch := piggyLogPathRE.FindStringSubmatch(text)
	if logMatch == nil {
		t.Fatalf("no logPath in start result: %q", text)
	}
	return jobMatch[1], logMatch[1]
}

func piggyWaitTerminal(t *testing.T, jobID string) *storage.JobRecord {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		job, err := callruntime.GetJobInfo(jobID)
		if err != nil {
			t.Fatalf("GetJobInfo(%s): %v", jobID, err)
		}
		if job != nil && job.State != storage.JobRunning {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s did not finish: %#v", jobID, job)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func piggyRead(t *testing.T, pipe *mcpPipe, id int, sessionID, host, path string) map[string]any {
	t.Helper()
	response, _ := piggyCall(t, pipe, id, "cave__read", map[string]any{
		"file_path": path,
	}, piggyMeta(sessionID, host))
	return resultOf(t, response)
}

func piggyReadFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(path, []byte("read-ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestJobPiggybackGenericHostRedactedTail(t *testing.T) {
	pipe := startPiggybackPipe(t, nil)
	path := piggyReadFixture(t)
	session := piggySession(t, "generic")
	secret := "token=0123456789abcdef0123456789abcdef"
	command := "printf '" + secret + "\\nkept-tail\\n'; exit 7"
	jobID, logPath := piggyStartJob(t, pipe, 2, session, "unknown", command)
	piggyWaitTerminal(t, jobID)

	response, _ := piggyCall(t, pipe, 3, "cave__read", map[string]any{"file_path": path}, piggyMeta(session, "unknown"))
	result := resultOf(t, response)
	if result["isError"] == true {
		t.Fatalf("read result = %#v", result)
	}
	texts := piggyTexts(t, result)
	if len(texts) != 2 {
		t.Fatalf("content blocks = %d, want 2: %#v", len(texts), texts)
	}
	if texts[0] != "read-ok\n" {
		t.Fatalf("content[0] changed: %q", texts[0])
	}
	block := texts[1]
	if !strings.HasPrefix(block, "[cave-job completed]\n") {
		t.Fatalf("completion block = %q", block)
	}
	if !strings.Contains(block, "cave job "+jobID+" exited with exit code 7") {
		t.Fatalf("missing exited header: %q", block)
	}
	if !strings.Contains(block, "kept-tail") || !strings.Contains(block, "REDACTED") {
		t.Fatalf("tail was not included/redacted: %q", block)
	}
	dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
	for _, forbidden := range []string{secret, "printf", logPath, dataDir, "# cave-job", "# command:"} {
		if forbidden != "" && strings.Contains(block, forbidden) {
			t.Fatalf("completion block leaked %q: %q", forbidden, block)
		}
	}

	// The job was removed from the pending set: the next call has no block.
	again, _ := piggyCall(t, pipe, 4, "cave__read", map[string]any{"file_path": path}, piggyMeta(session, "unknown"))
	if got := len(piggyTexts(t, resultOf(t, again))); got != 1 {
		t.Fatalf("reported job twice: %d blocks", got)
	}
}

func TestJobPiggybackHostAutoAndOverride(t *testing.T) {
	pipe := startPiggybackPipe(t, nil)
	path := piggyReadFixture(t)
	for i, host := range []string{"opencode", "codex", "cursor"} {
		session := piggySession(t, host)
		jobID, _ := piggyStartJob(t, pipe, 10+i*2, session, host, "printf done")
		piggyWaitTerminal(t, jobID)
		result := piggyRead(t, pipe, 11+i*2, session, host, path)
		texts := piggyTexts(t, result)
		if len(texts) != 1 {
			t.Fatalf("auto must skip %s: %#v", host, texts)
		}
	}

	t.Setenv("CAVE_TOOLS_JOB_PIGGYBACK", "1")
	session := piggySession(t, "codex-forced")
	jobID, _ := piggyStartJob(t, pipe, 30, session, "codex", "printf forced")
	piggyWaitTerminal(t, jobID)
	result := piggyRead(t, pipe, 31, session, "codex", path)
	texts := piggyTexts(t, result)
	if len(texts) != 2 || !strings.Contains(texts[1], "cave job "+jobID+" exited with exit code 0") {
		t.Fatalf("CAVE_TOOLS_JOB_PIGGYBACK=1 did not force codex notification: %#v", texts)
	}
}

func TestJobPiggybackDisabledSwitches(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
	}{
		{name: "piggyback-off", env: map[string]string{"CAVE_TOOLS_JOB_PIGGYBACK": "0"}},
		{name: "notify-off", env: map[string]string{"CAVE_TOOLS_JOB_NOTIFY": "off"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pipe := startPiggybackPipe(t, tc.env)
			path := piggyReadFixture(t)
			session := piggySession(t, tc.name)
			jobID, _ := piggyStartJob(t, pipe, 2, session, "unknown", "printf disabled")
			piggyWaitTerminal(t, jobID)
			result := piggyRead(t, pipe, 3, session, "unknown", path)
			if texts := piggyTexts(t, result); len(texts) != 1 {
				t.Fatalf("disabled switch still notified: %#v", texts)
			}
		})
	}
}

func TestJobPiggybackFailuresModeAndOutputOff(t *testing.T) {
	t.Run("failures mode", func(t *testing.T) {
		pipe := startPiggybackPipe(t, map[string]string{"CAVE_TOOLS_JOB_NOTIFY_MODE": "failures"})
		path := piggyReadFixture(t)
		session := piggySession(t, "failures")
		okID, _ := piggyStartJob(t, pipe, 2, session, "unknown", "printf ok")
		piggyWaitTerminal(t, okID)
		failID, _ := piggyStartJob(t, pipe, 3, session, "unknown", "printf bad; exit 7")
		piggyWaitTerminal(t, failID)
		result := piggyRead(t, pipe, 4, session, "unknown", path)
		texts := piggyTexts(t, result)
		if len(texts) != 2 {
			t.Fatalf("blocks = %d, want 2: %#v", len(texts), texts)
		}
		if strings.Contains(texts[1], okID) {
			t.Fatalf("success job notified in failures mode: %q", texts[1])
		}
		if !strings.Contains(texts[1], "cave job "+failID+" exited with exit code 7") {
			t.Fatalf("failed job missing: %q", texts[1])
		}
		if !strings.Contains(texts[1], "bad") {
			t.Fatalf("failed job tail missing: %q", texts[1])
		}
	})

	t.Run("output off", func(t *testing.T) {
		pipe := startPiggybackPipe(t, map[string]string{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "off"})
		path := piggyReadFixture(t)
		session := piggySession(t, "output-off")
		jobID, _ := piggyStartJob(t, pipe, 2, session, "unknown", "printf hidden-tail; exit 4")
		piggyWaitTerminal(t, jobID)
		result := piggyRead(t, pipe, 3, session, "unknown", path)
		texts := piggyTexts(t, result)
		if len(texts) != 2 {
			t.Fatalf("blocks = %d, want 2: %#v", len(texts), texts)
		}
		want := "[cave-job completed]\ncave job " + jobID + " exited with exit code 4"
		if texts[1] != want {
			t.Fatalf("output=off block = %q, want %q", texts[1], want)
		}
		if strings.Contains(texts[1], "hidden-tail") {
			t.Fatalf("output=off leaked tail: %q", texts[1])
		}
	})
}

func TestJobPiggybackStatusAndStopExplicitSuppress(t *testing.T) {
	pipe := startPiggybackPipe(t, nil)
	path := piggyReadFixture(t)
	session := piggySession(t, "suppress")

	// Explicit status check removes the job without re-reporting it.
	checkedID, _ := piggyStartJob(t, pipe, 2, session, "unknown", "printf checked")
	piggyWaitTerminal(t, checkedID)
	statusResp, _ := piggyCall(t, pipe, 3, "cave__bash_status", map[string]any{"jobId": checkedID}, piggyMeta(session, "unknown"))
	statusTexts := piggyTexts(t, resultOf(t, statusResp))
	if len(statusTexts) != 1 || strings.Contains(statusTexts[0], "[cave-job completed]") {
		t.Fatalf("explicit status response = %#v", statusTexts)
	}
	afterStatus := piggyRead(t, pipe, 4, session, "unknown", path)
	if texts := piggyTexts(t, afterStatus); len(texts) != 1 {
		t.Fatalf("checked job was re-reported: %#v", texts)
	}

	// Explicit stop removes the job and killed jobs are never reported.
	stoppedID, _ := piggyStartJob(t, pipe, 5, session, "unknown", "sleep 30")
	stopResp, _ := piggyCall(t, pipe, 6, "cave__bash_stop", map[string]any{"jobId": stoppedID}, piggyMeta(session, "unknown"))
	stopTexts := piggyTexts(t, resultOf(t, stopResp))
	if len(stopTexts) != 1 || strings.Contains(stopTexts[0], "[cave-job completed]") {
		t.Fatalf("explicit stop response = %#v", stopTexts)
	}
	afterStop := piggyRead(t, pipe, 7, session, "unknown", path)
	if texts := piggyTexts(t, afterStop); len(texts) != 1 {
		t.Fatalf("stopped job was reported: %#v", texts)
	}
}

func TestJobPiggybackSkipsTasksBackedStart(t *testing.T) {
	pipe := startPiggybackPipe(t, nil)
	path := piggyReadFixture(t)
	session := piggySession(t, "tasks")
	meta := requestMeta(true)
	meta["sessionID"] = session
	response, _ := piggyCall(t, pipe, 2, "cave__bash_start", map[string]any{
		"command":     "printf task-done",
		"description": "tasks piggyback",
	}, meta)
	result := resultOf(t, response)
	if result["resultType"] != "task" {
		t.Fatalf("tasks bash_start result = %#v", result)
	}
	jobID, _ := result["jobId"].(string)
	if jobID == "" {
		t.Fatalf("task handle missing jobId: %#v", result)
	}
	piggyWaitTerminal(t, jobID)
	readResult := piggyRead(t, pipe, 3, session, "unknown", path)
	if texts := piggyTexts(t, readResult); len(texts) != 1 {
		t.Fatalf("tasks-backed start was registered for piggyback: %#v", texts)
	}
}

func TestBashStatusWaitClampAndProgress(t *testing.T) {
	oldInterval := callruntime.ProgressInterval
	callruntime.ProgressInterval = 25 * time.Millisecond
	t.Cleanup(func() { callruntime.ProgressInterval = oldInterval })

	pipe := startPiggybackPipe(t, nil)
	session := piggySession(t, "progress")
	jobID, _ := piggyStartJob(t, pipe, 2, session, "unknown", "sleep 0.5")

	meta := piggyMeta(session, "unknown")
	meta["progressToken"] = "tok-progress"
	started := time.Now()
	response, notifications := piggyCall(t, pipe, 3, "cave__bash_status", map[string]any{
		"jobId": jobID,
		"wait":  999,
	}, meta)
	elapsed := time.Since(started)
	result := resultOf(t, response)
	if result["isError"] == true {
		t.Fatalf("bash_status failed: %#v", result)
	}
	texts := piggyTexts(t, result)
	if len(texts) != 1 || !strings.Contains(texts[0], "exited (code 0)") {
		t.Fatalf("status result = %#v", texts)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("bash_status wait did not exit promptly: %v", elapsed)
	}
	if len(notifications) == 0 {
		t.Fatal("no notifications/progress emitted while waiting")
	}
	for i, note := range notifications {
		if note["method"] != "notifications/progress" {
			t.Fatalf("notification[%d] = %#v", i, note)
		}
		params, ok := note["params"].(map[string]any)
		if !ok {
			t.Fatalf("notification[%d] params = %#v", i, note["params"])
		}
		if params["progressToken"] != "tok-progress" {
			t.Fatalf("notification[%d] token = %#v", i, params["progressToken"])
		}
		if params["total"] != float64(300) {
			t.Fatalf("notification[%d] total = %#v, want 300 (clamped)", i, params["total"])
		}
		progress, _ := params["progress"].(float64)
		if progress <= 0 || progress > 300 {
			t.Fatalf("notification[%d] progress = %#v", i, params["progress"])
		}
		if params["message"] != "Waiting for cave job "+jobID {
			t.Fatalf("notification[%d] message = %#v", i, params["message"])
		}
	}
}
