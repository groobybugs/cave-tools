//go:build parityblood

package mutateparity

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/tools"
	"github.com/groobybugs/cave-tools/go/internal/tools/applypatch"
	"github.com/groobybugs/cave-tools/go/internal/tools/edit"
	"github.com/groobybugs/cave-tools/go/internal/tools/invalidate"
	"github.com/groobybugs/cave-tools/go/internal/tools/write"
)

func TestDefinitionsParity(t *testing.T) {
	probe := startProbe(t)
	for _, tool := range []string{"edit", "write", "apply_patch", "invalidate"} {
		t.Run(tool, func(t *testing.T) {
			raw, err := probe.call(t, "definition", map[string]any{"tool": tool})
			if err != nil {
				t.Fatalf("probe definition %s: %v", tool, err)
			}
			bloodVal := decodeJSONAny(t, raw)
			goBytes, err := json.Marshal(goTool(tool))
			if err != nil {
				t.Fatalf("marshal go definition: %v", err)
			}
			goVal := decodeJSONAny(t, goBytes)
			if jsonString(goVal) != jsonString(bloodVal) {
				t.Fatalf("definition mismatch for %s\n go:    %s\n blood: %s", tool, jsonString(goVal), jsonString(bloodVal))
			}
			// Also compare the raw schemas directly.
			switch tool {
			case "edit":
				checkSchema(t, edit.Tool.InputSchema, raw)
			case "write":
				checkSchema(t, write.Tool.InputSchema, raw)
			case "apply_patch":
				checkSchema(t, applypatch.Tool.InputSchema, raw)
			case "invalidate":
				checkSchema(t, invalidate.Tool.InputSchema, raw)
			}
		})
	}
}

func checkSchema(t *testing.T, goSchema json.RawMessage, bloodRaw json.RawMessage) {
	t.Helper()
	var blood map[string]json.RawMessage
	if err := json.Unmarshal(bloodRaw, &blood); err != nil {
		t.Fatalf("decode blood definition: %v", err)
	}
	var goVar any
	if err := json.Unmarshal(goSchema, &goVar); err != nil {
		t.Fatalf("decode go schema: %v", err)
	}
	var bloodVar any
	if err := json.Unmarshal(blood["inputSchema"], &bloodVar); err != nil {
		t.Fatalf("decode blood schema: %v", err)
	}
	if jsonString(goVar) != jsonString(bloodVar) {
		t.Fatalf("schema mismatch\n go:    %s\n blood: %s", jsonString(goVar), jsonString(bloodVar))
	}
}

func deterministicCases() []caseSpec {
	validHash := compression.HashContent([]byte("alpha\nbeta\n"))
	validHashPlain := compression.HashContent([]byte("hello\n"))
	validRange := tools.RangeChecksum([]string{"alpha", "beta", ""}, 1, 1)
	validRange2 := tools.RangeChecksum([]string{"a", "b", "c", ""}, 2, 2)
	cases := []caseSpec{
		// write
		{Name: "write create", Tool: "write", Args: map[string]any{"file_path": "w1.txt", "content": "hello"}},
		{Name: "write overwrite", Tool: "write", Args: map[string]any{"file_path": "w1.txt", "content": "replaced"}, Fixtures: []fixture{fileFixture("w1.txt", "hello")}},
		{Name: "write truncate", Tool: "write", Args: map[string]any{"file_path": "w2.txt", "truncate": true}, Fixtures: []fixture{fileFixture("w2.txt", "will be emptied")}},
		{Name: "write empty content", Tool: "write", Args: map[string]any{"file_path": "w3.txt", "content": ""}, Fixtures: []fixture{fileFixture("w3.txt", "to be cleared")}},
		{Name: "write missing content", Tool: "write", Args: map[string]any{"file_path": "w4.txt"}},
		{Name: "write missing path", Tool: "write", Args: map[string]any{"content": "x"}},
		{Name: "write empty path", Tool: "write", Args: map[string]any{"file_path": "", "content": "x"}},
		{Name: "write null path", Tool: "write", Args: map[string]any{"file_path": nil, "content": "x"}},
		{Name: "write nested", Tool: "write", Args: map[string]any{"file_path": "nested/deep.txt", "content": "nested"}},
		{Name: "write bom preserve", Tool: "write", Args: map[string]any{"file_path": "bom.txt", "content": "after"}, Fixtures: []fixture{fileFixture("bom.txt", "\uFEFFbefore")}},
		{Name: "write bom create", Tool: "write", Args: map[string]any{"file_path": "bom-new.txt", "content": "\uFEFFwithbom"}},
		{Name: "write emoji utf16 count", Tool: "write", Args: map[string]any{"file_path": "emoji.txt", "content": "😀"}},
		{Name: "write numeric path", Tool: "write", Args: map[string]any{"file_path": 5, "content": "x"}},
		{Name: "write bool path", Tool: "write", Args: map[string]any{"file_path": true, "content": "x"}},
		{Name: "write float path", Tool: "write", Args: map[string]any{"file_path": 1234567.0, "content": "x"}},
		{Name: "write tiny float path", Tool: "write", Args: map[string]any{"file_path": 1e-7, "content": "x"}},
		{Name: "write large float path", Tool: "write", Args: map[string]any{"file_path": 1e20, "content": "x"}},
		{Name: "write negative zero path", Tool: "write", Args: map[string]any{"file_path": math.Copysign(0, -1), "content": "x"}},
		{Name: "write object path", Tool: "write", Args: map[string]any{"file_path": map[string]any{"b": 2.0, "a": 1.0}, "content": "x"}},
		{Name: "write array path", Tool: "write", Args: map[string]any{"file_path": []any{1.0, "a", nil}, "content": "x"}},
		{Name: "write truncate nonbool", Tool: "write", Args: map[string]any{"file_path": "w5.txt", "truncate": 1.0, "content": "x"}},
		{Name: "write truncate wins", Tool: "write", Args: map[string]any{"file_path": "w6.txt", "truncate": true, "content": "ignored"}, Fixtures: []fixture{fileFixture("w6.txt", "old")}},
		{Name: "write over directory", Tool: "write", Args: map[string]any{"file_path": "blocked", "content": "x"}, Fixtures: []fixture{{Path: "blocked", Kind: "dir"}}},
		{Name: "write preserves mode", Tool: "write", Args: map[string]any{"file_path": "mode.txt", "content": "changed"}, Fixtures: []fixture{{Path: "mode.txt", Content: "old", Mode: 0o600}}},
		{Name: "write symlink target", Tool: "write", Args: map[string]any{"file_path": "link.txt", "content": "through"}, Fixtures: []fixture{fileFixture("target.txt", "\uFEFFold"), {Path: "link.txt", Kind: "symlink", Target: "target.txt"}}},
		{Name: "write null args", Tool: "write", Args: nil},

		// invalidate
		{Name: "invalidate two files", Tool: "invalidate", Args: map[string]any{"file_paths": []any{"a.txt", "b.txt"}}, Fixtures: []fixture{fileFixture("a.txt", "a"), fileFixture("b.txt", "b")}},
		{Name: "invalidate empty array", Tool: "invalidate", Args: map[string]any{"file_paths": []any{}}},
		{Name: "invalidate missing key", Tool: "invalidate", Args: map[string]any{}},
		{Name: "invalidate non-array string", Tool: "invalidate", Args: map[string]any{"file_paths": "a.txt"}},
		{Name: "invalidate non-array number", Tool: "invalidate", Args: map[string]any{"file_paths": 5.0}},
		{Name: "invalidate non-array null", Tool: "invalidate", Args: map[string]any{"file_paths": nil}},
		{Name: "invalidate non-array bool", Tool: "invalidate", Args: map[string]any{"file_paths": true}},
		{Name: "invalidate non-array object", Tool: "invalidate", Args: map[string]any{"file_paths": map[string]any{"a": 1.0}}},
		{Name: "invalidate mixed values", Tool: "invalidate", Args: map[string]any{"file_paths": []any{"", "a.txt", "", 1.0, true, nil, []any{1.0, nil, "x"}, map[string]any{}, 1e-7, -0.0}}},
		{Name: "invalidate null args", Tool: "invalidate", Args: nil},

		// edit string
		{Name: "edit unique", Tool: "edit", Args: map[string]any{"file_path": "e1.txt", "old_string": "alpha", "new_string": "omega"}, Fixtures: []fixture{fileFixture("e1.txt", "alpha beta beta\n")}},
		{Name: "edit non-unique", Tool: "edit", Args: map[string]any{"file_path": "e2.txt", "old_string": "beta", "new_string": "gamma"}, Fixtures: []fixture{fileFixture("e2.txt", "alpha beta beta\n")}},
		{Name: "edit replace_all", Tool: "edit", Args: map[string]any{"file_path": "e3.txt", "old_string": "beta", "new_string": "gamma", "replace_all": true}, Fixtures: []fixture{fileFixture("e3.txt", "alpha beta beta\n")}},
		{Name: "edit identical", Tool: "edit", Args: map[string]any{"file_path": "e4.txt", "old_string": "alpha", "new_string": "alpha"}, Fixtures: []fixture{fileFixture("e4.txt", "alpha\n")}},
		{Name: "edit empty old_string", Tool: "edit", Args: map[string]any{"file_path": "e5.txt", "old_string": "", "new_string": "x"}, Fixtures: []fixture{fileFixture("e5.txt", "alpha\n")}},
		{Name: "edit already applied", Tool: "edit", Args: map[string]any{"file_path": "e6.txt", "old_string": "old content", "new_string": "new content here"}, Fixtures: []fixture{fileFixture("e6.txt", "new content here\n")}},
		{Name: "edit already applied empty new", Tool: "edit", Args: map[string]any{"file_path": "e6b.txt", "old_string": "zzz", "new_string": ""}, Fixtures: []fixture{fileFixture("e6b.txt", "abc\n")}},
		{Name: "edit unicode punctuation", Tool: "edit", Args: map[string]any{"file_path": "e7.txt", "old_string": `it's a "test" - done`, "new_string": `it's a "test" - changed`}, Fixtures: []fixture{fileFixture("e7.txt", "it’s a “test” — done\n")}},
		{Name: "edit trailing whitespace", Tool: "edit", Args: map[string]any{"file_path": "e8.txt", "old_string": "alpha\nbeta", "new_string": "alpha\nGAMMA"}, Fixtures: []fixture{fileFixture("e8.txt", "alpha   \nbeta\t\n")}},
		{Name: "edit crlf", Tool: "edit", Args: map[string]any{"file_path": "e9.txt", "old_string": "line1\nline2", "new_string": "changed1\nchanged2"}, Fixtures: []fixture{fileFixture("e9.txt", "line1\r\nline2\r\nline3\r\n")}},
		{Name: "edit lf from crlf old", Tool: "edit", Args: map[string]any{"file_path": "e9b.txt", "old_string": "line1\r\nline2", "new_string": "a\r\nb"}, Fixtures: []fixture{fileFixture("e9b.txt", "line1\nline2\nline3\n")}},
		{Name: "edit hint", Tool: "edit", Args: map[string]any{"file_path": "e10.txt", "old_string": "function notHere() {", "new_string": "x"}, Fixtures: []fixture{fileFixture("e10.txt", "function myFunction() {\n  return 42;\n}\n")}},
		{Name: "edit missing file", Tool: "edit", Args: map[string]any{"file_path": "nope.txt", "old_string": "a", "new_string": "b"}},
		{Name: "edit missing file_path", Tool: "edit", Args: map[string]any{"old_string": "a", "new_string": "b"}},
		{Name: "edit alias path", Tool: "edit", Args: map[string]any{"path": "e11.txt", "old_string": "a", "new_string": "b"}, Fixtures: []fixture{fileFixture("e11.txt", "a\n")}},
		{Name: "edit alias path null", Tool: "edit", Args: map[string]any{"path": nil, "old_string": "a", "new_string": "b"}},
		{Name: "edit bad old type", Tool: "edit", Args: map[string]any{"file_path": "e12.txt", "old_string": 5.0, "new_string": "x"}, Fixtures: []fixture{fileFixture("e12.txt", "alpha\n")}},
		{Name: "edit bad path type", Tool: "edit", Args: map[string]any{"file_path": 5.0, "old_string": "alpha", "new_string": "x"}},
		{Name: "edit bad replace_all", Tool: "edit", Args: map[string]any{"file_path": "e13.txt", "old_string": "alpha", "new_string": "x", "replace_all": 1.0}, Fixtures: []fixture{fileFixture("e13.txt", "alpha\n")}},
		{Name: "edit bad content type", Tool: "edit", Args: map[string]any{"file_path": "e14.txt", "start_line": 1.0, "end_line": 1.0, "content": 5.0}, Fixtures: []fixture{fileFixture("e14.txt", "alpha\n")}},
		{Name: "edit bad start type", Tool: "edit", Args: map[string]any{"file_path": "e15.txt", "start_line": "1", "end_line": 1.0, "content": "x"}, Fixtures: []fixture{fileFixture("e15.txt", "alpha\n")}},
		{Name: "edit null args", Tool: "edit", Args: nil},
		{Name: "edit missing everything", Tool: "edit", Args: map[string]any{}},
		{Name: "edit missing mode", Tool: "edit", Args: map[string]any{"file_path": "e16.txt"}, Fixtures: []fixture{fileFixture("e16.txt", "alpha\n")}},
		{Name: "edit missing new string", Tool: "edit", Args: map[string]any{"file_path": "e17.txt", "old_string": "alpha"}, Fixtures: []fixture{fileFixture("e17.txt", "alpha\n")}},
		{Name: "edit null new string", Tool: "edit", Args: map[string]any{"file_path": "e18.txt", "old_string": "alpha", "new_string": nil}, Fixtures: []fixture{fileFixture("e18.txt", "alpha\n")}},
		{Name: "edit old null new", Tool: "edit", Args: map[string]any{"file_path": "e19.txt", "old_string": nil, "new_string": "x"}, Fixtures: []fixture{fileFixture("e19.txt", "alpha\n")}},
		{Name: "edit empty new delete", Tool: "edit", Args: map[string]any{"file_path": "e20.txt", "old_string": "alpha\n", "new_string": ""}, Fixtures: []fixture{fileFixture("e20.txt", "alpha\nbeta\n")}},
		{Name: "edit unicode lower checksum preview", Tool: "edit", Args: map[string]any{"file_path": "u1.txt", "start_line": 1.0, "end_line": 1.0, "content": "B", "expected_range_checksum": "ΑΣΑΣΑΣ"}, Fixtures: []fixture{fileFixture("u1.txt", "a\nb\nc\n")}},
		{Name: "edit dotted I checksum preview", Tool: "edit", Args: map[string]any{"file_path": "u2.txt", "start_line": 1.0, "end_line": 1.0, "content": "B", "expected_range_checksum": strings.Repeat("İ", 10)}, Fixtures: []fixture{fileFixture("u2.txt", "a\nb\nc\n")}},
		{Name: "edit mixed case checksum preview", Tool: "edit", Args: map[string]any{"file_path": "u3.txt", "start_line": 1.0, "end_line": 1.0, "content": "B", "expected_range_checksum": "İΣİΣ"}, Fixtures: []fixture{fileFixture("u3.txt", "a\nb\nc\n")}},
		{Name: "edit hash short unicode", Tool: "edit", Args: map[string]any{"file_path": "h1.txt", "start_line": 1.0, "end_line": 1.0, "content": "x", "expected_hash": "€€€"}, Fixtures: []fixture{fileFixture("h1.txt", "alpha\n")}},
		{Name: "edit hash dotted I short", Tool: "edit", Args: map[string]any{"file_path": "h2.txt", "start_line": 1.0, "end_line": 1.0, "content": "x", "expected_hash": strings.Repeat("İ", 3)}, Fixtures: []fixture{fileFixture("h2.txt", "alpha\n")}},
		{Name: "edit hash non hex", Tool: "edit", Args: map[string]any{"file_path": "h3.txt", "start_line": 1.0, "end_line": 1.0, "content": "x", "expected_hash": "gggggggg"}, Fixtures: []fixture{fileFixture("h3.txt", "alpha\n")}},
		{Name: "edit hash mismatch", Tool: "edit", Args: map[string]any{"file_path": "h4.txt", "start_line": 1.0, "end_line": 1.0, "content": "x", "expected_hash": "deadbeefdeadbeef"}, Fixtures: []fixture{fileFixture("h4.txt", "alpha\n")}},
		{Name: "edit hash valid prefix", Tool: "edit", Args: map[string]any{"file_path": "h5.txt", "start_line": 1.0, "end_line": 1.0, "content": "hello", "expected_hash": validHashPlain[:12]}, Fixtures: []fixture{fileFixture("h5.txt", "hello\n")}},
		{Name: "edit hash valid full", Tool: "edit", Args: map[string]any{"file_path": "h6.txt", "start_line": 1.0, "end_line": 1.0, "content": "ALPHA", "expected_hash": validHash}, Fixtures: []fixture{fileFixture("h6.txt", "alpha\nbeta\n")}},
		{Name: "edit hash mismatch long expected", Tool: "edit", Args: map[string]any{"file_path": "h7.txt", "start_line": 1.0, "end_line": 1.0, "content": "x", "expected_hash": "1234567890abcdef1234567890abcdef"}, Fixtures: []fixture{fileFixture("h7.txt", "alpha\n")}},
		{Name: "edit hash trimmed uppercase", Tool: "edit", Args: map[string]any{"file_path": "h8.txt", "start_line": 1.0, "end_line": 1.0, "content": "bye", "expected_hash": "  " + strings.ToUpper(validHashPlain[:16]) + " "}, Fixtures: []fixture{fileFixture("h8.txt", "hello\n")}},
		{Name: "edit checksum ok", Tool: "edit", Args: map[string]any{"file_path": "c1.txt", "start_line": 2.0, "end_line": 2.0, "content": "B", "expected_range_checksum": validRange2}, Fixtures: []fixture{fileFixture("c1.txt", "a\nb\nc\n")}},
		{Name: "edit checksum bad", Tool: "edit", Args: map[string]any{"file_path": "c2.txt", "start_line": 2.0, "end_line": 2.0, "content": "B", "expected_range_checksum": "ffffffff"}, Fixtures: []fixture{fileFixture("c2.txt", "a\nb\nc\n")}},
		{Name: "edit checksum empty string", Tool: "edit", Args: map[string]any{"file_path": "c3.txt", "start_line": 1.0, "end_line": 1.0, "content": "X", "expected_range_checksum": "   "}, Fixtures: []fixture{fileFixture("c3.txt", "a\n")}},

		// ranges / moves / BOM / mixed EOL
		{Name: "edit range replace", Tool: "edit", Args: map[string]any{"file_path": "r1.txt", "start_line": 2.0, "end_line": 3.0, "content": "TWO\nTHREE"}, Fixtures: []fixture{fileFixture("r1.txt", "one\ntwo\nthree\nfour\n")}},
		{Name: "edit range insert", Tool: "edit", Args: map[string]any{"file_path": "r2.txt", "start_line": 2.0, "end_line": 1.0, "content": "x"}, Fixtures: []fixture{fileFixture("r2.txt", "a\nb\n")}},
		{Name: "edit range delete", Tool: "edit", Args: map[string]any{"file_path": "r3.txt", "start_line": 2.0, "end_line": 2.0, "delete": true}, Fixtures: []fixture{fileFixture("r3.txt", "1\n2\n3\n")}},
		{Name: "edit range delete with content", Tool: "edit", Args: map[string]any{"file_path": "r3b.txt", "start_line": 1.0, "end_line": 1.0, "delete": true, "content": "ignored"}, Fixtures: []fixture{fileFixture("r3b.txt", "alpha\nbeta\n")}},
		{Name: "edit range missing content", Tool: "edit", Args: map[string]any{"file_path": "r3c.txt", "start_line": 1.0, "end_line": 1.0}, Fixtures: []fixture{fileFixture("r3c.txt", "alpha\n")}},
		{Name: "edit range null content", Tool: "edit", Args: map[string]any{"file_path": "r3d.txt", "start_line": 1.0, "end_line": 1.0, "content": nil}, Fixtures: []fixture{fileFixture("r3d.txt", "alpha\n")}},
		{Name: "edit range out of bounds", Tool: "edit", Args: map[string]any{"file_path": "r4.txt", "start_line": 99.0, "end_line": 99.0, "content": "x"}, Fixtures: []fixture{fileFixture("r4.txt", "1\n2\n")}},
		{Name: "edit range bad checksum", Tool: "edit", Args: map[string]any{"file_path": "r5.txt", "start_line": 2.0, "end_line": 2.0, "content": "B", "expected_range_checksum": "ffffffff"}, Fixtures: []fixture{fileFixture("r5.txt", "a\nb\nc\n")}},
		{Name: "edit range checksum ok", Tool: "edit", Args: map[string]any{"file_path": "r5b.txt", "start_line": 2.0, "end_line": 2.0, "content": "B", "expected_range_checksum": validRange2}, Fixtures: []fixture{fileFixture("r5b.txt", "a\nb\nc\n")}},
		{Name: "edit range hash mismatch", Tool: "edit", Args: map[string]any{"file_path": "r6.txt", "start_line": 1.0, "end_line": 1.0, "content": "bye", "expected_hash": "deadbeefdeadbeef"}, Fixtures: []fixture{fileFixture("r6.txt", "hello\n")}},
		{Name: "edit move", Tool: "edit", Args: map[string]any{"file_path": "r7.txt", "start_line": 2.0, "end_line": 3.0, "insert_before": 5.0}, Fixtures: []fixture{fileFixture("r7.txt", "a\nb\nc\nd\n")}},
		{Name: "edit bom range", Tool: "edit", Args: map[string]any{"file_path": "r8.txt", "start_line": 1.0, "end_line": 1.0, "content": "ALPHA"}, Fixtures: []fixture{fileFixture("r8.txt", "\uFEFFalpha\nbeta\n")}},
		{Name: "edit mixed eol range", Tool: "edit", Args: map[string]any{"file_path": "r9.txt", "start_line": 2.0, "end_line": 2.0, "content": "TWO"}, Fixtures: []fixture{fileFixture("r9.txt", "1\r\n2\n3\r\n4\n")}},
		{Name: "edit mixed eol move", Tool: "edit", Args: map[string]any{"file_path": "r9b.txt", "start_line": 1.0, "end_line": 1.0, "insert_before": 5.0}, Fixtures: []fixture{fileFixture("r9b.txt", "1\r\n2\n3\r\n4\n")}},
		{Name: "edit mixed modes", Tool: "edit", Args: map[string]any{"file_path": "r10.txt", "old_string": "one", "new_string": "ONE", "start_line": 1.0, "end_line": 1.0, "content": "ONE"}, Fixtures: []fixture{fileFixture("r10.txt", "one\n")}},
		{Name: "edit range end_line null", Tool: "edit", Args: map[string]any{"file_path": "n1.txt", "start_line": 1.0, "end_line": nil, "content": "INSERTED"}, Fixtures: []fixture{fileFixture("n1.txt", "line1\nline2\n")}},
		{Name: "edit move end_line null", Tool: "edit", Args: map[string]any{"file_path": "n2.txt", "start_line": 1.0, "end_line": nil, "insert_before": 3.0}, Fixtures: []fixture{fileFixture("n2.txt", "line1\nline2\n")}},
		{Name: "edit move missing end", Tool: "edit", Args: map[string]any{"file_path": "n2b.txt", "start_line": 1.0, "insert_before": 2.0}, Fixtures: []fixture{fileFixture("n2b.txt", "line1\n")}},
		{Name: "edit fractional lines", Tool: "edit", Args: map[string]any{"file_path": "n2c.txt", "start_line": 1.0, "end_line": 1.5, "content": "X"}, Fixtures: []fixture{fileFixture("n2c.txt", "line1\nline2\n")}},
		{Name: "edit huge line numbers", Tool: "edit", Args: map[string]any{"file_path": "n2f.txt", "start_line": 1e20, "end_line": 1e20, "content": "X"}, Fixtures: []fixture{fileFixture("n2f.txt", "line1\nline2\n")}},
		{Name: "edit append eof", Tool: "edit", Args: map[string]any{"file_path": "n2d.txt", "start_line": 4.0, "end_line": 3.0, "content": "c"}, Fixtures: []fixture{fileFixture("n2d.txt", "a\nb\n")}},
		{Name: "edit append eof no nl", Tool: "edit", Args: map[string]any{"file_path": "n2e.txt", "start_line": 3.0, "end_line": 2.0, "content": "c"}, Fixtures: []fixture{fileFixture("n2e.txt", "a\nb")}},
		{Name: "edit binary file invalid utf8", Tool: "edit", Args: map[string]any{"file_path": "bin.dat", "old_string": "a", "new_string": "b"}, Fixtures: []fixture{fileFixture("bin.dat", "abc\xff\xfe\n")}},
		{Name: "edit symlink target", Tool: "edit", Args: map[string]any{"file_path": "link.txt", "old_string": "alpha", "new_string": "ALPHA"}, Fixtures: []fixture{fileFixture("target.txt", "alpha\n"), {Path: "link.txt", Kind: "symlink", Target: "target.txt"}}},
		{Name: "edit hint utf16 preview", Tool: "edit", Args: map[string]any{"file_path": "hint.txt", "old_string": "aaaa", "new_string": "x"}, Fixtures: []fixture{fileFixture("hint.txt", "prefix\n"+strings.Repeat("a", 98)+"😀zzzz\n")}},
		{Name: "edit fuzzy off", Tool: "edit", Env: map[string]string{"CAVE_TOOLS_MODE": "enforce", "CAVE_TOOLS_FUZZY_EDIT": "0"}, Args: map[string]any{"file_path": "f1.txt", "old_string": "const x = 1;", "new_string": "const x = 2;"}, Fixtures: []fixture{fileFixture("f1.txt", "const   x   =   1;\n")}},
		{Name: "edit fuzzy on indent", Tool: "edit", Args: map[string]any{"file_path": "f2.txt", "old_string": "return 1;", "new_string": "return 2;"}, Fixtures: []fixture{fileFixture("f2.txt", "function f() {\n        return 1;\n}\n")}},

		// strict proofs
		{Name: "edit strict range no proof", Tool: "edit", Env: map[string]string{"CAVE_TOOLS_MODE": "strict"}, Args: map[string]any{"file_path": "s1.txt", "start_line": 1.0, "end_line": 1.0, "content": "A"}, Fixtures: []fixture{fileFixture("s1.txt", "a\nb\n")}},
		{Name: "edit strict range valid checksum", Tool: "edit", Env: map[string]string{"CAVE_TOOLS_MODE": "strict"}, Args: map[string]any{"file_path": "s1b.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": validRange}, Fixtures: []fixture{fileFixture("s1b.txt", "alpha\nbeta\n")}},
		{Name: "edit strict valid hash", Tool: "edit", Env: map[string]string{"CAVE_TOOLS_MODE": "strict"}, Args: map[string]any{"file_path": "s2.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": validHash}, Fixtures: []fixture{fileFixture("s2.txt", "alpha\nbeta\n")}},
		{Name: "edit strict null hash", Tool: "edit", Env: map[string]string{"CAVE_TOOLS_MODE": "strict"}, Args: map[string]any{"file_path": "s3.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": nil}, Fixtures: []fixture{fileFixture("s3.txt", "alpha\nbeta\n")}},
		{Name: "edit strict null checksum", Tool: "edit", Env: map[string]string{"CAVE_TOOLS_MODE": "strict"}, Args: map[string]any{"file_path": "s4.txt", "start_line": 1.0, "end_line": 1.0, "insert_before": 3.0, "expected_range_checksum": nil}, Fixtures: []fixture{fileFixture("s4.txt", "alpha\nbeta\n")}},
		{Name: "edit strict number checksum", Tool: "edit", Env: map[string]string{"CAVE_TOOLS_MODE": "strict"}, Args: map[string]any{"file_path": "s5.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": 42.0}, Fixtures: []fixture{fileFixture("s5.txt", "alpha\nbeta\n")}},
		{Name: "edit strict bool checksum", Tool: "edit", Env: map[string]string{"CAVE_TOOLS_MODE": "strict"}, Args: map[string]any{"file_path": "s6.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": false}, Fixtures: []fixture{fileFixture("s6.txt", "alpha\nbeta\n")}},
		{Name: "edit strict batch null hash", Tool: "edit", Env: map[string]string{"CAVE_TOOLS_MODE": "strict"}, Args: map[string]any{"file_path": "s7.txt", "expected_hash": nil, "edits": []any{map[string]any{"start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": nil}}}, Fixtures: []fixture{fileFixture("s7.txt", "alpha\nbeta\n")}},
		{Name: "edit strict batch valid range checksum", Tool: "edit", Env: map[string]string{"CAVE_TOOLS_MODE": "strict"}, Args: map[string]any{"file_path": "s8.txt", "edits": []any{map[string]any{"start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": validRange}}}, Fixtures: []fixture{fileFixture("s8.txt", "alpha\nbeta\n")}},

		// off-schema proof values and JS String coercion
		{Name: "edit hash empty object", Tool: "edit", Args: map[string]any{"file_path": "o1.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": map[string]any{}}, Fixtures: []fixture{fileFixture("o1.txt", "alpha\nbeta\n")}},
		{Name: "edit hash empty array", Tool: "edit", Args: map[string]any{"file_path": "o2.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": []any{}}, Fixtures: []fixture{fileFixture("o2.txt", "alpha\nbeta\n")}},
		{Name: "edit hash numeric array", Tool: "edit", Args: map[string]any{"file_path": "o3.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": []any{12345678.0}}, Fixtures: []fixture{fileFixture("o3.txt", "alpha\nbeta\n")}},
		{Name: "edit hash large float", Tool: "edit", Args: map[string]any{"file_path": "o4.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": 12345678.0}, Fixtures: []fixture{fileFixture("o4.txt", "alpha\nbeta\n")}},
		{Name: "edit hash negative zero", Tool: "edit", Args: map[string]any{"file_path": "o5.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": math.Copysign(0, -1)}, Fixtures: []fixture{fileFixture("o5.txt", "alpha\nbeta\n")}},
		{Name: "edit hash tiny exponent", Tool: "edit", Args: map[string]any{"file_path": "o6.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": 1e-6}, Fixtures: []fixture{fileFixture("o6.txt", "alpha\nbeta\n")}},
		{Name: "edit hash sub micro", Tool: "edit", Args: map[string]any{"file_path": "o6b.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": 1e-7}, Fixtures: []fixture{fileFixture("o6b.txt", "alpha\nbeta\n")}},
		{Name: "edit hash upper exponent", Tool: "edit", Args: map[string]any{"file_path": "o7.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_hash": 1e21}, Fixtures: []fixture{fileFixture("o7.txt", "alpha\nbeta\n")}},
		{Name: "edit checksum empty object", Tool: "edit", Args: map[string]any{"file_path": "o8.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": map[string]any{}}, Fixtures: []fixture{fileFixture("o8.txt", "alpha\nbeta\n")}},
		{Name: "edit checksum empty array", Tool: "edit", Args: map[string]any{"file_path": "o9.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": []any{}}, Fixtures: []fixture{fileFixture("o9.txt", "alpha\nbeta\n")}},
		{Name: "edit checksum null slot array", Tool: "edit", Args: map[string]any{"file_path": "o10.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": []any{nil}}, Fixtures: []fixture{fileFixture("o10.txt", "alpha\nbeta\n")}},
		{Name: "edit checksum numeric array", Tool: "edit", Args: map[string]any{"file_path": "o11.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": []any{1.0, 2.0}}, Fixtures: []fixture{fileFixture("o11.txt", "alpha\nbeta\n")}},
		{Name: "edit checksum large float", Tool: "edit", Args: map[string]any{"file_path": "o12.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": 12345678.0}, Fixtures: []fixture{fileFixture("o12.txt", "alpha\nbeta\n")}},
		{Name: "edit checksum negative zero", Tool: "edit", Args: map[string]any{"file_path": "o13.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": math.Copysign(0, -1)}, Fixtures: []fixture{fileFixture("o13.txt", "alpha\nbeta\n")}},
		{Name: "edit checksum tiny exponent", Tool: "edit", Args: map[string]any{"file_path": "o14.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": 1e-6}, Fixtures: []fixture{fileFixture("o14.txt", "alpha\nbeta\n")}},
		{Name: "edit checksum sub micro", Tool: "edit", Args: map[string]any{"file_path": "o15.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": 1e-7}, Fixtures: []fixture{fileFixture("o15.txt", "alpha\nbeta\n")}},
		{Name: "edit checksum fixed large", Tool: "edit", Args: map[string]any{"file_path": "o16.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": 1e20}, Fixtures: []fixture{fileFixture("o16.txt", "alpha\nbeta\n")}},
		{Name: "edit checksum upper exponent", Tool: "edit", Args: map[string]any{"file_path": "o17.txt", "start_line": 1.0, "end_line": 1.0, "content": "A", "expected_range_checksum": 1e21}, Fixtures: []fixture{fileFixture("o17.txt", "alpha\nbeta\n")}},
		{Name: "edit batch multi-file empty array hash", Tool: "edit", Args: map[string]any{"expected_hash": []any{}, "edits": []any{map[string]any{"file_path": "o18a.txt", "start_line": 1.0, "end_line": 1.0, "content": "A"}, map[string]any{"file_path": "o18b.txt", "start_line": 1.0, "end_line": 1.0, "content": "B"}}}, Fixtures: []fixture{fileFixture("o18a.txt", "alpha\n"), fileFixture("o18b.txt", "beta\n")}},

		// batches
		{Name: "edit batch strings", Tool: "edit", Args: map[string]any{"file_path": "b1.txt", "edits": []any{map[string]any{"old_string": "alpha", "new_string": "one"}, map[string]any{"old_string": "gamma", "new_string": "three"}}}, Fixtures: []fixture{fileFixture("b1.txt", "alpha beta gamma delta\n")}},
		{Name: "edit batch overlap", Tool: "edit", Args: map[string]any{"file_path": "b2.txt", "edits": []any{map[string]any{"old_string": "foo bar", "new_string": "x"}, map[string]any{"old_string": "bar baz", "new_string": "y"}}}, Fixtures: []fixture{fileFixture("b2.txt", "foo bar baz\n")}},
		{Name: "edit batch multi-file", Tool: "edit", Args: map[string]any{"edits": []any{map[string]any{"file_path": "b3a.txt", "start_line": 1.0, "end_line": 1.0, "content": "X"}, map[string]any{"file_path": "b3b.txt", "old_string": "y", "new_string": "Y"}}}, Fixtures: []fixture{fileFixture("b3a.txt", "x\n"), fileFixture("b3b.txt", "y\n")}},
		{Name: "edit batch ranges", Tool: "edit", Args: map[string]any{"file_path": "b4.txt", "edits": []any{map[string]any{"start_line": 1.0, "end_line": 1.0, "content": "A"}, map[string]any{"start_line": 4.0, "end_line": 5.0, "content": "D\nE"}}}, Fixtures: []fixture{fileFixture("b4.txt", "1\n2\n3\n4\n5\n")}},
		{Name: "edit batch move+range", Tool: "edit", Args: map[string]any{"file_path": "b5.txt", "edits": []any{map[string]any{"start_line": 1.0, "end_line": 2.0, "insert_before": 5.0}, map[string]any{"start_line": 3.0, "end_line": 3.0, "content": "X"}}}, Fixtures: []fixture{fileFixture("b5.txt", "1\n2\n3\n4\n")}},
		{Name: "edit batch same-point inserts", Tool: "edit", Args: map[string]any{"file_path": "b6.txt", "edits": []any{map[string]any{"start_line": 2.0, "end_line": 1.0, "content": "A"}, map[string]any{"start_line": 2.0, "end_line": 1.0, "content": "B"}}}, Fixtures: []fixture{fileFixture("b6.txt", "1\n2\n3\n")}},
		{Name: "edit batch empty", Tool: "edit", Args: map[string]any{"file_path": "b7.txt", "edits": []any{}}, Fixtures: []fixture{fileFixture("b7.txt", "x\n")}},
		{Name: "edit batch alias clash", Tool: "edit", Args: map[string]any{"edits": []any{map[string]any{"file_path": "sub/../b8.txt", "old_string": "one", "new_string": "ONE"}, map[string]any{"file_path": "b8.txt", "old_string": "two", "new_string": "TWO"}}}, Fixtures: []fixture{fileFixture("b8.txt", "one\ntwo\n"), {Path: "sub", Kind: "dir"}}},
		{Name: "edit batch missing new_string", Tool: "edit", Args: map[string]any{"file_path": "b9.txt", "edits": []any{map[string]any{"old_string": "alpha"}}}, Fixtures: []fixture{fileFixture("b9.txt", "alpha\n")}},
		{Name: "edit batch default plus override", Tool: "edit", Args: map[string]any{"file_path": "d1.txt", "edits": []any{map[string]any{"old_string": "alpha", "new_string": "ALPHA"}, map[string]any{"file_path": "d2.txt", "old_string": "beta", "new_string": "BETA"}}}, Fixtures: []fixture{fileFixture("d1.txt", "alpha\n"), fileFixture("d2.txt", "beta\n")}},
		{Name: "edit batch delete with content", Tool: "edit", Args: map[string]any{"file_path": "d3.txt", "edits": []any{map[string]any{"start_line": 1.0, "end_line": 1.0, "delete": true, "content": "ignored"}}}, Fixtures: []fixture{fileFixture("d3.txt", "alpha\nbeta\n")}},
		{Name: "edit batch range content null", Tool: "edit", Args: map[string]any{"file_path": "d3b.txt", "edits": []any{map[string]any{"start_line": 1.0, "end_line": 1.0, "content": nil}}}, Fixtures: []fixture{fileFixture("d3b.txt", "alpha\nbeta\n")}},
		{Name: "edit batch guards insert inside", Tool: "edit", Args: map[string]any{"file_path": "g1.txt", "edits": []any{map[string]any{"start_line": 3.0, "end_line": 6.0, "content": "X"}, map[string]any{"start_line": 5.0, "end_line": 4.0, "content": "y"}}}, Fixtures: []fixture{fileFixture("g1.txt", "1\n2\n3\n4\n5\n6\n")}},
		{Name: "edit batch guards insert start", Tool: "edit", Args: map[string]any{"file_path": "g2.txt", "edits": []any{map[string]any{"start_line": 3.0, "end_line": 5.0, "content": "X"}, map[string]any{"start_line": 3.0, "end_line": 2.0, "content": "y"}}}, Fixtures: []fixture{fileFixture("g2.txt", "1\n2\n3\n4\n5\n")}},
		{Name: "edit batch guards insert after", Tool: "edit", Args: map[string]any{"file_path": "g3.txt", "edits": []any{map[string]any{"start_line": 3.0, "end_line": 4.0, "content": "X"}, map[string]any{"start_line": 5.0, "end_line": 4.0, "content": "y"}}}, Fixtures: []fixture{fileFixture("g3.txt", "1\n2\n3\n4\n5\n")}},
		{Name: "edit batch move multiple", Tool: "edit", Args: map[string]any{"file_path": "g4.txt", "edits": []any{map[string]any{"start_line": 1.0, "end_line": 2.0, "insert_before": 5.0}, map[string]any{"start_line": 3.0, "end_line": 3.0, "insert_before": 1.0}}}, Fixtures: []fixture{fileFixture("g4.txt", "1\n2\n3\n4\n")}},
		{Name: "edit batch strings overlap", Tool: "edit", Args: map[string]any{"file_path": "g5.txt", "edits": []any{map[string]any{"old_string": "foo", "new_string": "x", "replace_all": true}, map[string]any{"old_string": "foo", "new_string": "y"}}}, Fixtures: []fixture{fileFixture("g5.txt", "foo foo\n")}},
		{Name: "edit batch string miss", Tool: "edit", Args: map[string]any{"file_path": "g6.txt", "edits": []any{map[string]any{"old_string": "x", "new_string": "1"}, map[string]any{"old_string": "'a'", "new_string": "'b'", "replace_all": true}}}, Fixtures: []fixture{fileFixture("g6.txt", "‘a’ and ‘a’\n")}},
		{Name: "edit batch same literal file", Tool: "edit", Args: map[string]any{"edits": []any{map[string]any{"file_path": "h1.txt", "old_string": "one", "new_string": "ONE"}, map[string]any{"file_path": "h1.txt", "old_string": "two", "new_string": "TWO"}}}, Fixtures: []fixture{fileFixture("h1.txt", "one\ntwo\n")}},
		{Name: "edit batch missing second file", Tool: "edit", Args: map[string]any{"edits": []any{map[string]any{"file_path": "i1.txt", "old_string": "alpha", "new_string": "ALPHA"}, map[string]any{"file_path": "i2.txt", "old_string": "beta", "new_string": "BETA"}}}, Fixtures: []fixture{fileFixture("i1.txt", "alpha\n")}},
		{Name: "edit batch global index", Tool: "edit", Args: map[string]any{"edits": []any{map[string]any{"file_path": "j1.txt", "old_string": "one", "new_string": "ONE"}, map[string]any{"file_path": "j1.txt", "old_string": "two", "new_string": "TWO"}, map[string]any{"file_path": "j2.txt", "old_string": "three", "new_string": "THREE"}, map[string]any{"file_path": "j2.txt", "old_string": "missing", "new_string": "X"}}}, Fixtures: []fixture{fileFixture("j1.txt", "one\ntwo\n"), fileFixture("j2.txt", "three\n")}},
		{Name: "edit batch top-level hash multi-file", Tool: "edit", Args: map[string]any{"expected_hash": strings.Repeat("0", 64), "edits": []any{map[string]any{"file_path": "k1.txt", "old_string": "a", "new_string": "A"}, map[string]any{"file_path": "k2.txt", "old_string": "b", "new_string": "B"}}}, Fixtures: []fixture{fileFixture("k1.txt", "a\n"), fileFixture("k2.txt", "b\n")}},
		{Name: "edit batch item null", Tool: "edit", Args: map[string]any{"file_path": "k3.txt", "edits": []any{nil}}, Fixtures: []fixture{fileFixture("k3.txt", "a\n")}},
		{Name: "edit batch wrong type", Tool: "edit", Args: map[string]any{"file_path": "k4.txt", "edits": "not-an-array"}, Fixtures: []fixture{fileFixture("k4.txt", "a\n")}},
		{Name: "edit batch mixed single field", Tool: "edit", Args: map[string]any{"file_path": "k5.txt", "old_string": "alpha", "new_string": "ALPHA", "edits": []any{map[string]any{"old_string": "alpha", "new_string": "ALPHA"}}}, Fixtures: []fixture{fileFixture("k5.txt", "alpha\n")}},
		{Name: "edit batch item bad field type", Tool: "edit", Args: map[string]any{"file_path": "k6.txt", "edits": []any{map[string]any{"old_string": 5.0, "new_string": "x"}}}, Fixtures: []fixture{fileFixture("k6.txt", "alpha\n")}},
		{Name: "edit batch range null delete start", Tool: "edit", Args: map[string]any{"file_path": "k7.txt", "edits": []any{map[string]any{"start_line": nil, "end_line": 2.0, "delete": true}}}, Fixtures: []fixture{fileFixture("k7.txt", "line1\nline2\n")}},
		{Name: "edit batch range end null", Tool: "edit", Args: map[string]any{"file_path": "k8.txt", "edits": []any{map[string]any{"start_line": 1.0, "end_line": nil, "content": "INSERTED"}}}, Fixtures: []fixture{fileFixture("k8.txt", "line1\nline2\n")}},
		{Name: "edit batch move end null", Tool: "edit", Args: map[string]any{"file_path": "k9.txt", "edits": []any{map[string]any{"start_line": 1.0, "end_line": nil, "insert_before": 3.0}}}, Fixtures: []fixture{fileFixture("k9.txt", "line1\nline2\n")}},
		{Name: "edit batch cross-file string then range", Tool: "edit", Args: map[string]any{"edits": []any{map[string]any{"file_path": "k10a.txt", "old_string": "alpha", "new_string": "ALPHA"}, map[string]any{"file_path": "k10b.txt", "start_line": 1.0, "end_line": 1.0, "content": "X"}}}, Fixtures: []fixture{fileFixture("k10a.txt", "alpha\n"), fileFixture("k10b.txt", "b\n")}},
		{Name: "edit batch top-level operation field", Tool: "edit", Args: map[string]any{"file_path": "k11.txt", "start_line": 1.0, "edits": []any{map[string]any{"old_string": "a", "new_string": "b"}}}, Fixtures: []fixture{fileFixture("k11.txt", "a\n")}},

		// apply_patch
		{Name: "patch add", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: p1.txt\n+one\n+two\n*** End Patch"}},
		{Name: "patch add no space after colon", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File:nospace.txt\n+one\n*** End Patch"}},
		{Name: "patch update no space after colon", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File:nospace-u.txt\n@@\n-one\n+ONE\n*** End Patch"}, Fixtures: []fixture{fileFixture("nospace-u.txt", "one\n")}},
		{Name: "patch move no space after colon", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File:nospace-m.txt\n*** Move to:nospace-dst.txt\n@@\n-one\n+ONE\n*** End Patch"}, Fixtures: []fixture{fileFixture("nospace-m.txt", "one\n")}},
		{Name: "patch add no trailing newline patch", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: p1b.txt\n+no-newline-in-file\n*** End Patch"}},
		{Name: "patch update", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: p2.txt\n@@\n-one\n+ONE\n two\n*** End Patch"}, Fixtures: []fixture{fileFixture("p2.txt", "one\ntwo\n")}},
		{Name: "patch delete", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Delete File: p3.txt\n*** End Patch"}, Fixtures: []fixture{fileFixture("p3.txt", "gone\n")}},
		{Name: "patch move", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: p4.txt\n*** Move to: moved/p4.txt\n@@\n-old\n+new\n*** End Patch"}, Fixtures: []fixture{fileFixture("p4.txt", "old\n")}},
		{Name: "patch multi hunk", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: p5.txt\n@@\n-line2\n+changed2\n@@\n-line4\n+changed4\n*** End Patch"}, Fixtures: []fixture{fileFixture("p5.txt", "line1\nline2\nline3\nline4\n")}},
		{Name: "patch context", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: p6.txt\n@@ fn b\n-x=10\n+x=11\n*** End Patch"}, Fixtures: []fixture{fileFixture("p6.txt", "fn a\nx=10\ny=2\nfn b\nx=10\ny=20\n")}},
		{Name: "patch eof anchor", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: p7.txt\n@@\n-last\n+end\n*** End of File\n*** End Patch"}, Fixtures: []fixture{fileFixture("p7.txt", "alpha\nlast\n")}},
		{Name: "patch heredoc", Tool: "apply_patch", Args: map[string]any{"patchText": "cat <<'EOF'\n*** Begin Patch\n*** Add File: p8.txt\n+heredoc\n*** End Patch\nEOF"}},
		{Name: "patch bare heredoc", Tool: "apply_patch", Args: map[string]any{"patchText": "<<EOF\n*** Begin Patch\n*** Add File: p8b.txt\n+no cat\n*** End Patch\nEOF"}},
		{Name: "patch heredoc double quote trailing ws", Tool: "apply_patch", Args: map[string]any{"patchText": "cat <<\"END\"  \n*** Begin Patch\n*** Add File: p8c.txt\n+x\n*** End Patch\nEND  \n"}},
		{Name: "patch heredoc mismatched", Tool: "apply_patch", Args: map[string]any{"patchText": "<<EOF\n*** Begin Patch\n*** Add File: p8d.txt\n+x\n*** End Patch\nOTHER"}},
		{Name: "patch heredoc no newline header", Tool: "apply_patch", Args: map[string]any{"patchText": "<<EOF body\nEOF"}},
		{Name: "patch heredoc cat without space", Tool: "apply_patch", Args: map[string]any{"patchText": "cat<<EOF\nbody\nEOF"}},
		{Name: "patch heredoc delimiter needs word", Tool: "apply_patch", Args: map[string]any{"patchText": "<<--\nbody\n--"}},
		{Name: "patch heredoc empty body", Tool: "apply_patch", Args: map[string]any{"patchText": "<<EOF\n\nEOF"}},
		{Name: "patch unicode", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: p9.txt\n@@\n-He said \"hello\"\n+He said \"hi\"\n*** End Patch"}, Fixtures: []fixture{fileFixture("p9.txt", "He said “hello”\nsome—dash\nend\n")}},
		{Name: "patch nbsp", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: p9b.txt\n@@\n-line1 end\n+line1 changed\n*** End Patch"}, Fixtures: []fixture{fileFixture("p9b.txt", "line1\u00A0end\nline2\n")}},
		{Name: "patch bom", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: p10.cs\n@@\n class Test {}\n+class Next {}\n*** End Patch"}, Fixtures: []fixture{fileFixture("p10.cs", "\uFEFFusing System;\n\nclass Test {}\n")}},
		{Name: "patch missing update", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: nope.txt\n@@\n-a\n+b\n*** End Patch"}},
		{Name: "patch empty", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** End Patch"}},
		{Name: "patch invalid", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Frobnicate File: foo\n*** End Patch"}},
		{Name: "patch missing text", Tool: "apply_patch", Args: map[string]any{}},
		{Name: "patch blank text", Tool: "apply_patch", Args: map[string]any{"patchText": "   \n\t "}},
		{Name: "patch bool text", Tool: "apply_patch", Args: map[string]any{"patchText": true}},
		{Name: "patch false text", Tool: "apply_patch", Args: map[string]any{"patchText": false}},
		{Name: "patch number text", Tool: "apply_patch", Args: map[string]any{"patchText": 1234567.0}},
		{Name: "patch array text", Tool: "apply_patch", Args: map[string]any{"patchText": []any{1.0, "a", nil}}},
		{Name: "patch object text", Tool: "apply_patch", Args: map[string]any{"patchText": map[string]any{"a": 1.0}}},
		{Name: "patch move+add", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: p11.txt\n*** Move to: p11dst.txt\n@@\n-src\n+from-src\n*** Add File: p11dst.txt\n+from-add\n*** End Patch"}, Fixtures: []fixture{fileFixture("p11.txt", "src\n")}},
		{Name: "patch delete directory", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Delete File: adir\n*** End Patch"}, Fixtures: []fixture{fileFixture("adir/keep.txt", "x\n")}},
		{Name: "patch add over directory", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: adir\n+bad\n*** End Patch"}, Fixtures: []fixture{{Path: "adir", Kind: "dir"}}},
		{Name: "patch move over directory", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: mdsrc.txt\n*** Move to: mddir\n@@\n-a\n+b\n*** End Patch"}, Fixtures: []fixture{fileFixture("mdsrc.txt", "a\n"), {Path: "mddir", Kind: "dir", Mode: 0o755}}},
		{Name: "patch environment id", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Environment ID: remote\n*** Add File: env.txt\n+content\n*** End Patch"}},
		{Name: "patch environment only empty", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Environment ID: remote\n*** End Patch"}},
		{Name: "patch garbage hunk line", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: g1.txt\n@@\n-old\n+new\ngarbage\n*** End Patch"}, Fixtures: []fixture{fileFixture("g1.txt", "old\n")}},
		{Name: "patch garbage add line", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: g2.txt\n+ok\nnot-plus\n*** End Patch"}},
		{Name: "patch missing end marker", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: x.txt\n+x\n"}},
		{Name: "patch atomic missing update", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: atomic/created.txt\n+hello\n*** Update File: atomic/missing.txt\n@@\n-old\n+new\n*** End Patch"}},
		{Name: "patch missing context", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: ctx/modify.txt\n@@\n-missing\n+changed\n*** End Patch"}, Fixtures: []fixture{fileFixture("ctx/modify.txt", "line1\nline2\n")}},
		{Name: "patch conflict self move", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: self.txt\n*** Move to: self.txt\n@@\n-stay\n+changed\n*** End Patch"}, Fixtures: []fixture{fileFixture("self.txt", "stay\n")}},
		{Name: "patch conflict move+update dst", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: mu-src.txt\n*** Move to: mu-dst.txt\n@@\n-src\n+from-src\n*** Update File: mu-dst.txt\n@@\n-existing\n+changed\n*** End Patch"}, Fixtures: []fixture{fileFixture("mu-src.txt", "src\n"), fileFixture("mu-dst.txt", "existing\n")}},
		{Name: "patch conflict two moves same dst", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: mt-a.txt\n*** Move to: mt-shared.txt\n@@\n-A\n+from-A\n*** Update File: mt-b.txt\n*** Move to: mt-shared.txt\n@@\n-B\n+from-B\n*** End Patch"}, Fixtures: []fixture{fileFixture("mt-a.txt", "A\n"), fileFixture("mt-b.txt", "B\n")}},
		{Name: "patch conflict move+delete dst", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: mdl-src.txt\n*** Move to: mdl-dst.txt\n@@\n-src\n+from-src\n*** Delete File: mdl-dst.txt\n*** End Patch"}, Fixtures: []fixture{fileFixture("mdl-src.txt", "src\n"), fileFixture("mdl-dst.txt", "dst\n")}},
		{Name: "patch conflict swap", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: sw-a.txt\n*** Move to: sw-b.txt\n@@\n-A\n+from-A\n*** Update File: sw-b.txt\n*** Move to: sw-a.txt\n@@\n-B\n+from-B\n*** End Patch"}, Fixtures: []fixture{fileFixture("sw-a.txt", "A\n"), fileFixture("sw-b.txt", "B\n")}},
		{Name: "patch add overwrite", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: dup.txt\n+new content\n*** End Patch"}, Fixtures: []fixture{fileFixture("dup.txt", "old content\n")}},
		{Name: "patch move overwrite bom", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: bom-src.cs\n*** Move to: bom-dst.cs\n@@\n-hello\n+world\n*** End Patch"}, Fixtures: []fixture{fileFixture("bom-src.cs", "\uFEFFhello\n"), fileFixture("bom-dst.cs", "existing\n")}},
		{Name: "patch insert only", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: ins.txt\n@@\n alpha\n+beta\n omega\n*** End Patch"}, Fixtures: []fixture{fileFixture("ins.txt", "alpha\nomega\n")}},
		{Name: "patch append newline", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: nonl.txt\n@@\n-no newline at end\n+first line\n+second line\n*** End Patch"}, Fixtures: []fixture{fileFixture("nonl.txt", "no newline at end")}},
		{Name: "patch legacy blob", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: legacy.txt\n-alpha\n+ALPHA\n beta\n*** End Patch"}, Fixtures: []fixture{fileFixture("legacy.txt", "alpha\nbeta\n")}},
		{Name: "patch trailing ws tier", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: tws.txt\n@@\n-line2\n+changed\n*** End Patch"}, Fixtures: []fixture{fileFixture("tws.txt", "line1  \nline2\nline3   \n")}},
		{Name: "patch leading ws tier", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: lws.txt\n@@\n-line2\n+changed\n*** End Patch"}, Fixtures: []fixture{fileFixture("lws.txt", "  line1\nline2\n  line3\n")}},
		{Name: "patch duplicate updates", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: dupu.txt\n@@\n-a\n+A\n*** Update File: dupu.txt\n@@\n-c\n+C\n*** End Patch"}, Fixtures: []fixture{fileFixture("dupu.txt", "a\nb\nc\n")}},
		{Name: "patch add then delete same path", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: ad.txt\n+x\n*** Delete File: ad.txt\n*** End Patch"}},
		{Name: "patch update then add same path", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: ua.txt\n@@\n-a\n+b\n*** Add File: ua.txt\n+x\n*** End Patch"}, Fixtures: []fixture{fileFixture("ua.txt", "a\n")}},
		{Name: "patch move then add source path", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: mas.txt\n*** Move to: mad.txt\n@@\n-a\n+b\n*** Add File: mas.txt\n+x\n*** End Patch"}, Fixtures: []fixture{fileFixture("mas.txt", "a\n")}},
		{Name: "patch move then delete source path", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: mds.txt\n*** Move to: mdd.txt\n@@\n-a\n+b\n*** Delete File: mds.txt\n*** End Patch"}, Fixtures: []fixture{fileFixture("mds.txt", "a\n")}},
		{Name: "patch update then delete same path", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: ud.txt\n@@\n-a\n+b\n*** Delete File: ud.txt\n*** End Patch"}, Fixtures: []fixture{fileFixture("ud.txt", "a\n")}},
		{Name: "patch update another move source", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: ma.txt\n*** Move to: mb.txt\n@@\n-a\n+b\n*** Update File: mc.txt\n*** Move to: md.txt\n@@\n-c\n+d\n*** Update File: mb.txt\n@@\n-x\n+y\n*** End Patch"}, Fixtures: []fixture{fileFixture("ma.txt", "a\n"), fileFixture("mc.txt", "c\n"), fileFixture("mb.txt", "x\n")}},
		{Name: "patch move same source different destinations", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: same.txt\n*** Move to: dst1.txt\n@@\n-a\n+b\n*** Update File: same.txt\n*** Move to: dst2.txt\n@@\n-b\n+c\n*** End Patch"}, Fixtures: []fixture{fileFixture("same.txt", "a\n")}},
		{Name: "patch invalid utf8 update", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: bad.txt\n@@\n-a\n+b\n*** End Patch"}, Fixtures: []fixture{fileFixture("bad.txt", "a\xff\n")}},
		{Name: "patch symlink update", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: slink.txt\n@@\n-old\n+new\n*** End Patch"}, Fixtures: []fixture{fileFixture("starget.txt", "old\n"), {Path: "slink.txt", Kind: "symlink", Target: "starget.txt"}}},
		{Name: "patch symlink move", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: mlink.txt\n*** Move to: mlink-dst.txt\n@@\n-old\n+new\n*** End Patch"}, Fixtures: []fixture{fileFixture("mtarget.txt", "\uFEFFold\n"), {Path: "mlink.txt", Kind: "symlink", Target: "mtarget.txt"}}},
		{Name: "patch stale via hardlink", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: hard-a.txt\n@@\n-old\n+NEW\n*** Update File: hard-b.txt\n@@\n-old\n+OTHER\n*** End Patch"}, Fixtures: []fixture{fileFixture("hard-a.txt", "old\n"), {Path: "hard-b.txt", Kind: "hardlink", Target: "hard-a.txt"}}},
		{Name: "patch add+delete+update summary order", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Update File: cmod.txt\n@@\n-line2\n+changed\n*** Add File: cnested/new.txt\n+created\n*** Delete File: cdel.txt\n*** End Patch"}, Fixtures: []fixture{fileFixture("cmod.txt", "line1\nline2\n"), fileFixture("cdel.txt", "obsolete\n")}},
		{Name: "patch dot path relativize", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: ./dotfile.txt\n+x\n*** End Patch"}},
		{Name: "patch delete directory check before add", Tool: "apply_patch", Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: dd/new.txt\n+before\n*** Delete File: dd/dirtodelete\n*** End Patch"}, Fixtures: []fixture{{Path: "dd/dirtodelete", Kind: "dir"}}},
	}
	return cases
}

func TestDeterministicParity(t *testing.T) {
	probe := startProbe(t)
	cases := deterministicCases()
	for _, spec := range cases {
		if spec.Name == "write over directory" && os.Geteuid() == 0 {
			continue
		}
		t.Run(spec.Name, func(t *testing.T) {
			runCase(t, probe, spec)
		})
	}
	// Read-only partial write failure with separate per-case cleanup.
	if os.Geteuid() != 0 {
		t.Run("edit batch write failure partial", func(t *testing.T) {
			runCase(t, probe, caseSpec{
				Name: "edit batch write failure partial",
				Tool: "edit",
				Args: map[string]any{"edits": []any{
					map[string]any{"file_path": "first.txt", "old_string": "first", "new_string": "FIRST"},
					map[string]any{"file_path": "blocked.txt", "old_string": "second", "new_string": "SECOND"},
				}},
				Fixtures: []fixture{
					fileFixture("first.txt", "first\n"),
					{Path: "blocked.txt", Content: "second\n", Mode: 0o444},
				},
			})
		})
		t.Run("apply_patch partial failure", func(t *testing.T) {
			runCase(t, probe, caseSpec{
				Name: "apply_patch partial failure",
				Tool: "apply_patch",
				Args: map[string]any{"patchText": "*** Begin Patch\n*** Add File: first.txt\n+created\n*** Update File: blocked.txt\n@@\n-second\n+SECOND\n*** End Patch"},
				Fixtures: []fixture{
					{Path: "blocked.txt", Content: "second\n", Mode: 0o444},
				},
			})
		})
	}
}

// Known difference: when a chunk replaces the last blank line and the next one
// only adds lines, Go applies the second one first and then overwrites part of
// it, so an added line is lost without an error. Blood keeps every line.
func TestAppendAfterLastBlankLineKeepsEveryLine(t *testing.T) {
	probe := startProbe(t)
	goDir, bloodDir := t.TempDir(), t.TempDir()
	const before = "a\nb\n\n"
	const patch = "*** Begin Patch\n*** Update File: ov.txt\n@@\n-b\n-\n+B\n+C\n@@\n+tail1\n+tail2\n*** End Patch"
	spec := caseSpec{Name: "overlap", Tool: "apply_patch", Args: map[string]any{"patchText": patch}}
	for _, dir := range []string{goDir, bloodDir} {
		applyFixtures(t, dir, []fixture{fileFixture("ov.txt", before)})
	}
	if _, err := runGo(t, goDir, spec); err != nil {
		t.Fatal(err)
	}
	if _, err := probe.call(t, "handle", map[string]any{
		"tool": spec.Tool,
		"ctx":  map[string]any{"cwd": bloodDir, "env": map[string]string{}, "session_id": "mutate-overlap", "client_id": "local", "has_call": true},
		"args": spec.Args,
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct{ dir, content string }{
		{goDir, "a\nB\nC\ntail2\n"},
		{bloodDir, "a\nB\nC\ntail1\ntail2\n"},
	} {
		got, err := os.ReadFile(filepath.Join(want.dir, "ov.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want.content {
			t.Fatalf("%s: got %q want %q", want.dir, got, want.content)
		}
	}
}
