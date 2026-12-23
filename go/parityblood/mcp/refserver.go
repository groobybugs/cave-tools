//go:build parityblood

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/groobybugs/cave-tools/go/internal/types"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	serverName         = "cave-tools"
	bootLine           = "Cave Tools MCP server running on stdio"
	minModernProtocol  = "2026-07-28"
	completeResultType = "complete"
	defaultCacheScope  = "public"
)

type mcpToolListResult struct {
	mcp.ResultBase
	ResultType string           `json:"resultType,omitempty"`
	TTLMs      *int             `json:"ttlMs,omitempty"`
	CacheScope string           `json:"cacheScope,omitempty"`
	Tools      []fixtureToolDef `json:"tools"`
}

type mcpToolCallResult struct {
	mcp.ResultBase
	ResultType string          `json:"resultType,omitempty"`
	Content    []types.Content `json:"-"`
	IsError    bool            `json:"isError,omitempty"`
}

// MarshalJSON mirrors go/internal/server mcpToolCallResult (content, isError, _meta).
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

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

type serverState struct {
	version          string
	instructions     string
	capabilitiesJSON string
	backend          *fixtureBackend
	tasks            *taskStore
}

func newServerState(version, instructions, capabilitiesJSON string) *serverState {
	ts := newTaskStore()
	if raw := os.Getenv("CAVE_MCP_FIXED_TIME_NS"); raw != "" {
		if ns, err := strconv.ParseInt(raw, 10, 64); err == nil {
			ts.fixedNs = &ns
		}
	}
	ts.detIDs = os.Getenv("CAVE_MCP_DETERMINISTIC_IDS") == "1"
	return &serverState{
		version:          version,
		instructions:     instructions,
		capabilitiesJSON: capabilitiesJSON,
		backend:          newFixtureBackend(),
		tasks:            ts,
	}
}

func (st *serverState) dataDir() string {
	override := strings.TrimSpace(os.Getenv("CAVE_TOOLS_DATA_DIR"))
	if override != "" {
		return override
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "cave-tools")
}

func (st *serverState) jobsDir() string {
	return filepath.Join(st.dataDir(), "jobs")
}

func (st *serverState) newMCPServer() *mcp.Server {
	var capabilities *mcp.ServerCapabilities
	if st.capabilitiesJSON != "" {
		capabilities = &mcp.ServerCapabilities{}
		if err := json.Unmarshal([]byte(st.capabilitiesJSON), capabilities); err != nil {
			panic(err)
		}
	} else {
		capabilities = &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}
	}
	if tasksEnabled() {
		capabilities.AddExtension(tasksExtension, map[string]any{})
	}
	server := mcp.NewServer(
		&mcp.Implementation{Name: serverName, Version: st.version},
		&mcp.ServerOptions{Instructions: st.instructions, Capabilities: capabilities},
	)
	if tasksEnabled() {
		if err := st.registerTaskMethods(server); err != nil {
			panic(err)
		}
	}
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			switch method {
			case "initialize":
				result, err := next(ctx, method, req)
				if init, ok := result.(*mcp.InitializeResult); ok && init.Capabilities != nil {
					caps := *init.Capabilities
					caps.Extensions = nil
					init.Capabilities = &caps
				}
				return result, err
			case "tools/list":
				res := &mcpToolListResult{Tools: fixtureToolDefs()}
				if usesModernProtocol(req) {
					ttl := 0
					res.ResultType = completeResultType
					res.TTLMs = &ttl
					res.CacheScope = defaultCacheScope
				}
				return res, nil
			case "tools/call":
				params, _ := req.GetParams().(*mcp.CallToolParamsRaw)
				callCtx := ctx
				if token, ok := progressTokenFromCallParams(params); ok {
					if session, ok := req.GetSession().(*mcp.ServerSession); ok {
						callCtx = withProgressReporter(callCtx, func(progress, total float64, message string) {
							_ = session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
								ProgressToken: token,
								Progress:      progress,
								Total:         total,
								Message:       message,
							})
						})
					}
				}
				result, err := st.callToolMaybeTask(callCtx, req)
				if err == nil {
					if r, ok := result.(*mcpToolCallResult); ok && r != nil && usesModernProtocol(req) {
						r.ResultType = completeResultType
					}
				}
				return result, err
			default:
				return next(ctx, method, req)
			}
		}
	})
	return server
}

func (st *serverState) callToolForRequest(ctx context.Context, req mcp.Request) (mcp.Result, error) {
	params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
	if !ok || params == nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "missing tool call parameters"}
	}
	args, _, _, argsErr := decodeCallArgumentsDetailed(params.Arguments)
	if argsErr != nil {
		return nil, argsErr
	}
	result, err := st.backend.callTool(ctx, params.Name, args, params.Meta)
	if err != nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
	}
	return toolCallResult(result), nil
}

func toolCallResult(result types.ToolResult) *mcpToolCallResult {
	content := result.Content
	if content == nil {
		content = []types.Content{}
	}
	return &mcpToolCallResult{ResultBase: mcp.ResultBase{Meta: result.Meta}, Content: content, IsError: result.IsError}
}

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
	return ok && version >= minModernProtocol
}

func runRefServer(ctx context.Context, version string, stdin io.Reader, stdout, stderr io.Writer) error {
	_ = bytes.TrimSpace(nil)
	st := newServerState(version, os.Getenv("CAVE_MCP_INSTRUCTIONS"), os.Getenv("CAVE_MCP_CAPABILITIES"))
	server := st.newMCPServer()
	transport := &mcp.IOTransport{
		Reader: io.NopCloser(stdin),
		Writer: nopWriteCloser{stdout},
	}
	fmt.Fprintln(stderr, bootLine)
	return server.Run(ctx, transport)
}
