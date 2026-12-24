//go:build parityblood

package searchparity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func decodeArgs(t *testing.T, raw string) map[string]any {
	t.Helper()
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatalf("bad args %q: %v", raw, err)
	}
	return args
}

func checkDefinition(t *testing.T, p *probe, tool, wantName, wantDescription, wantAnnotations, wantSchema string) {
	t.Helper()
	reply := p.call(t, map[string]any{"fn": "definition", "tool": tool})
	if !reply.OK {
		t.Fatalf("definition: %s", reply.Error)
	}
	var got struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Annotations string `json:"annotations"`
		InputSchema string `json:"input_schema"`
	}
	if err := json.Unmarshal(reply.Result, &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != wantName {
		t.Fatalf("name = %q, want %q", got.Name, wantName)
	}
	if got.Description != wantDescription {
		t.Fatalf("description = %q, want %q", got.Description, wantDescription)
	}
	if got.Annotations != wantAnnotations {
		t.Fatalf("annotations = %q, want %q", got.Annotations, wantAnnotations)
	}
	if got.InputSchema != wantSchema {
		t.Fatalf("input schema = %q, want %q", got.InputSchema, wantSchema)
	}
}

func TestGrepParity(t *testing.T) {
	dir := fixture(t)
	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	cases := []struct {
		name      string
		args      string
		sortLines bool
	}{
		{name: "matches-a", args: `{"pattern":"ALPHA","path":"a.ts"}`},
		{name: "matches-b", args: `{"pattern":"ALPHA","path":"b.md"}`},
		{name: "glob", args: `{"pattern":"ALPHA","path":".","glob":"*.ts","limit":10}`},
		{name: "include alias", args: `{"pattern":"ALPHA","path":".","include":"*.ts","limit":10}`},
		{name: "caseSensitive false alias", args: `{"pattern":"alpha","path":".","glob":"a.ts","caseSensitive":false,"limit":5}`},
		{name: "ignoreCase wins alias", args: `{"pattern":"alpha","path":".","glob":"a.ts","ignoreCase":true,"caseSensitive":true,"limit":5}`},
		{name: "empty pattern", args: `{"pattern":"   ","path":"."}`},
		{name: "literal", args: `{"pattern":"$5.00","path":".","glob":"lit.txt","literal":true,"limit":5}`},
		{name: "regex-no-match", args: `{"pattern":"$5.00","path":".","glob":"lit.txt","limit":5}`},
		{name: "ignore-case", args: `{"pattern":"alpha","path":".","glob":"a.ts","ignoreCase":true,"limit":5}`},
		{name: "context", args: `{"pattern":"beta","path":".","glob":"a.ts","context":1,"limit":5}`},
		{name: "missing-path", args: `{"pattern":"x","path":"nope","limit":5}`},
		{name: "single-file", args: `{"pattern":"ALPHA","path":"a.ts"}`},
		{name: "per-file-cap", args: `{"pattern":"HIT_TOKEN","path":".","glob":"many.ts","limit":100}`},
		{name: "multi-file-sorted", args: `{"pattern":"ALPHA","path":".","limit":10}`, sortLines: true},
		{name: "limit-one-in-file", args: `{"pattern":"export","path":"a.ts","limit":1}`},
		{name: "invalid-pattern", args: `{"pattern":"(","path":"."}`},
		{name: "invalid-pattern-class", args: `{"pattern":"[","path":"."}`},
		{name: "no-matches", args: `{"pattern":"NO_SUCH_TOKEN","path":"."}`},
		{name: "fractional-context", args: `{"pattern":"three","path":".","glob":"ctx.txt","context":1.5,"limit":5}`},
		{name: "fractional-context-tail", args: `{"pattern":"four","path":".","glob":"ctx.txt","context":1.5,"limit":5}`},
		{name: "fractional-context-integer-start", args: `{"pattern":"one","path":".","glob":"ctx.txt","context":1.5,"limit":5}`},
		{name: "fractional-context-half", args: `{"pattern":"three","path":".","glob":"ctx.txt","context":0.5,"limit":5}`},
		{name: "huge-context", args: `{"pattern":"three","path":".","glob":"ctx.txt","context":1e300,"limit":5}`},
		{name: "string-context-is-zero", args: `{"pattern":"three","path":".","glob":"ctx.txt","context":"1.5","limit":5}`},
		{name: "missing-pattern", args: `{}`},
		{name: "null-pattern", args: `{"pattern":null}`},
		{name: "numeric-pattern", args: `{"pattern":42,"path":"."}`},
		{name: "bool-pattern", args: `{"pattern":true,"path":"."}`},
		{name: "array-pattern", args: `{"pattern":["ALPHA","beta"],"path":"."}`},
		{name: "object-pattern", args: `{"pattern":{"a":1},"path":"."}`},
		{name: "null-path", args: `{"pattern":"ALPHA","path":null}`},
		{name: "numeric-path", args: `{"pattern":"ALPHA","path":42}`},
		{name: "bool-path", args: `{"pattern":"ALPHA","path":true}`},
		{name: "array-path", args: `{"pattern":"ALPHA","path":["a.ts"]}`},
		{name: "object-path", args: `{"pattern":"ALPHA","path":{"x":1}}`},
		{name: "glob-null-include-set", args: `{"pattern":"ALPHA","path":".","glob":null,"include":"*.md","limit":5}`},
		{name: "glob-empty", args: `{"pattern":"ALPHA","path":".","glob":""}`},
		{name: "glob-false", args: `{"pattern":"ALPHA","path":".","glob":false}`},
		{name: "limit-null", args: `{"pattern":"ALPHA","path":".","limit":null}`},
		{name: "limit-string", args: `{"pattern":"HIT_TOKEN","path":"many.ts","limit":"2"}`},
		{name: "limit-bool", args: `{"pattern":"HIT_TOKEN","path":"many.ts","limit":true}`},
		{name: "limit-array", args: `{"pattern":"HIT_TOKEN","path":"many.ts","limit":[3]}`},
		{name: "limit-object", args: `{"pattern":"ALPHA","path":".","limit":{"a":1}}`},
		{name: "limit-negative", args: `{"pattern":"HIT_TOKEN","path":"many.ts","limit":-5}`},
		{name: "limit-fraction", args: `{"pattern":"HIT_TOKEN","path":"many.ts","limit":1.5}`},
		{name: "limit-huge", args: `{"pattern":"ALPHA","path":".","limit":1e21}`},
		{name: "literal-string-true", args: `{"pattern":"ALPHA","path":".","literal":"true"}`},
		{name: "ignoreCase-string", args: `{"pattern":"alpha","path":".","ignoreCase":"true"}`},
		{name: "ignoreCase-false-caseSensitive-true", args: `{"pattern":"alpha","path":".","ignoreCase":false,"caseSensitive":true}`},
		{name: "duplicate-keys", args: `{"pattern":"ALPHA","path":"a.ts","path":"b.md"}`},
		{name: "weird-file-name", args: `{"pattern":"ALPHA","path":"sp ace.ts"}`},
		{name: "unicode-file-name", args: `{"pattern":"ALPHA","path":"üni.ts"}`},
		{name: "quote-file-name", args: `{"pattern":"ALPHA","path":"quote\"name.ts"}`},
		{name: "trailing-slash-dir", args: `{"pattern":"ALPHA","path":"./"}`},
		{name: "subdir", args: `{"pattern":"ALPHA","path":"sub"}`},
		{name: "hidden-file", args: `{"pattern":"ALPHA","path":".hidden/h.ts"}`},
		{name: "path-dot-dot", args: `{"pattern":"ALPHA","path":"..","limit":100}`, sortLines: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			args := decodeArgs(t, testCase.args)
			checkHandleOpts(t, p, dir, "grep", args, testCase.sortLines || grepSearchesDirectory(dir, args))
		})
	}
}

// grepSearchesDirectory reports whether the path argument resolves to a
// directory (or a non-string value): ripgrep emits cross-file matches from
// parallel workers, so those cases compare sorted lines. Single-file searches
// compare exactly.
func grepSearchesDirectory(cwd string, args map[string]any) bool {
	raw, ok := args["path"]
	if !ok {
		return true
	}
	value, isString := raw.(string)
	if !isString || value == "" {
		return true
	}
	info, err := os.Stat(filepath.Join(cwd, value))
	if err != nil {
		return true
	}
	return info.IsDir()
}

func TestGrepDefinitionParity(t *testing.T) {
	p := startProbe(t)
	checkDefinition(t, p, "grep", "cave__grep",
		"Use instead of Grep (ripgrep) to search file contents; respects .gitignore, caps hits per file, and trims output to a budget. Use cave__find for file paths/names, not content search. pattern is a regex by default; set literal=true for literal text (metacharacters are not escaped automatically).",
		`{"readOnlyHint":true}`,
		`{"type":"object","properties":{"pattern":{"type":"string","description":"Regex by default; literal text with literal=true"},"path":{"type":"string","description":"File or directory to search (default: cwd)"},"glob":{"type":"string","description":"File filter, e.g. '*.ts'"},"ignoreCase":{"type":"boolean","description":"Case-insensitive search"},"literal":{"type":"boolean","description":"Treat pattern as literal text, not regex"},"context":{"type":"number","description":"Lines around each match"},"limit":{"type":"number","description":"Max matches (default 100)"},"edit_refs":{"type":"boolean","description":"Tag each match with a range_checksum for cave__edit, so it can be edited without a read."}},"required":["pattern"]}`)
}

// TestGrepArchiveNotice checks that a real long output is budgeted and gets
// the archive handle pointing at the archived full output.
func TestGrepArchiveNotice(t *testing.T) {
	dir, _ := makeLongGrepFixture(t)
	p := startProbe(t)
	env := processEnv()
	resetStates(t, p, dir, env)
	_, bloodValue := checkHandle(t, p, dir, "grep", map[string]any{"pattern": "ALPHA", "path": "long.txt", "limit": float64(10000)})
	text := resultText(bloodValue)
	if !strings.Contains(text, "[cave: full output (400 lines) at ") {
		t.Fatalf("grep output missing archive handle:\n%s", text)
	}
}

func TestGrepNoMatchMessage(t *testing.T) {
	dir := fixture(t)
	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	reply := p.call(t, map[string]any{
		"fn": "handle", "tool": "grep",
		"args": map[string]any{"pattern": "NO_SUCH_TOKEN", "path": "."},
		"ctx":  map[string]any{"cwd": dir, "env": processEnv()},
	})
	if !reply.OK {
		t.Fatalf("probe: %s", reply.Error)
	}
	if !strings.Contains(string(reply.Result), "No matches found") {
		t.Fatalf("result = %s", reply.Result)
	}
}

// TestGrepOneSymbolLookaheadPinned pins the current bgrep dialect behavior:
// `(?!a)` is accepted (not rejected like external rg), and `(?:a)` works.
func TestGrepOneSymbolLookaheadPinned(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "a.txt", "hello\nword\nalpha\n")
	env := processEnv()
	env["CAVE_TOOLS_SEARCH"] = "builtin"
	p := startProbe(t)
	resetStates(t, p, dir, env)
	cases := []struct {
		name    string
		pattern string
		want    string
	}{
		{name: "negative-looking", pattern: "(?!a)", want: "a.txt:1: hello\na.txt:2: word\na.txt:3: alpha"},
		{name: "non-capturing", pattern: "(?:a)", want: "a.txt:3: alpha"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reply := p.call(t, map[string]any{
				"fn":   "handle",
				"tool": "grep",
				"args": map[string]any{"pattern": tc.pattern, "path": "a.txt"},
				"ctx":  map[string]any{"cwd": dir, "env": env},
			})
			if !reply.OK {
				t.Fatalf("probe: %s", reply.Error)
			}
			var value any
			if err := json.Unmarshal(reply.Result, &value); err != nil {
				t.Fatal(err)
			}
			if got := resultText(value); got != tc.want {
				t.Fatalf("pattern %q result = %q, want %q", tc.pattern, got, tc.want)
			}
		})
	}
}
