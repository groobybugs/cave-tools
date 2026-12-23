//go:build parityblood

package delivery

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sharedDataDirPath() string { return filepath.Join(baseRootDir, "shared", "data") }

func sharedReqEnv(extra map[string]any) map[string]any {
	env := map[string]any{
		"HOME":                filepath.Join(baseRootDir, "shared", "home"),
		"CAVE_TOOLS_DATA_DIR": sharedDataDirPath(),
		"CLAUDE_CONFIG_DIR":   filepath.Join(baseRootDir, "shared", "claude"),
		"CAVE_TOOLS_DAEMON":   "0",
		"CAVE_TOOLS_TASKS":    "1",
	}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

func writeRaw(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func seedBoth(t *testing.T, env map[string]any, job map[string]any) {
	t.Helper()
	mustCall(t, sharedGo, "seed_job", map[string]any{"env": env, "job": job})
	mustCall(t, sharedBlood, "seed_job", map[string]any{"env": env, "job": job})
}

func newJobMap(id string) map[string]any {
	return map[string]any{
		"jobId": id, "pid": 123, "sessionId": "sess-a", "command": "echo hi",
		"startedAt": int64(1000), "endedAt": int64(2000), "exitCode": int64(0),
		"state": "exited", "logPath": "",
	}
}

func TestFileTailAndSummaryParity(t *testing.T) {
	dir := filepath.Join(baseRootDir, "files")
	_ = os.MkdirAll(dir, 0o700)
	secret := "token=0123456789abcdef0123456789abcdef"
	dataDir := sharedDataDirPath()

	logCases := []struct {
		name string
		data []byte
	}{
		{"empty", []byte{}},
		{"header-only", []byte("# cave-job j1\n# command: echo hi\n# started: now\n\n")},
		{"normal", []byte("# cave-job j1\n# command: echo hi\n# started: now\n\nhello\nworld\n")},
		{"crlf", []byte("# cave-job j1\r\n# command: echo hi\r\n# started: now\r\n\r\nline1\r\nline2\r\n")},
		{"secret", []byte("Authorization: Bearer sk-live-abc123xyz789secret\n" + secret + "\nplain\n")},
		{"bom", []byte("\xef\xbb\xbfbom-line\nnext\n")},
		{"invalid-utf8", []byte{'a', 0xff, 0xfe, 'b', '\n', 0xc3, 0x28, '\n', 0xe2, 0x82, 0x28, '\n'}},
		{"many-lines", []byte(strings.Repeat("line\n", 40))},
		{"long-lines", []byte(strings.Repeat("x", 300) + "\n" + strings.Repeat("é", 300) + "\n" + strings.Repeat("😀", 300) + "\n")},
		{"long-body", []byte(strings.Repeat("abcdefghij", 250))},
		{"header-gap", []byte("# cave-job j1\n# started: now\n# custom\nbody\n")},
		{"preserve-blank", []byte("a\n\n \n\t\nb\n")},
		{"utf16-split", []byte(strings.Repeat("a", 230) + "😀" + strings.Repeat("b", 300) + "\n")},
		{"path-and-command", []byte("cmd echo hi\npath " + filepath.Join(dir, "race.log") + "\ndata " + dataDir + "\nok\n")},
		{"body-suffix", func() []byte {
			var bb bytes.Buffer
			for i := 0; i < 100; i++ {
				bb.WriteString(fmt.Sprintf("row-%03d %s\n", i, strings.Repeat("x", 30)))
			}
			return bb.Bytes()
		}()},
		{"emoji-lines", func() []byte {
			var bb bytes.Buffer
			for i := 0; i < 30; i++ {
				bb.WriteString(fmt.Sprintf("e%02d ", i))
				bb.WriteString(strings.Repeat("😀", 40))
				bb.WriteString("\n")
			}
			return bb.Bytes()
		}()},
		{"partial-first-line", func() []byte {
			return append(bytes.Repeat([]byte("q"), 20000), []byte("\nkept-after-cut\n")...)
		}()},
		{"bom-crlf-invalid", []byte("\xef\xbb\xbfcaf\xc3\xa9\r\n\xff\xfe\xe2\x82\x28\r\nend\r\n")},
	}
	for _, tc := range logCases {
		path := filepath.Join(dir, "log-"+tc.name+".log")
		writeRaw(t, path, tc.data)
		job := newJobMap("j-" + tc.name)
		job["logPath"] = path
		job["command"] = "echo hi"
		for _, mode := range []string{"all", "off", "failures"} {
			env := sharedReqEnv(map[string]any{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": mode})
			compareExact(t, "bounded_job_tail/"+tc.name+"/"+mode, sharedGo, sharedBlood, "bounded_job_tail", map[string]any{"env": env, "job": job})
			compareExact(t, "format_job_summary/"+tc.name+"/"+mode, sharedGo, sharedBlood, "format_job_summary", map[string]any{"env": env, "job": job})
		}
	}

	// Missing, symlink, directory log paths.
	missing := newJobMap("j-missing")
	missing["logPath"] = filepath.Join(dir, "does-not-exist.log")
	compareExact(t, "missing-log", sharedGo, sharedBlood, "bounded_job_tail", map[string]any{"env": sharedReqEnv(nil), "job": missing})
	compareExact(t, "missing-log-summary", sharedGo, sharedBlood, "format_job_summary", map[string]any{"env": sharedReqEnv(nil), "job": missing})

	realLog := filepath.Join(dir, "symlink-target.log")
	writeRaw(t, realLog, []byte("target body\n"))
	link := filepath.Join(dir, "symlink.log")
	_ = os.Symlink(realLog, link)
	linkJob := newJobMap("j-link")
	linkJob["logPath"] = link
	compareExact(t, "symlink-log", sharedGo, sharedBlood, "bounded_job_tail", map[string]any{"env": sharedReqEnv(nil), "job": linkJob})

	dirLog := filepath.Join(dir, "dir-log")
	_ = os.MkdirAll(dirLog, 0o700)
	dirJob := newJobMap("j-dir")
	dirJob["logPath"] = dirLog
	compareExact(t, "dir-log", sharedGo, sharedBlood, "bounded_job_tail", map[string]any{"env": sharedReqEnv(nil), "job": dirJob})

	// Big log: tail is bounded to the final 16 KiB and then 20 lines / 1500 chars.
	big := make([]byte, 0, 200000)
	for i := 0; i < 5000; i++ {
		big = append(big, []byte(fmt.Sprintf("line-%04d %s\n", i, strings.Repeat("x", 20)))...)
	}
	bigPath := filepath.Join(dir, "big.log")
	writeRaw(t, bigPath, big)
	bigJob := newJobMap("j-big")
	bigJob["logPath"] = bigPath
	bigJob["command"] = ""
	compareExact(t, "big-tail", sharedGo, sharedBlood, "bounded_job_tail", map[string]any{"env": sharedReqEnv(nil), "job": bigJob})
	compareExact(t, "big-summary", sharedGo, sharedBlood, "format_job_summary", map[string]any{"env": sharedReqEnv(nil), "job": bigJob})

	// Job states and exit codes for format_job_summary.
	stateCases := []map[string]any{
		{"jobId": "e0", "state": "exited", "exitCode": 0, "signal": nil, "logPath": ""},
		{"jobId": "e1", "state": "exited", "exitCode": 7, "signal": nil, "logPath": ""},
		{"jobId": "enil", "state": "exited", "exitCode": nil, "signal": nil, "logPath": ""},
		{"jobId": "esig", "state": "exited", "exitCode": 0, "signal": "SIGKILL", "logPath": ""},
		{"jobId": "eempty", "state": "exited", "exitCode": 0, "signal": "", "logPath": ""},
		{"jobId": "lost", "state": "lost", "exitCode": nil, "signal": nil, "logPath": ""},
		{"jobId": "killed", "state": "killed", "exitCode": nil, "signal": nil, "logPath": ""},
		{"jobId": "weird", "state": "weird", "exitCode": 1, "signal": nil, "logPath": ""},
	}
	for _, job := range stateCases {
		for _, mode := range []string{"all", "off", "failures"} {
			env := sharedReqEnv(map[string]any{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": mode})
			compareExact(t, "state-summary", sharedGo, sharedBlood, "format_job_summary", map[string]any{"env": env, "job": job})
		}
	}
	// Secret redaction in tail.
	secretPath := filepath.Join(dir, "secret.log")
	writeRaw(t, secretPath, []byte("Authorization: Bearer supersecret123456789\npassword = \"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"\n"))
	secretJob := newJobMap("j-secret")
	secretJob["logPath"] = secretPath
	secretJob["command"] = ""
	compareExact(t, "secret-tail", sharedGo, sharedBlood, "bounded_job_tail", map[string]any{"env": sharedReqEnv(nil), "job": secretJob})
}

func TestApplyPiggybackParity(t *testing.T) {
	dir := filepath.Join(baseRootDir, "apply")
	_ = os.MkdirAll(dir, 0o700)
	env := sharedReqEnv(nil)

	// Seed two exited jobs with logs.
	mkJob := func(id string, exit int64, body string) {
		logPath := filepath.Join(dir, id+".log")
		writeRaw(t, logPath, []byte(body))
		job := map[string]any{
			"jobId": id, "pid": 10, "sessionId": "sess-a", "command": "cmd-" + id,
			"startedAt": int64(1000), "endedAt": int64(2000), "exitCode": exit,
			"state": "exited", "logPath": logPath,
		}
		seedBoth(t, env, job)
	}
	mkJob("job-a", 0, "alpha output\n")
	mkJob("job-b", 7, "beta output\n")
	mkJob("job-c", 3, "gamma output\n")

	paramsForSession := func(tool string, args map[string]any, session string) string {
		b, _ := json.Marshal(map[string]any{"name": tool, "arguments": args, "_meta": map[string]any{"sessionID": session}})
		return string(b)
	}
	paramsFor := func(tool string, args map[string]any) string {
		return paramsForSession(tool, args, "sess-a")
	}
	toolResult := func(text string) map[string]any {
		return map[string]any{"is_tool": true, "content": []any{map[string]any{"type": "text", "text": text}}}
	}

	reset := func() {
		mustCall(t, sharedGo, "piggyback_reset", map[string]any{})
		mustCall(t, sharedBlood, "piggyback_reset", map[string]any{})
	}

	// Register job-a, drain on an ordinary successful call.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-a"})
	}
	call := func(label string, result map[string]any, paramsRaw string, extraEnv map[string]any, clientName string) {
		t.Helper()
		e := sharedReqEnv(extraEnv)
		args := map[string]any{"env": e, "result": result, "params_raw": paramsRaw, "client_name": clientName}
		compareExact(t, label, sharedGo, sharedBlood, "apply_job_piggyback", args)
		compareExact(t, label+"/pending", sharedGo, sharedBlood, "piggyback_pending", map[string]any{"env": e, "session_id": "sess-a"})
	}
	call("drain-on-read", toolResult("read-ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Second call has no notice (exactly once).
	call("second-call", toolResult("read-again\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Bash_start result registers new job (after draining prior pending).
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-b"})
	}
	startRes := map[string]any{"is_tool": true, "content": []any{map[string]any{"type": "text", "text": "Background job started\njobId: job-c\n"}}}
	call("bash-start-register", startRes, paramsFor("cave__bash_start", map[string]any{"command": "x"}), nil, "")
	// Now job-b was drained and reported; job-c is pending.
	call("after-start", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Failed bash_start result: drain still delivers, no registration.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-a"})
	}
	errStart := map[string]any{"is_tool": true, "is_error": true, "content": []any{map[string]any{"type": "text", "text": "Background job started\njobId: job-c\n"}}}
	call("error-start", errStart, paramsFor("cave__bash_start", map[string]any{"command": "x"}), nil, "")
	call("after-error-start", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")
	call("no-registration-leak", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Non-tool result (task handle) passes through unchanged and does not drain.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-a"})
	}
	call("task-handle", map[string]any{"is_tool": false}, paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")
	call("after-task-handle", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Explicit bash_status with jobId removes it and does not drain other jobs.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		for _, id := range []string{"job-a", "job-b"} {
			mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": id})
		}
	}
	call("status-remove", toolResult("status\n"), paramsFor("cave__bash_status", map[string]any{"jobId": "job-a"}), nil, "")
	// bash_stop with missing jobId falls through to drain.
	call("stop-noid-drains", toolResult("stopped\n"), paramsFor("cave__bash_stop", map[string]any{}), nil, "")

	// Explicit bash_stop with jobId removes it.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-b"})
	}
	call("stop-remove", toolResult("stopped\n"), paramsFor("cave__bash_stop", map[string]any{"jobId": "job-b"}), nil, "")
	call("after-stop-remove", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// jobId argument coercions: number, bool, null, array, object.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-a"})
	}
	call("status-numeric-id", toolResult("s\n"), paramsFor("cave__bash_status", map[string]any{"jobId": float64(42)}), nil, "")
	call("drain-after-numeric", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Host detection switches.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-a"})
	}
	call("codex-auto-disabled", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "codex")
	call("codex-forced", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), map[string]any{"CAVE_TOOLS_JOB_PIGGYBACK": "1"}, "codex")

	// Non-tool result with disabled host still unchanged.
	reset()
	call("unknown-tool", toolResult("ok\n"), `{"name":"not_a_tool","arguments":{}}`, nil, "")
	call("empty-params", toolResult("ok\n"), "", nil, "")
	call("bad-args", toolResult("ok\n"), `{"name":"cave__read","arguments":[1,2]}`, nil, "")

	// Error tool result still receives the notice.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-b"})
	}
	errRes := map[string]any{"is_tool": true, "is_error": true, "content": []any{map[string]any{"type": "text", "text": "tool failed\n"}}}
	call("error-result-gets-notice", errRes, paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Missing job id is dropped silently (no summary) and cleared from pending.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-does-not-exist"})
	}
	call("missing-job-drain", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Killed jobs are dropped silently and never reported.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "seed_job", map[string]any{"env": env, "job": map[string]any{
			"jobId": "job-killed", "pid": 10, "sessionId": "sess-a", "command": "sleep",
			"startedAt": int64(1000), "endedAt": int64(2000), "exitCode": nil, "state": "killed", "logPath": "",
		}})
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-killed"})
	}
	call("killed-job-drain", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Multiple content blocks and metadata are preserved.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-a"})
	}
	multi := map[string]any{
		"is_tool": true,
		"content": []any{
			map[string]any{"type": "text", "text": "first"},
			map[string]any{"type": "image", "data": "aGk=", "mimeType": "image/png"},
			map[string]any{"type": "resource", "uri": "file:///x", "mimeType": "text/plain", "blob": "aGk="},
		},
		"meta": map[string]any{"k": "v"},
	}
	call("multi-content", multi, paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Failures-only mode reports only failed jobs (successful jobs are dropped too).
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-a"})
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-b"})
	}
	call("failures-mode", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), map[string]any{"CAVE_TOOLS_JOB_NOTIFY_MODE": "failures"}, "")
	call("failures-mode-after", toolResult("ok\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Multiple summaries keep registration order and are separated by blank lines.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		for _, id := range []string{"job-c", "job-a", "job-b"} {
			mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": id})
		}
	}
	multiArgs := map[string]any{
		"env":         sharedReqEnv(nil),
		"result":      toolResult("base\n"),
		"params_raw":  paramsFor("cave__read", map[string]any{"file_path": "/x"}),
		"client_name": "",
	}
	goMulti := mustCall(t, sharedGo, "apply_job_piggyback", multiArgs)
	multiSummResp := mustCall(t, sharedBlood, "apply_job_piggyback", multiArgs)
	if strings.ReplaceAll(string(goMulti), `\ufffd`, "\ufffd") != strings.ReplaceAll(string(multiSummResp), `\ufffd`, "\ufffd") {
		t.Fatalf("multi summary parity:\n go:    %s\n blood: %s", goMulti, multiSummResp)
	}
	var multiSumm struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(multiSummResp, &multiSumm); err != nil {
		t.Fatal(err)
	}
	if len(multiSumm.Content) != 2 {
		t.Fatalf("multi summary content = %s", multiSummResp)
	}
	block := multiSumm.Content[1].Text
	if strings.Index(block, "job-c") < 0 || strings.Index(block, "job-a") < strings.Index(block, "job-c") || strings.Index(block, "job-b") < strings.Index(block, "job-a") {
		t.Fatalf("multi summary order wrong: %q", block)
	}
	if !strings.Contains(block, "\n\n") {
		t.Fatalf("multi summary not separated by blank line: %q", block)
	}
	compareExact(t, "multi-summary-pending", sharedGo, sharedBlood, "piggyback_pending", map[string]any{"env": sharedReqEnv(nil), "session_id": "sess-a"})

	// Session isolation: another session neither drains nor removes pending jobs.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-a"})
	}
	call("other-session-no-drain", toolResult("b\n"), paramsForSession("cave__read", map[string]any{"file_path": "/x"}, "sess-b"), nil, "")
	call("owner-session-drain", toolResult("a\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), nil, "")

	// Global disable keeps pending jobs for a later enabled call.
	reset()
	for _, p := range []*dlProc{sharedGo, sharedBlood} {
		mustCall(t, p, "piggyback_register", map[string]any{"env": env, "session_id": "sess-a", "job_id": "job-a"})
	}
	call("global-disabled", toolResult("d\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), map[string]any{"CAVE_TOOLS_JOB_PIGGYBACK": "0"}, "")
	call("global-reenabled", toolResult("e\n"), paramsFor("cave__read", map[string]any{"file_path": "/x"}), map[string]any{"CAVE_TOOLS_JOB_PIGGYBACK": "1"}, "")
}
