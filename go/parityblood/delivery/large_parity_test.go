//go:build parityblood

package delivery

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLarge5MBInputParity(t *testing.T) {
	dir := filepath.Join(baseRootDir, "large")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const targetSize = 5 * 1024 * 1024
	logPath := filepath.Join(dir, "large.log")
	var buf bytes.Buffer
	buf.Grow(targetSize + 256)
	buf.WriteString("# cave-job large-job\n# command: render-large\n# started: now\n\n")
	i := 0
	for buf.Len() < targetSize {
		buf.WriteString(fmt.Sprintf("line-%07d %s\n", i, strings.Repeat("abcdefghij", 4)))
		i++
	}
	buf.WriteString("Authorization: Bearer sk-large-secret-0123456789abcdef\n")
	if err := os.WriteFile(logPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	env := sharedReqEnv(nil)
	job := map[string]any{
		"jobId": "large-job", "pid": 77, "sessionId": "large-sess", "command": "render-large",
		"startedAt": int64(10000), "endedAt": int64(12500), "exitCode": int64(0),
		"state": "exited", "logPath": logPath,
	}
	seedBoth(t, env, job)

	args := map[string]any{"env": env, "job": job}
	// exact Go parity on the 5 MB input
	compareExact(t, "large-bounded-tail", sharedGo, sharedBlood, "bounded_job_tail", args)
	compareExact(t, "large-summary", sharedGo, sharedBlood, "format_job_summary", args)
	compareExact(t, "large-job-status-result", sharedGo, sharedBlood, "job_status_result", args)

	tail := mustCall(t, sharedBlood, "bounded_job_tail", args)
	var tailStr string
	if err := jsonUnmarshal(t, tail, &tailStr); err != nil {
		t.Fatal(err)
	}
	if len(tailStr) > 2000 {
		t.Fatalf("bounded tail on 5 MB log is not bounded: %d chars", len(tailStr))
	}
	if strings.Contains(tailStr, "sk-large-secret-0123456789abcdef") {
		t.Fatalf("secret leaked in large tail: %q", tailStr)
	}
	status := mustCall(t, sharedBlood, "job_status_result", args)
	var st struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := jsonUnmarshal(t, status, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Content) != 1 || len(st.Content[0].Text) > 9000 {
		t.Fatalf("5 MB job status result not bounded: %d chars", len(st.Content[0].Text))
	}
	if st.IsError {
		t.Fatalf("exit 0 status marked error")
	}
}
