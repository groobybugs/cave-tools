//go:build parityblood

package editengine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/groobybugs/cave-tools/go/internal/tools"
)

func canonicalJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("canonical marshal: %v", err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, b); err != nil {
		t.Fatalf("compact json: %v", err)
	}
	return compact.Bytes()
}

func measureParity(t *testing.T, label string, req probeReq, budget time.Duration) time.Duration {
	t.Helper()
	req = normalizeReq(req)
	goStart := time.Now()
	want := callGo(req)
	goElapsed := time.Since(goStart)

	bloodStart := time.Now()
	got := runBlood(t, []probeReq{req})[0]
	bloodElapsed := time.Since(bloodStart)

	if !reflect.DeepEqual(want, got) {
		// Report sizes without dumping megabytes.
		wb := canonicalJSON(t, want)
		gb := canonicalJSON(t, got)
		t.Fatalf("large parity mismatch %s: goJSON=%d bytes bloodJSON=%d bytes (deep equal false)", label, len(wb), len(gb))
	}
	fmt.Printf("LARGE %-48s go=%-12v blood=%-12v (budget %v)\n", label, goElapsed, bloodElapsed, budget)
	if bloodElapsed > budget {
		t.Fatalf("%s blood took %v > budget %v", label, bloodElapsed, budget)
	}
	return bloodElapsed
}

func TestParityLarge5MBExactAndLinear(t *testing.T) {
	// 1. 5 MB self-similar non-matching needle: naive substring search would be O(n*m) (~5e9 char compares).
	hayA := strings.Repeat("a", 5_000_000)
	needleA := strings.Repeat("a", 4095) + "b"
	measureParity(t, "find_occurrences 5MB self-similar needle miss", probeReq{Fn: "find_occurrences", S1: hayA, S2: needleA}, 15*time.Second)

	// 2. 5 MB with many non-overlapping matches -> replaceAll forward splice.
	unit := "const value = 1234; // padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding padding pad\n"
	repeat := 5_000_000 / len(unit) // ~16k matches on a 5 MB input
	hayMany := strings.Repeat(unit, repeat)
	measureParity(t, "compute_edit replaceAll ~16k matches 5MB", probeReq{Fn: "compute_edit", S1: hayMany, S2: "value", S3: "VAL", B1: true}, 30*time.Second)
	measureParity(t, "find_occurrences ~16k matches 5MB", probeReq{Fn: "find_occurrences", S1: hayMany, S2: "value"}, 20*time.Second)

	// 3. 5 MB non-ASCII mixed string normalization + unicode tier offset mapping + CRLF view mapping.
	var uniB strings.Builder
	for uniB.Len() < 5_100_000 {
		uniB.WriteString("x‘y’—z“w”\u00a0αβγ😀\r\n")
	}
	hayUni := uniB.String()
	hayUni = hayUni[:5_000_000]
	for !utf8.ValidString(hayUni) {
		hayUni = hayUni[:len(hayUni)-1]
	}
	measureParity(t, "normalize_for_match 5MB non-ASCII", probeReq{Fn: "normalize_for_match", S1: hayUni}, 15*time.Second)
	// Find a substring of normalized text with straight quotes/dashes to hit unicode tier near end.
	var uniOld string
	// Extract last 40 bytes rune-aligned of normalized text to build an oldString that matches unicode tier.
	normTail := tools.NormalizeForMatch(hayUni[len(hayUni)-120:])
	uniOld = strings.TrimRight(normTail, "\r\n")
	if len(uniOld) > 0 {
		measureParity(t, "compute_edit unicode tier 5MB CRLF map", probeReq{Fn: "compute_edit", S1: hayUni, S2: uniOld, S3: "REPLACED\nLINE", B1: false}, 25*time.Second)
	}

	// 4. 5 MB multi-line file for EOL/line/checksum/range/move functions.
	var mlB strings.Builder
	for mlB.Len() < 5_000_000 {
		mlB.WriteString("line αβγ with some text here 123456\r\n")
	}
	ml := mlB.String()
	measureParity(t, "to_lf_lines 5MB CRLF", probeReq{Fn: "to_lf_lines", S1: ml}, 20*time.Second)
	measureParity(t, "line_ending 5MB", probeReq{Fn: "line_ending", S1: ml, S2: "\n"}, 15*time.Second)
	lines := tools.ToLfLines(ml)
	cs := tools.RangeChecksum(lines, 1000, 1010)
	measureParity(t, "range_checksum middle 10 of ~140k lines", probeReq{Fn: "range_checksum", Lines1: lines, I1: 1000, I2: 1010}, 15*time.Second)
	measureParity(t, "verify_range_checksum ok 5MB", probeReq{Fn: "verify_range_checksum", S1: ml, I1: 1000, I2: 1010, S2: cs}, 20*time.Second)
	measureParity(t, "verify_range_checksum mismatch 5MB", probeReq{Fn: "verify_range_checksum", S1: ml, I1: 1000, I2: 1010, S2: "ffffffff"}, 20*time.Second)
	measureParity(t, "apply_range_edit middle 5MB", probeReq{Fn: "apply_range_edit", S1: ml, I1: 50000, I2: 50003, S2: "A\nB"}, 25*time.Second)
	measureParity(t, "apply_move_lines middle 5MB", probeReq{Fn: "apply_move_lines", S1: ml, I1: 100, I2: 110, I3: 150000}, 25*time.Second)

	// 5. Fuzzy disabled strict miss on 5MB (pure linear).
	envOff := map[string]string{"CAVE_TOOLS_FUZZY_EDIT": "0"}
	measureParity(t, "find_replacement fuzzy-off miss 5MB", probeReq{Fn: "find_replacement", Env: envOff, S1: ml, S2: "nonexistent_token_xyz", B1: false}, 15*time.Second)

	// 6. Fuzzy enabled 5MB (few very long lines so all 9 replacers execute and miss quickly).
	fewLineSrc := strings.Repeat("abcde fghij klmno pqrst ", 5_000_000/24) + "\nsecond line\nthird line"
	measureParity(t, "compute_edit_result fuzzy-on miss 5MB few-lines", probeReq{Fn: "compute_edit_result", Env: map[string]string{}, S1: fewLineSrc, S2: "zzz www", S3: "new", B1: false}, 40*time.Second)

	// 7. Fuzzy enabled whitespaceNormalized hit on 5MB many-line file.
	hitSrc := strings.Repeat("package main // filler line text\n", 170_000) + "prefix const   x   =   1; suffix\n"
	measureParity(t, "find_replacement fuzzy ws-normalized hit ~5MB", probeReq{Fn: "find_replacement", Env: map[string]string{}, S1: hitSrc, S2: "const x = 1;", B1: false}, 40*time.Second)

	// 8. Duplicate candidate stress in fuzzy chain: multiOccurrenceReplacer produces many duplicate candidates.
	// Only reachable when earlier replacers reject; verify identical behavior and bounded time.
	dupSrc := strings.Repeat("ab", 100_000)
	measureParity(t, "find_replacement duplicate candidates", probeReq{Fn: "find_replacement", Env: map[string]string{}, S1: dupSrc, S2: "ab", B1: true}, 20*time.Second)
}

func TestParityLinearScalingCheck(t *testing.T) {
	// Measure 1MB, 2.5MB and 5MB on operations where Go is linear and assert rough linear scaling.
	build := func(sizeBytes int) string {
		return strings.Repeat("alpha beta gamma delta epsilon zeta eta\n", sizeBytes/35+1)[:sizeBytes]
	}
	sizes := []struct {
		label string
		bytes int
	}{{"1MB", 1_000_000}, {"2.5MB", 2_500_000}, {"5MB", 5_000_000}}
	for _, fn := range []string{"normalize_for_match", "find_line_occurrences", "match_view", "line_ending", "apply_range_edit"} {
		times := make([]time.Duration, len(sizes))
		for si, sz := range sizes {
			s := build(sz.bytes)
			var req probeReq
			switch fn {
			case "normalize_for_match":
				req = probeReq{Fn: fn, S1: s}
			case "find_line_occurrences":
				req = probeReq{Fn: fn, S1: s, S2: "gamma"}
			case "match_view":
				req = probeReq{Fn: fn, S1: s, S2: "gamma delta", S3: "X\nY"}
			case "line_ending":
				req = probeReq{Fn: fn, S1: s, S2: "\n"}
			case "apply_range_edit":
				req = probeReq{Fn: fn, S1: s, I1: 100, I2: 102, S2: "new\nline"}
			}
			req = normalizeReq(req)
			want := callGo(req)
			start := time.Now()
			got := runBlood(t, []probeReq{req})[0]
			times[si] = time.Since(start)
			if !reflect.DeepEqual(want, got) {
				t.Fatalf("scaling parity mismatch fn=%s size=%s", fn, sz.label)
			}
		}
		ratio := float64(times[2]) / float64(times[0])
		fmt.Printf("SCALING %-24s 1MB=%-12v 2.5MB=%-12v 5MB=%-12v ratio(5MB/1MB)=%.2fx (linear ~5x, quadratic ~25x)\n",
			fn, times[0], times[1], times[2], ratio)
		// Quadratic would be ~25x; allow generous CI jitter ceiling of 10x.
		if ratio > 10.0 && times[2] > 200*time.Millisecond {
			t.Fatalf("quadratic scaling suspected for %s: ratio=%.2f (>10x)", fn, ratio)
		}
	}
}
