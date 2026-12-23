//go:build parityblood

package jsparity

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/jsjson"
	"github.com/groobybugs/cave-tools/go/internal/jsre"
)

// TestEngineLimitsWithinParity verifies parity right at supported boundaries.
func TestEngineLimitsWithinParity(t *testing.T) {
	pats := []string{
		strings.Repeat("(", 31) + "a" + strings.Repeat(")", 31),
		strings.Repeat("(?:", 31) + "a" + strings.Repeat(")", 31),
		strings.Repeat("(a)", 2000),
	}
	// Build n=16384 flat groups explicitly.
	pats = append(pats, strings.Repeat("(a)", 16384))

	for _, src := range pats {
		gre, gerr := jsre.Compile(src, "")
		if gerr != nil {
			t.Fatalf("expected Go compile ok for pattern len %d: %v", len(src), gerr)
		}
		pr := runProbe(t, "compile_cases", map[string]any{
			"cases": []patternCase{{Src: src, Flags: ""}},
		})
		if !pr.OK {
			t.Fatalf("compile_cases probe error: %s", pr.Error)
		}
		var rows []struct {
			OK        bool   `json:"ok"`
			NumSubexp uint64 `json:"num_subexp"`
			Error     string `json:"error"`
		}
		if err := json.Unmarshal(pr.Results, &rows); err != nil {
			t.Fatal(err)
		}
		if !rows[0].OK {
			t.Fatalf("Blood refused boundary pattern Go accepted (src len=%d): %s", len(src), rows[0].Error)
		}
		if rows[0].NumSubexp != uint64(gre.NumSubexp()) {
			t.Fatalf("num_subexp got %d want %d", rows[0].NumSubexp, gre.NumSubexp())
		}
		t.Logf("boundary OK: src len=%d numSubexp=%d", len(src), gre.NumSubexp())
	}
}

// TestKnownDifferencesExplicit exercises and verifies every documented difference
// from Go so none are hidden. Results are logged with exact inputs and outputs.
func TestKnownDifferencesExplicit(t *testing.T) {
	// 1. Group nesting depth: Blood regex parser PAT_DEPTH=32 refuses 32 nested groups;
	// Go accepts up to 999 nested plain groups.
	for _, n := range []int{32, 100} {
		src := strings.Repeat("(", n) + "a" + strings.Repeat(")", n)
		_, gerr := jsre.Compile(src, "")
		pr := runProbe(t, "compile_cases", map[string]any{"cases": []patternCase{{Src: src, Flags: ""}}})
		var rows []struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(pr.Results, &rows); err != nil {
			t.Fatal(err)
		}
		if gerr != nil {
			t.Fatalf("expected Go to accept n=%d, got %v", n, gerr)
		}
		if rows[0].OK {
			t.Fatalf("expected Blood PAT_DEPTH refusal for n=%d (otherwise update docs/report and remove limit note!)", n)
		}
		// Summarize Blood error message without dumping 100 '(' repeatedly.
		errSummary := rows[0].Error
		if strings.Contains(errSummary, "groups nest too deep") {
			errSummary = "<compile failed: Blood regex Refused reason \"groups nest too deep\">"
		}
		t.Logf("KNOWN DIFF 1 (nesting): input = strings.Repeat(\"(\", %d) + \"a\" + strings.Repeat(\")\", %d) (len %d): Go compile OK (NumSubexp=%d); Blood compile error (groups nest too deep, msg len %d; %s)",
			n, n, len(src), n, len(rows[0].Error), errSummary)
	}

	// 1b. Innermost \b adds one scoped (?-u:...) wrapper: nesting 31 with \b innermost.
	srcB := strings.Repeat("(", 31) + `\b` + strings.Repeat(")", 31)
	greB, gerrB := jsre.Compile(srcB, "")
	if gerrB != nil {
		t.Fatalf("Go compile 31 nest with \\b failed: %v", gerrB)
	}
	prB := runProbe(t, "compile_cases", map[string]any{"cases": []patternCase{{Src: srcB, Flags: ""}}})
	var rowB []struct {
		OK bool `json:"ok"`
	}
	_ = json.Unmarshal(prB.Results, &rowB)
	if rowB[0].OK {
		// If innermost \b happens to match compile within stack budget, assert match parity instead.
		c := suiteCase{Src: srcB, Flags: "", Inputs: []string{"a", " "}}
		got := runReSuite(t, []suiteCase{c}, 1)
		comparePatternSuite(t, c, got[0])
		t.Logf("KNOWN DIFF 1b note: nesting 31 with \\b innermost compiled OK in Blood (no diff)")
	} else {
		_ = greB
		t.Logf("KNOWN DIFF 1b (scoped wrapper adds parser frame): input = strings.Repeat(\"(\", 31) + `\\b` + strings.Repeat(\")\", 31): Go compile OK (NumSubexp=31); Blood compile fails (PAT_DEPTH exceeded)")
	}

	// 2. Capture count limit: Blood Runtime budget PAT_RUNTIME_CAPTURES=16384; Go accepts 16,385.
	srcCap := strings.Repeat("(a)", 16385)
	greCap, gerrCap := jsre.Compile(srcCap, "")
	if gerrCap != nil {
		t.Fatalf("expected Go accept 16385 flat groups: %v", gerrCap)
	}
	prCap := runProbe(t, "compile_cases", map[string]any{"cases": []patternCase{{Src: srcCap, Flags: ""}}})
	var rowsCap []struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(prCap.Results, &rowsCap); err != nil {
		t.Fatal(err)
	}
	if rowsCap[0].OK {
		t.Fatalf("expected Blood PAT_RUNTIME_CAPTURES refusal for 16385 groups (otherwise remove limit note)")
	}
	t.Logf("KNOWN DIFF 2 (captures): input = strings.Repeat(\"(a)\", 16385) (len %d bytes): Go compile OK (NumSubexp=%d); Blood compile fails (PAT_RUNTIME_CAPTURES 16384 exceeded; error msg length %d)", len(srcCap), greCap.NumSubexp(), len(rowsCap[0].Error))

	// 2b. Pattern length: Blood Runtime budget PAT_RUNTIME_BYTES=1048576; Go accepts longer literals.
	srcLong := strings.Repeat("a", 1048577)
	greLong, gerrLong := jsre.Compile(srcLong, "")
	if gerrLong != nil {
		t.Fatalf("expected Go accept 1,048,577-byte literal: %v", gerrLong)
	}
	prLong := runProbe(t, "compile_cases", map[string]any{"cases": []patternCase{{Src: srcLong, Flags: ""}}})
	var rowsLong []struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(prLong.Results, &rowsLong); err != nil {
		t.Fatal(err)
	}
	if rowsLong[0].OK {
		t.Fatalf("expected Blood PAT_RUNTIME_BYTES refusal for 1,048,577-byte pattern (otherwise remove limit note)")
	}
	t.Logf("KNOWN DIFF 2b (pattern length): input = strings.Repeat(\"a\", 1048577) (len 1048577 bytes): Go compile OK (NumSubexp=%d); Blood compile fails (PAT_RUNTIME_BYTES 1048576 exceeded; error suffix %q)", greLong.NumSubexp(), rowsLong[0].Error[len(rowsLong[0].Error)-40:])

	// 3. jsjson.Parse error text (accept/reject parity verified elsewhere).
	prJSON := runProbe(t, "jsjson_parse", map[string]any{"inputs": []string{"{} {}", "", "01", "{}x"}})
	var jrows []struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(prJSON.Results, &jrows); err != nil {
		t.Fatal(err)
	}
	for i, in := range []string{"{} {}", "", "01", "{}x"} {
		if jrows[i].OK {
			t.Fatalf("expected parse failure for %q", in)
		}
		_, gerr := jsjson.Parse(in)
		if gerr == nil {
			t.Fatalf("expected Go parse failure for %q", in)
		}
		t.Logf("KNOWN DIFF 3 (Parse error text): input %q -> Go err %q; Blood err.message %q (V8 SyntaxError wording)", in, gerr.Error(), jrows[i].Error)
	}

	// 4. Overflow float in std.json.Value: Go Parse returns float64(+Inf); Value.as_f64 returns None on Blood std.
	prOver := runProbe(t, "parse_num_detail", map[string]any{"inputs": []string{"1e400", "-1e400", "-0", "1.5"}})
	var drows []struct {
		OK           bool   `json:"ok"`
		StdAsF64None bool   `json:"std_as_f64_none"`
		VafKind      string `json:"vaf_kind"`
		Stringify    string `json:"stringify"`
	}
	if err := json.Unmarshal(prOver.Values, &drows); err != nil {
		t.Fatal(err)
	}
	if !drows[0].OK || !drows[0].StdAsF64None || drows[0].VafKind != "+inf" || drows[0].Stringify != "null" || drows[1].VafKind != "-inf" || drows[1].Stringify != "null" || drows[2].VafKind != "-0" || drows[2].Stringify != "0" {
		t.Fatalf("overflow/underflow detail contract failed: %+v", drows)
	}
	t.Logf("KNOWN DIFF 4 (overflow number representation): input `1e400` -> Go jsjson.Parse returns float64(+Inf) (math.IsInf=true); Blood parse returns std.json.Value.Number{text:\"1e400\"}: std Value.as_f64() = None, jsjson.value_as_f64() = +Inf, stringify(v) = %s", drows[0].Stringify)

	// 5. Inner regexp compile error text (Translate succeeded; Go RE2 parser rejects).
	innerCases := []patternCase{
		{Src: "a{2,1}", Flags: ""},
		{Src: "(?u)a", Flags: ""},
		{Src: "[z-a]", Flags: ""},
		{Src: `\u{110000}`, Flags: "u"},
	}
	for _, c := range innerCases {
		_, gerr := jsre.Compile(c.Src, c.Flags)
		pr := runProbe(t, "compile_cases", map[string]any{"cases": []patternCase{c}})
		var rr []struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(pr.Results, &rr); err != nil {
			t.Fatal(err)
		}
		if rr[0].OK || gerr == nil {
			t.Fatalf("expected inner compile error for %q flags %q: go=%v bloodOK=%v", c.Src, c.Flags, gerr, rr[0].OK)
		}
		t.Logf("KNOWN DIFF 5 (inner regexp error text): Compile(%q, %q) -> Go err %q ; Blood err %q (both reject; accept/reject matches)", c.Src, c.Flags, gerr.Error(), rr[0].Error)
	}
}

// TestMustCompileTrapParity verifies must_compile succeeds identically on valid patterns
// and traps (like Go panic) on invalid ones (checked via subprocess exit code).
func TestMustCompileTrapMatchesGoPanicSemantics(t *testing.T) {
	gre := jsre.MustCompile(`\s+`, "g")
	c := suiteCase{Src: `\s+`, Flags: "g", Inputs: []string{"a b\u00a0c", ""}}
	got := runReSuite(t, []suiteCase{c}, 1)
	comparePatternSuite(t, c, got[0])
	if gre == nil {
		t.Fatal("unreachable")
	}
	func() {
		defer func() {
			r := recover()
			if r == nil {
				t.Fatal("expected Go MustCompile to panic on invalid pattern")
			}
			t.Logf("Go MustCompile invalid pattern panics (value prefix: %.40q)", fmt.Sprint(r))
		}()
		_ = jsre.MustCompile(`(?=a)`, "")
	}()

	exitCode, stderr := runProbeTrapProcess(t, "must_compile_bad", map[string]any{"src": `(?=a)`, "flags": ""})
	if exitCode == 0 {
		t.Fatalf("expected Blood must_compile to trap on invalid pattern, exited 0")
	}
	t.Logf("Blood must_compile invalid pattern exits %d (trap), stderr: %s", exitCode, strings.TrimSpace(stderr))
}
