//go:build parityblood

package bashjobsparity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func extractField(text, key string) string {
	marker := key + ": "
	at := strings.Index(text, marker)
	if at < 0 {
		return ""
	}
	rest := text[at+len(marker):]
	if end := strings.IndexByte(rest, '\n'); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

var (
	timestampRE      = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z`)
	durationAfterRE  = regexp.MustCompile(`after -?\d+s`)
	runningElapsedRE = regexp.MustCompile(`running \(-?\d+s elapsed, pid \d+\)`)
	nextCursorRE     = regexp.MustCompile(`next_cursor: \d+`)
	cursorRangeRE    = regexp.MustCompile(`cursor: \d+-\d+ of \d+ bytes`)
)

func normalizeRealText(text string, repl *strings.Replacer) string {
	text = repl.Replace(text)
	text = timestampRE.ReplaceAllString(text, "<TS>")
	text = durationAfterRE.ReplaceAllString(text, "after <DUR>")
	text = runningElapsedRE.ReplaceAllString(text, "running (<DUR> elapsed, pid <PID>)")
	text = nextCursorRE.ReplaceAllString(text, "next_cursor: <N>")
	text = cursorRangeRE.ReplaceAllString(text, "cursor: <A>-<B> of <SIZE> bytes")
	return text
}

type realResult struct {
	startNorm    string
	statusNorm   string
	stop1        string
	stop2        string
	stubbornStop string
	startText    string
	statusText   string
	stop1Raw     string
	stubbornRaw  string
	jobID        string
	pid          int64
	logPath      string
	shellGrace   time.Duration
}

func runCompletionSide(t *testing.T, d sideDirs, goSide bool) realResult {
	t.Helper()
	label := "blood"
	if goSide {
		label = "go"
	}
	session := openSide(t, d, goSide)
	defer session.close()

	startResp := sideCall(t, session, "handle_start", map[string]any{
		"command": "echo hello-bg", "description": "fast echo job", "__sessionId": "parity-real",
	})
	startText := resultText(t, sideResult(t, startResp))
	if resultIsError(t, sideResult(t, startResp)) {
		t.Fatalf("%s start returned error: %s", label, startText)
	}
	jobID := extractField(startText, "jobId")
	pid, _ := strconv.ParseInt(extractField(startText, "pid"), 10, 64)
	logPath := extractField(startText, "logPath")
	if jobID == "" || pid <= 0 || logPath == "" {
		t.Fatalf("%s bad start text: %q", label, startText)
	}
	statusResp := sideCall(t, session, "handle_status", map[string]any{"jobId": jobID, "wait": 5})
	statusText := resultText(t, sideResult(t, statusResp))
	if resultIsError(t, sideResult(t, statusResp)) {
		t.Fatalf("%s status returned error: %s", label, statusText)
	}
	if !strings.Contains(statusText, "exited (code 0)") || !strings.Contains(statusText, "hello-bg") {
		t.Fatalf("%s status text: %q", label, statusText)
	}
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("%s read log %s: %v", label, logPath, err)
	}
	if !strings.Contains(string(logData), "hello-bg") || !strings.Contains(string(logData), "# cave-job "+jobID) {
		t.Fatalf("%s log content: %q", label, string(logData))
	}
	if !waitProcGone(t, int(pid), 5*time.Second) {
		t.Fatalf("%s worker %d did not exit", label, pid)
	}
	// Reap the worker in the probe/helper process and observe killed/exited state.
	_ = sideCall(t, session, "handle_status", map[string]any{"jobId": jobID, "tail_lines": 0})
	repl := strings.NewReplacer(logPath, "<LOG>", jobID, "<JOB>", strconv.FormatInt(pid, 10), "<PID>")
	return realResult{
		startNorm:  normalizeRealText(startText, repl),
		statusNorm: normalizeRealText(statusText, repl),
		startText:  startText,
		statusText: statusText,
		jobID:      jobID,
		pid:        pid,
		logPath:    logPath,
	}
}

func TestRealJobCompletionParity(t *testing.T) {
	d := newSideDirs(t, "real-complete")
	goRes := runCompletionSide(t, d, true)
	bloodRes := runCompletionSide(t, d, false)
	if goRes.startNorm != bloodRes.startNorm {
		t.Fatalf("start text mismatch:\n go:   %q\n blood: %q", goRes.startNorm, bloodRes.startNorm)
	}
	if goRes.statusNorm != bloodRes.statusNorm {
		t.Fatalf("status text mismatch:\n go:   %q\n blood: %q", goRes.statusNorm, bloodRes.statusNorm)
	}
}

func runStopSide(t *testing.T, d sideDirs, goSide bool) realResult {
	t.Helper()
	label := "blood"
	if goSide {
		label = "go"
	}
	session := openSide(t, d, goSide)
	defer session.close()

	// 1. Long job stopped twice.
	longResp := sideCall(t, session, "handle_start", map[string]any{
		"command": "sleep 30", "description": "long job", "__sessionId": "parity-stop",
	})
	longText := resultText(t, sideResult(t, longResp))
	longID := extractField(longText, "jobId")
	longPid, _ := strconv.ParseInt(extractField(longText, "pid"), 10, 64)
	longLog := extractField(longText, "logPath")
	if longID == "" || longPid <= 0 || longLog == "" {
		t.Fatalf("%s bad long start: %q", label, longText)
	}
	stop1Resp := sideCall(t, session, "handle_stop", map[string]any{"jobId": longID})
	stop1 := resultText(t, sideResult(t, stop1Resp))
	if resultIsError(t, sideResult(t, stop1Resp)) {
		t.Fatalf("%s stop1 error: %s", label, stop1)
	}
	wantStop := longID + " killed (sent SIGTERM to process group " + strconv.FormatInt(longPid, 10) +
		"; SIGKILL follows in 3s if needed). Log: " + longLog
	if stop1 != wantStop {
		t.Fatalf("%s stop1 = %q, want %q", label, stop1, wantStop)
	}
	stop2Resp := sideCall(t, session, "handle_stop", map[string]any{"jobId": longID})
	stop2 := resultText(t, sideResult(t, stop2Resp))
	if stop2 != wantStop {
		t.Fatalf("%s stop2 = %q, want %q", label, stop2, wantStop)
	}
	if !waitProcGone(t, int(longPid), 5*time.Second) {
		t.Fatalf("%s long job pid %d still alive", label, longPid)
	}
	_ = sideCall(t, session, "handle_status", map[string]any{"jobId": longID, "tail_lines": 0})

	// 2. A job process that itself ignores SIGTERM is force-killed after the
	// 3s grace (the runtime escalation contract).
	stubID := "j-stubborn-" + label
	stubLog := filepath.Join(d.shared, "stubborn.log")
	stubStartResp := sideCall(t, session, "fixture_start_sigterm_job", map[string]any{
		"jobId": stubID, "sessionId": "parity-stop", "command": "trap '' TERM; sleep 30", "logPath": stubLog,
	})
	stubStartRaw := sideResult(t, stubStartResp)
	var stubInfo struct {
		Pid int64 `json:"pid"`
	}
	if err := json.Unmarshal(stubStartRaw, &stubInfo); err != nil || stubInfo.Pid <= 0 {
		t.Fatalf("%s start stubborn fixture: %s (%v)", label, string(stubStartRaw), err)
	}
	stubPid := stubInfo.Pid
	time.Sleep(100 * time.Millisecond)
	stubStopResp := sideCall(t, session, "handle_stop", map[string]any{"jobId": stubID})
	stubStop := resultText(t, sideResult(t, stubStopResp))
	if resultIsError(t, sideResult(t, stubStopResp)) {
		t.Fatalf("%s stubborn stop error: %s", label, stubStop)
	}
	wantStub := stubID + " killed (sent SIGTERM to process group " + strconv.FormatInt(stubPid, 10) +
		"; SIGKILL follows in 3s if needed). Log: " + stubLog
	if stubStop != wantStub {
		t.Fatalf("%s stubborn stop = %q, want %q", label, stubStop, wantStub)
	}
	if !runtime.IsProcessAlive(int(stubPid)) {
		t.Fatalf("%s stubborn process %d died from SIGTERM", label, stubPid)
	}
	graceStart := time.Now()
	if !waitProcGone(t, int(stubPid), 6*time.Second) {
		t.Fatalf("%s stubborn process %d was not force-killed", label, stubPid)
	}
	grace := time.Since(graceStart)
	if grace < 2500*time.Millisecond {
		t.Fatalf("%s stubborn process died too early: %v", label, grace)
	}
	// Let the escalation helper exit and reap everything inside the still-live
	// session.
	time.Sleep(250 * time.Millisecond)
	_ = sideCall(t, session, "handle_status", map[string]any{"jobId": stubID, "tail_lines": 0})
	_ = sideCall(t, session, "handle_status", map[string]any{"jobId": longID, "tail_lines": 0})
	if !waitProcGone(t, int(stubPid), 5*time.Second) {
		t.Fatalf("%s stubborn process %d still alive", label, stubPid)
	}
	if !waitProcGone(t, int(longPid), 5*time.Second) {
		t.Fatalf("%s long worker %d still alive", label, longPid)
	}

	longRepl := strings.NewReplacer(longLog, "<LOG>", longID, "<JOB>", strconv.FormatInt(longPid, 10), "<PID>")
	stubRepl := strings.NewReplacer(stubLog, "<LOG>", stubID, "<JOB>", strconv.FormatInt(stubPid, 10), "<PID>")
	return realResult{
		stop1:        normalizeRealText(stop1, longRepl),
		stop2:        normalizeRealText(stop2, longRepl),
		stubbornStop: normalizeRealText(stubStop, stubRepl),
		stop1Raw:     stop1,
		stubbornRaw:  stubStop,
		jobID:        longID,
		pid:          longPid,
		logPath:      longLog,
		shellGrace:   grace,
	}
}

func TestRealJobStopTwiceAndIgnoreTERMParity(t *testing.T) {
	d := newSideDirs(t, "real-stop")
	goRes := runStopSide(t, d, true)
	bloodRes := runStopSide(t, d, false)
	if goRes.stop1 != bloodRes.stop1 {
		t.Fatalf("stop1 mismatch:\n go:   %q\n blood: %q", goRes.stop1, bloodRes.stop1)
	}
	if goRes.stop2 != bloodRes.stop2 {
		t.Fatalf("stop2 mismatch:\n go:   %q\n blood: %q", goRes.stop2, bloodRes.stop2)
	}
	if goRes.stubbornStop != bloodRes.stubbornStop {
		t.Fatalf("stubborn stop mismatch:\n go:   %q\n blood: %q", goRes.stubbornStop, bloodRes.stubbornStop)
	}
	wantNorm := "<JOB> killed (sent SIGTERM to process group <PID>; SIGKILL follows in 3s if needed). Log: <LOG>"
	if goRes.stop1 != wantNorm || goRes.stubbornStop != wantNorm {
		t.Fatalf("unexpected normalized stop text: %q / %q", goRes.stop1, goRes.stubbornStop)
	}
	if goRes.shellGrace < 2500*time.Millisecond || bloodRes.shellGrace < 2500*time.Millisecond {
		t.Fatalf("grace too short: go=%v blood=%v", goRes.shellGrace, bloodRes.shellGrace)
	}
}

func runStartCoercionSide(t *testing.T, d sideDirs, goSide bool) []string {
	t.Helper()
	label := "blood"
	if goSide {
		label = "go"
	}
	session := openSide(t, d, goSide)
	defer session.close()
	cases := []map[string]any{
		{"command": "true", "description": "d", "__sessionId": "coercion"},
		{"command": "echo 'Authorization: Bearer sk-live-abcdefghijklmnop'", "description": "", "__sessionId": "coercion"},
		{"command": "echo hi", "description": nil, "__sessionId": "coercion"},
		{"command": "true", "description": 123, "__sessionId": "coercion"},
		{"command": "true", "description": false, "__sessionId": "coercion"},
		{"command": "true", "description": []any{"a", nil, "b"}, "__sessionId": "coercion"},
		{"description": "missing command", "__sessionId": "coercion"},
		{"command": nil, "description": "null command", "__sessionId": "coercion"},
		{"command": false, "description": "false command", "__sessionId": "coercion"},
		{"command": 123, "description": "num command", "__sessionId": "coercion"},
		{"command": []any{"true"}, "description": "array command", "__sessionId": "coercion"},
		{"command": "pwd", "description": "workdir job", "workdir": d.work, "__sessionId": "coercion"},
	}
	var norms []string
	for i, args := range cases {
		startResp := sideCall(t, session, "handle_start", args)
		startRaw := sideResult(t, startResp)
		startText := resultText(t, startRaw)
		if resultIsError(t, startRaw) {
			t.Fatalf("%s case %d start error: %s", label, i, startText)
		}
		jobID := extractField(startText, "jobId")
		pid, _ := strconv.ParseInt(extractField(startText, "pid"), 10, 64)
		logPath := extractField(startText, "logPath")
		if jobID == "" || pid <= 0 || logPath == "" {
			t.Fatalf("%s case %d bad start: %q", label, i, startText)
		}
		statusResp := sideCall(t, session, "handle_status", map[string]any{"jobId": jobID, "wait": 5})
		statusText := resultText(t, sideResult(t, statusResp))
		if !waitProcGone(t, int(pid), 5*time.Second) {
			t.Fatalf("%s case %d worker %d did not exit", label, i, pid)
		}
		_ = sideCall(t, session, "handle_status", map[string]any{"jobId": jobID, "tail_lines": 0})
		repl := strings.NewReplacer(logPath, "<LOG>", jobID, "<JOB>", strconv.FormatInt(pid, 10), "<PID>")
		norms = append(norms, normalizeRealText(startText, repl))
		norms = append(norms, normalizeRealText(statusText, repl))
	}
	return norms
}

func TestStartArgumentCoercionParity(t *testing.T) {
	d := newSideDirs(t, "start-coerce")
	goNorms := runStartCoercionSide(t, d, true)
	bloodNorms := runStartCoercionSide(t, d, false)
	if len(goNorms) != len(bloodNorms) {
		t.Fatalf("length mismatch %d vs %d", len(goNorms), len(bloodNorms))
	}
	for i := range goNorms {
		if goNorms[i] != bloodNorms[i] {
			t.Fatalf("case %d mismatch:\n go:   %q\n blood: %q", i/2, goNorms[i], bloodNorms[i])
		}
	}
}
