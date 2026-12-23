//go:build parityblood

package bashjobsparity

import "testing"

func TestBashStatusProgressAndLiveCancelParity(t *testing.T) {
	d := newSideDirs(t, "status-progress")
	logPath := writeSharedFile(t, d, "progress.log", "still here\n")
	jobs := []map[string]any{
		{
			"jobId": "j-run", "pid": 1, "sessionId": "s1", "command": "sleep 30",
			"startedAt": 8000000, "endedAt": 8004500, "state": "running", "logPath": logPath,
		},
	}
	reqs := []map[string]any{
		req("fixture_insert_jobs", map[string]any{"jobs": jobs}),
		req("fixture_write_identity", map[string]any{"jobId": "j-run", "pid": 1}),
		reqCtx("status_progress_summary",
			map[string]any{"jobId": "j-run", "wait": 0.12, "tail_lines": 0},
			map[string]any{"progress": true}),
		reqCtx("status_progress_summary",
			map[string]any{"jobId": "j-run", "wait": 5, "tail_lines": 0},
			map[string]any{"progress": true, "liveCancelAfterMs": 40}),
	}
	goResps, bloodResps := runBoth(t, d, reqs)
	compareResponses(t, "status-progress", goResps, bloodResps)
}
