package server

// MCP-server piggyback job notifications.
//
// Hosts with dedicated job hooks (opencode, codex, cursor) get notifications
// through those hooks. For every other host, a finished cave__bash_start job
// is summarized on the next tools/call in the same session by appending one
// extra text content block, leaving the tool's own content untouched.

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

const (
	piggybackTailBytes     int64 = 16384
	piggybackTailMaxLines        = 20
	piggybackTailMaxChars        = 1500
	piggybackTailMaxLineCh       = 240
)

// jobPiggybackTracker maps a caller session id to job ids started through
// cave__bash_start in that session and not yet completed or explicitly
// inspected. It is in-memory per server process.
var jobPiggybackTracker = struct {
	mu      sync.Mutex
	pending map[string][]string
}{pending: map[string][]string{}}

func jobPiggybackNotifyOff() bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv("CAVE_TOOLS_JOB_NOTIFY")))
	return value == "off" || value == "0" || value == "false"
}

func jobPiggybackEnabled(host string) bool {
	if jobPiggybackNotifyOff() {
		return false
	}
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("CAVE_TOOLS_JOB_PIGGYBACK")))
	switch raw {
	case "0", "false", "off":
		return false
	case "1", "true", "on", "all":
		return true
	}
	// Default: auto. Dedicated host hooks already cover these hosts.
	switch host {
	case "opencode", "codex", "cursor":
		return false
	}
	return true
}

func jobNotifyFailuresOnly() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("CAVE_TOOLS_JOB_NOTIFY_MODE")), "failures")
}

func jobFailed(job *storage.JobRecord) bool {
	if job == nil {
		return false
	}
	switch job.State {
	case storage.JobLost:
		return true
	case storage.JobExited:
		return job.Signal != nil || job.ExitCode == nil || *job.ExitCode != 0
	}
	return false
}

type jobOutputMode int

const (
	jobOutputAll jobOutputMode = iota
	jobOutputOff
	jobOutputFailures
)

func jobNotifyOutputMode() jobOutputMode {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CAVE_TOOLS_JOB_NOTIFY_OUTPUT"))) {
	case "off", "0", "false":
		return jobOutputOff
	case "failures":
		return jobOutputFailures
	default:
		return jobOutputAll
	}
}

func piggybackRegister(sessionID, jobID string) {
	if sessionID == "" || jobID == "" {
		return
	}
	jobPiggybackTracker.mu.Lock()
	defer jobPiggybackTracker.mu.Unlock()
	for _, existing := range jobPiggybackTracker.pending[sessionID] {
		if existing == jobID {
			return
		}
	}
	jobPiggybackTracker.pending[sessionID] = append(jobPiggybackTracker.pending[sessionID], jobID)
}

func piggybackRemove(sessionID, jobID string) {
	jobPiggybackTracker.mu.Lock()
	defer jobPiggybackTracker.mu.Unlock()
	ids := jobPiggybackTracker.pending[sessionID]
	if len(ids) == 0 {
		return
	}
	remaining := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != jobID {
			remaining = append(remaining, id)
		}
	}
	if len(remaining) == 0 {
		delete(jobPiggybackTracker.pending, sessionID)
	} else {
		jobPiggybackTracker.pending[sessionID] = remaining
	}
}

// piggybackDrain inspects pending jobs for sessionID, removes terminal ones,
// and returns summaries for the ones that should be reported. The fast path
// (no tracked jobs for the session) performs no disk or database I/O.
func piggybackDrain(sessionID string) []string {
	jobPiggybackTracker.mu.Lock()
	defer jobPiggybackTracker.mu.Unlock()
	ids := jobPiggybackTracker.pending[sessionID]
	if len(ids) == 0 {
		return nil
	}
	remaining := make([]string, 0, len(ids))
	summaries := make([]string, 0, len(ids))
	failuresOnly := jobNotifyFailuresOnly()
	for _, id := range ids {
		job, err := rt.GetJobInfo(id)
		if err != nil {
			remaining = append(remaining, id)
			continue
		}
		if job == nil {
			continue
		}
		if job.State == storage.JobRunning {
			remaining = append(remaining, id)
			continue
		}
		switch job.State {
		case storage.JobKilled:
			// Killed jobs were stopped explicitly; never report them.
			continue
		case storage.JobExited:
			if failuresOnly && !jobFailed(job) {
				continue
			}
			summaries = append(summaries, formatJobSummary(job))
		case storage.JobLost:
			summaries = append(summaries, formatJobSummary(job))
		}
	}
	if len(remaining) == 0 {
		delete(jobPiggybackTracker.pending, sessionID)
	} else {
		jobPiggybackTracker.pending[sessionID] = remaining
	}
	return summaries
}

func formatJobSummary(job *storage.JobRecord) string {
	var header string
	switch job.State {
	case storage.JobExited:
		code := "null"
		if job.ExitCode != nil {
			code = strconv.FormatInt(*job.ExitCode, 10)
		}
		signal := ""
		if job.Signal != nil && *job.Signal != "" {
			signal = " (signal " + *job.Signal + ")"
		}
		header = "cave job " + job.JobID + " exited with exit code " + code + signal
	case storage.JobLost:
		header = "cave job " + job.JobID + " lost"
	default:
		return ""
	}

	includeTail := false
	switch jobNotifyOutputMode() {
	case jobOutputOff:
		includeTail = false
	case jobOutputFailures:
		includeTail = jobFailed(job)
	default:
		includeTail = true
	}
	if !includeTail {
		return header
	}
	if tail := boundedJobTail(job); tail != "" {
		return header + "\n" + tail
	}
	return header
}

func jobHeaderLine(line string) bool {
	return strings.HasPrefix(line, "# cave-job ") ||
		strings.HasPrefix(line, "# command: ") ||
		strings.HasPrefix(line, "# started: ")
}

func piggyUTF16(value string) []uint16 {
	return utf16.Encode([]rune(value))
}

func piggyFromUTF16(units []uint16) string {
	return string(utf16.Decode(units))
}

// boundedJobTail reads at most the final 16 KiB of a regular, non-symlink
// job log, removes the job preamble/raw command/paths, redacts secrets, and
// caps lines/characters with a pointer to cave__bash_status.
func boundedJobTail(job *storage.JobRecord) string {
	if job == nil || job.LogPath == "" {
		return ""
	}
	info, err := os.Lstat(job.LogPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() <= 0 {
		return ""
	}
	file, err := os.Open(job.LogPath)
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() {
		return ""
	}
	size := opened.Size()
	if size <= 0 {
		return ""
	}
	start := size - piggybackTailBytes
	if start < 0 {
		start = 0
	}
	length := size - start
	if length > piggybackTailBytes {
		length = piggybackTailBytes
	}
	buf := make([]byte, int(length))
	n, _ := file.ReadAt(buf, start)
	if n == 0 {
		return ""
	}
	text := string(buf[:n])
	if start > 0 {
		// Reading a tail can begin mid-line; drop that partial line.
		newline := strings.IndexByte(text, '\n')
		if newline < 0 {
			return ""
		}
		text = text[newline+1:]
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")

	command := strings.ReplaceAll(job.Command, "\r\n", "\n")
	if command != "" {
		text = strings.ReplaceAll(text, command, "[command omitted]")
	}
	if job.LogPath != "" {
		text = strings.ReplaceAll(text, job.LogPath, "[log path omitted]")
	}
	if dataDir := storage.CaveToolsDataDir(); dataDir != "" {
		text = strings.ReplaceAll(text, dataDir, "[data dir omitted]")
	}

	lines := strings.Split(text, "\n")
	if len(lines) > 0 && jobHeaderLine(lines[0]) {
		index := 0
		for index < len(lines) && jobHeaderLine(lines[index]) {
			index++
		}
		if index < len(lines) && lines[index] == "" {
			index++
		}
		lines = lines[index:]
	}
	text = compression.RedactSecrets(strings.Join(lines, "\n"))
	lines = strings.Split(text, "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}

	truncated := false
	if len(lines) > piggybackTailMaxLines {
		lines = lines[len(lines)-piggybackTailMaxLines:]
		truncated = true
	}
	for i, line := range lines {
		units := piggyUTF16(line)
		if len(units) > piggybackTailMaxLineCh {
			lines[i] = piggyFromUTF16(units[:piggybackTailMaxLineCh-3]) + "..."
			truncated = true
		}
	}
	body := strings.Join(lines, "\n")
	bodyUnits := piggyUTF16(body)
	if len(bodyUnits) > piggybackTailMaxChars {
		startIndex := len(bodyUnits) - piggybackTailMaxChars
		cutAtLineStart := startIndex == 0 || bodyUnits[startIndex-1] == '\n'
		tailUnits := bodyUnits[startIndex:]
		if !cutAtLineStart {
			for index, unit := range tailUnits {
				if unit == '\n' {
					tailUnits = tailUnits[index+1:]
					break
				}
			}
		}
		body = piggyFromUTF16(tailUnits)
		truncated = true
	}
	if body == "" {
		return ""
	}
	if truncated {
		body += "\n... (truncated; call cave__bash_status { \"jobId\": \"" + job.JobID + "\" } for full output)"
	}
	return body
}

// applyJobPiggyback updates the per-session pending job set and appends a
// single completion block to normal cave__* tool results. Task handles are
// left untouched: only completed calls carry content blocks to extend.
func applyJobPiggyback(result mcp.Result, params *mcp.CallToolParamsRaw, req mcp.Request) mcp.Result {
	if params == nil {
		return result
	}
	toolName := canonicalCallToolName(params.Name)
	if toolName == "" {
		return result
	}
	host := detectCallHostWithClientName(params.Meta, os.LookupEnv, callHostClientName(req))
	if !jobPiggybackEnabled(host) {
		return result
	}
	call, ok := result.(*mcpToolCallResult)
	if !ok || call == nil {
		return result
	}
	sessionID := sessionIDFromMeta(params.Meta)

	if toolName == "cave__bash_status" || toolName == "cave__bash_stop" {
		args, _, _, _ := decodeCallArgumentsDetailed(params.Arguments)
		if raw, exists := args["jobId"]; exists {
			piggybackRemove(sessionID, jsString(raw))
			return result
		}
	}

	summaries := piggybackDrain(sessionID)
	if toolName == "cave__bash_start" && !call.IsError {
		if jobID := jobIDFromToolResult(call); jobID != "" {
			piggybackRegister(sessionID, jobID)
		}
	}
	if len(summaries) == 0 {
		return result
	}
	// Preserve the existing content blocks; the completion summary is an
	// additional block, never a replacement for content[0].
	call.Content = append(call.Content, types.Text("[cave-job completed]\n"+strings.Join(summaries, "\n\n")))
	return call
}
