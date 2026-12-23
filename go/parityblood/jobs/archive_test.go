//go:build parityblood

package jobsparity

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/rand"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

var createdAtRe = regexp.MustCompile(`"createdAt":-?[0-9]+`)

func normalizeProbe(t *testing.T, raw json.RawMessage, dataDir string) []byte {
	t.Helper()
	text := strings.ReplaceAll(string(raw), dataDir, "<data>")
	text = createdAtRe.ReplaceAllString(text, `"createdAt":0`)
	return []byte(text)
}

func normalizeGo(t *testing.T, v any, dataDir string) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text := strings.ReplaceAll(string(b), dataDir, "<data>")
	text = createdAtRe.ReplaceAllString(text, `"createdAt":0`)
	return []byte(text)
}

type archiveRow struct {
	ID          string `json:"id"`
	Command     string `json:"command"`
	SizeChars   int64  `json:"sizeChars"`
	CreatedAt   int64  `json:"createdAt"`
	ContentPath string `json:"contentPath"`
}

func goArchiveRows() []archiveRow {
	entries := compression.ListArchives()
	rows := make([]archiveRow, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, archiveRow{ID: e.ID, Command: e.Command, SizeChars: e.SizeChars, CreatedAt: e.CreatedAt, ContentPath: e.ContentPath})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows
}

// sortedProbeRows normalizes the probe's unsorted (createdAt DESC) listing.
func sortedProbeRows(t *testing.T, raw json.RawMessage, dataDir string) []byte {
	t.Helper()
	var rows []archiveRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("decode rows: %v", err)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return normalizeGo(t, rows, dataDir)
}

// TestArchiveStoreParity exercises store, list, expand, stats and cleanup on
// both implementations against their own data directories.
func TestArchiveStoreParity(t *testing.T) {
	compression.CleanupArchives(-1)
	dataDir := probeDataDir(t, "archive")
	workDir := t.TempDir()

	outputs := []string{"line\nline\nline\n", "", "héllo 世界 €😀\n", strings.Repeat("x", 10000)}
	commands := []string{"seq 3", "", "echo unicode", "head -c 10000 /dev/zero"}
	reqs := []probeRequest{{Fn: "cleanup_archives", Args: map[string]any{"maxAgeMs": -1}}}
	for i := range outputs {
		reqs = append(reqs, probeRequest{Fn: "store_archive", Args: map[string]any{"output": outputs[i], "command": commands[i]}})
	}
	reqs = append(reqs, probeRequest{Fn: "list_archives", Args: map[string]any{}})
	for _, out := range outputs {
		// The probe expands by id, which is the SHA-256 of the content.
		id := fmt.Sprintf("%x", sha256Sum(out))
		reqs = append(reqs, probeRequest{Fn: "expand_archive", Args: map[string]any{"id": id}})
	}
	reqs = append(reqs,
		probeRequest{Fn: "get_archive_stats", Args: map[string]any{}},
		probeRequest{Fn: "cleanup_archives", Args: map[string]any{"maxAgeMs": -1}},
		probeRequest{Fn: "get_archive_stats", Args: map[string]any{}},
	)
	resps := runProbe(t, dataDir, workDir, reqs)
	mustProbe(t, resps[0])

	for i := range outputs {
		id, path, err := compression.StoreArchive(outputs[i], commands[i])
		if err != nil {
			t.Fatalf("StoreArchive: %v", err)
		}
		want := map[string]any{"id": id, "path": path}
		compareJSON(t, fmt.Sprintf("store %d", i), normalizeGo(t, want, goDataDir()), normalizeProbe(t, mustProbe(t, resps[i+1]), dataDir))
	}
	compareJSON(t, "list", normalizeGo(t, goArchiveRows(), goDataDir()), sortedProbeRows(t, mustProbe(t, resps[5]), dataDir))
	for i, out := range outputs {
		want, _ := json.Marshal(out)
		compareJSON(t, fmt.Sprintf("expand %d", i), want, mustProbe(t, resps[6+i]))
	}
	goStats := compression.GetArchiveStats()
	wantStats := map[string]any{"count": goStats.Count, "totalChars": goStats.TotalChars}
	compareJSON(t, "stats", normalizeGo(t, wantStats, goDataDir()), normalizeProbe(t, mustProbe(t, resps[10]), dataDir))
	goRemoved := compression.CleanupArchives(-1)
	var bloodRemoved int64
	if err := json.Unmarshal(mustProbe(t, resps[11]), &bloodRemoved); err != nil {
		t.Fatalf("removed: %v", err)
	}
	if goRemoved != len(outputs) || int64(goRemoved) != bloodRemoved {
		t.Fatalf("cleanup removed: go %d, blood %d, want %d", goRemoved, bloodRemoved, len(outputs))
	}
	after := compression.GetArchiveStats()
	compareJSON(t, "stats after", normalizeGo(t, map[string]any{"count": after.Count, "totalChars": after.TotalChars}, goDataDir()), normalizeProbe(t, mustProbe(t, resps[12]), dataDir))
}

func sha256Sum(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

// TestArchiveIfLargeParity pins the head/tail summaries and thresholds.
func TestArchiveIfLargeParity(t *testing.T) {
	compression.CleanupArchives(-1)
	dataDir := probeDataDir(t, "archive-large")
	workDir := t.TempDir()

	rng := rand.New(rand.NewSource(0xa2c4))
	inputs := []string{
		"small",
		strings.Repeat("x", 49999),
		strings.Repeat("x", 50000),
		strings.Repeat("line\n", 10000),
		"a" + strings.Repeat("😀", 30000),
	}
	for n := 0; n < 100; n++ {
		size := 40000 + rng.Intn(40000)
		lines := rng.Intn(60)
		var b strings.Builder
		for b.Len() < size {
			if lines <= 30 {
				b.WriteString(strings.Repeat("y", size-b.Len()))
			} else {
				b.WriteString(fmt.Sprintf("line-%d-😀\n", rng.Intn(1000)))
			}
		}
		inputs = append(inputs, b.String())
	}
	reqs := []probeRequest{{Fn: "cleanup_archives", Args: map[string]any{"maxAgeMs": -1}}}
	for _, in := range inputs {
		reqs = append(reqs, probeRequest{Fn: "archive_if_large", Args: map[string]any{"output": in, "command": "cmd"}})
	}
	resps := runProbe(t, dataDir, workDir, reqs)
	mustProbe(t, resps[0])
	for i, in := range inputs {
		got, err := compression.ArchiveIfLarge(in, "cmd")
		if err != nil {
			t.Fatalf("ArchiveIfLarge: %v", err)
		}
		var want any
		if got != nil {
			want = map[string]any{"id": got.ID, "summary": got.Summary}
		}
		compareJSON(t, fmt.Sprintf("archive_if_large %d", i), normalizeGo(t, want, goDataDir()), normalizeProbe(t, mustProbe(t, resps[i+1]), dataDir))
	}
	compression.CleanupArchives(-1)
}

// TestArchiveHandleParity checks the handle threshold and path line.
func TestArchiveHandleParity(t *testing.T) {
	compression.CleanupArchives(-1)
	dataDir := probeDataDir(t, "archive-handle")
	workDir := t.TempDir()

	full := strings.Repeat("a", 1000)
	pairs := [][2]string{
		{full, strings.Repeat("a", 10)},
		{strings.Repeat("a", 300), strings.Repeat("a", 100)},
		{strings.Repeat("a", 301), strings.Repeat("a", 100)},
		{"", ""},
	}
	reqs := []probeRequest{{Fn: "cleanup_archives", Args: map[string]any{"maxAgeMs": -1}}}
	for _, p := range pairs {
		reqs = append(reqs, probeRequest{Fn: "archive_handle", Args: map[string]any{"full": p[0], "shown": p[1], "command": "echo big"}})
	}
	resps := runProbe(t, dataDir, workDir, reqs)
	mustProbe(t, resps[0])
	for i, p := range pairs {
		want, _ := json.Marshal(compression.ArchiveHandle(p[0], p[1], "echo big"))
		want = []byte(strings.ReplaceAll(string(want), goDataDir(), "<data>"))
		compareJSON(t, fmt.Sprintf("handle %d", i), want, normalizeProbe(t, mustProbe(t, resps[i+1]), dataDir))
	}
	compression.CleanupArchives(-1)
}
