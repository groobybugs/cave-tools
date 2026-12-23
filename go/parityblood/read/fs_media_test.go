//go:build parityblood

package readparity

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSymlinkParity(t *testing.T) {
	t.Run("files-and-loops", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		outside := fixtureRoot(t)
		mustWriteText(t, filepath.Join(root, "target.txt"), "target body\nline 2\n")
		mustWriteText(t, filepath.Join(outside, "outside.txt"), "outside secret\n")

		steps := []step{
			{Op: "symlink", Path: "$ROOT/link.txt", Target: filepath.Join(root, "target.txt")},
			{Op: "symlink", Path: "$ROOT/link-rel.txt", Target: "target.txt"},
			{Op: "symlink", Path: "$ROOT/link-outside.txt", Target: filepath.Join(outside, "outside.txt")},
			{Op: "symlink", Path: "$ROOT/dangling.txt", Target: filepath.Join(root, "nonexistent-target")},
			{Op: "symlink", Path: "$ROOT/loop-a", Target: filepath.Join(root, "loop-b")},
			{Op: "symlink", Path: "$ROOT/loop-b", Target: filepath.Join(root, "loop-a")},
			{Op: "symlink", Path: "$ROOT/self-loop.png", Target: filepath.Join(root, "self-loop.png")},
			{Op: "symlink", Path: "$ROOT/self-loop.pdf", Target: filepath.Join(root, "self-loop.pdf")},
			{Op: "symlink", Path: "$ROOT/link-to-png.png", Target: filepath.Join(root, "real-pixel")},
			{Op: "writeBytes", Path: "$ROOT/real-pixel", Bytes: []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3}},
			readStep(map[string]any{"file_path": "$ROOT/link.txt", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/link-rel.txt", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/link-outside.txt", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/dangling.txt", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/dangling.png", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/loop-a", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/self-loop.png", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/self-loop.pdf", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/link-to-png.png", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/link-to-png.png", "force": true}),
			// Symlink target retargeted without changing link mtime semantics.
			{Op: "remove", Path: "$ROOT/link.txt"},
			{Op: "symlink", Path: "$ROOT/link.txt", Target: filepath.Join(outside, "outside.txt")},
			readStep(map[string]any{"file_path": "$ROOT/link.txt"}),
			readStep(map[string]any{"file_path": "$ROOT/link.txt", "line_numbers": true}),
			{Op: "stats"},
		}
		runSteps(t, root, steps)
	})

	t.Run("directory-listing-symlink-filters", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		outside := fixtureRoot(t)
		mustWriteText(t, filepath.Join(root, "sub", "inner.txt"), "in\n")
		mustWriteText(t, filepath.Join(outside, "escape.txt"), "out\n")
		mustWriteText(t, filepath.Join(root, "plain.txt"), "p\n")
		// Symlinks inside root pointing to inside targets vs outside targets.
		steps := []step{
			{Op: "symlink", Path: "$ROOT/list/in-link-file", Target: filepath.Join(root, "plain.txt")},
			{Op: "symlink", Path: "$ROOT/list/in-link-dir", Target: filepath.Join(root, "sub")},
			{Op: "symlink", Path: "$ROOT/list/out-link-file", Target: filepath.Join(outside, "escape.txt")},
			{Op: "symlink", Path: "$ROOT/list/out-link-dir", Target: outside},
			{Op: "symlink", Path: "$ROOT/list/broken-link", Target: filepath.Join(root, "missing")},
			{Op: "symlink", Path: "$ROOT/list/loop-link", Target: filepath.Join(root, "list", "loop-link")},
			{Op: "symlink", Path: "$ROOT/list/rel-in-link", Target: "../plain.txt"},
			{Op: "mkdir", Path: "$ROOT/list/real-subdir"},
			readStep(map[string]any{"file_path": "$ROOT/list", "force": true}),
		}
		// Symlinked directory itself as file_path: Go's ContainsPath compares
		// unresolved filePath against resolved EvalSymlinks target.
		if err := os.MkdirAll(filepath.Join(root, "list"), 0o700); err != nil {
			t.Fatal(err)
		}
		mustWriteText(t, filepath.Join(root, "list", "b.txt"), "b\n")
		mustWriteText(t, filepath.Join(root, "list", "a.txt"), "a\n")
		if err := syscall.Mkfifo(filepath.Join(root, "list", "fifo-entry"), 0o600); err != nil {
			t.Fatal(err)
		}
		steps = append(steps,
			step{Op: "symlink", Path: "$ROOT/dir-link", Target: filepath.Join(root, "list")},
			readStep(map[string]any{"file_path": "$ROOT/dir-link", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/dir-link/", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/dir-link/.", "force": true}),
		)
		runSteps(t, root, steps)
		// Relative file_path variants (resolved against shared process cwd).
		relList, err := filepath.Rel(parityGoWorkDir, filepath.Join(root, "list"))
		if err != nil {
			t.Fatal(err)
		}
		for _, rp := range []string{relList, "./" + relList, relList + "/", relList + "/../list"} {
			checkHandle(t, nil, map[string]any{"file_path": rp, "force": true})
		}
		relFile, err := filepath.Rel(parityGoWorkDir, filepath.Join(root, "list", "a.txt"))
		if err != nil {
			t.Fatal(err)
		}
		for _, rp := range []string{relFile, "./" + relFile, relList + "/./a.txt"} {
			checkHandle(t, nil, map[string]any{"file_path": rp, "line_numbers": true, "force": true})
		}
	})

	t.Run("non-utf8-filenames", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		d := filepath.Join(root, "raw")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		// Non-UTF-8 regular files and dir whose primary collation letters are
		// distinct, so order and decoded names match Go exactly.
		rawNames := [][]byte{
			[]byte("zebra.txt"),
			{'b', 'a', 'n', 'a', 'n', 'a', 0xe4, 0xb8},
			{'c', 'h', 'e', 'r', 'r', 'y', 0x80},
			{'a', 'p', 'p', 'l', 'e', 0xff, '.', 't', 'x', 't'},
		}
		for _, n := range rawNames {
			full := string(append(append([]byte{}, []byte(d+"/")...), n...))
			if err := os.WriteFile(full, []byte("payload\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		rawDir := string(append([]byte(d+"/"), 'a', 'd', 'i', 'r', 0xfe))
		if err := os.Mkdir(rawDir, 0o700); err != nil {
			t.Fatal(err)
		}
		checkHandleDecoded(t, nil, map[string]any{"file_path": d, "force": true})
		checkHandleDecoded(t, nil, map[string]any{"file_path": d, "limit": 2, "force": true})
		checkHandleDecoded(t, nil, map[string]any{"file_path": d, "offset": 3, "limit": 3, "force": true})
		for _, needle := range []string{"ban", "app", "che", "adir", "zeb"} {
			checkHandleDecoded(t, nil, map[string]any{"file_path": filepath.Join(d, needle+".txt"), "force": true})
		}
		// Also verify pure suggest_paths on non-UTF-8 entries via probe vs Go handler text.
		missing := filepath.Join(d, "banana")
		res, err := goHandle(nil, map[string]any{"file_path": missing, "__sessionId": "nonutf8-sug"})
		if err != nil {
			t.Fatal(err)
		}
		goText := resultTextFromJSON(t, encodeGoResult(t, res))
		gotRaw := sharedProbe.callResult(t, map[string]any{"fn": "suggest_paths", "path": missing})
		var got string
		if err := json.Unmarshal(gotRaw, &got); err != nil {
			t.Fatal(err)
		}
		prefix := "File not found: " + missing
		if !strings.HasPrefix(goText, prefix) || got != strings.TrimPrefix(goText, prefix) {
			t.Fatalf("non-utf8 suggest mismatch\ngo: %q\nblood: %q", goText, got)
		}
	})
}

func TestMediaBoundariesAndMtimeParity(t *testing.T) {
	resetBoth(t)
	root := fixtureRoot(t)

	// Exact max size allowed (20 MiB): sparse PNG body with magic header.
	pngExact := filepath.Join(root, "exact20.png")
	mustWriteBytes(t, pngExact, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	if err := os.Truncate(pngExact, 20*1024*1024); err != nil {
		t.Fatal(err)
	}
	pdfExact := filepath.Join(root, "exact20.pdf")
	mustWriteText(t, pdfExact, "%PDF-1.7\n")
	if err := os.Truncate(pdfExact, 20*1024*1024); err != nil {
		t.Fatal(err)
	}
	svgHuge := filepath.Join(root, "huge20.svg")
	mustWriteText(t, svgHuge, "<svg/>")
	if err := os.Truncate(svgHuge, 20*1024*1024+1); err != nil {
		t.Fatal(err)
	}
	// Extension fallback: .jpg extension on non-JPEG bytes still image/jpeg.
	fakeJpg := filepath.Join(root, "fake.jpg")
	mustWriteText(t, fakeJpg, "this is definitely plain ascii text, not jpeg")

	steps := []step{
		readStep(map[string]any{"file_path": pngExact}),
		readStep(map[string]any{"file_path": pngExact}),
		readStep(map[string]any{"file_path": pdfExact}),
		readStep(map[string]any{"file_path": pdfExact}),
		readStep(map[string]any{"file_path": svgHuge}),
		readStep(map[string]any{"file_path": fakeJpg}),
		readStep(map[string]any{"file_path": fakeJpg}),
	}
	runSteps(t, root, steps)
	// Media mtime change with identical bytes -> stub via rehash.
	base := time.Unix(1700000100, 0)
	steps2 := []step{
		{Op: "chtimes", Path: fakeJpg, ModNs: base.UnixNano()},
		readStep(map[string]any{"file_path": fakeJpg}),
		writeStep("fake.jpg", "this is definitely plain ascii text, not jpeg"),
		readStep(map[string]any{"file_path": fakeJpg}),
	}
	runSteps(t, root, steps2)
}

func TestInvalidUTF8BinaryOrderParity(t *testing.T) {
	resetBoth(t)
	root := fixtureRoot(t)
	// Invalid UTF-8 that ALSO has a NUL byte in first 4096 bytes -> binary wins.
	withNul := append([]byte("hello "), 0x00, 0xc3, 0x28, '\n')
	// Invalid UTF-8 beyond first 4096 bytes with pure ASCII header -> passes binary check, fails UTF-8.
	lateBad := append(bytes.Repeat([]byte("abcdefgh\n"), 700), 0xff, 0xfe, '\n')
	// Invalid UTF-8 beyond 4096 header with NUL after header -> binary check only reads 4KB -> UTF-8 error path!
	nulAfterHeader := append(bytes.Repeat([]byte("abcdefgh\n"), 700), 0x00, 0x01, 0x02, '\n')
	// NUL exactly at byte 4095 (inside 4096 header) vs byte 4096 (outside header).
	nulAt4095 := append(bytes.Repeat([]byte("x"), 4095), 0x00, 'a', '\n')
	nulAt4096 := append(bytes.Repeat([]byte("x"), 4096), 0x00, 'a', '\n')
	steps := []step{
		writeBytesStep("withnul.txt", withNul),
		writeBytesStep("latebad.txt", lateBad),
		writeBytesStep("nulafterheader.txt", nulAfterHeader),
		writeBytesStep("nul4095.txt", nulAt4095),
		writeBytesStep("nul4096.txt", nulAt4096),
	}
	for _, name := range []string{"withnul.txt", "latebad.txt", "nulafterheader.txt", "nul4095.txt", "nul4096.txt"} {
		steps = append(steps,
			readStep(map[string]any{"file_path": "$ROOT/" + name, "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/" + name, "__sessionId": "stream-bin-" + name, "limit": 10}),
		)
	}
	runSteps(t, root, steps)
}
