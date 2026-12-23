//go:build parityblood

package jobsparity

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

func decodeJob(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("decode job %s: %v", raw, err)
	}
	return obj
}

func jobIDOf(t *testing.T, obj map[string]any) string {
	t.Helper()
	id, ok := obj["jobId"].(string)
	if !ok || id == "" {
		t.Fatalf("no jobId in %v", obj)
	}
	return id
}

func pidOf(t *testing.T, obj map[string]any) int {
	t.Helper()
	v, ok := obj["pid"].(float64)
	if !ok || v <= 0 {
		t.Fatalf("no pid in %v", obj)
	}
	return int(v)
}

func waitDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for runtime.IsProcessAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("pid %d still alive", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// killJobGroup is cleanup only: it kills the process group of a job this test
// started, by recorded PID.
func killJobGroup(pid int, id string) {
	if pid > 0 && runtime.IsProcessAlive(pid) {
		runtime.KillProcessGroup(pid, "SIGKILL")
	}
	_ = storage.DeleteJob(id)
	_ = os.Remove(runtime.IdentityPathFor(id))
}

// TestGoStartsBloodReadsAndStops proves a Go-started job is readable and
// stoppable from Blood on the shared database.
func TestGoStartsBloodReadsAndStops(t *testing.T) {
	record, err := runtime.StartJob(context.Background(), runtime.StartJobInput{Command: "sleep 30", SessionID: "cross-go-blood"})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}
	defer killJobGroup(int(record.Pid), record.JobID)

	resps := runProbe(t, goDataDir(), tempRoot, []probeRequest{
		{Fn: "get_job_info", Args: map[string]any{"jobId": record.JobID}},
		{Fn: "stop_job", Args: map[string]any{"jobId": record.JobID, "signal": "SIGTERM"}},
	})
	info := decodeJob(t, mustProbe(t, resps[0]))
	if info["state"] != "running" {
		t.Fatalf("blood saw %v, want running", info)
	}
	if int(info["pid"].(float64)) != int(record.Pid) {
		t.Fatalf("blood pid %v, want %d", info["pid"], record.Pid)
	}
	stopped := decodeJob(t, mustProbe(t, resps[1]))
	if stopped["state"] != "killed" {
		t.Fatalf("blood stop saw %v, want killed", stopped)
	}
	final, err := runtime.WaitForJob(record.JobID, 5000)
	if err != nil {
		t.Fatalf("WaitForJob: %v", err)
	}
	if final == nil || final.State != storage.JobKilled {
		t.Fatalf("go saw %+v, want killed", final)
	}
	waitDead(t, int(record.Pid))
}

// TestBloodStartsGoReadsAndStops is the other direction: the probe binary
// starts the job, Go reads and stops it.
func TestBloodStartsGoReadsAndStops(t *testing.T) {
	resps := runProbe(t, goDataDir(), tempRoot, []probeRequest{
		{Fn: "start_job", Args: map[string]any{"command": "sleep 30", "sessionId": "cross-blood-go"}},
	})
	started := decodeJob(t, mustProbe(t, resps[0]))
	id := jobIDOf(t, started)
	pid := pidOf(t, started)
	defer killJobGroup(pid, id)

	info, err := runtime.GetJobInfo(id)
	if err != nil || info == nil {
		t.Fatalf("GetJobInfo(%s) = %v, %v", id, info, err)
	}
	if info.State != storage.JobRunning {
		t.Fatalf("go saw state %q, want running", info.State)
	}
	stopped, err := runtime.StopJob(id, "SIGTERM")
	if err != nil || stopped == nil || stopped.State != storage.JobKilled {
		t.Fatalf("StopJob = %+v, %v; want killed", stopped, err)
	}
	resps = runProbe(t, goDataDir(), tempRoot, []probeRequest{
		{Fn: "wait_for_job", Args: map[string]any{"jobId": id, "waitMs": 5000}},
	})
	final := decodeJob(t, mustProbe(t, resps[0]))
	if final["state"] != "killed" {
		t.Fatalf("blood wait saw %v, want killed", final)
	}
	waitDead(t, pid)
}

// TestJobSurvivesStarterKill9 proves a job outlives the process that started
// it: the probe starts a job, prints the job id and worker pid, and is then
// SIGKILLed by exact PID. The worker keeps running and Go can still stop it.
func TestJobSurvivesStarterKill9(t *testing.T) {
	cmd := exec.Command(probeBin, "__start-job-hang")
	cmd.Env = probeEnv(goDataDir())
	cmd.Dir = tempRoot
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start probe: %v", err)
	}
	starterPID := cmd.Process.Pid
	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("read starter line: %v", err)
	}
	parts := strings.Split(strings.TrimSpace(line), "\t")
	if len(parts) != 2 {
		_ = cmd.Process.Kill()
		t.Fatalf("starter line = %q", line)
	}
	id := parts[0]
	var pid int
	if _, err := fmt.Sscanf(parts[1], "%d", &pid); err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("parse worker pid %q: %v", parts[1], err)
	}
	defer killJobGroup(pid, id)

	// Kill exactly the starter process, never by name.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill starter: %v", err)
	}
	_ = cmd.Wait()
	if runtime.IsProcessAlive(starterPID) {
		t.Fatalf("starter %d survived SIGKILL", starterPID)
	}

	deadline := time.Now().Add(5 * time.Second)
	for !runtime.IsProcessAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("job worker %d died with its starter", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
	info, err := runtime.GetJobInfo(id)
	if err != nil || info == nil || info.State != storage.JobRunning {
		t.Fatalf("GetJobInfo after kill -9 = %+v, %v; want running", info, err)
	}
	if info.Pid != int64(pid) {
		t.Fatalf("job pid %d, want %d", info.Pid, pid)
	}
	stopped, err := runtime.StopJob(id, "SIGTERM")
	if err != nil || stopped == nil || stopped.State != storage.JobKilled {
		t.Fatalf("StopJob = %+v, %v; want killed", stopped, err)
	}
	waitDead(t, pid)
	_ = os.Remove(runtime.LogPathFor(id))
}
