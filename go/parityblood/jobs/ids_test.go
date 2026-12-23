//go:build parityblood

package jobsparity

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

// TestNewJobIDShapeParity checks the Blood id has the same shape as Go's:
// "j" + base36 millis + six lowercase hex chars, unique per call.
func TestNewJobIDShapeParity(t *testing.T) {
	pattern := regexp.MustCompile(`^j[0-9a-z]+[0-9a-f]{6}$`)
	reqs := make([]probeRequest, 0, 20)
	for i := 0; i < 20; i++ {
		reqs = append(reqs, probeRequest{Fn: "new_job_id", Args: map[string]any{}})
	}
	resps := runProbe(t, probeDataDir(t, "ids"), tempRoot, reqs)
	seen := map[string]bool{}
	for i, resp := range resps {
		var id string
		if err := json.Unmarshal(mustProbe(t, resp), &id); err != nil {
			t.Fatalf("decode id: %v", err)
		}
		if !pattern.MatchString(id) {
			t.Fatalf("blood id %d = %q, want j + base36 millis + 6 hex", i, id)
		}
		if seen[id] {
			t.Fatalf("blood id %q repeated", id)
		}
		seen[id] = true
	}

	record, err := runtime.StartJob(context.Background(), runtime.StartJobInput{Command: "true", SessionID: "id-shape"})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}
	defer killJobGroup(int(record.Pid), record.JobID)
	if !pattern.MatchString(record.JobID) {
		t.Fatalf("go id = %q, want j + base36 millis + 6 hex", record.JobID)
	}
	if _, err := runtime.WaitForJob(record.JobID, 5000); err != nil {
		t.Fatalf("WaitForJob: %v", err)
	}
}
