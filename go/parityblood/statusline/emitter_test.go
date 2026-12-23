//go:build parityblood

package statuslineparity

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/statusline"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

// TestEmitterParity drives the Blood debounce state machine through the probe
// with a real clock and checks the same trailing-edge contract Go's Emitter
// has: nothing before the deadline, exactly one write after it, Flush writes a
// pending badge immediately.
func TestEmitterParity(t *testing.T) {
	pe := newProbeEnv(t)
	claude := pe.claude
	reqs := []map[string]any{
		replyRequest("emitter_set_delay", map[string]any{"ns": 50_000_000}),
		replyRequest("emitter_schedule", map[string]any{"claudeDir": claude, "home": pe.home}),
		replyRequest("emitter_tick", map[string]any{"claudeDir": claude, "home": pe.home}),
		replyRequest("sleep_ms", map[string]any{"ms": 80}),
		replyRequest("emitter_tick", map[string]any{"claudeDir": claude, "home": pe.home}),
		replyRequest("emitter_pending", nil),
		replyRequest("emitter_schedule", map[string]any{"claudeDir": claude, "home": pe.home}),
		replyRequest("emitter_flush", map[string]any{"claudeDir": claude, "home": pe.home}),
		replyRequest("emitter_flush", map[string]any{"claudeDir": claude, "home": pe.home}),
	}
	replies := runProbe(t, pe.env, reqs)
	var delay int64
	var pendingAfterSchedule, earlyTick, lateTick, pendingAfterTick, rescheduled, flushed, secondFlush bool
	decodeValue(t, replies[0].Result, &delay)
	decodeValue(t, replies[1].Result, &pendingAfterSchedule)
	decodeValue(t, replies[2].Result, &earlyTick)
	decodeValue(t, replies[4].Result, &lateTick)
	decodeValue(t, replies[5].Result, &pendingAfterTick)
	decodeValue(t, replies[6].Result, &rescheduled)
	decodeValue(t, replies[7].Result, &flushed)
	decodeValue(t, replies[8].Result, &secondFlush)
	if delay != 50_000_000 || !pendingAfterSchedule || earlyTick || !lateTick || pendingAfterTick || !rescheduled || !flushed || secondFlush {
		t.Fatalf("probe emitter sequence delay=%d pending=%v early=%v late=%v pendingAfter=%v resched=%v flush=%v flush2=%v",
			delay, pendingAfterSchedule, earlyTick, lateTick, pendingAfterTick, rescheduled, flushed, secondFlush)
	}

	// The same contract through Go's process-wide Emitter. The badge content is
	// only observable through the file, so the flush step changes the seeded
	// stats first.
	goClaude := filepath.Join(t.TempDir(), "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", goClaude)
	t.Setenv("CAVE_TOOLS_ASCII", "1")
	badge := filepath.Join(goClaude, ".cave-tools-statusline-suffix")
	statusline.Schedule()
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(badge); err == nil {
		t.Fatalf("Go emitter wrote before the 300ms deadline")
	}
	time.Sleep(400 * time.Millisecond)
	if _, err := os.Stat(badge); err != nil {
		t.Fatalf("Go emitter did not write after the deadline: %v", err)
	}
	first, err := os.ReadFile(badge)
	if err != nil {
		t.Fatal(err)
	}
	seedEmitterStats(t)
	statusline.Schedule()
	statusline.Flush()
	second, err := os.ReadFile(badge)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) == string(second) {
		t.Fatalf("Go emitter flush did not refresh the changed badge: %q", second)
	}
	statusline.Flush()
	third, err := os.ReadFile(badge)
	if err != nil {
		t.Fatal(err)
	}
	if string(third) != string(second) {
		t.Fatalf("Go emitter second flush rewrote the badge")
	}
}

func seedEmitterStats(t *testing.T) {
	t.Helper()
	if err := storage.UpsertSessionStats(storage.PersistedStats{
		Pid:       int64(os.Getpid()),
		UpdatedAt: 5000,
		Cache:     storage.CacheStats{Hits: 9, Misses: 1},
		Savings:   storage.SavingsStats{TotalCalls: 3, RawChars: 400, CompressionSavedChars: 200, SavedChars: 200},
	}); err != nil {
		t.Fatal(err)
	}
}
