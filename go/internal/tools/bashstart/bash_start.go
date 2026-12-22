// Package bashstart ports src/tools/bash-start.ts: the cave__bash_start tool.
package bashstart

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

// Tool is the cave__bash_start MCP definition.
var Tool = types.ToolDefinition{
	Name:        "cave__bash_start",
	Description: "Start a long command (builds, tests, installs) detached when parallelizing or surviving restarts and its final output should be compressed; returns a jobId and log path immediately. Use cave__bash (timeout<=600s) when waiting sequentially without parallel work, or native background shell for servers/watchers. Continue other work when notifications are enabled; otherwise poll cave__bash_status with jobId and wait<=300 (returns on exit). Stop with cave__bash_stop; never sleep-poll.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string","description":"Shell command to run detached"},"description":{"type":"string","description":"5-10 word summary"},"workdir":{"type":"string","description":"Use instead of cd"}},"required":["command","description"]}`),
	Handler:     handle,
}

// handle is the cave__bash_start handler.
// port of src/tools/bash-start.ts:bashStartTool.handler
func handle(ctx context.Context, args map[string]any) (types.ToolResult, error) {
	if _, hasCommand := args["command"]; !hasCommand {
		if _, hasCmd := args["cmd"]; hasCmd {
			return types.ToolResult{
				Content: []types.Content{types.Text(`Missing required key "command". Use "command", not "cmd"; aliases are not accepted.`)},
				IsError: true,
			}, nil
		}
	}
	command := jsArgString(args, "command")
	description := ""
	if raw, ok := args["description"]; ok && raw != nil {
		description = jsString(raw)
	}
	sessionID := "default"
	if raw, ok := args["__sessionId"]; ok && raw != nil {
		sessionID = jsString(raw)
	}

	var workdir *string
	if raw, ok := args["workdir"]; ok && jsTruthy(raw) {
		cwd, err := rt.ResolveExistingDirectory(ctx, jsString(raw))
		if err != nil {
			return types.ToolResult{
				Content: []types.Content{types.Text("Path not found or not a directory: " + jsString(raw) + ". Check that workdir exists and is a directory.")},
				IsError: true,
			}, nil
		}
		workdir = &cwd
	}

	job, err := rt.StartJob(ctx, rt.StartJobInput{
		Command:   command,
		SessionID: sessionID,
		Workdir:   workdir,
	})
	if err != nil {
		return types.ToolResult{
			Content: []types.Content{types.Text(compression.RedactSecrets("Failed to start background job: " + err.Error()))},
			IsError: true,
		}, nil
	}

	commandText := compression.RedactSecrets(command)
	title := description
	if title == "" {
		title = commandText
	}
	text := "Background job started: " + title + "\n" +
		"jobId: " + job.JobID + "\n" +
		"pid: " + strconv.FormatInt(job.Pid, 10) + "\n" +
		"logPath: " + job.LogPath + "\n" +
		"\n" +
		"With notifications enabled, continue other work. Blocked or no notifications? Poll with cave__bash_status { \"jobId\": \"" + job.JobID + "\", \"wait\": 300 } — wait returns on exit. Use tail_lines=0 for status only, or reuse next_cursor for new output only. Stop with cave__bash_stop."
	return types.ToolResult{Content: []types.Content{types.Text(text)}}, nil
}
