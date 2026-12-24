package read

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

func TestReadCacheIdentitySafety(t *testing.T) {
	ctx := resetState(t)
	dir := fixtureRoot(t)
	file := filepath.Join(dir, "identity.txt")
	mustWrite(t, file, "original content\n")

	first := resultText(t, callRead(t, ctx, map[string]any{"file_path": file, "__sessionId": "identity"}))
	if first != "original content\n" {
		t.Fatalf("first read = %q", first)
	}
	if repeat := resultText(t, callRead(t, ctx, map[string]any{"file_path": file, "__sessionId": "identity"})); !isStubText(repeat) {
		t.Fatalf("repeat should stub: %q", repeat)
	}

	// Touch with same bytes: metadata changed, but hash fallback dedups.
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	touched := info.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(file, touched, touched); err != nil {
		t.Fatal(err)
	}
	if got := resultText(t, callRead(t, ctx, map[string]any{"file_path": file, "__sessionId": "identity"})); !isStubText(got) {
		t.Fatalf("touch with same bytes should stub: %q", got)
	}

	// Same-size external write with restored mtime must not stub.
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	originalMtime := before.ModTime()
	time.Sleep(2 * time.Millisecond)
	mustWrite(t, file, "modified content\n") // same 17 bytes
	if err := os.Chtimes(file, originalMtime, originalMtime); err != nil {
		t.Fatal(err)
	}
	got := resultText(t, callRead(t, ctx, map[string]any{"file_path": file, "__sessionId": "identity"}))
	if isStubText(got) || !strings.Contains(got, "modified content") {
		t.Fatalf("same-size restored-mtime write must be delivered: %q", got)
	}

	// Atomic swap with same size and restored mtime must not stub.
	swapInfo, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(dir, "swap.txt")
	mustWrite(t, replacement, "swapped! content\n") // same 17 bytes
	if err := os.Chtimes(replacement, swapInfo.ModTime(), swapInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, file); err != nil {
		t.Fatal(err)
	}
	got = resultText(t, callRead(t, ctx, map[string]any{"file_path": file, "__sessionId": "identity"}))
	if isStubText(got) || !strings.Contains(got, "swapped! content") {
		t.Fatalf("atomic swap must be delivered: %q", got)
	}
	if repeat := resultText(t, callRead(t, ctx, map[string]any{"file_path": file, "__sessionId": "identity"})); !isStubText(repeat) {
		t.Fatalf("repeat after swap should stub: %q", repeat)
	}

	// Other session and force still bypass the stub.
	other := resultText(t, callRead(t, ctx, map[string]any{"file_path": file, "__sessionId": "other"}))
	if isStubText(other) || !strings.Contains(other, "swapped! content") {
		t.Fatalf("other session must get content: %q", other)
	}
	forced := resultText(t, callRead(t, ctx, map[string]any{"file_path": file, "__sessionId": "identity", "force": true}))
	if isStubText(forced) || !strings.Contains(forced, "swapped! content") {
		t.Fatalf("force must deliver content: %q", forced)
	}
}

func TestForceFullNumberedFooterPreserved(t *testing.T) {
	ctx := resetState(t)
	dir := fixtureRoot(t)
	file := filepath.Join(dir, "numbered.txt")
	body := "version C\n"
	mustWrite(t, file, body)
	forceBounceRate(ctx, dir)
	if !compression.ShouldForceFull(ctx, file) {
		t.Fatal("precondition: ShouldForceFull should be true")
	}
	numbered := resultText(t, callRead(t, ctx, map[string]any{
		"file_path": file, "line_numbers": true, "__sessionId": "numbered",
	}))
	wantHash := compression.HashContent([]byte(body))[:16]
	if isStubText(numbered) || !strings.Contains(numbered, "cave_edit_meta") ||
		!strings.Contains(numbered, "file_hash: "+wantHash) ||
		!strings.Contains(numbered, "range_checksum:") {
		t.Fatalf("force-full numbered read lost edit proofs: %q", numbered)
	}
}

func BenchmarkReadUnchangedPlainFull(b *testing.B) {
	ctx := context.Background()
	compression.ResetCache(ctx)
	compression.ResetStats(ctx)
	compression.ResetSnapshots()
	compression.ResetSubagentContextCache()

	dir := b.TempDir()
	file := filepath.Join(dir, "bench.txt")
	lines := make([]string, 100)
	for i := range lines {
		lines[i] = fmt.Sprintf("%03d %s", i, strings.Repeat("x", 340))
	}
	body := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		b.Fatal(err)
	}
	args := map[string]any{"file_path": file, "__sessionId": "bench"}
	first, err := Tool.Handler(ctx, args)
	if err != nil || first.IsError {
		b.Fatalf("initial read failed: %v %+v", err, first)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		result, err := Tool.Handler(ctx, args)
		if err != nil {
			b.Fatal(err)
		}
		if result.IsError || len(result.Content) == 0 {
			b.Fatal("repeated plain full read failed")
		}
		text, ok := result.Content[0].(types.TextContent)
		if !ok || !isStubText(text.Text) {
			b.Fatal("repeated plain full read must stub")
		}
	}
}
