//go:build parityblood

package editengine

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/tools"
)

const randomSeedBase int64 = 0xE017C0DE

var richTokens = []string{
	"a", "b", "foo", "bar", "x", "  ", " ", "\t", "\n", "\r", "\r\n",
	"\u00a0", "\u2002", "\u200a", "\u2028", "\u2029", "\u202f", "\u205f", "\u3000",
	"\u1680", "\ufeff", "\u0085", "\u200b",
	"‘", "’", "‚", "‛", "“", "”", "„", "‟",
	"‐", "‑", "‒", "–", "—", "―", "−", "-", "'", "\"",
	"é", "Ä", "Σ", "ς", "İ", "ı", "😀", "🎉", "\U0010ffff",
	`\n`, `\t`, `\r`, `\\`, `\"`, `\'`, "\\`", `\$`,
	"if (x) {", "return 1;", "const x = 1;", "}", "end", "  doSomething();",
	"start", "stop", "aa", "aaa",
}

var codeLines = []string{
	"if (cond) {",
	"  doSomething();",
	"  doSomethingElse();",
	"  return 1;",
	"  return 2;",
	"  alphaBetaGamma();",
	"  x = 1;",
	"}",
	"end",
	"start block",
	"foo",
	"bar",
	"const   x   =   1;",
	"const x = 1;",
	"",
	"   ",
	"line one",
	"line two",
	"\u2018hello\u2019 — “world”",
}

var eolChoices = []string{"\n", "\r\n", "\n", "\r\n", "", "\r"}

func randTokensString(r *rand.Rand, maxTokens int) string {
	n := r.Intn(maxTokens + 1)
	var sb strings.Builder
	for i := 0; i < n; i++ {
		sb.WriteString(richTokens[r.Intn(len(richTokens))])
	}
	return sb.String()
}

func randCodeFile(r *rand.Rand) string {
	n := r.Intn(18)
	lines := make([]string, n)
	for i := 0; i < n; i++ {
		indents := []string{"", "  ", "\t", "    ", "\t ", "\u00a0"}
		indent := ""
		if r.Intn(2) == 0 {
			indent = indents[r.Intn(len(indents))]
		}
		trail := ""
		switch r.Intn(4) {
		case 0:
			trail = " "
		case 1:
			trail = "\t "
		case 2:
			trail = "\u00a0"
		}
		lines[i] = indent + codeLines[r.Intn(len(codeLines))] + trail
	}
	// Occasionally repeat blocks to trigger non-unique fuzzy candidates.
	if n > 3 && r.Intn(3) == 0 {
		copy(lines[n/2:], lines[:n/2])
	}
	var sb strings.Builder
	for i, l := range lines {
		sb.WriteString(l)
		if i < n-1 || r.Intn(3) != 0 {
			sb.WriteString(eolChoices[r.Intn(len(eolChoices))])
		}
	}
	return sb.String()
}

func sliceRunesSafe(s string, start, end int) string {
	r := []rune(s)
	if start < 0 {
		start = 0
	}
	if end > len(r) {
		end = len(r)
	}
	if start > end {
		start, end = end, start
	}
	return string(r[start:end])
}

func perturbString(r *rand.Rand, s string) string {
	mode := r.Intn(12)
	switch mode {
	case 0:
		return strings.ReplaceAll(s, "\r\n", "\n")
	case 1:
		return strings.ReplaceAll(s, "\n", "\r\n")
	case 2:
		return strings.ReplaceAll(s, "'", "‘") + "\u00a0"
	case 3:
		return strings.ReplaceAll(s, "\"", "“") + "  "
	case 4:
		return strings.ReplaceAll(s, "-", "—")
	case 5:
		// Strip or add indentation per line (fuzzy line-trim / indentation tiers).
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			if r.Intn(2) == 0 {
				lines[i] = "    " + strings.TrimLeft(l, " \t")
			} else {
				lines[i] = strings.TrimLeft(l, " \t")
			}
		}
		return strings.Join(lines, "\n")
	case 6:
		// Collapse spaces to random whitespace runs.
		return strings.ReplaceAll(s, " ", "   \t")
	case 7:
		return "  " + s + " \t\n"
	case 8:
		return strings.ReplaceAll(s, "\n", `\n`)
	case 9:
		return strings.ReplaceAll(s, "\\", "\\\\")
	case 10:
		// Small character substitution in middle for block-anchor similarity.
		rn := []rune(s)
		for k := 0; k < len(rn)/2+1 && k < 4; k++ {
			idx := r.Intn(len(rn) + 1)
			if idx < len(rn) {
				rn[idx] = rune('a' + r.Intn(26))
			}
		}
		return string(rn)
	default:
		return s
	}
}

func randPairFromFile(r *rand.Rand) (content, find string) {
	content = randCodeFile(r)
	if r.Intn(4) == 0 {
		content = randTokensString(r, 40)
	}
	// Pick substring of content at rune boundaries.
	rn := []rune(content)
	if len(rn) > 0 && r.Intn(4) != 0 {
		a := r.Intn(len(rn) + 1)
		b := r.Intn(len(rn) + 1)
		find = sliceRunesSafe(content, a, b)
		if r.Intn(3) != 0 {
			find = perturbString(r, find)
		}
	} else {
		find = randTokensString(r, 30)
	}
	// Sometimes append extra copy of find to create ambiguity.
	if find != "" && r.Intn(5) == 0 {
		sep := eolChoices[r.Intn(len(eolChoices))]
		content = content + sep + find
	}
	return content, find
}

func randEnv(r *rand.Rand) map[string]string {
	env := map[string]string{}
	switch r.Intn(5) {
	case 0:
		env["CAVE_TOOLS_FUZZY_EDIT"] = "0"
	case 1:
		env["CAVE_TOOLS_FUZZY_EDIT"] = "1"
	case 2:
		env["CAVE_TOOLS_FUZZY_EDIT"] = ""
	case 3:
		env["CAVE_TOOLS_FUZZY_EDIT"] = "00"
	}
	if r.Intn(3) == 0 {
		modes := []string{"off", "OFF", "hint", " Strict ", "\u00a0enforce\u2003", "banana", "h\u0130nt", "off\u0085", ""}
		env["CAVE_TOOLS_MODE"] = modes[r.Intn(len(modes))]
	}
	return env
}

func randLines(r *rand.Rand, maxN int) []string {
	n := r.Intn(maxN + 1)
	out := make([]string, n)
	for i := 0; i < n; i++ {
		if r.Intn(2) == 0 {
			out[i] = codeLines[r.Intn(len(codeLines))]
		} else {
			out[i] = randTokensString(r, 12)
		}
	}
	return out
}

func randLineNum(r *rand.Rand, n int) int64 {
	choices := []int64{int64(-n - 3), -2, -1, 0, 1, 2, int64(n - 1), int64(n), int64(n + 1), int64(n + 2), 999, int64(r.Intn(40) - 5)}
	return choices[r.Intn(len(choices))]
}

func TestParitySeededRandomEditMatch(t *testing.T) {
	const N = 2500
	t.Run("normalize_for_match", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 1))
		reqs := make([]probeReq, N)
		for i := range reqs {
			reqs[i] = probeReq{Fn: "normalize_for_match", S1: randTokensString(r, 60)}
		}
		assertParity(t, reqs)
	})
	t.Run("find_occurrences", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 2))
		reqs := make([]probeReq, N)
		for i := range reqs {
			s := randTokensString(r, 50)
			search := s
			if r.Intn(3) != 0 && len(s) > 0 {
				rn := []rune(s)
				a := r.Intn(len(rn))
				b := a + r.Intn(len(rn)-a+1)
				search = string(rn[a:b])
			}
			reqs[i] = probeReq{Fn: "find_occurrences", S1: s, S2: search}
		}
		assertParity(t, reqs)
	})
	t.Run("find_line_occurrences", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 3))
		reqs := make([]probeReq, N)
		for i := range reqs {
			s := randCodeFile(r)
			_, f := randPairFromFile(r)
			if r.Intn(2) == 0 {
				f = randLineWindow(r, s)
			}
			reqs[i] = probeReq{Fn: "find_line_occurrences", S1: s, S2: f}
		}
		assertParity(t, reqs)
	})
	t.Run("line_ending", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 4))
		reqs := make([]probeReq, N)
		fbs := []string{"\n", "\r\n", "F", "", "XYZ"}
		for i := range reqs {
			s := randTokensString(r, 50)
			reqs[i] = probeReq{Fn: "line_ending", S1: s, S2: fbs[r.Intn(len(fbs))]}
		}
		assertParity(t, reqs)
	})
	t.Run("align_lines", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 5))
		reqs := make([]probeReq, N)
		vocab := []string{"a", "b", "c", "", "foo", "  x", "‘q’", "z"}
		for i := range reqs {
			mk := func(n int) []string {
				out := make([]string, n)
				for j := range out {
					out[j] = vocab[r.Intn(len(vocab))]
				}
				return out
			}
			b := mk(r.Intn(14))
			a := mk(r.Intn(14))
			reqs[i] = probeReq{Fn: "align_lines", Lines1: b, Lines2: a}
		}
		assertParity(t, reqs)
	})
	t.Run("with_region_endings", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 6))
		reqs := make([]probeReq, N)
		for i := range reqs {
			reg := randCodeFile(r)
			rep := perturbString(r, randLineWindow(r, reg))
			fb := []string{"\r\n", "\n", "F", ""}[r.Intn(4)]
			if r.Intn(5) == 0 {
				rep = randTokensString(r, 25)
			}
			reqs[i] = probeReq{Fn: "with_region_endings", S1: reg, S2: rep, S3: fb}
		}
		assertParity(t, reqs)
	})
	t.Run("count_before", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 7))
		reqs := make([]probeReq, N)
		for i := range reqs {
			n := r.Intn(25)
			pos := make([]int64, n)
			v := int64(r.Intn(10) - 10)
			for j := 0; j < n; j++ {
				v += int64(r.Intn(3)) // sorted, with duplicates
				pos[j] = v
			}
			reqs[i] = probeReq{Fn: "count_before", Ints1: pos, I1: int64(r.Intn(40) - 20)}
		}
		assertParity(t, reqs)
	})
	t.Run("is_endings_only_change", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 8))
		reqs := make([]probeReq, N)
		for i := range reqs {
			a := randTokensString(r, 30)
			b := strings.ReplaceAll(a, "\n", "\r\n")
			if r.Intn(3) == 0 {
				b = perturbString(r, b)
			}
			reqs[i] = probeReq{Fn: "is_endings_only_change", S1: a, S2: b}
		}
		assertParity(t, reqs)
	})
	t.Run("match_view", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 9))
		reqs := make([]probeReq, N)
		for i := range reqs {
			s, f := randPairFromFile(r)
			ns := perturbString(r, f)
			reqs[i] = probeReq{Fn: "match_view", S1: s, S2: f, S3: ns}
		}
		assertParity(t, reqs)
	})
	t.Run("compute_edit", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 10))
		reqs := make([]probeReq, N)
		for i := range reqs {
			s, oldS := randPairFromFile(r)
			var newS string
			switch r.Intn(6) {
			case 0:
				newS = oldS
			case 1:
				newS = strings.ReplaceAll(oldS, "\n", "\r\n")
			case 2:
				newS = strings.ReplaceAll(oldS, "\r\n", "\n")
			default:
				newS = perturbString(r, oldS) + "EDIT"
				if r.Intn(4) == 0 {
					newS = perturbString(r, oldS)
				}
			}
			reqs[i] = probeReq{Fn: "compute_edit", S1: s, S2: oldS, S3: newS, B1: r.Intn(2) == 0}
		}
		assertParity(t, reqs)
	})
}

func randLineWindow(r *rand.Rand, content string) string {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 {
		return ""
	}
	a := r.Intn(len(lines))
	b := a + 1 + r.Intn(len(lines)-a)
	return strings.Join(lines[a:b], "\n")
}

func TestParitySeededRandomLineRange(t *testing.T) {
	const N = 2500
	t.Run("detect_eol", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 20))
		reqs := make([]probeReq, N)
		for i := range reqs {
			reqs[i] = probeReq{Fn: "detect_eol", S1: randTokensString(r, 50)}
		}
		assertParity(t, reqs)
	})
	t.Run("to_lf_lines", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 21))
		reqs := make([]probeReq, N)
		for i := range reqs {
			reqs[i] = probeReq{Fn: "to_lf_lines", S1: randCodeFile(r)}
		}
		assertParity(t, reqs)
	})
	t.Run("from_lf_lines", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 22))
		reqs := make([]probeReq, N)
		eols := []string{"\n", "\r\n", "other", ""}
		for i := range reqs {
			reqs[i] = probeReq{Fn: "from_lf_lines", Lines1: randLines(r, 15), S1: eols[r.Intn(len(eols))]}
		}
		assertParity(t, reqs)
	})
	t.Run("line_tag", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 23))
		reqs := make([]probeReq, N)
		for i := range reqs {
			reqs[i] = probeReq{Fn: "line_tag", S1: randTokensString(r, 40)}
		}
		assertParity(t, reqs)
	})
	t.Run("range_checksum", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 24))
		reqs := make([]probeReq, N)
		for i := range reqs {
			ls := randLines(r, 15)
			n := len(ls)
			st := randLineNum(r, n)
			en := randLineNum(r, n)
			if r.Intn(4) == 0 {
				en = st - 1 // insert checksum
			}
			reqs[i] = probeReq{Fn: "range_checksum", Lines1: ls, I1: st, I2: en}
		}
		assertParity(t, reqs)
	})
	t.Run("format_numbered_line", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 25))
		reqs := make([]probeReq, N)
		for i := range reqs {
			var tg *bool
			if r.Intn(3) != 0 {
				b := r.Intn(2) == 0
				tg = &b
			}
			n := int64(r.Intn(200000) - 100)
			if r.Intn(5) == 0 {
				n = int64(123456 + r.Intn(1000000))
			}
			reqs[i] = probeReq{Fn: "format_numbered_line", I1: n, S1: randTokensString(r, 25), Tags: tg}
		}
		assertParity(t, reqs)
	})
	t.Run("format_numbered_window", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 26))
		reqs := make([]probeReq, N)
		for i := range reqs {
			ls := randLines(r, 12)
			var tg *bool
			if r.Intn(3) != 0 {
				b := r.Intn(2) == 0
				tg = &b
			}
			reqs[i] = probeReq{Fn: "format_numbered_window", Lines1: ls, I1: randLineNum(r, len(ls)), I2: randLineNum(r, len(ls)), Tags: tg}
		}
		assertParity(t, reqs)
	})
	t.Run("apply_range_edit", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 27))
		reqs := make([]probeReq, N)
		repls := []string{"", "x", "x\n", "a\r\nb\rc", "\r\n", "one\ntwo\nthree", "😀\né", "  ", "\n\n"}
		for i := range reqs {
			c := randCodeFile(r)
			n := len(toLfLinesGo(c))
			st := randLineNum(r, n)
			en := randLineNum(r, n)
			if r.Intn(3) == 0 {
				en = st - 1
			}
			reqs[i] = probeReq{Fn: "apply_range_edit", S1: c, I1: st, I2: en, S2: repls[r.Intn(len(repls))]}
		}
		assertParity(t, reqs)
	})
	t.Run("apply_move_lines", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 28))
		reqs := make([]probeReq, N)
		for i := range reqs {
			c := randCodeFile(r)
			n := len(toLfLinesGo(c))
			st := randLineNum(r, n)
			en := randLineNum(r, n)
			if r.Intn(2) == 0 {
				en = st
			}
			ib := randLineNum(r, n)
			reqs[i] = probeReq{Fn: "apply_move_lines", S1: c, I1: st, I2: en, I3: ib}
		}
		assertParity(t, reqs)
	})
	t.Run("verify_range_checksum", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 29))
		reqs := make([]probeReq, N)
		for i := range reqs {
			c := randCodeFile(r)
			ls := toLfLinesGo(c)
			n := len(ls)
			st := randLineNum(r, n)
			en := randLineNum(r, n)
			if r.Intn(4) == 0 {
				en = st - 1
			}
			full := tools.RangeChecksum(ls, int(st), int(en))
			var exp string
			switch r.Intn(8) {
			case 0:
				exp = full
			case 1:
				exp = full[:4+r.Intn(4)]
			case 2:
				exp = strings.ToUpper(full[:4+r.Intn(4)])
			case 3:
				exp = " \t\u00a0" + full[:5] + "\u2003\n"
			case 4:
				exp = strconv.Itoa(r.Intn(9999))
			case 5:
				pads := []string{"\u0085", "\ufeff", "\u200b", " ", "\u00a0"}
				p := pads[r.Intn(len(pads))]
				exp = p + full[:4] + p
			case 6:
				specials := []string{"İab", "İ", "abc", "Σαβ", "0x12", "ffff", "FFFFFFFFF", "g1234"}
				exp = specials[r.Intn(len(specials))]
			default:
				exp = full[:r.Intn(8)]
			}
			reqs[i] = probeReq{Fn: "verify_range_checksum", S1: c, I1: st, I2: en, S2: exp}
		}
		assertParity(t, reqs)
	})
	t.Run("active_edit_mode", func(t *testing.T) {
		r := rand.New(rand.NewSource(randomSeedBase + 30))
		reqs := make([]probeReq, N)
		for i := range reqs {
			reqs[i] = probeReq{Fn: "active_edit_mode", Env: randEnv(r)}
		}
		assertParity(t, reqs)
	})
}

func toLfLinesGo(s string) []string {
	return tools.ToLfLines(s)
}

func TestParitySeededRandomReplacers(t *testing.T) {
	const N = 3500
	for _, fn := range []string{"find_replacement", "compute_edit_result"} {
		for seedIdx, seed := range []int64{101, 202} {
			t.Run(fmt.Sprintf("%s_seed_%d", fn, seedIdx), func(t *testing.T) {
				r := rand.New(rand.NewSource(randomSeedBase + seed))
				count := N / 2
				reqs := make([]probeReq, count)
				for i := range reqs {
					content, find := randPairFromFile(r)
					if r.Intn(20) == 0 {
						find = ""
					}
					newS := perturbString(r, find) + "_NEW"
					if r.Intn(6) == 0 {
						newS = find
					}
					if r.Intn(8) == 0 {
						newS = ""
					}
					reqs[i] = probeReq{
						Fn:  fn,
						Env: randEnv(r),
						S1:  content,
						S2:  find,
						S3:  newS,
						B1:  r.Intn(2) == 0,
					}
				}
				assertParity(t, reqs)
			})
		}
	}
}
