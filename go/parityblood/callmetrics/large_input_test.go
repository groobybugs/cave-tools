//go:build parityblood

package callmetrics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLargeInput5MBBoundedWork verifies 5 MB inputs complete quickly (no quadratic blowup),
// return exact Go-parity outputs, and keep written metric files tiny regardless of input size.
func TestLargeInput5MBBoundedWork(t *testing.T) {
	const fiveMB = 5 * 1024 * 1024
	nowMs := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixMilli()

	checkBothStr := func(name, fn string, args map[string]any) {
		t.Helper()
		t0 := time.Now()
		g := callString(t, sharedGo, fn, args)
		gDur := time.Since(t0)
		t1 := time.Now()
		b := callString(t, sharedBlood, fn, args)
		bDur := time.Since(t1)
		if g != b {
			t.Fatalf("%s Go != Blood (Go len %d, Blood len %d)", name, len(g), len(b))
		}
		if gDur > 5*time.Second || bDur > 5*time.Second {
			t.Fatalf("%s too slow on 5MB: Go=%s Blood=%s", name, gDur, bDur)
		}
		t.Logf("%s 5MB ok in Go=%s Blood=%s", name, gDur, bDur)
	}

	// canonical_call_tool_name: long prefix ending in known suffix after cave__, and long tail after last cave__.
	bigSuffix := strings.Repeat("x", fiveMB-16) + "cave__bash_status"
	if len(bigSuffix) < fiveMB-64 {
		t.Fatalf("bad len %d", len(bigSuffix))
	}
	checkBothStr("canonical long suffix", "canonical_call_tool_name", map[string]any{"tool": bigSuffix})
	bigTail := "cave__bash_" + strings.Repeat("y", fiveMB-12)
	checkBothStr("canonical huge tail after cave__", "canonical_call_tool_name", map[string]any{"tool": bigTail})
	bigNoMarker := strings.Repeat("z", fiveMB)
	checkBothStr("canonical 5MB no marker", "canonical_call_tool_name", map[string]any{"tool": bigNoMarker})

	// sanitize_call_metric_version: valid 5MB version and invalid trailing underscore version.
	validVer := "1.2." + strings.Repeat("3", fiveMB-4)
	checkBothStr("sanitize 5MB valid version", "sanitize_call_metric_version", map[string]any{"version": validVer})
	invVer := "1.2." + strings.Repeat("3", fiveMB-5) + "_"
	checkBothStr("sanitize 5MB invalid char at end", "sanitize_call_metric_version", map[string]any{"version": invVer})

	// is_valid_call_metric_line on 5MB padded valid line.
	bigLine := makeSizedValidLine(fiveMB, nowMs)
	t0 := time.Now()
	gv := callBool(t, sharedGo, "is_valid_call_metric_line", map[string]any{"line": string(bigLine), "date_str": "2026-01-02"})
	bv := callBool(t, sharedBlood, "is_valid_call_metric_line", map[string]any{"line": string(bigLine), "date_str": "2026-01-02"})
	if !gv || !bv {
		t.Fatalf("5MB padded valid line should be valid: Go=%v Blood=%v", gv, bv)
	}
	t.Logf("is_valid_call_metric_line 5MB pair took %s", time.Since(t0))

	// detect_call_host with 5MB clientInfo name containing keyword at end.
	bigClientName := strings.Repeat("z", fiveMB-5) + "codex"
	meta := map[string]any{"io.modelcontextprotocol/clientInfo": map[string]any{"name": bigClientName}}
	if g, b := bothString(t, "detect_call_host", map[string]any{"meta": meta, "env": map[string]any{}}); g != "codex" || b != "codex" {
		t.Fatalf("detect host 5MB client name: Go=%q Blood=%q", g, b)
	}

	// filter_by_profile on ~5MB tool names list (linear in elements/bytes, no per-element hidden rescan).
	tools := buildToolNameWorkload(fiveMB)
	gf := callStrings(t, sharedGo, "filter_by_profile", map[string]any{"tools": tools, "profiles": []string{"standard"}})
	bf := callStrings(t, sharedBlood, "filter_by_profile", map[string]any{"tools": tools, "profiles": []string{"standard"}})
	if len(gf) != len(bf) || len(bf) == 0 {
		t.Fatalf("filter 5MB mismatch: Go=%d Blood=%d", len(gf), len(bf))
	}
	for _, n := range bf {
		if n == "cave__configure" || n == "cave__compress" || n == "cave__status" {
			t.Fatalf("hidden tool leaked in 5MB filter: %s", n)
		}
	}

	// write_call_metric with 5MB tool and 5MB invalid version writes ONE small sanitized record (<256B).
	dirGo := filepath.Join(t.TempDir(), "m")
	dirBlood := filepath.Join(t.TempDir(), "m")
	gOK := callBool(t, sharedGo, "write_call_metric", map[string]any{
		"version": invVer, "host": "codex", "runtime": "go", "event": "call", "ok": true, "ms": 1.25,
		"tool": bigNoMarker, "now_unix_ms": nowMs,
		"env": map[string]any{"CAVE_TOOLS_METRICS_DIR": dirGo, "CAVE_TOOLS_METRICS": ""},
	})
	bOK := callBool(t, sharedBlood, "write_call_metric", map[string]any{
		"version": invVer, "host": "codex", "runtime": "go", "event": "call", "ok": true, "ms": 1.25,
		"tool": bigNoMarker, "now_unix_ms": nowMs,
		"env": map[string]any{"CAVE_TOOLS_METRICS_DIR": dirBlood, "CAVE_TOOLS_METRICS": ""},
	})
	if !gOK || !bOK {
		t.Fatalf("5MB input write failed Go=%v Blood=%v", gOK, bOK)
	}
	gRaw, _ := os.ReadFile(filepath.Join(dirGo, "2026-01-02.jsonl"))
	bRaw, _ := os.ReadFile(filepath.Join(dirBlood, "2026-01-02.jsonl"))
	if string(gRaw) != string(bRaw) || len(bRaw) > 256 {
		t.Fatalf("5MB write output not small/equal: len Go=%d Blood=%d\n%s\n%s", len(gRaw), len(bRaw), gRaw, bRaw)
	}
	if strings.Contains(string(bRaw), bigNoMarker[:32]) || len(bRaw) > 256 {
		t.Fatal("raw oversized tool leaked into log")
	}
	var m map[string]any
	if err := json.Unmarshal(bRaw, &m); err != nil {
		t.Fatal(err)
	}
	t.Logf("write_call_metric 5MB tool/version produced %d-byte sanitized line: %s", len(bRaw), string(bRaw))
}
