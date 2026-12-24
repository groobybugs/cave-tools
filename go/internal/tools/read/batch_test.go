package read

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatchSkippedByMaxCharsStaysUndelivered(t *testing.T) {
	ctx := resetState(t)
	dir := fixtureRoot(t)
	c := filepath.Join(dir, "c.txt")
	d := filepath.Join(dir, "d.txt")
	mustWrite(t, c, "gamma\n")
	mustWrite(t, d, "delta\n")

	batch := callRead(t, ctx, map[string]any{
		"file_paths": []any{c, d},
		"max_chars":  1,
	})
	if batch.IsError {
		t.Fatalf("batch isError = true, text = %q", resultText(t, batch))
	}
	batchText := resultText(t, batch)
	if !strings.Contains(batchText, "max_chars reached: "+d) || !strings.Contains(batchText, "gamma\n") {
		t.Fatalf("batch text = %q", batchText)
	}

	single := callRead(t, ctx, map[string]any{"file_path": d})
	if single.IsError || resultText(t, single) != "delta\n" {
		t.Fatalf("skipped file was not delivered whole on later single read: isError=%v text=%q", single.IsError, resultText(t, single))
	}
}

func TestAutoModeWithLineNumbersStaysFull(t *testing.T) {
	ctx := resetState(t)
	dir := fixtureRoot(t)
	file := filepath.Join(dir, "auto-numbered.ts")
	var b strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, "export function f%d(a: number): number {\n  return a + %d;\n}\n", i, i)
	}
	mustWrite(t, file, b.String())

	res := callRead(t, ctx, map[string]any{"file_path": file, "mode": "auto", "line_numbers": true})
	if res.IsError {
		t.Fatalf("auto line_numbers read failed: %q", resultText(t, res))
	}
	got := resultText(t, res)
	if !strings.Contains(got, "export function f0(a: number)") || !strings.Contains(got, "cave_edit_meta") || strings.Contains(got, "[cave: signatures of") {
		t.Fatalf("auto line_numbers did not stay full: %q", got)
	}
}
