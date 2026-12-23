//go:build parityblood

package redactparity

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

type probeSig struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	Params     string `json:"params"`
	ReturnType string `json:"return_type"`
	IsAsync    bool   `json:"is_async"`
	IsExported bool   `json:"is_exported"`
	Indent     int64  `json:"indent"`
}

func sigsToProbe(sigs []compression.Signature) []probeSig {
	out := make([]probeSig, 0, len(sigs))
	for _, s := range sigs {
		out = append(out, probeSig{
			Kind:       string(s.Kind),
			Name:       s.Name,
			Params:     s.Params,
			ReturnType: s.ReturnType,
			IsAsync:    s.IsAsync,
			IsExported: s.IsExported,
			Indent:     int64(s.Indent),
		})
	}
	return out
}

func classifyFixedCases() []strCase {
	return []strCase{
		{"dev server passthrough", "npm run dev"},
		{"auth passthrough", "gh auth login"},
		{"curl verbatim", "curl https://api.example.com"},
		{"gh api verbatim", "gh api repos/owner/repo/issues"},
		{"test compressible", "cargo test"},
		{"git status compressible", "git status"},
		{"trimmed ssh passthrough", "  ssh host  "},
		{"pnpm dev passthrough", "pnpm dev"},
		{"vite passthrough", "vite"},
		{"git commit passthrough", "git commit -m x"},
		{"docker inspect verbatim", "docker inspect x"},
		{"docker exec passthrough", "docker exec -it x sh"},
		{"cat verbatim", "cat file"},
		{"aws output json verbatim", "aws s3api list-buckets --output json"},
		{"aws output json equals verbatim", "aws s3 ls --output=json"},
		{"aws without output stays compressible", "aws s3 ls"},
		{"kubectl get verbatim", "kubectl get pods"},
		{"npm install compressible", "npm install"},
		{"echo compressible", " echo hi "},
		{"nbsp ssh passthrough", "ssh\u00a0host"},
		{"nbsp cat verbatim", "cat\u00a0file"},
		{"nbsp padded ssh passthrough", "\u00a0ssh\u00a0host\u00a0"},
		{"bom padded ssh passthrough", "\ufeffssh\u00a0host"},
		{"empty", ""},
		{"spaces only", "   \t\n "},
		{"auth login prefix", "auth login"},
		{"auth logout prefix", "auth logout"},
		{"auth status prefix", "auth status"},
		{"gh auth prefix", "gh auth status"},
		{"npm login", "npm login"},
		{"pnpm login", "pnpm login"},
		{"yarn login", "yarn login"},
		{"scp", "scp file host:/tmp"},
		{"rsync", "rsync -a a b"},
		{"kubectl exec", "kubectl exec -it pod -- sh"},
		{"vim embedded", "sudo vim file"},
		{"nano embedded", "sudo nano file"},
		{"less embedded", "log | less"},
		{"more embedded", "log | more"},
		{"man embedded", "run man page"},
		{"pnpm run dev", "pnpm run dev"},
		{"yarn dev", "yarn dev"},
		{"cargo watch", "cargo watch -x test"},
		{"next dev", "next dev"},
		{"vitepress", "vitepress dev"},
		{"astro dev", "astro dev"},
		{"nuxt dev", "nuxt dev"},
		{"webpack serve", "webpack serve"},
		{"wget verbatim", "wget https://example.com/x"},
		{"glab api verbatim", "glab api projects"},
		{"jq verbatim", "jq . file.json"},
		{"yq verbatim", "yq . file.yaml"},
		{"head embedded", "cat x | head -5"},
		{"tail embedded", "cat x | tail -5"},
		{"terraform show", "terraform show"},
		{"newline in command", "ssh host\nignored"},
	}
}

func TestClassifyParity(t *testing.T) {
	cases := classifyFixedCases()
	rng := rand.New(rand.NewSource(101))
	pieces := []string{
		"ssh ", "cat ", "curl ", "aws s3 ls --output json", "npm run dev", "git commit ",
		"docker exec ", "kubectl get ", "vim ", "man ", "vite", "cargo watch",
		"\u00a0", "\ufeff", " ", "\t", "x", "auth login", "gh auth", "pnpm login",
	}
	for i := 0; i < 2000; i++ {
		count := rng.Intn(4)
		var b strings.Builder
		for j := 0; j < count; j++ {
			b.WriteString(pieces[rng.Intn(len(pieces))])
		}
		cases = append(cases, strCase{name: shortLabel("classify_random", b.String()), input: b.String()})
	}
	reqs := make([]map[string]any, len(cases))
	labels := make([]string, len(cases))
	wants := make([]any, len(cases))
	for i, c := range cases {
		reqs[i] = makeReq("classify_command", map[string]any{"s1": c.input})
		labels[i] = c.name
		wants[i] = compression.ClassifyCommand(c.input)
	}
	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}

func repetitionFixedCases() []strCase {
	line := "the same log line repeats a lot and must shrink"
	ids := make([]string, 10)
	for i := range ids {
		ids[i] = "GET /x req=" + string(rune('0'+i)) + " ok payload=hello"
	}
	return []strCase{
		{"empty", ""},
		{"single", "a"},
		{"ten repeated", strings.Join(repeatString(line, 10), "\n")},
		{"nested markers", strings.Join([]string{
			compression.RepetitionMarker(2),
			compression.RepetitionMarker(2),
			compression.RepetitionMarker(2),
		}, "\n")},
		{"ids default", strings.Join(ids, "\n")},
		{"feff only run", strings.Join(append(repeatString("\ufeff", 20), "tail"), "\n")},
		{"space only run", strings.Join(append(repeatString(" ", 20), "tail"), "\n")},
		{"nel only run", strings.Join(append(repeatString("\u0085", 20), "tail"), "\n")},
		{"trailing newline", "0123456789abcdef\n0123456789abcdef\n0123456789abcdef\n"},
		{"marker with wrong prefix", "…x identical lines elided …"},
		{"marker with non-digit", "… x identical lines elided …"},
		{"marker normal", "… 12 identical lines elided …"},
		{"blank lines", "\n\n\n\n"},
		{"mixed run", "aaaaaaaaaaaaaaaaaaaa\nbbbbbbbbbbbbbbbbbbbb\naaaaaaaaaaaaaaaaaaaa\naaaaaaaaaaaaaaaaaaaa\naaaaaaaaaaaaaaaaaaaa"},
	}
}

func TestRepetitionMarkerParity(t *testing.T) {
	values := []int64{-100, -1, 0, 1, 2, 9, 10, 99, 1000, 123456789, 9223372036854775807}
	rng := rand.New(rand.NewSource(202))
	for i := 0; i < 2000; i++ {
		values = append(values, int64(rng.Intn(2000001)-1000000))
	}
	reqs := make([]map[string]any, len(values))
	labels := make([]string, len(values))
	wants := make([]any, len(values))
	for i, v := range values {
		reqs[i] = makeReq("repetition_marker", map[string]any{"i1": v})
		labels[i] = fmt.Sprintf("repetition_marker(%d)", v)
		wants[i] = compression.RepetitionMarker(int(v))
	}
	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}

func TestIsRepetitionMarkerParity(t *testing.T) {
	cases := repetitionFixedCases()
	rng := rand.New(rand.NewSource(203))
	alphabet := []rune("… 0123456789abcXYZ\n\t\u00a0")
	for i := 0; i < 2000; i++ {
		n := rng.Intn(30)
		rs := make([]rune, n)
		for j := range rs {
			rs[j] = alphabet[rng.Intn(len(alphabet))]
		}
		s := string(rs)
		cases = append(cases, strCase{name: shortLabel("is_marker_random", s), input: s})
	}
	reqs := make([]map[string]any, len(cases))
	labels := make([]string, len(cases))
	wants := make([]any, len(cases))
	for i, c := range cases {
		reqs[i] = makeReq("is_repetition_marker", map[string]any{"s1": c.input})
		labels[i] = c.name
		wants[i] = compression.IsRepetitionMarker(c.input)
	}
	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}

type collapseCase struct {
	text   string
	mask   bool
	minRun *int
	name   string
}

func repeatString(s string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = s
	}
	return out
}

func TestCollapseRepetitionParity(t *testing.T) {
	cases := []collapseCase{}
	for _, c := range repetitionFixedCases() {
		cases = append(cases, collapseCase{name: c.name, text: c.input})
	}
	min2 := 2
	min0 := 0
	minNeg := -1
	cases = append(cases,
		collapseCase{name: "mask on", text: "GET /x req=0 ok payload=hello\nGET /x req=1 ok payload=hello\nGET /x req=2 ok payload=hello", mask: true},
		collapseCase{name: "min 2", text: "a\na\nb", minRun: &min2},
		collapseCase{name: "min 0", text: "a\nb", minRun: &min0},
		collapseCase{name: "min -1", text: "a", minRun: &minNeg},
		collapseCase{name: "mask with custom min", text: "line 1 long enough here\nline 2 long enough here\nline 3 long enough here", mask: true, minRun: &min2},
	)
	rng := rand.New(rand.NewSource(204))
	linePool := []string{
		"", "a", " ", "\u00a0", "\ufeff", "GET /x req=0 ok payload=hello",
		"GET /x req=1 ok payload=hello", "0123456789abcdef0123456789abcdef",
		"the same log line repeats a lot and must shrink", "… 2 identical lines elided …",
		"中文相同的行重复出现很多次中文", "tab\tseparated long line of text",
	}
	for i := 0; i < 2000; i++ {
		count := rng.Intn(14)
		lines := make([]string, count)
		for j := range lines {
			lines[j] = linePool[rng.Intn(len(linePool))]
		}
		text := strings.Join(lines, "\n")
		if rng.Intn(4) == 0 {
			text += "\n"
		}
		var minPtr *int
		if rng.Intn(3) != 0 {
			m := rng.Intn(7) - 1
			minPtr = &m
		}
		cases = append(cases, collapseCase{
			name: shortLabel("collapse_random", text), text: text,
			mask: rng.Intn(2) == 0, minRun: minPtr,
		})
	}
	reqs := make([]map[string]any, len(cases))
	labels := make([]string, len(cases))
	wants := make([]any, len(cases))
	for i, c := range cases {
		fields := map[string]any{"s1": c.text, "b1": c.mask}
		if c.minRun != nil {
			fields["opt_i1"] = int64(*c.minRun)
		}
		reqs[i] = makeReq("collapse_repetition", fields)
		labels[i] = c.name
		opts := compression.CollapseRepetitionOptions{MaskDigits: c.mask, MinRun: c.minRun}
		wants[i] = compression.CollapseRepetition(c.text, opts)
	}
	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}

func signatureFixedCases() []strCase {
	tsSample := "export async function loadUser(id: string): Promise<User> {\n  return db.get(id);\n}\n\nclass UserService {\n  constructor() {}\n}\n\nexport interface User {\n  id: string;\n}\n"
	tsSample2 := "export function add(a: number, b: number): number {\n  return a + b;\n}\n\nexport class Box {\n  constructor(public v: number) {}\n}\n"
	tsSample3 := strings.Join([]string{
		"export type ID = string | number;",
		"enum Color { Red }",
		"const MAX = 10;",
		"let count: number = 0;",
		"export const load = async (id: string): Promise<User> => {",
		"  return db.get(id);",
		"};",
		"  export abstract class Base<T> {",
		"}",
		"var legacy: any = 1;",
		"const typed: Loader = (x) => x;",
	}, "\n")
	rustSample := strings.Join([]string{
		"pub async fn fetch(id: u64) -> Result<User> {",
		"  let x = 1;",
		"}",
		"",
		"pub struct User {",
		"    id: u64,",
		"}",
		"pub enum Kind {",
		"    A,",
		"}",
		"pub trait Store {",
		"}",
		"pub type ID = u64;",
		"impl Store for User {",
		"}",
		"impl User {",
		"}",
		"pub const MAX: usize = 10;",
		"static GLOBAL: u8 = 1;",
		"    fn indented(a: u8) -> u8 {",
	}, "\n")
	return []strCase{
		{"typescript sample", tsSample},
		{"typescript sample two", tsSample2},
		{"typescript declaration kinds", tsSample3},
		{"rust declarations", rustSample},
		{"unknown extension", "plain text"},
		{"nbsp indent", "\u00a0export function foo(a: string): void {"},
		{"nbsp inside params", "export function bar(a:\u00a0string):\u00a0\u00a0void {"},
		{"feff before type", "export const x:\ufeffLoader = 1;"},
		{"arrow sample", "export const f = async (a: number): Promise<void> => {}\nconst g = (b) => b\nconst h = 1\n"},
		{"comment near miss", "// export function nope(a: string): void {}"},
		{"no parens", "export function noParens"},
		{"empty", ""},
		{"multiline body", "const before = 1;\nexport function mid(a: number): string {\n  return 'x';\n}\nclass After {}"},
		{"rust doc and comment", "/// doc\n// pub fn commented\npub fn real(x: &str) -> bool {\n    true\n}\nnonpub fn fake() {}"},
		{"rust impl generics", "impl<T> Store<T> for User<T> {}"},
		{"rust struct named async", "pub struct async {}"},
		{"arrow with destructuring", "const f = (a: number, b: string): Promise<void> => {}\n"},
	}
}

func TestSignaturesParity(t *testing.T) {
	type sigCase struct {
		name    string
		content string
		ext     string
	}
	exts := []string{".ts", ".tsx", ".js", ".jsx", ".rs", ".TS", ".RS", ".JSX", ".md", ""}
	cases := []sigCase{}
	for _, c := range signatureFixedCases() {
		ext := ".ts"
		if strings.Contains(c.name, "rust") {
			ext = ".rs"
		} else if c.name == "unknown extension" {
			ext = ".md"
		}
		cases = append(cases, sigCase{name: c.name, content: c.input, ext: ext})
	}
	// Also every fixed case against every extension.
	for _, c := range signatureFixedCases() {
		for _, ext := range exts {
			cases = append(cases, sigCase{name: c.name + " ext " + ext, content: c.input, ext: ext})
		}
	}
	rng := rand.New(rand.NewSource(301))
	linePool := []string{
		"export async function load(id: string): Promise<User> {",
		"export function add(a: number, b: number): number {",
		"export class Box<T> {}",
		"export abstract class Base {",
		"export interface User {",
		"export type ID = string | number;",
		"enum Color { Red }",
		"export enum Color { Red }",
		"const MAX = 10;",
		"let count: number = 0;",
		"var legacy: any = 1;",
		"const f = async (a: number): Promise<void> => {",
		"const g = (b) => b",
		"",
		"\u00a0export function nbsp(a: string): void {",
		"pub async fn fetch(id: u64) -> Result<User> {",
		"pub struct User {",
		"pub enum Kind {",
		"pub trait Store {",
		"pub type ID = u64;",
		"impl Store for User {",
		"impl User {",
		"pub const MAX: usize = 10;",
		"static GLOBAL: u8 = 1;",
		"    fn indented(a: u8) -> u8 {",
		"export const x:\ufeffLoader = 1;",
		"// export function nope() {}",
		"plain line",
	}
	extPool := []string{".ts", ".tsx", ".js", ".jsx", ".rs", ".TS", ".RS", ".md", ""}
	for i := 0; i < 2000; i++ {
		n := rng.Intn(8)
		lines := make([]string, n)
		for j := range lines {
			lines[j] = linePool[rng.Intn(len(linePool))]
		}
		content := strings.Join(lines, "\n")
		ext := extPool[rng.Intn(len(extPool))]
		cases = append(cases, sigCase{name: shortLabel("sig_random", content), content: content, ext: ext})
	}
	reqs := make([]map[string]any, 0, len(cases)*2)
	labels := make([]string, 0, len(cases)*2)
	wants := make([]any, 0, len(cases)*2)
	for _, c := range cases {
		reqs = append(reqs, makeReq("extract_signatures", map[string]any{"s1": c.content, "s2": c.ext}))
		labels = append(labels, "extract "+c.name)
		wants = append(wants, sigsToProbe(compression.ExtractSignatures(c.content, c.ext)))

		reqs = append(reqs, makeReq("format_signatures", map[string]any{"s1": c.content, "s2": c.ext}))
		labels = append(labels, "format_signatures "+c.name)
		wants = append(wants, compression.FormatSignatures(c.content, c.ext))
	}

	// FormatSignature cases, including every kind and unknown kind.
	kinds := []string{"fn", "class", "interface", "type", "enum", "const", "impl", "other"}
	for _, k := range kinds {
		sig := compression.Signature{
			Kind: compression.SignatureKind(k), Name: "Name", Params: "a:  string",
			ReturnType: " Promise<User> ", IsAsync: true, IsExported: true, Indent: 2,
		}
		reqs = append(reqs, formatSignatureReq(sig))
		labels = append(labels, "format_signature kind "+k)
		wants = append(wants, compression.FormatSignature(sig))
	}
	rng2 := rand.New(rand.NewSource(302))
	for i := 0; i < 2000; i++ {
		sig := compression.Signature{
			Kind:       compression.SignatureKind(kinds[rng2.Intn(len(kinds))]),
			Name:       []string{"x", "loadUser", "中文", ""}[rng2.Intn(4)],
			Params:     []string{"", "a: number", "a:\u00a0string,\u00a0b: \ufeffbool", " x "}[rng2.Intn(4)],
			ReturnType: []string{"", "number", "  Promise<  User >  ", "\ufeffLoader\u0085Type"}[rng2.Intn(4)],
			IsAsync:    rng2.Intn(2) == 0,
			IsExported: rng2.Intn(2) == 0,
			Indent:     rng2.Intn(6),
		}
		reqs = append(reqs, formatSignatureReq(sig))
		labels = append(labels, "format_signature random")
		wants = append(wants, compression.FormatSignature(sig))
	}

	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}

func formatSignatureReq(sig compression.Signature) map[string]any {
	return makeReq("format_signature", map[string]any{
		"sig_kind":        string(sig.Kind),
		"sig_name":        sig.Name,
		"sig_params":      sig.Params,
		"sig_return_type": sig.ReturnType,
		"sig_is_async":    sig.IsAsync,
		"sig_is_exported": sig.IsExported,
		"sig_indent":      int64(sig.Indent),
	})
}

func TestAggressiveParity(t *testing.T) {
	pythonSource := "#!/usr/bin/env python3\n# This is a comment\n\ndef hello():\n    # inline comment\n    return 'world'\n\n\nclass Foo:\n    pass\n"
	jsSource := "// header comment\nconst x = 1;\n\n\n\nconst y = 2;\n"
	tsSource := strings.Join([]string{
		`const url = "https://example.com//x"; // trailing comment`,
		"/** doc */",
		"/**",
		" * block doc",
		" */",
		"/* normal */",
		"const t = `template // not comment`;",
		"//! directive",
		"const s = 'a // b';",
		"export function f() {",
		"  /* inline */ const z = 1;",
		"}",
	}, "\n")
	htmlSource := "<html>\n<!-- comment -->\n<body>hi</body>\n</html>\n"
	cases := []struct {
		name    string
		ext     string
		content string
	}{
		{"python shebang and comments", ".py", pythonSource},
		{"js header and blank lines", ".js", jsSource},
		{"doc comments survive", ".TS", tsSource},
		{"html block comments", ".html", htmlSource},
		{"unknown extension", ".md", "a\nb"},
		{"bom before python shebang", ".py", "\ufeff#!/usr/bin/env python3\n# comment\n\n\nprint(1)\n"},
		{"bom before ts shebang", ".ts", "\ufeff#!/usr/bin/env python3\n# comment\n\n\nprint(1)\n"},
		{"bom only line", ".ts", "const a = 1;\n\ufeff\n\n\nconst b = 2;\n"},
		{"empty", ".ts", ""},
		{"sql", ".sql", "-- lead\nSELECT 1; /* trailing */\n-- drop\n"},
		{"nested block", ".js", "a\n/* one\n/* two */\nstill */\nb\n"},
		{"unterminated block", ".js", "a\n/* open\nb\nc\n"},
		{"inline block", ".js", "const a = 1; /* note */\nconst b = 2;\n"},
		{"escaped quote", ".js", "const s = \"a \\\" // b\"; // c\n"},
		{"comment in single quote", ".js", "const s = '//keep'; // drop\n"},
		{"ruby", ".rb", "# comment\nx = 1\n"},
		{"vue", ".vue", "<!-- c -->\n<body>\n"},
		{"not shorter", ".js", "const x = 1;"},
		{"go", ".go", "package main\n// c\nfunc main() {}\n"},
		{"c", ".c", "/* c */\nint main() { return 0; }\n"},
		{"cpp", ".cpp", "// c\nint main() { return 0; }\n"},
		{"h", ".h", "#pragma once\n// c\nint x;\n"},
		{"yaml", ".yaml", "# c\nkey: value\n"},
		{"toml", ".toml", "# c\nkey = 1\n"},
		{"zsh", ".zsh", "#!/bin/zsh\n# c\necho hi\n"},
		{"html", ".htm", "<p><!-- c -->x</p>\n"},
	}
	rng := rand.New(rand.NewSource(401))
	extPool := []string{".ts", ".tsx", ".js", ".jsx", ".rs", ".go", ".c", ".cpp", ".cc", ".h", ".hpp",
		".py", ".sh", ".bash", ".zsh", ".yml", ".yaml", ".toml", ".rb", ".html", ".htm", ".xml",
		".svg", ".vue", ".sql", ".TS", ".Py", ".md", ""}
	linePool := []string{
		"", " ", "\ufeff", "const x = 1;", "const url = \"https://example.com//x\"; // trailing",
		"/* block */", "/* open", "close */", "/** doc */", "/**", " * doc", " */",
		"// comment", "/// doc", "//! directive", "# comment", "-- comment",
		"<body>hi</body>", "<!-- c -->", "const s = 'a // b';", "const t = `a # b`;",
		"  /* inline */ const z = 1;", "function f() {", "}", "a\u00a0b", "#pragma once",
		"const s = \"a \\\" // b\"; // c", "plain line with 中文",
	}
	for i := 0; i < 2000; i++ {
		n := rng.Intn(12)
		lines := make([]string, n)
		for j := range lines {
			lines[j] = linePool[rng.Intn(len(linePool))]
		}
		content := strings.Join(lines, "\n")
		if rng.Intn(3) == 0 {
			content += "\n"
		}
		ext := extPool[rng.Intn(len(extPool))]
		cases = append(cases, struct {
			name    string
			ext     string
			content string
		}{shortLabel("aggressive_random", content), ext, content})
	}
	reqs := make([]map[string]any, len(cases))
	labels := make([]string, len(cases))
	wants := make([]any, len(cases))
	for i, c := range cases {
		reqs[i] = makeReq("aggressive_compress", map[string]any{"s1": c.content, "s2": c.ext})
		labels[i] = c.name
		wants[i] = compression.AggressiveCompress(c.content, c.ext)
	}
	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}
