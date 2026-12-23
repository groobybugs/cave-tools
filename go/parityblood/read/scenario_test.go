//go:build parityblood

package readparity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"time"
)

type step struct {
	Op      string // read, write, writeBytes, truncate, mkdir, remove, symlink, recordEdit, chmod, chtimes, touchSame, reset, recordRead, setBudget, stats
	Path    string
	Content string
	Bytes   []byte
	Size    int64
	Target  string
	Mode    os.FileMode
	ModNs   int64
	WasComp bool
	Chars   int64

	// setBudget fields
	MaxLines  float64
	HeadLines float64
	TailLines float64
	MaxChars  *float64

	Args       map[string]any
	Ctx        map[string]any
	CheckStats bool
}

func readStep(args map[string]any) step {
	return step{Op: "read", Args: args}
}

func writeStep(path, content string) step {
	return step{Op: "write", Path: "$ROOT/" + path, Content: content}
}

func writeBytesStep(path string, b []byte) step {
	return step{Op: "writeBytes", Path: "$ROOT/" + path, Bytes: b}
}

func numberedLines(prefix string, count int) string {
	lines := make([]string, 0, count)
	for i := 1; i <= count; i++ {
		lines = append(lines, fmt.Sprintf("%s-%03d", prefix, i))
	}
	return strings.Join(lines, "\n")
}

func makeLines(count int, line string) string {
	lines := make([]string, count)
	for i := range lines {
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

func resolveInArgs(v any, root string) any {
	switch x := v.(type) {
	case string:
		return strings.ReplaceAll(x, "$ROOT", root)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = resolveInArgs(e, root)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = resolveInArgs(e, root)
		}
		return out
	default:
		return v
	}
}

func runSteps(t *testing.T, root string, steps []step) int {
	t.Helper()
	return runStepsOn(t, sharedProbe, root, steps)
}

func runStepsOn(t *testing.T, p *probe, root string, steps []step) int {
	t.Helper()
	resolvePath := func(path string) string {
		return strings.ReplaceAll(path, "$ROOT", root)
	}
	reads := 0
	for i, s := range steps {
		switch s.Op {
		case "read":
			args := map[string]any{}
			for k, v := range s.Args {
				args[k] = resolveInArgs(v, root)
			}
			// Always reset nothing implicitly: preserve sequence state.
			checkHandleOn(t, p, s.Ctx, args)
			if s.CheckStats {
				checkStatsOn(t, p, s.Ctx)
			}
			reads++
		case "write":
			mustWriteText(t, resolvePath(s.Path), s.Content)
		case "writeBytes":
			mustWriteBytes(t, resolvePath(s.Path), s.Bytes)
		case "truncate":
			path := resolvePath(s.Path)
			mustWriteText(t, path, s.Content)
			if err := os.Truncate(path, s.Size); err != nil {
				t.Fatalf("step %d truncate: %v", i, err)
			}
		case "mkdir":
			if err := os.MkdirAll(resolvePath(s.Path), 0o700); err != nil {
				t.Fatalf("step %d mkdir: %v", i, err)
			}
		case "remove":
			if err := os.RemoveAll(resolvePath(s.Path)); err != nil {
				t.Fatalf("step %d remove: %v", i, err)
			}
		case "symlink":
			linkPath := resolvePath(s.Path)
			if err := os.MkdirAll(filepath.Dir(linkPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(resolvePath(s.Target), linkPath); err != nil {
				t.Fatalf("step %d symlink: %v", i, err)
			}
		case "chmod":
			if err := os.Chmod(resolvePath(s.Path), s.Mode); err != nil {
				t.Fatalf("step %d chmod: %v", i, err)
			}
		case "chtimes":
			when := time.Unix(0, s.ModNs)
			if s.ModNs == 0 {
				when = time.Now().Add(time.Duration(s.Size))
			}
			if err := os.Chtimes(resolvePath(s.Path), when, when); err != nil {
				t.Fatalf("step %d chtimes: %v", i, err)
			}
		case "recordEdit":
			recordEditBothOn(t, p, s.Ctx, resolvePath(s.Path))
		case "recordRead":
			recordReadBothOn(t, p, s.Ctx, resolvePath(s.Path), s.WasComp, s.Chars)
		case "reset":
			resetBothOn(t, p)
		case "stats":
			checkStatsOn(t, p, s.Ctx)
		case "setBudget":
			maxChars := s.MaxChars
			cfc, _ := buildCallEnv(s.Ctx)
			cfc.run(func(ctx context.Context) struct{} {
				compression.SetBudget(ctx, "read", s.MaxLines, s.HeadLines, s.TailLines, maxChars)
				return struct{}{}
			})
			req := map[string]any{
				"fn": "set_budget", "ctx": s.Ctx, "tool_name": "read",
				"max_lines": s.MaxLines, "head_lines": s.HeadLines, "tail_lines": s.TailLines,
			}
			if maxChars != nil {
				req["max_chars"] = *maxChars
			}
			p.callResult(t, req)
		default:
			t.Fatalf("unknown step op %q", s.Op)
		}
	}
	return reads
}

func allParityScenarios() map[string][]step {
	notes := make([]string, 0, 100)
	for i := 0; i < 100; i++ {
		notes = append(notes, fmt.Sprintf("line %d of the original notes file", i))
	}
	notesV2 := append([]string{}, notes...)
	notesV2[50] = "line 50 CHANGED"
	notesV4 := make([]string, 0, len(notes))
	for _, line := range notes {
		notesV4 = append(notesV4, strings.ToUpper(line))
	}
	bigLines := make([]string, 150)
	for i := 0; i < 150; i++ {
		bigLines[i] = fmt.Sprintf("%d%s", i, strings.Repeat("x", 1900))
	}

	scenarios := map[string][]step{}
	scenarios["basic"] = []step{
		writeStep("a.txt", numberedLines("line", 50)),
		readStep(map[string]any{"file_path": "$ROOT/a.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt", "offset": 10, "limit": 3}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt", "offset": 10, "limit": 3}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt", "line_numbers": true}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt", "line_numbers": true, "limit": 2}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt", "offset": 99}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt", "offset": 0}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt", "limit": 0}),
		{Op: "stats"},
	}

	modesSteps := []step{
		writeStep("sample.ts", "export async function loadUser(id: string): Promise<User> {\n  return db.get(id);\n}\n\nclass UserService {\n  constructor() {}\n}\n\nexport interface User {\n  id: string;\n}\n"),
		writeStep("sample.py", "#!/usr/bin/env python3\n# This is a comment\n\ndef hello():\n    # inline comment\n    return 'world'\n\n\nclass Foo:\n    pass\n"),
		writeStep("code.js", "// header comment\nconst x = 1;\n\n\n\nconst y = 2;\n"),
		writeStep("plain.txt", "alpha\nbeta\n"),
		readStep(map[string]any{"file_path": "$ROOT/sample.ts", "mode": "signatures"}),
		readStep(map[string]any{"file_path": "$ROOT/sample.ts", "mode": "signatures"}),
		readStep(map[string]any{"file_path": "$ROOT/sample.py", "mode": "aggressive"}),
		readStep(map[string]any{"file_path": "$ROOT/code.js", "mode": "aggressive"}),
		readStep(map[string]any{"file_path": "$ROOT/plain.txt", "mode": "signatures"}),
		readStep(map[string]any{"file_path": "$ROOT/plain.txt", "mode": "aggressive"}),
		readStep(map[string]any{"file_path": "$ROOT/plain.txt", "mode": "bogus"}),
	}
	// All signature/aggressive extensions + edge values for mode.
	for _, ext := range []string{".tsx", ".jsx", ".rs", ".go", ".java", ".c", ".cpp", ".h", ".rb", ".sh", ".json", ".md", ".ipynb"} {
		p := "code" + ext
		modesSteps = append(modesSteps,
			writeStep(p, "// top comment\nexport function alpha(x: number): string {\n  // inner\n  return String(x);\n}\nclass Beta { fn() {} }\n"),
			readStep(map[string]any{"file_path": "$ROOT/" + p, "mode": "signatures", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/" + p, "mode": "aggressive", "force": true}),
		)
	}
	for _, mv := range []any{nil, false, true, 0, 1, "", "full", "FULL", "signatures", "aggressive", []any{}, map[string]any{}} {
		modesSteps = append(modesSteps, readStep(map[string]any{"file_path": "$ROOT/sample.ts", "mode": mv, "force": true}))
	}
	scenarios["modes"] = modesSteps

	scenarios["sessions"] = []step{
		writeStep("shared.txt", "shared content\n"),
		readStep(map[string]any{"file_path": "$ROOT/shared.txt", "__sessionId": "sessionA"}),
		readStep(map[string]any{"file_path": "$ROOT/shared.txt", "__sessionId": "sessionA"}),
		readStep(map[string]any{"file_path": "$ROOT/shared.txt", "__sessionId": "sessionB"}),
		readStep(map[string]any{"file_path": "$ROOT/shared.txt", "__sessionId": "sessionB"}),
		readStep(map[string]any{"file_path": "$ROOT/shared.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/shared.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/shared.txt", "__sessionId": 42}),
		readStep(map[string]any{"file_path": "$ROOT/shared.txt", "__sessionId": 42}),
		{Op: "stats"},
	}

	scenarios["diff"] = []step{
		writeStep("notes.txt", strings.Join(notes, "\n")),
		readStep(map[string]any{"file_path": "$ROOT/notes.txt", "__sessionId": "diff-a"}),
		writeStep("notes.txt", strings.Join(notesV2, "\n")),
		readStep(map[string]any{"file_path": "$ROOT/notes.txt", "__sessionId": "diff-a"}),
		readStep(map[string]any{"file_path": "$ROOT/notes.txt", "__sessionId": "diff-a"}),
		readStep(map[string]any{"file_path": "$ROOT/notes.txt", "__sessionId": "diff-b"}),
		readStep(map[string]any{"file_path": "$ROOT/notes.txt", "__sessionId": "diff-b", "line_numbers": true}),
		readStep(map[string]any{"file_path": "$ROOT/notes.txt", "__sessionId": "diff-a", "force": true}),
		writeStep("notes.txt", strings.Join(notesV4, "\n")),
		readStep(map[string]any{"file_path": "$ROOT/notes.txt", "__sessionId": "diff-a"}),
		{Op: "recordEdit", Path: "$ROOT/notes.txt"},
		writeStep("notes.txt", strings.Replace(strings.Join(notesV4, "\n"), "LINE 70 OF THE ORIGINAL NOTES FILE", "edited seventy", 1)),
		readStep(map[string]any{"file_path": "$ROOT/notes.txt", "__sessionId": "diff-a"}),
		writeStep("big.txt", strings.Join(bigLines, "\n")),
		readStep(map[string]any{"file_path": "$ROOT/big.txt", "limit": 1000, "__sessionId": "diff-a"}),
		readStep(map[string]any{"file_path": "$ROOT/big.txt", "limit": 5, "__sessionId": "diff-a"}),
		readStep(map[string]any{"file_path": "$ROOT/big.txt", "offset": 50, "limit": 5, "__sessionId": "diff-a"}),
		readStep(map[string]any{"file_path": "$ROOT/big.txt", "offset": 149, "limit": 5, "__sessionId": "diff-a"}),
		{Op: "stats"},
	}

	scenarios["media"] = []step{
		writeBytesStep("bin.dat", []byte{0, 1, 2, 3}),
		writeStep("blob.zip", "PK\x03\x04"),
		writeBytesStep("pixel.png", []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52}),
		writeBytesStep("photo.jpg", []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}),
		writeBytesStep("anim.gif", []byte{0x47, 0x49, 0x46, 0x38, 0x39, 0x61}),
		writeBytesStep("pic.webp", append([]byte{0x52, 0x49, 0x46, 0x46, 0, 0, 0, 0}, []byte{0x57, 0x45, 0x42, 0x50}...)),
		writeBytesStep("bmp.bmp", []byte("BMxxxxxx")),
		writeBytesStep("png-as-jpg.jpg", []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0}),
		writeBytesStep("jpg-as-png.png", []byte{0xff, 0xd8, 0xff, 0xe0, 1, 2, 3}),
		writeBytesStep("png-magic.txt", []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}),
		writeBytesStep("png-noext", []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52}),
		writeStep("icon.svg", "<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>\n"),
		writeStep("icon.svg", "<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>\n"),
		writeBytesStep("bad.svg", []byte{0x3c, 0x73, 0x76, 0x67, 0x3e, 0xff, 0xfe}),
		writeBytesStep("bom.svg", append([]byte{0xef, 0xbb, 0xbf}, []byte("<svg/>")...)),
		writeStep("doc.pdf", "%PDF-1.4\n"),
		writeStep("doc.pdf", "%PDF-1.4\n"),
		writeStep("doc-noext", "%PDF-1.4\n"),
		writeStep("doc-noext", "%PDF-1.4\n"),
		writeBytesStep("pixel-noext", []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52}),
		writeBytesStep("pixel-noext", []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52}),
		writeBytesStep("bad.txt", []byte{0xc3, 0x28}),
		writeBytesStep("bom.txt", []byte{0xef, 0xbb, 0xbf, 0x61, 0x0a}),
		writeStep("empty.txt", ""),
		readStep(map[string]any{"file_path": "$ROOT/bin.dat"}),
		readStep(map[string]any{"file_path": "$ROOT/blob.zip"}),
		readStep(map[string]any{"file_path": "$ROOT/pixel.png"}),
		readStep(map[string]any{"file_path": "$ROOT/photo.jpg"}),
		readStep(map[string]any{"file_path": "$ROOT/anim.gif"}),
		readStep(map[string]any{"file_path": "$ROOT/pic.webp"}),
		readStep(map[string]any{"file_path": "$ROOT/bmp.bmp"}),
		readStep(map[string]any{"file_path": "$ROOT/bmp.bmp"}),
		readStep(map[string]any{"file_path": "$ROOT/png-as-jpg.jpg"}),
		readStep(map[string]any{"file_path": "$ROOT/jpg-as-png.png"}),
		readStep(map[string]any{"file_path": "$ROOT/png-magic.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/pixel-noext"}),
		readStep(map[string]any{"file_path": "$ROOT/pixel-noext"}),
		readStep(map[string]any{"file_path": "$ROOT/pixel-noext", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/icon.svg"}),
		readStep(map[string]any{"file_path": "$ROOT/icon.svg"}),
		readStep(map[string]any{"file_path": "$ROOT/icon.svg", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/bad.svg"}),
		readStep(map[string]any{"file_path": "$ROOT/bom.svg"}),
		readStep(map[string]any{"file_path": "$ROOT/doc.pdf"}),
		readStep(map[string]any{"file_path": "$ROOT/doc.pdf"}),
		readStep(map[string]any{"file_path": "$ROOT/doc.pdf", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/doc-noext"}),
		readStep(map[string]any{"file_path": "$ROOT/doc-noext"}),
		readStep(map[string]any{"file_path": "$ROOT/doc-noext", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/bad.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/bom.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/empty.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/missing.png"}),
		readStep(map[string]any{"file_path": "$ROOT/missing.svg"}),
		readStep(map[string]any{"file_path": "$ROOT/missing.pdf"}),
		readStep(map[string]any{"file_path": "$ROOT/missing.jpg"}),
		{Op: "truncate", Path: "$ROOT/huge.png", Size: 20*1024*1024 + 1, Content: "x"},
		{Op: "truncate", Path: "$ROOT/huge.pdf", Size: 20*1024*1024 + 1, Content: "%PDF-"},
		readStep(map[string]any{"file_path": "$ROOT/huge.png"}),
		readStep(map[string]any{"file_path": "$ROOT/huge.pdf"}),
		{Op: "stats"},
	}

	scenarios["directory"] = []step{
		writeStep("list/zeta/keep.txt", "z"),
		writeStep("list/Alpha/keep.txt", "a"),
		writeStep("list/b.txt", "x"),
		writeStep("list/a.txt", "y"),
		writeStep("list/.hidden", "z"),
		writeStep("list/B.md", "w"),
		writeStep("list/~tilde", "t"),
		writeStep("list/_under", "u"),
		writeStep("list/0zero", "0"),
		{Op: "mkdir", Path: "$ROOT/emptydir"},
		readStep(map[string]any{"file_path": "$ROOT/list"}),
		readStep(map[string]any{"file_path": "$ROOT/list", "limit": 2}),
		readStep(map[string]any{"file_path": "$ROOT/list", "offset": 3, "limit": 2}),
		readStep(map[string]any{"file_path": "$ROOT/list", "offset": 9}),
		readStep(map[string]any{"file_path": "$ROOT/list", "offset": 99}),
		readStep(map[string]any{"file_path": "$ROOT/emptydir"}),
		readStep(map[string]any{"file_path": "$ROOT/list", "offset": -3, "limit": 2}),
		readStep(map[string]any{"file_path": "$ROOT/list", "offset": "2", "limit": "3"}),
		readStep(map[string]any{"file_path": "$ROOT/list", "offset": 2.5, "limit": 2.5}),
		readStep(map[string]any{"file_path": "$ROOT/list", "offset": "Infinity"}),
		readStep(map[string]any{"file_path": "$ROOT/list", "offset": "-Infinity"}),
		readStep(map[string]any{"file_path": "$ROOT/list", "limit": -5}),
		readStep(map[string]any{"file_path": "$ROOT/list", "limit": 0.5}),
		{Op: "stats"},
	}

	scenarios["large-and-caps"] = []step{
		writeStep("large.txt", numberedLines("ZZZ-large-read", 400)),
		readStep(map[string]any{"file_path": "$ROOT/large.txt", "limit": 400}),
		readStep(map[string]any{"file_path": "$ROOT/large.txt", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/large.txt", "offset": 300, "limit": 5}),
		writeStep("long.txt", strings.Repeat("a", 3000)+"\nshort\n"),
		readStep(map[string]any{"file_path": "$ROOT/long.txt"}),
		writeStep("bytes.txt", makeLines(300, strings.Repeat("b", 300))),
		readStep(map[string]any{"file_path": "$ROOT/bytes.txt", "limit": 300}),
		writeStep("long-emoji.txt", strings.Repeat("a", 1999)+"🙂🙂tail\nnext\n"),
		readStep(map[string]any{"file_path": "$ROOT/long-emoji.txt", "force": true}),
		writeStep("long-emoji2.txt", strings.Repeat("a", 1998)+"🙂🙂tail\nnext\n"),
		readStep(map[string]any{"file_path": "$ROOT/long-emoji2.txt", "force": true}),
	}

	scenarios["codebook"] = []step{
		writeStep("imports.ts", makeLines(300, "import { useState } from 'react';")),
		writeStep("imports2.ts", makeLines(300, "import { useState } from 'react';")+"\nexport const other = 1;"),
		writeStep("imports3.ts", makeLines(300, "import { useState } from 'react';")+"\nexport const more = 2;"),
		readStep(map[string]any{"file_path": "$ROOT/imports.ts", "limit": 300}),
		readStep(map[string]any{"file_path": "$ROOT/imports2.ts", "limit": 300}),
		readStep(map[string]any{"file_path": "$ROOT/imports3.ts", "limit": 300}),
		readStep(map[string]any{"file_path": "$ROOT/imports.ts", "force": true, "limit": 300}),
		readStep(map[string]any{"file_path": "$ROOT/imports2.ts", "force": true, "limit": 300}),
	}

	scenarios["missing-and-fractional"] = []step{
		writeStep("linnes", "x"),
		writeStep("frac.txt", "a\nb\nc\n"),
		readStep(map[string]any{"file_path": "$ROOT/does-not-exist.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/linnes.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/frac.txt", "offset": 2.5}),
		readStep(map[string]any{"file_path": "$ROOT/frac.txt", "limit": 2.5}),
		readStep(map[string]any{"file_path": "$ROOT/frac.txt", "offset": "3"}),
		readStep(map[string]any{"file_path": "$ROOT/frac.txt", "line_numbers": "true"}),
	}

	scenarios["numbered-windows"] = []step{
		writeStep("ten.txt", numberedLines("row", 10)),
		readStep(map[string]any{"file_path": "$ROOT/ten.txt", "line_numbers": true, "offset": 3, "limit": 2}),
		readStep(map[string]any{"file_path": "$ROOT/ten.txt", "line_numbers": true, "offset": 20}),
		readStep(map[string]any{"file_path": "$ROOT/ten.txt", "line_numbers": true, "limit": 4, "force": true}),
	}

	scenarios["force-full-exact"] = []step{
		writeStep("a.txt", "alpha body\nline two\nline three\n"),
		// forceBounceRate via RecordRead on two dummy .txt files.
		{Op: "recordRead", Path: "$ROOT/dummy-a.txt", WasComp: true, Chars: 50},
		{Op: "recordRead", Path: "$ROOT/dummy-a.txt", WasComp: false, Chars: 500},
		{Op: "recordRead", Path: "$ROOT/dummy-b.txt", WasComp: true, Chars: 50},
		{Op: "recordRead", Path: "$ROOT/dummy-b.txt", WasComp: false, Chars: 500},
		readStep(map[string]any{"file_path": "$ROOT/a.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/a.txt", "force": true}),
		{Op: "stats", CheckStats: true},
	}

	scenarios["force-full-recent-edit"] = []step{
		writeStep("b.txt", "recent edit body\n"),
		readStep(map[string]any{"file_path": "$ROOT/b.txt"}),
		{Op: "recordEdit", Path: "$ROOT/b.txt"},
		step{Op: "read", Args: map[string]any{"file_path": "$ROOT/b.txt"}, CheckStats: true},
		step{Op: "read", Args: map[string]any{"file_path": "$ROOT/b.txt"}, CheckStats: true},
		{Op: "stats"},
	}

	scenarios["force-full-preserves"] = []step{
		writeStep("c.txt", numberedLines("line", 10)+"\n"),
		{Op: "recordRead", Path: "$ROOT/dummy-a.txt", WasComp: true, Chars: 50},
		{Op: "recordRead", Path: "$ROOT/dummy-a.txt", WasComp: false, Chars: 500},
		{Op: "recordRead", Path: "$ROOT/dummy-b.txt", WasComp: true, Chars: 50},
		{Op: "recordRead", Path: "$ROOT/dummy-b.txt", WasComp: false, Chars: 500},
		readStep(map[string]any{"file_path": "$ROOT/c.txt"}),
		readStep(map[string]any{"file_path": "$ROOT/c.txt", "offset": 3, "limit": 2}),
		readStep(map[string]any{"file_path": "$ROOT/c.txt", "offset": 3, "limit": 2}),
		readStep(map[string]any{"file_path": "$ROOT/c.txt", "line_numbers": true}),
		{Op: "recordRead", Path: "$ROOT/dummy-c.txt", WasComp: true, Chars: 50},
		{Op: "recordRead", Path: "$ROOT/dummy-c.txt", WasComp: false, Chars: 500},
		readStep(map[string]any{"file_path": "$ROOT/c.txt", "line_numbers": true}),
		readStep(map[string]any{"file_path": "$ROOT/c.txt", "__sessionId": "force-session-b"}),
		readStep(map[string]any{"file_path": "$ROOT/c.txt", "__sessionId": "force-session-b"}),
		{Op: "stats"},
	}

	scenarios["representation-dedup"] = []step{
		writeStep("ranges.ts", "export function alpha() {\n  return 1;\n}\nexport function beta() {\n  return 2;\n}\n"),
		readStep(map[string]any{"file_path": "$ROOT/ranges.ts", "offset": 1, "limit": 2, "mode": "full", "__sessionId": "range-session"}),
		readStep(map[string]any{"file_path": "$ROOT/ranges.ts", "offset": 1, "limit": 2, "mode": "full", "__sessionId": "range-session"}),
		readStep(map[string]any{"file_path": "$ROOT/ranges.ts", "offset": 3, "limit": 2, "mode": "full", "__sessionId": "range-session"}),
		readStep(map[string]any{"file_path": "$ROOT/ranges.ts", "offset": 1, "limit": 2, "mode": "signatures", "__sessionId": "range-session"}),
		readStep(map[string]any{"file_path": "$ROOT/ranges.ts", "offset": 1, "limit": 2, "mode": "signatures", "__sessionId": "range-session"}),
		readStep(map[string]any{"file_path": "$ROOT/ranges.ts", "offset": 1, "limit": 2, "mode": "full", "line_numbers": true, "__sessionId": "range-session"}),
		readStep(map[string]any{"file_path": "$ROOT/ranges.ts", "offset": 1, "limit": 2, "mode": "full", "line_numbers": true, "__sessionId": "range-session"}),
		{Op: "stats"},
	}

	// Notebook (.ipynb) handling: Go treats .ipynb as ordinary UTF-8 JSON text.
	notebookJSON := "{\n  \"cells\": [\n    {\n      \"cell_type\": \"code\",\n      \"source\": [\"import numpy as np\\n\", \"def f(x):\\n\", \"    return x + 1\\n\"]\n    }\n  ],\n  \"metadata\": {}\n}\n"
	scenarios["notebooks"] = []step{
		writeStep("nb.ipynb", notebookJSON),
		readStep(map[string]any{"file_path": "$ROOT/nb.ipynb"}),
		readStep(map[string]any{"file_path": "$ROOT/nb.ipynb"}),
		readStep(map[string]any{"file_path": "$ROOT/nb.ipynb", "mode": "signatures", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/nb.ipynb", "mode": "aggressive", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/nb.ipynb", "line_numbers": true, "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/nb.ipynb", "offset": 4, "limit": 3, "force": true}),
	}

	// Budget mutation scenarios (restore default at end!).
	defaultMaxChars := (*float64)(nil)
	scenarios["custom-budgets"] = []step{
		{Op: "setBudget", MaxLines: 10, HeadLines: 3, TailLines: 4, MaxChars: defaultMaxChars},
		writeStep("budget.txt", numberedLines("budget-line-with-some-length", 80)),
		readStep(map[string]any{"file_path": "$ROOT/budget.txt", "force": true, "limit": 80}),
		readStep(map[string]any{"file_path": "$ROOT/budget.txt", "force": true, "mode": "aggressive"}),
		readStep(map[string]any{"file_path": "$ROOT/budget.txt", "mode": "signatures"}),
		{Op: "setBudget", MaxLines: 50, HeadLines: 20, TailLines: 20, MaxChars: floatPtr(300)},
		readStep(map[string]any{"file_path": "$ROOT/budget.txt", "force": true, "limit": 80}),
		readStep(map[string]any{"file_path": "$ROOT/budget.txt", "mode": "signatures", "force": true}),
		{Op: "setBudget", MaxLines: 200, HeadLines: 100, TailLines: 100, MaxChars: nil},
	}

	// CRLF, lone CR, Unicode, BOM combinations and empty lines.
	crlfContent := "first\r\nsecond café\r\n\r\n四行🙂\r\nlast"
	scenarios["line-endings-and-unicode"] = []step{
		writeStep("crlf.txt", crlfContent),
		readStep(map[string]any{"file_path": "$ROOT/crlf.txt", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/crlf.txt", "line_numbers": true, "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/crlf.txt", "line_numbers": true, "offset": 3, "limit": 2, "force": true}),
		writeStep("cr-only.txt", "a\rb\rc\rd\r"),
		readStep(map[string]any{"file_path": "$ROOT/cr-only.txt", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/cr-only.txt", "line_numbers": true, "force": true}),
		writeBytesStep("bom-only.txt", []byte{0xef, 0xbb, 0xbf}),
		readStep(map[string]any{"file_path": "$ROOT/bom-only.txt", "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/bom-only.txt", "line_numbers": true, "force": true}),
		writeBytesStep("double-bom.txt", []byte{0xef, 0xbb, 0xbf, 0xef, 0xbb, 0xbf, 'x'}),
		readStep(map[string]any{"file_path": "$ROOT/double-bom.txt", "force": true}),
		writeStep("empty-mid.txt", "l1\n\nl3\n\n"),
		readStep(map[string]any{"file_path": "$ROOT/empty-mid.txt", "offset": 2, "limit": 1, "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/empty-mid.txt", "offset": 4, "limit": 2, "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/empty-mid.txt", "offset": -3, "limit": 2, "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/empty-mid.txt", "offset": 0.5, "limit": 2, "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/empty-mid.txt", "offset": 2.5, "limit": -5, "force": true}),
		readStep(map[string]any{"file_path": "$ROOT/empty-mid.txt", "offset": 2.5, "limit": 0.2, "force": true}),
		{Op: "stats"},
	}

	return scenarios
}

func floatPtr(v float64) *float64 { return &v }

func TestHandlerScenarioParity(t *testing.T) {
	for name, steps := range allParityScenarios() {
		t.Run(name, func(t *testing.T) {
			resetBoth(t)
			// Restore default budget on both sides in case previous subtest changed it.
			resetBudgetDefaultBoth(t)
			root := fixtureRoot(t)
			n := runSteps(t, root, steps)
			t.Logf("scenario %s: %d read calls compared with stats", name, n)
		})
	}
}

func TestAllGoTestScenariosExtra(t *testing.T) {
	// Short RIFF prefixes (TestShortRIFFPrefix).
	t.Run("short-riff", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		steps := []step{}
		for size := 4; size < 12; size++ {
			body := "RIFF" + strings.Repeat("x", size-4)
			p := fmt.Sprintf("riff-%d.txt", size)
			steps = append(steps, writeStep(p, body), readStep(map[string]any{"file_path": "$ROOT/" + p, "force": true}))
		}
		runSteps(t, root, steps)
	})

	t.Run("path-alias-and-validation", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		alias := root + "/path-alias.txt"
		mustWriteText(t, alias, "alias payload\n")
		validCases := []map[string]any{
			{}, {"file_path": nil}, {"file_path": 42}, {"file_path": true},
			{"file_path": []any{"a"}}, {"file_path": ""}, {"file_path": " \t\n"},
			{"file_path": "\u0085"},
			{"path": alias},
			{"file_path": nil, "path": alias},
			{"file_path": "", "path": alias},
			{"file_path": 42, "path": alias},
			{"file_path": false, "path": alias},
			{"path": nil},
			{"path": 123},
			{"path": []any{}},
		}
		for _, args := range validCases {
			checkHandle(t, nil, args)
		}
	})

	t.Run("unicode-collation-and-suggestions", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		names := []string{
			"apple.txt", "Apple.txt", "APPLE.txt",
			"arger.txt", "\u00c4rger.txt",
			"cafe\u0301.txt", "caf\u00e9.txt",
			"istanbul.txt", "\u0131stanbul.txt", "\u0130stanbul.txt",
			"zebra.txt", "Zebra.txt",
			"\u0391\u03a3", "\u03b1\u03c3", "\u03b1\u03c2",
			"\u0130match.txt", "imatch.txt",
			"~under", "_dash", "10-num", "2-num", "\u00adsoft",
		}
		for _, n := range names {
			mustWriteText(t, filepath.Join(root, n), "x")
		}
		steps := []step{
			readStep(map[string]any{"file_path": root, "force": true}),
			readStep(map[string]any{"file_path": root, "limit": 7, "force": true}),
			readStep(map[string]any{"file_path": root, "offset": 8, "limit": 8, "force": true}),
		}
		needles := []string{"imatch", "\u0130match", "\u03b1\u03c3", "\u03b1\u03c2", "MATCH", "apple", "cafe\u0301", "cafe\u0301x", "zzz"}
		for _, n := range needles {
			steps = append(steps, readStep(map[string]any{"file_path": filepath.Join(root, n), "force": true}))
		}
		// Bytewise 3-match cap test.
		sub := filepath.Join(root, "suggest3")
		for _, n := range []string{"cmatch.txt", "Zmatch.txt", "amatch.txt", "Bmatch.txt", "nomatch.md"} {
			mustWriteText(t, filepath.Join(sub, n), "x")
		}
		steps = append(steps, readStep(map[string]any{"file_path": filepath.Join(sub, "MATCH"), "force": true}))
		// Suggest via "path" alias missing file and dotfiles/parents.
		steps = append(steps,
			readStep(map[string]any{"path": filepath.Join(sub, "Cmatch")}),
			readStep(map[string]any{"file_path": filepath.Join(sub, ".hidden"), "force": true}),
			readStep(map[string]any{"file_path": filepath.Join(sub, "one.")}),
		)
		runSteps(t, root, steps)
	})

	t.Run("suggestPaths-pure-probe", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		sub := filepath.Join(root, "d")
		for _, n := range []string{"Bmatch.txt", "Zmatch.txt", "amatch.txt", "cmatch.txt"} {
			mustWriteText(t, filepath.Join(sub, n), "x")
		}
		for _, path := range []string{
			filepath.Join(sub, "MATCH"), filepath.Join(sub, "cm"), filepath.Join(sub, "zzz"),
			filepath.Join(root, "no-such-dir", "x"), sub + "/missing-d", sub + "/./missing-e", filepath.Join(sub, "İmatch"),
		} {
			res, err := goHandle(nil, map[string]any{"file_path": path, "__sessionId": "suggest-oracle"})
			if err != nil {
				t.Fatal(err)
			}
			goJSON := encodeGoResult(t, res)
			goText := resultTextFromJSON(t, goJSON)
			want := ""
			prefix := "File not found: " + path
			if strings.HasPrefix(goText, prefix) {
				want = strings.TrimPrefix(goText, prefix)
			}
			gotRaw := sharedProbe.callResult(t, map[string]any{"fn": "suggest_paths", "path": path})
			var got string
			if err := json.Unmarshal(gotRaw, &got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("suggest_paths(%q) = %q, want %q (go text %q)", path, got, want, goText)
			}
		}
	})

	t.Run("mtime-hash-dedup-interactions", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		p := filepath.Join(root, "mtime.txt")
		mustWriteText(t, p, "content A\n")
		baseTime := time.Unix(1700000000, 123456789)
		steps := []step{
			{Op: "chtimes", Path: p, ModNs: baseTime.UnixNano()},
			readStep(map[string]any{"file_path": p}),
			// Rewrite identical content (mtime changes, hash same -> stub via rehash).
			writeStep("mtime.txt", "content A\n"),
			readStep(map[string]any{"file_path": p}),
			// Change content and force mtime BACK to exact same ns (mtime fast path skips rehash).
			writeStep("mtime.txt", "content B\n"),
			{Op: "chtimes", Path: p, ModNs: baseTime.UnixNano()},
			readStep(map[string]any{"file_path": p}),
			// Restore mtime forward with same content -> hash differs -> full content.
			{Op: "chtimes", Path: p, ModNs: baseTime.UnixNano() + int64(5*time.Second)},
			readStep(map[string]any{"file_path": p}),
		}
		runSteps(t, root, steps)
	})

	t.Run("permissions-enotdir-enametoolong-eisdir", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		priv := filepath.Join(root, "private")
		mustWriteText(t, filepath.Join(priv, "inner.txt"), "secret\n")
		if err := os.Chmod(priv, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(priv, 0o700) })

		regFile := filepath.Join(root, "regular.txt")
		mustWriteText(t, regFile, "ok\n")
		unreadable := filepath.Join(root, "unreadable.txt")
		mustWriteText(t, unreadable, "secret body\n")
		if err := os.Chmod(unreadable, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })

		// Directory with no read permission: listDirectory fails, then open fails EACCES.
		noReadDir := filepath.Join(root, "noreaddir")
		if err := os.Mkdir(noReadDir, 0o700); err != nil {
			t.Fatal(err)
		}
		mustWriteText(t, filepath.Join(noReadDir, "a.txt"), "a\n")
		if err := os.Chmod(noReadDir, 0o300); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(noReadDir, 0o700) })

		longName := strings.Repeat("n", 300) + ".txt"
		steps := []step{
			readStep(map[string]any{"file_path": filepath.Join(priv, "inner.txt"), "force": true}),
			readStep(map[string]any{"file_path": filepath.Join(priv, "private.png"), "force": true}),
			readStep(map[string]any{"file_path": filepath.Join(priv, "private.pdf"), "force": true}),
			readStep(map[string]any{"file_path": filepath.Join(regFile, "child"), "force": true}),
			readStep(map[string]any{"file_path": filepath.Join(regFile, "child.txt"), "force": true}),
			readStep(map[string]any{"file_path": unreadable, "force": true}),
			readStep(map[string]any{"file_path": noReadDir, "force": true}),
			readStep(map[string]any{"file_path": filepath.Join(root, longName), "force": true}),
			readStep(map[string]any{"file_path": filepath.Join(root, longName+".png"), "force": true}),
			readStep(map[string]any{"file_path": filepath.Join(root, longName+".pdf"), "force": true}),
			// NUL byte inside path.
			readStep(map[string]any{"file_path": filepath.Join(root, "nul\x00inside.txt"), "force": true}),
			readStep(map[string]any{"file_path": filepath.Join(root, "nul\x00inside.png"), "force": true}),
		}
		runSteps(t, root, steps)
	})

	t.Run("binary-threshold-and-del-and-extensions", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		steps := []step{}
		// 30/100 non-printable exactly = 0.3 (not > 0.3) vs 31/100 > 0.3.
		steps = append(steps, writeBytesStep("exact30.bin2", append(repeatByte(1, 30), repeatByte('a', 70)...)))
		// Use .txt extension so binary extensions table doesn't trigger.
		steps = append(steps, writeBytesStep("exact30.txt", append(repeatByte(1, 30), repeatByte('a', 70)...)))
		steps = append(steps, writeBytesStep("over30.txt", append(repeatByte(1, 31), repeatByte('a', 69)...)))
		// Control chars 9, 10, 13 are printable; 127 (DEL) is NOT counted non-printable in Go.
		steps = append(steps, writeBytesStep("del-heavy.txt", repeatByte(127, 500)))
		steps = append(steps, writeBytesStep("tab-nl-cr.txt", append([]byte{9, 10, 13, 11, 12}, repeatByte('x', 20)...)))
		// Known binary extensions short-circuit even for pure ASCII content.
		for _, ext := range []string{".zip", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar", ".exe", ".dll", ".so", ".dylib", ".bin", ".dat", ".obj", ".o", ".a", ".lib", ".class", ".jar", ".war", ".wasm", ".pyc", ".pyo", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".odt", ".ods", ".odp", ".woff", ".woff2", ".ttf", ".otf", ".eot", ".mp3", ".mp4", ".avi", ".mov", ".mkv", ".wav", ".flac", ".ogg", ".ico", ".tiff", ".tif", ".heic", ".psd", ".ZIP", ".Bin", ".PDFx"} {
			p := "file" + ext
			steps = append(steps, writeStep(p, "hello plain ascii text\n"), readStep(map[string]any{"file_path": "$ROOT/" + p, "force": true}))
		}
		// Dotfiles with no extension -> header sniffed: NUL -> binary, text -> text.
		steps = append(steps,
			writeBytesStep(".env", []byte("KEY=value\n")),
			writeBytesStep(".nulfile", []byte("KEY\x00value")),
			readStep(map[string]any{"file_path": "$ROOT/.env", "force": true}),
			readStep(map[string]any{"file_path": "$ROOT/.nulfile", "force": true}),
		)
		runSteps(t, root, steps)
	})

	t.Run("invalid-utf8-shapes-and-streaming-tail", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		cases := map[string][]byte{
			"lone-cont.txt":     {0x80, 'a'},
			"overlong2.txt":     {0xc0, 0x80},
			"overlong3.txt":     {0xe0, 0x80, 0x80},
			"surrogate.txt":     {0xed, 0xa0, 0x80},
			"max-cp-over.txt":   {0xf4, 0x90, 0x80, 0x80},
			"f5-lead.txt":       {0xf5, 0x80, 0x80, 0x80},
			"trunc2-eof.txt":    {0xe2, 0x82},
			"trunc4-eof.txt":    {0xf0, 0x9f, 0x98},
			"valid-max-cp.txt":  {0xf4, 0x8f, 0xbf, 0xbf, '\n'},
			"valid-emoji.txt":   {0xf0, 0x9f, 0x98, 0x80, '\n'},
			"mid-bom.txt":       []byte("a\n\xef\xbb\xbfb\n"),
			"bom-then-bad.txt":  {0xef, 0xbb, 0xbf, 0xff},
			"bad-in-tail-bytes": append(bytesRepeat([]byte("line of valid text\n"), 20000), 0xff, '\n'),
			"incomplete-tail":   append(bytesRepeat([]byte("line of valid text\n"), 20000), 0xf0, 0x9f),
		}
		steps := []step{}
		for name, b := range cases {
			steps = append(steps, writeBytesStep(name, b), readStep(map[string]any{"file_path": "$ROOT/" + name, "force": true}))
		}
		// Streaming path (files > 262148 bytes, not forced, fresh session per read).
		steps = append(steps,
			readStep(map[string]any{"file_path": "$ROOT/bad-in-tail-bytes", "offset": 1, "limit": 5, "__sessionId": "stream-tail-1"}),
			readStep(map[string]any{"file_path": "$ROOT/bad-in-tail-bytes", "offset": 15000, "limit": 5, "__sessionId": "stream-tail-2"}),
			readStep(map[string]any{"file_path": "$ROOT/incomplete-tail", "offset": 1, "limit": 5, "__sessionId": "stream-tail-3"}),
			readStep(map[string]any{"file_path": "$ROOT/incomplete-tail", "offset": 1000, "limit": 5, "__sessionId": "stream-tail-4"}),
		)
		runSteps(t, root, steps)
	})
}

func repeatByte(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

func bytesRepeat(b []byte, n int) []byte {
	return []byte(strings.Repeat(string(b), n))
}

func resetBudgetDefaultBoth(t *testing.T) {
	t.Helper()
	compression.SetBudget(context.Background(), "read", 200, 100, 100, nil)
	sharedProbe.callResult(t, map[string]any{
		"fn": "set_budget", "tool_name": "read",
		"max_lines": 200.0, "head_lines": 100.0, "tail_lines": 100.0,
	})
}
