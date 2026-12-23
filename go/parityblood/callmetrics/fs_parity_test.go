//go:build parityblood

package callmetrics

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func replaceRootInMap(v any, root string) any {
	switch x := v.(type) {
	case string:
		return strings.ReplaceAll(x, "$ROOT", root)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = replaceRootInMap(val, root)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = replaceRootInMap(val, root)
		}
		return out
	default:
		return v
	}
}

func replaceArgsRoot(args map[string]any, root string) map[string]any {
	return replaceRootInMap(args, root).(map[string]any)
}

// runFsParityScenario applies setup ops to two fresh sandboxes, runs each write/prune call on
// both Go and Blood, and asserts exact directory snapshot equality after every step.
func runFsParityScenario(t *testing.T, name string, setup []fsFixtureOp, steps []map[string]any) {
	t.Helper()
	baseGo := filepath.Join(t.TempDir(), "g")
	baseBlood := filepath.Join(t.TempDir(), "b")
	if err := os.MkdirAll(baseGo, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(baseBlood, 0o700); err != nil {
		t.Fatal(err)
	}
	if len(setup) > 0 {
		applyFsFixture(t, baseGo, setup)
		applyFsFixture(t, baseBlood, setup)
	}
	if sg, sb := snapshotDir(t, baseGo), snapshotDir(t, baseBlood); sg != sb {
		t.Fatalf("%s: initial fixture snapshots differ:\nGo:\n%s\nBlood:\n%s", name, sg, sb)
	}
	for i, step := range steps {
		fn := strFromAny(step["fn"])
		args, _ := step["args"].(map[string]any)
		gArgs := replaceArgsRoot(args, baseGo)
		bArgs := replaceArgsRoot(args, baseBlood)
		if fn == "write_call_metric" {
			gOK := callBool(t, sharedGo, "write_call_metric", gArgs)
			bOK := callBool(t, sharedBlood, "write_call_metric", bArgs)
			if gOK != bOK {
				t.Fatalf("%s step %d write bool Go=%v Blood=%v args=%v", name, i, gOK, bOK, truncJSON(gArgs))
			}
		} else if fn == "prune_old_call_metric_logs" {
			_ = callBool(t, sharedGo, "prune_old_call_metric_logs", gArgs)
			_ = callBool(t, sharedBlood, "prune_old_call_metric_logs", bArgs)
		} else {
			t.Fatalf("unknown step fn %q", fn)
		}
		sg := snapshotDir(t, baseGo)
		sb := snapshotDir(t, baseBlood)
		if sg != sb {
			t.Fatalf("%s step %d (%s) snapshots differ:\n%s", name, i, fn, diffSnapshotsText(sg, sb))
		}
	}
}

func metricInputStep(over map[string]any, env map[string]any) map[string]any {
	in := map[string]any{
		"version": "0.7.0", "host": "unknown", "runtime": "go", "event": "call",
		"ok": true, "ms": 1.25, "tool": "cave__bash",
	}
	for k, v := range over {
		in[k] = v
	}
	in["env"] = env
	return map[string]any{"fn": "write_call_metric", "args": in}
}

func validLineJSONForDate(t *testing.T, dateStr string, extra map[string]any) string {
	t.Helper()
	// Compute unix ms at UTC midnight for dateStr via time.Parse.
	tm, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		t.Fatalf("bad date %s: %v", dateStr, err)
	}
	m := map[string]any{
		"ts": tm.UnixMilli(), "version": "0.7.0", "host": "unknown", "runtime": "go",
		"event": "call", "ok": true, "ms": 1.5, "tool": "cave__bash",
	}
	for k, v := range extra {
		m[k] = v
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

func TestParityFsWriteSafetyModesAndEnv(t *testing.T) {
	nowMs := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixMilli()

	runFsParityScenario(t, "create modes and append", nil, []map[string]any{
		metricInputStep(map[string]any{"now_unix_ms": nowMs, "tool": "mcp__cave-tools__cave__bash_status", "lag_ms": 12.5, "version": "1.2.3", "host": "codex", "event": "notify"}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/nested/a/metrics"}),
		metricInputStep(map[string]any{"now_unix_ms": nowMs, "version": "bad", "host": "evil", "runtime": "evil", "ms": -5, "tool": "secret"}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/nested/a/metrics"}),
	})

	// Disabled never creates dir.
	runFsParityScenario(t, "disabled metrics", nil, []map[string]any{
		metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/off-m", "CAVE_TOOLS_METRICS": "off"}),
		metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/off-m2", "CAVE_TOOLS_METRICS": " \tOFF\u00a0"}),
		metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/off-m3", "CAVE_TOOLS_METRICS": "\uFEFFoff"}),
	})

	// Pre-existing modes preserved (dir 0755, file 0644).
	runFsParityScenario(t, "existing modes preserved",
		[]fsFixtureOp{
			{Op: "mkdir", Path: "m", Mode: 0o755},
			{Op: "write", Path: "m/" + "2026-01-02.jsonl", Content: []byte(""), Mode: 0o644},
		},
		[]map[string]any{
			metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m"}),
		})

	// Data dir and HOME fallback.
	runFsParityScenario(t, "data dir fallback", nil, []map[string]any{
		metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "$ROOT/mydata", "HOME": "$ROOT/myhome"}),
	})
	runFsParityScenario(t, "home fallback", nil, []map[string]any{
		metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "", "HOME": "$ROOT/homepath"}),
	})
	runFsParityScenario(t, "no dir available", nil, []map[string]any{
		metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "", "CAVE_TOOLS_DATA_DIR": "", "HOME": ""}),
	})

	// Symlinked metrics folder refused; symlinked target untouched.
	runFsParityScenario(t, "folder symlink refused",
		[]fsFixtureOp{
			{Op: "mkdir", Path: "real-target", Mode: 0o700},
			{Op: "write", Path: "real-target/keep.txt", Content: []byte("keep"), Mode: 0o600},
			{Op: "symlink", Path: "m-link", Target: "$ROOT/real-target"},
		},
		[]map[string]any{
			metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m-link"}),
		})

	// Dangling symlink at metrics folder refused (target NOT created by MkdirAll).
	runFsParityScenario(t, "dangling folder symlink refused",
		[]fsFixtureOp{
			{Op: "symlink", Path: "m-dangling", Target: "$ROOT/does-not-exist-target"},
		},
		[]map[string]any{
			metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m-dangling"}),
		})

	// Metrics dir path is an existing regular file.
	runFsParityScenario(t, "metrics dir is file",
		[]fsFixtureOp{{Op: "write", Path: "mfile", Content: []byte("abc"), Mode: 0o600}},
		[]map[string]any{
			metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/mfile"}),
		})

	// Parent component symlink allowed (only final metrics folder checked by Lstat in Go).
	runFsParityScenario(t, "parent symlink allowed",
		[]fsFixtureOp{
			{Op: "mkdir", Path: "real-parent", Mode: 0o700},
			{Op: "symlink", Path: "plink", Target: "$ROOT/real-parent"},
		},
		[]map[string]any{
			metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/plink/subm"}),
		})

	// Final .jsonl pre-planted symlink to victim (outside and inside root), dangling symlink, directory, FIFO.
	oldDay := nowMs - 40*86400*1000
	oldName := time.UnixMilli(oldDay).UTC().Format("2006-01-02") + ".jsonl"
	oldValid := validLineJSONForDate(t, time.UnixMilli(oldDay).UTC().Format("2006-01-02"), nil)
	runFsParityScenario(t, "file symlinks and nonregular refused",
		[]fsFixtureOp{
			{Op: "mkdir", Path: "m", Mode: 0o700},
			{Op: "write", Path: "victim.txt", Content: []byte("victim\n"), Mode: 0o600},
			{Op: "symlink", Path: "m/" + todayNamePlaceholder(nowMs), Target: "$ROOT/victim.txt"},
			{Op: "write", Path: "m/" + oldName, Content: []byte(oldValid), Mode: 0o600},
		},
		[]map[string]any{
			metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m"}),
		})

	// Dangling symlink at today file.
	runFsParityScenario(t, "dangling today symlink refused",
		[]fsFixtureOp{
			{Op: "mkdir", Path: "m", Mode: 0o700},
			{Op: "symlink", Path: "m/2026-01-02.jsonl", Target: "$ROOT/new-target-outside"},
		},
		[]map[string]any{
			metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m"}),
		})

	// In-root relative symlink at today file refused (even though target inside metrics dir).
	runFsParityScenario(t, "in-root file symlink refused",
		[]fsFixtureOp{
			{Op: "mkdir", Path: "m", Mode: 0o700},
			{Op: "write", Path: "m/other.jsonl", Content: []byte("other\n"), Mode: 0o600},
			{Op: "symlink", Path: "m/2026-01-02.jsonl", Target: "other.jsonl"},
		},
		[]map[string]any{
			metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m"}),
		})

	// Directory at today filename.
	runFsParityScenario(t, "today is directory",
		[]fsFixtureOp{{Op: "mkdir", Path: "m/2026-01-02.jsonl", Mode: 0o700}},
		[]map[string]any{
			metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m"}),
		})

	// FIFO at today filename -> non-regular Lstat refusal, never blocks open.
	runFsParityScenario(t, "today is FIFO",
		[]fsFixtureOp{{Op: "mkdir", Path: "m", Mode: 0o700}, {Op: "fifo", Path: "m/2026-01-02.jsonl", Mode: 0o600}},
		[]map[string]any{
			metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m"}),
		})
}

func todayNamePlaceholder(nowMs int64) string {
	return time.UnixMilli(nowMs).UTC().Format("2006-01-02") + ".jsonl"
}

func TestParityRetentionAndPruning(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	nowMs := now.UnixMilli()
	todayStr := now.Format("2006-01-02")
	cutoffDate := now.AddDate(0, 0, -30).Format("2006-01-02") // exactly 30 days before -> KEPT

	var files map[string]string
	files = map[string]string{
		now.AddDate(0, 0, -31).Format("2006-01-02") + ".jsonl": validLineJSONForDate(t, now.AddDate(0, 0, -31).Format("2006-01-02"), nil),
		now.AddDate(0, 0, -32).Format("2006-01-02") + ".jsonl": "not-json\n",
		now.AddDate(0, 0, -33).Format("2006-01-02") + ".jsonl": validLineJSONForDate(t, todayStr, nil),
		now.AddDate(0, 0, -1).Format("2006-01-02") + ".jsonl":  validLineJSONForDate(t, now.AddDate(0, 0, -1).Format("2006-01-02"), nil),
		cutoffDate + ".jsonl":  validLineJSONForDate(t, cutoffDate, nil),
		"keep.txt":             "keep\n",
		"2026-1-02.jsonl":      validLineJSONForDate(t, todayStr, nil),
		"2026-01-02.jsonl.bak": validLineJSONForDate(t, todayStr, nil),
		"2001-13-01.jsonl":     "x\n",
		"2001-02-30.jsonl":     "x\n",
		"2001-00-10.jsonl":     "x\n",
		"2001-01-00.jsonl":     "x\n",
		"+000-01-01.jsonl":     "x\n",
		"2001-01-01.JSONL":     "x\n",
		"2001-01-01.jsonl ":    "x\n",
	}
	// Old valid dated files that must be pruned, testing first-line validation rules.
	mkValidPadded := func(dateStr string, totalBeforeNL int) string {
		s := validLineJSONForDate(t, dateStr, nil)
		s = strings.TrimSuffix(s, "\n")
		if len(s) < totalBeforeNL {
			s += strings.Repeat(" ", totalBeforeNL-len(s))
		}
		return s
	}

	// Build scenario 1: pruning on create.
	var ops []fsFixtureOp
	ops = append(ops, fsFixtureOp{Op: "mkdir", Path: "m", Mode: 0o755})
	for name, content := range files {
		ops = append(ops, fsFixtureOp{Op: "write", Path: "m/" + name, Content: []byte(content), Mode: 0o600})
	}
	// 8192 boundary cases on old dates:
	// dA: valid JSON padded to exactly 8192 bytes before '\n' -> first line len 8192 + newline -> PRUNED.
	dA := now.AddDate(0, 0, -40).Format("2006-01-02")
	// dB: exactly 8192 bytes without newline in 8193 bytes -> too long -> KEPT.
	dB := now.AddDate(0, 0, -41).Format("2006-01-02")
	// dC: 8191 bytes + '\n' -> idx=8191 found -> PRUNED.
	dC := now.AddDate(0, 0, -42).Format("2006-01-02")
	// dD: file total size exactly 8192 with no newline (valid JSON + trailing spaces) -> PRUNED.
	dD := now.AddDate(0, 0, -43).Format("2006-01-02")
	// dE: empty first line "\n{valid}" -> first line empty -> KEPT.
	dE := now.AddDate(0, 0, -44).Format("2006-01-02")
	// dF: valid first line + garbage second line -> PRUNED.
	dF := now.AddDate(0, 0, -45).Format("2006-01-02")
	// dG: valid line with float ts notation and version 1..2.3, -0 ms -> PRUNED.
	dG := now.AddDate(0, 0, -46).Format("2006-01-02")
	// dH: year 0 leap date 0000-02-29 with matching ts -> PRUNED.

	ops = append(ops,
		fsFixtureOp{Op: "write", Path: "m/" + dA + ".jsonl", Content: []byte(mkValidPadded(dA, 8192) + "\n"), Mode: 0o600},
		fsFixtureOp{Op: "write", Path: "m/" + dB + ".jsonl", Content: []byte(mkValidPadded(dB, 8193) + "\n"), Mode: 0o600},
		fsFixtureOp{Op: "write", Path: "m/" + dC + ".jsonl", Content: []byte(mkValidPadded(dC, 8191) + "\n"), Mode: 0o600},
		fsFixtureOp{Op: "write", Path: "m/" + dD + ".jsonl", Content: []byte(mkValidPadded(dD, 8192)), Mode: 0o600},
		fsFixtureOp{Op: "write", Path: "m/" + dE + ".jsonl", Content: []byte("\n" + validLineJSONForDate(t, dE, nil)), Mode: 0o600},
		fsFixtureOp{Op: "write", Path: "m/" + dF + ".jsonl", Content: []byte(validLineJSONForDate(t, dF, nil) + "garbage\n"), Mode: 0o600},
		fsFixtureOp{Op: "write", Path: "m/" + dG + ".jsonl", Content: []byte(fmt.Sprintf(`{"ts":%d,"version":"1..2.3","host":"codex","runtime":"ts","event":"notify","ok":false,"ms":-0,"lagMs":0}`, mustUnixMilliDate(t, dG))), Mode: 0o600},
		fsFixtureOp{Op: "write", Path: "m/0000-02-29.jsonl", Content: []byte(validLineJSONForDate(t, "0000-02-29", nil)), Mode: 0o600},
	)

	// Non-UTF8 filename (16 bytes, .jsonl suffix but bad date bytes).
	nameBytes := make([]byte, 16)
	copy(nameBytes, "1999-01-01.jsonl")
	nameBytes[4] = 0xff
	ops = append(ops, fsFixtureOp{Op: "write", Path: "m/" + string(nameBytes), Content: []byte("x\n"), Mode: 0o600})

	// Symlink with old dated name pointing to valid old file inside dir, plus target under non-dated name.
	symDate := now.AddDate(0, 0, -50).Format("2006-01-02")
	ops = append(ops,
		fsFixtureOp{Op: "write", Path: "m/real-old-target.txt", Content: []byte(validLineJSONForDate(t, symDate, nil)), Mode: 0o600},
		fsFixtureOp{Op: "symlink", Path: "m/" + symDate + ".jsonl", Target: "real-old-target.txt"},
		// Also symlink pointing OUTSIDE metrics dir to a victim file.
		fsFixtureOp{Op: "write", Path: "victim-outside.txt", Content: []byte("outside-victim"), Mode: 0o600},
		fsFixtureOp{Op: "symlink", Path: "m/" + now.AddDate(0, 0, -51).Format("2006-01-02") + ".jsonl", Target: "$ROOT/victim-outside.txt"},
		// Directory named old date.
		fsFixtureOp{Op: "mkdir", Path: "m/" + now.AddDate(0, 0, -52).Format("2006-01-02") + ".jsonl", Mode: 0o700},
		// FIFO named old date.
		fsFixtureOp{Op: "fifo", Path: "m/" + now.AddDate(0, 0, -53).Format("2006-01-02") + ".jsonl", Mode: 0o600},
	)
	// Hardlink: hard1 (dated matching its ts -> pruned), hardlink2 non-dated link remains with same content.
	hardDate := now.AddDate(0, 0, -54).Format("2006-01-02")
	ops = append(ops,
		fsFixtureOp{Op: "write", Path: "m/" + hardDate + ".jsonl", Content: []byte(validLineJSONForDate(t, hardDate, nil)), Mode: 0o600},
		fsFixtureOp{Op: "hardlink", Path: "m/keep-hardlink-name.txt", Target: "$ROOT/m/" + hardDate + ".jsonl"},
	)

	steps := []map[string]any{
		metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m"}),
	}
	runFsParityScenario(t, "retention on create with boundaries", ops, steps)

	// After today's file exists, newly planted old valid logs must NOT be pruned by later appends.
	ops2 := append([]fsFixtureOp{}, ops...)
	ops2 = append(ops2, fsFixtureOp{Op: "mkdir", Path: "m", Mode: 0o755})
	// Plant today's file pre-existing so O_EXCL fails (created=false).
	ops2 = append(ops2, fsFixtureOp{Op: "write", Path: "m/" + todayStr + ".jsonl", Content: []byte(validLineJSONForDate(t, todayStr, nil)), Mode: 0o600})
	runFsParityScenario(t, "no prune without file creation", ops2, []map[string]any{
		metricInputStep(map[string]any{"now_unix_ms": nowMs}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m"}),
		metricInputStep(map[string]any{"now_unix_ms": nowMs + 60000}, map[string]any{"CAVE_TOOLS_METRICS_DIR": "$ROOT/m"}),
	})

	// Direct prune_old_call_metric_logs parity across leap/month/year boundaries and explicit cutoffs.
	pruneNowTimes := []time.Time{
		time.Date(2026, 3, 1, 23, 59, 59, 0, time.UTC),
		time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC), // leap year
		time.Date(2023, 3, 1, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC),
		time.Date(1970, 1, 31, 5, 0, 0, 0, time.UTC),
	}
	for i, pnow := range pruneNowTimes {
		baseGo := filepath.Join(t.TempDir(), "pg")
		baseBlood := filepath.Join(t.TempDir(), "pb")
		_ = os.MkdirAll(baseGo, 0o700)
		_ = os.MkdirAll(baseBlood, 0o700)
		var pops []fsFixtureOp
		// Generate candidate dated files spanning -45..+2 days around pnow plus edge invalid names.
		for off := -45; off <= 2; off++ {
			d := pnow.AddDate(0, 0, off).Format("2006-01-02")
			pops = append(pops, fsFixtureOp{Op: "write", Path: "m/" + d + ".jsonl", Content: []byte(validLineJSONForDate(t, d, nil)), Mode: 0o600})
		}
		pops = append(pops,
			fsFixtureOp{Op: "write", Path: "m/2024-02-29.jsonl", Content: []byte(validLineJSONForDate(t, "2024-02-29", nil)), Mode: 0o600},
			fsFixtureOp{Op: "write", Path: "m/2023-02-29.jsonl", Content: []byte(validLineJSONForDate(t, "2023-03-01", nil)), Mode: 0o600},
		)
		applyFsFixture(t, baseGo, pops)
		applyFsFixture(t, baseBlood, pops)
		nowUnix := pnow.UnixMilli()
		_ = callBool(t, sharedGo, "prune_old_call_metric_logs", map[string]any{"dir": filepath.Join(baseGo, "m"), "now_unix_ms": nowUnix})
		_ = callBool(t, sharedBlood, "prune_old_call_metric_logs", map[string]any{"dir": filepath.Join(baseBlood, "m"), "now_unix_ms": nowUnix})
		sg, sb := snapshotDir(t, baseGo), snapshotDir(t, baseBlood)
		if sg != sb {
			t.Fatalf("direct prune case %d snapshots differ:\n%s", i, diffSnapshotsText(sg, sb))
		}
	}
}

func mustUnixMilliDate(t *testing.T, dateStr string) int64 {
	t.Helper()
	tm, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		t.Fatal(err)
	}
	return tm.UnixMilli()
}

func TestParityDirectFirstLineAndRootChecks(t *testing.T) {
	dirGo := filepath.Join(t.TempDir(), "g")
	dirBlood := filepath.Join(t.TempDir(), "b")
	_ = os.MkdirAll(filepath.Join(dirGo, "sub"), 0o700)
	_ = os.MkdirAll(filepath.Join(dirBlood, "sub"), 0o700)
	oldDate := "2025-12-01"
	content := validLineJSONForDate(t, oldDate, nil)
	for _, dir := range []string{dirGo, dirBlood} {
		_ = os.WriteFile(filepath.Join(dir, "ok.jsonl"), []byte(content), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "ok-crlf.jsonl"), []byte(strings.TrimSuffix(content, "\n")+"\r\n"), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "empty.jsonl"), []byte(""), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "no-newline.jsonl"), []byte(strings.TrimSuffix(content, "\n")), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "outside-link-target.jsonl"), []byte(content), 0o600)
		_ = os.Symlink(filepath.Join(dir, "outside-link-target.jsonl"), filepath.Join(dir, "abs-link.jsonl"))
		_ = os.Symlink("ok.jsonl", filepath.Join(dir, "rel-link.jsonl"))
		_ = os.MkdirAll(filepath.Join(dir, "d.jsonl"), 0o700)
	}
	cases := []struct {
		name     string
		wantSame bool
	}{
		{"ok.jsonl", true},
		{"ok-crlf.jsonl", true},
		{"empty.jsonl", true},
		{"no-newline.jsonl", true},
		{"d.jsonl", true},
		{"missing.jsonl", true},
		{"sub", true},
		{"abs-link.jsonl", true}, // absolute symlink: Go os.Root refuses absolute links, Blood O_NOFOLLOW refuses.
		{"", true},
	}
	for _, tc := range cases {
		for _, d := range []string{oldDate, "2025-12-02"} {
			g := callBool(t, sharedGo, "root_first_line_is_valid_metric", map[string]any{"dir": dirGo, "name": tc.name, "date_str": d})
			b := callBool(t, sharedBlood, "root_first_line_is_valid_metric", map[string]any{"dir": dirBlood, "name": tc.name, "date_str": d})
			if tc.wantSame && g != b {
				t.Fatalf("rootFirstLineIsValidMetric name=%q date=%q: Go=%v Blood=%v", tc.name, d, g, b)
			}
		}
	}
	// Note on in-root relative symlink ("rel-link.jsonl"): documented Known difference — Go os.Root.OpenFile
	// follows relative in-root symlinks (Go true); Blood helper opens with O_NOFOLLOW (Blood false).
	// Prune never reaches symlinks (DirEntry.Type().IsRegular() filters them). Verified in TestKnownDifferences.
	relG := callBool(t, sharedGo, "root_first_line_is_valid_metric", map[string]any{"dir": dirGo, "name": "rel-link.jsonl", "date_str": oldDate})
	relB := callBool(t, sharedBlood, "root_first_line_is_valid_metric", map[string]any{"dir": dirBlood, "name": "rel-link.jsonl", "date_str": oldDate})
	t.Logf("in-root rel symlink direct helper: Go=%v Blood=%v (documented known difference)", relG, relB)
	if !relG || relB {
		t.Fatalf("expected documented rel-symlink difference (Go true, Blood false), got Go=%v Blood=%v", relG, relB)
	}
}

func readAllMetricJSONLines(t *testing.T, dir string) []map[string]any {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var out []map[string]any
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") || !e.Type().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, ln := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
			if ln == "" {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(ln), &m); err != nil {
				t.Fatalf("torn/corrupt metrics line in %s: %q err=%v", e.Name(), ln, err)
			}
			out = append(out, m)
		}
	}
	return out
}

func TestParityConcurrentWriters(t *testing.T) {
	now := time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC)
	nowMs := now.UnixMilli()
	dateStr := now.Format("2006-01-02")

	// 1. In-process thread concurrency (Go goroutines vs Blood fork tasks) on separate dirs.
	goDir := filepath.Join(t.TempDir(), "go-threads")
	bDir := filepath.Join(t.TempDir(), "blood-threads")
	g := 8
	n := 80
	_ = callBool(t, sharedGo, "write_race_batch", map[string]any{
		"dir": goDir, "g": g, "n": n, "base_ms": 1000000, "now_unix_ms": nowMs,
	})
	_ = callBool(t, sharedBlood, "write_race_batch", map[string]any{
		"dir": bDir, "g": g, "n": n, "base_ms": 2000000, "now_unix_ms": nowMs,
	})
	goLines := readAllMetricJSONLines(t, goDir)
	bLines := readAllMetricJSONLines(t, bDir)
	if len(goLines) != g*n || len(bLines) != g*n {
		t.Fatalf("thread race line counts: Go=%d Blood=%d want %d", len(goLines), len(bLines), g*n)
	}
	// Verify unique ms markers on each side.
	checkMarkers := func(lines []map[string]any, baseM float64) {
		seen := map[float64]bool{}
		for _, m := range lines {
			ms := m["ms"].(float64)
			if ms < baseM || ms >= baseM+float64(g*n) {
				t.Fatalf("unexpected ms marker %v (base %v)", ms, baseM)
			}
			if seen[ms] {
				t.Fatalf("duplicate ms marker %v", ms)
			}
			seen[ms] = true
			if m["tool"] != "cave__bash" || m["version"] != "1.2.3" || m["runtime"] != "go" {
				t.Fatalf("corrupt record fields: %#v", m)
			}
		}
	}
	checkMarkers(goLines, 1000000)
	checkMarkers(bLines, 2000000)
	for _, d := range []string{goDir, bDir} {
		fi, err := os.Stat(filepath.Join(d, dateStr+".jsonl"))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("file mode: %v %v", fi, err)
		}
	}

	// 2. Multi-process Blood probes + Go goroutines writing to ONE SHARED metrics dir simultaneously.
	sharedDir := filepath.Join(t.TempDir(), "shared-metrics")
	const numBloodProcs = 6
	bloodProcs := make([]*procClient, numBloodProcs)
	for i := 0; i < numBloodProcs; i++ {
		env := sandboxEnv(t, map[string]string{
			"CAVE_TOOLS_METRICS_DIR": sharedDir,
			"CAVE_TOOLS_METRICS":     "",
		})
		c, err := startProcClient(fmt.Sprintf("bp-%d", i), bloodProbeBin, nil, "", envMapToSlice(env), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		bloodProcs[i] = c
		defer c.close()
	}

	var wg sync.WaitGroup
	results := make(chan error, 64)
	// Go concurrent batch via bridge (separate client process so goroutines in bridge truly concurrent with Go main).
	goBatchClient := sharedGo
	startCh := make(chan struct{})
	// Launch Go bridge write_concurrent_batch concurrently.
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-startCh
		r, err := goBatchClient.call("write_concurrent_batch", map[string]any{
			"env": map[string]any{"CAVE_TOOLS_METRICS_DIR": sharedDir, "CAVE_TOOLS_METRICS": ""},
			"g":   6, "n": 60, "marker_prefix": "gshared", "base_ms": 5000000, "now_unix_ms": nowMs,
		})
		if err != nil || !r.OK {
			results <- fmt.Errorf("go concurrent batch failed: %v %s", err, r.Error)
		}
	}()

	// Launch each Blood probe process doing 60 writes concurrently.
	for i, bp := range bloodProcs {
		wg.Add(1)
		go func(idx int, client *procClient) {
			defer wg.Done()
			<-startCh
			for j := 0; j < 60; j++ {
				ms := float64(9000000 + idx*1000 + j)
				r, err := client.call("write_call_metric", map[string]any{
					"version": "1.2.3", "host": "cursor", "runtime": "go", "event": "call",
					"ok": true, "ms": ms, "tool": "cave__bash", "now_unix_ms": nowMs,
					"env": map[string]any{"CAVE_TOOLS_METRICS_DIR": sharedDir, "CAVE_TOOLS_METRICS": ""},
				})
				if err != nil || !r.OK {
					results <- fmt.Errorf("blood proc %d write %d failed: err=%v respErr=%s", idx, j, err, r.Error)
					return
				}
			}
		}(i, bp)
	}
	close(startCh)
	wg.Wait()
	close(results)
	for err := range results {
		t.Fatal(err)
	}

	lines := readAllMetricJSONLines(t, sharedDir)
	wantTotal := 6*60 + numBloodProcs*60
	if len(lines) != wantTotal {
		t.Fatalf("shared concurrent dir line count = %d, want %d", len(lines), wantTotal)
	}
	seen := map[float64]int{}
	for _, m := range lines {
		seen[m["ms"].(float64)]++
		if m["tool"] != nil && m["tool"] != "cave__bash" {
			// Go batch writes 1/3 bare bash_start canonicalized and 2/3 omitted secret names.
			if m["tool"] != "cave__bash_start" {
				t.Fatalf("unexpected tool in shared line: %#v", m)
			}
		}
	}
	// Verify every Blood marker present once (360 distinct markers).
	for i := 0; i < numBloodProcs; i++ {
		for j := 0; j < 60; j++ {
			ms := float64(9000000 + i*1000 + j)
			if seen[ms] != 1 {
				t.Fatalf("blood marker %v count = %d, want 1", ms, seen[ms])
			}
		}
	}
}

func diffSnapshotsText(sg, sb string) string {
	goSet := map[string]bool{}
	bSet := map[string]bool{}
	for _, l := range strings.Split(sg, "\n") {
		if l != "" {
			goSet[l] = true
		}
	}
	for _, l := range strings.Split(sb, "\n") {
		if l != "" {
			bSet[l] = true
		}
	}
	var onlyGo, onlyB []string
	for l := range goSet {
		if !bSet[l] {
			onlyGo = append(onlyGo, l)
		}
	}
	for l := range bSet {
		if !goSet[l] {
			onlyB = append(onlyB, l)
		}
	}
	sort.Strings(onlyGo)
	sort.Strings(onlyB)
	return fmt.Sprintf("only in Go (%d):\n  %s\nonly in Blood (%d):\n  %s",
		len(onlyGo), strings.Join(onlyGo[:minInt(len(onlyGo), 12)], "\n  "),
		len(onlyB), strings.Join(onlyB[:minInt(len(onlyB), 12)], "\n  "))
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
