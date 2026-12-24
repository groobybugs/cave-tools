package edit

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

func rawFileHash(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return compression.HashContent(data)
}

func TestEditExactLiteralSemantics(t *testing.T) {
	h := newHarness(t)
	filePath := h.fixture("exact.txt", "\uFEFFtimeout: 6000\r\n")
	hash := rawFileHash(t, filePath)

	miss := h.rejectsUnchanged(filePath, map[string]any{
		"file_path": filePath, "exact": true,
		"old_string": "timeout: 5000", "new_string": "x",
	}, "old_string not found (exact)")
	if !strings.HasPrefix(miss, "Error: old_string not found (exact)") {
		t.Fatalf("exact miss prefix = %q", miss)
	}
	if !strings.Contains(miss, "Closest match at line 1") {
		t.Fatalf("exact miss hint = %q", miss)
	}
	if !strings.Contains(miss, "\nfile_hash: "+hash) {
		t.Fatalf("exact miss hash = %q, want raw hash %s", miss, hash)
	}

	// Legacy default keeps fuzzy behavior; exact rejects it.
	fuzzy := h.fixture("fuzzy.txt", "const   x   =   1;\n")
	h.mustSucceed(h.run(map[string]any{
		"file_path": fuzzy, "old_string": "const x = 1;", "new_string": "const x = 2;",
	}), "legacy fuzzy")
	exactFuzzy := h.fixture("exact-fuzzy.txt", "const   x   =   1;\n")
	h.rejectsUnchanged(exactFuzzy, map[string]any{
		"file_path": exactFuzzy, "exact": true,
		"old_string": "const x = 1;", "new_string": "const x = 2;",
	}, "old_string not found (exact)")

	// Exact matching is byte-literal, including CRLF.
	crlf := h.fixture("crlf.txt", "line1\r\nline2\r\nline3\r\n")
	h.rejectsUnchanged(crlf, map[string]any{
		"file_path": crlf, "exact": true,
		"old_string": "line1\nline2", "new_string": "changed",
	}, "old_string not found (exact)")
	h.mustSucceed(h.run(map[string]any{
		"file_path": crlf, "exact": true,
		"old_string": "line1\r\nline2", "new_string": "changed1\r\nchanged2",
	}), "exact crlf")
	if got := h.read(crlf); got != "changed1\r\nchanged2\r\nline3\r\n" {
		t.Fatalf("exact crlf content = %q", got)
	}

	// Replacement bytes are literal too: no newline normalization.
	literal := h.fixture("literal.txt", "a\r\nb\r\n")
	h.mustSucceed(h.run(map[string]any{
		"file_path": literal, "exact": true,
		"old_string": "a\r\nb", "new_string": "x\ny",
	}), "literal replacement")
	if got := h.read(literal); got != "x\ny\r\n" {
		t.Fatalf("literal replacement content = %q", got)
	}

	// Exact miss wins over the legacy already-applied heuristic and includes hash.
	applied := h.fixture("applied.txt", "new content here\n")
	appliedHash := rawFileHash(t, applied)
	result := h.run(map[string]any{
		"file_path": applied, "exact": true,
		"old_string": "old content", "new_string": "new content here",
	})
	if !result.IsError || !strings.Contains(resultText(result), "old_string not found (exact)") ||
		!strings.Contains(resultText(result), "\nfile_hash: "+appliedHash) ||
		strings.Contains(resultText(result), "already applied") {
		t.Fatalf("exact applied-overlap miss = %q", resultText(result))
	}

	// Uniqueness is reused; replace_all must be explicit.
	repeat := h.fixture("repeat.txt", "foo foo\n")
	h.rejectsUnchanged(repeat, map[string]any{
		"file_path": repeat, "exact": true,
		"old_string": "foo", "new_string": "bar",
	}, "old_string is not unique")
	h.mustSucceed(h.run(map[string]any{
		"file_path": repeat, "exact": true,
		"old_string": "foo", "new_string": "bar", "replace_all": true,
	}), "exact replace_all")
	if got := h.read(repeat); got != "bar bar\n" {
		t.Fatalf("exact replace_all content = %q", got)
	}
}

func TestEditExactBatches(t *testing.T) {
	h := newHarness(t)
	file := h.fixture("batch-exact.txt", "\uFEFFalpha\r\nbeta\r\n")
	hash := rawFileHash(t, file)

	// Pure string batch miss uses the original content hash and usual prefix.
	result := h.run(map[string]any{
		"file_path": file,
		"edits": []any{
			map[string]any{"exact": true, "old_string": "alpha", "new_string": "ALPHA"},
			map[string]any{"exact": true, "old_string": "betaX", "new_string": "B"},
		},
	})
	msg := resultText(result)
	if !result.IsError || !strings.HasPrefix(msg, "Error: edits[1]: old_string not found (exact)") {
		t.Fatalf("pure batch exact miss = %q", msg)
	}
	if !strings.Contains(msg, "\nfile_hash: "+hash) {
		t.Fatalf("pure batch exact miss hash = %q", msg)
	}
	if got := h.read(file); got != "\uFEFFalpha\r\nbeta\r\n" {
		t.Fatalf("failed pure batch changed file: %q", got)
	}

	// Top-level exact:true applies to every string item and cannot be weakened.
	result = h.run(map[string]any{
		"file_path": file, "exact": true,
		"edits": []any{
			map[string]any{"exact": false, "old_string": "alpha\nbeta", "new_string": "x"},
		},
	})
	msg = resultText(result)
	if !result.IsError || !strings.Contains(msg, "edits[0]: old_string not found (exact)") ||
		!strings.Contains(msg, "\nfile_hash: "+hash) {
		t.Fatalf("top-level exact batch miss = %q", msg)
	}
	if got := h.read(file); got != "\uFEFFalpha\r\nbeta\r\n" {
		t.Fatalf("failed top-level exact batch changed file: %q", got)
	}
	h.mustSucceed(h.run(map[string]any{
		"file_path": file, "exact": true,
		"edits": []any{
			map[string]any{"exact": false, "old_string": "alpha\r\nbeta", "new_string": "ALPHA\r\nBETA"},
		},
	}), "top-level exact batch success")
	if got := h.read(file); got != "\uFEFFALPHA\r\nBETA\r\n" {
		t.Fatalf("top-level exact batch content = %q", got)
	}

	// Per-item exact false keeps legacy fuzzy; per-item exact true rejects it.
	fuzzy := h.fixture("batch-fuzzy.txt", "const   x   =   1;\n")
	h.mustSucceed(h.run(map[string]any{
		"file_path": fuzzy,
		"edits": []any{
			map[string]any{"exact": false, "old_string": "const x = 1;", "new_string": "const x = 2;"},
		},
	}), "legacy batch item")
	if got := h.read(fuzzy); got != "const x = 2;\n" {
		t.Fatalf("legacy batch content = %q", got)
	}
	fuzzyExact := h.fixture("batch-fuzzy-exact.txt", "const   x   =   1;\n")
	exactHash := rawFileHash(t, fuzzyExact)
	result = h.run(map[string]any{
		"file_path": fuzzyExact,
		"edits": []any{
			map[string]any{"exact": true, "old_string": "const x = 1;", "new_string": "const x = 2;"},
		},
	})
	msg = resultText(result)
	if !result.IsError || !strings.Contains(msg, "edits[0]: old_string not found (exact)") ||
		!strings.Contains(msg, "\nfile_hash: "+exactHash) {
		t.Fatalf("exact batch item miss = %q", msg)
	}

	// Mixed batch uses actual in-memory content for the hint and omits hash.
	mixed := h.fixture("mixed.txt", "one\ntwo\nthree\n")
	result = h.run(map[string]any{
		"file_path": mixed,
		"edits": []any{
			map[string]any{"exact": true, "old_string": "newMarker missing", "new_string": "x"},
			map[string]any{"start_line": 2, "end_line": 2, "content": "newMarker"},
		},
	})
	msg = resultText(result)
	if !result.IsError || !strings.Contains(msg, "edits[0]: old_string not found (exact)") {
		t.Fatalf("mixed exact miss = %q", msg)
	}
	if !strings.Contains(msg, "newMarker") || !strings.Contains(msg, "line 2") {
		t.Fatalf("mixed exact hint did not use updated content: %q", msg)
	}
	if strings.Contains(msg, "\nfile_hash:") {
		t.Fatalf("mixed exact miss must omit intermediate hash: %q", msg)
	}
	if got := h.read(mixed); got != "one\ntwo\nthree\n" {
		t.Fatalf("failed mixed batch changed file: %q", got)
	}

	// Top-level exact must be a boolean.
	result = h.run(map[string]any{
		"file_path": file, "exact": "yes",
		"edits": []any{
			map[string]any{"old_string": "ALPHA", "new_string": "X"},
		},
	})
	if !result.IsError || !strings.Contains(resultText(result), "exact must be a boolean") {
		t.Fatalf("exact type validation = %q", resultText(result))
	}
	// exact is strict even for JSON null on single edits and batch items.
	result = h.run(map[string]any{
		"file_path": file, "old_string": "ALPHA", "new_string": "X", "exact": nil,
	})
	if !result.IsError || !strings.Contains(resultText(result), "exact must be a boolean") {
		t.Fatalf("single exact null validation = %q", resultText(result))
	}
	result = h.run(map[string]any{
		"file_path": file,
		"edits": []any{
			map[string]any{"old_string": "ALPHA", "new_string": "X", "exact": nil},
		},
	})
	if !result.IsError || !strings.Contains(resultText(result), "exact must be a boolean") {
		t.Fatalf("batch item exact null validation = %q", resultText(result))
	}
}

func TestEditExactSchema(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal(Tool.InputSchema, &schema); err != nil {
		t.Fatalf("inputSchema is not JSON: %v", err)
	}
	properties, _ := schema["properties"].(map[string]any)
	exactProp, ok := properties["exact"].(map[string]any)
	if !ok {
		t.Fatal("properties.exact missing")
	}
	if exactProp["type"] != "boolean" {
		t.Fatalf("properties.exact.type = %#v", exactProp["type"])
	}
	wantDescription := "Require literal old_string; no fuzzy fallback. Use for direct edits."
	if got := exactProp["description"]; got != wantDescription {
		t.Fatalf("properties.exact.description = %q", got)
	}
	raw := string(Tool.InputSchema)
	topReplace := strings.Index(raw, `"replace_all"`)
	topExact := strings.Index(raw, `"exact"`)
	topStart := strings.Index(raw, `"start_line"`)
	if !(topReplace >= 0 && topReplace < topExact && topExact < topStart) {
		t.Fatalf("top-level exact must sit after replace_all: indexes %d %d %d", topReplace, topExact, topStart)
	}
	itemsIndex := strings.Index(raw, `"edits"`)
	if itemsIndex < 0 {
		t.Fatal("edits property missing")
	}
	itemRaw := raw[itemsIndex:]
	itemReplace := strings.Index(itemRaw, `"replace_all"`)
	itemExact := strings.Index(itemRaw, `"exact"`)
	itemStart := strings.Index(itemRaw, `"start_line"`)
	if !(itemReplace >= 0 && itemReplace < itemExact && itemExact < itemStart) {
		t.Fatalf("item exact must sit after replace_all: indexes %d %d %d", itemReplace, itemExact, itemStart)
	}
	edits, _ := properties["edits"].(map[string]any)
	items, _ := edits["items"].(map[string]any)
	itemProps, _ := items["properties"].(map[string]any)
	itemExactProp, ok := itemProps["exact"].(map[string]any)
	if !ok || itemExactProp["type"] != "boolean" {
		t.Fatalf("edits.items.properties.exact = %#v", itemProps["exact"])
	}
}
