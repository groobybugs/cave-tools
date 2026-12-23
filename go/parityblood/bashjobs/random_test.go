//go:build parityblood

package bashjobsparity

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

var randFragments = []string{
	"echo", "hello", "world", "printf", "safe-output", "token", "if", "then", "fi",
	"a", "b", "c", "x", "y", "z", " ", "  ", "\t", "\n", "\r\n", "😀", "中文",
	"a\u00a0b", "\u2028", "line", "0123456789", "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx",
	"'quoted'", "\"double\"", "\\", "#", "|", ";",
}

func randomCommand(rng *rand.Rand) string {
	parts := rng.Intn(8) + 1
	var b strings.Builder
	for i := 0; i < parts; i++ {
		b.WriteString(randFragments[rng.Intn(len(randFragments))])
	}
	s := b.String()
	if rng.Intn(10) == 0 {
		// Guarantee some very long commands across the truncation boundary.
		s = strings.Repeat("x", rng.Intn(180)) + s
	}
	return s
}

func TestSeededRandomListingParity2000(t *testing.T) {
	d := newSideDirs(t, "random")
	rng := rand.New(rand.NewSource(20261223))
	states := []string{"exited", "killed", "lost"}
	signals := []string{"", "SIGTERM", "SIGINT", "SIGKILL", "SIGHUP", "SIGXYZ"}
	const totalJobs = 2000
	const batchSize = 250
	reqs := make([]map[string]any, 0, 2*(totalJobs/batchSize))
	inserted := 0
	for batch := 0; batch < totalJobs/batchSize; batch++ {
		session := fmt.Sprintf("rand-session-%d", batch)
		jobs := make([]any, 0, batchSize)
		for i := 0; i < batchSize; i++ {
			started := int64(batch)*10_000_000 + int64(i)*1000 + rng.Int63n(1000)
			ended := rng.Int63n(1_000_000_000)
			job := map[string]any{
				"jobId":     fmt.Sprintf("r-%d-%d", batch, i),
				"pid":       4242,
				"sessionId": session,
				"command":   randomCommand(rng),
				"startedAt": started,
				"endedAt":   ended,
				"state":     states[rng.Intn(len(states))],
				"logPath":   "/nonexistent/random.log",
			}
			if rng.Intn(2) == 0 {
				job["exitCode"] = rng.Intn(22) - 2
			}
			if rng.Intn(2) == 0 {
				job["signal"] = signals[rng.Intn(len(signals))]
			}
			jobs = append(jobs, job)
			inserted++
		}
		reqs = append(reqs,
			req("fixture_insert_jobs", map[string]any{"jobs": jobs}),
			req("handle_status", map[string]any{"__sessionId": session}),
		)
	}
	if inserted != totalJobs {
		t.Fatalf("generated %d jobs, want %d", inserted, totalJobs)
	}
	goResps, bloodResps := runBoth(t, d, reqs)
	compareResponses(t, "random2000", goResps, bloodResps)
}
