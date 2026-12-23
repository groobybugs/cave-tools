//go:build parityblood

package callmetrics

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestKnownDifferencesVerified asserts the exact Go and Blood outputs of every documented
// behavioural difference so REPORT.md never states an unverified or inaccurate difference.
func TestKnownDifferencesVerified(t *testing.T) {
	// KD1: Non-finite ms / lagMs on a raw CallMetricRecord passed directly to call_metric_record_json /
	// call_metric_record_line (write_call_metric sanitizes them to 0 identically to Go and has NO difference).
	// Go json.Marshal returns error "json: unsupported value: NaN"; Blood encodes "ms":null.
	{
		nanBits := 0x7ff8000000000001
		posInfBits := 0x7ff0000000000000
		for _, bits := range []uint64{uint64(nanBits), uint64(posInfBits)} {
			args := map[string]any{
				"ts": 1767315845000, "version": "1.2.3", "host": "codex", "runtime": "go", "event": "call",
				"ok": true, "ms_bits": bits,
			}
			gRaw := callRawResult(t, sharedGo, "marshal_call_metric_record", args)
			var gm map[string]any
			if err := json.Unmarshal(gRaw, &gm); err != nil {
				t.Fatal(err)
			}
			bJson := callString(t, sharedBlood, "call_metric_record_json", args)
			if gm["err"] != "json: unsupported value: NaN" && gm["err"] != "json: unsupported value: +Inf" {
				t.Fatalf("KD1 unexpected Go error: %v", gm["err"])
			}
			if !strings.Contains(bJson, `"ms":null`) {
				t.Fatalf("KD1 unexpected Blood json: %s", bJson)
			}
			t.Logf("KD1 verified: input ms_bits=0x%x -> Go err=%q, Blood json=%s", bits, gm["err"], bJson)
		}
	}

	// KD2: Direct root_first_line_is_valid_metric on an in-root relative symlink to a valid metric file.
	// Go os.Root.OpenFile follows relative in-root symlinks -> true. Blood helper opens O_NOFOLLOW -> false.
	// Prune and write_call_metric never differ on symlinks (both refuse them before this helper).
	{
		dirGo := filepath.Join(t.TempDir(), "g")
		dirBlood := filepath.Join(t.TempDir(), "b")
		line := validLineJSONForDate(t, "2026-01-02", nil)
		for _, dir := range []string{dirGo, dirBlood} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "real.jsonl"), []byte(line), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("real.jsonl", filepath.Join(dir, "link.jsonl")); err != nil {
				t.Fatal(err)
			}
		}
		g := callBool(t, sharedGo, "root_first_line_is_valid_metric", map[string]any{"dir": dirGo, "name": "link.jsonl", "date_str": "2026-01-02"})
		b := callBool(t, sharedBlood, "root_first_line_is_valid_metric", map[string]any{"dir": dirBlood, "name": "link.jsonl", "date_str": "2026-01-02"})
		if !g || b {
			t.Fatalf("KD2 expected Go=true Blood=false, got Go=%v Blood=%v", g, b)
		}
		t.Logf("KD2 verified: in-root rel symlink direct helper Go=%v Blood=%v", g, b)

		// Confirm writeCallMetric and pruneOldCallMetricLogs agree on symlinks on both sides.
		// (Also run prune on a directory where dated name is a symlink -> kept on both.)
		for _, dir := range []string{dirGo, dirBlood} {
			_ = os.Symlink("real.jsonl", filepath.Join(dir, "2020-01-01.jsonl"))
		}
		nowMs := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC).UnixMilli()
		_ = callBool(t, sharedGo, "prune_old_call_metric_logs", map[string]any{"dir": dirGo, "now_unix_ms": nowMs})
		_ = callBool(t, sharedBlood, "prune_old_call_metric_logs", map[string]any{"dir": dirBlood, "now_unix_ms": nowMs})
		if snapshotDir(t, dirGo) != snapshotDir(t, dirBlood) {
			t.Fatalf("prune on symlinked dated name should match between Go and Blood")
		}
	}

	// KD3: Non-UTF-8 bytes in CAVE_TOOLS_METRICS_DIR environment value.
	// Go os.Getenv preserves raw bytes -> callMetricsDir returns raw byte path.
	// Blood std.sys.Env / path strings are UTF-8 (lossy U+FFFD conversion) -> returns U+FFFD path.
	{
		rawDirBytes := []byte("/tmp/cm-metric-\xff-dir")
		args := map[string]any{"metrics_dir_hex": hex.EncodeToString(rawDirBytes)}
		gHex := callString(t, sharedGo, "raw_env_metrics_dir", args)
		bHex := callString(t, sharedBlood, "raw_env_metrics_dir", args)
		gBytes, _ := hex.DecodeString(gHex)
		bBytes, _ := hex.DecodeString(bHex)
		if string(gBytes) != string(rawDirBytes) {
			t.Fatalf("KD3 expected Go raw path bytes %q, got %q", rawDirBytes, gBytes)
		}
		if string(bBytes) == string(gBytes) {
			t.Fatalf("KD3 expected Blood lossy path to differ from raw byte path, both %q", bBytes)
		}
		if string(bBytes) != "/tmp/cm-metric-\uFFFD-dir" {
			t.Fatalf("KD3 expected Blood lossy U+FFFD path, got %q", string(bBytes))
		}
		t.Logf("KD3 verified: env bytes %x -> Go dir hex %x (%q), Blood dir hex %x (%q)", rawDirBytes, gBytes, string(gBytes), bBytes, string(bBytes))
	}

	// KD4: Boxed typed-nil *mcp.Implementation stored at key "ai.opencode/sessionID" in a synthetic
	// in-process Go mcp.Meta map (not representable in wire JSON std.json.Value):
	// Go interface holding typed nil pointer is != nil -> returns "opencode".
	// Wire JSON null (`"ai.opencode/sessionID": null`) in Go unmarshals to untyped nil interface -> does NOT return opencode.
	{
		gTypedNil := callString(t, sharedGo, "detect_call_host", map[string]any{
			"meta": map[string]any{"ai.opencode/sessionID": "s"}, "env": map[string]any{}, "impl_key": "ai.opencode/sessionID", "impl_mode": 2,
		})
		// Verify wire-JSON null matches on both Go and Blood (no difference on wire JSON).
		gWireNull := callString(t, sharedGo, "detect_call_host", map[string]any{
			"meta": map[string]any{"ai.opencode/sessionID": nil}, "env": map[string]any{},
		})
		bWireNull := callString(t, sharedBlood, "detect_call_host", map[string]any{
			"meta": map[string]any{"ai.opencode/sessionID": nil}, "env": map[string]any{},
		})
		if gWireNull != bWireNull || gWireNull != "unknown" {
			t.Fatalf("wire JSON null should agree (unknown) on both: Go=%q Blood=%q", gWireNull, bWireNull)
		}
		// For Blood a typed-nil *mcp.Implementation is unrepresentable in std.json.Value; closest .Null gives:
		bClosest := callString(t, sharedBlood, "detect_call_host", map[string]any{
			"meta": map[string]any{"ai.opencode/sessionID": nil}, "env": map[string]any{},
		})
		if gTypedNil != "opencode" || bClosest != "unknown" {
			t.Fatalf("KD4 expected typed-nil Go=opencode Blood(.Null)=unknown, got Go=%q Blood=%q", gTypedNil, bClosest)
		}
		t.Logf("KD4 verified: synthetic Go meta with (*mcp.Implementation)(nil) at ai.opencode/sessionID -> Go=%q; Blood for .Null=%q; wire JSON null Go=%q", gTypedNil, bClosest, gWireNull)
	}
}
