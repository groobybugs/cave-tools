package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSuggestPathsDoesNotFollowSymlinkedDir(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "widget.ts"), []byte("outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked-dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "widget.ts"), filepath.Join(root, "widget.ts")); err != nil {
		t.Fatal(err)
	}

	missing := filepath.Join(root, "missing-sub", "widget.ts")
	if got := SuggestPaths(missing, root); got != "" {
		t.Fatalf("symlinked dir or file was followed: %q", got)
	}

	realFile := filepath.Join(root, "real-dir", "widget.ts")
	if err := os.MkdirAll(filepath.Dir(realFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(realFile, []byte("real\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := "\n\nDid you mean one of these?\n" + realFile
	if got := SuggestPaths(missing, root); got != want {
		t.Fatalf("tree search = %q, want %q", got, want)
	}
}
