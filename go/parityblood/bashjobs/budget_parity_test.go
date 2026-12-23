//go:build parityblood

package bashjobsparity

import (
	"fmt"
	"strings"
	"testing"
)

// compareBudgetResponses compares responses with each side's data-dir path
// normalized so archive handles written under the side-specific data dir match.
func compareBudgetResponses(t *testing.T, label string, d sideDirs, goResps, bloodResps []sideResponse) {
	t.Helper()
	if len(goResps) != len(bloodResps) {
		t.Fatalf("%s: response count go=%d blood=%d", label, len(goResps), len(bloodResps))
	}
	for i := range goResps {
		g, b := goResps[i], bloodResps[i]
		if g.Ok != b.Ok {
			t.Fatalf("%s[%d] ok mismatch: go=%v(%s) blood=%v(%s)", label, i, g.Ok, g.Error, b.Ok, b.Error)
		}
		if !g.Ok {
			if g.Error != b.Error {
				t.Fatalf("%s[%d] error mismatch:\n go:   %q\n blood: %q", label, i, g.Error, b.Error)
			}
			continue
		}
		gRaw := strings.ReplaceAll(string(g.Result), d.data, "<DATA>")
		bRaw := strings.ReplaceAll(string(b.Result), d.bloodData, "<DATA>")
		gs, bs := canonical(t, []byte(gRaw)), canonical(t, []byte(bRaw))
		if gs != bs {
			gt := resultText(t, g.Result)
			bt := resultText(t, b.Result)
			t.Fatalf("%s[%d] result mismatch:\n go:   %q\n blood: %q", label, i, gt, bt)
		}
	}
}

func mixedBudgetLog() string {
	var sb strings.Builder
	for i := 0; i < 80; i++ {
		switch i % 5 {
		case 0:
			fmt.Fprintf(&sb, "line-%03d \x1b[31mred-ansi\x1b[0m repeated café 🚀\n", i)
		case 1:
			fmt.Fprintf(&sb, "line-%03d repeated repeated repeated repeated repeated repeated\n", i)
		case 2:
			fmt.Fprintf(&sb, "line-%03d long %s accents éééñ 😀😀尾尾\n", i, strings.Repeat("x", 120))
		case 3:
			fmt.Fprintf(&sb, "line-%03d \x1b[1;32mgreen\x1b[0m repeated repeated repeated\n", i)
		default:
			fmt.Fprintf(&sb, "line-%03d repeated café 🚀😀 accents e\u0301\n", i)
		}
	}
	fmt.Fprintf(&sb, "last line ending in emoji %s\n", strings.Repeat("😀", 20))
	return sb.String()
}

func TestBudgetDefaultsSetBudgetAnsiUnicodeParity(t *testing.T) {
	d := newSideDirs(t, "budget-defaults")
	logPath := writeSharedFile(t, d, "mixed.log", mixedBudgetLog())
	job := map[string]any{
		"jobId": "j-mixed", "pid": 4242, "sessionId": "budget", "command": "cmd",
		"startedAt": 1000, "endedAt": 5000, "exitCode": 0, "state": "exited", "logPath": logPath,
	}
	reqs := []map[string]any{
		req("fixture_insert_jobs", map[string]any{"jobs": []any{job}}),
		// Real merged defaults: bash budget 50 lines / head 15 / tail 35 / maxChars 6000.
		req("handle_status", map[string]any{"jobId": "j-mixed"}),
		req("handle_status", map[string]any{"__sessionId": "budget"}),
		req("handle_status", map[string]any{"jobId": "j-mixed", "tail_lines": 5}),
		req("handle_status", map[string]any{"jobId": "j-mixed", "cursor": 0, "tail_lines": 1000000}),
	}
	setAndStatus := func(args map[string]any) {
		reqs = append(reqs, req("fixture_set_budget", args))
		reqs = append(reqs, req("handle_status", map[string]any{"jobId": "j-mixed"}))
	}
	setAndStatus(map[string]any{"tool": "bash", "maxLines": 12, "headLines": 3, "tailLines": 4, "maxChars": nil})
	setAndStatus(map[string]any{"tool": "bash", "maxLines": 12, "headLines": 3, "tailLines": 4, "maxChars": 180})
	// Values around the single-line emoji tail cut: keep = maxChars - 48.
	for _, maxChars := range []int{49, 50, 51, 52, 67, 68, 69, 83, 120, 220, 500, 6000} {
		setAndStatus(map[string]any{"tool": "bash", "maxLines": 50, "headLines": 15, "tailLines": 35, "maxChars": maxChars})
	}
	// Setting another tool must not change bash's budget.
	reqs = append(reqs,
		req("fixture_set_budget", map[string]any{"tool": "grep", "maxLines": 3, "headLines": 1, "tailLines": 1}),
		req("handle_status", map[string]any{"jobId": "j-mixed"}),
	)
	goResps, bloodResps := runBoth(t, d, reqs)
	compareBudgetResponses(t, "budget-defaults", d, goResps, bloodResps)

	defaultText := resultText(t, mustResult(t, goResps[1]))
	if !strings.Contains(defaultText, "lines truncated") {
		t.Fatalf("default status did not truncate lines: %q", defaultText)
	}
	if strings.Contains(defaultText, "\x1b[") {
		t.Fatalf("default budgeted status retained ANSI escapes: %q", defaultText)
	}
	if !strings.Contains(defaultText, "repeated") {
		t.Fatalf("default status lost repeated lines content: %q", defaultText)
	}
	// Response index for maxChars=49: 5 initial + 2*(lines12 + lines12chars) + set_budget + status = 10.
	cutText := resultText(t, mustResult(t, goResps[10]))
	if !strings.Contains(cutText, "chars truncated") {
		t.Fatalf("maxChars=49 did not truncate chars: %q", cutText)
	}
	if !strings.Contains(cutText, "\uFFFD") {
		t.Fatalf("maxChars=49 surrogate cut did not emit replacement char: %q", cutText)
	}
}

func TestHugeLogLongLineBudgetParity(t *testing.T) {
	d := newSideDirs(t, "budget-huge")
	var multi strings.Builder
	for i := 0; i < 200; i++ {
		switch i % 5 {
		case 0:
			multi.WriteString("repeated-identical-line \x1b[31mALERT\x1b[0m café 🚀 " + strings.Repeat("abcé😀", 200) + "\n")
		case 1:
			multi.WriteString("repeated-identical-line \x1b[31mALERT\x1b[0m café 🚀 " + strings.Repeat("abcé😀", 200) + "\n")
		default:
			fmt.Fprintf(&multi, "multi-%03d ", i)
			multi.WriteString(strings.Repeat("abcé😀", 200))
			multi.WriteString(" tail\n")
		}
	}
	longLine := "HUGE " + strings.Repeat("x", 40000) + strings.Repeat("é🚀", 6000) + "\n"
	multiLog := writeSharedFile(t, d, "multi.log", multi.String())
	longLog := writeSharedFile(t, d, "long.log", longLine)
	jobs := []any{
		map[string]any{
			"jobId": "j-multi", "pid": 4242, "sessionId": "huge", "command": "cmd",
			"startedAt": 1000, "endedAt": 5000, "exitCode": 0, "state": "exited", "logPath": multiLog,
		},
		map[string]any{
			"jobId": "j-long", "pid": 4242, "sessionId": "huge", "command": "cmd",
			"startedAt": 2000, "endedAt": 5000, "exitCode": 0, "state": "exited", "logPath": longLog,
		},
	}
	reqs := []map[string]any{
		req("fixture_insert_jobs", map[string]any{"jobs": jobs}),
		req("handle_status", map[string]any{"jobId": "j-multi"}),
		req("handle_status", map[string]any{"jobId": "j-multi", "cursor": 0, "tail_lines": 1000}),
		req("handle_status", map[string]any{"jobId": "j-multi", "cursor": 60000, "tail_lines": 100}),
		req("handle_status", map[string]any{"jobId": "j-multi", "tail_lines": 1}),
		req("handle_status", map[string]any{"jobId": "j-long"}),
		req("handle_status", map[string]any{"jobId": "j-long", "tail_lines": 1}),
		req("handle_status", map[string]any{"jobId": "j-long", "cursor": 0, "tail_lines": 1000}),
		req("handle_status", map[string]any{"jobId": "j-long", "tail_lines": 0}),
	}
	// A large raw chunk with no char cap still takes the slow budget path
	// because the raw text exceeds BUDGET_FAST_PATH_MAX_BYTES (51200).
	reqs = append(reqs,
		req("fixture_set_budget", map[string]any{"tool": "bash", "maxLines": 200, "headLines": 100, "tailLines": 100}),
		req("handle_status", map[string]any{"jobId": "j-multi", "cursor": 0, "tail_lines": 1000}),
		req("handle_status", map[string]any{"jobId": "j-long"}),
	)
	goResps, bloodResps := runBoth(t, d, reqs)
	compareBudgetResponses(t, "budget-huge", d, goResps, bloodResps)

	multiText := resultText(t, mustResult(t, goResps[1]))
	if !strings.Contains(multiText, "truncated") || strings.Contains(multiText, "\x1b[") {
		t.Fatalf("multi huge status bad: %q", multiText)
	}
	if len(multiText) >= 20000 {
		t.Fatalf("multi huge status too large: %d", len(multiText))
	}
	longText := resultText(t, mustResult(t, goResps[5]))
	if !strings.Contains(longText, "chars truncated") || len(longText) >= 20000 {
		t.Fatalf("long line status bad (len=%d): %q", len(longText), longText)
	}
	noCap := resultText(t, mustResult(t, goResps[10]))
	if len(noCap) <= 51200 {
		t.Fatalf("no-cap slow budget path unexpectedly small: %d", len(noCap))
	}
	if strings.Contains(noCap, "\x1b[") {
		t.Fatalf("no-cap slow budget path retained ANSI escapes")
	}
}

func extractBody(text string) string {
	at := strings.Index(text, "\n\n")
	if at < 0 {
		return text
	}
	return text[at+2:]
}

func TestCursorContinuationToEOFParity(t *testing.T) {
	d := newSideDirs(t, "cursor-eof")
	var lines []string
	var sb strings.Builder
	for i := 0; i < 137; i++ {
		line := fmt.Sprintf("line-%04d repeated café 🚀 尾", i)
		if pad := i % 17; pad > 0 {
			line += " " + strings.Repeat("x", pad)
		}
		lines = append(lines, line)
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	logData := sb.String()
	size := len(logData)
	logPath := writeSharedFile(t, d, "cursor.log", logData)

	type pageSpec struct {
		reqIndex int
		seq      int
		cursor   int
		start    int
		count    int
		next     int
	}
	var reqs []map[string]any
	reqs = append(reqs, req("fixture_insert_jobs", map[string]any{"jobs": []any{map[string]any{
		"jobId": "j-cur", "pid": 4242, "sessionId": "cursor", "command": "cmd",
		"startedAt": 1000, "endedAt": 5000, "exitCode": 0, "state": "exited", "logPath": logPath,
	}}}))
	offsets := make([]int, len(lines)+1)
	for i := 0; i < len(lines); i++ {
		offsets[i+1] = offsets[i] + len(lines[i]) + 1
	}
	var pages []pageSpec
	for seq, tailLines := range []int{7, 1000} {
		limit := tailLines
		if limit > 42 {
			limit = 42 // default bash budget maxLines(50) - 8 header lines
		}
		for s := 0; s < len(lines); s += limit {
			e := s + limit
			if e > len(lines) {
				e = len(lines)
			}
			idx := len(reqs)
			reqs = append(reqs, req("handle_status", map[string]any{"jobId": "j-cur", "cursor": offsets[s], "tail_lines": tailLines}))
			pages = append(pages, pageSpec{reqIndex: idx, seq: seq, cursor: offsets[s], start: s, count: e - s, next: offsets[e]})
		}
	}
	eofIdx := len(reqs)
	reqs = append(reqs, req("handle_status", map[string]any{"jobId": "j-cur", "cursor": size, "tail_lines": 10}))
	goResps, bloodResps := runBoth(t, d, reqs)
	compareResponses(t, "cursor-eof", goResps, bloodResps)

	// Verify every page advanced exactly the expected bytes, and reassembling
	// both page sequences reproduces every line once in order (no loss/repeat).
	reassembled := make([][]string, 2)
	for i, ps := range pages {
		seq := ps.seq
		text := resultText(t, mustResult(t, goResps[ps.reqIndex]))
		wantNext := fmt.Sprintf("next_cursor: %d", ps.next)
		if !strings.Contains(text, wantNext) {
			t.Fatalf("page %d (seq %d) missing %q: %q", i, seq, wantNext, text)
		}
		body := extractBody(text)
		gotLines := strings.Split(body, "\n")
		wantLines := lines[ps.start : ps.start+ps.count]
		if len(gotLines) != len(wantLines) {
			t.Fatalf("page %d line count got=%d want=%d: %q", i, len(gotLines), len(wantLines), body)
		}
		for j := range wantLines {
			if gotLines[j] != wantLines[j] {
				t.Fatalf("page %d line %d = %q want %q", i, j, gotLines[j], wantLines[j])
			}
		}
		reassembled[seq] = append(reassembled[seq], gotLines...)
	}
	for seq, got := range reassembled {
		if len(got) != len(lines) {
			t.Fatalf("sequence %d reassembled %d lines, want %d", seq, len(got), len(lines))
		}
		for i := range lines {
			if got[i] != lines[i] {
				t.Fatalf("sequence %d line %d = %q want %q", seq, i, got[i], lines[i])
			}
		}
	}
	eofText := resultText(t, mustResult(t, goResps[eofIdx]))
	if !strings.Contains(eofText, fmt.Sprintf("next_cursor: %d", size)) ||
		!strings.Contains(eofText, "(no new log output)") ||
		strings.Contains(eofText, "output_truncated") {
		t.Fatalf("EOF cursor response bad: %q", eofText)
	}
}
