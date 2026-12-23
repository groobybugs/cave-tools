//go:build parityblood

package server

import (
	"testing"
	"time"
)

type taskAfterResult struct {
	side       *side
	status     procStatus
	stderr     string
	transcript []string
}

func runTaskAfterSide(t *testing.T, label, binary, value string) taskAfterResult {
	t.Helper()
	s := newSide(t, label, binary)
	p := startServer(t, s, []string{"mcp"}, map[string]string{"CAVE_TOOLS_TASK_AFTER_MS": value})
	var transcript []string
	transcript = append(transcript, p.initialize(t))
	meta := tasksRequestMeta("s1")
	line := sendCall(t, p, &transcript, 2, "cave__bash", map[string]any{
		"command": "sleep 0.25; printf task-after-body",
	}, meta)
	result := resultObject(t, line)
	immediate := value == "0" || value == "9223372036854775807"
	if immediate {
		if result["resultType"] != "task" || result["status"] != "working" {
			t.Fatalf("%s CAVE_TOOLS_TASK_AFTER_MS=%s result = %#v, want immediate task handle", label, value, result)
		}
		taskID, _ := result["taskId"].(string)
		if taskID == "" {
			t.Fatalf("%s CAVE_TOOLS_TASK_AFTER_MS=%s missing taskId", label, value)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			poll := sendRequest(t, p, nil, 3, "tasks/get", map[string]any{"_meta": meta, "taskId": taskID})
			pollResult := resultObject(t, poll)
			status, _ := pollResult["status"].(string)
			if status == "completed" {
				transcript = append(transcript, poll)
				break
			}
			if status == "failed" || status == "cancelled" {
				t.Fatalf("%s CAVE_TOOLS_TASK_AFTER_MS=%s task ended %q", label, value, status)
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s CAVE_TOOLS_TASK_AFTER_MS=%s task did not complete", label, value)
			}
			time.Sleep(20 * time.Millisecond)
		}
	} else {
		if result["resultType"] != "complete" {
			t.Fatalf("%s CAVE_TOOLS_TASK_AFTER_MS=%s resultType = %v, want complete", label, value, result["resultType"])
		}
		if _, hasTask := result["taskId"]; hasTask {
			t.Fatalf("%s CAVE_TOOLS_TASK_AFTER_MS=%s unexpectedly got taskId: %#v", label, value, result)
		}
		texts := contentTexts(t, line)
		if len(texts) != 1 || texts[0] != "task-after-body" {
			t.Fatalf("%s CAVE_TOOLS_TASK_AFTER_MS=%s content = %#v", label, value, texts)
		}
	}
	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	transcript = append(transcript, p.allLines()...)
	return taskAfterResult{side: s, status: status, stderr: p.stderr(), transcript: transcript}
}

func TestTaskAfterMsEdgeValuesParity(t *testing.T) {
	for _, value := range []string{"0", "1000000000000000", "9223372036854775807"} {
		value := value
		t.Run(value, func(t *testing.T) {
			goRes := runTaskAfterSide(t, "go", goBin, value)
			bloodRes := runTaskAfterSide(t, "blood", bloodBin, value)
			compareStatus(t, "status", goRes.status, bloodRes.status)
			compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
			compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.transcript, bloodRes.transcript)
		})
	}
}
