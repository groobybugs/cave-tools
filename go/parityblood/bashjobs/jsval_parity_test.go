//go:build parityblood

package bashjobsparity

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/jsjson"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

// TestBashStatusInvalidUTF8LogParity covers truncated multibyte sequences in a
// job log. Go keeps raw log bytes and encoding/json emits one U+FFFD per
// invalid byte; the old Blood bashstatus/read_file_chunk path used
// std.text.from_utf8_lossy and emitted one replacement per maximal subsequence.
func TestBashStatusInvalidUTF8LogParity(t *testing.T) {
	d := newSideDirs(t, "jsval-invalid-log")
	content := "ascii ok\n" +
		"trunc4 \xf0\x9f\x98 end\n" +
		"trunc3 \xe2\x82 end\n" +
		"surrogate \xed\xa0\x80 end\n" +
		"trunc2 \xc3 end\n" +
		"lone \xff\xfe end\n"
	logPath := writeSharedFile(t, d, "truncated.log", content)
	job := map[string]any{
		"jobId": "j-trunc", "pid": 4242, "sessionId": "jsval", "command": "cmd",
		"startedAt": 1000, "endedAt": 5000, "exitCode": 0, "state": "exited", "logPath": logPath,
	}
	reqs := []map[string]any{
		req("fixture_insert_jobs", map[string]any{"jobs": []any{job}}),
		req("handle_status", map[string]any{"jobId": "j-trunc"}),
		req("handle_status", map[string]any{"jobId": "j-trunc", "cursor": 0, "tail_lines": 1000}),
		req("handle_status", map[string]any{"jobId": "j-trunc", "cursor": 10, "tail_lines": 3}),
	}
	goResps, bloodResps := runBoth(t, d, reqs)
	compareBudgetResponses(t, "bashstatus-invalid-log", d, goResps, bloodResps)
}

// TestBashStatusRadixNumberParity pins the ParseUint(64) radix rules of the
// bashstatus Go helper: signs after the radix prefix and values above u64 are
// NaN (which makes tail_lines/cursor invalid).
func TestBashStatusRadixNumberParity(t *testing.T) {
	d := newSideDirs(t, "jsval-radix")
	logPath := writeSharedFile(t, d, "radix.log", "a\nb\nc\nd\n")
	job := map[string]any{
		"jobId": "j-radix", "pid": 4242, "sessionId": "jsval", "command": "cmd",
		"startedAt": 1000, "endedAt": 5000, "exitCode": 0, "state": "exited", "logPath": logPath,
	}
	values := []any{
		"0x+10", "0o+10", "0b+10",
		"0x10000000000000000", "0x10000000000000001", "0o2000000000000000000000",
		"0b10000000000000000000000000000000000000000000000000000000000000000",
		"0xffffffffffffffff", "0o1777777777777777777777",
		"1e999", "-1e999", "1e-999", " 0x10 ", "\uFEFF0x10", "\u00850x10",
		"+0x10", "0x", "0x-10",
	}
	reqs := []map[string]any{
		req("fixture_insert_jobs", map[string]any{"jobs": []any{job}}),
	}
	for _, value := range values {
		reqs = append(reqs,
			req("handle_status", map[string]any{"jobId": "j-radix", "tail_lines": value}),
			req("handle_status", map[string]any{"jobId": "j-radix", "cursor": value}),
		)
	}
	goResps, bloodResps := runBoth(t, d, reqs)
	compareResponses(t, "bashstatus-radix", goResps, bloodResps)
}

func runGoStatusDirect(t *testing.T, d sideDirs, args map[string]any) string {
	t.Helper()
	call := runtime.LocalContext("probe")
	call.Cwd = d.work
	call.Env = map[string]string{
		"PATH":                os.Getenv("PATH"),
		"HOME":                os.Getenv("HOME"),
		"CAVE_TOOLS_DATA_DIR": os.Getenv("CAVE_TOOLS_DATA_DIR"),
		"CLAUDE_CONFIG_DIR":   os.Getenv("CLAUDE_CONFIG_DIR"),
		"CAVE_TOOLS_DAEMON":   "0",
	}
	result, err := runGoHandlerTool(context.Background(), call, "handle_status", args)
	if err != nil {
		t.Fatalf("Go handle_status: %v", err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return resultText(t, encoded)
}

// TestBashStatusOverflowJobIdParity pins String(number) through the bashstatus
// jobId conversion: a JSON number that overflows float64 is Infinity in Go
// (jsNumberString), not "null" (the old cave.types.js_number_string used
// format_go_float and printed "null" for non-finite values).
func TestBashStatusOverflowJobIdParity(t *testing.T) {
	d := newSideDirs(t, "jsval-overflow-id")
	for _, rawNumber := range []string{"1e999", "-1e999"} {
		argsRaw := `{"jobId":` + rawNumber + `}`
		parsed, err := jsjson.Parse(argsRaw)
		if err != nil {
			t.Fatalf("jsjson.Parse(%s): %v", argsRaw, err)
		}
		args, ok := parsed.(map[string]any)
		if !ok {
			t.Fatalf("jsjson.Parse(%s) = %T", argsRaw, parsed)
		}
		goText := runGoStatusDirect(t, d, args)

		reqs := []map[string]any{{
			"fn": "handle_status",
			"args": map[string]any{
				"jobId": json.RawMessage(rawNumber),
			},
		}}
		bloodResps := runSideProcess(t, probeBin, d, false, reqs)
		bloodText := resultText(t, mustResult(t, bloodResps[0]))
		if bloodText != goText {
			t.Fatalf("jobId=%s mismatch:\n go:    %q\n blood: %q", rawNumber, goText, bloodText)
		}
	}
}
