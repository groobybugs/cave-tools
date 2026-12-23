//go:build parityblood

package server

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

	"github.com/groobybugs/cave-tools/go/internal/types"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	jobTaskKeyFileName = "tasks.key"
	jobTaskKeySize     = 32
	jobTaskSigHexLen   = sha256.Size * 2
)

func isPendingInMemoryTaskResult(result mcp.Result) bool {
	handle, ok := result.(*createTaskResult)
	return ok && handle != nil && handle.JobID == ""
}

func (st *serverState) callBashStartAsTask(ctx context.Context, req mcp.Request, params *mcp.CallToolParamsRaw) (mcp.Result, error) {
	result, err := st.callToolForRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	jobID := jobIDFromToolResult(result)
	if jobID == "" {
		return result, nil
	}
	sessionID := sessionIDFromMeta(params.Meta)
	taskID, err := newJobTaskID(st.jobsDir(), jobID, sessionID)
	if err != nil {
		return result, nil
	}
	wire, ok, err := st.jobTaskSnapshot(ctx, taskID, sessionID)
	if err != nil || !ok {
		now := st.tasks.now()
		wire = taskWire{
			TaskID:        taskID,
			JobID:         jobID,
			CreatedAt:     now.Format(time.RFC3339Nano),
			LastUpdatedAt: now.Format(time.RFC3339Nano),
		}
	}
	wire.Status = taskWorking
	wire.PollIntervalMs = taskPollFast
	if age := st.tasks.now().Sub(parseTaskTimeWithNow(wire.CreatedAt, st.tasks.now())); age > time.Minute {
		wire.PollIntervalMs = taskPollSlow
	}
	wire.TTLMs = nil
	wire.Result = nil
	wire.Error = nil
	return &createTaskResult{ResultType: "task", taskWire: wire}, nil
}

func parseTaskTimeWithNow(value string, now time.Time) time.Time {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return now
	}
	return parsed
}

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

func jobTaskKeyPath(jobsDir string) string {
	return filepath.Join(jobsDir, jobTaskKeyFileName)
}

func readJobTaskKey(jobsDir string) ([]byte, error) {
	path := jobTaskKeyPath(jobsDir)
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

func loadOrCreateJobTaskKey(jobsDir string) ([]byte, error) {
	if err := os.MkdirAll(jobsDir, 0o700); err != nil {
		return nil, err
	}
	key, err := readJobTaskKey(jobsDir)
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
	path := jobTaskKeyPath(jobsDir)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return readJobTaskKey(jobsDir)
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

func newJobTaskID(jobsDir, jobID, sessionID string) (string, error) {
	key, err := loadOrCreateJobTaskKey(jobsDir)
	if err != nil {
		return "", err
	}
	return jobID + "." + hex.EncodeToString(jobTaskMAC(key, jobID, sessionID)), nil
}

func jobIDFromTaskID(jobsDir, taskID, sessionID string) (string, bool, error) {
	sep := strings.LastIndexByte(taskID, '.')
	if sep <= 0 || len(taskID)-sep-1 != jobTaskSigHexLen {
		return "", false, nil
	}
	jobID := taskID[:sep]
	signature, err := hex.DecodeString(taskID[sep+1:])
	if err != nil || len(signature) != sha256.Size {
		return "", false, nil
	}
	key, err := readJobTaskKey(jobsDir)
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

func (st *serverState) jobTaskSnapshot(ctx context.Context, taskID, sessionID string) (taskWire, bool, error) {
	jobID, ok, err := jobIDFromTaskID(st.jobsDir(), taskID, sessionID)
	if err != nil {
		return taskWire{}, false, err
	}
	if !ok {
		return taskWire{}, false, nil
	}
	job, err := st.backend.getJob(jobID)
	if err != nil {
		return taskWire{}, false, err
	}
	if job == nil || job.SessionID != sessionID {
		return taskWire{}, false, nil
	}
	wire, err := st.jobRecordTaskWire(ctx, taskID, job)
	if err != nil {
		return taskWire{}, false, err
	}
	return wire, true, nil
}

func (st *serverState) jobRecordTaskWire(ctx context.Context, taskID string, job *jobRecord) (taskWire, error) {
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
	case "running":
		wire.Status = taskWorking
		wire.PollIntervalMs = taskPollFast
		if st.tasks.now().Sub(createdAt) > time.Minute {
			wire.PollIntervalMs = taskPollSlow
		}
	case "exited":
		wire.Status = taskCompleted
		result, err := st.backend.statusResult(ctx, job)
		if err != nil {
			return taskWire{}, err
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return taskWire{}, err
		}
		wire.Result = raw
	case "killed":
		wire.Status = taskCancelled
	case "lost":
		wire.Status = taskFailed
		wire.Error = &taskError{
			Code:    jsonrpc.CodeInternalError,
			Message: "Background job lost: " + job.JobID,
		}
	default:
		wire.Status = taskFailed
		wire.Error = &taskError{
			Code:    jsonrpc.CodeInternalError,
			Message: "Unknown job state: " + job.State,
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

func (st *serverState) cancelJobTask(taskID, sessionID string) (bool, error) {
	jobID, ok, err := jobIDFromTaskID(st.jobsDir(), taskID, sessionID)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	job, err := st.backend.getJob(jobID)
	if err != nil {
		return false, err
	}
	if job == nil || job.SessionID != sessionID {
		return false, nil
	}
	if job.State == "running" {
		stopped, err := st.backend.stopJob(job.JobID)
		if err != nil {
			return false, err
		}
		return stopped, nil
	}
	return true, nil
}
