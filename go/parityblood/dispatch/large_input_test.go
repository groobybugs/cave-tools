//go:build parityblood

package dispatchparity

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func readVmHWMKb(pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return -1
	}
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(ln, "VmHWM:") {
			fields := strings.Fields(ln)
			if len(fields) >= 2 {
				n, _ := strconv.ParseInt(fields[1], 10, 64)
				return n
			}
		}
	}
	return -1
}

func TestLargeInputs5MBParityAndBoundedMemory(t *testing.T) {
	cwd := t.TempDir()
	p := newPair(t, cwd, nil)
	sizes := []int{1024, 102400, 5242880}

	type timingRow struct {
		Op      string  `json:"op"`
		Size    int     `json:"size"`
		GoMs    float64 `json:"go_ms"`
		BloodMs float64 `json:"blood_ms"`
	}
	var timings []timingRow

	measurePair := func(label string, size int, fn string, args map[string]any, normalize bool) {
		gArgs := substituteTokens(deepCopyMap(args), p.goEnv).(map[string]any)
		bArgs := substituteTokens(deepCopyMap(args), p.bloodEnv).(map[string]any)
		t0 := time.Now()
		gLine, err := p.goP.call(fn, gArgs)
		if err != nil {
			t.Fatal(err)
		}
		goDur := time.Since(t0)
		t1 := time.Now()
		bLine, err := p.bloodP.call(fn, bArgs)
		if err != nil {
			t.Fatal(err)
		}
		bloodDur := time.Since(t1)
		p.compared++
		if normalize {
			gn := p.normalizeSide(gLine, p.goEnv)
			bn := p.normalizeSide(bLine, p.bloodEnv)
			if gn != bn {
				t.Fatalf("large input mismatch %s size=%d\ngo  =%s\nblood=%s", label, size, truncStr(gn, 2000), truncStr(bn, 2000))
			}
		} else if gLine != bLine {
			t.Fatalf("large input RAW mismatch %s size=%d\ngo  =%s\nblood=%s", label, size, truncStr(gLine, 2000), truncStr(bLine, 2000))
		}
		p.normEqual++
		timings = append(timings, timingRow{Op: label, Size: size, GoMs: float64(goDur.Microseconds()) / 1000.0, BloodMs: float64(bloodDur.Microseconds()) / 1000.0})
	}

	for _, sz := range sizes {
		cleanJSON := exactJSONPad(`{"pad":"`, `","file_path":"rel.txt","n":123}`, sz)
		measurePair("raw_json_clean_for_daemon", sz, "raw_json_clean_for_daemon", map[string]any{"raw_hex": hex.EncodeToString([]byte(cleanJSON))}, false)
		measurePair("decode_call_arguments_detailed", sz, "decode_call_arguments_detailed", map[string]any{"raw_hex": hex.EncodeToString([]byte(cleanJSON))}, false)
		measurePair("js_string", sz, "js_string", map[string]any{"value": strings.Repeat("a", sz)}, false)
		measurePair("schema_property_names", sz, "schema_property_names", map[string]any{
			"schema": exactJSONPad(`{"type":"object","properties":{"p0":{"type":"string"},"p1":{"type":"number"},"pad":"`, `"}}}`, sz),
		}, false)
		measurePair("normalize_paths", sz, "normalize_paths", map[string]any{
			"name": "cave__edit",
			"args": map[string]any{
				"file_path": strings.Repeat("p", sz/2),
				"edits":     []any{map[string]any{"file_path": "rel/a.txt", "old_string": strings.Repeat("q", sz/4), "new_string": "x"}},
			},
			"cwd": cwd,
		}, false)
		// Real tool through public call_tool on size-scaled text (compress budget/archive).
		measurePair("call_tool compress", sz, "call_tool", withProcessEnv(map[string]any{
			"name": "cave__compress", "args": map[string]any{"text": lineTextOf(sz), "structured": false, "action": "compress"},
			"state": "present", "partial": map[string]any{"session_id": "large-s", "cwd": cwd, "env": map[string]any{"PATH": "<PATH>"}},
		}, standardProcessEnv(nil)), true)

		// 5 MB end-to-end read of archived full text: bash seq large -> archive expand -> full output compared.
		if sz == 5242880 {
			pLarge := newPair(t, cwd, nil)
			pe := standardProcessEnv(nil)
			part := map[string]any{"session_id": "big5m", "cwd": cwd, "env": map[string]any{"PATH": "<PATH>"}}
			steps := []seqStep{
				{name: "bash-5mb-out", args: seqCall("cave__bash", map[string]any{"command": "seq 1 700000", "description": "5mb output"}, "present", part, pe),
					extract: []tokenSpec{{token: "<BIG_ARCH_ID>", re: `archives/[0-9a-f]{2}/([0-9a-f]{64})\.txt`, group: 1, which: "text"}}},
				{name: "expand-5mb-archive", args: seqCall("cave__compress", map[string]any{"action": "expand", "archive_id": "<BIG_ARCH_ID>"}, "present", part, pe)},
			}
			// bash seq output is ~4.8MB compressed on disk; expand returns full text -> multi-MB wire parity!
			if err := pLarge.compareSequence("5mb-bash-archive-expand", steps, nil, nil, true); err != nil {
				t.Fatalf("5MB bash->archive->expand sequence parity failed: %v", err)
			}
		}
	}

	bloodHWM := readVmHWMKb(p.bloodP.cmd.Process.Pid)
	goHWM := readVmHWMKb(p.goP.cmd.Process.Pid)
	t.Logf("Large input timings (ms, includes JSON IPC round trip + parse + result serialization):\n%s", prettyJSONAny(timings))
	t.Logf("Peak RSS VmHWM after 5 MB tests: Blood probe = %d KiB (%.1f MiB), Go bridge = %d KiB (%.1f MiB)", bloodHWM, float64(bloodHWM)/1024.0, goHWM, float64(goHWM)/1024.0)
	if bloodHWM > 1536*1024 {
		t.Fatalf("Blood probe peak RSS too large on 5 MB inputs: %d KiB (> 1536 MiB ceiling)", bloodHWM)
	}
	out, _ := json.MarshalIndent(map[string]any{"timings": timings, "blood_vmhwm_kib": bloodHWM, "go_vmhwm_kib": goHWM}, "", "  ")
	_ = os.WriteFile("/tmp/opencode/large_input_results.json", out, 0o644)
}

func prettyJSONAny(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}
