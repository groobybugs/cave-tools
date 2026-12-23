//go:build parityblood

package statuslineparity

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/statusline"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

func mustUpsert(t *testing.T, stats storage.PersistedStats) {
	t.Helper()
	if err := storage.UpsertSessionStats(stats); err != nil {
		t.Fatalf("UpsertSessionStats: %v", err)
	}
}

func seedMixedDB(t *testing.T) {
	t.Helper()
	clearGoDB(t)
	self := int64(os.Getpid())
	byToolA := map[string]storage.ToolSavings{
		"read": {Calls: 3, RawChars: 700, CompressedChars: 350, SavedChars: 350},
		"bash": {Calls: 1, RawChars: 300, CompressedChars: 150, SavedChars: 150},
	}
	budgetsA := map[string]storage.BudgetConfig{
		"read":   {MaxLines: 2000, HeadLines: 800, TailLines: 800, MaxChars: floatPtr(4000)},
		"custom": {MaxLines: 7.5, HeadLines: 2.5, TailLines: 1.5},
	}
	mustUpsert(t, storage.PersistedStats{
		Pid: self, SessionStart: 100, UpdatedAt: 400,
		Cache:   storage.CacheStats{Hits: 3, Misses: 1, Total: 4, FilesTracked: 2},
		Savings: storage.SavingsStats{TotalCalls: 9, RawChars: 900, CompressedChars: 400, CompressionSavedChars: 300, DedupSavedChars: 200, SavedChars: 500, ByTool: byToolA},
		Rtk:     storage.RtkStats{Rewrites: 2, AlreadyWrapped: 1, Passthrough: 3},
		Budgets: budgetsA,
	})
	byToolB := map[string]storage.ToolSavings{"工具": {Calls: 4, RawChars: 40, SavedChars: 4}}
	mustUpsert(t, storage.PersistedStats{
		Pid: 2147483646, SessionStart: 50, UpdatedAt: 900,
		Cache:   storage.CacheStats{Hits: 5, Misses: 2, FilesTracked: 7},
		Savings: storage.SavingsStats{TotalCalls: 4, RawChars: 100, CompressedChars: 60, CompressionSavedChars: 40, SavedChars: 40, ByTool: byToolB},
		Budgets: map[string]storage.BudgetConfig{"ls": {MaxLines: 1}},
	})
	mustUpsert(t, storage.PersistedStats{
		Pid: 2147483645, SessionStart: 60, UpdatedAt: 200,
		Savings: storage.SavingsStats{TotalCalls: 1, RawChars: 10, CompressedChars: 5, CompressionSavedChars: 5, SavedChars: 5},
	})
	// An already ended session contributes to the by-tool table and lifetime.
	mustUpsert(t, storage.PersistedStats{
		Pid: 2147483644, SessionStart: 70, UpdatedAt: 950,
		Cache: storage.CacheStats{Hits: 1, Misses: 1},
		Savings: storage.SavingsStats{TotalCalls: 2, RawChars: 20, CompressedChars: 10, CompressionSavedChars: 10, SavedChars: 10,
			ByTool: map[string]storage.ToolSavings{"bash": {Calls: 2, RawChars: 20, SavedChars: 10}}},
		Budgets: map[string]storage.BudgetConfig{"grep": {MaxLines: 3}},
	})
	if _, err := storage.MarkSessionEnded(2147483644, 1700000000999); err != nil {
		t.Fatalf("MarkSessionEnded: %v", err)
	}
}

func seedOnlyDeadDB(t *testing.T) {
	t.Helper()
	clearGoDB(t)
	mustUpsert(t, storage.PersistedStats{
		Pid: 2147483646, SessionStart: 50, UpdatedAt: 900,
		Cache: storage.CacheStats{Hits: 5, Misses: 2, FilesTracked: 7},
		Savings: storage.SavingsStats{TotalCalls: 4, RawChars: 100, CompressedChars: 60, CompressionSavedChars: 40, SavedChars: 40,
			ByTool: map[string]storage.ToolSavings{"read": {Calls: 4, RawChars: 100, SavedChars: 40}}},
		Budgets: map[string]storage.BudgetConfig{"bash": {MaxLines: 12}},
	})
	mustUpsert(t, storage.PersistedStats{
		Pid: 2147483645, SessionStart: 60, UpdatedAt: 200,
		Savings: storage.SavingsStats{TotalCalls: 1, RawChars: 10, CompressedChars: 5, CompressionSavedChars: 5, SavedChars: 5},
	})
}

func floatPtr(v float64) *float64 { return &v }

// runBuildSequence runs build, build_core, build_suffix in that order on the
// Go side (pruning mutates the DB between calls) and through the probe.
func runBuildSequence(t *testing.T, dataDir string) (map[string]string, string, string, string) {
	t.Helper()
	pe := newProbeEnv(t)
	copyGoDBTo(t, dataDir)
	env := withEnv(pe.env, "CAVE_TOOLS_DATA_DIR", dataDir)

	reqs := []map[string]any{
		replyRequest("build", map[string]any{"dataDir": dataDir, "claudeDir": pe.claude, "home": pe.home}),
		replyRequest("build_core", map[string]any{"dataDir": dataDir, "claudeDir": pe.claude, "home": pe.home}),
		replyRequest("build_suffix", map[string]any{"dataDir": dataDir, "claudeDir": pe.claude, "home": pe.home}),
	}
	replies := runProbe(t, env, reqs)
	got := map[string]string{}
	for i, key := range []string{"build", "build_core", "build_suffix"} {
		var s string
		decodeValue(t, replies[i].Result, &s)
		got[key] = s
	}
	probeDump := dumpStatusDB(t, filepath.Join(dataDir, filepath.Base(storage.DBPath())))

	summary := statusline.Build()
	core := statusline.BuildCore()
	suffix := statusline.BuildSuffix()
	want := map[string]string{
		"build":        summaryText(summary),
		"build_core":   summaryText(core),
		"build_suffix": suffix,
	}
	goDump := dumpStatusDB(t, storage.DBPath())
	return got, want["build"], want["build_core"], want["build_suffix"] + "\x00" + probeDump + "\x00" + goDump
}

func compareSummary(t *testing.T, label, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s mismatch:\n blood %s\n    go %s", label, got, want)
	}
}

// firstLineDiff reports the first line where two dumps disagree, so a long
// identical prefix cannot hide the difference in the test log.
func firstLineDiff(a, b string) string {
	al := strings.Split(a, "\n")
	bl := strings.Split(b, "\n")
	for i := 0; i < len(al) || i < len(bl); i++ {
		var av, bv string
		if i < len(al) {
			av = al[i]
		}
		if i < len(bl) {
			bv = bl[i]
		}
		if av != bv {
			return fmt.Sprintf("line %d:\n    go %.70q\n blood %.70q", i+1, bv, av)
		}
	}
	return ""
}

func TestBuildParity(t *testing.T) {
	for _, tc := range []struct {
		name string
		seed func(*testing.T)
	}{
		{"mixed", seedMixedDB},
		{"only dead", seedOnlyDeadDB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.seed(t)
			probeData := t.TempDir()
			got, buildWant, coreWant, suffixAndDumps := runBuildSequence(t, probeData)
			compareSummary(t, "build", got["build"], buildWant)
			compareSummary(t, "build_core", got["build_core"], coreWant)
			parts := strings.Split(suffixAndDumps, "\x00")
			compareSummary(t, "build_suffix", got["build_suffix"], parts[0])
			if parts[1] != parts[2] {
				t.Fatalf("db state mismatch: %s", firstLineDiff(parts[1], parts[2]))
			}
		})
	}
}

func TestWriteSymlinkedConfigDirParity(t *testing.T) {
	pe := newProbeEnv(t)
	rootA := t.TempDir()
	rootB := t.TempDir()
	targetA := filepath.Join(rootA, "target")
	targetB := filepath.Join(rootB, "target")
	linkA := filepath.Join(rootA, "claude")
	linkB := filepath.Join(rootB, "claude")
	for _, dir := range []string{targetA, targetB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(targetA, linkA); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := os.Symlink(targetB, linkB); err != nil {
		t.Skipf("symlink: %v", err)
	}
	runProbe(t, pe.env, []map[string]any{replyRequest("write", map[string]any{"suffix": "badge", "claudeDir": linkA, "home": pe.home})})
	t.Setenv("CLAUDE_CONFIG_DIR", linkB)
	statusline.Write("badge")
	got := treeSnapshot(t, targetA)
	want := treeSnapshot(t, targetB)
	if got != want {
		t.Fatalf("symlinked config dir tree mismatch:\n blood %s\n    go %s", got, want)
	}
	content, err := os.ReadFile(filepath.Join(targetA, ".cave-tools-statusline-suffix"))
	if err != nil || string(content) != "badge" {
		t.Fatalf("badge not written through the symlinked config dir: %q, %v", content, err)
	}
}

// treeSnapshot is a deterministic dump of a directory tree: relative path,
// kind, permission bits and content.
func treeSnapshot(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	var walk func(dir, rel string)
	walk = func(dir, rel string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			full := filepath.Join(dir, name)
			relPath := filepath.Join(rel, name)
			info, err := os.Lstat(full)
			if err != nil {
				t.Fatalf("lstat %s: %v", full, err)
			}
			if info.IsDir() {
				fmt.Fprintf(&b, "d %s %o\n", relPath, info.Mode().Perm())
				walk(full, relPath)
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 {
				target, err := os.Readlink(full)
				if err != nil {
					t.Fatal(err)
				}
				fmt.Fprintf(&b, "l %s -> %s\n", relPath, target)
				continue
			}
			raw, err := os.ReadFile(full)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "f %s %o %s\n", relPath, info.Mode().Perm(), hex.EncodeToString(raw))
		}
	}
	walk(root, "")
	return b.String()
}

func writeSequence(t *testing.T, claude string) {
	t.Helper()
	for _, suffix := range []string{"old", "new", "new", "↓38% • 1.1M tok", "\ufeffhéllo 😀\r\nline2"} {
		statusline.Write(suffix)
	}
}

func TestWriteParity(t *testing.T) {
	pe := newProbeEnv(t)
	probeDir := filepath.Join(t.TempDir(), "claude")
	goDir := filepath.Join(t.TempDir(), "claude")
	env := withEnv(pe.env, "CLAUDE_CONFIG_DIR", probeDir)
	reqs := []map[string]any{}
	for _, suffix := range []string{"old", "new", "new", "↓38% • 1.1M tok", "\ufeffhéllo 😀\r\nline2"} {
		reqs = append(reqs, replyRequest("write", map[string]any{"suffix": suffix, "claudeDir": probeDir, "home": pe.home}))
	}
	replies := runProbe(t, env, reqs)
	if len(replies) != len(reqs) {
		t.Fatalf("short probe reply")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", goDir)
	writeSequence(t, goDir)
	got := treeSnapshot(t, probeDir)
	want := treeSnapshot(t, goDir)
	if got != want {
		t.Fatalf("write tree mismatch:\n blood %s\n    go %s", got, want)
	}
}

func TestWriteSymlinkTargetParity(t *testing.T) {
	pe := newProbeEnv(t)
	root := t.TempDir()
	probeClaude := filepath.Join(root, "probe", "claude")
	goClaude := filepath.Join(root, "go", "claude")
	probeVictim := filepath.Join(root, "probe", "victim")
	goVictim := filepath.Join(root, "go", "victim")
	for _, claude := range []string{probeClaude, goClaude} {
		if err := os.MkdirAll(claude, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(probeVictim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goVictim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(probeVictim, filepath.Join(probeClaude, ".cave-tools-statusline-suffix")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if err := os.Symlink(goVictim, filepath.Join(goClaude, ".cave-tools-statusline-suffix")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	env := withEnv(pe.env, "CLAUDE_CONFIG_DIR", probeClaude)
	runProbe(t, env, []map[string]any{replyRequest("write", map[string]any{"suffix": "new", "claudeDir": probeClaude, "home": pe.home})})
	t.Setenv("CLAUDE_CONFIG_DIR", goClaude)
	statusline.Write("new")
	probeVictimContent, err := os.ReadFile(probeVictim)
	if err != nil {
		t.Fatal(err)
	}
	goVictimContent, err := os.ReadFile(goVictim)
	if err != nil {
		t.Fatal(err)
	}
	if string(probeVictimContent) != string(goVictimContent) {
		t.Fatalf("victim content mismatch: blood %q go %q", probeVictimContent, goVictimContent)
	}
}
