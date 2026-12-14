package runtime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"

	"github.com/groobybugs/cave-tools/go/internal/storage"
)

// IdentityPathFor returns the process-identity sidecar for a job. The sidecar
// records the detached worker's Linux process birth identity so a reused PID
// is never mistaken for the job or signalled.
func IdentityPathFor(jobID string) string {
	return filepath.Join(storage.JobsDir(), jobID+".identity.json")
}

type jobIdentity struct {
	Version   int    `json:"version"`
	JobID     string `json:"jobId"`
	Pid       int64  `json:"pid"`
	StartTime string `json:"startTime"`
}

// persistJobIdentity records pid's birth identity when the platform supports
// it. Best effort: jobs remain recoverable through the completion sidecar.
func persistJobIdentity(jobID string, pid int64) {
	if pid <= 0 || !processIdentitySupported() {
		return
	}
	startTime, ok := readProcessBirthIdentity(int(pid))
	if !ok {
		return
	}
	record := jobIdentity{Version: 1, JobID: jobID, Pid: pid, StartTime: startTime}
	data, err := json.Marshal(record)
	if err != nil {
		return
	}
	data = append(data, '\n')
	path := IdentityPathFor(jobID)
	tempPath := path + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.WriteFile(tempPath, data, 0o600); err != nil {
		_ = os.Remove(tempPath)
		return
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
	}
}

func readJobIdentity(jobID string) (jobIdentity, bool) {
	data, err := os.ReadFile(IdentityPathFor(jobID))
	if err != nil {
		return jobIdentity{}, false
	}
	var parsed jobIdentity
	if err := json.Unmarshal(data, &parsed); err != nil {
		return jobIdentity{}, false
	}
	if parsed.Version != 1 || parsed.JobID != jobID || parsed.Pid <= 0 || parsed.StartTime == "" {
		return jobIdentity{}, false
	}
	return parsed, true
}

func removeJobIdentity(jobID string) {
	_ = os.Remove(IdentityPathFor(jobID))
}

// jobProcessAlive reports whether the job's recorded PID still belongs to the
// worker we started. On Linux an absent, mismatched or unreadable identity is
// treated as dead so PID reuse cannot keep a stale row running.
func jobProcessAlive(jobID string, pid int64) bool {
	if pid <= 0 {
		return false
	}
	if !processIdentitySupported() {
		return IsProcessAlive(int(pid))
	}
	record, ok := readJobIdentity(jobID)
	if !ok || record.Pid != pid {
		return false
	}
	current, ok := readProcessBirthIdentity(int(pid))
	if !ok {
		return false
	}
	return current == record.StartTime
}

// canSignalJobProcess validates ownership immediately before signalling. On
// non-Linux platforms there is no birth identity, so normal cancellation keeps
// working through the PID/process-group path.
func canSignalJobProcess(jobID string, pid int64) bool {
	if pid <= 0 {
		return false
	}
	if !processIdentitySupported() {
		return true
	}
	return jobProcessAlive(jobID, pid)
}
