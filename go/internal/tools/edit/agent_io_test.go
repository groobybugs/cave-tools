package edit

import (
	"os"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func TestExpectedHashWindowOver4000Omitted(t *testing.T) {
	h := newHarness(t)
	longLine := strings.Repeat("x", 200)
	lines := make([]string, 50)
	for i := range lines {
		lines[i] = longLine
	}
	body := strings.Join(lines, "\n") + "\n"
	file := h.fixture("wide-window.txt", body)

	result := h.run(map[string]any{
		"file_path":     file,
		"start_line":    20,
		"end_line":      40,
		"content":       "new",
		"expected_hash": "deadbeef",
	})
	want := "Error: expected_hash mismatch — file changed since read. Re-run cave__read with line_numbers=true.\n" +
		"expected: deadbeef\nactual:   " + compression.HashContent([]byte(body))[:16] + "…"
	if !result.IsError || resultText(result) != want {
		t.Fatalf("got %q, want %q", resultText(result), want)
	}
}

func TestRollbackSkipsFileChangedBySomeoneElse(t *testing.T) {
	h := newHarness(t)
	ctx := h.ctx()
	first := h.fixture("first.txt", "\uFEFFone\r\n")
	second := h.fixture("second.txt", "two\n")

	writeOurs := func(path, updated string, bom bool) []byte {
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		bytes := []byte(runtime.JoinBom(updated, bom))
		if _, err := runtime.WriteIfUnchanged(ctx, path, before, string(bytes)); err != nil {
			t.Fatal(err)
		}
		return bytes
	}
	firstOriginal := []byte("\uFEFFone\r\n")
	secondOriginal := []byte("two\n")
	firstWritten := writeOurs(first, "1\r\n", true)
	secondWritten := writeOurs(second, "2\n", false)

	// Someone else rewrites first after our write.
	external := []byte("external change\n")
	if err := os.WriteFile(first, external, 0o644); err != nil {
		t.Fatal(err)
	}

	written := []writtenBatchFile{
		{filePath: first, writtenBytes: firstWritten, originalData: firstOriginal},
		{filePath: second, writtenBytes: secondWritten, originalData: secondOriginal},
	}
	restored, failed := rollbackWrittenBatch(ctx, written)
	if len(restored) != 1 || restored[0] != second {
		t.Fatalf("restored = %v, want [%s]", restored, second)
	}
	if len(failed) != 1 || failed[0] != first {
		t.Fatalf("failed = %v, want [%s]", failed, first)
	}
	if got := h.read(first); got != string(external) {
		t.Fatalf("externally modified file was rolled back: %q", got)
	}
	if got := h.read(second); got != "two\n" {
		t.Fatalf("unchanged written file not restored: %q", got)
	}
}
