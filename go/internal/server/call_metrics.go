package server

// Local, privacy-safe MCP call timing (Go runtime).
//
// One JSON object per line is appended to a daily UTC file. Only fixed
// allowlisted fields are ever written: no arguments, identifiers, paths or
// content. Recording is best-effort and must never affect a tool response.
//
// Timing is owned at the MCP layer: the tools/call middleware creates a
// per-call state, and exactly one recorder wins per call (enforced by an
// atomic flag). The daemon path funnels through the same middleware in the
// thin client, while the daemon server calls dispatch directly and never
// re-enters it, so a daemon-backed call is still recorded exactly once.
// Long calls converted to in-memory tasks are recorded by the task
// finisher when the underlying call actually completes, not when the task
// handle is returned; job-backed cave__bash_start calls complete when the
// job starts, so their handle return is the completed call.

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fallbackCallMetricVersion is used only when the version handed to
// newMCPServer is missing or malformed.
const fallbackCallMetricVersion = "0.10.0"

const (
	callMetricRuntimeTS     = "ts"
	callMetricRuntimeGo     = "go"
	callMetricRuntimeBlood  = "blood"
	callMetricRuntimeHook   = "hook"
	callMetricEventCall     = "call"
	callMetricEventRegister = "register"
	callMetricEventDrain    = "drain"
	callMetricEventNotify   = "notify"
)

var (
	callMetricHosts = map[string]bool{
		"codex": true, "opencode": true, "cursor": true, "claude": true, "unknown": true,
	}
	callMetricRuntimes = map[string]bool{
		callMetricRuntimeTS: true, callMetricRuntimeGo: true,
		callMetricRuntimeBlood: true, callMetricRuntimeHook: true,
	}
	callMetricEvents = map[string]bool{
		callMetricEventCall: true, callMetricEventRegister: true,
		callMetricEventDrain: true, callMetricEventNotify: true,
	}
	// callMetricTools is the fixed dispatch allowlist (ToolNames). Raw
	// caller-supplied names are never persisted: anything that does not
	// canonicalize to one of these is omitted from the record entirely.
	callMetricTools = func() map[string]bool {
		tools := make(map[string]bool, len(ToolNames))
		for _, name := range ToolNames {
			tools[name] = true
		}
		return tools
	}()
)

// canonicalCallToolName maps a caller-supplied tool name to its canonical
// cave__ form, or "" when it is not a known cave-tools tool. Host-prefixed
// spellings ("cave-tools_cave__bash_start",
// "mcp__cave-tools__cave__bash_status") collapse to the cave__ suffix, and
// bare suffixes ("bash_start") gain the cave__ prefix.
func canonicalCallToolName(tool string) string {
	name := strings.TrimSpace(tool)
	if name == "" {
		return ""
	}
	if callMetricTools[name] {
		return name
	}
	if idx := strings.LastIndex(name, "cave__"); idx >= 0 {
		if candidate := name[idx:]; callMetricTools[candidate] {
			return candidate
		}
	}
	if callMetricTools["cave__"+name] {
		return "cave__" + name
	}
	return ""
}

func sanitizeCallMetricVersion(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return fallbackCallMetricVersion
	}
	parts := strings.FieldsFunc(version, func(r rune) bool {
		return r == '.' || r == '-' || r == '+'
	})
	if len(parts) < 3 {
		return fallbackCallMetricVersion
	}
	for _, part := range parts[:3] {
		if part == "" {
			return fallbackCallMetricVersion
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return fallbackCallMetricVersion
			}
		}
	}
	for _, r := range version {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			r == '.' || r == '-' || r == '+' {
			continue
		}
		return fallbackCallMetricVersion
	}
	return version
}

// envLookup probes one environment variable by name. Production passes
// os.LookupEnv directly: no full-environment scan or map is built per call.
type envLookup func(string) (string, bool)

func envHasAny(lookup envLookup, keys ...string) bool {
	if lookup == nil {
		return false
	}
	for _, key := range keys {
		if value, ok := lookup(key); ok && strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

// Specific host env keys already used elsewhere in this codebase.
var (
	opencodeEnvKeys = []string{"OPENCODE", "OPENCODE_CONFIG_DIR", "OPENCODE_DB", "OPENCODE_DB_PATH"}
	codexEnvKeys    = []string{"CODEX_HOME", "CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_CI"}
	cursorEnvKeys   = []string{"CURSOR_TASK_ID", "CURSOR_AGENT", "CURSOR_SESSION_ID", "CURSOR_TRACE_ID"}
	claudeEnvKeys   = []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_SUBAGENT"}
)

func callHostFromClientName(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "opencode"):
		return "opencode"
	case strings.Contains(lower, "codex"):
		return "codex"
	case strings.Contains(lower, "cursor"):
		return "cursor"
	case strings.Contains(lower, "claude"):
		return "claude"
	}
	return ""
}

// callHostClientName extracts a clientInfo name the SDK already captured
// for this request's session, mirroring server.getClientVersion() in TS.
// Both the per-request _meta clientInfo and the initialize-time clientInfo
// are candidates (in that order); the first one naming a known host wins,
// so an uninformative per-request name cannot shadow the session's.
// It never panics on requests constructed without a session.
func callHostClientName(req mcp.Request) string {
	if req == nil {
		return ""
	}
	var candidates []string
	if withClient, ok := req.(interface{ ClientInfo() *mcp.Implementation }); ok {
		if info := withClient.ClientInfo(); info != nil && info.Name != "" {
			candidates = append(candidates, info.Name)
		}
	}
	if session := req.GetSession(); session != nil {
		if withInit, ok := session.(interface{ InitializeParams() *mcp.InitializeParams }); ok {
			if params := withInit.InitializeParams(); params != nil && params.ClientInfo != nil && params.ClientInfo.Name != "" {
				candidates = append(candidates, params.ClientInfo.Name)
			}
		}
	}
	for _, candidate := range candidates {
		if callHostFromClientName(candidate) != "" {
			return candidate
		}
	}
	return ""
}

// detectCallHost mirrors the TS detector: existing MCP-layer signals first
// (the ai.opencode/sessionID _meta entry this server already keys sessions
// off, and per-request clientInfo), then the clientInfo captured at
// initialize time, then the environment signals already used elsewhere in
// this codebase. Anything else is "unknown".
func detectCallHost(meta mcp.Meta, lookup envLookup) string {
	return detectCallHostWithClientName(meta, lookup, "")
}

func detectCallHostWithClientName(meta mcp.Meta, lookup envLookup, clientName string) string {
	if meta != nil {
		if value, ok := meta["ai.opencode/sessionID"]; ok && value != nil {
			return "opencode"
		}
		name := ""
		for _, key := range []string{"io.modelcontextprotocol/clientInfo", "clientInfo"} {
			switch info := meta[key].(type) {
			case string:
				name = info
			case *mcp.Implementation:
				if info != nil {
					name = info.Name
				}
			case map[string]any:
				if value, ok := info["name"].(string); ok {
					name = value
				}
			}
			if name != "" {
				break
			}
		}
		if host := callHostFromClientName(name); host != "" {
			return host
		}
	}
	if host := callHostFromClientName(clientName); host != "" {
		return host
	}
	if envHasAny(lookup, opencodeEnvKeys...) {
		return "opencode"
	}
	if envHasAny(lookup, codexEnvKeys...) {
		return "codex"
	}
	if envHasAny(lookup, cursorEnvKeys...) {
		return "cursor"
	}
	if envHasAny(lookup, claudeEnvKeys...) {
		return "claude"
	}
	return "unknown"
}

func callMetricsDisabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("CAVE_TOOLS_METRICS")), "off")
}

func callMetricsDir() string {
	if raw := os.Getenv("CAVE_TOOLS_METRICS_DIR"); raw != "" {
		return raw
	}
	if dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR"); dataDir != "" {
		return filepath.Join(dataDir, "metrics")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".cache", "cave-tools", "metrics")
}

// callMetricInput is the sanitized-at-write shape for one record.
type callMetricInput struct {
	Version string
	Host    string
	Runtime string
	Event   string
	OK      bool
	Ms      float64
	Tool    string
	LagMs   *float64
	Now     time.Time // zero means time.Now().UTC()
}

// callMetricRecord is the immutable on-disk schema, in field order.
type callMetricRecord struct {
	Ts      int64    `json:"ts"`
	Version string   `json:"version"`
	Host    string   `json:"host"`
	Runtime string   `json:"runtime"`
	Event   string   `json:"event"`
	OK      bool     `json:"ok"`
	Ms      float64  `json:"ms"`
	Tool    string   `json:"tool,omitempty"`
	LagMs   *float64 `json:"lagMs,omitempty"`
}

const callMetricRetentionDays = 30

var callMetricRecordKeys = map[string]bool{
	"ts": true, "version": true, "host": true, "runtime": true,
	"event": true, "ok": true, "ms": true, "tool": true, "lagMs": true,
}

// isValidCallMetricLine reports whether a log's first line is a record
// matching the schema exactly (allowlisted keys/values, sane types) and its
// ts falls on the UTC date in its file name. Only such dated logs are ever
// pruned, so no unrelated file can be lost to retention.
func isValidCallMetricLine(line []byte, dateStr string) bool {
	var record map[string]any
	if err := json.Unmarshal(line, &record); err != nil || record == nil {
		return false
	}
	for key := range record {
		if !callMetricRecordKeys[key] {
			return false
		}
	}
	for _, key := range []string{"ts", "version", "host", "runtime", "event", "ok", "ms"} {
		if _, ok := record[key]; !ok {
			return false
		}
	}
	ts, ok := record["ts"].(float64)
	if !ok || ts != math.Trunc(ts) || math.IsNaN(ts) || math.IsInf(ts, 0) {
		return false
	}
	version, ok := record["version"].(string)
	if !ok || sanitizeCallMetricVersion(version) != version {
		return false
	}
	if host, ok := record["host"].(string); !ok || !callMetricHosts[host] {
		return false
	}
	if runtimeName, ok := record["runtime"].(string); !ok || !callMetricRuntimes[runtimeName] {
		return false
	}
	if event, ok := record["event"].(string); !ok || !callMetricEvents[event] {
		return false
	}
	if _, ok := record["ok"].(bool); !ok {
		return false
	}
	ms, ok := record["ms"].(float64)
	if !ok || ms < 0 || math.IsNaN(ms) || math.IsInf(ms, 0) {
		return false
	}
	if toolValue, present := record["tool"]; present {
		tool, ok := toolValue.(string)
		if !ok || !callMetricTools[tool] {
			return false
		}
	}
	if lagValue, present := record["lagMs"]; present {
		lag, ok := lagValue.(float64)
		if !ok || lag < 0 || math.IsNaN(lag) || math.IsInf(lag, 0) {
			return false
		}
	}
	return time.UnixMilli(int64(ts)).UTC().Format("2006-01-02") == dateStr
}

func rootFirstLineIsValidMetric(root *os.Root, name string, dateStr string) bool {
	file, err := root.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(file, 8193))
	if err != nil || len(data) == 0 {
		return false
	}
	if idx := strings.IndexByte(string(data), '\n'); idx >= 0 {
		data = data[:idx]
	} else if len(data) > 8192 {
		return false // first line longer than the bounded read: not ours to judge
	}
	return isValidCallMetricLine(data, dateStr)
}

// pruneOldCallMetricLogs runs only when a write creates today's log file
// (see writeCallMetric), inside the rooted metrics directory, and only ever
// removes dated logs older than the retention window whose first line
// validates against the schema for their file date.
func pruneOldCallMetricLogs(root *os.Root, now time.Time) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	cutoff := today.AddDate(0, 0, -callMetricRetentionDays)
	dirFile, err := root.Open(".")
	if err != nil {
		return
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if len(name) != len("2006-01-02.jsonl") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		dateStr := strings.TrimSuffix(name, ".jsonl")
		parsed, err := time.Parse("2006-01-02", dateStr)
		if err != nil {
			continue
		}
		if !parsed.Before(cutoff) {
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		if !rootFirstLineIsValidMetric(root, name, dateStr) {
			continue
		}
		_ = root.Remove(name)
	}
}

// writeCallMetric appends one sanitized record. It is fail-open: any error
// (disabled metrics, filesystem problems, a symlink or non-regular final
// file) simply skips the record.
func writeCallMetric(input callMetricInput) bool {
	defer func() { _ = recover() }()
	if callMetricsDisabled() {
		return false
	}
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()

	host := input.Host
	if !callMetricHosts[host] {
		host = "unknown"
	}
	runtimeName := input.Runtime
	if !callMetricRuntimes[runtimeName] {
		runtimeName = callMetricRuntimeGo
	}
	event := input.Event
	if !callMetricEvents[event] {
		event = callMetricEventCall
	}
	ms := input.Ms
	if ms < 0 || math.IsNaN(ms) || math.IsInf(ms, 0) {
		ms = 0
	}
	record := callMetricRecord{
		Ts:      now.UnixMilli(),
		Version: sanitizeCallMetricVersion(input.Version),
		Host:    host,
		Runtime: runtimeName,
		Event:   event,
		OK:      input.OK,
		Ms:      ms,
		Tool:    canonicalCallToolName(input.Tool),
	}
	if input.LagMs != nil {
		lag := *input.LagMs
		if lag < 0 || math.IsNaN(lag) || math.IsInf(lag, 0) {
			lag = 0
		}
		record.LagMs = &lag
	}
	line, err := json.Marshal(record)
	if err != nil {
		return false
	}
	line = append(line, '\n')

	dir := callMetricsDir()
	if dir == "" {
		return false
	}
	// An existing metrics folder is used exactly as found: never chmodded,
	// and never followed when it is a symlink (OpenRoot itself follows the
	// directory name, so the final component is checked first). Only a
	// folder we create gets the private 0700 mode from mkdir itself.
	if info, err := os.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return false
		}
	} else if os.IsNotExist(err) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return false
		}
		if info, err := os.Lstat(dir); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return false
		}
	} else {
		return false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()

	name := now.Format("2006-01-02") + ".jsonl"
	// Never append through a symlink (or onto a non-regular file).
	if info, err := root.Lstat(name); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return false
		}
	} else if !os.IsNotExist(err) {
		return false
	}
	// Exclusive creation detects whether this write creates today's file;
	// pruning runs only in that case.
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	created := err == nil
	if err != nil {
		if !os.IsExist(err) {
			return false
		}
		file, err = root.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return false
		}
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if created {
		pruneOldCallMetricLogs(root, now)
	}
	if _, err := file.Write(line); err != nil {
		return false
	}
	return true
}

// callMetricState carries one tools/call's timing context. The atomic flag
// guarantees a single record even when several layers race to report the
// same outcome (middleware vs task finisher).
type callMetricState struct {
	version  string
	host     string
	tool     string
	started  time.Time
	recorded atomic.Bool
}

type callMetricContextKey struct{}

func metaFromCallParams(params *mcp.CallToolParamsRaw) mcp.Meta {
	if params == nil {
		return nil
	}
	return params.Meta
}

func toolNameFromCallParams(params *mcp.CallToolParamsRaw) string {
	if params == nil {
		return ""
	}
	return params.Name
}

// newCallMetricState starts timing for a tools/call routed through the MCP
// middleware, using the server's true version.
func newCallMetricState(ctx context.Context, version string, meta mcp.Meta, tool string, clientName string) (*callMetricState, context.Context) {
	state := &callMetricState{
		version: sanitizeCallMetricVersion(version),
		host:    detectCallHostWithClientName(meta, os.LookupEnv, clientName),
		tool:    tool,
		started: time.Now(),
	}
	return state, context.WithValue(ctx, callMetricContextKey{}, state)
}

// callMetricStateFromContext returns the middleware-owned state, or nil for
// direct internal callers (which are not recorded: only real middleware
// traffic and its pending-task finisher produce metrics).
func callMetricStateFromContext(ctx context.Context) *callMetricState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(callMetricContextKey{}).(*callMetricState)
	return state
}

// callOutcomeOK classifies a finished tools/call: a transport error or a
// returned isError result is a failed call.
func callOutcomeOK(result mcp.Result, err error) bool {
	if err != nil {
		return false
	}
	if call, ok := result.(*mcpToolCallResult); ok && call != nil {
		return !call.IsError
	}
	return true
}

func (s *callMetricState) recordOK(ok bool, elapsed time.Duration) {
	if s == nil {
		return
	}
	if !s.recorded.CompareAndSwap(false, true) {
		return
	}
	// Fractional milliseconds are preserved: sub-ms calls must not
	// collapse to a synthetic 0.
	ms := float64(elapsed.Nanoseconds()) / 1e6
	if ms < 0 {
		ms = 0
	}
	writeCallMetric(callMetricInput{
		Version: s.version,
		Host:    s.host,
		Runtime: callMetricRuntimeGo,
		Event:   callMetricEventCall,
		OK:      ok,
		Ms:      ms,
		Tool:    s.tool,
	})
}

func (s *callMetricState) record(result mcp.Result, err error) {
	if s == nil {
		return
	}
	s.recordOK(callOutcomeOK(result, err), time.Since(s.started))
}
