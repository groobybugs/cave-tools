//go:build parityblood

package server

import (
	"encoding/json"
	"testing"
	"time"
)

const tasksExtensionID = "io.modelcontextprotocol/tasks"

func tasksRequestMeta(sessionID string) map[string]any {
	meta := map[string]any{
		"io.modelcontextprotocol/protocolVersion": "2026-07-28",
		"io.modelcontextprotocol/clientInfo":      map[string]any{"name": "parity-tasks", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{
			"extensions": map[string]any{tasksExtensionID: map[string]any{}},
		},
	}
	if sessionID != "" {
		meta["sessionID"] = sessionID
	}
	return meta
}

func sendCall(t *testing.T, p *serverProc, transcript *[]string, id int, name string, args, meta map[string]any) string {
	t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	if meta != nil {
		params["_meta"] = meta
	}
	p.sendJSON(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params":  params,
	})
	line := p.recvLine(t, 5*time.Second)
	if transcript != nil {
		*transcript = append(*transcript, line)
	}
	return line
}

func sendRequest(t *testing.T, p *serverProc, transcript *[]string, id int, method string, params map[string]any) string {
	t.Helper()
	request := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		request["params"] = params
	}
	p.sendJSON(t, request)
	line := p.recvLine(t, 5*time.Second)
	if transcript != nil {
		*transcript = append(*transcript, line)
	}
	return line
}

type metricRun struct {
	side        *side
	status      procStatus
	stderr      string
	transcript  []string
	metricLines []string
	records     []map[string]any
}

func runMetricCase(t *testing.T, label, binary string, extra map[string]string, body func(t *testing.T, p *serverProc, s *side, transcript *[]string)) metricRun {
	t.Helper()
	s := newSide(t, label, binary)
	p := startServer(t, s, []string{"mcp"}, extra)
	var transcript []string
	transcript = append(transcript, p.initialize(t))
	body(t, p, s, &transcript)
	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	transcript = append(transcript, p.allLines()...)
	return metricRun{
		side:        s,
		status:      status,
		stderr:      p.stderr(),
		transcript:  transcript,
		metricLines: readMetricLines(t, s),
		records:     readMetricRecords(t, s),
	}
}

func compareMetricRuns(t *testing.T, goRun, bloodRun metricRun) {
	t.Helper()
	compareStatus(t, "status", goRun.status, bloodRun.status)
	compareText(t, "stderr", goRun.side, bloodRun.side, goRun.stderr, bloodRun.stderr)
	compareStringSlices(t, "stdout", goRun.side, bloodRun.side, goRun.transcript, bloodRun.transcript)
	compareStringSlices(t, "call metrics", goRun.side, bloodRun.side, goRun.metricLines, bloodRun.metricLines)
}

func resultObject(t *testing.T, line string) map[string]any {
	t.Helper()
	var msg map[string]any
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("parse response %q: %v", line, err)
	}
	result, _ := msg["result"].(map[string]any)
	if result == nil {
		t.Fatalf("response has no result object: %s", line)
	}
	return result
}

func TestMetricsRecordParity(t *testing.T) {
	t.Run("normal_call", func(t *testing.T) {
		body := func(t *testing.T, p *serverProc, s *side, transcript *[]string) {
			note := s.writeCWD("note.txt", "hello metrics\n")
			sendCall(t, p, transcript, 2, "cave__read", map[string]any{"file_path": note}, map[string]any{"sessionID": "s1"})
			records := waitMetricCount(t, s, 1)
			requireMetrics(t, s, records, "cave__read", true, "call")
		}
		goRun := runMetricCase(t, "go", goBin, nil, body)
		bloodRun := runMetricCase(t, "blood", bloodBin, nil, body)
		compareMetricRuns(t, goRun, bloodRun)
	})

	t.Run("error_tool_result", func(t *testing.T) {
		body := func(t *testing.T, p *serverProc, s *side, transcript *[]string) {
			missing := s.cwd + "/missing.txt"
			sendCall(t, p, transcript, 2, "cave__read", map[string]any{"file_path": missing}, map[string]any{"sessionID": "s1"})
			records := waitMetricCount(t, s, 1)
			requireMetrics(t, s, records, "cave__read", false, "call")
		}
		goRun := runMetricCase(t, "go", goBin, nil, body)
		bloodRun := runMetricCase(t, "blood", bloodBin, nil, body)
		compareMetricRuns(t, goRun, bloodRun)
	})

	t.Run("error_unknown_tool", func(t *testing.T) {
		body := func(t *testing.T, p *serverProc, s *side, transcript *[]string) {
			sendCall(t, p, transcript, 2, "cave__nope", map[string]any{}, map[string]any{"sessionID": "s1"})
			records := waitMetricCount(t, s, 1)
			requireMetrics(t, s, records, "", false, "call")
		}
		goRun := runMetricCase(t, "go", goBin, nil, body)
		bloodRun := runMetricCase(t, "blood", bloodBin, nil, body)
		compareMetricRuns(t, goRun, bloodRun)
	})

	t.Run("task_handle_and_finished_in_memory_task", func(t *testing.T) {
		body := func(t *testing.T, p *serverProc, s *side, transcript *[]string) {
			meta := tasksRequestMeta("s1")
			handleLine := sendCall(t, p, transcript, 2, "cave__bash", map[string]any{"command": "sleep 0.5; printf task-body"}, meta)
			handle := resultObject(t, handleLine)
			if handle["resultType"] != "task" || handle["status"] != "working" {
				t.Fatalf("%s handle = %#v", s.label, handle)
			}
			taskID, _ := handle["taskId"].(string)
			if taskID == "" {
				t.Fatalf("%s handle missing taskId: %#v", s.label, handle)
			}
			// The task handle itself is not a completed tools/call: no metric yet.
			if records := readMetricRecords(t, s); len(records) != 0 {
				t.Fatalf("%s recorded the pending task handle: %#v", s.label, records)
			}

			deadline := time.Now().Add(5 * time.Second)
			var completedLine string
			for {
				msgLine := sendRequest(t, p, nil, 3, "tasks/get", map[string]any{"_meta": meta, "taskId": taskID})
				result := resultObject(t, msgLine)
				status, _ := result["status"].(string)
				if status == "completed" {
					completedLine = msgLine
					break
				}
				if status == "failed" || status == "cancelled" {
					t.Fatalf("%s task ended as %q: %s", s.label, status, msgLine)
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s task did not complete: %s", s.label, msgLine)
				}
				time.Sleep(20 * time.Millisecond)
			}
			*transcript = append(*transcript, completedLine)
			records := waitMetricCount(t, s, 1)
			requireMetrics(t, s, records, "cave__bash", true, "call")
		}
		goRun := runMetricCase(t, "go", goBin, map[string]string{"CAVE_TOOLS_TASK_AFTER_MS": "0"}, body)
		bloodRun := runMetricCase(t, "blood", bloodBin, map[string]string{"CAVE_TOOLS_TASK_AFTER_MS": "0"}, body)
		compareMetricRuns(t, goRun, bloodRun)
	})

	t.Run("job_backed_bash_start", func(t *testing.T) {
		body := func(t *testing.T, p *serverProc, s *side, transcript *[]string) {
			meta := tasksRequestMeta("s1")
			line := sendCall(t, p, transcript, 2, "cave__bash_start", map[string]any{
				"command":     "printf job-body",
				"description": "metrics job start",
			}, meta)
			result := resultObject(t, line)
			jobID, _ := result["jobId"].(string)
			if result["resultType"] != "task" || jobID == "" {
				t.Fatalf("%s job-backed handle = %#v", s.label, result)
			}
			// A job-backed start handle is a completed dispatch and records once.
			records := waitMetricCount(t, s, 1)
			requireMetrics(t, s, records, "cave__bash_start", true, "call")
			waitJobFinished(t, s, jobID)
		}
		extra := map[string]string{"CAVE_TOOLS_TASK_AFTER_MS": "0"}
		goRun := runMetricCase(t, "go", goBin, extra, body)
		bloodRun := runMetricCase(t, "blood", bloodBin, extra, body)
		compareMetricRuns(t, goRun, bloodRun)
	})
}
