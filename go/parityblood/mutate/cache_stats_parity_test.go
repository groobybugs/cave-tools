//go:build parityblood

package mutateparity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

func mutateCtx(cwd string, env map[string]string) context.Context {
	return runtime.RunWithContext(context.Background(), &runtime.CallContext{
		SessionID: "mutate-parity",
		Cwd:       cwd,
		Env:       env,
		ClientID:  "local",
	}, func(ctx context.Context) context.Context { return ctx })
}

func localMutateGoStats(t *testing.T) storage.PersistedStats {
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

func mutatePersistedView(p storage.PersistedStats) map[string]any {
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
			"byTool":                mutateToolSavingsMap(p.Savings.ByTool),
		},
		"rtk": map[string]any{
			"rewrites":       p.Rtk.Rewrites,
			"alreadyWrapped": p.Rtk.AlreadyWrapped,
			"passthrough":    p.Rtk.Passthrough,
		},
		"bounces": map[string]any{
			"totalBounces":     p.Bounces.TotalBounces,
			"totalWastedChars": p.Bounces.TotalWastedChars,
			"byExtension":      mutateBounceStatsMap(p.Bounces.ByExtension),
		},
	}
}

func cacheStateArgs(bloodDir string, env map[string]string, path string) map[string]any {
	return map[string]any{
		"ctx": map[string]any{
			"cwd":        bloodDir,
			"env":        env,
			"session_id": "mutate-parity",
			"client_id":  "local",
			"has_call":   true,
		},
		"session_id": "mutate-parity",
		"paths":      []any{path},
	}
}

func TestMutateCacheStatsAndPersistenceParity(t *testing.T) {
	cases := []struct {
		name       string
		tool       string
		args       func(path string) map[string]any
		wantForce  bool
		wantRanges int64
	}{
		{
			name: "edit string",
			tool: "edit",
			args: func(path string) map[string]any {
				return map[string]any{"file_path": path, "old_string": "alpha", "new_string": "omega"}
			},
			wantForce:  true,
			wantRanges: 0,
		},
		{
			name: "edit range",
			tool: "edit",
			args: func(path string) map[string]any {
				return map[string]any{"file_path": path, "start_line": 2.0, "end_line": 2.0, "content": "BETA"}
			},
			wantForce:  true,
			wantRanges: 1,
		},
		{
			name: "write overwrite",
			tool: "write",
			args: func(path string) map[string]any {
				return map[string]any{"file_path": path, "content": "rewritten\n"}
			},
			wantForce:  true,
			wantRanges: 0,
		},
		{
			name: "apply_patch update",
			tool: "apply_patch",
			args: func(path string) map[string]any {
				_ = path
				return map[string]any{"patchText": "*** Begin Patch\n*** Update File: target.txt\n@@\n-alpha\n+omega\n*** End Patch"}
			},
			wantForce:  true,
			wantRanges: 0,
		},
		{
			name: "invalidate",
			tool: "invalidate",
			args: func(path string) map[string]any {
				return map[string]any{"file_paths": []any{path}}
			},
			wantForce:  false,
			wantRanges: 0,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			base := t.TempDir()
			goDir := filepath.Join(base, "go")
			bloodDir := filepath.Join(base, "blood")
			for _, dir := range []string{goDir, bloodDir} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "target.txt"), []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			env := map[string]string{"CAVE_TOOLS_MODE": "enforce"}
			probe := startProbe(t)
			resetMutateStates(t, probe, goDir, bloodDir, env)

			goPath := filepath.Join(goDir, "target.txt")
			bloodPath := filepath.Join(bloodDir, "target.txt")

			// Seed the read cache for the file in both implementations.
			goCtx := mutateCtx(goDir, env)
			compression.UpdateFileCache(goCtx, goPath, "mutate-parity", compression.FileCacheUpdate{})
			_, err := probe.call(t, "seed_cache", map[string]any{
				"ctx": map[string]any{
					"cwd":        bloodDir,
					"env":        env,
					"session_id": "mutate-parity",
					"client_id":  "local",
					"has_call":   true,
				},
				"file_path":  bloodPath,
				"session_id": "mutate-parity",
			})
			if err != nil {
				t.Fatalf("probe seed_cache: %v", err)
			}
			if !compression.HasCacheEntry(goPath, "mutate-parity") {
				t.Fatal("go cache was not seeded")
			}
			checkMutateStateParity(t, probe, goDir, bloodDir, env)

			goArgs := testCase.args(goPath)
			bloodArgs := testCase.args(bloodPath)
			bloodRaw, bloodErr := probe.call(t, "handle", map[string]any{
				"tool": testCase.tool,
				"ctx": map[string]any{
					"cwd":        bloodDir,
					"env":        env,
					"session_id": "mutate-parity",
					"client_id":  "local",
					"has_call":   true,
				},
				"args": bloodArgs,
			})
			goResult, goErr := runGo(t, goDir, caseSpec{
				Name: testCase.name,
				Tool: testCase.tool,
				Args: goArgs,
				Env:  env,
			})
			if (goErr != nil) != (bloodErr != nil) {
				t.Fatalf("error mismatch: go=%v blood=%v", goErr, bloodErr)
			}
			if goErr != nil {
				t.Fatalf("tool failed: go=%v blood=%v", goErr, bloodErr)
			}
			if !reflect.DeepEqual(
				normalizeValue(decodeJSONAny(t, mustJSON(t, goResult)), goDir, bloodDir),
				normalizeValue(decodeJSONAny(t, bloodRaw), goDir, bloodDir),
			) {
				t.Fatalf("result differs\ngo: %s\nblood: %s", mustJSON(t, goResult), bloodRaw)
			}

			checkMutateStateParity(t, probe, goDir, bloodDir, env)

			goCached := compression.HasCacheEntry(goPath, "mutate-parity")
			goForce := compression.ShouldForceFull(goCtx, goPath)
			bloodCacheRaw, err := probe.call(t, "cache_state", cacheStateArgs(bloodDir, env, bloodPath))
			if err != nil {
				t.Fatalf("probe cache_state: %v", err)
			}
			var bloodCache []struct {
				Path         string `json:"path"`
				HasCache     bool   `json:"hasCache"`
				ForceFull    bool   `json:"forceFull"`
				HasDelivered bool   `json:"hasDelivered"`
			}
			if err := json.Unmarshal(bloodCacheRaw, &bloodCache); err != nil {
				t.Fatalf("decode cache_state: %v", err)
			}
			if len(bloodCache) != 1 {
				t.Fatalf("cache_state len = %d", len(bloodCache))
			}
			if goCached != bloodCache[0].HasCache {
				t.Fatalf("hasCache differs: go=%v blood=%v", goCached, bloodCache[0].HasCache)
			}
			if goForce != bloodCache[0].ForceFull {
				t.Fatalf("forceFull differs: go=%v blood=%v", goForce, bloodCache[0].ForceFull)
			}
			if goCached {
				t.Fatalf("%s left the file in the read cache", testCase.name)
			}
			if goForce != testCase.wantForce {
				t.Fatalf("forceFull = %v, want %v", goForce, testCase.wantForce)
			}
			rangeStats := compression.GetRangeEditStats(goCtx)
			if rangeStats.Edits != testCase.wantRanges {
				t.Fatalf("range edits = %d, want %d", rangeStats.Edits, testCase.wantRanges)
			}

			goPersisted := mutatePersistedView(localMutateGoStats(t))
			rawPersisted, err := probe.call(t, "persisted_stats", map[string]any{})
			if err != nil {
				t.Fatalf("probe persisted_stats: %v", err)
			}
			bloodPersisted := decodeJSONAny(t, rawPersisted)
			goJSON := mustJSON(t, goPersisted)
			if !reflect.DeepEqual(decodeJSONAny(t, goJSON), bloodPersisted) {
				bloodJSON, _ := json.Marshal(bloodPersisted)
				t.Fatalf("persisted stats differ\ngo: %s\nblood: %s", goJSON, bloodJSON)
			}
			if goPersisted["cache"].(map[string]any)["misses"].(int64) < 1 {
				t.Fatalf("persisted cache misses missing: %#v", goPersisted["cache"])
			}
		})
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
