package server

// MCP Tasks extension (io.modelcontextprotocol/tasks, spec 2026-07-28).
//
// A tools/call that declares the extension in its per-request client
// capabilities, targets a task-eligible tool, and is still running after the
// threshold is answered with a task handle instead of a result. The call keeps
// running in the background and the client polls tasks/get for the outcome.
// Requests that do not declare the extension (legacy clients, opencode, Codex
// today) are never answered with a task: their behavior is unchanged.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	callruntime "github.com/groobybugs/cave-tools/go/internal/runtime"
)

const (
	tasksExtension = "io.modelcontextprotocol/tasks"

	defaultTaskAfter = 10 * time.Second
	// taskRetention keeps a finished task answerable for an hour, as the
	// Claude Code server-author docs ask.
	taskRetention = time.Hour

	taskPollFast = 2000  // ms, first minute
	taskPollSlow = 10000 // ms, after a minute

	taskWorking   = "working"
	taskCompleted = "completed"
	taskFailed    = "failed"
	taskCancelled = "cancelled"
)

// taskEligibleTools are the tools whose long calls may become tasks.
var taskEligibleTools = map[string]bool{"cave__bash": true}

// tasksEnabled reports whether the Tasks extension is on. CAVE_TOOLS_TASKS=0
// turns it off (no task handles, no capability advertised).
func tasksEnabled() bool { return os.Getenv("CAVE_TOOLS_TASKS") != "0" }

// taskAfter is how long a call runs before it becomes a task.
// CAVE_TOOLS_TASK_AFTER_MS overrides the 10s default.
func taskAfter() time.Duration {
	if raw := os.Getenv("CAVE_TOOLS_TASK_AFTER_MS"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms >= 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return defaultTaskAfter
}

// requestDeclaresTasks reports whether this request's own per-request client
// capabilities include the Tasks extension. Session-level (initialize)
// capabilities are deliberately ignored: the spec binds task results to the
// declaration on the request itself.
func requestDeclaresTasks(meta mcp.Meta) bool {
	caps, ok := meta[mcp.MetaKeyClientCapabilities].(map[string]any)
	if !ok {
		return false
	}
	extensions, ok := caps["extensions"].(map[string]any)
	if !ok {
		return false
	}
	_, ok = extensions[tasksExtension]
	return ok
}

type taskError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

// taskRecord is one task's state. Guarded by taskStore.mu.
type taskRecord struct {
	id        string
	sessionID string
	status    string
	createdAt time.Time
	updatedAt time.Time
	result    json.RawMessage
	err       *taskError
	cancel    context.CancelFunc
}

type taskStore struct {
	mu    sync.Mutex
	tasks map[string]*taskRecord
}

var tasks = &taskStore{tasks: map[string]*taskRecord{}}

func newTaskID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return "cave-" + hex.EncodeToString(buf)
}

func (s *taskStore) create(sessionID string, cancel context.CancelFunc) *taskRecord {
	now := time.Now().UTC()
	record := &taskRecord{id: newTaskID(), sessionID: sessionID, status: taskWorking, createdAt: now, updatedAt: now, cancel: cancel}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	s.tasks[record.id] = record
	return record
}

// pruneLocked drops finished tasks past their retention window.
func (s *taskStore) pruneLocked(now time.Time) {
	for id, record := range s.tasks {
		if record.status != taskWorking && now.Sub(record.updatedAt) > taskRetention {
			delete(s.tasks, id)
		}
	}
}

// finish records the call's outcome unless the task was already cancelled.
func (s *taskStore) finish(record *taskRecord, res mcp.Result, callErr error) {
	var raw json.RawMessage
	var failure *taskError
	if callErr != nil {
		failure = toTaskError(callErr)
	} else if encoded, err := json.Marshal(res); err != nil {
		failure = &taskError{Code: jsonrpc.CodeInternalError, Message: err.Error()}
	} else {
		raw = encoded
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if record.status != taskWorking {
		return
	}
	record.updatedAt = time.Now().UTC()
	if failure != nil {
		record.status, record.err = taskFailed, failure
	} else {
		record.status, record.result = taskCompleted, raw
	}
}

func toTaskError(err error) *taskError {
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) {
		return &taskError{Code: rpcErr.Code, Message: rpcErr.Message}
	}
	return &taskError{Code: jsonrpc.CodeInternalError, Message: err.Error()}
}

// taskWire is the Task shape shared by the tools/call handle and tasks/get.
type taskWire struct {
	TaskID         string          `json:"taskId"`
	JobID          string          `json:"jobId,omitempty"`
	Status         string          `json:"status"`
	CreatedAt      string          `json:"createdAt"`
	LastUpdatedAt  string          `json:"lastUpdatedAt"`
	TTLMs          *int64          `json:"ttlMs"`
	PollIntervalMs int64           `json:"pollIntervalMs,omitempty"`
	Result         json.RawMessage `json:"result,omitempty"`
	Error          *taskError      `json:"error,omitempty"`
}

// snapshotLocked renders a record. ttlMs is null while the task runs (no
// limit yet) and, once finished, covers the run plus the retention window.
func (r *taskRecord) snapshotLocked(now time.Time) taskWire {
	wire := taskWire{
		TaskID:        r.id,
		Status:        r.status,
		CreatedAt:     r.createdAt.Format(time.RFC3339Nano),
		LastUpdatedAt: r.updatedAt.Format(time.RFC3339Nano),
		Result:        r.result,
		Error:         r.err,
	}
	if r.status == taskWorking {
		wire.PollIntervalMs = taskPollFast
		if now.Sub(r.createdAt) > time.Minute {
			wire.PollIntervalMs = taskPollSlow
		}
	} else {
		ttl := (r.updatedAt.Sub(r.createdAt) + taskRetention).Milliseconds()
		wire.TTLMs = &ttl
	}
	return wire
}

func (s *taskStore) snapshotFor(id, sessionID string) (taskWire, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	s.pruneLocked(now)
	record, ok := s.tasks[id]
	if !ok || record.sessionID != sessionID {
		return taskWire{}, false
	}
	return record.snapshotLocked(now), true
}

// cancelTask marks a running task cancelled and stops its call. Tasks are
// scoped to the session that created them.
func (s *taskStore) cancelTask(id, sessionID string) bool {
	s.mu.Lock()
	record, ok := s.tasks[id]
	if !ok || record.sessionID != sessionID {
		s.mu.Unlock()
		return false
	}
	if record.status == taskWorking {
		record.status = taskCancelled
		record.updatedAt = time.Now().UTC()
	}
	s.mu.Unlock()
	if record.cancel != nil {
		record.cancel()
	}
	return true
}

// createTaskResult answers tools/call with a task handle.
type createTaskResult struct {
	mcp.ResultBase
	ResultType string `json:"resultType"`
	taskWire
}

// getTaskResult answers tasks/get.
type getTaskResult struct {
	mcp.ResultBase
	ResultType string `json:"resultType"`
	taskWire
}

// ackResult answers tasks/update and tasks/cancel.
type ackResult struct {
	mcp.ResultBase
	ResultType string `json:"resultType"`
}

type taskIDParams struct {
	mcp.ParamsBase
	TaskID string `json:"taskId"`
}

func unknownTaskError(id string) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Unknown task: " + id}
}

// registerTaskMethods installs tasks/get, tasks/update and tasks/cancel.
func registerTaskMethods(server *mcp.Server) error {
	if err := mcp.AddReceivingCustomMethod(server, "tasks/get",
		func(ctx context.Context, _ *mcp.ServerSession, params *taskIDParams) (*getTaskResult, error) {
			sessionID := sessionIDFromMeta(params.Meta)
			wire, ok, err := taskSnapshotFor(ctx, params.TaskID, sessionID)
			if err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
			}
			if !ok {
				return nil, unknownTaskError(params.TaskID)
			}
			return &getTaskResult{ResultType: "complete", taskWire: wire}, nil
		}); err != nil {
		return err
	}
	// No cave-tools task asks for input, so any inputResponses are ignored.
	if err := mcp.AddReceivingCustomMethod(server, "tasks/update",
		func(ctx context.Context, _ *mcp.ServerSession, params *taskIDParams) (*ackResult, error) {
			sessionID := sessionIDFromMeta(params.Meta)
			if _, ok, err := taskSnapshotFor(ctx, params.TaskID, sessionID); err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
			} else if !ok {
				return nil, unknownTaskError(params.TaskID)
			}
			return &ackResult{ResultType: "complete"}, nil
		}); err != nil {
		return err
	}
	return mcp.AddReceivingCustomMethod(server, "tasks/cancel",
		func(ctx context.Context, _ *mcp.ServerSession, params *taskIDParams) (*ackResult, error) {
			sessionID := sessionIDFromMeta(params.Meta)
			ok, err := cancelTaskFor(ctx, params.TaskID, sessionID)
			if err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: err.Error()}
			}
			if !ok {
				return nil, unknownTaskError(params.TaskID)
			}
			return &ackResult{ResultType: "complete"}, nil
		})
}

type callOutcome struct {
	result mcp.Result
	err    error
}

// callToolMaybeTask runs a tools/call, turning it into a task when the
// request allows it and the call outlives the threshold.
//
// Call timing: only real middleware traffic is recorded. The middleware
// records completed direct responses; the finisher below records tasks
// (the handle response deliberately does not) using the middleware state
// carried in ctx, when present.
func callToolMaybeTask(ctx context.Context, req mcp.Request) (mcp.Result, error) {
	params, _ := req.GetParams().(*mcp.CallToolParamsRaw)
	if !tasksEnabled() || params == nil || !requestDeclaresTasks(params.Meta) {
		return callToolForRequest(ctx, req)
	}
	if params.Name == "cave__bash_start" {
		return callBashStartAsTask(ctx, req, params)
	}
	if !taskEligibleTools[params.Name] {
		return callToolForRequest(ctx, req)
	}
	// The call must outlive this request once it becomes a task, so it runs on
	// a context detached from the request and canceled only by us.
	// WithKillOnCancel makes tasks/cancel stop the shell, not just the task.
	callCtx, cancel := context.WithCancel(callruntime.WithKillOnCancel(context.WithoutCancel(ctx)))
	done := make(chan callOutcome, 1)
	go func() {
		result, err := callToolForRequest(callCtx, req)
		done <- callOutcome{result, err}
	}()
	timer := time.NewTimer(taskAfter())
	defer timer.Stop()
	select {
	case outcome := <-done:
		cancel()
		return outcome.result, outcome.err
	case <-ctx.Done():
		// Request canceled before it became a task: same as a plain call.
		cancel()
		outcome := <-done
		return outcome.result, outcome.err
	case <-timer.C:
	}
	record := tasks.create(sessionIDFromMeta(params.Meta), cancel)
	// Snapshot before the finisher runs so the handle always says "working".
	wire, _ := tasks.snapshotFor(record.id, record.sessionID)
	state := callMetricStateFromContext(ctx)
	go func() {
		outcome := <-done
		// Record the completed call (not the task handle) before the task
		// becomes observable as finished through tasks/get.
		if state != nil {
			state.record(outcome.result, outcome.err)
		}
		tasks.finish(record, outcome.result, outcome.err)
		cancel()
	}()
	return &createTaskResult{ResultType: "task", taskWire: wire}, nil
}
