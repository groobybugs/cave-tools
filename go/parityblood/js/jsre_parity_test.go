//go:build parityblood

package jsparity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/groobybugs/cave-tools/go/internal/jsre"
)

type patternCase struct {
	Src   string `json:"src"`
	Flags string `json:"flags"`
	Where string `json:"where,omitempty"`
}

func literalStringArg(e ast.Expr) (string, bool) {
	bl, ok := e.(*ast.BasicLit)
	if !ok || bl.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(bl.Value)
	return s, err == nil
}

// extractJSReCompiles parses go/internal non-test (and optionally test) Go files and
// returns every literal jsre.Compile / jsre.MustCompile (source, flags) pair plus
// positions of non-literal calls.
func extractJSReCompiles(t *testing.T, nonTest bool) ([]patternCase, []string) {
	t.Helper()
	root := filepath.Join(repoRoot, "go", "internal")
	fset := token.NewFileSet()
	var lits []patternCase
	var dynamics []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
			return err
		}
		isTest := strings.HasSuffix(p, "_test.go")
		if nonTest == isTest {
			return nil
		}
		f, perr := parser.ParseFile(fset, p, nil, 0)
		if perr != nil {
			return perr
		}
		alias := ""
		for _, im := range f.Imports {
			path, uerr := strconv.Unquote(im.Path.Value)
			if uerr == nil && path == "github.com/groobybugs/cave-tools/go/internal/jsre" {
				if im.Name != nil {
					alias = im.Name.Name
				} else {
					alias = "jsre"
				}
			}
		}
		if alias == "" {
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			ce, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := ce.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name == "" || (sel.Sel.Name != "Compile" && sel.Sel.Name != "MustCompile") {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok || id.Name != alias || len(ce.Args) != 2 {
				return true
			}
			rel, _ := filepath.Rel(root, p)
			pos := fset.Position(ce.Pos())
			s, ok1 := literalStringArg(ce.Args[0])
			fl, ok2 := literalStringArg(ce.Args[1])
			if ok1 && ok2 {
				lits = append(lits, patternCase{Src: s, Flags: fl, Where: fmt.Sprintf("%s:%d", rel, pos.Line)})
			} else {
				var buf bytes.Buffer
				_ = format.Node(&buf, fset, ce)
				dynamics = append(dynamics, fmt.Sprintf("%s:%d %s", rel, pos.Line, buf.String()))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk go/internal: %v", err)
	}
	sort.Slice(lits, func(i, j int) bool {
		if lits[i].Src != lits[j].Src {
			return lits[i].Src < lits[j].Src
		}
		return lits[i].Flags < lits[j].Flags
	})
	return lits, dynamics
}

// extractTestTablePatterns pulls (name, source, flags, ...) table rows from jsre_test.go.
func extractJSTestTablePatterns(t *testing.T) []patternCase {
	t.Helper()
	p := filepath.Join(repoRoot, "go", "internal", "jsre", "jsre_test.go")
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, p, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []patternCase
	ast.Inspect(f, func(n ast.Node) bool {
		cl, ok := n.(*ast.CompositeLit)
		if !ok || len(cl.Elts) < 4 {
			return true
		}
		s1, ok1 := literalStringArg(cl.Elts[1])
		s2, ok2 := literalStringArg(cl.Elts[2])
		if ok1 && ok2 {
			// Exclude trim tables (second field is not regex flags: flags chars subset of gimsu or invalid test flags).
			name, _ := literalStringArg(cl.Elts[0])
			out = append(out, patternCase{Src: s1, Flags: s2, Where: name})
		}
		return true
	})
	// Also direct MustCompile literal calls in jsre_test.go.
	ast.Inspect(f, func(n ast.Node) bool {
		ce, ok := n.(*ast.CallExpr)
		if !ok || len(ce.Args) != 2 {
			return true
		}
		sel, ok := ce.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "MustCompile" {
			return true
		}
		s, ok1 := literalStringArg(ce.Args[0])
		fl, ok2 := literalStringArg(ce.Args[1])
		if ok1 && ok2 {
			out = append(out, patternCase{Src: s, Flags: fl, Where: "jsre_test direct"})
		}
		return true
	})
	return out
}

func globToRegExpSource(pattern string) string {
	var source strings.Builder
	const escapable = ".+^${}()|[]\\"
	for i := 0; i < len(pattern); i++ {
		char := pattern[i]
		if char == '*' && i+1 < len(pattern) && pattern[i+1] == '*' {
			source.WriteString(".*")
			i++
		} else if char == '*' {
			source.WriteString("[^/]*")
		} else if char == '?' {
			source.WriteString("[^/]")
		} else if strings.IndexByte(escapable, char) >= 0 {
			source.WriteByte('\\')
			source.WriteByte(char)
		} else {
			source.WriteByte(char)
		}
	}
	return source.String()
}

func allRepoPatterns(t *testing.T) []patternCase {
	t.Helper()
	lits, dynamics := extractJSReCompiles(t, true)
	if len(dynamics) != 2 {
		t.Fatalf("expected exactly 2 dynamic jsre compile sites in non-test go/internal, found %d: %v", len(dynamics), dynamics)
	}
	for _, d := range dynamics {
		if !strings.Contains(d, "runtime/ripgrep.go:") && !strings.Contains(d, "tools/replacers.go:") {
			t.Fatalf("unexpected dynamic jsre compile site: %s", d)
		}
	}
	if len(lits) < 150 {
		t.Fatalf("expected >=150 literal non-test jsre patterns, got %d", len(lits))
	}
	t.Logf("extracted non-test literal jsre patterns: %d, dynamic sites: %d %v", len(lits), len(dynamics), dynamics)

	out := append([]patternCase{}, lits...)
	globs := []string{"*.go", "**/*.txt", "**/*", "a?b", "[abc]", "a+b(c)", "x*y*z", ".*", "foo/{bar,baz}/*.md", "a**b/**/c?", "", "*", "**", `\a\b[c]`, "ünï*.✓"}
	for _, g := range globs {
		out = append(out, patternCase{Src: "^" + globToRegExpSource(g) + "$", Flags: "", Where: "dynamic globToRegExp"})
	}
	finds := []string{"a.b", "foo (bar) [baz]", "x+y?^z$", "{a}|b\\c", "a  b   c", "ünï ☕ code", "a/b\\c[d]", "hello, world!", "[x]", "*"}
	for _, f := range finds {
		words := strings.Fields(f)
		// Exact replacers.go logic uses jsre.SplitWS(jsre.Trim(find)):
		ws := jsre.SplitWS(jsre.Trim(f))
		_ = words
		reMeta := regexp.MustCompile(`[.*+?^${}()|[\]\\]`)
		parts := make([]string, len(ws))
		for i, w := range ws {
			parts[i] = reMeta.ReplaceAllStringFunc(w, func(m string) string { return "\\" + m })
		}
		out = append(out, patternCase{Src: strings.Join(parts, `\s+`), Flags: "", Where: "dynamic whitespaceNormalizedReplacer"})
	}

	testPats := extractJSTestTablePatterns(t)
	out = append(out, testPats...)

	// Curated edge cases (RE2 vs ECMAScript constructs, surrogates, classes, repeats).
	edges := []patternCase{
		{Src: ``, Flags: ""}, {Src: ``, Flags: "g"}, {Src: ``, Flags: "i"}, {Src: `(?P<x>a)(?P<x>b)`, Flags: ""},
		{Src: `\s`, Flags: "g"}, {Src: `\S`, Flags: "g"}, {Src: `\s*`, Flags: "g"}, {Src: `\s+`, Flags: "gm"},
		{Src: `.`, Flags: ""}, {Src: `.`, Flags: "s"}, {Src: `.`, Flags: "gs"}, {Src: `.`, Flags: "m"},
		{Src: `[]`, Flags: ""}, {Src: `[]*`, Flags: ""}, {Src: `[^]`, Flags: ""}, {Src: `[]]`, Flags: ""},
		{Src: `[]a]`, Flags: ""}, {Src: `[^]a]`, Flags: ""}, {Src: `[a]`, Flags: ""}, {Src: `[[]`, Flags: ""},
		{Src: `[\[]`, Flags: ""}, {Src: `[a&&b]`, Flags: ""}, {Src: `[a--b]`, Flags: ""}, {Src: `[--0]`, Flags: ""},
		{Src: `[a-]`, Flags: ""}, {Src: `[-a]`, Flags: ""}, {Src: `[--]`, Flags: ""}, {Src: `[\d-z]`, Flags: ""},
		{Src: `[a-\d]`, Flags: ""}, {Src: `[\s\S]`, Flags: ""}, {Src: `[^\s\S]`, Flags: ""}, {Src: `[\D]`, Flags: ""},
		{Src: `[\W]`, Flags: ""}, {Src: `[^\D]`, Flags: ""}, {Src: `[^\S]`, Flags: ""}, {Src: `[^\w]`, Flags: ""},
		{Src: `[\b]`, Flags: ""}, {Src: `[\B]`, Flags: ""}, {Src: `\b`, Flags: ""}, {Src: `\B`, Flags: ""},
		{Src: `\b\w+\b`, Flags: "gi"}, {Src: `\B`, Flags: "u"}, {Src: `(?i)\w+`, Flags: ""}, {Src: `(?i)\W+`, Flags: ""},
		{Src: `(?i)\d+`, Flags: ""}, {Src: `(?i)[a-z]+`, Flags: ""}, {Src: `(?i)k|s|Σ`, Flags: ""},
		{Src: `(?i)(?-i:k)`, Flags: ""}, {Src: `(?i)a(?-i)b`, Flags: ""}, {Src: `(?s:.)`, Flags: ""}, {Src: `(?s).`, Flags: ""},
		{Src: `a(?s:.)b`, Flags: ""}, {Src: `(?m)^`, Flags: ""}, {Src: `(?m)$`, Flags: ""}, {Src: `^`, Flags: "m"}, {Src: `$`, Flags: "m"},
		{Src: `\A`, Flags: ""}, {Src: `\z`, Flags: ""}, {Src: `(?u)a`, Flags: ""}, {Src: `(?x)a`, Flags: ""}, {Src: `(?R)a`, Flags: ""},
		{Src: `(?U)a+`, Flags: ""}, {Src: `(?U)a+?`, Flags: ""}, {Src: `a**`, Flags: ""}, {Src: `a++`, Flags: ""}, {Src: `a*?*`, Flags: ""},
		{Src: `\b*`, Flags: ""}, {Src: `^*`, Flags: ""}, {Src: `(?:)*`, Flags: ""}, {Src: `a*(?i)*`, Flags: ""},
		{Src: `a{1000}`, Flags: ""}, {Src: `a{1001}`, Flags: ""}, {Src: `a{0}`, Flags: ""}, {Src: `a{0,0}`, Flags: ""},
		{Src: `a{2,1}`, Flags: ""}, {Src: `(a{20}){50}`, Flags: ""}, {Src: `(a{20}){51}`, Flags: ""}, {Src: `(a{0,}){50}`, Flags: ""},
		{Src: `{`, Flags: ""}, {Src: `{a}`, Flags: ""}, {Src: `{01}`, Flags: ""}, {Src: `a{01}`, Flags: ""}, {Src: `a{1,2`, Flags: ""},
		{Src: `}`, Flags: ""}, {Src: `a]`, Flags: ""}, {Src: `|`, Flags: ""}, {Src: `a|`, Flags: ""}, {Src: `|a`, Flags: ""}, {Src: `()`, Flags: ""},
		{Src: `(?:)`, Flags: ""}, {Src: `()`, Flags: "i"}, {Src: `a|ab`, Flags: ""}, {Src: `ab|a`, Flags: ""}, {Src: `a*?`, Flags: ""},
		{Src: `a+?`, Flags: ""}, {Src: `(?:a|b)*?c`, Flags: ""}, {Src: `(a)?b`, Flags: ""}, {Src: `(a)|(b)`, Flags: ""},
		{Src: `(?P<x>a)`, Flags: ""}, {Src: `(?P<x>a)(?P<x>b)`, Flags: ""}, {Src: `(?P<1x>a)`, Flags: ""}, {Src: `(?P<>a)`, Flags: ""},
		{Src: `(?P<a_b1>c)(?P<d2>e)`, Flags: ""}, {Src: `a(?P<n>bc)?`, Flags: ""},
		{Src: `\uD800`, Flags: ""}, {Src: `\uD800*`, Flags: ""}, {Src: `[\uD800]`, Flags: ""}, {Src: `[^\uD800]`, Flags: ""},
		{Src: `[\uD800-\uDFFF]`, Flags: ""}, {Src: `[\uD7FF-\uE000]`, Flags: ""}, {Src: `[\uD800-\uE000]`, Flags: ""},
		{Src: `\uD800-\uE000`, Flags: ""}, {Src: `[\uD7FF-\uDFFF]`, Flags: ""}, {Src: `(?i)\uD800`, Flags: ""},
		{Src: `\u{1F600}`, Flags: "u"}, {Src: `\u{1F600}`, Flags: ""}, {Src: `\u{10FFFF}`, Flags: "u"}, {Src: `\u{110000}`, Flags: "u"},
		{Src: `\u{`, Flags: "u"}, {Src: `\u{}`, Flags: "u"}, {Src: `\u{zz}`, Flags: "u"}, {Src: `\x41`, Flags: ""}, {Src: `\x4`, Flags: ""},
		{Src: `\0`, Flags: ""}, {Src: `\01`, Flags: ""}, {Src: `\00`, Flags: ""}, {Src: `\1`, Flags: ""}, {Src: `\8`, Flags: ""},
		{Src: `\cA`, Flags: ""}, {Src: `\cZ`, Flags: ""}, {Src: `\ca`, Flags: ""}, {Src: `\c1`, Flags: ""},
		{Src: `\/`, Flags: ""}, {Src: `\q`, Flags: ""}, {Src: `\é`, Flags: ""}, {Src: `\`, Flags: ""},
		{Src: `(?<=a)b`, Flags: ""}, {Src: `(?<!a)b`, Flags: ""}, {Src: `a(?=b)`, Flags: ""}, {Src: `a(?!b)`, Flags: ""}, {Src: `(?<x>a)`, Flags: ""},
		{Src: `\k<x>`, Flags: ""}, {Src: `(a)\1`, Flags: ""}, {Src: `[abc`, Flags: ""}, {Src: `a`, Flags: "y"}, {Src: `a`, Flags: "gyimsu"},
		{Src: `a`, Flags: "gg"}, {Src: `a`, Flags: "ii"}, {Src: `é`, Flags: "i"}, {Src: `ſ`, Flags: "i"}, {Src: `K`, Flags: "i"},
	}
	out = append(out, edges...)
	out = append(out, litsFromTestFiles(t)...)
	return out
}

func litsFromTestFiles(t *testing.T) []patternCase {
	lits, _ := extractJSReCompiles(t, false)
	return lits
}

func TestTranslateDifferential(t *testing.T) {
	pats := allRepoPatterns(t)
	rng := rand.New(rand.NewSource(20261223))

	// Add varied flags for every known pattern.
	flagVariants := []string{"", "g", "i", "m", "s", "u", "gi", "gm", "gs", "gu", "imsu", "gimsu"}
	cases := []patternCase{}
	for _, p := range pats {
		cases = append(cases, patternCase{Src: p.Src, Flags: p.Flags})
		if rng.Intn(3) == 0 {
			for _, fl := range flagVariants {
				cases = append(cases, patternCase{Src: p.Src, Flags: fl})
			}
		}
	}

	// Seeded random pattern/flag soup for Translate parity (string and exact error).
	tokens := []string{
		`a`, `b`, `Z`, `0`, ` `, `.`, `*`, `+`, `?`, `{`, `}`, `[`, `]`, `(`, `)`, `|`, `^`, `$`, `-`, `/`, `&`, `,`, `:`,
		`\`, `\s`, `\S`, `\d`, `\D`, `\w`, `\W`, `\b`, `\B`, `\0`, `\01`, `\1`, `\k`, `\q`, `\/`, `\.`, `\[`, `\]`, `\\`,
		`\u`, `\u12`, `\u1234`, `\uD800`, `\u{`, `\u{41}`, `\u{1F600}`, `\u{}`, `\x`, `\x4`, `\x41`, `\c`, `\cA`, `\c1`,
		`(?`, `(?:`, `(?=`, `(?!`, `(?<=`, `(?<!`, `(?<x>`, `(?P<`, `(?P<x>`, `(?i)`, `(?s:`, `(?-m:`, `é`, `😀`, `\n`, `\t`, `\v`, `\f`, `\r`,
	}
	flagPool := []string{"", "g", "i", "m", "s", "u", "gi", "ms", "y", "a", "b", "z", "1", "é", "gg", "iu", "sui", "gimsu", "gmis"}
	for i := 0; i < 25000; i++ {
		n := rng.Intn(12)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			sb.WriteString(tokens[rng.Intn(len(tokens))])
		}
		fl := flagPool[rng.Intn(len(flagPool))]
		if rng.Intn(4) == 0 {
			fl += flagPool[rng.Intn(len(flagPool))]
		}
		cases = append(cases, patternCase{Src: sb.String(), Flags: fl})
	}

	type trRes struct {
		OK         bool   `json:"ok"`
		Translated string `json:"translated"`
		Error      string `json:"error"`
	}
	const batch = 200
	checked := 0
	for start := 0; start < len(cases); start += batch {
		end := start + batch
		if end > len(cases) {
			end = len(cases)
		}
		pr := runProbe(t, "translate_cases", map[string]any{"cases": cases[start:end]})
		if !pr.OK {
			t.Fatalf("translate_cases probe failed: %s", pr.Error)
		}
		var rows []trRes
		if err := json.Unmarshal(pr.Results, &rows); err != nil {
			t.Fatalf("decode translate results: %v", err)
		}
		if len(rows) != end-start {
			t.Fatalf("translate results len %d != %d", len(rows), end-start)
		}
		for i, row := range rows {
			c := cases[start+i]
			wantStr, wantErr := jsre.Translate(c.Src, c.Flags)
			checked++
			if row.OK != (wantErr == nil) {
				t.Fatalf("Translate(%q, %q) ok=%v err=%q, Go ok=%v err=%v", c.Src, c.Flags, row.OK, row.Error, wantErr == nil, wantErr)
			}
			if row.OK {
				if row.Translated != wantStr {
					t.Fatalf("Translate(%q, %q) string mismatch:\n got: %q\nwant: %q", c.Src, c.Flags, row.Translated, wantStr)
				}
			} else if row.Error != wantErr.Error() {
				t.Fatalf("Translate(%q, %q) error text mismatch:\n got: %q\nwant: %q", c.Src, c.Flags, row.Error, wantErr.Error())
			}
		}
	}
	t.Logf("Translate exact parity checked on %d cases (strings and error text)", checked)
}

func TestCompileAcceptanceParity(t *testing.T) {
	rng := rand.New(rand.NewSource(998877))
	known := allRepoPatterns(t)
	cases := make([]patternCase, 0, 60000)
	for _, p := range known {
		cases = append(cases, patternCase{Src: p.Src, Flags: p.Flags})
	}
	for i := 0; i < 35000; i++ {
		if i%3 == 0 {
			p := known[rng.Intn(len(known))]
			src := mutatePattern(rng, p.Src)
			fl := mutateFlags(rng, p.Flags)
			cases = append(cases, patternCase{Src: src, Flags: fl})
		} else {
			cases = append(cases, genGrammarPattern(rng))
		}
	}

	type cRes struct {
		OK        bool   `json:"ok"`
		NumSubexp uint64 `json:"num_subexp"`
		String    string `json:"string"`
		Error     string `json:"error"`
	}
	const batch = 200
	accepted := 0
	for start := 0; start < len(cases); start += batch {
		end := start + batch
		if end > len(cases) {
			end = len(cases)
		}
		reqs := make([]map[string]any, 0, end-start)
		for _, c := range cases[start:end] {
			reqs = append(reqs, map[string]any{"fn": "compile_cases", "args": map[string]any{"cases": []patternCase{c}}})
		}
		lines := runProbeLines(t, reqs)
		for j, raw := range lines {
			c := cases[start+j]
			var rows []cRes
			var env struct {
				OK      bool   `json:"ok"`
				Error   string `json:"error"`
				Results []cRes `json:"results"`
			}
			if err := json.Unmarshal(raw, &env); err != nil || !env.OK || len(env.Results) != 1 {
				t.Fatalf("bad compile_cases reply for %q %q: %s", c.Src, c.Flags, string(raw))
			}
			rows = env.Results
			row := rows[0]
			gr, gerr := jsre.Compile(c.Src, c.Flags)
			if row.OK != (gerr == nil) {
				t.Fatalf("Compile accept mismatch on %q flags %q (from %s):\nBlood ok=%v err=%q\nGo err=%v (goStr=%v)", c.Src, c.Flags, c.Where, row.OK, row.Error, gerr, func() string {
					if gr != nil {
						return gr.String()
					}
					return ""
				}())
			}
			if row.OK {
				accepted++
				if row.NumSubexp != uint64(gr.NumSubexp()) {
					t.Fatalf("NumSubexp mismatch for %q flags %q: Blood %d Go %d", c.Src, c.Flags, row.NumSubexp, gr.NumSubexp())
				}
				if row.String != gr.String() {
					t.Fatalf("Regexp.String() mismatch for %q: Blood %q Go %q", c.Src, row.String, gr.String())
				}
			}
		}
	}
	t.Logf("Compile accept/reject, NumSubexp, String parity: %d patterns (%d accepted)", len(cases), accepted)
}

func mutatePattern(rng *rand.Rand, s string) string {
	runes := []rune(s)
	if len(runes) == 0 {
		return string(pickRune(rng))
	}
	mode := rng.Intn(4)
	at := rng.Intn(len(runes) + 1)
	switch mode {
	case 0:
		ch := pickRune(rng)
		return string(runes[:at]) + string(ch) + string(runes[at:])
	case 1:
		if len(runes) > 0 {
			if at == len(runes) {
				at--
			}
			return string(runes[:at]) + string(runes[at+1:])
		}
	case 2:
		if len(runes) > 0 {
			if at == len(runes) {
				at--
			}
			runes[at] = pickRune(rng)
			return string(runes)
		}
	default:
		return s + s
	}
	return s
}

func pickRune(rng *rand.Rand) rune {
	pool := []rune{'a', 'b', 'z', '0', '9', ' ', '\\', '[', ']', '(', ')', '|', '*', '+', '?', '{', '}', '-', '^', '$', '.', ':', '?', '=', '!', '<', 'P', 'u', 'x', 'd', 'w', 's', 'é', 'Σ', '⁠'}
	return pool[rng.Intn(len(pool))]
}

func mutateFlags(rng *rand.Rand, f string) string {
	pool := []string{"g", "i", "m", "s", "u", "y", "z", ""}
	out := f
	switch rng.Intn(4) {
	case 0:
		return out + pool[rng.Intn(len(pool))]
	case 1:
		if len(out) > 0 {
			at := rng.Intn(len(out))
			return out[:at] + out[at+1:]
		}
	case 2:
		return pool[rng.Intn(len(pool))] + out
	}
	return out
}

func genGrammarPattern(rng *rand.Rand) patternCase {
	hasU := rng.Intn(3) == 0
	flagsPool := []string{"", "g", "i", "m", "s", "gi", "gm", "gs", "ims", "u", "gu", "giu", "gimsu"}
	flags := flagsPool[rng.Intn(len(flagsPool))]
	if hasU && !strings.Contains(flags, "u") {
		flags += "u"
	}

	atoms := []string{
		`a`, `b`, `c`, `0`, `1`, ` `, `é`, `☕`, `\.`, `\*`, `\\`, `\/`, `\[`, `\]`, `\$`, `\^`, `\{`, `\}`,
		`\s`, `\S`, `\d`, `\D`, `\w`, `\W`, `.`, `\n`, `\r`, `\t`, `\v`, `\f`, `\u00a0`, `\x41`, `\uD800`, `\u{}`,
	}
	if hasU {
		atoms = append(atoms, `\u{1F600}`, `\u{41}`)
	} else {
		atoms = append(atoms, `\u{41}`) // intentional non-u brace escape sometimes
	}
	classes := []string{
		`[abc]`, `[^abc]`, `[a-z0-9]`, `[\s\S]`, `[^\s]`, `[\d\w]`, `[\D]`, `[\W]`, `[\S]`, `[\b]`, `[.]`, `[^.]`,
		`[a-z\d_-]`, `[]`, `[^]`, `[]a]`, `[[]`, `[\u00a0-\u00ff]`, `[\uD7FF-\uE000]`, `[[:alpha:]]`, `[:alpha:]`,
		`[‘’‚‛]`, `[“”„‟]`, `[\-]`, `[-a]`, `[a-]`,
	}
	quants := []string{"", "", "*", "+", "?", "*?", "+?", "??", `{2}`, `{1,3}`, `{0,2}?`, `{2,}`, `{0,3}?`}

	var build func(depth int) string
	build = func(depth int) string {
		if depth > 2 {
			s := atoms[rng.Intn(len(atoms))]
			if rng.Intn(4) == 0 {
				s = classes[rng.Intn(len(classes))]
			}
			if rng.Intn(3) == 0 {
				s += quants[rng.Intn(len(quants))]
			}
			return s
		}
		switch rng.Intn(12) {
		case 0, 1, 2:
			n := 1 + rng.Intn(4)
			var sb strings.Builder
			for i := 0; i < n; i++ {
				sb.WriteString(build(depth + 1))
			}
			return sb.String()
		case 3, 4:
			s := "(" + build(depth+1) + ")"
			if rng.Intn(3) == 0 {
				s = "(?:" + build(depth+1) + ")"
			}
			if rng.Intn(3) == 0 {
				s += quants[rng.Intn(len(quants))]
			}
			return s
		case 5:
			return build(depth+1) + "|" + build(depth+1)
		case 6:
			return `\b` + build(depth+1) + `\b`
		case 7:
			return `(?i:` + build(depth+1) + `)` + `s`
		case 8:
			return `(?m)^` + build(depth+1) + `$`
		default:
			s := atoms[rng.Intn(len(atoms))]
			if rng.Intn(2) == 0 {
				s = classes[rng.Intn(len(classes))]
			}
			return s + quants[rng.Intn(len(quants))]
		}
	}
	return patternCase{Src: build(0), Flags: flags, Where: "grammar-gen"}
}

type reInputResult struct {
	IsMatch                  bool            `json:"is_match"`
	MatchString              bool            `json:"match_string"`
	FindIndex                []int           `json:"find_index"`
	FindAllIndexRaw          json.RawMessage `json:"find_all_index"`
	FindSubmatchIndex        []int           `json:"find_submatch_index"`
	FindAllSubmatchIndexRaw  json.RawMessage `json:"find_all_submatch_index"`
	ReplaceAll               []string        `json:"replace_all"`
	ReplaceAllString         string          `json:"replace_all_string"`
	ReplaceAllLiteral        string          `json:"replace_all_literal"`
	ReplaceAllFunc           string          `json:"replace_all_func"`
	ReplaceAllFuncDup        string          `json:"replace_all_func_dup"`
	Split                    [][]string      `json:"split"`
	FindString               string          `json:"find_string"`
	FindAllString            [][]string      `json:"find_all_string"`
	FindStringSubmatch       []string        `json:"find_string_submatch"`
	FindAllStringSubmatchRaw json.RawMessage `json:"find_all_string_submatch"`
}

type rePatternResult struct {
	OK            bool            `json:"ok"`
	Error         string          `json:"error"`
	NumSubexp     uint            `json:"num_subexp"`
	String        string          `json:"string"`
	MustCompileOk bool            `json:"must_compile_ok"`
	MCMatchEmpty  bool            `json:"mc_match0"`
	Results       []reInputResult `json:"results"`
}

var (
	defaultNs    = []int{-1, 0, 1, 2, 3, 5}
	defaultRepls = []string{
		"", "X", "$0", "$1", "$2", "$3", "$10", "$01", "$00", "${1}", "${10}", "$", "$$", "$$$1", "$$$$",
		"a$b", "a$ b", "$!", "${1", "${}", "${01}", "${1}x", "${name}", "$name", "$x", "${x}", "$<name>",
		"$é", "$١", "$€", "$１", "pre${1}mid$1post", "\\$1", "$100000000", "$99999999", "$12345678901234567890",
	}
)

type suiteCase struct {
	Src    string
	Flags  string
	Inputs []string
}

func runReSuite(t *testing.T, cases []suiteCase, batchLines int) []rePatternResult {
	t.Helper()
	if batchLines <= 0 {
		batchLines = 20
	}
	out := make([]rePatternResult, 0, len(cases))
	for start := 0; start < len(cases); start += batchLines {
		end := start + batchLines
		if end > len(cases) {
			end = len(cases)
		}
		reqs := make([]map[string]any, 0, end-start)
		for _, c := range cases[start:end] {
			repls := defaultRepls
			reqs = append(reqs, map[string]any{
				"fn": "re_suite",
				"args": map[string]any{
					"cases": []map[string]any{{
						"src": c.Src, "flags": c.Flags, "inputs": c.Inputs, "repls": repls, "ns": defaultNs,
					}},
				},
			})
		}
		lines := runProbeLines(t, reqs)
		for _, raw := range lines {
			var pr struct {
				OK      bool              `json:"ok"`
				Error   string            `json:"error"`
				Results []rePatternResult `json:"results"`
			}
			if err := json.Unmarshal(raw, &pr); err != nil {
				t.Fatalf("decode re_suite line: %v (line len %d)", err, len(raw))
			}
			if !pr.OK || len(pr.Results) != 1 {
				t.Fatalf("re_suite envelope error: %s (pr.OK=%v, len results=%d)", pr.Error, pr.OK, len(pr.Results))
			}
			out = append(out, pr.Results[0])
		}
	}
	return out
}

func equalIntSlice(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalIntSlice2D(a, b [][]int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !equalIntSlice(a[i], b[i]) {
			return false
		}
	}
	return true
}

func equalStrSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalStrSlice2D(a, b [][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !equalStrSlice(a[i], b[i]) {
			return false
		}
	}
	return true
}

func comparePatternSuite(t *testing.T, c suiteCase, got rePatternResult) {
	t.Helper()
	gre, gerr := jsre.Compile(c.Src, c.Flags)
	if got.OK != (gerr == nil) {
		t.Fatalf("pattern %q flags %q: Blood compile ok=%v err=%q, Go err=%v", c.Src, c.Flags, got.OK, got.Error, gerr)
	}
	if !got.OK {
		return
	}
	if got.NumSubexp != uint(gre.NumSubexp()) {
		t.Fatalf("pattern %q: num_subexp Blood %d Go %d", c.Src, got.NumSubexp, gre.NumSubexp())
	}
	if got.String != gre.String() {
		t.Fatalf("pattern %q: String() Blood %q Go %q", c.Src, got.String, gre.String())
	}
	mc := jsre.MustCompile(c.Src, c.Flags)
	if got.MustCompileOk != mc.MatchString("probe-sentinel-check") || got.MCMatchEmpty != mc.MatchString("") {
		t.Fatalf("must_compile mismatch on %q", c.Src)
	}
	if len(got.Results) != len(c.Inputs) {
		t.Fatalf("pattern %q result count %d != %d", c.Src, len(got.Results), len(c.Inputs))
	}
	for idx, s := range c.Inputs {
		r := got.Results[idx]
		pfx := func() string { return fmt.Sprintf("pattern %q flags %q input #%d %q", c.Src, c.Flags, idx, s) }
		if r.IsMatch != gre.MatchString(s) || r.MatchString != gre.MatchString(s) {
			t.Fatalf("%s: is_match/match_string got %v/%v want %v", pfx(), r.IsMatch, r.MatchString, gre.MatchString(s))
		}
		wantFI := gre.FindStringIndex(s)
		if !equalIntSlice(r.FindIndex, wantFI) {
			t.Fatalf("%s: find_index got %v want %v", pfx(), r.FindIndex, wantFI)
		}
		wantFIb := gre.FindIndex([]byte(s))
		if !equalIntSlice(r.FindIndex, wantFIb) {
			t.Fatalf("%s: FindIndex(bytes) got %v want %v", pfx(), r.FindIndex, wantFIb)
		}
		wantFSI := gre.FindSubmatchIndex([]byte(s))
		_ = wantFSI
		wantFSSI := gre.FindStringSubmatchIndex(s)
		if !equalIntSlice(r.FindSubmatchIndex, wantFSSI) {
			t.Fatalf("%s: find_submatch_index got %v want %v", pfx(), r.FindSubmatchIndex, wantFSSI)
		}
		if r.FindAllIndexRaw == nil {
			t.Fatalf("%s: missing find_all_index", pfx())
		}
		var fai [][][]int
		if err := json.Unmarshal(r.FindAllIndexRaw, &fai); err != nil {
			t.Fatal(err)
		}
		if len(fai) != len(defaultNs) {
			t.Fatalf("%s: find_all_index outer len %d", pfx(), len(fai))
		}
		var fasi [][][]int
		if err := json.Unmarshal(r.FindAllSubmatchIndexRaw, &fasi); err != nil {
			t.Fatal(err)
		}
		for ni, n := range defaultNs {
			if !equalIntSlice2D(fai[ni], gre.FindAllStringIndex(s, int(n))) {
				t.Fatalf("%s: find_all_index(n=%d) got %v want %v", pfx(), n, fai[ni], gre.FindAllStringIndex(s, int(n)))
			}
			if !equalIntSlice2D(fai[ni], gre.FindAllIndex([]byte(s), int(n))) {
				t.Fatalf("%s: FindAllIndex(bytes,n=%d) mismatch", pfx(), n)
			}
			if !equalIntSlice2D(fasi[ni], gre.FindAllStringSubmatchIndex(s, int(n))) {
				t.Fatalf("%s: find_all_submatch_index(n=%d) got %v want %v", pfx(), n, fasi[ni], gre.FindAllStringSubmatchIndex(s, int(n)))
			}
			if !equalStrSlice(r.Split[ni], gre.Split(s, int(n))) {
				t.Fatalf("%s: split(n=%d) got %q want %q", pfx(), n, r.Split[ni], gre.Split(s, int(n)))
			}
			if !equalStrSlice(r.FindAllString[ni], gre.FindAllString(s, int(n))) {
				t.Fatalf("%s: find_all_string(n=%d) got %q want %q", pfx(), n, r.FindAllString[ni], gre.FindAllString(s, int(n)))
			}
		}
		if len(r.ReplaceAll) != len(defaultRepls) {
			t.Fatalf("%s: replace_all count %d", pfx(), len(r.ReplaceAll))
		}
		for ri, repl := range defaultRepls {
			wantR := gre.ReplaceAllString(s, repl)
			if r.ReplaceAll[ri] != wantR {
				t.Fatalf("%s: replace_all(%q) got %q want %q", pfx(), repl, r.ReplaceAll[ri], wantR)
			}
		}
		if r.ReplaceAllString != gre.ReplaceAllString(s, "${1}") {
			t.Fatalf("%s: replace_all_string got %q", pfx(), r.ReplaceAllString)
		}
		lit := "L$1${2}"
		if r.ReplaceAllLiteral != gre.ReplaceAllLiteralString(s, lit) {
			t.Fatalf("%s: replace_all_literal got %q want %q", pfx(), r.ReplaceAllLiteral, gre.ReplaceAllLiteralString(s, lit))
		}
		if r.ReplaceAllFunc != gre.ReplaceAllStringFunc(s, func(m string) string { return "<" + m + ">" }) {
			t.Fatalf("%s: replace_all_func got %q", pfx(), r.ReplaceAllFunc)
		}
		if r.ReplaceAllFuncDup != gre.ReplaceAllStringFunc(s, func(m string) string { return m + m }) {
			t.Fatalf("%s: replace_all_func_dup got %q", pfx(), r.ReplaceAllFuncDup)
		}
		if r.FindString != gre.FindString(s) {
			t.Fatalf("%s: find_string got %q want %q", pfx(), r.FindString, gre.FindString(s))
		}
		if !equalStrSlice(r.FindStringSubmatch, gre.FindStringSubmatch(s)) {
			t.Fatalf("%s: find_string_submatch got %q want %q", pfx(), r.FindStringSubmatch, gre.FindStringSubmatch(s))
		}
		var fass3 [][][]string
		if err := json.Unmarshal(r.FindAllStringSubmatchRaw, &fass3); err != nil {
			t.Fatalf("%s: decode find_all_string_submatch: %v", pfx(), err)
		}
		for ni, n := range defaultNs {
			if !equalStrSlice2D(fass3[ni], gre.FindAllStringSubmatch(s, int(n))) {
				t.Fatalf("%s: find_all_string_submatch(n=%d) got %q want %q", pfx(), n, fass3[ni], gre.FindAllStringSubmatch(s, int(n)))
			}
		}
	}
}

func baseInputPool() []string {
	return []string{
		"", " ", "  ", "\t\n\r\v\f", "a", "ab", "abc", "a b", "a  b", " a ", "ab\ncd", "a\nb\rc\u2028d\u2029e",
		"\u00a0a\ufeffb", "\u1680\u2000\u200a\u2028\u2029\u202f\u205f\u3000", "\u0085\u200b",
		"ABC abc AbC", "ABC123 abc_1", "foo bar baz", "auth login", "auth\u00a0login", "npm run dev",
		"Authorization: Bearer abcdef1234567890", "AKIAABCDEFGHIJKLMNOP", "password=supersecret12345",
		"export async function load<T>(a: T): Promise<T> {", "export function f(x: number) {", "class Foo", "const x: T =",
		"a\u0000b", "a\bb", "\\", "/", "[][^]", "]", "}", "{", ".*+?^${}()|[]\\", "<a b=\"c\" d='e'>",
		"écaté cat ſ K ١23 １２", "😀\u00a0😀", "Σ σ ς", "文 字\tline\nnext", "0x1F 1.5 -3.14 1e10 0o17 0b101",
	}
}

func inputsForPattern(src string, rng *rand.Rand) []string {
	pool := append([]string{}, baseInputPool()...)
	// Extract literal runs and add them standalone/combined (also uppercased) so literal patterns match.
	runs := extractLiteralRuns(src)
	for _, r := range runs {
		pool = append(pool, r, strings.ToUpper(r), " "+r+" ", r+"\n", "x"+r+"y", "\u00a0"+r)
	}
	for i := 0; i < 24; i++ {
		a := runs[rng.Intn(max(1, len(runs)))]
		b := runs[rng.Intn(max(1, len(runs)))]
		sep := []string{"", " ", "\u00a0", "\n", ",", "|", "\t"}[rng.Intn(7)]
		s := a + sep + b
		pool = append(pool, s)
		if rng.Intn(2) == 0 {
			// Random case perturbation.
			rs := []rune(strings.ToUpper(s))
			for j := range rs {
				if rng.Intn(3) == 0 {
					rs[j] = []rune(strings.ToLower(string(rs[j])))[0]
				}
			}
			pool = append(pool, string(rs))
		}
	}
	return pool
}

func extractLiteralRuns(src string) []string {
	var runs []string
	cur := strings.Builder{}
	flush := func() {
		if cur.Len() >= 1 {
			runs = append(runs, cur.String())
		}
		cur.Reset()
	}
	inClass := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if c == '\\' {
			flush()
			if i+1 < len(src) {
				i++
			}
			continue
		}
		if inClass {
			if c == ']' {
				inClass = false
			}
			continue
		}
		if c == '[' {
			flush()
			inClass = true
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c >= 0x80 {
			cur.WriteByte(c)
		} else {
			flush()
		}
	}
	flush()
	// Also add hex escapes decoded (\u00XX etc. as literal runes).
	for i := 0; i+6 <= len(src); i++ {
		if src[i] == '\\' && src[i+1] == 'u' {
			if v, err := strconv.ParseUint(src[i+2:i+6], 16, 32); err == nil && utf8.ValidRune(rune(v)) && v < 0xD800 {
				runs = append(runs, string(rune(v)))
			}
		}
	}
	if len(runs) == 0 {
		runs = append(runs, "a", " ", "0")
	}
	return runs
}

func TestMethodsParityOnAllRepoAndEdgePatterns(t *testing.T) {
	pats := allRepoPatterns(t)
	rng := rand.New(rand.NewSource(13579))
	cases := make([]suiteCase, 0, len(pats))
	for _, p := range pats {
		cases = append(cases, suiteCase{Src: p.Src, Flags: p.Flags, Inputs: inputsForPattern(p.Src, rng)})
	}
	got := runReSuite(t, cases, 20)
	for i, c := range cases {
		comparePatternSuite(t, c, got[i])
	}
	maxNest, maxCap, maxLen := 0, 0, 0
	for _, p := range extractNonTestOnly(t) {
		nest, cur := 0, 0
		inCls := false
		for i := 0; i < len(p.Src); i++ {
			if p.Src[i] == '\\' {
				i++
				continue
			}
			if inCls {
				if p.Src[i] == ']' {
					inCls = false
				}
				continue
			}
			if p.Src[i] == '[' {
				inCls = true
				continue
			}
			if p.Src[i] == '(' {
				cur++
				if cur > nest {
					nest = cur
				}
			} else if p.Src[i] == ')' {
				cur--
			}
		}
		gre, err := jsre.Compile(p.Src, p.Flags)
		if err == nil {
			if gre.NumSubexp() > maxCap {
				maxCap = gre.NumSubexp()
			}
		}
		if nest > maxNest {
			maxNest = nest
		}
		if len(p.Src) > maxLen {
			maxLen = len(p.Src)
		}
	}
	t.Logf("Full method parity passed on %d repo/test/edge patterns; non-test jsre pattern max group nesting=%d, max captures=%d, max source bytes=%d", len(cases), maxNest, maxCap, maxLen)
}

func TestMethodsParityOnSeededRandomPatterns(t *testing.T) {
	rng := rand.New(rand.NewSource(86420))
	cases := make([]suiteCase, 0, 8000)
	accepted := 0
	for i := 0; i < 8000; i++ {
		p := genGrammarPattern(rng)
		cases = append(cases, suiteCase{Src: p.Src, Flags: p.Flags, Inputs: inputsForPattern(p.Src, rng)})
	}
	got := runReSuite(t, cases, 20)
	for i, c := range cases {
		if got[i].OK {
			accepted++
		}
		comparePatternSuite(t, c, got[i])
	}
	t.Logf("Random grammar pattern full method parity: %d patterns (%d compiled)", len(cases), accepted)
}

func TestGlobalEmptyMatchGoSemantics(t *testing.T) {
	for _, src := range []string{`\s*`, `a*`, `(?:|a)`, `^|$`, `\b`, `\B`, `x*?`} {
		gre := jsre.MustCompile(src, "g")
		got := gre.FindAllString("a b", -1)
		// Reference Go check and differential through Blood.
		cases := []suiteCase{{Src: src, Flags: "g", Inputs: []string{"a b", "", "aaa", "a\u00a0b"}}}
		bgot := runReSuite(t, cases, 1)
		comparePatternSuite(t, cases[0], bgot[0])
		t.Logf("FindAllString(%q) on a b = %q (len %d)", src, got, len(got))
	}
}

func extractNonTestOnly(t *testing.T) []patternCase {
	lits, _ := extractJSReCompiles(t, true)
	return lits
}
