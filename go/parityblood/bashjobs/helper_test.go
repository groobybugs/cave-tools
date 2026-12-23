//go:build parityblood

package bashjobsparity

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
	"github.com/groobybugs/cave-tools/go/internal/tools/bashstart"
	"github.com/groobybugs/cave-tools/go/internal/tools/bashstatus"
	"github.com/groobybugs/cave-tools/go/internal/tools/bashstop"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

// Go helper subprocess: a twin of the Blood probe that calls the real Go tool
// handlers in its own process so every test can use an isolated temp data dir
// despite Go storage's process-wide singleton connection.

type helperReq struct {
	Fn   string          `json:"fn"`
	Args json.RawMessage `json:"args"`
	Ctx  json.RawMessage `json:"ctx"`
}

type helperCtx struct {
	Cwd               string `json:"cwd"`
	SessionID         string `json:"sessionId"`
	Cancelled         bool   `json:"cancelled"`
	Progress          bool   `json:"progress"`
	KillOnCancel      bool   `json:"killOnCancel"`
	CancelAfterMs     *int64 `json:"cancelAfterMs"`
	LiveCancelAfterMs *int64 `json:"liveCancelAfterMs"`
}

func goHelperOK(raw []byte) string {
	return `{"ok":true,"result":` + string(raw) + `}`
}

func goHelperErr(msg string) string {
	b, _ := json.Marshal(msg)
	return `{"ok":false,"error":` + string(b) + `}`
}

func goHelperMain() int {
	in := bufio.NewReaderSize(os.Stdin, 64*1024)
	out := bufio.NewWriter(os.Stdout)
	for {
		line, err := in.ReadString('\n')
		if strings.TrimSpace(line) != "" {
			out.WriteString(goHelperDispatch(line))
			out.WriteByte('\n')
			out.Flush()
		}
		if err != nil {
			if err == io.EOF {
				return 0
			}
			return 1
		}
	}
}

func decodeMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func mapStr(m map[string]any, key, fallback string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return fallback
}

func mapI64(m map[string]any, key string, fallback int64) int64 {
	if v, ok := m[key]; ok {
		if f, ok := v.(float64); ok {
			return int64(f)
		}
	}
	return fallback
}

func mapOptI64(m map[string]any, key string) *int64 {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	if f, ok := v.(float64); ok {
		x := int64(f)
		return &x
	}
	return nil
}

func mapOptStr(m map[string]any, key string) *string {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

func decodeJob(m map[string]any) storage.JobRecord {
	return storage.JobRecord{
		JobID:     mapStr(m, "jobId", ""),
		Pid:       mapI64(m, "pid", 0),
		SessionID: mapStr(m, "sessionId", ""),
		Command:   mapStr(m, "command", ""),
		Workdir:   mapOptStr(m, "workdir"),
		StartedAt: mapI64(m, "startedAt", 0),
		EndedAt:   mapOptI64(m, "endedAt"),
		ExitCode:  mapOptI64(m, "exitCode"),
		Signal:    mapOptStr(m, "signal"),
		State:     storage.JobState(mapStr(m, "state", "exited")),
		LogPath:   mapStr(m, "logPath", ""),
	}
}

func buildGoContext(raw json.RawMessage) (context.Context, *runtime.CallContext, func()) {
	call := runtime.LocalContext("probe")
	var c helperCtx
	if len(raw) > 0 && string(raw) != "null" {
		_ = json.Unmarshal(raw, &c)
	}
	if c.Cwd != "" {
		call.Cwd = c.Cwd
	}
	if c.SessionID != "" {
		call.SessionID = c.SessionID
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	if c.CancelAfterMs != nil && *c.CancelAfterMs >= 0 {
		// Shorten the progress slice in this helper process so a deadline
		// cancels mid-wait like a server with a short ProgressInterval.
		runtime.ProgressInterval = 10 * time.Millisecond
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*c.CancelAfterMs)*time.Millisecond)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	if c.Progress {
		ctx = runtime.WithProgressReporter(ctx, func(progress, total float64, message string) {})
	}
	if c.LiveCancelAfterMs != nil && *c.LiveCancelAfterMs >= 0 {
		var liveTimer *time.Timer
		liveTimer = time.AfterFunc(time.Duration(*c.LiveCancelAfterMs)*time.Millisecond, cancel)
		baseCancel := cancel
		cancel = func() {
			if liveTimer != nil {
				liveTimer.Stop()
			}
			baseCancel()
		}
	}
	if c.Cancelled {
		cancel()
	}
	return ctx, call, cancel
}

func toolHandlerFor(name string) *types.ToolHandler {
	switch name {
	case "handle_start":
		h := bashstart.Tool.Handler
		return &h
	case "handle_status":
		h := bashstatus.Tool.Handler
		return &h
	case "handle_stop":
		h := bashstop.Tool.Handler
		return &h
	}
	return nil
}

func runGoHandlerTool(ctx context.Context, call *runtime.CallContext, name string, args map[string]any) (types.ToolResult, error) {
	h := toolHandlerFor(name)
	if h == nil {
		return types.ToolResult{}, fmt.Errorf("unknown handler %s", name)
	}
	var result types.ToolResult
	var handlerErr error
	runtime.RunWithContext(ctx, call, func(c context.Context) struct{} {
		result, handlerErr = (*h)(c, args)
		return struct{}{}
	})
	return result, handlerErr
}

func resultTextLenGo(r types.ToolResult) uint64 {
	var total uint64
	for _, c := range r.Content {
		if t, ok := c.(types.TextContent); ok {
			total += uint64(len(t.Text))
		}
	}
	return total
}

func goHelperDefinition(fn string) string {
	var def types.ToolDefinition
	switch fn {
	case "definition_start":
		def = bashstart.Tool
	case "definition_status":
		def = bashstatus.Tool
	case "definition_stop":
		def = bashstop.Tool
	}
	b, err := json.Marshal(def)
	if err != nil {
		return goHelperErr(err.Error())
	}
	return goHelperOK(b)
}

func goProcessStartTime(pid int64) (string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 || i+2 >= len(s) {
		return "", fmt.Errorf("malformed /proc/%d/stat", pid)
	}
	fields := strings.Fields(s[i+2:])
	if len(fields) <= 19 {
		return "", fmt.Errorf("malformed /proc/%d/stat", pid)
	}
	state := fields[0]
	if state == "Z" || state == "X" || state == "x" {
		return "", fmt.Errorf("zombie /proc/%d/stat", pid)
	}
	return fields[19], nil
}

func goWriteIdentity(args map[string]any) error {
	jobID := mapStr(args, "jobId", "")
	pid := mapI64(args, "pid", 0)
	startTime, err := goProcessStartTime(pid)
	if err != nil {
		return nil
	}
	path := runtime.IdentityPathFor(jobID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	payload := map[string]any{
		"version":   1,
		"jobId":     jobID,
		"pid":       pid,
		"startTime": startTime,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(path, b, 0o600)
}

func goWriteResult(args map[string]any) error {
	jobID := mapStr(args, "jobId", "")
	path := runtime.ResultPathFor(jobID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	payload := map[string]any{
		"version":  1,
		"jobId":    jobID,
		"endedAt":  mapI64(args, "endedAt", 0),
		"exitCode": mapOptI64(args, "exitCode"),
		"signal":   mapOptStr(args, "signal"),
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(path, b, 0o600)
}

func goHelperSetBudget(args map[string]any) string {
	tool := mapStr(args, "tool", "bash")
	maxLines := mapF64(args, "maxLines", 100.0)
	headLines := mapF64(args, "headLines", 50.0)
	tailLines := mapF64(args, "tailLines", 50.0)
	var maxChars *float64
	if v, ok := args["maxChars"]; ok && v != nil {
		if f, ok := v.(float64); ok {
			maxChars = &f
		}
	}
	compression.SetBudget(context.Background(), tool, maxLines, headLines, tailLines, maxChars)
	return goHelperOK([]byte("{}"))
}

func mapF64(m map[string]any, key string, fallback float64) float64 {
	if v, ok := m[key]; ok {
		if f, ok := v.(float64); ok {
			return f
		}
	}
	return fallback
}

var helperOpenFiles []*os.File

func goHelperStartSigtermJob(args map[string]any) string {
	jobID := mapStr(args, "jobId", "j-sigterm")
	sessionID := mapStr(args, "sessionId", "stubborn")
	command := mapStr(args, "command", "trap '' TERM; sleep 30")
	logPath := mapStr(args, "logPath", "")
	f, err := os.OpenFile("/dev/null", os.O_WRONLY, 0)
	if err != nil {
		return goHelperErr("open /dev/null failed")
	}
	helperOpenFiles = append(helperOpenFiles, f)
	handle := runtime.StartBackgroundCommand(context.Background(), command, runtime.StartBackgroundOptions{
		Shell: "/bin/sh",
		LogFd: int(f.Fd()),
	})
	// Write the identity sidecar like StartJob does.
	if err := goWriteIdentity(map[string]any{"jobId": jobID, "pid": float64(handle.Pid)}); err != nil {
		return goHelperErr(err.Error())
	}
	row := storage.JobRecord{
		JobID:     jobID,
		Pid:       int64(handle.Pid),
		SessionID: sessionID,
		Command:   command,
		StartedAt: time.Now().UnixMilli(),
		State:     storage.JobRunning,
		LogPath:   logPath,
	}
	if err := storage.InsertJob(row); err != nil {
		return goHelperErr(err.Error())
	}
	return goHelperOK([]byte(fmt.Sprintf(`{"pid":%d}`, handle.Pid)))
}

func goHelperFixture(fn string, args map[string]any) string {
	switch fn {
	case "fixture_insert_jobs":
		rawJobs, hasJobs := args["jobs"]
		var jobMaps []map[string]any
		if hasJobs {
			if list, ok := rawJobs.([]any); ok {
				for _, item := range list {
					if m, ok := item.(map[string]any); ok {
						jobMaps = append(jobMaps, m)
					}
				}
			} else if m, ok := rawJobs.(map[string]any); ok {
				jobMaps = append(jobMaps, m)
			}
		} else {
			jobMaps = append(jobMaps, args)
		}
		for _, jm := range jobMaps {
			if err := storage.InsertJob(decodeJob(jm)); err != nil {
				return goHelperErr(err.Error())
			}
		}
		b, _ := json.Marshal(map[string]any{"inserted": len(jobMaps)})
		return goHelperOK(b)
	case "fixture_write_identity":
		if err := goWriteIdentity(args); err != nil {
			return goHelperErr(err.Error())
		}
		return goHelperOK([]byte("{}"))
	case "fixture_write_file", "fixture_write_log":
		path := mapStr(args, "path", "")
		if fn == "fixture_write_log" {
			path = mapStr(args, "logPath", "")
		}
		text := mapStr(args, "text", "")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return goHelperErr("write failed")
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			return goHelperErr("write failed")
		}
		return goHelperOK([]byte("{}"))
	case "fixture_write_result":
		if err := goWriteResult(args); err != nil {
			return goHelperErr("write failed")
		}
		return goHelperOK([]byte("{}"))
	case "fixture_remove_file":
		_ = os.Remove(mapStr(args, "path", ""))
		return goHelperOK([]byte("{}"))
	}
	return goHelperErr("unknown fn")
}

type progressEvent struct {
	Progress float64
	Total    float64
	Message  string
}

func resultTextAndError(r types.ToolResult) (string, bool) {
	text := ""
	for _, block := range r.Content {
		if t, ok := block.(types.TextContent); ok {
			text += t.Text
			break
		}
	}
	return text, r.IsError
}

func goStatusProgressSummary(req helperReq, args map[string]any) string {
	ctx, call, cancel := buildGoContext(req.Ctx)
	defer cancel()
	events := []progressEvent{}
	ctx = runtime.WithProgressReporter(ctx, func(progress, total float64, message string) {
		events = append(events, progressEvent{Progress: progress, Total: total, Message: message})
	})
	oldInterval := runtime.ProgressInterval
	runtime.ProgressInterval = 10 * time.Millisecond
	defer func() { runtime.ProgressInterval = oldInterval }()
	start := time.Now()
	result, err := runGoHandlerTool(ctx, call, "handle_status", args)
	elapsed := time.Since(start)
	if err != nil {
		return goHelperErr(err.Error())
	}
	text, isErr := resultTextAndError(result)
	hasProgress := len(events) > 0
	firstMessage := ""
	firstTotal := 0.0
	allPositive := true
	monotonic := true
	withinTotal := true
	lastProgress := 0.0
	for i, event := range events {
		if i == 0 {
			firstMessage = event.Message
			firstTotal = event.Total
		}
		if !(event.Progress > 0) {
			allPositive = false
		}
		if event.Progress < lastProgress {
			monotonic = false
		}
		if event.Progress > event.Total {
			withinTotal = false
		}
		lastProgress = event.Progress
	}
	jobID := mapStr(args, "jobId", "")
	summary := struct {
		HasProgress      bool    `json:"has_progress"`
		FirstMessage     string  `json:"first_message"`
		FirstTotal       float64 `json:"first_total"`
		AllPositive      bool    `json:"all_positive"`
		Monotonic        bool    `json:"monotonic"`
		WithinTotal      bool    `json:"within_total"`
		ResultIsError    bool    `json:"result_is_error"`
		ResultRunning    bool    `json:"result_running"`
		ResultHasJob     bool    `json:"result_has_job"`
		ReturnedPromptly bool    `json:"returned_promptly"`
	}{
		HasProgress:      hasProgress,
		FirstMessage:     firstMessage,
		FirstTotal:       firstTotal,
		AllPositive:      allPositive,
		Monotonic:        monotonic,
		WithinTotal:      withinTotal,
		ResultIsError:    isErr,
		ResultRunning:    strings.Contains(text, "running ("),
		ResultHasJob:     strings.Contains(text, jobID),
		ReturnedPromptly: elapsed < 2*time.Second,
	}
	b, err := json.Marshal(summary)
	if err != nil {
		return goHelperErr(err.Error())
	}
	return goHelperOK(b)
}

func goHelperBench(req helperReq, args map[string]any) string {
	target := mapStr(args, "target", "handle_status")
	iters := mapI64(args, "iters", 1)
	inner := map[string]any{}
	if m, ok := args["args"].(map[string]any); ok {
		inner = m
	}
	ctx, call, cancel := buildGoContext(req.Ctx)
	defer cancel()
	start := time.Now()
	var sink uint64
	for i := int64(0); i < iters; i++ {
		switch target {
		case "definition_start":
			d := bashstart.Tool
			sink += uint64(len(d.Name) + len(d.Description) + len(d.InputSchema))
		case "definition_status":
			d := bashstatus.Tool
			sink += uint64(len(d.Name) + len(d.Description) + len(d.InputSchema))
		case "definition_stop":
			d := bashstop.Tool
			sink += uint64(len(d.Name) + len(d.Description) + len(d.InputSchema))
		default:
			r, err := runGoHandlerTool(ctx, call, target, inner)
			if err != nil {
				sink += uint64(len(err.Error()))
			} else {
				sink += resultTextLenGo(r)
			}
		}
	}
	ns := time.Since(start).Nanoseconds()
	type benchReply struct {
		NS   int64  `json:"ns"`
		Sink uint64 `json:"sink"`
	}
	b, _ := json.Marshal(benchReply{NS: ns, Sink: sink})
	return goHelperOK(b)
}

func goHelperDispatch(line string) string {
	var req helperReq
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		return goHelperErr("invalid JSON request")
	}
	switch req.Fn {
	case "definition_start", "definition_status", "definition_stop":
		return goHelperDefinition(req.Fn)
	case "handle_start", "handle_status", "handle_stop":
		ctx, call, cancel := buildGoContext(req.Ctx)
		defer cancel()
		result, err := runGoHandlerTool(ctx, call, req.Fn, decodeMap(req.Args))
		if err != nil {
			return goHelperErr(err.Error())
		}
		b, err := json.Marshal(result)
		if err != nil {
			return goHelperErr(err.Error())
		}
		return goHelperOK(b)
	case "status_progress_summary":
		return goStatusProgressSummary(req, decodeMap(req.Args))
	case "fixture_set_budget":
		return goHelperSetBudget(decodeMap(req.Args))
	case "fixture_start_sigterm_job":
		return goHelperStartSigtermJob(decodeMap(req.Args))
	case "fixture_insert_jobs", "fixture_write_identity", "fixture_write_file", "fixture_write_log", "fixture_write_result", "fixture_remove_file":
		return goHelperFixture(req.Fn, decodeMap(req.Args))
	case "bench":
		return goHelperBench(req, decodeMap(req.Args))
	}
	return goHelperErr("unknown fn")
}
