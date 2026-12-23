//go:build parityblood

package daemonparity

// fixtureTools and fixtureCall mirror go/internal/daemon/server_test.go fixtures
// (fixtureCall verbatim so Go daemon wire results are the real reference).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

func fixtureTools() []types.ToolDefinition {
	schema := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)
	return []types.ToolDefinition{
		{Name: "cave__fixture_echo", Description: "fixture echo", InputSchema: schema},
		{Name: "cave__fixture_slow", Description: "fixture slow", InputSchema: schema},
		{Name: "cave__fixture_error", Description: "fixture error", InputSchema: schema},
		{Name: "cave__fixture_stats", Description: "fixture stats", InputSchema: schema},
		{Name: "cave__fixture_number", Description: "fixture number", InputSchema: schema},
		{Name: "cave__fixture_shell", Description: "fixture shell", InputSchema: schema},
	}
}

func fixtureCall(ctx context.Context, tool string, args map[string]any, call *runtime.CallContext) (types.ToolResult, error) {
	text, _ := args["text"].(string)
	switch tool {
	case "cave__fixture_echo":
		compression.ApplyBudget(ctx, "fixture-raw-text", "fixture")
		pid := "nil"
		if call.ClientPID != nil {
			pid = strconv.Itoa(*call.ClientPID)
		}
		line := fmt.Sprintf("echo:%s|cwd=%s|mark=%s|session=%s|ns=%s|pid=%s|client=%s",
			text, runtime.GetCwd(ctx), runtime.GetEnv(ctx)["CT_MARK"],
			call.SessionID, call.SessionNamespace, pid, call.ClientID)
		blocks := []types.Content{types.Text(line)}
		if args["media"] == true {
			blocks = append(blocks, types.Image("aGk=", "image/png"), types.ResourceBlock("file:///fixture", "application/pdf", "aGk="))
		}
		result := types.ToolResult{Content: blocks}
		if args["meta"] == true {
			result.Meta = map[string]any{"fixture": map[string]any{"ok": true}}
		}
		return result, nil
	case "cave__fixture_slow":
		ms := 0.0
		if value, ok := args["ms"].(float64); ok {
			ms = value
		}
		if ms < 0 {
			ms = 0
		}
		if ms > 600000 {
			ms = 600000
		}
		time.Sleep(time.Duration(ms) * time.Millisecond)
		return types.ToolResult{Content: []types.Content{types.Text("slow:" + text)}}, nil
	case "cave__fixture_error":
		return types.ToolResult{}, errors.New("fixture failure")
	case "cave__fixture_stats":
		compression.ApplyBudget(ctx, strings.Repeat("x", 100), "fixture")
		return types.ToolResult{Content: []types.Content{types.Text("stats")}}, nil
	case "cave__fixture_number":
		rendered := "absent"
		if raw, ok := args["n"]; ok {
			if raw == nil {
				rendered = "null"
			} else if number, ok := raw.(float64); ok {
				rendered = strconv.FormatFloat(number, 'g', -1, 64)
			}
		}
		return types.ToolResult{Content: []types.Content{types.Text(rendered)}}, nil
	case "cave__fixture_shell":
		command, _ := args["text"].(string)
		runResult, err := runtime.RunCommand(ctx, command, runtime.RunCommandOptions{})
		if err != nil {
			return types.ToolResult{}, err
		}
		return types.ToolResult{Content: []types.Content{types.Text(runResult.Output)}}, nil
	}
	return types.ToolResult{}, fmt.Errorf("unknown fixture tool %q", tool)
}
