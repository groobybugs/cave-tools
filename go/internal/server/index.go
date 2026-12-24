// Package server is the MCP entry layer: tool list, dispatch, profile and the
// stdio server.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/daemon"
	"github.com/groobybugs/cave-tools/go/internal/jsjson"
	callruntime "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/statusline"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

const (
	serverName = "cave-tools"
	// bootLine is the exact stderr line TS prints after connecting stdio.
	bootLine = "Cave Tools MCP server running on stdio"
	// minModernProtocolVersion is the SEP-2575 revision requiring resultType
	// (and cache metadata on tools/list) in responses.
	minModernProtocolVersion = "2026-07-28"
	completeResultType       = "complete"
	defaultCacheScope        = "public"
)

// mcpToolListResult keeps the TS tool order and the ToolDefinition field order
// (name, annotations, description, inputSchema). The SDK's own tools/list sorts
// by name, which would break the published order.
type mcpToolListResult struct {
	mcp.ResultBase
	ResultType string                 `json:"resultType,omitempty"`
	TTLMs      *int                   `json:"ttlMs,omitempty"`
	CacheScope string                 `json:"cacheScope,omitempty"`
	Tools      []types.ToolDefinition `json:"tools"`
}

// mcpToolCallResult marshals content blocks directly from types.Content, so
// image/resource payloads stay byte-identical to TS (the SDK re-encodes []byte
// and uses a different key order).
type mcpToolCallResult struct {
	mcp.ResultBase
	ResultType string          `json:"resultType,omitempty"`
	Content    []types.Content `json:"content"`
	IsError    bool            `json:"isError,omitempty"`
}

// MarshalJSON keeps the TS ToolResult field order: content, isError, _meta
// (plus resultType when serving >= 2026-07-28).
func (r *mcpToolCallResult) MarshalJSON() ([]byte, error) {
	wire := struct {
		ResultType string          `json:"resultType,omitempty"`
		Content    []types.Content `json:"content"`
		IsError    bool            `json:"isError,omitempty"`
		Meta       map[string]any  `json:"_meta,omitempty"`
	}{ResultType: r.ResultType, Content: r.Content, IsError: r.IsError, Meta: r.Meta}
	if wire.Content == nil {
		wire.Content = []types.Content{}
	}
	return marshalJSONNoEscape(wire)
}

// marshalJSONNoEscape mirrors the SDK transport's JSON options: TS
// JSON.stringify leaves <, > and & literal, so the custom result marshaller
// must not HTML-escape them either.
func marshalJSONNoEscape(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}

// newMCPServer builds the MCP server and installs the list/call handlers.
// port of src/index.ts:new Server(...)
func newMCPServer(version string) *mcp.Server {
	// TS advertises capabilities.tools = {} (no listChanged).
	capabilities := &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}
	if tasksEnabled() {
		capabilities.AddExtension(tasksExtension, map[string]any{})
	}
	server := mcp.NewServer(
		&mcp.Implementation{Name: serverName, Version: version},
		&mcp.ServerOptions{Capabilities: capabilities},
	)
	if tasksEnabled() {
		if err := registerTaskMethods(server); err != nil {
			panic(err) // only fails if a name shadows a standard method
		}
	}
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			switch method {
			case "initialize":
				// Extensions are a 2026-07-28 (server/discover) feature. The
				// legacy handshake stays byte-identical to TS.
				result, err := next(ctx, method, req)
				if init, ok := result.(*mcp.InitializeResult); ok && init.Capabilities != nil {
					caps := *init.Capabilities
					caps.Extensions = nil
					init.Capabilities = &caps
				}
				return result, err
			case "tools/list":
				res := &mcpToolListResult{Tools: listToolsForRequest(ctx)}
				if usesModernProtocol(req) {
					ttl := 0
					res.ResultType = completeResultType
					res.TTLMs = &ttl
					res.CacheScope = defaultCacheScope
				}
				return res, nil
			case "tools/call":
				// Time the actual tools/call response exactly once here at
				// the MCP layer. The daemon path funnels through this same
				// middleware in the thin client (the daemon server calls
				// dispatch directly), so daemon-backed calls are recorded
				// once too. The one exception is an in-memory task handle:
				// that response is not the completed call, so the task
				// finisher records when the underlying call finishes.
				params, _ := req.GetParams().(*mcp.CallToolParamsRaw)
				state, metricCtx := newCallMetricState(ctx, version, metaFromCallParams(params), toolNameFromCallParams(params), callHostClientName(req))
				callCtx := metricCtx
				if token, ok := progressTokenFromCallParams(params); ok {
					if session, ok := req.GetSession().(*mcp.ServerSession); ok {
						callCtx = callruntime.WithProgressReporter(callCtx, func(progress, total float64, message string) {
							_ = session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
								ProgressToken: token,
								Progress:      progress,
								Total:         total,
								Message:       message,
							})
						})
					}
				}
				result, err := callToolMaybeTask(callCtx, req)
				if err == nil {
					result = applyJobPiggyback(result, params, req)
					if r, ok := result.(*mcpToolCallResult); ok && r != nil && usesModernProtocol(req) {
						r.ResultType = completeResultType
					}
					if !isPendingInMemoryTaskResult(result) {
						state.record(result, err)
					}
					// Keep the statusline badge fresh in-process instead of
					// spawning `status --emit-statusline` per tool call.
					// Debounced and off the response path.
					statusline.Schedule()
				} else {
					state.record(result, err)
				}
				return result, err
			default:
				return next(ctx, method, req)
			}
		}
	})
	return server
}

// progressTokenFromCallParams returns params._meta.progressToken when the
// caller supplied a non-nil token.
func progressTokenFromCallParams(params *mcp.CallToolParamsRaw) (any, bool) {
	if params == nil || params.Meta == nil {
		return nil, false
	}
	token, ok := params.Meta["progressToken"]
	if !ok || token == nil {
		return nil, false
	}
	return token, true
}

// usesModernProtocol reports whether the incoming request carries a SEP-2575
// per-request protocolVersion >= 2026-07-28 in params._meta.
func usesModernProtocol(req mcp.Request) bool {
	if req == nil {
		return false
	}
	params := req.GetParams()
	if params == nil {
		return false
	}
	if v := reflect.ValueOf(params); v.Kind() == reflect.Ptr && v.IsNil() {
		return false
	}
	meta := params.GetMeta()
	if meta == nil {
		return false
	}
	version, ok := meta[mcp.MetaKeyProtocolVersion].(string)
	return ok && version >= minModernProtocolVersion
}

// listToolsForRequest mirrors the TS list handler: daemon list first when
// enabled (nil falls back), then the process profile filter.
// port of src/index.ts:server.setRequestHandler(ListToolsRequestSchema)
func listToolsForRequest(ctx context.Context) []types.ToolDefinition {
	var tools []types.ToolDefinition
	if daemon.DaemonEnabled() {
		if remote, err := daemon.GetDaemonClient().List(ctx); err == nil && remote != nil {
			tools = FilterByProfile(remote, func(tool types.ToolDefinition) string { return tool.Name })
		}
	}
	if tools == nil {
		tools = ListedTools()
	}
	if tools == nil {
		return []types.ToolDefinition{}
	}
	return tools
}

// callToolForRequest mirrors the TS call handler: daemon first only when
// enabled; fall back locally only when the request was never sent.
// port of src/index.ts:server.setRequestHandler(CallToolRequestSchema)
func callToolForRequest(ctx context.Context, req mcp.Request) (mcp.Result, error) {
	params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
	if !ok || params == nil {
		return nil, &jsonrpc.Error{
			Code:    jsonrpc.CodeInvalidParams,
			Message: "missing tool call parameters",
		}
	}
	sessionID := sessionIDFromMeta(params.Meta)
	args, state, cleanArgs, argsErr := decodeCallArgumentsDetailed(params.Arguments)
	if argsErr != nil {
		return nil, argsErr
	}
	if _, set := args["force"]; params.Name == "cave__read" && args != nil && !set && isScriptCall(params.Meta) {
		args["force"] = true
		cleanArgs = nil // the raw bytes no longer match args
	}

	if daemon.DaemonEnabled() {
		call := &callruntime.CallContext{
			SessionID: sessionID,
			Cwd:       processCwd(),
			Env:       callruntime.CachedEnvFromEnviron(os.Environ()),
		}
		outcome, err := daemon.GetDaemonClient().CallRaw(ctx, params.Name, args, cleanArgs, call)
		if err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
		}
		if outcome.Sent {
			return toolCallResult(outcome.Result), nil
		}
	}
	result, err := callTool(ctx, params.Name, args, &callruntime.CallContext{
		SessionID: sessionID,
		Env:       callruntime.CachedEnvFromEnviron(os.Environ()),
	}, state)
	if err != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
	}
	return toolCallResult(result), nil
}

// toolCallResult converts one dispatch result without touching its blocks.
func toolCallResult(result types.ToolResult) *mcpToolCallResult {
	content := result.Content
	if content == nil {
		content = []types.Content{}
	}
	return &mcpToolCallResult{ResultBase: mcp.ResultBase{Meta: result.Meta}, Content: content, IsError: result.IsError}
}

// isScriptCall reports a call Claude Code made from inside a code-mode script,
// marked by these tool_use_id prefixes (observed, undocumented). A script needs
// the file text, not the "unchanged since read" stub.
func isScriptCall(meta mcp.Meta) bool {
	id, _ := meta["claudecode/toolUseId"].(string)
	return strings.HasPrefix(id, "toolu_cc_") || strings.HasPrefix(id, "repl_")
}

// sessionIDFromMeta mirrors String(_meta?.["ai.opencode/sessionID"] ??
// _meta?.sessionID ?? "default").
func sessionIDFromMeta(meta mcp.Meta) string {
	if meta == nil {
		return "default"
	}
	if value, ok := meta["ai.opencode/sessionID"]; ok && value != nil {
		return jsString(value)
	}
	if value, ok := meta["sessionID"]; ok && value != nil {
		return jsString(value)
	}
	return "default"
}

// decodeCallArguments distinguishes an absent arguments value from an explicit
// null (TS undefined vs null) and decodes JSON objects into the dispatch map.
// TS's MCP SDK validates `arguments` as z.record() before dispatch, so a
// present non-record value is rejected with the same zod message.
func decodeCallArguments(raw json.RawMessage) (map[string]any, argsState, error) {
	args, state, _, err := decodeCallArgumentsDetailed(raw)
	return args, state, err
}

// decodeCallArgumentsDetailed also returns the raw JSON bytes when they are
// already safe to forward to the daemon (finite numbers, no -0), avoiding the
// recursive jsjson.StringifyValue copy on the common clean path.
func decodeCallArgumentsDetailed(raw json.RawMessage) (map[string]any, argsState, json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, argsUndefined, nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, argsUndefined, nil, nil
	}
	switch trimmed[0] {
	case 'n':
		return nil, argsPresent, nil, zodArgumentsError("null")
	case '[':
		return nil, argsPresent, nil, zodArgumentsError("array")
	case '"':
		return nil, argsPresent, nil, zodArgumentsError("string")
	case 't', 'f':
		return nil, argsPresent, nil, zodArgumentsError("boolean")
	case '{':
		parsed, err := jsjson.Parse(string(trimmed))
		if err != nil {
			return map[string]any{}, argsPresent, nil, nil
		}
		args, ok := parsed.(map[string]any)
		if !ok || args == nil {
			return map[string]any{}, argsPresent, nil, nil
		}
		var clean json.RawMessage
		if rawJSONCleanForDaemon(trimmed) {
			clean = json.RawMessage(trimmed)
		}
		return args, argsPresent, clean, nil
	default:
		return nil, argsPresent, nil, zodArgumentsError("number")
	}
}

// rawJSONCleanForDaemon reports whether every JSON number is already a finite,
// non-negative-zero value (what JSON.stringify would emit unchanged). Strings
// are skipped so ordinary text payloads stay on the no-copy path.
func rawJSONCleanForDaemon(raw []byte) bool {
	inString := false
	escaped := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c == '-' || (c >= '0' && c <= '9') {
			negative := c == '-'
			if negative {
				i++
				if i >= len(raw) {
					return false
				}
				if raw[i] == '0' {
					return false
				}
			}
			digits := 0
			for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
				digits++
				i++
			}
			if digits > 300 {
				return false
			}
			if i < len(raw) && raw[i] == '.' {
				i++
				for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
					i++
				}
			}
			if i < len(raw) && (raw[i] == 'e' || raw[i] == 'E') {
				return false
			}
			i--
		}
	}
	return true
}

// zodArgumentsError reproduces the TS MCP SDK's zod issue JSON for a
// non-record `arguments` value.
func zodArgumentsError(received string) error {
	issues := []struct {
		Expected string   `json:"expected"`
		Code     string   `json:"code"`
		Path     []string `json:"path"`
		Message  string   `json:"message"`
	}{{
		Expected: "record",
		Code:     "invalid_type",
		Path:     []string{"params", "arguments"},
		Message:  "Invalid input: expected record, received " + received,
	}}
	message, err := json.MarshalIndent(issues, "", "  ")
	if err != nil {
		return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "Invalid arguments"}
	}
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: string(message)}
}

// ShutdownSaveLimit bounds the final stats save and badge refresh so a locked
// database cannot hang process exit.
const ShutdownSaveLimit = 1500 * time.Millisecond

// FinalizeShutdown flushes the final stats snapshot and rewrites the statusline
// badge from that saved state, waiting at most ShutdownSaveLimit.
func FinalizeShutdown() {
	finalizeShutdownWithin(ShutdownSaveLimit)
}

func finalizeShutdownWithin(timeout time.Duration) {
	if timeout <= 0 {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		compression.FlushAllStats()
		statusline.FlushFinal()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func waitHousekeeping(done <-chan struct{}, timeout time.Duration) {
	if timeout <= 0 {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// StartServer runs the MCP stdio server until the transport closes or ctx is
// canceled. stderr receives the same one-line boot message as TS; nothing is
// written to stdout except JSON-RPC frames.
// port of src/index.ts:startServer
func StartServer(ctx context.Context, version string, stdin io.Reader, stdout, stderr io.Writer) error {
	server := newMCPServer(version)
	transport := &mcp.IOTransport{
		Reader: io.NopCloser(stdin),
		Writer: nopWriteCloser{stdout},
	}
	fmt.Fprintln(stderr, bootLine)
	// With the daemon, housekeeping runs there; this process stays thin.
	// Schedule housekeeping after setting up the transport so initialize and
	// tools/list never wait behind DB opens, migration or directory scans.
	var housekeepingDone <-chan struct{}
	if !daemon.DaemonEnabled() {
		done := make(chan struct{})
		housekeepingDone = done
		go func() {
			defer close(done)
			defer func() { _ = recover() }()
			// Probe env once so unknown Claude Code / subagent keys log at boot.
			compression.IsSubagentContext(context.Background())
			compression.PruneDeadSessions()
			_, _ = callruntime.PruneJobs()
			// Archive retention (24h), fire-and-forget like TS.
			compression.CleanupArchives()
		}()
	}
	runErr := server.Run(ctx, transport)
	shutdownStart := time.Now()
	// Wait for housekeeping on exit so tests and callers can remove their data
	// directory without racing a late DB/directory scan, but share the bounded
	// shutdown budget so a locked database cannot hang exit.
	if housekeepingDone != nil {
		waitHousekeeping(housekeepingDone, ShutdownSaveLimit-time.Since(shutdownStart))
	}
	// Persist every answered call before the badge reads the final DB state.
	finalizeShutdownWithin(ShutdownSaveLimit - time.Since(shutdownStart))
	if runErr != nil {
		if ctx != nil && ctx.Err() != nil {
			return nil
		}
		return runErr
	}
	return nil
}

// nopWriteCloser lets an io.Writer stand in for the transport's WriteCloser.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
