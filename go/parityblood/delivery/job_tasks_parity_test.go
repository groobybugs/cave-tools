//go:build parityblood

package delivery

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const presetKeyHex = "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"

func ensurePresetKey(t *testing.T) string {
	t.Helper()
	jobsDir := filepath.Join(sharedDataDirPath(), "jobs")
	if err := os.MkdirAll(jobsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := hex.DecodeString(presetKeyHex)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(jobsDir, "tasks.key")
	if err := os.WriteFile(path, key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return jobsDir
}

func TestJobTaskCapabilityAndWireParity(t *testing.T) {
	jobsDir := ensurePresetKey(t)
	env := sharedReqEnv(nil)

	compareExact(t, "key-path", sharedGo, sharedBlood, "job_task_key_path", map[string]any{"env": env, "jobs_dir": jobsDir})

	// jobTaskMAC direct parity (including empty, short, 32-byte, >64-byte keys and unicode).
	for _, keyHex := range []string{"", "00", presetKeyHex, strings.Repeat("ab", 80)} {
		for _, jobID := range []string{"", "job-1", "jé😀", strings.Repeat("x", 200)} {
			for _, session := range []string{"", "default", "séss😀"} {
				compareExact(t, "job_task_mac", sharedGo, sharedBlood, "job_task_mac", map[string]any{
					"env": env, "key_hex": keyHex, "job_id": jobID, "session_id": session,
				})
			}
		}
	}

	jobIDs := []string{"", "job-1", "job.with.dots", "jé😀", "j with space", strings.Repeat("x", 200)}
	sessions := []string{"", "default", "sess-a", "sess.with.dot", "é😀"}
	var validIDs []string
	for _, jobID := range jobIDs {
		for _, session := range sessions {
			args := map[string]any{"env": env, "jobs_dir": jobsDir, "job_id": jobID, "session_id": session}
			compareExact(t, "new_job_task_id", sharedGo, sharedBlood, "new_job_task_id", args)
			res := mustCall(t, sharedBlood, "new_job_task_id", args)
			var id string
			if err := json.Unmarshal(res, &id); err == nil {
				validIDs = append(validIDs, id)
			}
		}
	}

	// Validate ids and malformed/forged variants.
	probeIDs := []string{
		"", ".", "..", ".abc", "job.", "job.0", "job-1." + strings.Repeat("0", 64),
		"job-1." + strings.Repeat("0", 63), "job-1." + strings.Repeat("g", 64),
		"job-1." + strings.Repeat("A", 64), "job-1", "missing." + strings.Repeat("a", 64),
	}
	probeIDs = append(probeIDs, validIDs...)
	if len(validIDs) > 0 {
		probeIDs = append(probeIDs, strings.ToUpper(validIDs[0]))
		probeIDs = append(probeIDs, validIDs[0]+"0")
	}
	for _, id := range probeIDs {
		for _, session := range []string{"", "default", "sess-a", "other"} {
			compareExact(t, "job_id_from_task_id", sharedGo, sharedBlood, "job_id_from_task_id", map[string]any{
				"env": env, "jobs_dir": jobsDir, "task_id": id, "session_id": session,
			})
		}
	}

	// Key file errors: insecure permissions (mode 0644) and wrong size / directory.
	keyPath := filepath.Join(jobsDir, "tasks.key")
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []string{"new_job_task_id", "job_id_from_task_id"} {
		args := map[string]any{"env": env, "jobs_dir": jobsDir, "job_id": "job-1", "session_id": "sess-a", "task_id": "job-1." + strings.Repeat("0", 64)}
		compareExact(t, "insecure-key/"+fn, sharedGo, sharedBlood, fn, args)
	}
	if err := os.Chmod(keyPath, 0o600); err != nil {
		t.Fatal(err)
	}

	// mem_task_snapshot_pure exact parity over hand-picked and seeded random records.
	statuses := []string{"working", "completed", "failed", "cancelled"}
	for _, status := range statuses {
		for _, delta := range []int64{-5000000, 0, 1000000, 60000000000, 3600000000000, 3600000000001, 7200000000000} {
			rec := map[string]any{
				"id": "cave-x", "session_id": "s", "status": status,
				"created_ns": int64(1700000000000000000), "updated_ns": int64(1700000000000000000) + delta,
				"result_json": `{"content":[{"type":"text","text":"a<b&c"}]}`, "has_error": status == "failed",
				"err_code": int64(-32603), "err_message": "boom <&>",
				"cancel_key": "k", "now_ns": int64(1700000000000000000) + delta + 5,
			}
			compareExact(t, "mem_task_snapshot_pure", sharedGo, sharedBlood, "mem_task_snapshot_pure", rec)
		}
	}
	// Result omitted for working/completed with empty result.
	for _, result := range []string{"", `{"content":[]}`, `{"content":[{"type":"text","text":"hé😀"}]}`} {
		rec := map[string]any{
			"id": "cave-y", "session_id": "s", "status": "completed",
			"created_ns": int64(1000), "updated_ns": int64(2000),
			"result_json": result, "has_error": false, "err_code": int64(-32603), "err_message": "", "cancel_key": "",
			"now_ns": int64(3000),
		}
		compareExact(t, "mem_task_snapshot_result", sharedGo, sharedBlood, "mem_task_snapshot_pure", rec)
	}
	rng := rand.New(rand.NewSource(0x7A5C))
	for i := 0; i < 600; i++ {
		created := rng.Int63n(4000000000000000000) - 1000000000000000000
		updated := created + rng.Int63n(7200000000000) - 1000000000
		now := updated + rng.Int63n(7200000000000) - 1000000000
		rec := map[string]any{
			"id": fmt.Sprintf("cave-%d", i), "session_id": "s", "status": statuses[rng.Intn(len(statuses))],
			"created_ns": created, "updated_ns": updated, "result_json": `{"content":[]}`,
			"has_error": rng.Intn(2) == 0, "err_code": int64(rng.Intn(100) - 50), "err_message": "e", "cancel_key": "k",
			"now_ns": now,
		}
		compareExact(t, fmt.Sprintf("mem_task_random_%d", i), sharedGo, sharedBlood, "mem_task_snapshot_pure", rec)
	}

	// job_record_task_wire parity for non-exited states (exited is covered via job_task_snapshot).
	nowMs := time.Now().UnixMilli()
	stateInputs := []map[string]any{
		{"jobId": "jw-run", "sessionId": "sess-a", "startedAt": nowMs - 5000, "endedAt": nil, "state": "running"},
		{"jobId": "jw-old", "sessionId": "sess-a", "startedAt": nowMs - 120000, "endedAt": nil, "state": "running"},
		{"jobId": "jw-kill", "sessionId": "sess-a", "startedAt": int64(1000), "endedAt": int64(2500), "state": "killed"},
		{"jobId": "jw-lost", "sessionId": "sess-a", "startedAt": int64(1000), "endedAt": int64(2500), "state": "lost"},
		{"jobId": "jw-weird", "sessionId": "sess-a", "startedAt": int64(1000), "endedAt": int64(2500), "state": "weird"},
	}
	for _, j := range stateInputs {
		args := map[string]any{
			"env": env, "task_id": "task-1", "job": j, "now_ns": time.Now().UnixNano(), "status_result_json": "",
		}
		compareExact(t, "job_record_task_wire", sharedGo, sharedBlood, "job_record_task_wire", args)
	}
}

func TestJobTaskSnapshotsStatusAndCancelParity(t *testing.T) {
	jobsDir := ensurePresetKey(t)
	env := sharedReqEnv(nil)
	dir := filepath.Join(baseRootDir, "jobtasks")
	_ = os.MkdirAll(dir, 0o700)

	logPath := filepath.Join(dir, "exited.log")
	writeRaw(t, logPath, []byte("# cave-job je\n# command: echo done\n# started: now\n\ndone line\nAuthorization: Bearer supersecret123456789\n"))
	bigPath := filepath.Join(dir, "big.log")
	var big strings.Builder
	for i := 0; i < 1200; i++ {
		big.WriteString(fmt.Sprintf("big-line-%04d %s\n", i, strings.Repeat("q", 80)))
	}
	writeRaw(t, bigPath, []byte(big.String()))

	jobs := []map[string]any{
		{"jobId": "je", "pid": 11, "sessionId": "sess-a", "command": "echo done", "startedAt": int64(10000), "endedAt": int64(12500), "exitCode": int64(0), "state": "exited", "logPath": logPath},
		{"jobId": "je2", "pid": 12, "sessionId": "sess-a", "command": "echo   fail\tplease", "startedAt": int64(10000), "endedAt": int64(11000), "exitCode": int64(7), "state": "exited", "logPath": logPath},
		{"jobId": "je3", "pid": 13, "sessionId": "sess-a", "command": "echo   sig", "startedAt": int64(10000), "endedAt": int64(11000), "exitCode": int64(0), "signal": "SIGTERM", "state": "exited", "logPath": logPath},
		{"jobId": "jbig", "pid": 14, "sessionId": "sess-a", "command": "seq 1 1200", "startedAt": int64(10000), "endedAt": int64(12000), "exitCode": int64(0), "state": "exited", "logPath": bigPath},
		{"jobId": "jk", "pid": 16, "sessionId": "sess-a", "command": "sleep 10", "startedAt": int64(10000), "endedAt": int64(11200), "exitCode": nil, "signal": "SIGKILL", "state": "killed", "logPath": logPath},
		{"jobId": "jl", "pid": 17, "sessionId": "sess-a", "command": "x", "startedAt": int64(10000), "endedAt": int64(11500), "exitCode": nil, "state": "lost", "logPath": logPath},
		{"jobId": "jw", "pid": 18, "sessionId": "sess-a", "command": "x", "startedAt": int64(10000), "endedAt": int64(11500), "exitCode": nil, "state": "weird", "logPath": logPath},
		{"jobId": "jother", "pid": 19, "sessionId": "sess-b", "command": "x", "startedAt": int64(10000), "endedAt": int64(11500), "exitCode": int64(0), "state": "exited", "logPath": logPath},
		{"jobId": "jmiss", "pid": 20, "sessionId": "sess-a", "command": "x", "startedAt": int64(10000), "endedAt": int64(11500), "exitCode": int64(0), "state": "exited", "logPath": filepath.Join(dir, "missing.log")},
	}
	for _, j := range jobs {
		seedBoth(t, env, j)
	}

	nowNs := time.Now().UnixNano()
	for _, j := range jobs {
		jobID := j["jobId"].(string)
		idRes := mustCall(t, sharedGo, "new_job_task_id", map[string]any{"env": env, "jobs_dir": jobsDir, "job_id": jobID, "session_id": "sess-a"})
		var taskID string
		if err := json.Unmarshal(idRes, &taskID); err != nil {
			t.Fatal(err)
		}
		compareExact(t, "snapshot/"+jobID, sharedGo, sharedBlood, "job_task_snapshot", map[string]any{
			"env": env, "jobs_dir": jobsDir, "task_id": taskID, "session_id": "sess-a", "now_ns": nowNs,
		})
		compareExact(t, "task_snapshot_for/"+jobID, sharedGo, sharedBlood, "task_snapshot_for", map[string]any{
			"env": env, "jobs_dir": jobsDir, "task_id": taskID, "session_id": "sess-a", "now_ns": nowNs,
		})
		// Wrong session never sees the job.
		compareExact(t, "snapshot-wrong-session/"+jobID, sharedGo, sharedBlood, "job_task_snapshot", map[string]any{
			"env": env, "jobs_dir": jobsDir, "task_id": taskID, "session_id": "sess-b", "now_ns": nowNs,
		})
		compareExact(t, "cancel-job-task/"+jobID, sharedGo, sharedBlood, "cancel_job_task", map[string]any{
			"env": env, "jobs_dir": jobsDir, "task_id": taskID, "session_id": "sess-a",
		})
		compareExact(t, "cancel-wrong-session/"+jobID, sharedGo, sharedBlood, "cancel_job_task", map[string]any{
			"env": env, "jobs_dir": jobsDir, "task_id": taskID, "session_id": "sess-b",
		})
	}

	// Unknown ids, malformed ids, raw job ids.
	for _, bad := range []string{"", "je", "cave-missing", "missing." + strings.Repeat("a", 64), "je." + strings.Repeat("0", 64)} {
		compareExact(t, "snapshot-bad", sharedGo, sharedBlood, "job_task_snapshot", map[string]any{
			"env": env, "jobs_dir": jobsDir, "task_id": bad, "session_id": "sess-a", "now_ns": nowNs,
		})
		compareExact(t, "cancel-bad", sharedGo, sharedBlood, "cancel_job_task", map[string]any{
			"env": env, "jobs_dir": jobsDir, "task_id": bad, "session_id": "sess-a",
		})
	}

	// job_status_result parity for exited/killed/lost/unknown.
	for _, j := range jobs {
		compareExact(t, "job_status_result/"+j["jobId"].(string), sharedGo, sharedBlood, "job_status_result", map[string]any{
			"env": env, "job": j,
		})
	}
	unknownJob := map[string]any{"jobId": "does-not-exist", "state": "exited"}
	compareExact(t, "job_status_result/unknown", sharedGo, sharedBlood, "job_status_result", map[string]any{
		"env": env, "job": unknownJob,
	})
}

func TestTaskStorePruneAndCancelParity(t *testing.T) {
	compareExact(t, "task_store_scenario", sharedGo, sharedBlood, "task_store_scenario", map[string]any{
		"env":     sharedReqEnv(nil),
		"base_ns": int64(1700000000000000000),
	})
}
