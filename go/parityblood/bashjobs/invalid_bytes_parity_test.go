//go:build parityblood

package bashjobsparity

import (
	"strings"
	"testing"
)

// Logs can hold bytes that are not UTF-8. The cursor counts raw log bytes, so
// replacing them in the shown text must not move it.
func TestInvalidBytesCursorParity(t *testing.T) {
	d := newSideDirs(t, "invalid-bytes")
	content := strings.Repeat("ok caf\xe9 \xff\xfe line\nfine é 🚀\n\x80\x80 tail\n", 60)
	logPath := writeSharedFile(t, d, "bytes.log", content)
	job := map[string]any{
		"jobId": "j-bytes", "pid": 4242, "sessionId": "s", "command": "cmd",
		"startedAt": 1000, "endedAt": 5000, "exitCode": 0, "state": "exited", "logPath": logPath,
	}
	reqs := []map[string]any{req("fixture_insert_jobs", map[string]any{"jobs": []any{job}})}
	for cursor := 0; cursor < 120; cursor++ {
		reqs = append(reqs, req("handle_status", map[string]any{"jobId": "j-bytes", "cursor": cursor, "tail_lines": 1 + cursor%4}))
	}
	for _, cursor := range []int{0, 1000, len(content) - 30, len(content) - 1, len(content)} {
		reqs = append(reqs, req("handle_status", map[string]any{"jobId": "j-bytes", "cursor": cursor, "tail_lines": 1000000}))
	}
	reqs = append(reqs, req("handle_status", map[string]any{"jobId": "j-bytes", "tail_lines": 7}))
	goResps, bloodResps := runBoth(t, d, reqs)
	compareBudgetResponses(t, "invalid bytes", d, goResps, bloodResps)
}
