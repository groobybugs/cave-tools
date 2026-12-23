//go:build parityblood

package statuslineparity

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/statusline"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

type benchReply struct {
	NS       uint64 `json:"ns"`
	Iters    int64  `json:"iters"`
	Checksum int64  `json:"checksum"`
}

func repeatSize(unit string, size int) string {
	if len(unit) == 0 {
		unit = "x"
	}
	var b strings.Builder
	for b.Len() < size {
		b.WriteString(unit)
	}
	s := b.String()
	if len(s) > size {
		s = s[:size]
	}
	return s
}

func budgetMapForSize(size int) map[string]storage.BudgetConfig {
	m := map[string]storage.BudgetConfig{}
	for i := 0; len(m) == 0 || len(m)*24 < size; i++ {
		m[fmt.Sprintf("tool%05d", i)] = storage.BudgetConfig{
			MaxLines:  float64(i % 100),
			HeadLines: float64(i % 7),
			TailLines: float64(i % 3),
		}
	}
	return m
}

func budgetJSON(t *testing.T, m map[string]storage.BudgetConfig) string {
	t.Helper()
	obj := map[string]any{}
	for name, cfg := range m {
		obj[name] = map[string]any{"maxLines": cfg.MaxLines, "headLines": cfg.HeadLines, "tailLines": cfg.TailLines}
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func benchIters(op string, size int) int64 {
	switch op {
	case "format":
		return 20000
	case "js_to_fixed":
		return 5000
	case "budget_entries", "suffix_path":
		if size <= 1024 {
			return 500
		}
		if size <= 100*1024 {
			return 20
		}
		return 1
	case "write":
		if size <= 1024 {
			return 50
		}
		if size <= 100*1024 {
			return 10
		}
		return 3
	default:
		if size <= 1024 {
			return 20
		}
		if size <= 100*1024 {
			return 5
		}
		return 1
	}
}

// seedBulkSessions inserts count plain session rows directly so the DB size
// can be scaled to 1 KB / 100 KB / 5 MB without paying UpsertSessionStats per
// row. Pids stay above Linux's pid_max so none of them is alive.
func seedBulkSessions(t *testing.T, count int) {
	t.Helper()
	clearGoDB(t)
	conn, err := sql.Open("sqlite", storage.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO sessions (pid, session_start, updated_at, cache_hits, cache_misses,
		files_tracked, total_calls, raw_chars, compressed_chars, compression_saved_chars, dedup_saved_chars,
		saved_chars, rtk_rewrites, rtk_already_wrapped, rtk_passthrough, budgets_json)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < count; i++ {
		if _, err := stmt.Exec(int64(2_000_000_000+i), 1, int64(1000+i), 3, 1, 2, 4, 1000, 500, 400, 100, 500, 0, 0, 0, "{}"); err != nil {
			t.Fatal(err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func dbBytes(t *testing.T) int64 {
	t.Helper()
	info, err := os.Stat(storage.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

type benchCase struct {
	op    string
	size  int
	iters int64
}

func TestBenchmarkParity(t *testing.T) {
	if testing.Short() {
		t.Skip("benchmarks skipped in -short")
	}
	pe := newProbeEnv(t)
	sizes := []int{1024, 100 * 1024, 5 * 1024 * 1024}

	for _, size := range sizes {
		text := repeatSize("abcdefghij0123456789", size)
		m := budgetMapForSize(size)
		mJSON := budgetJSON(t, m)
		iters := benchIters("budget_entries", size)

		// budget_entries
		var br benchReply
		decodeValue(t, runProbeOne(t, pe.env, "bench", map[string]any{"op": "budget_entries", "text": mJSON, "iters": iters}), &br)
		checksum := int64(0)
		start := time.Now()
		for i := int64(0); i < iters; i++ {
			checksum += int64(len(statusline.BudgetEntries(m)))
		}
		goNS := time.Since(start).Nanoseconds()
		if checksum != br.Checksum {
			t.Fatalf("budget_entries/%d checksum go=%d blood=%d", size, checksum, br.Checksum)
		}
		t.Logf("budget_entries/%7d bytes: go %8d ns/op  blood %8d ns/op", size, goNS/iters, int64(br.NS)/iters)

		// suffix_path with a HOME of the target size
		t.Setenv("HOME", text)
		t.Setenv("CLAUDE_CONFIG_DIR", "")
		iters = benchIters("suffix_path", size)
		decodeValue(t, runProbeOne(t, pe.env, "bench", map[string]any{"op": "suffix_path", "text": text, "home": text, "claudeDir": "", "iters": iters}), &br)
		checksum = 0
		start = time.Now()
		for i := int64(0); i < iters; i++ {
			checksum += int64(len(statusline.SuffixPath()))
		}
		goNS = time.Since(start).Nanoseconds()
		if checksum != br.Checksum {
			t.Fatalf("suffix_path/%d checksum go=%d blood=%d", size, checksum, br.Checksum)
		}
		t.Logf("suffix_path  /%7d bytes: go %8d ns/op  blood %8d ns/op", size, goNS/iters, int64(br.NS)/iters)

		// write with a suffix of the target size
		goClaude := filepath.Join(t.TempDir(), "claude")
		t.Setenv("CLAUDE_CONFIG_DIR", goClaude)
		probeClaude := filepath.Join(t.TempDir(), "claude")
		iters = benchIters("write", size)
		decodeValue(t, runProbeOne(t, pe.env, "bench", map[string]any{"op": "write", "text": text, "claudeDir": probeClaude, "home": pe.home, "iters": iters}), &br)
		checksum = 0
		start = time.Now()
		for i := int64(0); i < iters; i++ {
			suffix := fmt.Sprintf("%d-%s", i, text)
			statusline.Write(suffix)
			checksum += int64(len(suffix))
		}
		goNS = time.Since(start).Nanoseconds()
		if checksum != br.Checksum {
			t.Fatalf("write/%d checksum go=%d blood=%d", size, checksum, br.Checksum)
		}
		t.Logf("write         /%7d bytes: go %8d ns/op  blood %8d ns/op", size, goNS/iters, int64(br.NS)/iters)

		// build_suffix over a DB of the target size
		count := size / 200
		if count < 2 {
			count = 2
		}
		seedBulkSessions(t, count)
		probeData := filepath.Join(t.TempDir(), "data")
		copyGoDBTo(t, probeData)
		iters = benchIters("build_suffix", size)
		decodeValue(t, runProbeOne(t, pe.env, "bench", map[string]any{"op": "build_suffix", "dataDir": probeData, "claudeDir": pe.claude, "home": pe.home, "iters": iters}), &br)
		checksum = 0
		start = time.Now()
		for i := int64(0); i < iters; i++ {
			checksum += int64(len(statusline.BuildSuffix()))
		}
		goNS = time.Since(start).Nanoseconds()
		if checksum != br.Checksum {
			t.Fatalf("build_suffix/%d checksum go=%d blood=%d", size, checksum, br.Checksum)
		}
		t.Logf("build_suffix  /%7d bytes: go %8d ns/op  blood %8d ns/op (sessions %d, db %d bytes)", size, goNS/iters, int64(br.NS)/iters, count, dbBytes(t))

		// format and js_to_fixed have no size-scaling input; one row each.
		if size == sizes[0] {
			summary := statusline.Summary{HasData: true, ReductionPct: 38.4, TokensSaved: 1_100_000, CacheHits: 5}
			iters = benchIters("format", size)
			decodeValue(t, runProbeOne(t, pe.env, "bench", map[string]any{"op": "format", "iters": iters,
				"summary": map[string]any{"has_data": true, "reduction_pct": 38.4, "tokens_saved": 1100000, "cache_hits": 5}}), &br)
			checksum = 0
			start = time.Now()
			for i := int64(0); i < iters; i++ {
				checksum += int64(len(statusline.Format(summary)))
			}
			goNS = time.Since(start).Nanoseconds()
			if checksum != br.Checksum {
				t.Fatalf("format checksum go=%d blood=%d", checksum, br.Checksum)
			}
			t.Logf("format        /        -: go %8d ns/op  blood %8d ns/op", goNS/iters, int64(br.NS)/iters)

			t.Setenv("CAVE_TOOLS_STATUSLINE_SAVINGS", "")
			iters = 100000
			decodeValue(t, runProbeOne(t, pe.env, "bench", map[string]any{"op": "js_math_round", "iters": iters}), &br)
			checksum = 0
			start = time.Now()
			for i := int64(0); i < iters; i++ {
				checksum += statusline.JsMathRound(38.4 + float64(i))
			}
			goNS = time.Since(start).Nanoseconds()
			if checksum != br.Checksum {
				t.Fatalf("js_math_round checksum go=%d blood=%d", checksum, br.Checksum)
			}
			t.Logf("js_math_round /        -: go %8d ns/op  blood %8d ns/op", goNS/iters, int64(br.NS)/iters)

			decodeValue(t, runProbeOne(t, pe.env, "bench", map[string]any{"op": "emit_disabled", "iters": iters}), &br)
			checksum = 0
			start = time.Now()
			for i := int64(0); i < iters; i++ {
				if statusline.EmitDisabled() {
					checksum++
				}
			}
			goNS = time.Since(start).Nanoseconds()
			if checksum != br.Checksum {
				t.Fatalf("emit_disabled checksum go=%d blood=%d", checksum, br.Checksum)
			}
			t.Logf("emit_disabled /        -: go %8d ns/op  blood %8d ns/op", goNS/iters, int64(br.NS)/iters)
			for _, digits := range []int64{0, 2, 6} {
				iters = benchIters("js_to_fixed", size)
				decodeValue(t, runProbeOne(t, pe.env, "bench", map[string]any{"op": "js_to_fixed", "digits": digits, "iters": iters}), &br)
				checksum = 0
				start = time.Now()
				for i := int64(0); i < iters; i++ {
					checksum += int64(len(statusline.JsToFixed(38.4, int(digits))))
				}
				goNS = time.Since(start).Nanoseconds()
				if checksum != br.Checksum {
					t.Fatalf("js_to_fixed/%d checksum go=%d blood=%d", digits, checksum, br.Checksum)
				}
				t.Logf("js_to_fixed   digits=%d: go %8d ns/op  blood %8d ns/op", digits, goNS/iters, int64(br.NS)/iters)
			}
		}
	}
	clearGoDB(t)
}
