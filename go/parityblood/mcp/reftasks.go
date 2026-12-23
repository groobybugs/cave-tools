//go:build parityblood

package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	tasksExtension = "io.modelcontextprotocol/tasks"

	defaultTaskAfter = 10 * time.Second
	taskRetention    = time.Hour

	taskPollFast = 2000
	taskPollSlow = 10000

	taskWorking   = "working"
	taskCompleted = "completed"
	taskFailed    = "failed"
	taskCancelled = "cancelled"
)

var taskEligibleTools = map[string]bool{"cave__bash": true}

func tasksEnabled() bool { return os.Getenv("CAVE_TOOLS_TASKS") != "0" }

func taskAfter() time.Duration {
	if raw := os.Getenv("CAVE_TOOLS_TASK_AFTER_MS"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms >= 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return defaultTaskAfter
}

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
	mu        sync.Mutex
	tasks     map[string]*taskRecord
	nowFn     func() time.Time
	idFn      func() string
	idCounter uint64
	fixedNs   *int64
	detIDs    bool
}

func newTaskStore() *taskStore {
	return &taskStore{tasks: map[string]*taskRecord{}}
}

func (s *taskStore) now() time.Time {
	if s.fixedNs != nil {
		return time.Unix(0, *s.fixedNs).UTC()
	}
	return time.Now().UTC()
}

func (s *taskStore) newTaskID() string {
	if s.detIDs {
		s.idCounter++
		return fmt.Sprintf("cave-%032x", s.idCounter)
	}
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return "cave-" + hex.EncodeToString(buf)
}

func (s *taskStore) create(sessionID string, cancel context.CancelFunc) *taskRecord {
	now := s.now()
	record := &taskRecord{id: s.newTaskID(), sessionID: sessionID, status: taskWorking, createdAt: now, updatedAt: now, cancel: cancel}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	s.tasks[record.id] = record
	return record
}

func (s *taskStore) pruneLocked(now time.Time) {
	for id, record := range s.tasks {
		if record.status != taskWorking && now.Sub(record.updatedAt) > taskRetention {
			delete(s.tasks, id)
		}
	}
}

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
	record.updatedAt = s.now()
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
	now := s.now()
	s.pruneLocked(now)
	record, ok := s.tasks[id]
	if !ok || record.sessionID != sessionID {
		return taskWire{}, false
	}
	return record.snapshotLocked(now), true
}

func (s *taskStore) cancelTask(id, sessionID string) bool {
	s.mu.Lock()
	record, ok := s.tasks[id]
	if !ok || record.sessionID != sessionID {
		s.mu.Unlock()
		return false
	}
	if record.status == taskWorking {
		record.status = taskCancelled
		record.updatedAt = s.now()
	}
	s.mu.Unlock()
	if record.cancel != nil {
		record.cancel()
	}
	return true
}

type createTaskResult struct {
	mcp.ResultBase
	ResultType string `json:"resultType"`
	taskWire
}

type getTaskResult struct {
	mcp.ResultBase
	ResultType string `json:"resultType"`
	taskWire
}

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

func (st *serverState) taskSnapshotFor(ctx context.Context, id, sessionID string) (taskWire, bool, error) {
	if wire, ok := st.tasks.snapshotFor(id, sessionID); ok {
		return wire, true, nil
	}
	return st.jobTaskSnapshot(ctx, id, sessionID)
}

func (st *serverState) cancelTaskFor(ctx context.Context, id, sessionID string) (bool, error) {
	if st.tasks.cancelTask(id, sessionID) {
		return true, nil
	}
	return st.cancelJobTask(id, sessionID)
}

func (st *serverState) registerTaskMethods(server *mcp.Server) error {
	if err := mcp.AddReceivingCustomMethod(server, "tasks/get",
		func(ctx context.Context, _ *mcp.ServerSession, params *taskIDParams) (*getTaskResult, error) {
			sessionID := sessionIDFromMeta(params.Meta)
			wire, ok, err := st.taskSnapshotFor(ctx, params.TaskID, sessionID)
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
	if err := mcp.AddReceivingCustomMethod(server, "tasks/update",
		func(ctx context.Context, _ *mcp.ServerSession, params *taskIDParams) (*ackResult, error) {
			sessionID := sessionIDFromMeta(params.Meta)
			if _, ok, err := st.taskSnapshotFor(ctx, params.TaskID, sessionID); err != nil {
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
			ok, err := st.cancelTaskFor(ctx, params.TaskID, sessionID)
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

func (st *serverState) callToolMaybeTask(ctx context.Context, req mcp.Request) (mcp.Result, error) {
	params, _ := req.GetParams().(*mcp.CallToolParamsRaw)
	if !tasksEnabled() || params == nil || !requestDeclaresTasks(params.Meta) {
		return st.callToolForRequest(ctx, req)
	}
	if params.Name == "cave__bash_start" {
		return st.callBashStartAsTask(ctx, req, params)
	}
	if !taskEligibleTools[params.Name] {
		return st.callToolForRequest(ctx, req)
	}
	callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan callOutcome, 1)
	go func() {
		result, err := st.callToolForRequest(callCtx, req)
		done <- callOutcome{result, err}
	}()
	timer := time.NewTimer(taskAfter())
	defer timer.Stop()
	select {
	case outcome := <-done:
		cancel()
		return outcome.result, outcome.err
	case <-ctx.Done():
		cancel()
		outcome := <-done
		return outcome.result, outcome.err
	case <-timer.C:
	}
	record := st.tasks.create(sessionIDFromMeta(params.Meta), cancel)
	wire, _ := st.tasks.snapshotFor(record.id, record.sessionID)
	go func() {
		outcome := <-done
		st.tasks.finish(record, outcome.result, outcome.err)
		cancel()
	}()
	return &createTaskResult{ResultType: "task", taskWire: wire}, nil
}
