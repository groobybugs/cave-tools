//go:build parityblood

package searchparity

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

// makeLongGrepFixture writes a file whose grep output exceeds the real grep
// budget and the archive drop threshold, and returns the directory and the
// exact full grep output (relative path, line number and text per line).
func makeLongGrepFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	lines := make([]string, 400)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %04d ALPHA payload %s", i, strings.Repeat("x", 48))
	}
	writeFixture(t, dir, "long.txt", strings.Join(lines, "\n")+"\n")
	full := make([]string, len(lines))
	for i, line := range lines {
		full[i] = fmt.Sprintf("long.txt:%d: %s", i+1, line)
	}
	return dir, strings.Join(full, "\n")
}

func resultText(value any) string {
	result, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		return ""
	}
	block, ok := content[0].(map[string]any)
	if !ok {
		return ""
	}
	text, _ := block["text"].(string)
	return text
}

func localGoStats(t *testing.T) storage.PersistedStats {
	t.Helper()
	compression.FlushStats()
	pid := int64(os.Getpid())
	for _, row := range compression.ListSessionStats(true) {
		if row.Pid == pid {
			return row.PersistedStats
		}
	}
	t.Fatalf("no persisted stats row for pid %d", pid)
	return storage.PersistedStats{}
}

func persistedView(p storage.PersistedStats) map[string]any {
	return map[string]any{
		"cache": map[string]any{
			"hits": p.Cache.Hits, "misses": p.Cache.Misses,
			"total": p.Cache.Total, "hitRate": p.Cache.HitRate,
			"filesTracked": p.Cache.FilesTracked,
		},
		"savings": map[string]any{
			"totalCalls":            p.Savings.TotalCalls,
			"rawChars":              p.Savings.RawChars,
			"compressedChars":       p.Savings.CompressedChars,
			"compressionSavedChars": p.Savings.CompressionSavedChars,
			"dedupSavedChars":       p.Savings.DedupSavedChars,
			"savedChars":            p.Savings.SavedChars,
			"estimatedTokensSaved":  p.Savings.EstimatedTokensSaved,
			"byTool":                toolSavingsMap(p.Savings.ByTool),
		},
		"rtk": map[string]any{
			"rewrites":       p.Rtk.Rewrites,
			"alreadyWrapped": p.Rtk.AlreadyWrapped,
			"passthrough":    p.Rtk.Passthrough,
		},
		"bounces": map[string]any{
			"totalBounces":     p.Bounces.TotalBounces,
			"totalWastedChars": p.Bounces.TotalWastedChars,
			"byExtension":      bounceStatsMap(p.Bounces.ByExtension),
		},
	}
}

func probeJSON(t *testing.T, p *probe, fn string, args map[string]any) any {
	t.Helper()
	reply := p.call(t, map[string]any{"fn": fn, "args": args})
	if !reply.OK {
		t.Fatalf("probe %s: %s", fn, reply.Error)
	}
	return decodeJSON(t, reply.Result)
}

func goArchiveEntries() []map[string]any {
	out := []map[string]any{}
	for _, entry := range compression.ListArchives() {
		out = append(out, map[string]any{
			"id":          entry.ID,
			"command":     entry.Command,
			"sizeChars":   entry.SizeChars,
			"contentPath": entry.ContentPath,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i]["id"].(string) < out[j]["id"].(string)
	})
	return out
}

func filterArchives(entries []map[string]any, command string) []map[string]any {
	out := []map[string]any{}
	for _, entry := range entries {
		if entry["command"] == command {
			out = append(out, entry)
		}
	}
	return out
}

func bloodArchiveEntries(t *testing.T, p *probe) []map[string]any {
	t.Helper()
	value := probeJSON(t, p, "archive_entries", nil)
	normalized, ok := normalizeDirsValue(value).([]any)
	if !ok {
		t.Fatalf("archive_entries result = %#v", value)
	}
	out := make([]map[string]any, 0, len(normalized))
	for _, item := range normalized {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("archive entry = %#v", item)
		}
		out = append(out, entry)
	}
	return out
}

func normalizeArchiveEntries(entries []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		copyEntry := map[string]any{}
		for k, v := range entry {
			copyEntry[k] = v
		}
		if path, ok := copyEntry["contentPath"].(string); ok {
			copyEntry["contentPath"] = normalizeDirsText(path)
		}
		out = append(out, copyEntry)
	}
	return out
}

func TestGrepRealBudgetArchiveAndPersistenceParity(t *testing.T) {
	dir, expectedFull := makeLongGrepFixture(t)
	p := startProbe(t)
	env := processEnv()
	resetStates(t, p, dir, env)

	args := map[string]any{"pattern": "ALPHA", "path": "long.txt", "limit": float64(10000)}
	_, bloodValue := checkHandle(t, p, dir, "grep", args)
	text := resultText(bloodValue)
	if !strings.Contains(text, "[cave: full output (400 lines) at ") {
		t.Fatalf("grep output missing archive handle:\n%s", text)
	}

	goArchives := filterArchives(goArchiveEntries(), "grep:ALPHA")
	bloodArchives := filterArchives(bloodArchiveEntries(t, p), "grep:ALPHA")
	if len(goArchives) == 0 {
		t.Fatal("go wrote no archive")
	}
	goArchiveJSON, _ := json.Marshal(normalizeArchiveEntries(goArchives))
	var goArchiveValue any
	if err := json.Unmarshal(goArchiveJSON, &goArchiveValue); err != nil {
		t.Fatal(err)
	}
	bloodArchiveJSON, _ := json.Marshal(normalizeArchiveEntries(bloodArchives))
	var bloodArchiveValue any
	if err := json.Unmarshal(bloodArchiveJSON, &bloodArchiveValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goArchiveValue, bloodArchiveValue) {
		goJSON := goArchiveJSON
		bloodJSON := bloodArchiveJSON
		t.Fatalf("archive metadata differs\ngo:    %s\nblood: %s", goJSON, bloodJSON)
	}
	goContent, err := os.ReadFile(goArchives[0]["contentPath"].(string))
	if err != nil {
		t.Fatalf("read go archive: %v", err)
	}
	if string(goContent) != expectedFull {
		t.Fatalf("go archive content mismatch: got %d bytes, want %d", len(goContent), len(expectedFull))
	}
	// Compare archive contents through the unnormalized probe output.
	rawEntries := probeJSON(t, p, "archive_entries", nil).([]any)
	for _, item := range rawEntries {
		entry := item.(map[string]any)
		if entry["command"] != "grep:ALPHA" {
			continue
		}
		data, err := os.ReadFile(entry["contentPath"].(string))
		if err != nil {
			t.Fatalf("read blood archive: %v", err)
		}
		if string(data) != expectedFull {
			t.Fatalf("blood archive content mismatch: got %d bytes, want %d", len(data), len(expectedFull))
		}
	}
	if len(bloodArchives) != len(goArchives) {
		t.Fatalf("archive count differs: go=%d blood=%d", len(goArchives), len(bloodArchives))
	}

	goPersisted := persistedView(localGoStats(t))
	bloodPersisted := probeJSON(t, p, "persisted_stats", nil)
	goPersistJSON, _ := json.Marshal(goPersisted)
	var goPersistValue any
	if err := json.Unmarshal(goPersistJSON, &goPersistValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goPersistValue, bloodPersisted) {
		goJSON := goPersistJSON
		bloodJSON, _ := json.Marshal(bloodPersisted)
		t.Fatalf("persisted stats differ\ngo:    %s\nblood: %s", goJSON, bloodJSON)
	}
	if goPersisted["savings"].(map[string]any)["totalCalls"].(int64) != 1 {
		t.Fatalf("persisted totalCalls = %#v, want 1", goPersisted["savings"])
	}
}

func TestSearchRealBudgetLongOutputParity(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 150; i++ {
		writeFixture(t, dir, fmt.Sprintf("many/f%03d.txt", i), fmt.Sprintf("row %03d ALPHA\n", i))
	}
	p := startProbe(t)
	env := processEnv()
	resetStates(t, p, dir, env)

	// find: 150 results exceed the default 120-line find budget.
	_, findValue := checkHandleOpts(t, p, dir, "find", map[string]any{"pattern": "*", "path": "many"}, true)
	if findText := resultText(findValue); !strings.Contains(findText, "lines truncated") {
		t.Fatalf("find output was not budgeted:\n%s", findText)
	}

	// ls: 150 entries exceed the default 60-line ls budget.
	_, lsValue := checkHandle(t, p, dir, "ls", map[string]any{"path": "many"})
	if lsText := resultText(lsValue); !strings.Contains(lsText, "lines truncated") {
		t.Fatalf("ls output was not budgeted:\n%s", lsText)
	}

	// grep: 100 default-limit matches exceed the default grep line/char budget.
	longLines := make([]string, 10)
	for i := range longLines {
		longLines[i] = fmt.Sprintf("line %02d BUDGET_TOKEN %s", i, strings.Repeat("y", 800))
	}
	writeFixture(t, dir, "longlines.txt", strings.Join(longLines, "\n")+"\n")
	_, grepValue := checkHandle(t, p, dir, "grep", map[string]any{"pattern": "BUDGET_TOKEN", "path": "longlines.txt"})
	grepText := resultText(grepValue)
	if !strings.Contains(grepText, "chars truncated") {
		t.Fatalf("grep output was not budgeted:\n%s", grepText)
	}
}
