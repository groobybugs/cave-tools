//go:build parityblood

package delivery

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type benchRow struct {
	Op            string  `json:"op"`
	SizeLabel     string  `json:"size"`
	SizeBytes     int     `json:"size_bytes"`
	ItersPerRound int     `json:"iters_per_round"`
	Rounds        int     `json:"rounds"`
	GoNsMedian    float64 `json:"go_ns_median"`
	BloodNsMedian float64 `json:"blood_ns_median"`
	Ratio         float64 `json:"blood_over_go"`
	GoSink        uint64  `json:"go_sink"`
	BloodSink     uint64  `json:"blood_sink"`
}

func medianFloat(xs []float64) float64 {
	cp := append([]float64(nil), xs...)
	sort.Float64s(cp)
	return cp[len(cp)/2]
}

func benchCall(t *testing.T, p *dlProc, args map[string]any) (float64, uint64) {
	t.Helper()
	raw := mustCall(t, p, "bench", args)
	var obj struct {
		NS   uint64 `json:"ns"`
		Sink uint64 `json:"sink"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("%s bad bench result %s: %v", p.label, raw, err)
	}
	return float64(obj.NS), obj.Sink
}

func makeBenchLog(path string, size int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	buf := make([]byte, 0, size)
	line := 0
	for len(buf) < size {
		row := fmt.Sprintf("row-%06d %s\n", line, strings.Repeat("x", 50))
		rem := size - len(buf)
		if rem < len(row) {
			row = row[:rem]
		}
		buf = append(buf, []byte(row)...)
		line++
	}
	return os.WriteFile(path, buf, 0o600)
}

func TestDeliveryBenchmarks(t *testing.T) {
	if os.Getenv("DELIVERY_BENCH") != "1" {
		t.Skip("set DELIVERY_BENCH=1 to run paired Go vs Blood benchmarks")
	}
	ensurePresetKey(t)
	sizes := []struct {
		label string
		bytes int
	}{
		{"1 KB", 1024},
		{"100 KB", 102400},
		{"5 MB", 5 * 1024 * 1024},
	}

	ops := []string{
		"go_trim_space",
		"job_piggyback_notify_off",
		"job_piggyback_enabled",
		"job_notify_failures_only",
		"job_failed",
		"job_notify_output_mode",
		"piggyback_register",
		"piggyback_remove",
		"piggyback_drain",
		"format_job_summary",
		"job_header_line",
		"piggy_utf16",
		"piggy_from_utf16",
		"go_decode_utf8_bytes",
		"bounded_job_tail",
		"detect_call_host_live",
		"decode_call_arguments_for_piggyback",
		"apply_job_piggyback",
		"apply_job_piggyback_parts",
		"job_id_from_tool_result",
		"is_pending_in_memory_task_result",
		"job_task_key_path",
		"job_task_mac",
		"new_job_task_id",
		"job_id_from_task_id",
		"job_task_info",
		"job_record_task_wire",
		"parse_task_time",
		"job_status_duration_ms",
		"job_status_format_state",
		"job_status_truncate_command",
		"job_status_unknown_result",
		"job_status_result",
		"tasks_enabled",
		"task_after_ms",
		"task_after",
		"request_declares_tasks",
		"request_declares_tasks_params",
		"is_task_eligible_tool",
		"new_task_id",
		"unknown_task_message",
		"create_task",
		"finish_task",
		"prune_tasks",
		"task_snapshot_for",
		"cancel_task_for",
		"job_task_snapshot",
		"cancel_job_task",
		"dispatch_call_tool_for_request",
		"call_bash_start_as_task",
	}

	rows := make([]benchRow, 0, len(ops)*len(sizes))
	for _, sz := range sizes {
		dir := filepath.Join(baseRootDir, "bench", fmt.Sprintf("%d", sz.bytes))
		logPath := filepath.Join(dir, "bench.log")
		if err := makeBenchLog(logPath, sz.bytes); err != nil {
			t.Fatal(err)
		}
		jobID := fmt.Sprintf("bench-job-%d", sz.bytes)
		job := map[string]any{
			"jobId": jobID, "pid": 10, "sessionId": "bench-sess", "command": "echo bench",
			"startedAt": int64(1000), "endedAt": int64(2000), "exitCode": int64(0),
			"state": "exited", "logPath": logPath,
		}
		env := sharedReqEnv(nil)
		seedBoth(t, env, job)

		iters := 50
		rounds := 5
		if sz.bytes == 102400 {
			iters = 10
			rounds = 3
		} else if sz.bytes == 5*1024*1024 {
			iters = 2
			rounds = 3
		}
		for _, op := range ops {
			opIters := iters
			opRounds := rounds
			if op == "job_status_result" || op == "prune_tasks" {
				if sz.bytes > 1024 {
					opIters = 1
				} else {
					opIters = 5
				}
				opRounds = 3
			}
			if op == "job_task_snapshot" || op == "cancel_job_task" || op == "piggyback_drain" {
				if sz.bytes > 1024 {
					opIters = 2
				}
				opRounds = 3
			}
			if op == "dispatch_call_tool_for_request" || op == "call_bash_start_as_task" {
				opIters = 2
				opRounds = 3
			}
			argsBase := map[string]any{
				"env":      env,
				"size":     sz.bytes,
				"iters":    opIters,
				"job":      job,
				"job_id":   jobID,
				"jobs_dir": filepath.Join(sharedDataDirPath(), "jobs"),
			}
			goSamples := make([]float64, 0, opRounds)
			bloodSamples := make([]float64, 0, opRounds)
			var goSink, bloodSink uint64
			for r := 0; r < opRounds; r++ {
				gArgs := map[string]any{}
				for k, v := range argsBase {
					gArgs[k] = v
				}
				gArgs["op"] = op
				gNS, gS := benchCall(t, sharedGo, gArgs)
				goSamples = append(goSamples, gNS/float64(opIters))
				goSink = gS

				bArgs := map[string]any{}
				for k, v := range argsBase {
					bArgs[k] = v
				}
				bArgs["op"] = op
				bNS, bS := benchCall(t, sharedBlood, bArgs)
				bloodSamples = append(bloodSamples, bNS/float64(opIters))
				bloodSink = bS
			}
			gm := medianFloat(goSamples)
			bm := medianFloat(bloodSamples)
			ratio := 0.0
			if gm > 0 {
				ratio = bm / gm
			}
			row := benchRow{
				Op: op, SizeLabel: sz.label, SizeBytes: sz.bytes,
				ItersPerRound: opIters, Rounds: opRounds,
				GoNsMedian: gm, BloodNsMedian: bm, Ratio: ratio,
				GoSink: goSink, BloodSink: bloodSink,
			}
			rows = append(rows, row)
			fmt.Printf("BENCH %s %s go=%.0fns blood=%.0fns ratio=%.3f gsink=%d bsink=%d\n", op, sz.label, gm, bm, ratio, goSink, bloodSink)
		}
	}
	raw, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(baseRootDir, "bench-rows.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}
