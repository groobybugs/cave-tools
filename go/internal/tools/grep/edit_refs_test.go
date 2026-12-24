package grep

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
)

func TestEditRefsInvalidUTF8GivesNoRef(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(bad, []byte("needle ok\nbad \xff\xfe byte\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "good.txt")
	if err := os.WriteFile(good, []byte("needle ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	matches := []rt.GrepMatch{
		{Path: "bad.txt", Line: 1, Text: "needle ok"},
		{Path: "good.txt", Line: 1, Text: "needle ok"},
	}
	output, full := formatMatches(matches, dir, dir, 0, false, 100, true)
	lines := strings.Split(output, "\n")
	if len(lines) != 2 {
		t.Fatalf("output = %q, want 2 lines", output)
	}
	if lines[0] != "bad.txt:1: needle ok" {
		t.Fatalf("invalid UTF-8 line got a ref: %q", lines[0])
	}
	if !strings.Contains(lines[1], " [") || !strings.HasSuffix(lines[1], "]: needle ok") {
		t.Fatalf("valid UTF-8 line missing ref: %q", lines[1])
	}
	if full != output {
		t.Fatalf("full = %q, want %q", full, output)
	}
}
