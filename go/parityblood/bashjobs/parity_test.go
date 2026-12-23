//go:build parityblood

package bashjobsparity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func req(fn string, args map[string]any) map[string]any {
	return map[string]any{"fn": fn, "args": args}
}

func reqCtx(fn string, args map[string]any, ctx map[string]any) map[string]any {
	return map[string]any{"fn": fn, "args": args, "ctx": ctx}
}

func TestToolDefinitionsParity(t *testing.T) {
	d := newSideDirs(t, "defs")
	reqs := []map[string]any{
		{"fn": "definition_start"},
		{"fn": "definition_status"},
		{"fn": "definition_stop"},
	}
	goResps, bloodResps := runBoth(t, d, reqs)
	compareResponses(t, "definitions", goResps, bloodResps)
}

func writeSharedFile(t *testing.T, d sideDirs, name, text string) string {
	t.Helper()
	path := filepath.Join(d.shared, name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatalf("write fixture %s: %v", path, err)
	}
	return path
}

func TestSyntheticStatusAndStopParity(t *testing.T) {
	d := newSideDirs(t, "synthetic")
	logBasic := writeSharedFile(t, d, "basic.log", "hello-bg\n")
	logSecret := writeSharedFile(t, d, "secret.log", "token=0123456789abcdef0123456789abcdef\n")
	logMulti := writeSharedFile(t, d, "multi.log", "a\nb\nc")
	logEmpty := writeSharedFile(t, d, "empty.log", "")

	jobs := []map[string]any{
		{"jobId": "j-exited", "pid": 4242, "sessionId": "s1", "command": "echo hello-bg", "startedAt": 1000000, "endedAt": 1004500, "exitCode": 0, "state": "exited", "logPath": logBasic},
		{"jobId": "j-secret", "pid": 4242, "sessionId": "s1", "command": "printf safe-output # token=0123456789abcdef0123456789abcdef", "startedAt": 2000000, "endedAt": 2001000, "exitCode": 0, "state": "exited", "logPath": logSecret},
		{"jobId": "j-fail", "pid": 4242, "sessionId": "s1", "command": "exit 7", "startedAt": 3000000, "endedAt": 3001000, "exitCode": 7, "state": "exited", "logPath": logMulti},
		{"jobId": "j-nullcode", "pid": 4242, "sessionId": "s1", "command": "sleep 1", "startedAt": 4000000, "endedAt": 4001000, "signal": "SIGTERM", "state": "exited", "logPath": logBasic},
		{"jobId": "j-killed", "pid": 4242, "sessionId": "s1", "command": "sleep 1", "startedAt": 5000000, "endedAt": 5001000, "signal": "SIGKILL", "state": "killed", "logPath": logBasic},
		{"jobId": "j-killeddef", "pid": 4242, "sessionId": "s1", "command": "sleep 1", "startedAt": 6000000, "endedAt": 6001000, "state": "killed", "logPath": logBasic},
		{"jobId": "j-lost", "pid": 4242, "sessionId": "s1", "command": "sleep 1", "startedAt": 7000000, "endedAt": 7001000, "state": "lost", "logPath": logBasic},
		{"jobId": "j-run", "pid": 1, "sessionId": "s1", "command": "sleep 30", "startedAt": 8000000, "endedAt": 8004500, "state": "running", "logPath": logBasic},
		{"jobId": "j-other", "pid": 4242, "sessionId": "s2", "command": "echo other", "startedAt": 9000000, "endedAt": 9007000, "exitCode": 7, "state": "exited", "logPath": logBasic},
		{"jobId": "j-empty", "pid": 4242, "sessionId": "s1", "command": "cmd", "startedAt": 10000000, "endedAt": 10001000, "exitCode": 0, "state": "exited", "logPath": logEmpty},
	}
	reqs := []map[string]any{
		req("fixture_insert_jobs", map[string]any{"jobs": jobs}),
		req("fixture_write_identity", map[string]any{"jobId": "j-run", "pid": 1}),
		req("handle_status", map[string]any{"__sessionId": "s1"}),
		req("handle_status", map[string]any{"__sessionId": "empty-session"}),
		req("handle_status", map[string]any{"__sessionId": "s2"}),
		req("handle_status", map[string]any{"jobId": "j-other", "__sessionId": "s1"}),
		req("handle_status", map[string]any{"jobId": "nope"}),
		req("handle_status", map[string]any{"jobId": "j-exited"}),
		req("handle_status", map[string]any{"jobId": "j-exited", "tail_lines": 0}),
		req("handle_status", map[string]any{"jobId": "j-exited", "tail_lines": 2.9}),
		req("handle_status", map[string]any{"jobId": "j-exited", "tail_lines": -1}),
		req("handle_status", map[string]any{"jobId": "j-exited", "tail_lines": "abc"}),
		req("handle_status", map[string]any{"jobId": "j-exited", "tail_lines": nil}),
		req("handle_status", map[string]any{"jobId": "j-exited", "cursor": 0, "tail_lines": 100}),
		req("handle_status", map[string]any{"jobId": "j-exited", "cursor": 9, "tail_lines": 100}),
		req("handle_status", map[string]any{"jobId": "j-exited", "cursor": 100, "tail_lines": 100}),
		req("handle_status", map[string]any{"jobId": "j-exited", "cursor": "0", "tail_lines": "100"}),
		req("handle_status", map[string]any{"jobId": "j-empty"}),
		req("handle_status", map[string]any{"jobId": "j-empty", "cursor": 0, "tail_lines": 10}),
		req("handle_status", map[string]any{"jobId": "j-secret"}),
		req("handle_status", map[string]any{"jobId": "j-secret", "redact_secrets": false}),
		req("handle_status", map[string]any{"jobId": "j-secret", "redact_secrets": "false"}),
		req("handle_status", map[string]any{"jobId": "j-fail"}),
		req("handle_status", map[string]any{"jobId": "j-nullcode"}),
		req("handle_status", map[string]any{"jobId": "j-killed"}),
		req("handle_status", map[string]any{"jobId": "j-killeddef"}),
		req("handle_status", map[string]any{"jobId": "j-lost"}),
		req("handle_status", map[string]any{"jobId": "j-exited", "command": "ignored"}),
		req("handle_status", map[string]any{}),
		req("handle_status", map[string]any{"jobId": nil}),
		req("handle_status", map[string]any{"jobId": false}),
		req("handle_status", map[string]any{"jobId": 1.5}),
		req("handle_status", map[string]any{"jobId": []any{nil, "a", nil}}),
		req("handle_status", map[string]any{"jobId": map[string]any{}}),
		req("handle_status", map[string]any{"jobId": "j-run", "wait": 0.05}),
		req("handle_status", map[string]any{"jobId": "j-run", "wait": 0}),
		req("handle_status", map[string]any{"jobId": "j-run", "wait": "0.01"}),
		reqCtx("handle_status", map[string]any{"jobId": "j-run", "wait": 5}, map[string]any{"cancelled": true, "progress": true}),
		reqCtx("handle_status", map[string]any{"jobId": "j-run", "wait": 5}, map[string]any{"progress": true, "cancelAfterMs": 80}),
		reqCtx("handle_status", map[string]any{"jobId": "j-run", "wait": 0.02}, map[string]any{"cancelled": true}),
		req("handle_start", map[string]any{"cmd": "echo no", "description": "d", "__sessionId": "s"}),
		req("handle_start", map[string]any{"command": "echo hi", "description": "d", "workdir": "/definitely/not/here"}),
		req("handle_start", map[string]any{"cmd": "x", "workdir": "/definitely/not/here"}),
		req("handle_stop", map[string]any{"jobId": "j-x", "signal": "SIGBOGUS"}),
		req("handle_stop", map[string]any{"signal": "SIGBOGUS"}),
		req("handle_stop", map[string]any{"job_id": "j-missing"}),
		req("handle_stop", map[string]any{"jobId": "j-surely-missing"}),
		req("handle_stop", map[string]any{"jobId": "j-exited"}),
		req("handle_stop", map[string]any{"jobId": "j-fail"}),
		req("handle_stop", map[string]any{"jobId": "j-nullcode"}),
		req("handle_stop", map[string]any{"jobId": "j-killed"}),
		req("handle_stop", map[string]any{"jobId": "j-killeddef", "signal": nil}),
		req("handle_stop", map[string]any{"jobId": "j-lost"}),
		req("handle_stop", map[string]any{"signal": nil}),
		req("handle_stop", map[string]any{"jobId": nil}),
		req("handle_stop", map[string]any{"jobId": true}),
		req("handle_stop", map[string]any{"jobId": "j-exited", "signal": true}),
		req("handle_stop", map[string]any{"jobId": "j-exited", "signal": 12}),
	}
	goResps, bloodResps := runBoth(t, d, reqs)
	compareResponses(t, "synthetic", goResps, bloodResps)
}

func TestHugeLogParity(t *testing.T) {
	d := newSideDirs(t, "huge")
	unit := "line-000001 xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n"
	var sb strings.Builder
	for i := 0; i < 50000; i++ {
		sb.WriteString(unit)
	}
	big := sb.String()
	logPath := writeSharedFile(t, d, "huge.log", big)
	size := len(big)
	if size < 5_000_000 {
		t.Fatalf("huge log size %d < 5MB", size)
	}
	reqs := []map[string]any{
		req("fixture_insert_jobs", map[string]any{"jobs": []any{map[string]any{
			"jobId": "j-huge", "pid": 4242, "sessionId": "s1", "command": "cmd",
			"startedAt": 1000, "endedAt": 5000, "exitCode": 0, "state": "exited", "logPath": logPath,
		}}}),
		req("handle_status", map[string]any{"jobId": "j-huge", "tail_lines": 5}),
		req("handle_status", map[string]any{"jobId": "j-huge", "tail_lines": 0}),
		req("handle_status", map[string]any{"jobId": "j-huge", "cursor": 0, "tail_lines": 50}),
		req("handle_status", map[string]any{"jobId": "j-huge", "cursor": size - 500, "tail_lines": 5}),
		req("handle_status", map[string]any{"jobId": "j-huge", "cursor": size - 500, "tail_lines": 100}),
		req("handle_status", map[string]any{"jobId": "j-huge", "cursor": size + 100, "tail_lines": 10}),
		req("handle_status", map[string]any{"jobId": "j-huge", "tail_lines": 1}),
	}
	goResps, bloodResps := runBoth(t, d, reqs)
	compareResponses(t, "huge", goResps, bloodResps)
	// Check the first tail really included the truncation notice on both sides.
	for i, resps := range [][]sideResponse{goResps, bloodResps} {
		text := resultText(t, mustResult(t, resps[1]))
		if !strings.Contains(text, "tail_truncated: earlier log output omitted") {
			t.Fatalf("side %d huge tail notice missing: %q", i, text)
		}
		if len(text) > 20000 {
			t.Fatalf("side %d huge tail output too large: %d", i, len(text))
		}
	}
}

func TestNumberCoercionParity(t *testing.T) {
	d := newSideDirs(t, "numbers")
	logPath := writeSharedFile(t, d, "num.log", "a\nb\nc\nd\n")
	values := []any{
		"", " ", "\t\n", "\u00a0", "\u0085", "2", " 2 ", "2.9", "+2", "-2",
		".5", "5.", "-0", "0x10", "0Xf", "0b101", "0B10", "0o17", "0O10",
		"0x", "0b2", "08", "1_000", "abc", "NaN", "Infinity", "+Infinity", "-Infinity",
		"1e2", "1e-2", "1e999", "-1e999", "1e-999", "-1e-999", "1e+999", "-1e+999",
		"1E999", "1e-400", "-1e-400", "2e-324", "-2e-324", "1e20", "1e21", "1e300",
		float64(0), float64(2), float64(2.9), float64(-1), float64(1e20), float64(1e21),
		true, false, nil,
		[]any{}, []any{float64(1)}, []any{" 2 "}, []any{nil}, []any{float64(1), float64(2)},
		map[string]any{},
	}
	reqs := []map[string]any{req("fixture_insert_jobs", map[string]any{"jobs": []any{map[string]any{
		"jobId": "j-num", "pid": 4242, "sessionId": "num", "command": "cmd",
		"startedAt": 1000, "endedAt": 2000, "exitCode": 0, "state": "exited", "logPath": logPath,
	}}})}
	for _, v := range values {
		reqs = append(reqs,
			req("handle_status", map[string]any{"jobId": "j-num", "tail_lines": v}),
			req("handle_status", map[string]any{"jobId": "j-num", "cursor": v}),
		)
	}
	goResps, bloodResps := runBoth(t, d, reqs)
	compareResponses(t, "number-coercion", goResps, bloodResps)
}

func TestTieOrderParity(t *testing.T) {
	d := newSideDirs(t, "ties")
	logPath := writeSharedFile(t, d, "tie.log", "x\n")
	var jobs []any
	for _, id := range []string{"zzz", "aaa", "mmm"} {
		jobs = append(jobs, map[string]any{
			"jobId": id, "pid": 4242, "sessionId": "ties", "command": "cmd",
			"startedAt": 1000, "endedAt": 2000, "exitCode": 0, "state": "exited", "logPath": logPath,
		})
	}
	jobs = append(jobs, map[string]any{
		"jobId": "newest", "pid": 4242, "sessionId": "ties", "command": "cmd",
		"startedAt": 2000, "endedAt": 3000, "exitCode": 0, "state": "exited", "logPath": logPath,
	})
	reqs := []map[string]any{
		req("fixture_insert_jobs", map[string]any{"jobs": jobs}),
		req("handle_status", map[string]any{"__sessionId": "ties"}),
	}
	goResps, bloodResps := runBoth(t, d, reqs)
	compareResponses(t, "ties", goResps, bloodResps)
}
