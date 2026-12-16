package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/groobybugs/cave-tools/go/internal/daemon"
	callruntime "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

func scrubCallMetricHostEnv(t *testing.T) {
	t.Helper()
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		if key == "OPENCODE" || key == "CLAUDECODE" ||
			strings.HasPrefix(key, "OPENCODE_") ||
			strings.HasPrefix(key, "CODEX_") ||
			strings.HasPrefix(key, "CURSOR_") ||
			strings.HasPrefix(key, "CLAUDE_CODE_") {
			t.Setenv(key, "")
		}
	}
}

func readCallMetricLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read metrics %s: %v", path, err)
	}
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("metrics line %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func todaysCallMetricRecords(t *testing.T, dir string) []map[string]any {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read metrics dir: %v", err)
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".jsonl") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	var records []map[string]any
	for _, name := range names {
		records = append(records, readCallMetricLines(t, filepath.Join(dir, name))...)
	}
	return records
}

func assertCallMetricKeys(t *testing.T, record map[string]any) {
	t.Helper()
	allowed := map[string]bool{
		"ts": true, "version": true, "host": true, "runtime": true,
		"event": true, "ok": true, "ms": true, "tool": true, "lagMs": true,
	}
	for key := range record {
		if !allowed[key] {
			t.Fatalf("record has non-allowlisted key %q: %#v", key, record)
		}
	}
	for _, key := range []string{"ts", "version", "host", "runtime", "event", "ok", "ms"} {
		if _, ok := record[key]; !ok {
			t.Fatalf("record missing %q: %#v", key, record)
		}
	}
}

func TestCanonicalCallToolName(t *testing.T) {
	cases := map[string]string{
		"cave__bash":                         "cave__bash",
		"cave__bash_start":                   "cave__bash_start",
		"cave__bash_status":                  "cave__bash_status",
		"cave-tools_cave__bash_start":        "cave__bash_start",
		"mcp__cave-tools__cave__bash_status": "cave__bash_status",
		"bash_start":                         "cave__bash_start",
		"  cave__read  ":                     "cave__read",
		"cave__nope_secret":                  "",
		"CAVE__BASH":                         "",
		"":                                   "",
		"someone-elses-token-value":          "",
	}
	for input, want := range cases {
		if got := canonicalCallToolName(input); got != want {
			t.Errorf("canonicalCallToolName(%q) = %q, want %q", input, got, want)
		}
	}
}

func lookupFromMap(env map[string]string) envLookup {
	return func(key string) (string, bool) {
		value, ok := env[key]
		return value, ok
	}
}

func TestDetectCallHost(t *testing.T) {
	empty := lookupFromMap(map[string]string{})
	if got := detectCallHost(nil, empty); got != "unknown" {
		t.Fatalf("empty host = %q, want unknown", got)
	}
	if got := detectCallHost(mcp.Meta{"ai.opencode/sessionID": "s1"}, empty); got != "opencode" {
		t.Fatalf("opencode meta host = %q", got)
	}
	client := func(name string) mcp.Meta {
		return mcp.Meta{"io.modelcontextprotocol/clientInfo": map[string]any{"name": name}}
	}
	for name, want := range map[string]string{
		"opencode": "opencode", "codex": "codex", "cursor": "cursor", "claude-code": "claude",
	} {
		if got := detectCallHost(client(name), empty); got != want {
			t.Errorf("clientInfo %q host = %q, want %q", name, got, want)
		}
	}
	// Per-request meta wins over process env.
	if got := detectCallHost(mcp.Meta{"ai.opencode/sessionID": "s"}, lookupFromMap(map[string]string{"CODEX_HOME": "/x"})); got != "opencode" {
		t.Fatalf("meta precedence host = %q", got)
	}
	// The initialize-time clientInfo name outranks process env.
	if got := detectCallHostWithClientName(nil, empty, "cursor"); got != "cursor" {
		t.Fatalf("initialize clientInfo host = %q, want cursor", got)
	}
	if got := detectCallHostWithClientName(nil, lookupFromMap(map[string]string{"CURSOR_TASK_ID": "x"}), "codex"); got != "codex" {
		t.Fatalf("initialize clientInfo precedence host = %q, want codex", got)
	}
	for want, env := range map[string]map[string]string{
		"opencode": {"OPENCODE_CONFIG_DIR": "/x"},
		"codex":    {"CODEX_HOME": "/x"},
		"cursor":   {"CURSOR_TASK_ID": "x"},
		"claude":   {"CLAUDE_CODE_ENTRYPOINT": "cli"},
	} {
		if got := detectCallHost(nil, lookupFromMap(env)); got != want {
			t.Errorf("env %v host = %q, want %q", env, got, want)
		}
	}
}

func TestCallMetricsDirPrecedence(t *testing.T) {
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("CAVE_TOOLS_METRICS_DIR", "")
	if got, want := callMetricsDir(), filepath.Join(os.Getenv("CAVE_TOOLS_DATA_DIR"), "metrics"); got != want {
		t.Fatalf("data-dir metrics = %q, want %q", got, want)
	}
	t.Setenv("CAVE_TOOLS_METRICS_DIR", "/synthetic/metrics")
	if got := callMetricsDir(); got != "/synthetic/metrics" {
		t.Fatalf("metrics-dir precedence = %q, want /synthetic/metrics", got)
	}
	t.Setenv("CAVE_TOOLS_METRICS_DIR", "")
	t.Setenv("CAVE_TOOLS_DATA_DIR", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got, want := callMetricsDir(), filepath.Join(home, ".cache", "cave-tools", "metrics"); got != want {
		t.Fatalf("home metrics = %q, want %q", got, want)
	}
}

func TestWriteCallMetricShapePermissionsAndDisabled(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	dir := filepath.Join(t.TempDir(), "metrics")
	t.Setenv("CAVE_TOOLS_METRICS_DIR", dir)
	t.Setenv("CAVE_TOOLS_METRICS", "")
	lag := 12.5
	if !writeCallMetric(callMetricInput{
		Version: "1.2.3", Host: "codex", Runtime: "go", Event: "notify",
		OK: true, Ms: 1.2345, Tool: "mcp__cave-tools__cave__bash_status", LagMs: &lag, Now: now,
	}) {
		t.Fatal("writeCallMetric returned false")
	}
	if !writeCallMetric(callMetricInput{
		Version: "not-a-version", Host: "evil", Runtime: "evil", Event: "call",
		OK: false, Ms: -5, Tool: "cave__nope_secret", Now: now,
	}) {
		t.Fatal("second writeCallMetric returned false")
	}
	path := filepath.Join(dir, "2026-01-02.jsonl")
	records := readCallMetricLines(t, path)
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2: %#v", len(records), records)
	}
	assertCallMetricKeys(t, records[0])
	if records[0]["ts"] != float64(now.UnixMilli()) ||
		records[0]["version"] != "1.2.3" ||
		records[0]["host"] != "codex" ||
		records[0]["runtime"] != "go" ||
		records[0]["event"] != "notify" ||
		records[0]["ok"] != true ||
		records[0]["ms"] != 1.2345 ||
		records[0]["tool"] != "cave__bash_status" ||
		records[0]["lagMs"] != 12.5 {
		t.Fatalf("first record = %#v", records[0])
	}
	assertCallMetricKeys(t, records[1])
	if records[1]["version"] != fallbackCallMetricVersion ||
		records[1]["host"] != "unknown" ||
		records[1]["runtime"] != "go" ||
		records[1]["ms"] != float64(0) {
		t.Fatalf("sanitized record = %#v", records[1])
	}
	if _, ok := records[1]["tool"]; ok {
		t.Fatalf("unknown tool must be omitted: %#v", records[1])
	}
	if goruntime.GOOS != "windows" {
		dirInfo, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Fatalf("metrics dir perm = %04o, want 0700", perm)
		}
		fileInfo, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fileInfo.Mode().Perm(); perm != 0o600 {
			t.Fatalf("metrics file perm = %04o, want 0600", perm)
		}
	}

	// Disabled metrics write nothing (and do not even create the dir).
	disabledDir := filepath.Join(t.TempDir(), "metrics-off")
	t.Setenv("CAVE_TOOLS_METRICS_DIR", disabledDir)
	t.Setenv("CAVE_TOOLS_METRICS", "off")
	if writeCallMetric(callMetricInput{Version: "0.7.0", Host: "unknown", Runtime: "go", Event: "call", OK: true, Tool: "cave__bash", Now: now}) {
		t.Fatal("disabled writeCallMetric returned true")
	}
	if _, err := os.Lstat(disabledDir); !os.IsNotExist(err) {
		t.Fatalf("disabled metrics created %s (err=%v)", disabledDir, err)
	}
	t.Setenv("CAVE_TOOLS_METRICS", "")
}

func TestWriteCallMetricSymlinkRefusedAndRetentionOnce(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("symlink fixture is POSIX-only here")
	}
	t.Setenv("CAVE_TOOLS_METRICS", "")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	parent := t.TempDir()

	// A pre-planted symlink at the final file must never be followed.
	linkDir := filepath.Join(parent, "metrics-link")
	if err := os.MkdirAll(linkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(parent, "victim.txt")
	if err := os.WriteFile(victim, []byte("victim\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(linkDir, "2026-01-02.jsonl")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAVE_TOOLS_METRICS_DIR", linkDir)
	if writeCallMetric(callMetricInput{Version: "0.7.0", Host: "unknown", Runtime: "go", Event: "call", OK: true, Ms: 1, Tool: "cave__bash", Now: now}) {
		t.Fatal("symlink write returned true")
	}
	if raw, err := os.ReadFile(victim); err != nil || string(raw) != "victim\n" {
		t.Fatalf("victim changed: %q err=%v", raw, err)
	}

	// A symlinked metrics folder must never be followed.
	realFolder := filepath.Join(parent, "metrics-real")
	if err := os.MkdirAll(realFolder, 0o700); err != nil {
		t.Fatal(err)
	}
	folderLink := filepath.Join(parent, "metrics-folder-link")
	if err := os.Symlink(realFolder, folderLink); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAVE_TOOLS_METRICS_DIR", folderLink)
	if writeCallMetric(callMetricInput{Version: "0.7.0", Host: "unknown", Runtime: "go", Event: "call", OK: true, Ms: 1, Tool: "cave__bash", Now: now}) {
		t.Fatal("folder-symlink write returned true")
	}
	if entries, err := os.ReadDir(realFolder); err != nil || len(entries) != 0 {
		t.Fatalf("folder symlink was followed: entries=%v err=%v", entries, err)
	}

	// Retention prune runs only when today's file is created, and only on
	// dated files whose first line validates against the schema for the
	// date in their name. An existing folder's mode is never chmodded.
	validLine := func(ts int64) string {
		raw, err := json.Marshal(map[string]any{
			"ts": ts, "version": "0.7.0", "host": "unknown", "runtime": "go",
			"event": "call", "ok": true, "ms": 1.5, "tool": "cave__bash",
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw) + "\n"
	}
	dir := filepath.Join(parent, "metrics-retention")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldDay := now.AddDate(0, 0, -31)
	oldName := oldDay.Format("2006-01-02") + ".jsonl"
	invalidName := now.AddDate(0, 0, -32).Format("2006-01-02") + ".jsonl"
	mismatchName := now.AddDate(0, 0, -33).Format("2006-01-02") + ".jsonl"
	recentDay := now.AddDate(0, 0, -1)
	recentName := recentDay.Format("2006-01-02") + ".jsonl"
	files := map[string]string{
		oldName:      validLine(oldDay.UnixMilli()),
		invalidName:  "not-json\n",
		mismatchName: validLine(now.UnixMilli()),
		recentName:   validLine(recentDay.UnixMilli()),
		"keep.txt":   "keep\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CAVE_TOOLS_METRICS_DIR", dir)
	input := callMetricInput{Version: "0.7.0", Host: "unknown", Runtime: "go", Event: "call", OK: true, Ms: 1.25, Tool: "cave__bash", Now: now}
	if !writeCallMetric(input) {
		t.Fatal("retention write returned false")
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("existing folder chmodded: perm=%v err=%v", info.Mode().Perm(), err)
	}
	if _, err := os.Lstat(filepath.Join(dir, oldName)); !os.IsNotExist(err) {
		t.Fatalf("old valid log not pruned (err=%v)", err)
	}
	for _, kept := range []string{invalidName, mismatchName, recentName, "keep.txt"} {
		if _, err := os.Lstat(filepath.Join(dir, kept)); err != nil {
			t.Fatalf("file %s wrongly pruned: %v", kept, err)
		}
	}
	// A later write appends to the existing today's file: no prune runs.
	secondOldDay := now.AddDate(0, 0, -40)
	secondOld := secondOldDay.Format("2006-01-02") + ".jsonl"
	if err := os.WriteFile(filepath.Join(dir, secondOld), []byte(validLine(secondOldDay.UnixMilli())), 0o600); err != nil {
		t.Fatal(err)
	}
	if !writeCallMetric(input) {
		t.Fatal("second retention write returned false")
	}
	if _, err := os.Lstat(filepath.Join(dir, secondOld)); err != nil {
		t.Fatalf("prune ran without file creation: %v", err)
	}
}

func TestMCPCallMetricsRecordedOnce(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	scrubCallMetricHostEnv(t)
	metricsDir := filepath.Join(t.TempDir(), "metrics")
	t.Setenv("CAVE_TOOLS_METRICS_DIR", metricsDir)
	t.Setenv("CAVE_TOOLS_METRICS", "")

	// Direct successful call.
	result := resultOf(t, bashCall(t, pipe, 1, "echo metric-ok", false))
	if !strings.Contains(firstText(t, result), "metric-ok") {
		t.Fatalf("direct bash result = %#v", result)
	}
	// Returned isError: bash_status for an unknown job.
	response := pipe.call(t, 2, "tools/call", map[string]any{
		"_meta":     requestMeta(false),
		"name":      "cave__bash_status",
		"arguments": map[string]any{"jobId": "jmissing123"},
	})
	if resultOf(t, response)["isError"] != true {
		t.Fatalf("bash_status unknown job not isError: %#v", response)
	}
	// Thrown/transport error: unknown tool carrying a secret-looking name.
	response = pipe.call(t, 3, "tools/call", map[string]any{
		"_meta":     requestMeta(false),
		"name":      "cave__nope_secret",
		"arguments": map[string]any{},
	})
	if response["error"] == nil {
		t.Fatalf("unknown tool did not error: %#v", response)
	}
	// Job-backed bash_start answered with a task handle: the dispatch
	// completed, so exactly one cave__bash_start record is expected.
	handle := resultOf(t, bashStartCall(t, pipe, 4, "echo started", true, "metrics-session"))
	if handle["resultType"] != "task" || handle["jobId"] == nil {
		t.Fatalf("bash_start handle = %#v", handle)
	}
	before := todaysCallMetricRecords(t, metricsDir)
	if len(before) != 4 {
		t.Fatalf("records before long task = %d, want 4: %#v", len(before), before)
	}

	// Long in-memory task: the handle response must not record yet; the
	// finisher records when the call completes.
	handle = resultOf(t, bashCall(t, pipe, 5, "sleep 1; echo task-done", true))
	taskID, _ := handle["taskId"].(string)
	if handle["resultType"] != "task" || taskID == "" {
		t.Fatalf("long bash handle = %#v", handle)
	}
	if got := todaysCallMetricRecords(t, metricsDir); len(got) != 4 {
		t.Fatalf("task handle recorded early: %d records", len(got))
	}
	deadline := time.Now().Add(15 * time.Second)
	for id := 6; ; id++ {
		got := resultOf(t, pipe.call(t, id, "tasks/get", map[string]any{
			"_meta": requestMeta(true), "taskId": taskID,
		}))
		if got["status"] == "completed" {
			break
		}
		if got["status"] != "working" || time.Now().After(deadline) {
			t.Fatalf("tasks/get = %#v", got)
		}
		time.Sleep(100 * time.Millisecond)
	}

	records := todaysCallMetricRecords(t, metricsDir)
	if len(records) != 5 {
		t.Fatalf("records = %d, want exactly 5: %#v", len(records), records)
	}
	wantTools := []string{"cave__bash", "cave__bash_status", "", "cave__bash_start", "cave__bash"}
	wantOK := []bool{true, false, false, true, true}
	version := packageVersion(t)
	for i, record := range records {
		assertCallMetricKeys(t, record)
		if record["version"] != version || record["runtime"] != "go" ||
			record["event"] != "call" || record["host"] != "unknown" {
			t.Fatalf("record %d = %#v", i, record)
		}
		if record["ok"] != wantOK[i] {
			t.Fatalf("record %d ok = %v, want %v: %#v", i, record["ok"], wantOK[i], record)
		}
		tool, _ := record["tool"].(string)
		if tool != wantTools[i] {
			t.Fatalf("record %d tool = %q, want %q: %#v", i, tool, wantTools[i], record)
		}
		if ms, ok := record["ms"].(float64); !ok || ms < 0 {
			t.Fatalf("record %d ms = %#v", i, record["ms"])
		}
	}
	if records[4]["ms"].(float64) < 500 {
		t.Fatalf("task record ms = %v, want >=500 (outlives the sleep)", records[4]["ms"])
	}
	raw, err := os.ReadFile(filepath.Join(metricsDir, time.Now().UTC().Format("2006-01-02")+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "nope_secret") || strings.Contains(string(raw), "metric-ok") {
		t.Fatalf("metrics leaked a raw tool name or argument: %s", raw)
	}
}

// TestMCPCallMetricsHostFromInitialize proves the clientInfo captured at
// initialize time supplies the host when neither per-request meta nor the
// environment identifies a known host.
func TestMCPCallMetricsHostFromInitialize(t *testing.T) {
	pipe := startTasksPipe(t, "100")
	scrubCallMetricHostEnv(t)
	metricsDir := filepath.Join(t.TempDir(), "metrics")
	t.Setenv("CAVE_TOOLS_METRICS_DIR", metricsDir)
	t.Setenv("CAVE_TOOLS_METRICS", "")

	pipe.write(t, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "cursor", "version": "0"},
		},
	})
	if response := pipe.read(t); response["result"] == nil {
		t.Fatalf("initialize failed: %#v", response)
	}
	pipe.write(t, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})

	result := resultOf(t, bashCall(t, pipe, 2, "echo cursor-host", false))
	if !strings.Contains(firstText(t, result), "cursor-host") {
		t.Fatalf("bash result = %#v", result)
	}
	records := todaysCallMetricRecords(t, metricsDir)
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1: %#v", len(records), records)
	}
	if records[0]["host"] != "cursor" || records[0]["tool"] != "cave__bash" || records[0]["ok"] != true {
		t.Fatalf("record = %#v", records[0])
	}
}

// TestMCPCallMetricsDaemonOnce proves a daemon-backed tools/call is timed
// exactly once, in the thin client: the fixture daemon executes the call
// directly (bypassing the MCP middleware), so only the middleware layer in
// this process can record it.
func TestMCPCallMetricsDaemonOnce(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("daemon socket fixture is unix-only")
	}
	scrubCallMetricHostEnv(t)
	root := t.TempDir()
	metricsDir := filepath.Join(root, "metrics")
	t.Setenv("CAVE_TOOLS_METRICS_DIR", metricsDir)
	t.Setenv("CAVE_TOOLS_METRICS", "")
	t.Setenv("CAVE_TOOLS_DATA_DIR", filepath.Join(root, "data"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(root, "run"))
	t.Setenv("CAVE_TOOLS_DAEMON", "1")
	t.Setenv("CAVE_TOOLS_PROFILE", "full")
	if err := os.MkdirAll(filepath.Join(root, "run"), 0o700); err != nil {
		t.Fatal(err)
	}

	var daemonCalls atomic.Int32
	fixture := []types.ToolDefinition{{
		Name:        "cave__bash",
		Description: "daemon fixture",
		InputSchema: json.RawMessage(`{"type":"object"}`),
	}}
	call := func(_ context.Context, name string, args map[string]any, _ *callruntime.CallContext) (types.ToolResult, error) {
		daemonCalls.Add(1)
		return types.ToolResult{Content: []types.Content{types.Text(name + ":ok")}}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- daemon.StartDaemon(ctx, fixture, call) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("StartDaemon returned %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("StartDaemon did not stop")
		}
		daemon.GetDaemonClient().Close()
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
	result := pipe.call(t, 2, "tools/call", map[string]any{
		"name":      "cave__bash",
		"arguments": map[string]any{"command": "echo daemon-secret-output"},
		"_meta":     map[string]any{"sessionID": "metrics-daemon"},
	})
	if got := firstText(t, resultOf(t, result)); got != "cave__bash:ok" {
		t.Fatalf("daemon call = %q (%#v)", got, result)
	}
	if got := daemonCalls.Load(); got != 1 {
		t.Fatalf("daemon executions = %d, want 1", got)
	}
	records := todaysCallMetricRecords(t, metricsDir)
	if len(records) != 1 {
		t.Fatalf("daemon call metrics = %d records, want exactly 1: %#v", len(records), records)
	}
	assertCallMetricKeys(t, records[0])
	if records[0]["tool"] != "cave__bash" || records[0]["ok"] != true {
		t.Fatalf("daemon record = %#v", records[0])
	}
}
