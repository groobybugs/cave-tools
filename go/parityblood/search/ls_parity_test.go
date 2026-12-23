//go:build parityblood

package searchparity

import (
	"os"
	"testing"
)

func TestLsParity(t *testing.T) {
	dir := lsFixture(t)
	empty := t.TempDir()
	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	cases := []struct {
		name string
		args string
	}{
		{name: "listing", args: `{"path":"."}`},
		{name: "limit", args: `{"path":".","limit":3}`},
		{name: "pagination", args: `{"path":".","limit":2,"offset":2}`},
		{name: "offset-beyond", args: `{"path":".","offset":50}`},
		{name: "string-coercion", args: `{"path":".","offset":"2","limit":"2"}`},
		{name: "empty-dir", args: `{"path":"empty"}`},
		{name: "missing-dir", args: `{"path":"nope"}`},
		{name: "file-not-dir", args: `{"path":"file.txt"}`},
		{name: "default-path", args: `{}`},
		{name: "empty-path", args: `{"path":""}`},
		{name: "null-path", args: `{"path":null}`},
		{name: "number-path", args: `{"path":42}`},
		{name: "bool-path", args: `{"path":true}`},
		{name: "array-path", args: `{"path":["sub"]}`},
		{name: "object-path", args: `{"path":{"x":1}}`},
		{name: "limit-null", args: `{"path":".","limit":null}`},
		{name: "limit-zero", args: `{"path":".","limit":0}`},
		{name: "limit-negative", args: `{"path":".","limit":-1}`},
		{name: "limit-fraction", args: `{"path":".","limit":1.5}`},
		{name: "limit-huge", args: `{"path":".","limit":1e300}`},
		{name: "limit-string", args: `{"path":".","limit":"3"}`},
		{name: "limit-bool", args: `{"path":".","limit":true}`},
		{name: "limit-array", args: `{"path":".","limit":[2]}`},
		{name: "limit-object", args: `{"path":".","limit":{"a":1}}`},
		{name: "offset-null", args: `{"path":".","offset":null}`},
		{name: "offset-zero", args: `{"path":".","offset":0}`},
		{name: "offset-negative", args: `{"path":".","offset":-1}`},
		{name: "offset-fraction", args: `{"path":".","offset":1.5}`},
		{name: "offset-huge", args: `{"path":".","offset":1e300}`},
		{name: "offset-string", args: `{"path":".","offset":"2"}`},
		{name: "offset-bool", args: `{"path":".","offset":true}`},
		{name: "offset-array", args: `{"path":".","offset":[2]}`},
		{name: "offset-object", args: `{"path":".","offset":{"a":1}}`},
		{name: "subdir", args: `{"path":"sub"}`},
		{name: "trailing-slash", args: `{"path":"./"}`},
	}
	if os.Geteuid() != 0 {
		cases = append(cases, struct {
			name string
			args string
		}{name: "permission-denied", args: `{"path":"locked"}`})
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.name == "permission-denied" {
				locked := dir + "/locked"
				if err := os.Mkdir(locked, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
			}
			checkHandle(t, p, dir, "ls", decodeArgs(t, testCase.args))
		})
	}

	t.Run("offset-beyond-empty", func(t *testing.T) {
		checkHandle(t, p, empty, "ls", map[string]any{})
	})
}

func TestLsDefinitionParity(t *testing.T) {
	p := startProbe(t)
	checkDefinition(t, p, "ls", "cave__ls",
		"Use instead of shell ls. Sorted entries, '/' suffix on dirs, dotfiles included, trimmed to a budget.",
		`{"readOnlyHint":true}`,
		`{"type":"object","properties":{"path":{"type":"string"},"limit":{"type":"number","description":"Max entries (default 500)"},"offset":{"type":"number","description":"1-based entry offset","default":1}}}`)
}
