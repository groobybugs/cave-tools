//go:build parityblood

package readparity

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// buildSizedLines builds deterministic lines with unicode, accents, emoji and
// long lines, padded so total byte size is exactly targetSize.
func exactSizeContent(targetSize int, seedShift int) []byte {
	var b bytes.Buffer
	b.WriteString("\xef\xbb\xbf") // BOM on line 0
	i := 0
	for b.Len() < targetSize-64 {
		switch (i + seedShift) % 7 {
		case 0:
			b.WriteString(fmt.Sprintf("line %d: café naïve 世界 🙂🙂🙂 end\n", i))
		case 1:
			b.WriteString(fmt.Sprintf("export function f%d(a: number): string {\n", i))
		case 2:
			b.WriteString(strings.Repeat("z", 3000+i%50) + "\n")
		case 3:
			b.WriteString("\n")
		case 4:
			b.WriteString(fmt.Sprintf("const short%d = %d;\n", i, i*7))
		case 5:
			b.WriteString(fmt.Sprintf("plain text line %d with accents üöäß\n", i))
		case 6:
			b.WriteString(strings.Repeat("😀", 600) + "\n")
		}
		i++
	}
	// Fill remainder up to targetSize with 'x' on current final line.
	rem := targetSize - b.Len()
	if rem > 0 {
		b.Write(bytes.Repeat([]byte("x"), rem))
	}
	return b.Bytes()
}

func TestStreamingBoundariesAndHashParity(t *testing.T) {
	resetBoth(t)
	root := fixtureRoot(t)

	// Exact file sizes around MAX_SNAPSHOT_FILE_BYTES + 4 = 262148.
	for _, size := range []int{262144, 262147, 262148, 262149, 262150, 300000} {
		p := fmt.Sprintf("sized-%d.txt", size)
		mustWriteBytes(t, filepath.Join(root, p), exactSizeContent(size, size%7))
	}

	steps := []step{}
	for _, size := range []int{262144, 262147, 262148, 262149, 262150, 300000} {
		p := "$ROOT/sized-" + fmt.Sprint(size) + ".txt"
		for _, off := range []int{1, 2, 40, 41, 42, 45, 100, 5000} {
			steps = append(steps,
				readStep(map[string]any{"file_path": p, "offset": off, "limit": 20, "__sessionId": fmt.Sprintf("s-%d-%d", size, off)}),
				// Touch mtime forward without content change: forces hash comparison
				// against the hash cached from the streaming read.
				readStep(map[string]any{"file_path": p, "offset": off, "limit": 20, "__sessionId": fmt.Sprintf("s-%d-%d", size, off)}),
			)
		}
		// Larger windows that exceed budget -> streaming falls back to full read.
		steps = append(steps,
			readStep(map[string]any{"file_path": p, "offset": 1, "limit": 500, "__sessionId": "bigwin-" + fmt.Sprint(size)}),
			readStep(map[string]any{"file_path": p, "offset": 1, "limit": 100000, "__sessionId": "bigwin2-" + fmt.Sprint(size)}),
		)
	}
	runSteps(t, root, steps)

	// Verify hash equality explicitly: after streaming read, touch mtime and
	// re-read the exact same delivery key. Both Go and Blood must agree on
	// stub vs full (stub means streamed sha256 matched whole-file sha256).
	for _, size := range []int{262149, 300000} {
		p := filepath.Join(root, fmt.Sprintf("sized-%d.txt", size))
		mtimeKey := map[string]any{"file_path": p, "offset": 3, "limit": 10, "__sessionId": fmt.Sprintf("hash-check-%d", size)}
		resetBoth(t)
		checkHandle(t, nil, mtimeKey)
		// Advance mtime without modifying bytes.
		st := mustStat(t, p)
		newTime := st.ModTime().Add(2 * time.Second)
		if err := os.Chtimes(p, newTime, newTime); err != nil {
			t.Fatal(err)
		}
		res := resultTextFromJSON(t, checkHandle(t, nil, mtimeKey))
		if !strings.HasPrefix(res, "<file unchanged") {
			t.Fatalf("expected stub after mtime-only change for size %d (streaming hash mismatch?); got %.200q", size, res)
		}
		checkStats(t, nil)
	}
}

func mustStat(t *testing.T, p string) os.FileInfo {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestStreamingUTF8ChunkStraddles(t *testing.T) {
	resetBoth(t)
	root := fixtureRoot(t)

	// Craft a large file with multi-byte runes straddling 65536-byte chunk
	// boundaries and across selection cutoff, plus CRLF and trailing variants.
	for variant := 0; variant < 8; variant++ {
		var b bytes.Buffer
		// Prefix filler with exact byte length to position emoji across 65536.
		targetOff := 65536 - (variant % 5) // emoji starts at 65531..65535
		for b.Len() < targetOff {
			b.WriteByte('a')
			if b.Len()%97 == 0 {
				b.WriteByte('\n')
			}
		}
		// Trim to exact targetOff.
		prefix := b.Bytes()[:targetOff]
		tail := bytes.Repeat([]byte("🙂éßü世\nnext line of text with length\n"), 6000)
		full := append(append([]byte{}, prefix...), tail...)
		if variant%3 == 1 {
			full = append(full, []byte("trailing-no-newline-🙂")...)
		} else if variant%3 == 2 {
			full = append(full, '\n')
		}
		p := filepath.Join(root, fmt.Sprintf("straddle-%d.txt", variant))
		mustWriteBytes(t, p, full)
		for _, off := range []int{1, 500, 1500, 3000, 5500, 5900, 5990, 6000, 7000} {
			checkHandle(t, nil, map[string]any{
				"file_path": p, "offset": off, "limit": 30,
				"__sessionId": fmt.Sprintf("straddle-%d-%d", variant, off),
			})
		}
	}

	// Huge single line (> 1 MB) in a streaming-size file, plus byteCap tail validation.
	hugeLine := append(bytes.Repeat([]byte("😀abcé"), 400000), '\n') // ~2.8 MB one line
	mustWriteBytes(t, filepath.Join(root, "hugeline.bin2"), hugeLine)
	mustWriteBytes(t, filepath.Join(root, "hugeline.txt"), hugeLine)
	checkHandle(t, nil, map[string]any{"file_path": filepath.Join(root, "hugeline.txt"), "__sessionId": "huge-line-1"})
	checkHandle(t, nil, map[string]any{"file_path": filepath.Join(root, "hugeline.txt"), "line_numbers": true, "__sessionId": "huge-line-2"})
	checkHandle(t, nil, map[string]any{"file_path": filepath.Join(root, "hugeline.txt"), "force": true, "__sessionId": "huge-line-3"})

	// 5 MB realistic source file, multiple modes and pages, sequences.
	mustWriteBytes(t, filepath.Join(root, "fivemb.ts"), exactSizeContent(5*1024*1024, 3))
	five := filepath.Join(root, "fivemb.ts")
	seq := []map[string]any{
		{"file_path": five, "__sessionId": "five-s"},
		{"file_path": five, "__sessionId": "five-s"}, // diff or stub
		{"file_path": five, "offset": 500, "limit": 40, "__sessionId": "five-s"},
		{"file_path": five, "offset": 500, "limit": 40, "__sessionId": "five-s"},
		{"file_path": five, "mode": "signatures", "__sessionId": "five-sig"},
		{"file_path": five, "mode": "signatures", "__sessionId": "five-sig"},
		{"file_path": five, "mode": "aggressive", "__sessionId": "five-agg"},
		{"file_path": five, "mode": "aggressive", "__sessionId": "five-agg"},
		{"file_path": five, "line_numbers": true, "limit": 50, "__sessionId": "five-ln"},
		{"file_path": five, "line_numbers": true, "limit": 50, "__sessionId": "five-ln"},
	}
	for _, a := range seq {
		checkHandle(t, nil, a)
		checkStats(t, nil)
	}
	// Small mutation -> diff against snapshot (if snapshotted) on 5 MB file.
	fiveV2 := exactSizeContent(5*1024*1024, 4)
	mustWriteBytes(t, five, fiveV2)
	checkHandle(t, nil, map[string]any{"file_path": five, "__sessionId": "five-s"})
	checkHandle(t, nil, map[string]any{"file_path": five, "__sessionId": "five-s"})
}

func TestSnapshotLRUAndDeliveryEvictionParity(t *testing.T) {
	t.Run("snapshot-total-bytes-eviction", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		// MAX_SNAPSHOT_TOTAL_BYTES is 8 MiB; per-file cap 256 KiB.
		// Remember 40 files of ~250 KiB each (10 MB total) via full reads,
		// evicting the oldest. Then modify file 0 (evicted) and file 39 (recent).
		var steps []step
		filler := strings.Repeat("0123456789abcdef", 15000) // 240 KB line
		content := make([]string, 0, 40)
		for i := 0; i < 40; i++ {
			body := fmt.Sprintf("file %d header\n", i) + filler + "\nend of file " + fmt.Sprint(i)
			content = append(content, body)
			steps = append(steps, writeStep(fmt.Sprintf("snap-%d.txt", i), body),
				readStep(map[string]any{"file_path": fmt.Sprintf("$ROOT/snap-%d.txt", i), "__sessionId": "lru-sess"}))
		}
		// Evicted file 0 modified: no snapshot -> full text (plus budget).
		// Recent file 39 modified slightly: snapshot exists -> diff.
		content[39] = strings.Replace(content[39], "file 39 header", "file 39 CHANGED HEADER", 1)
		content[0] = strings.Replace(content[0], "file 0 header", "file 0 CHANGED HEADER", 1)
		steps = append(steps,
			writeStep("snap-0.txt", content[0]),
			writeStep("snap-39.txt", content[39]),
			readStep(map[string]any{"file_path": "$ROOT/snap-0.txt", "__sessionId": "lru-sess"}),
			readStep(map[string]any{"file_path": "$ROOT/snap-39.txt", "__sessionId": "lru-sess"}),
			step{Op: "stats"},
		)
		runSteps(t, root, steps)
	})

	t.Run("delivery-key-eviction-256", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		lines := make([]string, 600)
		for i := range lines {
			lines[i] = fmt.Sprintf("line-%03d content here", i+1)
		}
		mustWriteText(t, filepath.Join(root, "many-ranges.txt"), strings.Join(lines, "\n")+"\n")
		p := filepath.Join(root, "many-ranges.txt")
		// Deliver 256 distinct ranges, then one more evicts the oldest delivery key.
		for i := 0; i < 258; i++ {
			off := (i % 500) + 1
			// Use unique limits/offsets so each of first 257 keys is distinct.
			a := map[string]any{"file_path": p, "offset": i + 1, "limit": 1, "__sessionId": "deliv-evict"}
			checkHandle(t, nil, a)
			_ = off
		}
		// Repeat key 1 (oldest, evicted at 257th distinct key) -> must NOT stub.
		checkHandle(t, nil, map[string]any{"file_path": p, "offset": 1, "limit": 1, "__sessionId": "deliv-evict"})
		// Repeat key 258 (most recent, present) -> stubs.
		checkHandle(t, nil, map[string]any{"file_path": p, "offset": 258, "limit": 1, "__sessionId": "deliv-evict"})
		checkStats(t, nil)
	})
}

func TestSubagentContextParity(t *testing.T) {
	envCases := []struct {
		name string
		env  map[string]string
	}{
		{"force-fresh-1", map[string]string{"CAVE_TOOLS_FORCE_FRESH": "1"}},
		{"force-fresh-true", map[string]string{"CAVE_TOOLS_FORCE_FRESH": "true"}},
		{"force-fresh-TRUE", map[string]string{"CAVE_TOOLS_FORCE_FRESH": "TRUE"}},
		{"force-fresh-0", map[string]string{"CAVE_TOOLS_FORCE_FRESH": "0"}},
		{"cline", map[string]string{"CLINE_TASK_ID": "t1"}},
		{"claude-subagent", map[string]string{"CLAUDE_CODE_SUBAGENT": "1"}},
		{"anthropic-subagent", map[string]string{"ANTHROPIC_SUBAGENT": "yes"}},
		{"cursor", map[string]string{"CURSOR_TASK_ID": "c1"}},
		{"bare-task-id", map[string]string{"TASK_ID": "42"}},
		{"prefix-task-id", map[string]string{"FOO_TASK_ID": "x"}},
		{"task-id-extra-not-trigger", map[string]string{"TASK_ID_EXTRA": "x"}},
		{"lowercase-task-id-not-trigger", map[string]string{"foo_task_id": "x"}},
		{"empty-value-not-trigger", map[string]string{"CLINE_TASK_ID": ""}},
		{"unknown-subagent-like", map[string]string{"MY_SUBAGENT": "x"}},
		{"empty-env", map[string]string{}},
	}

	for i, tc := range envCases {
		t.Run(tc.name, func(t *testing.T) {
			resetBoth(t)
			root := fixtureRoot(t)
			p := filepath.Join(root, "sub.txt")
			mustWriteText(t, p, "line one\nline two\nline three\n")
			big := filepath.Join(root, "sub-big.txt")
			mustWriteBytes(t, big, exactSizeContent(300000, i))
			// Distinct client_id per case so subagent context cache never crosses cases.
			cid := fmt.Sprintf("sub-client-%s", tc.name)
			cs := map[string]any{"cwd": root, "env": tc.env, "client_id": cid}
			sessArg := "__sessionId"
			steps := []step{
				writeStep("sub.txt", "line one\nline two\nline three\n"),
				readStep(map[string]any{"file_path": p, sessArg: "sub-sess-" + tc.name, "force": false}),
				readStep(map[string]any{"file_path": p, sessArg: "sub-sess-" + tc.name, "force": false}),
			}
			// Inject ctx into the read steps and file path directly.
			for k := range steps {
				if steps[k].Op == "read" {
					steps[k].Ctx = cs
				}
			}
			runSteps(t, root, steps)

			// Multi-step sequence with context on each read step (via explicit helper).
			callSeq := func(args map[string]any) {
				checkHandle(t, cs, args)
				checkStats(t, cs)
			}
			// Small change after full read: non-subagent diffs, subagent full.
			mustWriteText(t, p, "line one CHANGED\nline two\nline three\n")
			callSeq(map[string]any{"file_path": p, "__sessionId": "sub-sess-" + tc.name})
			callSeq(map[string]any{"file_path": p, "__sessionId": "sub-sess-" + tc.name})
			// Record edit -> ShouldForceFull window.
			recordEditBoth(t, cs, p)
			callSeq(map[string]any{"file_path": p, "__sessionId": "sub-sess-" + tc.name})
			callSeq(map[string]any{"file_path": p, "__sessionId": "sub-sess-" + tc.name})
			// Streaming-eligible large file.
			callSeq(map[string]any{"file_path": big, "offset": 2, "limit": 10, "__sessionId": "sub-big-" + tc.name})
			callSeq(map[string]any{"file_path": big, "offset": 2, "limit": 10, "__sessionId": "sub-big-" + tc.name})
			// Media stub suppression in subagent context.
			png := filepath.Join(root, "sub.png")
			mustWriteBytes(t, png, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4})
			callSeq(map[string]any{"file_path": png, "__sessionId": "sub-media-" + tc.name})
			callSeq(map[string]any{"file_path": png, "__sessionId": "sub-media-" + tc.name})
		})
	}

	t.Run("subagent-client-id-cache-and-reset", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		p := filepath.Join(root, "cache-sub.txt")
		mustWriteText(t, p, "cache body\n")
		csA := map[string]any{"env": map[string]string{}, "client_id": "fixed-cache-client"}
		csB := map[string]any{"env": map[string]string{"CAVE_TOOLS_FORCE_FRESH": "1"}, "client_id": "fixed-cache-client"}
		// First call caches false for fixed-cache-client on both sides.
		checkHandle(t, csA, map[string]any{"file_path": p, "__sessionId": "cc1"})
		checkHandle(t, csA, map[string]any{"file_path": p, "__sessionId": "cc1"})
		// csB has same client_id but subagent env -> cached false wins.
		checkHandle(t, csB, map[string]any{"file_path": p, "__sessionId": "cc1"})
		// Reset clears subagent cache -> now csB detected as subagent.
		resetBoth(t)
		checkHandle(t, csB, map[string]any{"file_path": p, "__sessionId": "cc1"})
		checkHandle(t, csB, map[string]any{"file_path": p, "__sessionId": "cc1"})
		// Reverse: subagent cached first under another client id, then cleared.
		csC := map[string]any{"env": map[string]string{"CLINE_TASK_ID": "9"}, "client_id": "cache-client-2"}
		csD := map[string]any{"env": map[string]string{}, "client_id": "cache-client-2"}
		checkHandle(t, csC, map[string]any{"file_path": p, "__sessionId": "cc2"})
		checkHandle(t, csD, map[string]any{"file_path": p, "__sessionId": "cc2"})
		resetBoth(t)
		checkHandle(t, csD, map[string]any{"file_path": p, "__sessionId": "cc2"})
	})

	t.Run("subagent-snapshot-shared-with-parent-session", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		p := filepath.Join(root, "shared-snap.txt")
		mustWriteText(t, p, strings.Join(strings.Split(numberedLines("n", 50), "\n"), "\n"))
		sess := "shared-parent-sub-sess"
		ctxSub := map[string]any{"env": map[string]string{"CAVE_TOOLS_FORCE_FRESH": "1"}, "client_id": "parent-sub-A"}
		ctxMain := map[string]any{"env": map[string]string{}, "client_id": "parent-main-A"}

		// Subagent reads full -> remembers snapshot (rememberIfFull has no subagent guard).
		checkHandle(t, ctxSub, map[string]any{"file_path": p, "__sessionId": sess})
		// Modify slightly, main context reads -> diff against subagent's snapshot!
		lines := strings.Split(numberedLines("n", 50), "\n")
		lines[10] = "CHANGED BY TEN"
		mustWriteText(t, p, strings.Join(lines, "\n"))
		checkHandle(t, ctxMain, map[string]any{"file_path": p, "__sessionId": sess})
		checkStats(t, ctxMain)
		checkStats(t, ctxSub)
	})

	t.Run("client-pid-buckets", func(t *testing.T) {
		resetBoth(t)
		root := fixtureRoot(t)
		p := filepath.Join(root, "pidbucket.txt")
		mustWriteText(t, p, "pid body\n")
		csPid1 := map[string]any{"env": map[string]string{}, "client_id": "pid-c1", "client_pid": 4242}
		csPid2 := map[string]any{"env": map[string]string{}, "client_id": "pid-c2", "client_pid": 4343}
		for _, cs := range []map[string]any{csPid1, csPid2, csPid1, csPid2, nil} {
			checkHandle(t, cs, map[string]any{"file_path": p})
			checkStats(t, cs)
		}
	})
}
