//go:build parityblood

package readparity

import (
	"bytes"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func buildRichFixturePool(t *testing.T, root string) []string {
	t.Helper()
	files := map[string][]byte{
		"a.txt":            []byte("alpha\nbeta\ngamma\n"),
		"b.TXT":            []byte("upper ext\nline 2\n"),
		".hidden":          []byte("hidden body\n"),
		".bashrc":          []byte("export PS1='x'\n"),
		"noext":            []byte("extensionless text line 1\nline 2\n"),
		"trailing.":        []byte("trailing dot\n"),
		"...":              []byte("three dots\n"),
		"..a":              []byte("dotdot a\n"),
		"x.tar.gz":         []byte("not really gzip but gz ext\n"),
		"empty.txt":        {},
		"one-line.txt":     []byte("solo"),
		"bom.txt":          append([]byte{0xef, 0xbb, 0xbf}, []byte("bom line 1\nbom line 2\n")...),
		"double-bom.txt":   []byte{0xef, 0xbb, 0xbf, 0xef, 0xbb, 0xbf, 'q'},
		"crlf.txt":         []byte("r1\r\nr2 café\r\n\r\nr4🙂\r\n"),
		"cr.txt":           []byte("cr1\rcr2\rcr3"),
		"unicode.txt":      []byte("áéíóú 🙂😀 世界 Привет مرحبا\nनमस्ते ２０２６\n"),
		"many-lines.txt":   []byte(numberedLines("row-value-with-padding", 350) + "\n"),
		"long-lines.txt":   []byte(strings.Repeat("á🙂", 1400) + "\n" + strings.Repeat("b", 3000) + "\nshort\n"),
		"bytecap.txt":      []byte(makeLines(300, strings.Repeat("m", 280))),
		"ts.ts":            []byte("export async function loadUser(id: string): Promise<User> {\n  return db.get(id);\n}\n\nexport class Box<T> {\n  constructor(private v: T) {}\n}\n"),
		"rs.rs":            []byte("pub fn compute(x: u64) -> u64 {\n    // comment\n    x * 2\n}\n\npub struct Point { pub x: i32, pub y: i32 }\n"),
		"py.py":            []byte("#!/usr/bin/env python3\n# comment\ndef greet(name):\n    # inner\n    return f'hi {name}'\n"),
		"nb.ipynb":         []byte("{\n  \"cells\": [{\"cell_type\": \"markdown\", \"source\": [\"# Title\\n\"]}],\n  \"nbformat\": 4\n}\n"),
		"nul.bin2":         {0x00, 0x01, 0x02},
		"ctrl.bin2":        append(bytes.Repeat([]byte{0x01, 0x02, 0x03}, 50), bytes.Repeat([]byte{'a'}, 50)...),
		"blob.zip":         []byte("PK\x03\x04 plain"),
		"module.wasm":      []byte("\x00asm\x01\x00\x00\x00"),
		"doc.pdf":          []byte("%PDF-1.4\nbody\n"),
		"pdf-noext":        []byte("%PDF-1.4\n"),
		"pdf-fake.txt":     []byte("%PDF-1.4\nplain text with pdf header\n"),
		"img.png":          {0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4},
		"img.jpg":          {0xff, 0xd8, 0xff, 0xe0, 0, 16},
		"img.gif":          []byte("GIF89a..."),
		"img.webp":         append([]byte("RIFF\x00\x00\x00\x00"), []byte("WEBP")...),
		"img.bmp":          []byte("BM12345678"),
		"icon.svg":         []byte("<svg><rect width=\"5\"/></svg>\n"),
		"invalid.txt":      {0x63, 0x61, 0x66, 0xc3, 0x28, '\n'},
		"linnes":           []byte("nearby suggestion file\n"),
		"dir/sub/file.txt": []byte("nested\n"),
	}
	for name, data := range files {
		mustWriteBytes(t, filepath.Join(root, name), data)
	}
	// Streaming-sized file.
	mustWriteBytes(t, filepath.Join(root, "big-stream.txt"), exactSizeContent(320000, 1))
	// Symlinks.
	if err := os.Symlink(filepath.Join(root, "a.txt"), filepath.Join(root, "sym-a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "no-such-target"), filepath.Join(root, "sym-dangling.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "sym-loop"), filepath.Join(root, "sym-loop")); err != nil {
		t.Fatal(err)
	}

	pool := make([]string, 0, len(files)*2)
	for name := range files {
		pool = append(pool, filepath.Join(root, name))
	}
	pool = append(pool,
		filepath.Join(root, "dir"),
		filepath.Join(root, "dir/"),
		filepath.Join(root, "sym-a.txt"),
		filepath.Join(root, "sym-dangling.txt"),
		filepath.Join(root, "sym-loop"),
		filepath.Join(root, "linnes.txt"),
		filepath.Join(root, "does-not-exist-123.txt"),
		root,
	)
	return pool
}

func randomArgValue(r *rand.Rand, kind string) any {
	switch kind {
	case "numlike":
		switch r.Intn(18) {
		case 0:
			return nil
		case 1:
			return true
		case 2:
			return false
		case 3:
			return float64(r.Intn(40)) + 0.5
		case 4:
			return []any{}
		case 5:
			return []any{"2"}
		case 6:
			return map[string]any{}
		case 7:
			return "Infinity"
		case 8:
			return "-Infinity"
		case 9:
			return "abc"
		case 10:
			return "0x10"
		case 11:
			return "0b11"
		case 12:
			return "0o10"
		case 13:
			return "  4  "
		case 14:
			return "1e-400"
		case 15:
			return "1e400"
		case 16:
			return "NaN"
		case 17:
			return []string{"200", "2e2", "\u00a03", "\u00853"}[r.Intn(4)]
		default:
			picks := []float64{-100, -5, -1, -0.5, 0, 0.5, 1, 1.5, 2, 2.5, 3, 10, 199, 200, 201, 10000, 1e20, 1e21}
			return picks[r.Intn(len(picks))]
		}
	case "boollike":
		switch r.Intn(5) {
		case 0:
			return true
		case 1:
			return false
		case 2:
			return "true"
		case 3:
			return 1
		default:
			return nil
		}
	case "modelike":
		vals := []any{"full", "signatures", "aggressive", "bogus", "", nil, false, true, 0, 1, []any{}, map[string]any{}}
		return vals[r.Intn(len(vals))]
	case "session":
		vals := []any{"s1", "s2", 42, true, false, 0, 1.5, []any{"a", nil}, map[string]any{"k": 1}, "0"}
		return vals[r.Intn(len(vals))]
	}
	return nil
}

func timeUnix(sec int64) time.Time { return time.Unix(sec, 123456789) }

func jsonSafeNumbers(v any) any {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "abc"
		}
		return x
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = jsonSafeNumbers(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = jsonSafeNumbers(e)
		}
		return out
	default:
		return v
	}
}

func TestPureRandomHandlerParity(t *testing.T) {
	resetBoth(t)
	resetBudgetDefaultBoth(t)
	root := fixtureRoot(t)
	pool := buildRichFixturePool(t, root)

	r := rand.New(rand.NewSource(20261223))
	const nCases = 3000
	for i := 0; i < nCases; i++ {
		resetBoth(t)
		args := map[string]any{}
		switch r.Intn(20) {
		case 0:
			args["path"] = pool[r.Intn(len(pool))]
			if r.Intn(2) == 0 {
				args["file_path"] = nil
			}
		case 1:
			args["file_path"] = []any{"a", 42, true, "", "  "}[r.Intn(5)]
		default:
			args["file_path"] = pool[r.Intn(len(pool))]
		}
		if r.Intn(6) == 0 {
			args["offset"] = jsonSafeNumbers(randomArgValue(r, "numlike"))
		}
		if r.Intn(6) == 0 {
			args["limit"] = jsonSafeNumbers(randomArgValue(r, "numlike"))
		}
		if r.Intn(3) == 0 {
			args["mode"] = randomArgValue(r, "modelike")
		}
		if r.Intn(4) == 0 {
			args["line_numbers"] = randomArgValue(r, "boollike")
		}
		if r.Intn(3) == 0 {
			args["force"] = randomArgValue(r, "boollike")
		}
		if r.Intn(3) == 0 {
			args["__sessionId"] = randomArgValue(r, "session")
		}

		var cs map[string]any
		switch r.Intn(6) {
		case 0:
			cs = nil
		case 1:
			cs = map[string]any{"has_call": false}
		default:
			env := map[string]string{}
			if r.Intn(5) == 0 {
				env["CAVE_TOOLS_FORCE_FRESH"] = []string{"1", "true", "0"}[r.Intn(3)]
			}
			if r.Intn(8) == 0 {
				env["CLINE_TASK_ID"] = "t"
			}
			cs = map[string]any{
				"cwd":       root,
				"env":       env,
				"client_id": fmt.Sprintf("pure-rand-%d", i), // unique client id -> no cross-case subagent cache
			}
		}
		checkHandleOn(t, sharedProbe, cs, args)
		if i%10 == 0 {
			checkStatsOn(t, sharedProbe, cs)
		}
	}
	t.Logf("pure random handler cases compared: %d (seed 20261223)", nCases)
}

func TestRandomMultiStepSequencesParity(t *testing.T) {
	resetBoth(t)
	resetBudgetDefaultBoth(t)
	baseSeed := int64(987654321)
	rng := rand.New(rand.NewSource(baseSeed))

	var totalSteps int
	const nSeqs = 250
	for s := 0; s < nSeqs; s++ {
		seqRoot := fixtureRoot(t)
		pool := buildRichFixturePool(t, seqRoot)
		resetBoth(t)
		ctxPool := []map[string]any{
			nil,
			{"env": map[string]string{}, "client_id": fmt.Sprintf("seq-%d-a", s)},
			{"env": map[string]string{}, "client_id": fmt.Sprintf("seq-%d-b", s)},
			{"env": map[string]string{"CAVE_TOOLS_FORCE_FRESH": "1"}, "client_id": fmt.Sprintf("seq-%d-sub", s)},
			{"env": map[string]string{"CLINE_TASK_ID": "task"}, "client_id": fmt.Sprintf("seq-%d-cline", s)},
		}
		sessions := []any{"seq-a", "seq-b", 7, true}

		nSteps := 12 + rng.Intn(14)
		for k := 0; k < nSteps; k++ {
			kind := rng.Intn(20)
			switch {
			case kind < 12:
				// Read step.
				args := map[string]any{"file_path": pool[rng.Intn(len(pool))]}
				if rng.Intn(5) == 0 {
					args["offset"] = jsonSafeNumbers(randomArgValue(rng, "numlike"))
				}
				if rng.Intn(4) == 0 {
					args["limit"] = jsonSafeNumbers(randomArgValue(rng, "numlike"))
				}
				if rng.Intn(3) == 0 {
					args["mode"] = randomArgValue(rng, "modelike")
				}
				if rng.Intn(4) == 0 {
					args["line_numbers"] = randomArgValue(rng, "boollike")
				}
				if rng.Intn(3) == 0 {
					args["force"] = randomArgValue(rng, "boollike")
				}
				if rng.Intn(2) == 0 {
					args["__sessionId"] = sessions[rng.Intn(len(sessions))]
				}
				cs := ctxPool[rng.Intn(len(ctxPool))]
				checkHandleOn(t, sharedProbe, cs, args)
				checkStatsOn(t, sharedProbe, cs)
				totalSteps++
			case kind == 12 || kind == 13:
				// Mutate a text file: small or medium edit.
				target := filepath.Join(seqRoot, []string{"a.txt", "ts.ts", "rs.rs", "many-lines.txt", "notes-rand.txt"}[rng.Intn(5)])
				var content string
				if rng.Intn(3) == 0 {
					// Small localized change (diff-eligible).
					lines := strings.Split(numberedLines("seq-line", 120), "\n")
					idx := rng.Intn(len(lines))
					lines[idx] = fmt.Sprintf("EDITED line %d seq %d step %d", idx, s, k)
					content = strings.Join(lines, "\n")
					mustWriteText(t, target, content)
				} else if rng.Intn(2) == 0 {
					// Code-like mutation (signature/aggressive/codebook friendly).
					content = "export function step" + fmt.Sprint(k) + "(x: number): number {\n  return x + " + fmt.Sprint(s) + ";\n}\n"
					mustWriteText(t, target, content)
				} else {
					content = fmt.Sprintf("mutated content seq=%d step=%d session=%v\nline2\n", s, k, rng.Intn(100))
					mustWriteText(t, target, content)
				}
			case kind == 14:
				// Record edit (forced-full window trigger).
				target := filepath.Join(seqRoot, []string{"a.txt", "many-lines.txt", "ts.ts"}[rng.Intn(3)])
				cs := ctxPool[rng.Intn(len(ctxPool))]
				recordEditBothOn(t, sharedProbe, cs, target)
			case kind == 15:
				// Touch mtime without changing bytes (or with same content rewrite).
				target := filepath.Join(seqRoot, "a.txt")
				if _, err := os.Stat(target); err == nil {
					newT := timeUnix(1700000000 + int64(rng.Intn(100000)))
					_ = os.Chtimes(target, newT, newT)
				}
			case kind == 16:
				// Remove a file occasionally (dedup cache entry remains but file gone!).
				target := filepath.Join(seqRoot, "a.txt")
				_ = os.Remove(target)
				mustWriteText(t, target, fmt.Sprintf("recreated %d-%d\n", s, k))
			case kind == 17:
				// Reset mid-sequence on both sides.
				resetBoth(t)
			default:
				// Random binary/media file mutation (hash change with same mtime!).
				target := filepath.Join(seqRoot, "img.png")
				mustWriteBytes(t, target, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, byte(s), byte(k), byte(rng.Intn(255))})
				cs := ctxPool[rng.Intn(len(ctxPool))]
				checkHandleOn(t, sharedProbe, cs, map[string]any{"file_path": target, "__sessionId": "seq-media"})
				checkStatsOn(t, sharedProbe, cs)
			}
		}
	}
	t.Logf("random sequences compared: %d sequences, %d read steps, seed %d", nSeqs, totalSteps, baseSeed)
}
