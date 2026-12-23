//go:build parityblood

package readparity

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeliveryKeyEquivalenceParity(t *testing.T) {
	resetBoth(t)
	root := fixtureRoot(t)
	p := filepath.Join(root, "dk.txt")
	mustWriteText(t, p, "dk alpha\ndk beta\ndk gamma\ndk delta\ndk epsilon\n")

	seqs := [][]map[string]any{
		// Omitted limit (200) equals explicit 200, "200", "2e2".
		{
			{"file_path": p, "__sessionId": "dk1"},
			{"file_path": p, "limit": 200, "__sessionId": "dk1"},
			{"file_path": p, "limit": "200", "__sessionId": "dk1"},
			{"file_path": p, "limit": "2e2", "__sessionId": "dk1"},
			{"file_path": p, "offset": 1, "__sessionId": "dk1"},
			{"file_path": p, "offset": true, "__sessionId": "dk1"}, // Number(true)=1 -> offset=1 key
		},
		// line_numbers non-bool "true" behaves as numbered=false in delivery key AND body.
		{
			{"file_path": p, "__sessionId": "dk2"},
			{"file_path": p, "line_numbers": "true", "__sessionId": "dk2"},
			{"file_path": p, "line_numbers": 1, "__sessionId": "dk2"},
			{"file_path": p, "line_numbers": true, "__sessionId": "dk2"},
			{"file_path": p, "line_numbers": true, "__sessionId": "dk2"},
		},
		// mode changes delivery key; bogus mode differs from full mode.
		{
			{"file_path": p, "mode": "full", "__sessionId": "dk3"},
			{"file_path": p, "mode": "bogus", "__sessionId": "dk3"},
			{"file_path": p, "mode": "bogus", "__sessionId": "dk3"},
			{"file_path": p, "mode": "signatures", "__sessionId": "dk3"},
			{"file_path": p, "mode": "aggressive", "__sessionId": "dk3"},
		},
		// offset 0 and NaN-ish values become 1 -> same delivery key.
		{
			{"file_path": p, "offset": 0, "__sessionId": "dk4"},
			{"file_path": p, "offset": "abc", "__sessionId": "dk4"},
			{"file_path": p, "offset": false, "__sessionId": "dk4"},
			{"file_path": p, "offset": []any{}, "__sessionId": "dk4"},
		},
		// Fractional offset/limit numbers in delivery key formatted by jsNumberString.
		{
			{"file_path": p, "offset": 0.5, "limit": 1.5, "__sessionId": "dk5"},
			{"file_path": p, "offset": 0.5, "limit": 1.5, "__sessionId": "dk5"},
			{"file_path": p, "offset": "0.5", "limit": "1.5", "__sessionId": "dk5"},
		},
		// __sessionId coercion: 42 and "42" share session; true and "true" share session.
		{
			{"file_path": p, "__sessionId": 42},
			{"file_path": p, "__sessionId": "42"},
			{"file_path": p, "__sessionId": true},
			{"file_path": p, "__sessionId": "true"},
		},
	}
	for i, seq := range seqs {
		for _, args := range seq {
			checkHandle(t, nil, args)
		}
		checkStats(t, nil)
		t.Logf("delivery key seq %d verified", i)
	}
}

func TestUppercaseExtAndMissingSlashPathsParity(t *testing.T) {
	resetBoth(t)
	root := fixtureRoot(t)
	mustWriteBytes(t, filepath.Join(root, "U.PDF"), []byte("%PDF-1.4\nupper\n"))
	mustWriteBytes(t, filepath.Join(root, "U.PNG"), []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2})
	mustWriteBytes(t, filepath.Join(root, "U.SVG"), []byte("<svg/>"))
	mustWriteBytes(t, filepath.Join(root, "U.ZIP"), []byte("plain ascii in uppercase zip"))
	mustWriteText(t, filepath.Join(root, "sub", "keep.txt"), "keep\n")

	steps := []step{
		readStep(map[string]any{"file_path": "$ROOT/U.PDF"}),
		readStep(map[string]any{"file_path": "$ROOT/U.PDF"}),
		readStep(map[string]any{"file_path": "$ROOT/U.PNG"}),
		readStep(map[string]any{"file_path": "$ROOT/U.SVG"}),
		readStep(map[string]any{"file_path": "$ROOT/U.ZIP"}),
		// Missing paths with odd shapes -> suggestions via nodeDirname/nodeBasename.
		readStep(map[string]any{"file_path": "$ROOT/sub/keep.txt/missing-child.txt", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/sub/missing-trailing/", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT//sub//missing-double", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/./sub/./missing-dot", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/sub/../sub/missing-dotdot", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/.hidden", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/.../missing", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/sub/keep", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/sub/KE", "force": true}),
	}
	runSteps(t, root, steps)
}

func TestDiffFallbackLCSLimitParity(t *testing.T) {
	resetBoth(t)
	root := fixtureRoot(t)
	// Build files whose diff is large enough that unifiedDiff returns nil (LCS
	// cell cap) OR ratio >= 0.4, verifying both sides fall back to full output.
	lines1 := make([]string, 4000)
	for i := range lines1 {
		lines1[i] = fmt.Sprintf("orig line %d value %d", i, i*13)
	}
	mustWriteText(t, filepath.Join(root, "lcs.txt"), strings.Join(lines1, "\n"))

	r := randFromSeed(4242)
	lines2 := make([]string, len(lines1))
	for i := range lines1 {
		lines2[i] = lines1[i]
	}
	// Shuffle order and edit heavily so LCS matrix explodes.
	r.Shuffle(len(lines2), func(i, j int) { lines2[i], lines2[j] = lines2[j], lines2[i] })

	s := "lcs-sess"
	checkHandle(t, nil, map[string]any{"file_path": filepath.Join(root, "lcs.txt"), "__sessionId": s})
	mustWriteText(t, filepath.Join(root, "lcs.txt"), strings.Join(lines2, "\n"))
	out := resultTextFromJSON(t, checkHandle(t, nil, map[string]any{"file_path": filepath.Join(root, "lcs.txt"), "__sessionId": s}))
	t.Logf("shuffled large diff prefix: %.60q", out)
	checkHandle(t, nil, map[string]any{"file_path": filepath.Join(root, "lcs.txt"), "__sessionId": s})
	checkStats(t, nil)
}

func randFromSeed(s int64) *rand.Rand { return rand.New(rand.NewSource(s)) }

func TestVeryLargeTextFileAndModesParity(t *testing.T) {
	resetBoth(t)
	root := fixtureRoot(t)
	// 12 MB file.
	p := filepath.Join(root, "twelve-mb.txt")
	mustWriteBytes(t, p, exactSizeContent(12*1024*1024, 5))
	for _, a := range []map[string]any{
		{"file_path": p, "__sessionId": "big12"},
		{"file_path": p, "offset": 2000, "limit": 25, "__sessionId": "big12"},
		{"file_path": p, "offset": 2000, "limit": 25, "__sessionId": "big12"},
		{"file_path": p, "offset": 999999, "limit": 25, "__sessionId": "big12"},
		{"file_path": p, "mode": "aggressive", "__sessionId": "big12-agg"},
	} {
		checkHandle(t, nil, a)
	}
	checkStats(t, nil)
}
