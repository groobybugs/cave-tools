//go:build parityblood

package searchparity

import (
	"testing"
)

func TestFindParity(t *testing.T) {
	dir := fixture(t)
	writeFixture(t, dir, "one/only.txt", "only\n")
	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	cases := []struct {
		name string
		args string
	}{
		{name: "ts", args: `{"pattern":"**/*.ts","path":"."}`},
		{name: "markdown", args: `{"pattern":"*.md","path":".","limit":50}`},
		{name: "all", args: `{"pattern":"*","path":"."}`},
		{name: "limit-notice", args: `{"pattern":"*","path":"one","limit":1}`},
		{name: "hidden-false", args: `{"pattern":"*","path":".","hidden":false}`},
		{name: "hidden-true", args: `{"pattern":"*","path":".","hidden":true}`},
		{name: "hidden-string-false", args: `{"pattern":"*","path":".","hidden":"false"}`},
		{name: "hidden-zero", args: `{"pattern":"*","path":".","hidden":0}`},
		{name: "hidden-null", args: `{"pattern":"*","path":".","hidden":null}`},
		{name: "no-files", args: `{"pattern":"*.nope","path":"."}`},
		{name: "missing-dir", args: `{"pattern":"*","path":"nope"}`},
		{name: "file-not-dir", args: `{"pattern":"*","path":"a.ts"}`},
		{name: "empty-path", args: `{"pattern":"*","path":""}`},
		{name: "missing-pattern", args: `{}`},
		{name: "null-pattern", args: `{"pattern":null}`},
		{name: "number-pattern", args: `{"pattern":42}`},
		{name: "bool-pattern", args: `{"pattern":true}`},
		{name: "array-pattern", args: `{"pattern":["*.ts"]}`},
		{name: "object-pattern", args: `{"pattern":{"a":1}}`},
		{name: "limit-null", args: `{"pattern":"*","path":"one","limit":null}`},
		{name: "limit-string", args: `{"pattern":"*","path":"one","limit":"2"}`},
		{name: "limit-bool", args: `{"pattern":"*","path":"one","limit":true}`},
		{name: "limit-array", args: `{"pattern":"*","path":"one","limit":[2]}`},
		{name: "limit-object", args: `{"pattern":"*","path":"one","limit":{"a":1}}`},
		{name: "limit-negative", args: `{"pattern":"*","path":"one","limit":-1}`},
		{name: "limit-zero", args: `{"pattern":"*","path":"one","limit":0}`},
		{name: "limit-fraction", args: `{"pattern":"*","path":"one","limit":1.5}`},
		{name: "limit-huge", args: `{"pattern":"*","path":"one","limit":1e300}`},
		{name: "path-null", args: `{"pattern":"*","path":null}`},
		{name: "path-number", args: `{"pattern":"*","path":42}`},
		{name: "path-bool", args: `{"pattern":"*","path":true}`},
		{name: "path-array", args: `{"pattern":"*","path":["sub"]}`},
		{name: "path-object", args: `{"pattern":"*","path":{"x":1}}`},
		{name: "trailing-slash", args: `{"pattern":"*","path":"./"}`},
		{name: "subdir", args: `{"pattern":"*","path":"sub"}`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			checkHandleOpts(t, p, dir, "find", decodeArgs(t, testCase.args), true)
		})
	}
}

func TestFindDefinitionParity(t *testing.T) {
	p := startProbe(t)
	checkDefinition(t, p, "find", "cave__find",
		"Use instead of Glob/find (fd or Node fallback). Returns paths relative to path, trimmed to a budget.",
		`{"readOnlyHint":true}`,
		`{"type":"object","properties":{"pattern":{"type":"string","description":"e.g. '**/*.ts'"},"path":{"type":"string"},"limit":{"type":"number","description":"Max results (default 1000)"},"hidden":{"type":"boolean","description":"Include dotfiles; false matches opencode glob","default":true}},"required":["pattern"]}`)
}
