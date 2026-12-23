//go:build parityblood

package callmetrics

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func normalizeRecordsForCompare(lines []map[string]any, t *testing.T, requireExactMs bool) []string {
	t.Helper()
	out := make([]string, 0, len(lines))
	allowed := map[string]bool{
		"ts": true, "version": true, "host": true, "runtime": true,
		"event": true, "ok": true, "ms": true, "tool": true, "lagMs": true,
	}
	for _, m := range lines {
		for k := range m {
			if !allowed[k] {
				t.Fatalf("non-allowlisted key %q in record %#v", k, m)
			}
		}
		for _, req := range []string{"ts", "version", "host", "runtime", "event", "ok", "ms"} {
			if _, ok := m[req]; !ok {
				t.Fatalf("missing key %q in record %#v", req, m)
			}
		}
		ms, ok := m["ms"].(float64)
		if !ok || math.IsNaN(ms) || math.IsInf(ms, 0) || ms < 0 {
			t.Fatalf("bad ms in record %#v", m)
		}
		c := map[string]any{}
		for k, v := range m {
			c[k] = v
		}
		delete(c, "ts")
		if !requireExactMs {
			delete(c, "ms")
		}
		b, _ := json.Marshal(c)
		out = append(out, string(b))
	}
	sort.Strings(out)
	return out
}

func TestParityRecordOKAndRecordOnceSemantics(t *testing.T) {
	seqs := [][]map[string]any{
		{{"ok": true, "elapsed_ns": 1234567}},
		{{"ok": false, "elapsed_ns": -1000}, {"ok": true, "elapsed_ns": 5000000}, {"ok": true, "elapsed_ns": 1}},
		{{"ok": false, "elapsed_ns": 1500000}, {"ok": true, "elapsed_ns": 999}},
	}
	versions := []string{"1.2.3", "bad", ""}
	hostMetas := []map[string]any{nil, {"ai.opencode/sessionID": "s"}, {"clientInfo": map[string]any{"name": "codex"}}}
	tools := []string{"cave__bash", "mcp__cave-tools__cave__read", "cave__nope_secret", ""}

	idx := 0
	for _, seq := range seqs {
		for _, ver := range versions {
			meta := hostMetas[idx%len(hostMetas)]
			tool := tools[idx%len(tools)]
			idx++

			dirGo := filepath.Join(t.TempDir(), "m")
			dirBlood := filepath.Join(t.TempDir(), "m")
			envBase := func(dir string) map[string]any {
				return map[string]any{
					"CAVE_TOOLS_METRICS_DIR": dir, "CAVE_TOOLS_METRICS": "",
					"CAVE_TOOLS_DATA_DIR": dir + "-data", "HOME": dir + "-home",
				}
			}
			argsBase := func(env map[string]any) map[string]any {
				return map[string]any{
					"version": ver, "meta": meta, "tool": tool, "client_name": "cursor",
					"env": env, "calls": seq,
				}
			}
			tBefore := time.Now().UTC().Add(-1 * time.Second)
			_ = callBool(t, sharedGo, "record_ok_seq", argsBase(envBase(dirGo)))
			_ = callBool(t, sharedBlood, "record_ok_seq", argsBase(envBase(dirBlood)))
			tAfter := time.Now().UTC().Add(1 * time.Second)

			gLines := readAllMetricJSONLinesIfExists(dirGo)
			bLines := readAllMetricJSONLinesIfExists(dirBlood)
			if len(gLines) != len(bLines) || len(gLines) != 1 {
				t.Fatalf("record_ok_seq lines Go=%d Blood=%d want 1 (seq=%v)", len(gLines), len(bLines), seq)
			}
			// Compare exact record fields including ms (recordOK elapsed is deterministic) and ts window.
			acceptBloodRuntime(t, bLines)
			gm, bm := gLines[0], bLines[0]
			gmCopy := map[string]any{}
			bmCopy := map[string]any{}
			for k, v := range gm {
				if k != "ts" {
					gmCopy[k] = v
				}
			}
			for k, v := range bm {
				if k != "ts" {
					bmCopy[k] = v
				}
			}
			if !reflect.DeepEqual(gmCopy, bmCopy) {
				t.Fatalf("record_ok_seq record mismatch: Go=%v Blood=%v", gm, bm)
			}
			gts := int64(gm["ts"].(float64))
			bts := int64(bm["ts"].(float64))
			if gts < tBefore.UnixMilli() || gts > tAfter.UnixMilli() || bts < tBefore.UnixMilli() || bts > tAfter.UnixMilli() {
				t.Fatalf("record_ok ts outside wall window: Go=%d Blood=%d window=[%d,%d]", gts, bts, tBefore.UnixMilli(), tAfter.UnixMilli())
			}
		}
	}

	// Sequential record(result, err) once-only with outcomes.
	for _, firstIsErr := range []bool{false, true} {
		calls := []map[string]any{
			{"has_result": true, "is_error": firstIsErr, "has_error": false},
			{"has_result": true, "is_error": !firstIsErr, "has_error": false},
			{"has_result": false, "is_error": false, "has_error": true},
		}
		dirGo := filepath.Join(t.TempDir(), "m")
		dirBlood := filepath.Join(t.TempDir(), "m")
		envFor := func(d string) map[string]any {
			return map[string]any{"CAVE_TOOLS_METRICS_DIR": d, "CAVE_TOOLS_METRICS": ""}
		}
		common := map[string]any{
			"version": "2.0.1", "meta": map[string]any{}, "tool": "bash_start", "client_name": "", "calls": calls,
		}
		gArgs := copyArgs(common)
		gArgs["env"] = envFor(dirGo)
		bArgs := copyArgs(common)
		bArgs["env"] = envFor(dirBlood)
		_ = callBool(t, sharedGo, "record_state_seq", gArgs)
		_ = callBool(t, sharedBlood, "record_state_seq", bArgs)
		gLines := readAllMetricJSONLinesIfExists(dirGo)
		bLines := readAllMetricJSONLinesIfExists(dirBlood)
		gNorm := normalizeRecordsForCompare(gLines, t, false)
		acceptBloodRuntime(t, bLines)
		bNorm := normalizeRecordsForCompare(bLines, t, false)
		if !reflect.DeepEqual(gNorm, bNorm) || len(gNorm) != 1 {
			t.Fatalf("record_state_seq mismatch: Go=%v Blood=%v (want 1 record)", gNorm, bNorm)
		}
		wantOK := !firstIsErr
		if gLines[0]["ok"] != wantOK || bLines[0]["ok"] != wantOK || gLines[0]["tool"] != "cave__bash_start" || bLines[0]["tool"] != "cave__bash_start" {
			t.Fatalf("record_state_seq winner fields wrong: Go=%v Blood=%v", gLines[0], bLines[0])
		}
	}
}

func readAllMetricJSONLinesIfExists(dir string) []map[string]any {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for _, ln := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
			if ln == "" {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(ln), &m); err == nil {
				out = append(out, m)
			}
		}
	}
	return out
}

func TestParityRecordRaces(t *testing.T) {
	for _, kind := range []string{"record_ok_race", "record_state_race"} {
		for _, okVal := range []bool{true, false} {
			dirGo := filepath.Join(t.TempDir(), "m")
			dirBlood := filepath.Join(t.TempDir(), "m")
			envFor := func(d string) map[string]any {
				return map[string]any{"CAVE_TOOLS_METRICS_DIR": d, "CAVE_TOOLS_METRICS": "", "HOME": d + "-h"}
			}
			common := map[string]any{
				"n": 32, "version": "0.9.1", "tool": "mcp__cave-tools__cave__bash", "client_name": "codex",
				"ok": okVal, "elapsed_ns": 2500000, "has_error": false, "is_error": okVal,
			}
			gArgs := copyArgs(common)
			gArgs["env"] = envFor(dirGo)
			bArgs := copyArgs(common)
			bArgs["env"] = envFor(dirBlood)
			_ = callBool(t, sharedGo, kind, gArgs)
			_ = callBool(t, sharedBlood, kind, bArgs)
			gLines := readAllMetricJSONLinesIfExists(dirGo)
			bLines := readAllMetricJSONLinesIfExists(dirBlood)
			if len(gLines) != 1 || len(bLines) != 1 {
				t.Fatalf("%s ok=%v expected exactly 1 winning record, got Go=%d Blood=%d", kind, okVal, len(gLines), len(bLines))
			}
			acceptBloodRuntime(t, bLines)
			if kind == "record_ok_race" {
				gNorm := normalizeRecordsForCompare(gLines, t, true)
				bNorm := normalizeRecordsForCompare(bLines, t, true)
				if !reflect.DeepEqual(gNorm, bNorm) {
					t.Fatalf("race record_ok record mismatch: Go=%v Blood=%v", gNorm, bNorm)
				}
			} else {
				gNorm := normalizeRecordsForCompare(gLines, t, false)
				bNorm := normalizeRecordsForCompare(bLines, t, false)
				if !reflect.DeepEqual(gNorm, bNorm) {
					t.Fatalf("race record_state record mismatch: Go=%v Blood=%v", gNorm, bNorm)
				}
			}
		}
	}
}

func TestWriteCallMetricZeroNowUsesWallClock(t *testing.T) {
	for _, mode := range []string{"absent", "null", "zero-instant"} {
		dirGo := filepath.Join(t.TempDir(), "m")
		dirBlood := filepath.Join(t.TempDir(), "m")
		gIn := map[string]any{"version": "1.2.3", "host": "unknown", "runtime": "go", "event": "call", "ok": true, "ms": 1.0, "tool": "cave__bash", "env": map[string]any{"CAVE_TOOLS_METRICS_DIR": dirGo, "CAVE_TOOLS_METRICS": ""}}
		bIn := map[string]any{"version": "1.2.3", "host": "unknown", "runtime": "go", "event": "call", "ok": true, "ms": 1.0, "tool": "cave__bash", "env": map[string]any{"CAVE_TOOLS_METRICS_DIR": dirBlood, "CAVE_TOOLS_METRICS": ""}}
		if mode == "null" {
			gIn["now_unix_ms"] = nil
			bIn["now_unix_ms"] = nil
		} else if mode == "zero-instant" {
			gIn["now_unix_ms"] = -62135596800000
			bIn["now_unix_ms"] = -62135596800000
		}
		t0 := time.Now().UTC().Add(-5 * time.Second)
		gOK := callBool(t, sharedGo, "write_call_metric", gIn)
		bOK := callBool(t, sharedBlood, "write_call_metric", bIn)
		t1 := time.Now().UTC().Add(5 * time.Second)
		if !gOK || !bOK {
			t.Fatalf("zero-now write failed mode=%s: Go=%v Blood=%v", mode, gOK, bOK)
		}
		for label, dir := range map[string]string{"Go": dirGo, "Blood": dirBlood} {
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("%s zero-now dir entries %v err=%v", label, entries, err)
			}
			wantName := time.Now().UTC().Format("2006-01-02") + ".jsonl"
			if entries[0].Name() != wantName {
				t.Fatalf("%s zero-now filename = %q want %q", label, entries[0].Name(), wantName)
			}
			lines := readAllMetricJSONLinesIfExists(dir)
			if len(lines) != 1 {
				t.Fatalf("%s zero-now lines %d", label, len(lines))
			}
			ts := int64(lines[0]["ts"].(float64))
			if ts < t0.UnixMilli() || ts > t1.UnixMilli() {
				t.Fatalf("%s zero-now ts %d outside [%d,%d]", label, ts, t0.UnixMilli(), t1.UnixMilli())
			}
		}
	}
}

func TestParityPublicMCPServerScenarios(t *testing.T) {
	scenarios := []map[string]any{
		{
			"init_client_name": "w4i", "task_after_ms": "100", "expect_records": 4,
			"calls": []map[string]any{
				{"name": "cave__bash", "arguments": map[string]any{"command": "echo metric-ok"}},
				{"name": "cave__bash_status", "arguments": map[string]any{"jobId": "jmissing123"}},
				{"name": "cave__nope_secret", "arguments": map[string]any{"command": "echo secret-arg-xyz"}},
				{"name": "cave__bash", "arguments": map[string]any{"command": "echo opencode-host"}, "_meta": map[string]any{"ai.opencode/sessionID": "s-1"}},
			},
		},
		{
			"init_client_name": "cursor", "task_after_ms": "100", "expect_records": 2,
			"calls": []map[string]any{
				{"name": "cave__bash", "arguments": map[string]any{"command": "echo cursor-host"}},
				{"name": "cave__bash_status", "arguments": map[string]any{"jobId": "missing2"}, "_meta": map[string]any{"clientInfo": map[string]any{"name": "claude-code"}}},
			},
		},
		{
			"init_client_name": "codex", "task_after_ms": "100", "expect_records": 3,
			"calls": []map[string]any{
				{"name": "cave__bash_start", "arguments": map[string]any{"command": "echo started", "description": "start desc"}, "declare_tasks": true, "_meta": map[string]any{"sessionID": "metrics-session"}},
				{"name": "cave__websearch", "arguments": map[string]any{}},
				{"name": "cave__bash", "arguments": map[string]any{"command": "echo meta-host"}, "_meta": map[string]any{"io.modelcontextprotocol/clientInfo": map[string]any{"name": "Cursor.app"}}},
			},
		},
		{
			"init_client_name": "w4i", "task_after_ms": "50", "expect_records": 2,
			"calls": []map[string]any{
				{"name": "cave__bash", "arguments": map[string]any{"command": "echo first-fast"}},
				{"name": "cave__bash", "arguments": map[string]any{"command": "sleep 0.8; echo task-done"}, "declare_tasks": true, "_meta": map[string]any{"ai.opencode/sessionID": "sess-long"}},
			},
		},
	}

	for i, sc := range scenarios {
		metricsDirGo := filepath.Join(t.TempDir(), "gm")
		dataDirGo := filepath.Join(t.TempDir(), "gd")
		rootRunGo := filepath.Join(t.TempDir(), "gr")
		envGo := sandboxEnv(t, map[string]string{
			"XDG_RUNTIME_DIR":     rootRunGo,
			"CAVE_TOOLS_DATA_DIR": dataDirGo,
		})
		args := copyArgs(sc)
		args["metrics_dir"] = metricsDirGo
		args["data_dir"] = dataDirGo
		args["env"] = envGo

		gRaw := callRawResult(t, sharedGo, "mcp_scenario", args)
		var gm map[string]any
		if err := json.Unmarshal(gRaw, &gm); err != nil {
			t.Fatal(err)
		}
		facts := gm["facts"].([]any)
		recordsAny := gm["records"].([]any)
		records := make([]map[string]any, 0, len(recordsAny))
		for _, r := range recordsAny {
			records = append(records, r.(map[string]any))
		}
		expectN := int(sc["expect_records"].(int))
		if len(records) != expectN {
			t.Fatalf("scenario %d Go server recorded %d records, want %d: %#v", i, len(records), expectN, records)
		}
		gNorm := normalizeRecordsForCompare(records, t, false)

		// Blood replay of the exact plain per-call values through Blood's middleware state functions.
		bloodDir := filepath.Join(t.TempDir(), "bm")
		bArgs := map[string]any{
			"version": gm["version"],
			"calls":   facts,
			"env": map[string]any{
				"CAVE_TOOLS_METRICS_DIR": bloodDir,
				"CAVE_TOOLS_METRICS":     "",
			},
		}
		_ = callBool(t, sharedBlood, "mcp_replay", bArgs)
		bloodLines := readAllMetricJSONLinesIfExists(bloodDir)
		if len(bloodLines) != expectN {
			t.Fatalf("scenario %d Blood replay recorded %d lines, want %d: %v", i, len(bloodLines), expectN, bloodLines)
		}
		acceptBloodRuntime(t, bloodLines)
		bNorm := normalizeRecordsForCompare(bloodLines, t, false)
		if !reflect.DeepEqual(gNorm, bNorm) {
			t.Fatalf("scenario %d MCP record sets differ:\nGo=%v\nBlood=%v\nfacts=%s", i, gNorm, bNorm, truncJSON(facts))
		}

		// Raw file content leak checks: never contain unknown raw tool names or argument secrets.
		entries, _ := os.ReadDir(bloodDir)
		for _, e := range entries {
			raw, _ := os.ReadFile(filepath.Join(bloodDir, e.Name()))
			text := string(raw)
			if strings.Contains(text, "nope_secret") || strings.Contains(text, "secret-arg-xyz") {
				t.Fatalf("scenario %d Blood metrics leaked secret content: %s", i, text)
			}
		}
		if i == 3 {
			// Last record on Go side for completed in-memory task must reflect outliving sleep (~>=500ms).
			foundSlow := false
			for _, r := range records {
				if r["tool"] == "cave__bash" && r["ms"].(float64) >= 500 {
					foundSlow = true
				}
			}
			if !foundSlow {
				t.Fatalf("scenario 3 expected slow task finisher ms>=500 in Go records: %v", records)
			}
		}
	}
}

func TestGoReferenceTestsInSandbox(t *testing.T) {
	patterns := []string{
		"TestCanonicalCallToolName",
		"TestDetectCallHost",
		"TestCallMetricsDirPrecedence",
		"TestWriteCallMetricShapePermissionsAndDisabled",
		"TestWriteCallMetricSymlinkRefusedAndRetentionOnce",
		"TestMCPCallMetricsRecordedOnce",
		"TestMCPCallMetricsHostFromInitialize",
		"TestMCPCallMetricsDaemonOnce",
		"TestFilterByProfile",
		"TestFilterByProfileDefaultsToEnv",
		"TestFilterByProfileExplicitBeatsEnv",
		"TestFilterByProfileReturnsNonNilEmpty",
		"TestToolListOrder",
		"TestListedToolsProfiles",
	}
	runOnce := func(extraEnv map[string]string) (string, error) {
		envMap := sandboxEnv(t, extraEnv)
		cmd := exec.Command(goBridgeBin, "-test.run=^("+strings.Join(patterns, "|")+")$", "-test.v", "-test.timeout=5m")
		cmd.Dir = goBridgeDir
		cmd.Env = envMapToSlice(envMap)
		var buf strings.Builder
		cmd.Stdout = writerFunc(func(p []byte) (int, error) {
			buf.Write(p)
			return len(p), nil
		})
		cmd.Stderr = cmd.Stdout
		err := cmd.Run()
		return buf.String(), err
	}

	out, err := runOnce(nil)
	if err != nil {
		t.Fatalf("Go reference tests failed in sandbox: %v\n%s", err, out)
	}
	for _, name := range patterns {
		if !strings.Contains(out, "--- PASS: "+name) {
			t.Fatalf("Go reference test %s did not PASS:\n%s", name, out)
		}
	}
	t.Logf("Go reference tests passed in temp sandbox (%d named tests):\n%s", len(patterns), compactTestPassLines(out))
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func compactTestPassLines(out string) string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "--- PASS:") {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// acceptBloodRuntime requires Blood's own runtime name in records it wrote for
// a call and maps it to Go's for the comparison.
func acceptBloodRuntime(t *testing.T, records []map[string]any) {
	t.Helper()
	for _, record := range records {
		if record["runtime"] != "blood" {
			t.Fatalf("Blood record runtime = %v, want blood", record["runtime"])
		}
		record["runtime"] = "go"
	}
}
