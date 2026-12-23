//go:build parityblood

package statsparity

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

func isolateGoStorage(t *testing.T) {
	t.Helper()
}

func clearGoDB(t *testing.T) {
	t.Helper()
	// Ensure the schema exists on the process-wide temp DB, then clear the
	// tables so each storage-facing parity test starts from one known state.
	_, _ = storage.ListSessionStats(true)
	conn, err := sql.Open("sqlite", storage.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec("PRAGMA busy_timeout=5000"); err != nil {
		t.Fatalf("busy_timeout: %v", err)
	}
	for _, table := range []string{"sessions", "tool_stats", "bounce_stats", "read_registry", "lifetime_baseline", "meta", "jobs", "archive_meta"} {
		if _, err := conn.Exec("DELETE FROM " + table); err != nil {
			t.Fatalf("clear %s: %v", table, err)
		}
	}
}

func goEnvContext(env map[string]string, clientID string) context.Context {
	var captured context.Context
	runtime.RunWithContext(context.Background(), &runtime.CallContext{
		Env:      env,
		ClientID: clientID,
	}, func(ctx context.Context) any {
		captured = ctx
		return nil
	})
	return captured
}

func goClientContext(pid int) context.Context {
	var captured context.Context
	runtime.RunWithContext(context.Background(), &runtime.CallContext{
		ClientPID: &pid,
	}, func(ctx context.Context) any {
		captured = ctx
		return nil
	})
	return captured
}

func numberPtr(v float64) *float64 { return &v }

type seqStep struct {
	label string
	fn    string
	args  map[string]any
	goFn  func() any
}

func runParitySeq(t *testing.T, env []string, steps []seqStep) {
	t.Helper()
	reqs := make([]map[string]any, 0, len(steps))
	for _, step := range steps {
		reqs = append(reqs, replyRequest(step.fn, step.args))
	}
	replies := runProbeReplies(t, env, reqs)
	for i, step := range steps {
		want := step.goFn()
		assertSameJSON(t, step.label, want, replies[i].Value)
	}
}

func probeCtx(args map[string]any) map[string]any {
	req := map[string]any{}
	for k, v := range args {
		req[k] = v
	}
	return req
}

func TestSubagentContextParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"no signals", map[string]string{}},
		{"FORCE_FRESH=1", map[string]string{"CAVE_TOOLS_FORCE_FRESH": "1"}},
		{"FORCE_FRESH=true", map[string]string{"CAVE_TOOLS_FORCE_FRESH": "true"}},
		{"FORCE_FRESH=yes", map[string]string{"CAVE_TOOLS_FORCE_FRESH": "yes"}},
		{"CLINE_TASK_ID", map[string]string{"CLINE_TASK_ID": "abc"}},
		{"CLAUDE_CODE_SUBAGENT", map[string]string{"CLAUDE_CODE_SUBAGENT": "1"}},
		{"ANTHROPIC_SUBAGENT", map[string]string{"ANTHROPIC_SUBAGENT": "yes"}},
		{"CURSOR_TASK_ID", map[string]string{"CURSOR_TASK_ID": "cursor-task"}},
		{"TASK_ID-style", map[string]string{"FOO_TASK_ID": "t"}},
		{"unknown CLAUDE_CODE_*", map[string]string{"CLAUDE_CODE_ENTRYPOINT": "cli"}},
		{"unknown *SUBAGENT*", map[string]string{"MY_SUBAGENT_ID": "x"}},
		{"empty known", map[string]string{"CLINE_TASK_ID": ""}},
	}
	steps := make([]seqStep, 0, len(cases)*2+4)
	for _, tc := range cases {
		env := tc.env
		steps = append(steps, seqStep{
			label: "reset " + tc.name,
			fn:    "reset_subagent_context_cache",
			goFn: func() any {
				compression.ResetSubagentContextCache()
				return nil
			},
		})
		steps = append(steps, seqStep{
			label: tc.name,
			fn:    "is_subagent_context",
			args: map[string]any{"ctx": map[string]any{
				"env":       env,
				"client_id": "test",
			}},
			goFn: func() any {
				return compression.IsSubagentContext(goEnvContext(env, "test"))
			},
		})
	}
	// Cache hit: same client id keeps the first verdict even when env changes.
	steps = append(steps, seqStep{
		label: "cache reset",
		fn:    "reset_subagent_context_cache",
		goFn: func() any {
			compression.ResetSubagentContextCache()
			return nil
		},
	})
	steps = append(steps, seqStep{
		label: "cache prime",
		fn:    "is_subagent_context",
		args: map[string]any{"ctx": map[string]any{
			"env":       map[string]string{"CAVE_TOOLS_FORCE_FRESH": "1"},
			"client_id": "cached",
		}},
		goFn: func() any {
			return compression.IsSubagentContext(goEnvContext(map[string]string{"CAVE_TOOLS_FORCE_FRESH": "1"}, "cached"))
		},
	})
	steps = append(steps, seqStep{
		label: "cache hit",
		fn:    "is_subagent_context",
		args: map[string]any{"ctx": map[string]any{
			"env":       map[string]string{},
			"client_id": "cached",
		}},
		goFn: func() any {
			return compression.IsSubagentContext(goEnvContext(map[string]string{}, "cached"))
		},
	})
	runParitySeq(t, pe.env, steps)
}

func TestFileCacheDedupParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	compression.ResetSubagentContextCache()
	compression.ResetCache(ctx)
	compression.ResetStats(ctx)

	dir := t.TempDir()
	sample := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(sample, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		path := filepath.Join(dir, "f"+string(rune('0'+i))+".txt")
		if err := os.WriteFile(path, []byte("content-"+string(rune('0'+i))), 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
	}
	ranged := filepath.Join(dir, "ranges.ts")
	if err := os.WriteFile(ranged, []byte("export function alpha() {\n  return 1;\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstKey := "full:1:2"

	steps := []seqStep{}
	add := func(label, fn string, args map[string]any, goFn func() any) {
		steps = append(steps, seqStep{label: label, fn: fn, args: args, goFn: goFn})
	}

	add("reset cache", "reset_cache", nil, func() any {
		compression.ResetCache(ctx)
		return nil
	})
	add("update sample", "update_file_cache", map[string]any{
		"file_path": sample, "session_id": "sess", "update": map[string]any{},
	}, func() any {
		compression.UpdateFileCache(ctx, sample, "sess", compression.FileCacheUpdate{})
		return nil
	})
	add("same session stubs", "is_file_unchanged", map[string]any{
		"file_path": sample, "session_id": "sess", "delivery_key": compression.DefaultDeliveryKey,
	}, func() any {
		return compression.IsFileUnchanged(ctx, sample, "sess", compression.DefaultDeliveryKey)
	})
	add("subagent never stubs", "is_file_unchanged", map[string]any{
		"ctx":       map[string]any{"client_id": "test", "env": map[string]string{"CAVE_TOOLS_FORCE_FRESH": "1"}},
		"file_path": sample, "session_id": "sess", "delivery_key": compression.DefaultDeliveryKey,
	}, func() any {
		return compression.IsFileUnchanged(goEnvContext(map[string]string{"CAVE_TOOLS_FORCE_FRESH": "1"}, "test"), sample, "sess", compression.DefaultDeliveryKey)
	})
	add("reset cache 2", "reset_cache", nil, func() any {
		compression.ResetCache(ctx)
		return nil
	})
	for _, session := range []string{"s1", "s2"} {
		for _, path := range files {
			s := session
			p := path
			add("update "+s+" "+p, "update_file_cache", map[string]any{
				"file_path": p, "session_id": s, "update": map[string]any{},
			}, func() any {
				compression.UpdateFileCache(ctx, p, s, compression.FileCacheUpdate{})
				return nil
			})
		}
	}
	add("cache stats tracked", "get_cache_stats", nil, func() any {
		return compression.GetCacheStats(ctx)
	})
	add("build stats normalized", "build_stats_normalized", nil, func() any {
		stats := compression.BuildStats(ctx, nil)
		stats.Pid = 0
		stats.SessionStart = 0
		stats.UpdatedAt = 0
		return stats
	})
	add("reset cache 3", "reset_cache", nil, func() any {
		compression.ResetCache(ctx)
		return nil
	})
	add("update ranged key 1", "update_file_cache", map[string]any{
		"file_path": ranged, "session_id": "range-session",
		"update": map[string]any{"delivery_key": firstKey},
	}, func() any {
		compression.UpdateFileCache(ctx, ranged, "range-session", compression.FileCacheUpdate{DeliveryKey: &firstKey})
		return nil
	})
	add("first key stubs", "is_file_unchanged", map[string]any{
		"file_path": ranged, "session_id": "range-session", "delivery_key": firstKey,
	}, func() any {
		return compression.IsFileUnchanged(ctx, ranged, "range-session", firstKey)
	})
	add("new key fresh", "is_file_unchanged", map[string]any{
		"file_path": ranged, "session_id": "range-session", "delivery_key": "full:3:0",
	}, func() any {
		return compression.IsFileUnchanged(ctx, ranged, "range-session", "full:3:0")
	})
	add("update ranged key 2", "update_file_cache", map[string]any{
		"file_path": ranged, "session_id": "range-session",
		"update": map[string]any{"delivery_key": "full:3:0"},
	}, func() any {
		compression.UpdateFileCache(ctx, ranged, "range-session", compression.FileCacheUpdate{DeliveryKey: stringPtr("full:3:0")})
		return nil
	})
	add("second key stubs", "is_file_unchanged", map[string]any{
		"file_path": ranged, "session_id": "range-session", "delivery_key": "full:3:0",
	}, func() any {
		return compression.IsFileUnchanged(ctx, ranged, "range-session", "full:3:0")
	})
	add("read stub #2", "read_stub_for", map[string]any{
		"file_path": ranged, "session_id": "range-session",
	}, func() any {
		return compression.ReadStubFor(ranged, "range-session")
	})
	add("has cache entry", "has_cache_entry", map[string]any{
		"file_path": ranged, "session_id": "range-session",
	}, func() any {
		return compression.HasCacheEntry(ranged, "range-session")
	})
	add("has delivered", "has_delivered_since_last_edit", map[string]any{
		"file_path": ranged, "session_id": "range-session", "delivery_key": "full:3:0",
	}, func() any {
		return compression.HasDeliveredSinceLastEdit(ranged, "range-session", "full:3:0")
	})
	add("mark full delivered", "mark_full_delivered", map[string]any{
		"file_path": ranged, "session_id": "range-session",
	}, func() any {
		compression.MarkFullDelivered(ranged, "range-session")
		return nil
	})
	add("default key stubs", "is_file_unchanged", map[string]any{
		"file_path": ranged, "session_id": "range-session", "delivery_key": compression.DefaultDeliveryKey,
	}, func() any {
		return compression.IsFileUnchanged(ctx, ranged, "range-session", compression.DefaultDeliveryKey)
	})
	add("invalidate", "invalidate_file_cache", map[string]any{
		"file_path": ranged,
	}, func() any {
		compression.InvalidateFileCache(ctx, ranged)
		return nil
	})
	add("invalidated fresh", "is_file_unchanged", map[string]any{
		"file_path": ranged, "session_id": "range-session", "delivery_key": compression.DefaultDeliveryKey,
	}, func() any {
		return compression.IsFileUnchanged(ctx, ranged, "range-session", compression.DefaultDeliveryKey)
	})
	add("default session stub", "read_stub_for", map[string]any{
		"file_path": ranged, "session_id": compression.DefaultSession,
	}, func() any {
		return compression.ReadStubFor(ranged, compression.DefaultSession)
	})

	runParitySeq(t, pe.env, steps)
}

func stringPtr(s string) *string { return &s }

func TestBounceTrackingParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	steps := []seqStep{}
	add := func(label, fn string, args map[string]any, goFn func() any) {
		steps = append(steps, seqStep{label: label, fn: fn, args: args, goFn: goFn})
	}
	add("reset stats", "reset_stats", nil, func() any {
		compression.ResetStats(ctx)
		return nil
	})
	for _, r := range []struct {
		path  string
		comp  bool
		chars int64
	}{
		{"src/a.rs", true, 50},
		{"src/a.rs", false, 500},
	} {
		path, comp, chars := r.path, r.comp, r.chars
		add("record "+path, "record_read", map[string]any{
			"file_path": path, "was_compressed": comp, "chars_sent": chars,
		}, func() any {
			compression.RecordRead(ctx, path, comp, chars)
			return nil
		})
	}
	add("bounce stats 1", "get_bounce_stats", nil, func() any {
		return compression.GetBounceStats(ctx)
	})
	add("record b.rs compressed", "record_read", map[string]any{
		"file_path": "src/b.rs", "was_compressed": true, "chars_sent": 30,
	}, func() any {
		compression.RecordRead(ctx, "src/b.rs", true, 30)
		return nil
	})
	add("record b.rs uncompressed", "record_read", map[string]any{
		"file_path": "src/b.rs", "was_compressed": false, "chars_sent": 400,
	}, func() any {
		compression.RecordRead(ctx, "src/b.rs", false, 400)
		return nil
	})
	add("bounce stats 2", "get_bounce_stats", nil, func() any {
		return compression.GetBounceStats(ctx)
	})
	add("force full extension", "should_force_full", map[string]any{
		"file_path": "src/c.rs",
	}, func() any {
		return compression.ShouldForceFull(ctx, "src/c.rs")
	})
	add("record edit", "record_edit", map[string]any{
		"file_path": "src/edited.rs",
	}, func() any {
		compression.RecordEdit(ctx, "src/edited.rs")
		return nil
	})
	add("force full edit", "should_force_full", map[string]any{
		"file_path": "src/edited.rs",
	}, func() any {
		return compression.ShouldForceFull(ctx, "src/edited.rs")
	})
	add("record range echo", "record_range_echo_saved", map[string]any{
		"chars": 100,
	}, func() any {
		compression.RecordRangeEchoSaved(ctx, 100)
		return nil
	})
	add("range stats", "get_range_edit_stats", nil, func() any {
		return compression.GetRangeEditStats(ctx)
	})
	add("reset stats 2", "reset_stats", nil, func() any {
		compression.ResetStats(ctx)
		return nil
	})
	add("range stats cleared", "get_range_edit_stats", nil, func() any {
		return compression.GetRangeEditStats(ctx)
	})
	add("bounce stats cleared", "get_bounce_stats", nil, func() any {
		return compression.GetBounceStats(ctx)
	})
	for _, kind := range []compression.DedupDiagnosticKind{compression.DedupColdFirst, compression.DedupForcedBypassed, compression.DedupRepeatedMiss, compression.DedupHit} {
		k := kind
		add("dedup diag "+string(k), "record_dedup_diagnostic", map[string]any{"kind": string(k)}, func() any {
			compression.RecordDedupDiagnostic(ctx, k)
			return nil
		})
	}
	add("dedup diagnostics", "get_dedup_diagnostics", nil, func() any {
		return compression.GetDedupDiagnostics(ctx)
	})
	add("dedup diag unknown", "record_dedup_diagnostic", map[string]any{"kind": "unknownKind"}, func() any {
		compression.RecordDedupDiagnostic(ctx, compression.DedupDiagnosticKind("unknownKind"))
		return nil
	})
	add("dedup diagnostics after unknown", "get_dedup_diagnostics", nil, func() any {
		return compression.GetDedupDiagnostics(ctx)
	})
	runParitySeq(t, pe.env, steps)
}

func TestBuildStatsClientBucketBouncesParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	clearGoDB(t)
	const pid = 777
	clientCtx := goClientContext(pid)
	probeClient := map[string]any{"client_pid": pid, "client_id": "client"}
	findGoBounces := func() storage.BounceSummary {
		for _, row := range compression.ListSessionStats(true) {
			if row.Pid == pid {
				return row.Bounces
			}
		}
		return storage.BounceSummary{}
	}
	steps := []seqStep{
		{label: "reset client stats", fn: "reset_stats", args: map[string]any{"ctx": probeClient}, goFn: func() any {
			compression.ResetStats(clientCtx)
			return nil
		}},
		{label: "read compressed", fn: "record_read", args: map[string]any{
			"ctx": probeClient, "file_path": "/tmp/pb14.ts", "was_compressed": true, "chars_sent": 100,
		}, goFn: func() any {
			compression.RecordRead(clientCtx, "/tmp/pb14.ts", true, 100)
			return nil
		}},
		{label: "read uncompressed", fn: "record_read", args: map[string]any{
			"ctx": probeClient, "file_path": "/tmp/pb14.ts", "was_compressed": false, "chars_sent": 500,
		}, goFn: func() any {
			compression.RecordRead(clientCtx, "/tmp/pb14.ts", false, 500)
			return nil
		}},
		{label: "release client", fn: "release_client_stats", args: map[string]any{
			"pid": pid, "background": true,
		}, goFn: func() any {
			compression.ReleaseClientStats(context.Background(), pid)
			return nil
		}},
		{label: "client bounces row", fn: "session_bounces", args: map[string]any{"pid": pid}, goFn: func() any {
			return findGoBounces()
		}},
	}
	runParitySeq(t, pe.env, steps)
}

func TestBudgetEntriesJSEntryOrderParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	steps := []seqStep{}
	for _, name := range []string{"2", "10", "1", "zzz", "aaa", "0", "4294967294", "4294967295", "00", "01", "-1", "1.0"} {
		n := name
		steps = append(steps, seqStep{
			label: "set budget " + n,
			fn:    "set_budget",
			args: map[string]any{
				"tool": n, "max_lines": 3, "head_lines": 1, "tail_lines": 1, "max_chars": 1.5,
			},
			goFn: func() any {
				compression.SetBudget(ctx, n, 3, 1, 1, numberPtr(1.5))
				return nil
			},
		})
	}
	steps = append(steps, seqStep{
		label: "all budgets map",
		fn:    "get_all_budgets",
		goFn: func() any {
			return compression.GetAllBudgets()
		},
	})
	steps = append(steps, seqStep{
		label: "entries order",
		fn:    "get_all_budget_entries",
		goFn: func() any {
			entries := compression.GetAllBudgetEntries()
			out := make([]map[string]any, 0, len(entries))
			for _, e := range entries {
				out = append(out, map[string]any{"name": e.Name, "budget": e.Budget})
			}
			return out
		},
	})
	steps = append(steps, seqStep{
		label: "budget 1 fractional",
		fn:    "get_budget",
		args:  map[string]any{"tool": "1"},
		goFn: func() any {
			return compression.GetBudget("1")
		},
	})
	runParitySeq(t, pe.env, steps)
}

func TestResetStatsKeepsBudgetsClearsBounceOrderParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	steps := []seqStep{
		{label: "reset stats", fn: "reset_stats", goFn: func() any {
			compression.ResetStats(ctx)
			return nil
		}},
		{label: "set reset-probe", fn: "set_budget", args: map[string]any{
			"tool": "reset-probe", "max_lines": 7.5, "head_lines": 2, "tail_lines": 2, "max_chars": 9.5,
		}, goFn: func() any {
			compression.SetBudget(ctx, "reset-probe", 7.5, 2, 2, numberPtr(9.5))
			return nil
		}},
	}
	for _, r := range []struct {
		path  string
		comp  bool
		chars int64
	}{
		{"x.zzz", true, 10}, {"x.zzz", false, 20},
		{"x.aaa", true, 10}, {"x.aaa", false, 20},
	} {
		path, comp, chars := r.path, r.comp, r.chars
		steps = append(steps, seqStep{
			label: "read " + path, fn: "record_read", args: map[string]any{
				"file_path": path, "was_compressed": comp, "chars_sent": chars,
			}, goFn: func() any {
				compression.RecordRead(ctx, path, comp, chars)
				return nil
			},
		})
	}
	steps = append(steps,
		seqStep{label: "bounce view before", fn: "get_bounce_stats_view", goFn: func() any {
			v := compression.GetBounceStatsView(ctx)
			order := v.Order
			if order == nil {
				order = []string{}
			}
			return map[string]any{"summary": v.Summary, "order": order}
		}},
		seqStep{label: "reset stats", fn: "reset_stats", goFn: func() any {
			compression.ResetStats(ctx)
			return nil
		}},
		seqStep{label: "bounce view after", fn: "get_bounce_stats_view", goFn: func() any {
			v := compression.GetBounceStatsView(ctx)
			order := v.Order
			if order == nil {
				order = []string{}
			}
			return map[string]any{"summary": v.Summary, "order": order}
		}},
		seqStep{label: "budget kept", fn: "get_budget", args: map[string]any{"tool": "reset-probe"}, goFn: func() any {
			return compression.GetBudget("reset-probe")
		}},
	)
	runParitySeq(t, pe.env, steps)
}

func TestBudgetDefaultsAndCharCapsParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	// Ensure the Go process starts this test on the default budgets (a prior
	// test may have left other tool names in the map).
	compression.SetBudget(ctx, "bash", 50, 15, 35, numberPtr(6000))
	compression.SetBudget(ctx, "grep", 60, 30, 30, numberPtr(6000))
	compression.SetBudget(ctx, "web", 120, 60, 60, numberPtr(8000))
	compression.SetBudget(ctx, "read", 200, 100, 100, nil)
	compression.SetBudget(ctx, "find", 120, 60, 60, nil)
	compression.SetBudget(ctx, "ls", 60, 30, 30, nil)

	longLines := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		longLines = append(longLines, "L"+pad2(i)+" "+strings.Repeat("x", 396))
	}
	longJoined := strings.Join(longLines, "\n")
	giant := strings.Repeat("A", 1000) + strings.Repeat("B", 20000) + strings.Repeat("C", 1000)
	midLines := []string{strings.Repeat("h", 3000)}
	for i := 0; i < 10; i++ {
		midLines = append(midLines, "t"+pad2(i)+" "+strings.Repeat("y", 600))
	}
	mid := strings.Join(midLines, "\n")
	webText := make([]string, 0, 100)
	for i := 0; i < 100; i++ {
		webText = append(webText, "web row "+itoa(i))
	}
	webJoined := strings.Join(webText, "\n")

	steps := []seqStep{}
	add := func(label, fn string, args map[string]any, goFn func() any) {
		steps = append(steps, seqStep{label: label, fn: fn, args: args, goFn: goFn})
	}
	add("reset stats", "reset_stats", nil, func() any {
		compression.ResetStats(ctx)
		return nil
	})
	for _, tool := range []string{"bash", "read", "grep", "web", "find", "ls", "no-such-tool"} {
		toolName := tool
		add("default budget "+toolName, "get_budget", map[string]any{"tool": toolName}, func() any {
			return compression.GetBudget(toolName)
		})
	}
	add("long lines apply", "apply_budget", map[string]any{"text": longJoined, "tool": "bash"}, func() any {
		return compression.ApplyBudget(ctx, longJoined, "bash")
	})
	add("giant apply", "apply_budget", map[string]any{"text": giant, "tool": "bash"}, func() any {
		return compression.ApplyBudget(ctx, giant, "bash")
	})
	add("mid truncate chars", "truncate_chars", map[string]any{"cases": []map[string]any{
		{"text": mid, "max_chars": 6000, "head_lines": 15, "tail_lines": 35},
	}}, func() any {
		return []string{compression.TruncateChars(mid, 6000, 15, 35)}
	})
	add("web fit", "apply_budget", map[string]any{"text": webJoined, "tool": "web"}, func() any {
		return compression.ApplyBudget(ctx, webJoined, "web")
	})
	add("bash truncates", "apply_budget", map[string]any{"text": webJoined, "tool": "bash"}, func() any {
		return compression.ApplyBudget(ctx, webJoined, "bash")
	})
	add("set web 100", "set_budget", map[string]any{
		"tool": "web", "max_lines": 120, "head_lines": 60, "tail_lines": 60, "max_chars": 100,
	}, func() any {
		compression.SetBudget(ctx, "web", 120, 60, 60, numberPtr(100))
		return nil
	})
	add("web budget 100", "get_budget", map[string]any{"tool": "web"}, func() any {
		return compression.GetBudget("web")
	})
	add("set web 0", "set_budget", map[string]any{
		"tool": "web", "max_lines": 120, "head_lines": 60, "tail_lines": 60, "max_chars": 0,
	}, func() any {
		compression.SetBudget(ctx, "web", 120, 60, 60, numberPtr(0))
		return nil
	})
	add("web budget 0", "get_budget", map[string]any{"tool": "web"}, func() any {
		return compression.GetBudget("web")
	})
	add("set web 8000", "set_budget", map[string]any{
		"tool": "web", "max_lines": 120, "head_lines": 60, "tail_lines": 60, "max_chars": 8000,
	}, func() any {
		compression.SetBudget(ctx, "web", 120, 60, 60, numberPtr(8000))
		return nil
	})
	add("tight grep", "set_budget", map[string]any{
		"tool": "grep", "max_lines": 5, "head_lines": 2, "tail_lines": 2, "max_chars": nil,
	}, func() any {
		compression.SetBudget(ctx, "grep", 5, 2, 2, nil)
		return nil
	})
	add("tight grep apply", "apply_budget", map[string]any{"text": "a\nb\nc\nd\ne\nf\ng\n", "tool": "grep"}, func() any {
		return compression.ApplyBudget(ctx, "a\nb\nc\nd\ne\nf\ng\n", "grep")
	})
	add("savings after applies", "get_savings_stats", nil, func() any {
		return compression.GetSavingsStats(ctx)
	})
	runParitySeq(t, pe.env, steps)
}

func TestRewriteCommandWithRtkParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	fakeDir := t.TempDir()
	writeFakeRtk(t, fakeDir)
	oldPath := os.Getenv("PATH")
	newPath := fakeDir + ":" + oldPath
	probeEnv := withEnv(pe.env, "PATH", newPath)
	t.Setenv("PATH", newPath)
	compression.ResetStats(ctx)
	compression.ResetRTKAvailabilityCache()

	rtkCtx := func(flags map[string]string) map[string]any {
		env := map[string]any{"PATH": newPath}
		for k, v := range flags {
			env[k] = v
		}
		return map[string]any{"client_id": "test", "env": env}
	}
	clearEnv := func(keys ...string) {
		for _, k := range keys {
			_ = os.Unsetenv(k)
		}
	}

	steps := []seqStep{}
	add := func(label, fn string, args map[string]any, goFn func() any) {
		steps = append(steps, seqStep{label: label, fn: fn, args: args, goFn: goFn})
	}
	add("reset rtk cache", "reset_rtk_availability_cache", nil, func() any {
		compression.ResetRTKAvailabilityCache()
		return nil
	})
	add("double wrap stripped", "rewrite_command_with_rtk", map[string]any{
		"ctx": rtkCtx(nil), "command": "rtk echo doublewrap", "incoming_already_wrapped": false,
	}, func() any {
		clearEnv("FAKE_RTK_IDENTICAL", "FAKE_RTK_EMPTY", "FAKE_RTK_SLEEP_MS", "FAKE_RTK_SIGNAL")
		return compression.RewriteCommandWithRtk(ctx, "rtk echo doublewrap", false)
	})
	add("stats after double wrap", "get_rtk_stats", nil, func() any {
		return compression.GetRtkStats(ctx)
	})
	add("plain rewritten", "rewrite_command_with_rtk", map[string]any{
		"ctx": rtkCtx(nil), "command": "echo doublewrap", "incoming_already_wrapped": false,
	}, func() any {
		clearEnv("FAKE_RTK_IDENTICAL", "FAKE_RTK_EMPTY", "FAKE_RTK_SLEEP_MS", "FAKE_RTK_SIGNAL")
		return compression.RewriteCommandWithRtk(ctx, "echo doublewrap", false)
	})
	add("stats after plain", "get_rtk_stats", nil, func() any {
		return compression.GetRtkStats(ctx)
	})
	add("identical rewritten", "rewrite_command_with_rtk", map[string]any{
		"ctx": rtkCtx(map[string]string{"FAKE_RTK_IDENTICAL": "1"}), "command": "echo same", "incoming_already_wrapped": false,
	}, func() any {
		clearEnv("FAKE_RTK_EMPTY", "FAKE_RTK_SLEEP_MS", "FAKE_RTK_SIGNAL")
		_ = os.Setenv("FAKE_RTK_IDENTICAL", "1")
		defer clearEnv("FAKE_RTK_IDENTICAL")
		return compression.RewriteCommandWithRtk(ctx, "echo same", false)
	})
	add("stats after identical", "get_rtk_stats", nil, func() any {
		return compression.GetRtkStats(ctx)
	})
	add("empty passthrough", "rewrite_command_with_rtk", map[string]any{
		"ctx": rtkCtx(map[string]string{"FAKE_RTK_EMPTY": "1"}), "command": "weirdcmd --flag", "incoming_already_wrapped": false,
	}, func() any {
		clearEnv("FAKE_RTK_IDENTICAL", "FAKE_RTK_SLEEP_MS", "FAKE_RTK_SIGNAL")
		_ = os.Setenv("FAKE_RTK_EMPTY", "1")
		defer clearEnv("FAKE_RTK_EMPTY")
		return compression.RewriteCommandWithRtk(ctx, "weirdcmd --flag", false)
	})
	add("stats after empty", "get_rtk_stats", nil, func() any {
		return compression.GetRtkStats(ctx)
	})
	add("top after empty", "get_rtk_top_passthrough", nil, func() any {
		return compression.GetRtkTopPassthrough(ctx)
	})
	add("timeout passthrough", "rewrite_command_with_rtk", map[string]any{
		"ctx": rtkCtx(map[string]string{"FAKE_RTK_SLEEP_MS": "1"}), "command": "sleepcmd now", "incoming_already_wrapped": false,
	}, func() any {
		clearEnv("FAKE_RTK_IDENTICAL", "FAKE_RTK_EMPTY", "FAKE_RTK_SIGNAL")
		_ = os.Setenv("FAKE_RTK_SLEEP_MS", "1")
		defer clearEnv("FAKE_RTK_SLEEP_MS")
		return compression.RewriteCommandWithRtk(ctx, "sleepcmd now", false)
	})
	add("stats after timeout", "get_rtk_stats", nil, func() any {
		return compression.GetRtkStats(ctx)
	})
	add("top after timeout", "get_rtk_top_passthrough", nil, func() any {
		return compression.GetRtkTopPassthrough(ctx)
	})
	add("incoming wrapped flag", "rewrite_command_with_rtk", map[string]any{
		"ctx": rtkCtx(nil), "command": "echo prewrapped", "incoming_already_wrapped": true,
	}, func() any {
		clearEnv("FAKE_RTK_IDENTICAL", "FAKE_RTK_EMPTY", "FAKE_RTK_SLEEP_MS", "FAKE_RTK_SIGNAL")
		return compression.RewriteCommandWithRtk(ctx, "echo prewrapped", true)
	})
	add("stats after incoming flag", "get_rtk_stats", nil, func() any {
		return compression.GetRtkStats(ctx)
	})
	add("signal kill partial", "rewrite_command_with_rtk", map[string]any{
		"ctx": rtkCtx(map[string]string{"FAKE_RTK_SIGNAL": "1"}), "command": "echo hi", "incoming_already_wrapped": false,
	}, func() any {
		clearEnv("FAKE_RTK_IDENTICAL", "FAKE_RTK_EMPTY", "FAKE_RTK_SLEEP_MS")
		_ = os.Setenv("FAKE_RTK_SIGNAL", "1")
		defer clearEnv("FAKE_RTK_SIGNAL")
		return compression.RewriteCommandWithRtk(ctx, "echo hi", false)
	})
	add("stats after signal", "get_rtk_stats", nil, func() any {
		return compression.GetRtkStats(ctx)
	})
	runParitySeq(t, probeEnv, steps)
}

func TestGetRtkTopPassthroughLocaleTieBreakParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	fakeDir := t.TempDir()
	writeFakeRtk(t, fakeDir)
	oldPath := os.Getenv("PATH")
	newPath := fakeDir + ":" + oldPath
	probeEnv := withEnv(pe.env, "PATH", newPath)
	t.Setenv("PATH", newPath)
	t.Setenv("FAKE_RTK_EMPTY", "1")
	compression.ResetStats(ctx)
	compression.ResetRTKAvailabilityCache()

	commands := []string{"zebracmd --flag", "Zebracmd --flag", "\u00c4rgermd --flag", "argermd --flag"}
	envMap := map[string]any{"PATH": newPath, "FAKE_RTK_EMPTY": "1"}
	steps := []seqStep{
		{label: "reset stats", fn: "reset_stats", goFn: func() any {
			compression.ResetStats(ctx)
			return nil
		}},
		{label: "reset rtk", fn: "reset_rtk_availability_cache", goFn: func() any {
			compression.ResetRTKAvailabilityCache()
			return nil
		}},
	}
	for _, command := range commands {
		c := command
		steps = append(steps, seqStep{
			label: "rewrite " + c,
			fn:    "rewrite_command_with_rtk",
			args: map[string]any{
				"ctx":                      map[string]any{"client_id": "test", "env": envMap},
				"command":                  c,
				"incoming_already_wrapped": false,
			},
			goFn: func() any {
				return compression.RewriteCommandWithRtk(ctx, c, false)
			},
		})
	}
	steps = append(steps, seqStep{
		label: "top passthrough locale order",
		fn:    "get_rtk_top_passthrough",
		goFn: func() any {
			return compression.GetRtkTopPassthrough(ctx)
		},
	})
	runParitySeq(t, probeEnv, steps)
}

func TestPruneDeadSessionsParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	time.Sleep(100 * time.Millisecond)
	clearGoDB(t)
	deadPID := int64(99999999)

	steps := []seqStep{
		{label: "seed dead", fn: "upsert_session", args: map[string]any{"pid": deadPID, "session_start": 1000, "updated_at": 2000}, goFn: func() any {
			if err := storage.UpsertSessionStats(storage.PersistedStats{Pid: deadPID, SessionStart: 1000, UpdatedAt: 2000}); err != nil {
				t.Fatal(err)
			}
			return true
		}},
		{label: "seed live", fn: "upsert_session", args: map[string]any{"pid": 1, "session_start": 1000, "updated_at": 2000}, goFn: func() any {
			if err := storage.UpsertSessionStats(storage.PersistedStats{Pid: 1, SessionStart: 1000, UpdatedAt: 2000}); err != nil {
				t.Fatal(err)
			}
			return true
		}},
		{label: "seed self", fn: "upsert_session", args: map[string]any{"self_pid": true, "session_start": 1000, "updated_at": 2000}, goFn: func() any {
			if err := storage.UpsertSessionStats(storage.PersistedStats{Pid: int64(os.Getpid()), SessionStart: 1000, UpdatedAt: 2000}); err != nil {
				t.Fatal(err)
			}
			return true
		}},
		{label: "prune", fn: "prune_dead_sessions", goFn: func() any {
			return compression.PruneDeadSessions()
		}},
		{label: "dead ended", fn: "session_ended", args: map[string]any{"pid": deadPID}, goFn: func() any {
			for _, row := range compression.ListSessionStats(true) {
				if row.Pid == deadPID {
					return row.EndedAt != nil
				}
			}
			return false
		}},
		{label: "live not ended", fn: "session_ended", args: map[string]any{"pid": 1}, goFn: func() any {
			for _, row := range compression.ListSessionStats(true) {
				if row.Pid == 1 {
					return row.EndedAt != nil
				}
			}
			return false
		}},
		{label: "self not ended", fn: "session_ended", args: map[string]any{"self_pid": true}, goFn: func() any {
			for _, row := range compression.ListSessionStats(true) {
				if row.Pid == int64(os.Getpid()) {
					return row.EndedAt != nil
				}
			}
			return false
		}},
	}
	runParitySeq(t, pe.env, steps)
}

func TestFlushStatsAndLifetimeParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	time.Sleep(100 * time.Millisecond)
	clearGoDB(t)
	ctx := context.Background()
	compression.SetBudget(ctx, "grep", 60, 30, 30, numberPtr(6000))
	steps := []seqStep{}
	add := func(label, fn string, args map[string]any, goFn func() any) {
		steps = append(steps, seqStep{label: label, fn: fn, args: args, goFn: goFn})
	}
	add("reset stats", "reset_stats", nil, func() any {
		compression.ResetStats(ctx)
		return nil
	})
	add("record read", "record_read", map[string]any{
		"file_path": "src/a.ts", "was_compressed": true, "chars_sent": 50,
	}, func() any {
		compression.RecordRead(ctx, "src/a.ts", true, 50)
		return nil
	})
	add("apply", "apply_budget", map[string]any{
		"text": "a\nb\nc\nd\ne\nf\ng\n", "tool": "grep",
	}, func() any {
		return compression.ApplyBudget(ctx, "a\nb\nc\nd\ne\nf\ng\n", "grep")
	})
	add("flush", "flush_stats", nil, func() any {
		compression.FlushStats()
		return nil
	})
	add("persisted local", "local_persisted_stats", nil, func() any {
		all := compression.ListSessionStats(true)
		my := int64(os.Getpid())
		var found storage.PersistedStats
		for _, row := range all {
			if row.Pid == my {
				found = row.PersistedStats
				break
			}
		}
		return map[string]any{
			"cache":   found.Cache,
			"savings": found.Savings,
			"rtk":     found.Rtk,
			"bounces": found.Bounces,
		}
	})
	add("lifetime", "get_lifetime_stats", nil, func() any {
		return compression.GetLifetimeStats()
	})
	runParitySeq(t, pe.env, steps)
}

func pad2(n int) string {
	if n < 10 {
		return "0" + itoa(n)
	}
	return itoa(n)
}

// keep imports used when tests are edited
var _ = []any{fmt.Sprintf, math.Inf, regexp.MustCompile, sort.Strings}
