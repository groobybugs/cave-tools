//go:build parityblood

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/jsjson"
	"github.com/groobybugs/cave-tools/go/internal/types"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// progressReporterKey mirrors callruntime's progress reporter context hook.
type progressReporterKey struct{}

type progressReporter func(progress, total float64, message string)

func withProgressReporter(ctx context.Context, fn progressReporter) context.Context {
	return context.WithValue(ctx, progressReporterKey{}, fn)
}

func reportProgress(ctx context.Context, progress, total float64, message string) {
	if fn, ok := ctx.Value(progressReporterKey{}).(progressReporter); ok && fn != nil {
		fn(progress, total, message)
	}
}

func marshalJSONNoEscape(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}

// fixtureToolDef mirrors types.ToolDefinition plus the prompt-requested _meta
// passthrough field. Meta nil/empty is omitted like map omitempty.
type fixtureToolDef struct {
	Name        string          `json:"name"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Meta        map[string]any  `json:"_meta,omitempty"`
}

func fixtureToolDefs() []fixtureToolDef {
	return []fixtureToolDef{
		{
			Name:        "cave__bash",
			Annotations: json.RawMessage(`{"readOnlyHint":true,"idempotentHint":false,"destructiveHint":false,"openWorldHint":false,"title":"Bash fixture"}`),
			Description: "Fixture shell-like task-eligible tool",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"},"delay_ms":{"type":"number"},"ignore_cancel":{"type":"boolean"},"mode":{"type":"string"},"progress_steps":{"type":"number"},"progress_ms":{"type":"number"},"meta":{"type":"object"}}}`),
		},
		{
			Name:        "cave__bash_start",
			Description: "Fixture durable job start tool",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"jobId":{"type":"string"},"state":{"type":"string"},"start_fail":{"type":"boolean"}}}`),
		},
		{
			Name:        "fixture_media",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string"},"isError":{"type":"boolean"},"meta":{"type":"object"}}}`),
		},
		{
			Name:        "fixture_slow",
			Description: "Non-eligible slow fixture",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"delay_ms":{"type":"number"},"label":{"type":"string"},"ignore_cancel":{"type":"boolean"}}}`),
		},
		{
			Name:        "fixture_job_set",
			Description: "Set fixture job state",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"jobId":{"type":"string"},"state":{"type":"string"},"end_ms":{"type":"number"}}}`),
		},
		{
			Name:        "z_fixture_last",
			Description: "Order fixture <&> with _meta",
			InputSchema: json.RawMessage(`{"type":"object"}`),
			Meta:        map[string]any{"z": "last", "a": 1.0},
		},
	}
}

type jobRecord struct {
	JobID     string
	SessionID string
	StartedAt int64
	EndedAt   *int64
	State     string
}

type fixtureBackend struct {
	mu     sync.Mutex
	jobs   map[string]*jobRecord
	nextID int
}

func newFixtureBackend() *fixtureBackend {
	return &fixtureBackend{jobs: map[string]*jobRecord{}}
}

func argString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	if s, ok := args[key].(string); ok {
		return s
	}
	return ""
}

func argFloat(args map[string]any, key string) float64 {
	if args == nil {
		return 0
	}
	switch v := args[key].(type) {
	case float64:
		return v
	case int64:
		return float64(v)
	}
	return 0
}

func argBool(args map[string]any, key string) bool {
	if args == nil {
		return false
	}
	b, _ := args[key].(bool)
	return b
}

func argMetaMap(args map[string]any) map[string]any {
	if args == nil {
		return nil
	}
	if m, ok := args["meta"].(map[string]any); ok {
		out := make(map[string]any, len(m)+1)
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	return nil
}

func sleepCtx(ctx context.Context, ms float64, ignoreCancel bool) error {
	if ms <= 0 {
		return nil
	}
	if ignoreCancel {
		time.Sleep(time.Duration(ms * float64(time.Millisecond)))
		return nil
	}
	d := time.Duration(ms * float64(time.Millisecond))
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *fixtureBackend) callTool(ctx context.Context, name string, args map[string]any, meta mcp.Meta) (types.ToolResult, error) {
	found := false
	for _, t := range fixtureToolDefs() {
		if t.Name == name {
			found = true
			break
		}
	}
	if !found {
		return types.ToolResult{}, fmt.Errorf("Unknown tool: %s", name)
	}
	switch name {
	case "cave__bash":
		steps := int(argFloat(args, "progress_steps"))
		stepMS := argFloat(args, "progress_ms")
		ignoreCancel := argBool(args, "ignore_cancel")
		for i := 1; i <= steps; i++ {
			if !ignoreCancel {
				select {
				case <-ctx.Done():
					return types.ToolResult{}, ctx.Err()
				default:
				}
			}
			reportProgress(ctx, float64(i), float64(steps), fmt.Sprintf("step %d", i))
			if err := sleepCtx(ctx, stepMS, ignoreCancel); err != nil {
				return types.ToolResult{}, err
			}
		}
		if err := sleepCtx(ctx, argFloat(args, "delay_ms"), ignoreCancel); err != nil {
			return types.ToolResult{}, err
		}
		if protoMsg := argString(args, "fail_protocol"); protoMsg != "" {
			return types.ToolResult{}, errors.New(protoMsg)
		}
		metaOut := argMetaMap(args)
		if argBool(args, "server_info_in_meta") {
			if metaOut == nil {
				metaOut = map[string]any{}
			}
			metaOut["io.modelcontextprotocol/serverInfo"] = map[string]any{"name": "custom", "version": "9"}
		}
		isErr := argBool(args, "isError")
		switch argString(args, "mode") {
		case "media":
			return types.ToolResult{
				Content: []types.Content{
					types.Image("aGk=", "image/png"),
					types.ResourceBlock("file:///x.pdf", "application/pdf", "aGk="),
					types.Text("tail <&>"),
				},
				IsError: isErr,
				Meta:    metaOut,
			}, nil
		case "empty":
			return types.ToolResult{Content: []types.Content{}, IsError: isErr, Meta: metaOut}, nil
		case "nil_content":
			return types.ToolResult{Content: nil, IsError: isErr, Meta: metaOut}, nil
		case "echo":
			raw, err := marshalJSONNoEscape(map[string]any{"args": args})
			if err != nil {
				return types.ToolResult{}, err
			}
			return types.ToolResult{Content: []types.Content{types.Text(string(raw))}, IsError: isErr, Meta: metaOut}, nil
		}
		text := argString(args, "text")
		if args == nil {
			text = "<absent>"
		}
		return types.ToolResult{Content: []types.Content{types.Text(text)}, IsError: isErr, Meta: metaOut}, nil

	case "fixture_media":
		return types.ToolResult{
			Content: []types.Content{
				types.Image("iVBORw0KGgo=", "image/png"),
				types.ResourceBlock("file:///tmp/doc.pdf", "application/pdf", "JVBERi0="),
			},
			IsError: argBool(args, "isError"),
			Meta:    argMetaMap(args),
		}, nil

	case "fixture_slow":
		if err := sleepCtx(ctx, argFloat(args, "delay_ms"), argBool(args, "ignore_cancel")); err != nil {
			return types.ToolResult{}, err
		}
		label := argString(args, "label")
		if label == "" {
			label = "slow-done"
		}
		return types.ToolResult{Content: []types.Content{types.Text(label)}}, nil

	case "cave__bash_start":
		if argBool(args, "start_fail") {
			return types.ToolResult{Content: []types.Content{types.Text("start failed")}, IsError: true}, nil
		}
		b.mu.Lock()
		b.nextID++
		jobID := argString(args, "jobId")
		if jobID == "" {
			jobID = fmt.Sprintf("job-%d", b.nextID)
		}
		state := argString(args, "state")
		if state == "" {
			state = "running"
		}
		started := int64(1700000000000)
		rec := &jobRecord{
			JobID:     jobID,
			SessionID: sessionIDFromMeta(meta),
			StartedAt: started,
			State:     state,
		}
		if state != "running" {
			end := started + 1500
			rec.EndedAt = &end
		}
		b.jobs[jobID] = rec
		b.mu.Unlock()
		return types.ToolResult{Content: []types.Content{types.Text("Background job started\njobId: " + jobID)}}, nil

	case "fixture_job_set":
		jobID := argString(args, "jobId")
		state := argString(args, "state")
		b.mu.Lock()
		if rec, ok := b.jobs[jobID]; ok {
			rec.State = state
			if state == "running" {
				rec.EndedAt = nil
			} else if end := argFloat(args, "end_ms"); end > 0 {
				e := int64(end)
				rec.EndedAt = &e
			} else {
				e := int64(1700000001500)
				rec.EndedAt = &e
			}
		}
		b.mu.Unlock()
		return types.ToolResult{Content: []types.Content{types.Text("state set")}}, nil
	}
	return types.ToolResult{}, errors.New("unhandled fixture")
}

func (b *fixtureBackend) getJob(jobID string) (*jobRecord, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.jobs[jobID]
	if !ok {
		return nil, nil
	}
	cp := *rec
	if rec.EndedAt != nil {
		e := *rec.EndedAt
		cp.EndedAt = &e
	}
	return &cp, nil
}

func (b *fixtureBackend) stopJob(jobID string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.jobs[jobID]
	if !ok {
		return false, nil
	}
	if rec.State == "running" {
		rec.State = "killed"
		e := rec.StartedAt + 2500
		rec.EndedAt = &e
	}
	return true, nil
}

func (b *fixtureBackend) statusResult(ctx context.Context, job *jobRecord) (*mcpToolCallResult, error) {
	_ = ctx
	return toolCallResult(types.ToolResult{
		Content: []types.Content{types.Text("status for " + job.JobID + " state " + job.State)},
	}), nil
}

// jsString and number formatting copied from go/internal/server (dispatch.go).
func jsString(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		return jsNumberString(v)
	case float32:
		return jsNumberString(float64(v))
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case json.Number:
		number, err := strconv.ParseFloat(string(v), 64)
		if err != nil {
			return string(v)
		}
		return jsNumberString(number)
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			if item == nil {
				continue
			}
			parts[i] = jsString(item)
		}
		return strings.Join(parts, ",")
	case []string:
		return strings.Join(v, ",")
	default:
		return "[object Object]"
	}
}

func jsNumberString(value float64) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "Infinity"
	case math.IsInf(value, -1):
		return "-Infinity"
	case value == 0:
		return "0"
	}
	abs := math.Abs(value)
	if abs >= 1e-6 && abs < 1e21 {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	formatted := strconv.FormatFloat(value, 'e', -1, 64)
	if index := strings.IndexByte(formatted, 'e'); index >= 0 {
		mantissa, exponent := formatted[:index], formatted[index+1:]
		exponentSign := ""
		if strings.HasPrefix(exponent, "+") || strings.HasPrefix(exponent, "-") {
			exponentSign = exponent[:1]
			exponent = exponent[1:]
		}
		exponent = strings.TrimLeft(exponent, "0")
		if exponent == "" {
			exponent = "0"
		}
		if exponentSign == "+" {
			exponent = "+" + exponent
		}
		return mantissa + "e" + exponentSign + exponent
	}
	return formatted
}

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

type argsState int

const (
	argsPresent argsState = iota
	argsUndefined
)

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
		return args, argsPresent, trimmed, nil
	default:
		return nil, argsPresent, nil, zodArgumentsError("number")
	}
}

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
