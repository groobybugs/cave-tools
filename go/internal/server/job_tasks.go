package server

// Job-backed MCP Tasks bridge for cave__bash_start.
//
// A tasks-declared cave__bash_start request starts the durable runtime job
// once, then answers with a task handle whose taskId is an unguessable
// capability derived from the jobId and owning session. The capability HMAC
// key is a private random persistent 0600 file in storage.JobsDir(). tasks/get
// derives progress from GetJobInfo only after capability validation,
// tasks/cancel stops the job via StopJob after the same check, and a completed
// task returns a bounded, compressed cave__bash_status view. The jobId field
// stays on the handle so the job remains manually recoverable through restart;
// raw job IDs are never accepted as taskId.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
	"github.com/groobybugs/cave-tools/go/internal/tools/bashstatus"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

const (
	jobTaskKeyFileName = "tasks.key"
	jobTaskKeySize     = 32
	jobTaskSigHexLen   = sha256.Size * 2
)

// isPendingInMemoryTaskResult reports whether a tools/call response is an
// in-memory task handle whose underlying call is still running. Such a
// handle is not a completed call: the task finisher records the metric
// when the call actually finishes. Job-backed bash_start handles carry a
// jobId and represent a completed cave__bash_start call (the job itself
// runs on), so they are recorded when returned.
func isPendingInMemoryTaskResult(result mcp.Result) bool {
	handle, ok := result.(*createTaskResult)
	return ok && handle != nil && handle.JobID == ""
}

// callBashStartAsTask runs the normal cave__bash_start dispatch once. A
// successfully started job is returned as a task handle tied to its jobId;
// immediate start failures and capability-key failures keep the normal start
// result (which still carries jobId for manual recovery). Timing is the
// middleware's: this handle represents a completed dispatch, so the
// middleware records it exactly once when it is returned.
func callBashStartAsTask(ctx context.Context, req mcp.Request, params *mcp.CallToolParamsRaw) (mcp.Result, error) {
	result, err := callToolForRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	jobID := jobIDFromToolResult(result)
	if jobID == "" {
		return result, nil
	}
	sessionID := sessionIDFromMeta(params.Meta)
	taskID, err := newJobTaskID(jobID, sessionID)
	if err != nil {
		// Fail closed: no plain jobId task handle, keep the original result.
		return result, nil
	}
	wire, ok, err := jobTaskSnapshot(ctx, taskID, sessionID)
	if err != nil || !ok {
		// The job is already running; always answer with a task handle so the
		// caller keeps the unguessable taskId and the recovery jobId.
		now := time.Now().UTC()
		wire = taskWire{
			TaskID:        taskID,
			JobID:         jobID,
			CreatedAt:     now.Format(time.RFC3339Nano),
			LastUpdatedAt: now.Format(time.RFC3339Nano),
		}
	}
	// The create handle always starts as working; a job that already exited is
	// reported by tasks/get from GetJobInfo rather than in the create response.
	wire.Status = taskWorking
	wire.PollIntervalMs = taskPollFast
	if age := time.Since(parseTaskTime(wire.CreatedAt)); age > time.Minute {
		wire.PollIntervalMs = taskPollSlow
	}
	wire.TTLMs = nil
	wire.Result = nil
	wire.Error = nil
	return &createTaskResult{ResultType: "task", taskWire: wire}, nil
}

// parseTaskTime parses a task wire timestamp, returning the current time on
// malformed input so poll interval selection stays safe.
func parseTaskTime(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Now().UTC()
	}
	return parsed
}

// jobIDFromToolResult extracts the jobId line from a successful bash_start
// result. Error results never expose a job.
func jobIDFromToolResult(result mcp.Result) string {
	call, ok := result.(*mcpToolCallResult)
	if !ok || call.IsError {
		return ""
	}
	for _, block := range call.Content {
		text, ok := block.(types.TextContent)
		if !ok {
			continue
		}
		for _, line := range strings.Split(text.Text, "\n") {
			if strings.HasPrefix(line, "jobId: ") {
				if id := strings.TrimSpace(strings.TrimPrefix(line, "jobId: ")); id != "" {
					return id
				}
			}
		}
	}
	return ""
}

// jobTaskKeyPath is the persistent HMAC key location under the jobs dir.
func jobTaskKeyPath() string {
	return filepath.Join(storage.JobsDir(), jobTaskKeyFileName)
}

// readJobTaskKey loads an existing private key. Missing keys return an error
// matching os.ErrNotExist; malformed, non-regular or group/world-accessible
// files fail closed.
func readJobTaskKey() ([]byte, error) {
	path := jobTaskKeyPath()
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("task capability key %s is not a regular file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("task capability key %s has insecure permissions %04o", path, info.Mode().Perm())
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err = file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("task capability key %s changed while opening", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, jobTaskKeySize+1))
	if err != nil {
		return nil, err
	}
	if len(data) != jobTaskKeySize {
		return nil, fmt.Errorf("task capability key %s has invalid size %d", path, len(data))
	}
	return data, nil
}

// loadOrCreateJobTaskKey returns the persistent key, creating a fresh random
// one with 0600 permissions when absent. Concurrent creators converge on the
// winner's key via O_EXCL.
func loadOrCreateJobTaskKey() ([]byte, error) {
	if err := os.MkdirAll(storage.JobsDir(), 0o700); err != nil {
		return nil, err
	}
	key, err := readJobTaskKey()
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key = make([]byte, jobTaskKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	path := jobTaskKeyPath()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return readJobTaskKey()
		}
		return nil, err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, err
	}
	if _, err := file.Write(key); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	return key, nil
}

func jobTaskMAC(key []byte, jobID, sessionID string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(jobID))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(sessionID))
	return mac.Sum(nil)
}

// newJobTaskID mints jobId + "." + hex(HMAC-SHA256(key, jobId + NUL + session)).
func newJobTaskID(jobID, sessionID string) (string, error) {
	key, err := loadOrCreateJobTaskKey()
	if err != nil {
		return "", err
	}
	return jobID + "." + hex.EncodeToString(jobTaskMAC(key, jobID, sessionID)), nil
}

// jobIDFromTaskID validates the capability before callers touch GetJobInfo.
// Malformed or unauthenticated IDs return ok=false with nil error; a missing
// key also rejects (no capability can be valid without the persistent key),
// while key read failures return an error so callers fail closed.
func jobIDFromTaskID(taskID, sessionID string) (string, bool, error) {
	sep := strings.LastIndexByte(taskID, '.')
	if sep <= 0 || len(taskID)-sep-1 != jobTaskSigHexLen {
		return "", false, nil
	}
	jobID := taskID[:sep]
	signature, err := hex.DecodeString(taskID[sep+1:])
	if err != nil || len(signature) != sha256.Size {
		return "", false, nil
	}
	key, err := readJobTaskKey()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	expected := jobTaskMAC(key, jobID, sessionID)
	if subtle.ConstantTimeCompare(signature, expected) != 1 {
		return "", false, nil
	}
	return jobID, true, nil
}

// taskSnapshotFor resolves an in-memory task first, then a durable job task.
// Both lookups enforce session ownership.
func taskSnapshotFor(ctx context.Context, id, sessionID string) (taskWire, bool, error) {
	if wire, ok := tasks.snapshotFor(id, sessionID); ok {
		return wire, true, nil
	}
	return jobTaskSnapshot(ctx, id, sessionID)
}

// cancelTaskFor cancels an in-memory task or stops a job-backed task.
func cancelTaskFor(ctx context.Context, id, sessionID string) (bool, error) {
	if tasks.cancelTask(id, sessionID) {
		return true, nil
	}
	return cancelJobTask(id, sessionID)
}

// jobTaskSnapshot validates the capability before any GetJobInfo lookup and
// derives a task snapshot from the durable job row.
func jobTaskSnapshot(ctx context.Context, taskID, sessionID string) (taskWire, bool, error) {
	jobID, ok, err := jobIDFromTaskID(taskID, sessionID)
	if err != nil {
		return taskWire{}, false, err
	}
	if !ok {
		return taskWire{}, false, nil
	}
	job, err := rt.GetJobInfo(jobID)
	if err != nil {
		return taskWire{}, false, err
	}
	if job == nil || job.SessionID != sessionID {
		return taskWire{}, false, nil
	}
	wire, err := jobRecordTaskWire(ctx, taskID, job)
	if err != nil {
		return taskWire{}, false, err
	}
	return wire, true, nil
}

// jobRecordTaskWire maps a durable job row to the MCP Task shape. taskID is
// the validated capability; job.JobID stays in the recovery jobId field.
func jobRecordTaskWire(ctx context.Context, taskID string, job *storage.JobRecord) (taskWire, error) {
	createdAt := time.UnixMilli(job.StartedAt).UTC()
	updatedAt := createdAt
	if job.EndedAt != nil {
		updatedAt = time.UnixMilli(*job.EndedAt).UTC()
	}
	wire := taskWire{
		TaskID:        taskID,
		JobID:         job.JobID,
		CreatedAt:     createdAt.Format(time.RFC3339Nano),
		LastUpdatedAt: updatedAt.Format(time.RFC3339Nano),
	}
	switch job.State {
	case storage.JobRunning:
		wire.Status = taskWorking
		wire.PollIntervalMs = taskPollFast
		if time.Since(createdAt) > time.Minute {
			wire.PollIntervalMs = taskPollSlow
		}
	case storage.JobExited:
		wire.Status = taskCompleted
		result, err := jobStatusResult(ctx, job)
		if err != nil {
			return taskWire{}, err
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return taskWire{}, err
		}
		wire.Result = raw
	case storage.JobKilled:
		wire.Status = taskCancelled
	case storage.JobLost:
		wire.Status = taskFailed
		wire.Error = &taskError{
			Code:    jsonrpc.CodeInternalError,
			Message: "Background job lost: " + job.JobID,
		}
	default:
		wire.Status = taskFailed
		wire.Error = &taskError{
			Code:    jsonrpc.CodeInternalError,
			Message: "Unknown job state: " + string(job.State),
		}
	}
	if wire.Status != taskWorking {
		ttl := (updatedAt.Sub(createdAt) + taskRetention).Milliseconds()
		if ttl < 0 {
			ttl = 0
		}
		wire.TTLMs = &ttl
	}
	return wire, nil
}

// jobStatusResult renders the same bounded, compressed status view as
// cave__bash_status (redacted, budgeted, with an archive handle for overflow).
func jobStatusResult(ctx context.Context, job *storage.JobRecord) (mcp.Result, error) {
	result, err := bashstatus.Tool.Handler(ctx, map[string]any{
		"jobId":      job.JobID,
		"tail_lines": float64(50),
	})
	if err != nil {
		return nil, err
	}
	return toolCallResult(result), nil
}

// cancelJobTask validates the capability, then calls StopJob for a running
// job owned by sessionID. Finished jobs are already terminal, so cancellation
// succeeds without changing them.
func cancelJobTask(taskID, sessionID string) (bool, error) {
	jobID, ok, err := jobIDFromTaskID(taskID, sessionID)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	job, err := rt.GetJobInfo(jobID)
	if err != nil {
		return false, err
	}
	if job == nil || job.SessionID != sessionID {
		return false, nil
	}
	if job.State == storage.JobRunning {
		stopped, err := rt.StopJob(job.JobID)
		if err != nil {
			return false, err
		}
		return stopped != nil, nil
	}
	return true, nil
}
