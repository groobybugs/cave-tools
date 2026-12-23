//go:build parityblood

package delivery

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func compareExact(t *testing.T, label string, goProc, bloodProc *dlProc, fn string, args map[string]any) {
	t.Helper()
	g := mustCall(t, goProc, fn, args)
	b := mustCall(t, bloodProc, fn, args)
	gn := strings.ReplaceAll(string(g), `\ufffd`, "\ufffd")
	bn := strings.ReplaceAll(string(b), `\ufffd`, "\ufffd")
	if gn != bn {
		t.Fatalf("%s mismatch for %s:\n go:    %s\n blood: %s\n args=%v", label, fn, g, b, args)
	}
}

func TestPureParitySmoke(t *testing.T) {
	// Env switches.
	hosts := []string{"opencode", "codex", "cursor", "claude", "unknown", "OpenCode", ""}
	piggyEnvs := []map[string]any{
		{},
		{"CAVE_TOOLS_JOB_PIGGYBACK": "0"},
		{"CAVE_TOOLS_JOB_PIGGYBACK": "1"},
		{"CAVE_TOOLS_JOB_PIGGYBACK": " true "},
		{"CAVE_TOOLS_JOB_PIGGYBACK": "on"},
		{"CAVE_TOOLS_JOB_PIGGYBACK": "all"},
		{"CAVE_TOOLS_JOB_PIGGYBACK": "off"},
		{"CAVE_TOOLS_JOB_PIGGYBACK": "false"},
		{"CAVE_TOOLS_JOB_PIGGYBACK": "auto"},
		{"CAVE_TOOLS_JOB_PIGGYBACK": "on", "CAVE_TOOLS_JOB_NOTIFY": "off"},
		{"CAVE_TOOLS_JOB_NOTIFY": "0"},
		{"CAVE_TOOLS_JOB_NOTIFY": " FALSE "},
		{"CAVE_TOOLS_JOB_NOTIFY_MODE": " failures "},
		{"CAVE_TOOLS_JOB_NOTIFY_MODE": "FAILURES"},
		{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "off"},
		{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "0"},
		{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "false"},
		{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "failures"},
		{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "weird"},
		{"CAVE_TOOLS_JOB_PIGGYBACK": "\u0085on\u00a0"},
		{"CAVE_TOOLS_JOB_PIGGYBACK": "\ufeffon"},
	}
	for _, env := range piggyEnvs {
		for _, host := range hosts {
			compareExact(t, "piggyback_enabled", sharedGo, sharedBlood, "job_piggyback_enabled", map[string]any{"host": host, "env": env})
		}
		compareExact(t, "notify_off", sharedGo, sharedBlood, "job_piggyback_notify_off", map[string]any{"env": env})
		compareExact(t, "failures_only", sharedGo, sharedBlood, "job_notify_failures_only", map[string]any{"env": env})
		compareExact(t, "output_mode", sharedGo, sharedBlood, "job_notify_output_mode", map[string]any{"env": env})
	}

	// job_failed matrix.
	states := []string{"running", "exited", "killed", "lost", "weird", ""}
	codes := []any{nil, 0, 1, -1}
	sigs := []any{nil, "", "SIGKILL"}
	for _, state := range states {
		for _, code := range codes {
			for _, sig := range sigs {
				job := map[string]any{"jobId": "j", "state": state, "exitCode": code, "signal": sig}
				compareExact(t, "job_failed", sharedGo, sharedBlood, "job_failed", map[string]any{"job": job})
			}
		}
	}
	compareExact(t, "job_failed_nil", sharedGo, sharedBlood, "job_failed", map[string]any{"job": nil})

	// UTF-16 encode/decode including astral and lone surrogates.
	texts := []string{
		"", "plain", "héllo", "a😀b", "😀", "\ufeffbom\r\nline", "日本語", "\u0085\u00a0\ufeff", "\x00\x01",
	}
	for _, text := range texts {
		compareExact(t, "piggy_utf16", sharedGo, sharedBlood, "piggy_utf16", map[string]any{"text": text})
	}
	unitCases := [][]int{
		{}, {97}, {0xd83d, 0xde00}, {0xd83d}, {0xde00}, {0xd83d, 0x41}, {0xd83d, 0xd83d, 0xde00},
		{0xdc00, 0xd800}, {0xffff}, {0x0000, 0x007f, 0x0080, 0x07ff, 0x0800, 0xffff},
	}
	for _, units := range unitCases {
		compareExact(t, "piggy_from_utf16", sharedGo, sharedBlood, "piggy_from_utf16", map[string]any{"units": units})
	}

	// Go-style invalid UTF-8 decoding.
	hexes := []string{"", "61", "c328", "e28228", "fffe", "eda080", "f09f9880", "00ff7f", "f4908080", "e08080"}
	for _, hx := range hexes {
		compareExact(t, "go_decode_utf8_hex", sharedGo, sharedBlood, "go_decode_utf8_hex", map[string]any{"hex": hx})
	}

	// parse_task_time.
	times := []string{"2023-11-14T22:13:20Z", "2023-11-14T22:13:20.123456789Z", "2023-11-14T22:13:20.123456789+01:00", "bad", "", "2023-11-14T22:13:20"}
	for _, v := range times {
		compareExact(t, "parse_task_time", sharedGo, sharedBlood, "parse_task_time", map[string]any{"value": v, "now_ns": int64(1700000000123456789)})
	}

	// Tasks env switches.
	for _, env := range []map[string]any{
		{}, {"CAVE_TOOLS_TASKS": "0"}, {"CAVE_TOOLS_TASKS": "1"}, {"CAVE_TOOLS_TASKS": " 0 "},
		{"CAVE_TOOLS_TASK_AFTER_MS": "100"}, {"CAVE_TOOLS_TASK_AFTER_MS": "0"},
		{"CAVE_TOOLS_TASK_AFTER_MS": "-1"}, {"CAVE_TOOLS_TASK_AFTER_MS": "+5"},
		{"CAVE_TOOLS_TASK_AFTER_MS": " 5"}, {"CAVE_TOOLS_TASK_AFTER_MS": "abc"},
		{"CAVE_TOOLS_TASK_AFTER_MS": "9223372036854775807"},
		{"CAVE_TOOLS_TASK_AFTER_MS": "9223372036854775808"},
	} {
		compareExact(t, "tasks_enabled", sharedGo, sharedBlood, "tasks_enabled", map[string]any{"env": env})
		compareExact(t, "task_after", sharedGo, sharedBlood, "task_after", map[string]any{"env": env})
	}

	// request_declares_tasks over meta shapes.
	metas := []string{
		`null`,
		`{}`,
		`{"io.modelcontextprotocol/clientCapabilities":null}`,
		`{"io.modelcontextprotocol/clientCapabilities":{}}`,
		`{"io.modelcontextprotocol/clientCapabilities":{"extensions":null}}`,
		`{"io.modelcontextprotocol/clientCapabilities":{"extensions":{}}}`,
		`{"io.modelcontextprotocol/clientCapabilities":{"extensions":{"io.modelcontextprotocol/tasks":null}}}`,
		`{"io.modelcontextprotocol/clientCapabilities":{"extensions":{"io.modelcontextprotocol/tasks":{}}}}`,
		`{"io.modelcontextprotocol/clientCapabilities":{"extensions":{"other":{}}}}`,
		`{"io.modelcontextprotocol/clientCapabilities":{"extensions":"str"}}`,
		`{"io.modelcontextprotocol/clientCapabilities":[]}`,
	}
	for _, raw := range metas {
		var meta any
		_ = json.Unmarshal([]byte(raw), &meta)
		compareExact(t, "request_declares_tasks", sharedGo, sharedBlood, "request_declares_tasks", map[string]any{"meta": meta})
	}
	for _, name := range []string{"cave__bash", "cave__bash_start", "cave__read", ""} {
		compareExact(t, "is_task_eligible_tool", sharedGo, sharedBlood, "is_task_eligible_tool", map[string]any{"name": name})
	}

	// unknown task and pending helper.
	for _, id := range []string{"", "cave-missing", "x\ny", "é😀"} {
		compareExact(t, "unknown_task_message", sharedGo, sharedBlood, "unknown_task_message", map[string]any{"task_id": id})
	}
	for _, has := range []bool{false, true} {
		for _, jobID := range []string{"", "job-1"} {
			compareExact(t, "is_pending", sharedGo, sharedBlood, "is_pending_in_memory_task_result", map[string]any{"has_handle": has, "job_id": jobID})
		}
	}

	// Header detection.
	for _, line := range []string{"# cave-job x", "# command: y", "# started: z", "# cave-job", " # cave-job x", "plain", ""} {
		compareExact(t, "job_header_line", sharedGo, sharedBlood, "job_header_line", map[string]any{"line": line})
	}

	// detect_call_host_live (Blood server helper) matches the Go detector under live env.
	hostMetas := []map[string]any{
		nil,
		{},
		{"sessionID": "s"},
		{"ai.opencode/sessionID": "s"},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": "codex"}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": "cursor"}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": "opencode"}},
		{"clientInfo": map[string]any{"name": "claude"}},
		{"io.modelcontextprotocol/clientInfo": map[string]any{"name": "unknown"}},
	}
	hostEnvs := []map[string]any{
		{},
		{"OPENCODE": "1"},
		{"CODEX_HOME": "/x"},
		{"CURSOR_AGENT": "1"},
		{"CLAUDECODE": "1"},
		{"OPENCODE": " "},
		{"OPENCODE": "1", "CODEX_HOME": "/x"},
	}
	for _, meta := range hostMetas {
		for _, env := range hostEnvs {
			for _, clientName := range []string{"", "codex", "cursor", "unknown"} {
				compareExact(t, "detect_call_host_live", sharedGo, sharedBlood, "detect_call_host_live", map[string]any{
					"meta": meta, "env": env, "client_name": clientName,
				})
			}
		}
	}

	// Seeded random UTF-16 round trip and trimming.
	rng := rand.New(rand.NewSource(0xD311))
	pool := []rune{'a', 'Z', '0', ' ', '\t', '\n', '\r', 0x7f, 0x80, 0xa0, 0x85, 0xff, 0x100, 0x3a3, 0x2028, 0x2029, 0x3000, 0xfeff, 0x1f600, 0x10ffff}
	for n := 0; n < 300; n++ {
		s := make([]rune, 0, 40)
		ln := rng.Intn(40)
		for i := 0; i < ln; i++ {
			s = append(s, pool[rng.Intn(len(pool))])
		}
		text := string(s)
		compareExact(t, fmt.Sprintf("random_text_%d", n), sharedGo, sharedBlood, "piggy_utf16", map[string]any{"text": text})
		compareExact(t, fmt.Sprintf("random_trim_%d", n), sharedGo, sharedBlood, "go_trim_space", map[string]any{"text": text})
		units := make([]int, 0, 40)
		ul := rng.Intn(20)
		for i := 0; i < ul; i++ {
			units = append(units, rng.Intn(0x10000))
		}
		compareExact(t, fmt.Sprintf("random_units_%d", n), sharedGo, sharedBlood, "piggy_from_utf16", map[string]any{"units": units})
	}
}
