//go:build parityblood

package editengine

import (
	"testing"
)

func TestParityCoverageGaps(t *testing.T) {
	envOn := map[string]string{}
	var reqs []probeReq
	addBoth := func(c, f, ns string) {
		for _, all := range []bool{false, true} {
			reqs = append(reqs, probeReq{Fn: "find_replacement", Env: envOn, S1: c, S2: f, B1: all})
			reqs = append(reqs, probeReq{Fn: "compute_edit_result", Env: envOn, S1: c, S2: f, S3: ns, B1: all})
		}
	}

	// blockAnchor single candidate: maxLen == 0 middle line and levenshtein with empty aUnits,
	// plus single-candidate similarity below threshold.
	addBoth("START\n   \n\nshort\nEND\n", "START\n\t\nzzzz\nlongerMidLineHere\nEND", "NEW")

	// blockAnchor single candidate with empty originalLine lev path.
	addBoth("START\n   \nab\nEND\n", "START\n\t\na\nEND", "NEW")

	// blockAnchor multi candidate: maxLen == 0 in multi loop and maxSimilarity < 0.65 return nil.
	twoBlocks := "START\n   \n\nshort\nEND\nsep1\nSTART\n   \n\nshort\nEND\n"
	addBoth(twoBlocks, "START\n\t\nzzzz\nlongerMidLineHere\nEND", "NEW")

	// blockAnchor multi candidate with searchBlockSize == 2 (from trailing newline quirk):
	// linesToCheck <= 0 multi else branch (similarity = 1.0), tie-breaking and spanOf in multi branch.
	addBoth("START\nx\nEND\nSEP\nSTART\ny\nEND\n", "START\nEND\n", "Z")
	addBoth("START\n  abcdefg\n  hijk\nEND\nSEP\nSTART\n  abcde1g\n  h1jk\nEND\n",
		"START\n  abcdefg\n  hijk\nEND\n", "Z")

	// ComputeEditResult fuzzy unchanged (updated == source) after fuzzy match.
	addBoth("foo   bar\n", "foo\tbar", "foo   bar")
	addBoth("foo   bar\r\n", "foo\tbar", "foo   bar\r")
	addBoth("a   b\r\nc   d\r\n", "a\tb\nc\td", "a   b\r\nc   d")

	assertParity(t, reqs)
}
