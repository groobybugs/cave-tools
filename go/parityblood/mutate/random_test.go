//go:build parityblood

package mutateparity

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/tools"
)

const randomSeed2026 int64 = 0xCAFEBABE2026

func TestRandomParity(t *testing.T) {
	probe := startProbe(t)
	rng := rand.New(rand.NewSource(randomSeed2026))
	const total = 2400
	for i := 0; i < total; i++ {
		var spec caseSpec
		switch n := i % 12; {
		case n < 3:
			spec = randomWriteCase(rng, i)
		case n == 3:
			spec = randomInvalidateCase(rng, i)
		case n < 8:
			spec = randomEditCase(rng, i)
		default:
			spec = randomPatchCase(rng, i)
		}
		spec.Name = fmt.Sprintf("random[%d] %s", i, spec.Tool)
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("%s panic: %v\nargs=%s\nfixtures=%s", spec.Name, r, jsonString(spec.Args), jsonString(spec.Fixtures))
				}
			}()
			runCase(t, probe, spec)
		}()
	}
	t.Logf("random parity: %d seeded cases (seed %d) across all tools", total, randomSeed2026)
}

var randomNames = []string{"a.txt", "b.txt", "c.txt", "sub/a.txt", "sub/b.txt", "d/e.txt"}

func randomEOL(rng *rand.Rand) string {
	switch rng.Intn(6) {
	case 0, 1:
		return "\r\n"
	case 2:
		return "\n"
	default:
		return "\n"
	}
}

func randomLines(rng *rand.Rand, max int) []string {
	pool := []string{"alpha", "beta", "gamma", "foo", "bar", "baz", "  indented", "tab\t", "quoted 'x'", "curly ‘a’", "dash—", "one", "two", "three", "", "😀emoji"}
	n := rng.Intn(max + 1)
	out := make([]string, n)
	for i := range out {
		out[i] = pool[rng.Intn(len(pool))]
	}
	return out
}

func randomText(rng *rand.Rand) string {
	lines := randomLines(rng, 5)
	eol := randomEOL(rng)
	body := strings.Join(lines, eol)
	if len(lines) > 0 && rng.Intn(4) != 0 {
		body += eol
	}
	if rng.Intn(8) == 0 {
		body = "\uFEFF" + body
	}
	return body
}

func maybeBadPath(rng *rand.Rand, name string) any {
	switch rng.Intn(20) {
	case 0:
		return nil
	case 1:
		return 5.0
	case 2:
		return true
	default:
		return name
	}
}

func randomJsonValue(rng *rand.Rand, depth int) any {
	switch rng.Intn(9) {
	case 0:
		return nil
	case 1:
		return rng.Intn(2) == 0
	case 2:
		return float64(rng.Intn(1000)-100) / float64([]int{1, 10, 100}[rng.Intn(3)])
	case 3:
		return []string{"", "x", "abc", "😀", "€€€", "  ", "İİİ", "1e-7"}[rng.Intn(8)]
	case 4:
		return float64(0)
	case 5:
		return math.Copysign(0, -1)
	case 6:
		if depth > 0 {
			return []any{randomJsonValue(rng, depth-1), randomJsonValue(rng, depth-1)}
		}
		return "x"
	case 7:
		if depth > 0 {
			return map[string]any{"k": randomJsonValue(rng, depth-1)}
		}
		return 1.0
	default:
		return []string{"a", "b", "alpha", "beta", "line1", "line2", "function myFunction() {"}[rng.Intn(7)]
	}
}

func randomWriteCase(rng *rand.Rand, i int) caseSpec {
	name := randomNames[rng.Intn(len(randomNames))]
	var fixtures []fixture
	if rng.Intn(2) == 0 {
		content := randomText(rng)
		mode := os.FileMode(0o644)
		if rng.Intn(8) == 0 {
			mode = os.FileMode(0o600)
		}
		fixtures = append(fixtures, fixture{Path: name, Content: content, Mode: mode})
	}
	args := map[string]any{}
	if rng.Intn(12) == 0 {
		args["file_path"] = maybeBadPath(rng, name)
	} else if rng.Intn(20) == 0 {
		delete(args, "file_path")
	} else {
		args["file_path"] = name
	}
	switch rng.Intn(8) {
	case 0:
		// no content
	case 1:
		args["content"] = nil
	case 2:
		args["content"] = 5.0
	case 3:
		args["content"] = randomText(rng)
	case 4:
		args["content"] = ""
	default:
		args["content"] = randomText(rng)
	}
	switch rng.Intn(6) {
	case 0:
		args["truncate"] = true
	case 1:
		args["truncate"] = false
	case 2:
		args["truncate"] = 1.0
	}
	if i%50 == 0 {
		fixtures = append(fixtures, fixture{Path: "blocked", Kind: "dir"})
		args["file_path"] = "blocked"
		args["content"] = "x"
	}
	return caseSpec{Tool: "write", Args: args, Fixtures: fixtures}
}

func randomInvalidateCase(rng *rand.Rand, i int) caseSpec {
	var args map[string]any
	switch rng.Intn(10) {
	case 0:
		args = map[string]any{}
	case 1:
		args = map[string]any{"file_paths": randomJsonValue(rng, 1)}
	default:
		n := rng.Intn(5)
		items := make([]any, n)
		for j := range items {
			switch rng.Intn(5) {
			case 0:
				items[j] = randomNames[rng.Intn(len(randomNames))]
			case 1:
				items[j] = ""
			default:
				items[j] = randomJsonValue(rng, 1)
			}
		}
		args = map[string]any{"file_paths": items}
	}
	fixtures := []fixture{fileFixture("a.txt", "keep a"), fileFixture("b.txt", "keep b")}
	return caseSpec{Tool: "invalidate", Args: args, Fixtures: fixtures}
}

func randomMaybeNumber(rng *rand.Rand, lo, hi int) any {
	switch rng.Intn(16) {
	case 0:
		return nil
	case 1:
		return "1"
	case 2:
		return float64(lo) + 0.5
	case 3:
		return float64(hi + 10)
	default:
		return float64(lo + rng.Intn(hi-lo+1))
	}
}

func randomEditCase(rng *rand.Rand, i int) caseSpec {
	name := randomNames[rng.Intn(len(randomNames))]
	content := randomText(rng)
	var fixtures []fixture
	useSymlink := false
	isBinary := false
	missing := false
	switch rng.Intn(20) {
	case 0:
		missing = true
	case 1:
		isBinary = true
	case 2:
		useSymlink = true
	}
	effective := content
	if isBinary {
		fixtures = append(fixtures, fileFixture(name, "abc\xff\xfe\n"))
		effective = "abc\n"
	} else if useSymlink {
		target := name + ".target"
		fixtures = append(fixtures, fileFixture(target, content))
		fixtures = append(fixtures, fixture{Path: name, Kind: "symlink", Target: target})
	} else if !missing {
		fixtures = append(fixtures, fileFixture(name, content))
	}
	// Also create sub directory for path spellings that traverse it.
	if strings.HasPrefix(name, "sub/") {
		fixtures = append(fixtures, fixture{Path: "sub", Kind: "dir"})
	}

	envMode := "enforce"
	switch rng.Intn(10) {
	case 0, 1:
		envMode = "strict"
	case 2:
		envMode = "off"
	case 3:
		envMode = "hint"
	}
	env := map[string]string{"CAVE_TOOLS_MODE": envMode}
	if rng.Intn(7) == 0 {
		env["CAVE_TOOLS_FUZZY_EDIT"] = "0"
	}
	args := map[string]any{}
	if rng.Intn(10) == 0 {
		args["path"] = name
	} else if rng.Intn(15) != 0 {
		args["file_path"] = maybeBadPath(rng, name)
	}
	mode := rng.Intn(100)
	switch {
	case mode < 50:
		randomEditStringFields(rng, args, effective)
	case mode < 75:
		randomEditRangeFields(rng, args, effective)
	case mode < 90:
		randomEditMoveFields(rng, args, effective)
	default:
		randomEditBatchFields(rng, args, effective, name)
	}
	// Occasionally add a stray top-level mode field next to batch or wrong types.
	if rng.Intn(25) == 0 {
		args["expected_hash"] = randomJsonValue(rng, 1)
	}
	if rng.Intn(30) == 0 {
		args["edits"] = randomJsonValue(rng, 1)
	}
	return caseSpec{Tool: "edit", Args: args, Env: env, Fixtures: fixtures}
}

func randomHashValue(rng *rand.Rand, content string) any {
	full := compression.HashContent([]byte(content))
	switch rng.Intn(12) {
	case 0:
		return nil
	case 1:
		return full
	case 2:
		return full[:8+rng.Intn(8)]
	case 3:
		return strings.ToUpper(full[:12])
	case 4:
		return "  " + full[:16] + " "
	case 5:
		return "deadbeefdeadbeef"
	case 6:
		return strings.Repeat("0", 64)
	case 7:
		return "abc"
	case 8:
		return "€€€"
	case 9:
		return map[string]any{}
	case 10:
		return []any{1.0, nil, "x"}
	default:
		return 1e-7
	}
}

func randomChecksumValue(rng *rand.Rand, content string, start, end int) any {
	lines := strings.Split(content, "\n")
	valid := tools.RangeChecksum(lines, start, end)
	switch rng.Intn(10) {
	case 0:
		return nil
	case 1, 2, 3:
		return valid
	case 4:
		return "ffffffff"
	case 5:
		return "   "
	case 6:
		return []any{1.0, 2.0}
	case 7:
		return map[string]any{}
	case 8:
		return 42.0
	default:
		return "ΑΣΑΣΑΣ"
	}
}

func randomEditStringFields(rng *rand.Rand, args map[string]any, content string) {
	lines := strings.Split(strings.TrimPrefix(content, "\uFEFF"), "\n")
	var old string
	switch rng.Intn(5) {
	case 0:
		old = ""
	case 1:
		old = "missing-token"
	case 2:
		old = "alpha"
	case 3:
		if len(lines) > 0 {
			old = lines[rng.Intn(len(lines))]
		}
	default:
		if len(lines) > 1 {
			a := rng.Intn(len(lines))
			b := a + 1 + rng.Intn(len(lines)-a)
			old = strings.Join(lines[a:b], "\n")
		}
	}
	if strings.Contains(content, "’") || strings.Contains(content, "—") {
		old = strings.NewReplacer("’", "'", "“", "\"", "”", "\"", "—", "-").Replace(old)
	}
	args["old_string"] = old
	switch rng.Intn(5) {
	case 0:
		args["new_string"] = ""
	case 1:
		args["new_string"] = old
	case 2:
		args["new_string"] = 5.0
	case 3:
		args["new_string"] = nil
	default:
		args["new_string"] = randomText(rng)
	}
	switch rng.Intn(4) {
	case 0:
		args["replace_all"] = true
	case 1:
		args["replace_all"] = 1.0
	}
	if rng.Intn(3) == 0 {
		args["expected_hash"] = randomHashValue(rng, content)
	}
}

func randomEditRangeFields(rng *rand.Rand, args map[string]any, content string) {
	start := 1 + rng.Intn(6)
	end := start - 1 + rng.Intn(4)
	if rng.Intn(5) == 0 {
		args["start_line"] = randomMaybeNumber(rng, 1, 5)
	} else if rng.Intn(12) != 0 {
		args["start_line"] = float64(start)
	}
	if rng.Intn(5) == 0 {
		args["end_line"] = randomMaybeNumber(rng, 1, 6)
	} else if rng.Intn(12) != 0 {
		args["end_line"] = float64(end)
	}
	if rng.Intn(5) == 0 {
		args["delete"] = true
	} else if rng.Intn(9) == 0 {
		args["delete"] = false
	}
	if args["delete"] != true {
		switch rng.Intn(8) {
		case 0:
			// omit content
		case 1:
			args["content"] = nil
		case 2:
			args["content"] = 5.0
		default:
			args["content"] = strings.Join(randomLines(rng, 3), "\n")
		}
	}
	if rng.Intn(3) == 0 {
		args["expected_range_checksum"] = randomChecksumValue(rng, content, start, end)
	}
	if rng.Intn(4) == 0 {
		args["expected_hash"] = randomHashValue(rng, content)
	}
}

func randomEditMoveFields(rng *rand.Rand, args map[string]any, content string) {
	start := 1 + rng.Intn(5)
	end := start + rng.Intn(3)
	insert := 1 + rng.Intn(6)
	if rng.Intn(5) == 0 {
		args["start_line"] = randomMaybeNumber(rng, 1, 5)
	} else {
		args["start_line"] = float64(start)
	}
	if rng.Intn(5) == 0 {
		args["end_line"] = randomMaybeNumber(rng, 1, 6)
	} else {
		args["end_line"] = float64(end)
	}
	if rng.Intn(5) == 0 {
		args["insert_before"] = randomMaybeNumber(rng, 1, 6)
	} else {
		args["insert_before"] = float64(insert)
	}
	if rng.Intn(3) == 0 {
		args["expected_range_checksum"] = randomChecksumValue(rng, content, start, end)
	}
	if rng.Intn(4) == 0 {
		args["expected_hash"] = randomHashValue(rng, content)
	}
}

func randomEditBatchFields(rng *rand.Rand, args map[string]any, content, name string) {
	n := rng.Intn(4)
	items := make([]any, 0, n)
	for j := 0; j < n; j++ {
		item := map[string]any{}
		if rng.Intn(2) == 0 {
			item["file_path"] = name
		} else if rng.Intn(10) == 0 {
			item["file_path"] = ""
		}
		switch rng.Intn(4) {
		case 0:
			item["old_string"] = []string{"alpha", "beta", "missing", ""}[rng.Intn(4)]
			item["new_string"] = randomText(rng)
			if rng.Intn(3) == 0 {
				item["replace_all"] = true
			}
		case 1:
			s := 1 + rng.Intn(4)
			e := s - 1 + rng.Intn(3)
			item["start_line"] = float64(s)
			item["end_line"] = float64(e)
			if rng.Intn(4) == 0 {
				item["delete"] = true
			} else {
				item["content"] = strings.Join(randomLines(rng, 2), "\n")
			}
			if rng.Intn(3) == 0 {
				item["expected_range_checksum"] = randomChecksumValue(rng, content, s, e)
			}
		case 2:
			s := 1 + rng.Intn(4)
			e := s + rng.Intn(2)
			item["start_line"] = float64(s)
			item["end_line"] = float64(e)
			item["insert_before"] = float64(1 + rng.Intn(5))
		default:
			item["file_path"] = 5.0
		}
		if rng.Intn(2) == 0 {
			args["file_path"] = name
		}
		if rng.Intn(5) == 0 {
			args["expected_hash"] = randomHashValue(rng, content)
		}
		items = append(items, item)
	}
	args["edits"] = items
}

func randomPatchCase(rng *rand.Rand, i int) caseSpec {
	fixturesByName := map[string]*fixture{}
	addFixture := func(name, content string, mode uint32) {
		f := fixture{Path: name, Content: content}
		fixturesByName[name] = &f
	}
	// Pre-create two random files so update/delete hunk generators can pick them.
	names := []string{"a.txt", "b.txt", "sub/c.txt"}
	for _, name := range names {
		if rng.Intn(2) == 0 {
			content := randomText(rng)
			if rng.Intn(15) == 0 {
				content = "abc\xff\n"
			}
			addFixture(name, content, 0o644)
		}
	}
	if rng.Intn(3) == 0 {
		fixturesByName["adir"] = &fixture{Path: "adir", Kind: "dir", Mode: 0o755}
	}
	if rng.Intn(4) == 0 {
		fixturesByName["target.txt"] = &fixture{Path: "target.txt", Content: randomText(rng)}
		fixturesByName["sym.txt"] = &fixture{Path: "sym.txt", Kind: "symlink", Target: "target.txt"}
	}
	// Keep fixture creation order deterministic: files, dirs, symlinks.
	var fixtures []fixture
	for _, name := range names {
		if f := fixturesByName[name]; f != nil {
			fixtures = append(fixtures, *f)
		}
	}
	seenSym := false
	for _, name := range []string{"target.txt", "sym.txt", "adir"} {
		if f := fixturesByName[name]; f != nil {
			if f.Kind == "symlink" && seenSym {
				continue
			}
			fixtures = append(fixtures, *f)
			if f.Kind == "symlink" {
				seenSym = true
			}
		}
	}
	// Ensure update chunks can read fixture content by name.
	getContent := func(name string) string {
		if f := fixturesByName[name]; f != nil {
			if f.Kind == "symlink" {
				return fixturesByName[f.Target].Content
			}
			return f.Content
		}
		return ""
	}
	getPath := func() string {
		pool := []string{"a.txt", "b.txt", "sub/c.txt", "new.txt", "newdir/n.txt", "sym.txt", "adir"}
		if rng.Intn(12) == 0 {
			return pool[rng.Intn(len(pool))]
		}
		return pool[rng.Intn(len(pool))]
	}
	var patch strings.Builder
	patch.WriteString("*** Begin Patch\n")
	if rng.Intn(12) == 0 {
		patch.WriteString("*** Environment ID: remote\n")
	}
	hunks := 1 + rng.Intn(3)
	for h := 0; h < hunks; h++ {
		switch rng.Intn(10) {
		case 0, 1, 2:
			target := getPath()
			patch.WriteString("*** Add File: " + target + "\n")
			lines := randomLines(rng, 3)
			if rng.Intn(8) == 0 {
				patch.WriteString("+hidden\xff\n")
			}
			for _, line := range lines {
				if rng.Intn(20) == 0 {
					patch.WriteString("not-plus-" + line + "\n")
				} else {
					patch.WriteString("+" + line + "\n")
				}
			}
			if rng.Intn(10) == 0 {
				patch.WriteString("\n")
			}
		case 3, 4:
			target := getPath()
			patch.WriteString("*** Delete File: " + target + "\n")
		default:
			target := getPath()
			patch.WriteString("*** Update File: " + target + "\n")
			if rng.Intn(3) == 0 {
				moveDst := getPath()
				if moveDst == target {
					moveDst = "moved/" + moveDst
				}
				patch.WriteString("*** Move to: " + moveDst + "\n")
			}
			content := getContent(target)
			textLines := strings.Split(content, "\n")
			if len(textLines) > 0 && textLines[len(textLines)-1] == "" {
				textLines = textLines[:len(textLines)-1]
			}
			chunks := 1 + rng.Intn(2)
			for c := 0; c < chunks; c++ {
				if rng.Intn(7) == 0 {
					patch.WriteString("@@ context-" + fmt.Sprintf("%d", c) + "\n")
				} else {
					patch.WriteString("@@\n")
				}
				nOld := 0
				if len(textLines) > 0 && rng.Intn(8) != 0 {
					start := rng.Intn(len(textLines))
					line := textLines[start]
					if rng.Intn(4) == 0 {
						line += "   "
					}
					if rng.Intn(5) == 0 {
						line = strings.NewReplacer("curly ‘a’", "'a'", "—", "-").Replace(line)
					}
					patch.WriteString("-" + line + "\n")
					nOld++
				} else if rng.Intn(2) == 0 {
					patch.WriteString("-missing-line-" + fmt.Sprintf("%d", rng.Intn(4)) + "\n")
					nOld++
				} else {
					patch.WriteString("+insert-only-" + fmt.Sprintf("%d", rng.Intn(4)) + "\n")
				}
				for n := 0; n < rng.Intn(3); n++ {
					patch.WriteString("+" + strings.Join(randomLines(rng, 1), "") + fmt.Sprintf("%d", rng.Intn(10)) + "\n")
				}
				if rng.Intn(12) == 0 {
					patch.WriteString("garbage-line\n")
				}
				if rng.Intn(10) == 0 {
					patch.WriteString("*** End of File\n")
				}
				_ = nOld
			}
		}
	}
	if rng.Intn(30) == 0 {
		patch.WriteString("*** Frobnicate File: foo\n")
	}
	if rng.Intn(20) != 0 {
		patch.WriteString("*** End Patch\n")
	}
	patchText := patch.String()
	switch rng.Intn(12) {
	case 0:
		patchText = "<<EOF\n" + patchText + "EOF"
	case 1:
		patchText = "cat <<'EOF'\n" + patchText + "EOF  \n"
	case 2:
		patchText = "cat <<EOF\n" + patchText + "EOF"
	}
	if rng.Intn(20) == 0 {
		patchText = strings.ReplaceAll(patchText, "\n", "\r\n")
	}
	var args map[string]any
	switch rng.Intn(15) {
	case 0:
		args = map[string]any{}
	case 1:
		args = map[string]any{"patchText": "   \n\t "}
	case 2:
		args = map[string]any{"patchText": 5.0}
	case 3:
		args = map[string]any{"patchText": []any{"a", nil}}
	default:
		args = map[string]any{"patchText": patchText}
	}
	return caseSpec{Tool: "apply_patch", Args: args, Fixtures: fixtures}
}
