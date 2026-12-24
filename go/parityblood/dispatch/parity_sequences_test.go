//go:build parityblood

package dispatchparity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seqCall(name string, argsVal any, state string, partial map[string]any, pe map[string]string) map[string]any {
	return withProcessEnv(map[string]any{
		"name":        name,
		"args":        argsVal,
		"state":       state,
		"partial":     partial,
		"variant":     "main",
		"process_env": pe,
	}, pe)
}

func runRichSequence(t *testing.T, label string, cwd string, steps []seqStep, mustContain map[int]string, normalizeSteps bool, pids []any, pe map[string]string) {
	t.Helper()
	p := newPair(t, cwd, nil)
	// Also seed initial files before creating pair? Pair already created with cwd intact (cwd not modified by newPair).
	snap0 := snapshotTree(cwd)
	statsArgs := withProcessEnv(map[string]any{
		"pids":            pids,
		"include_local":   true,
		"include_db_rows": true,
	}, pe)
	errLogArgs := withProcessEnv(map[string]any{}, pe)

	goRes := runSeqOnSide(t, p, p.goP, p.goEnv, steps, statsArgs, errLogArgs)
	if err := restoreTree(cwd, snap0); err != nil {
		t.Fatalf("restore before blood: %v", err)
	}
	bloodRes := runSeqOnSide(t, p, p.bloodP, p.bloodEnv, steps, statsArgs, errLogArgs)
	_ = restoreTree(cwd, snap0)

	for idx, sub := range mustContain {
		if idx >= len(goRes.lines) {
			t.Fatalf("mustContain index %d out of range", idx)
		}
		if !strings.Contains(goRes.lines[idx], sub) {
			t.Fatalf("non-vacuity check failed for step %d: expected %q in Go response:\n%s", idx, sub, truncStr(goRes.lines[idx], 1500))
		}
	}
	for i := range steps {
		p.compared++
		if goRes.raws[i] == bloodRes.raws[i] {
			p.rawEqual++
		}
		rawOK := goRes.raws[i] == bloodRes.raws[i]
		gCmp := goRes.lines[i]
		bCmp := bloodRes.lines[i]
		if steps[i].sortWireLines {
			gCmp = canonicalWireLinesSorted(goRes.raws[i])
			bCmp = canonicalWireLinesSorted(bloodRes.raws[i])
		}
		normOK := gCmp == bCmp
		if normOK {
			p.normEqual++
		}
		if (!normalizeSteps && !rawOK && !steps[i].sortWireLines) || !normOK {
			t.Fatalf("sequence %s step %d (%s) PARITY MISMATCH\nargs=%s\ngo raw =%s\nbloodraw=%s\ngo norm =%s\nbloodnrm=%s",
				label, i, steps[i].name, truncStr(mustJSON(steps[i].args), 2000), truncStr(goRes.raws[i], 2500), truncStr(bloodRes.raws[i], 2500), truncStr(goRes.lines[i], 2500), truncStr(bloodRes.lines[i], 2500))
		}
		if err := compareTreeSnaps(goRes.snaps[i], bloodRes.snaps[i]); err != nil {
			t.Fatalf("sequence %s step %d (%s) filesystem mismatch: %v", label, i, steps[i].name, err)
		}
	}
	if err := compareStatsLines(goRes.stats, bloodRes.stats); err != nil {
		t.Fatalf("sequence %s stats mismatch: %v\ngo  =%s\nblood=%s", label, err, truncStr(goRes.stats, 2000), truncStr(bloodRes.stats, 2000))
	}
	p.compared++
	if goRes.errLog != bloodRes.errLog {
		t.Fatalf("sequence %s error_log mismatch\ngo  =%s\nblood=%s", label, truncStr(goRes.errLog, 3000), truncStr(bloodRes.errLog, 3000))
	}
	p.compared++
	t.Logf("sequence %s PASS: %d steps compared (rawEqual total so far=%d/%d), stats+error_log exact", label, len(steps), p.rawEqual, p.compared)
}

func TestSequenceReadEditDedupAndChecksums(t *testing.T) {
	cwd := t.TempDir()
	noteBody := "alpha one\nbeta two\ngamma café\ndelta 😀\nepsilon\nzeta\n"
	_ = os.WriteFile(filepath.Join(cwd, "note.txt"), []byte(noteBody), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "crlf-bom.txt"), append([]byte{0xEF, 0xBB, 0xBF}, []byte("first\r\nsecond café\r\nthird\r\n")...), 0o600)
	_ = os.MkdirAll(filepath.Join(cwd, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(cwd, "sub", "inner.txt"), []byte("inner alpha\ninner beta\n"), 0o600)

	pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"})
	cwdShared := cwd
	pA := func(sid, cid, ns string) map[string]any {
		return map[string]any{"session_id": sid, "client_id": cid, "session_namespace": ns, "cwd": cwdShared, "env": map[string]any{}}
	}

	steps := []seqStep{
		{name: "read-1-sA", args: seqCall("cave__read", map[string]any{"file_path": "note.txt"}, "present", pA("sA", "c1", ""), pe)},
		{name: "read-2-sA-stub", args: seqCall("cave__read", map[string]any{"file_path": "note.txt"}, "present", pA("sA", "c1", ""), pe)},
		{name: "read-1-c2-fresh", args: seqCall("cave__read", map[string]any{"file_path": "note.txt"}, "present", pA("sA", "c2", ""), pe)},
		{name: "read-ns-first", args: seqCall("cave__read", map[string]any{"file_path": "note.txt"}, "present", pA("sA", "c1", "cli-shared"), pe)},
		{name: "read-ns-second-stub", args: seqCall("cave__read", map[string]any{"file_path": "note.txt"}, "present", pA("sA", "c1", "cli-shared"), pe)},
		{name: "read-line-numbers", args: seqCall("cave__read", map[string]any{"file_path": "note.txt", "line_numbers": true}, "present", pA("num", "local", ""), pe),
			extract: []tokenSpec{
				{token: "<FH>", re: `file_hash: ([0-9a-f]{16})`, group: 1, which: "text"},
			}},
		{name: "read-range-2-4-ln", args: seqCall("cave__read", map[string]any{"file_path": "note.txt", "offset": 2, "limit": 3, "line_numbers": true}, "present", pA("num", "local", ""), pe),
			extract: []tokenSpec{
				{token: "<RC23>", re: `range_checksum: ([0-9]+-[0-9]+:[0-9a-f]{8})`, group: 1, which: "text"},
				{token: "<RCHASH>", re: `range_checksum: [0-9]+-[0-9]+:([0-9a-f]{8})`, group: 1, which: "text"},
				{token: "<RS>", re: `range_checksum: ([0-9]+)-[0-9]+:`, group: 1, which: "text"},
				{token: "<RE>", re: `range_checksum: [0-9]+-([0-9]+):`, group: 1, which: "text"},
			}},
		{name: "edit-range-with-checksum", args: seqCall("cave__edit", map[string]any{
			"file_path": "note.txt", "start_line": "NUM:<RS>", "end_line": "NUM:<RE>",
			"content": "RANGED beta\ncafé gamma", "expected_range_checksum": "<RCHASH>", "expected_hash": "<FH>",
		}, "present", pA("num", "local", ""), pe)},
		{name: "read-after-range-edit", args: seqCall("cave__read", map[string]any{"file_path": "note.txt"}, "present", pA("sA", "c1", ""), pe)},
		{name: "edit-string-simple", args: seqCall("cave__edit", map[string]any{
			"file_path": "note.txt", "old_string": "alpha one", "new_string": "ALPHA UNO",
		}, "present", pA("sA", "c1", ""), pe)},
		{name: "edit-stale-hash", args: seqCall("cave__edit", map[string]any{
			"file_path": "note.txt", "old_string": "ALPHA UNO", "new_string": "again", "expected_hash": "<FH>",
		}, "present", pA("sA", "c1", ""), pe)},
		{name: "edit-stale-rc", args: seqCall("cave__edit", map[string]any{
			"file_path": "note.txt", "start_line": "NUM:<RS>", "end_line": "NUM:<RE>", "content": "stale\nrange",
			"expected_range_checksum": "<RC23>",
		}, "present", pA("sA", "c1", ""), pe)},
		{name: "edit-batch-mixed-paths", args: seqCall("cave__edit", map[string]any{
			"edits": []any{
				map[string]any{"file_path": "note.txt", "old_string": "epsilon", "new_string": "EPS"},
				map[string]any{"file_path": "sub/inner.txt", "old_string": "inner beta", "new_string": "INNER B"},
				map[string]any{"old_string": "nonexistent-old", "new_string": "x"},
				"non-record-item",
			},
		}, "present", pA("batch", "local", ""), pe)},
		{name: "edit-batch-top-default-path", args: seqCall("cave__edit", map[string]any{
			"file_path": "sub/inner.txt",
			"edits": []any{
				map[string]any{"old_string": "inner alpha", "new_string": "INNER A"},
				map[string]any{"file_path": nil, "old_string": "x", "new_string": "y"},
			},
		}, "present", pA("batch", "local", ""), pe)},
		{name: "invalidate-relative", args: seqCall("cave__invalidate", map[string]any{
			"file_paths": []any{"note.txt", "sub/inner.txt", "", nil},
		}, "present", pA("sA", "c1", ""), pe)},
		{name: "read-after-invalidate", args: seqCall("cave__read", map[string]any{"file_path": "note.txt"}, "present", pA("sA", "c1", ""), pe)},
		{name: "read-crlf-bom-ln", args: seqCall("cave__read", map[string]any{"file_path": "crlf-bom.txt", "line_numbers": true}, "present", pA("crlf", "local", ""), pe)},
		{name: "write-new-file", args: seqCall("cave__write", map[string]any{"file_path": "written.txt", "content": "héllo 😀\nline2\r\nline3\n"}, "present", pA("w", "local", ""), pe)},
		{name: "read-written", args: seqCall("cave__read", map[string]any{"file_path": "written.txt"}, "present", pA("w", "local", ""), pe)},
	}

	must := map[int]string{
		0:  "alpha one",
		1:  "session c1:sA", // dedup stub mentions namespaced session id (client "c1" + session "sA")
		2:  "alpha one",     // distinct client got full text
		7:  "Edited ",       // range edit with expected_hash + expected_range_checksum succeeded
		9:  "Edited ",       // string edit succeeded
		10: "hash",          // stale expected_hash error mentions hash
		18: "héllo 😀",       // read after write returns unicode content
	}
	runRichSequence(t, "read-edit-dedup-checksums", cwd, steps, must, false, []any{}, pe)
}

func TestSequencePatchCompressArchiveAndMedia(t *testing.T) {
	cwd := t.TempDir()
	_ = os.WriteFile(filepath.Join(cwd, "keep.txt"), []byte("keep me\nold content line\nend\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "del.txt"), []byte("delete me\n"), 0o600)
	// PNG image with signature header so read detects image/png
	pngBytes := append([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, []byte("fake-png-payload-bytes")...)
	_ = os.WriteFile(filepath.Join(cwd, "pixel.png"), pngBytes, 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "doc.pdf"), []byte("%PDF-1.4\nfake pdf content\n"), 0o600)
	// File without extension starting with PNG magic (sniff path)
	_ = os.WriteFile(filepath.Join(cwd, "sniffbin"), pngBytes, 0o600)

	pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"})
	part := map[string]any{"session_id": "media-s", "cwd": cwd, "env": map[string]any{"PATH": "<PATH>"}}

	steps := []seqStep{
		{name: "apply-patch-multi", args: seqCall("cave__apply_patch", map[string]any{
			"patchText": "*** Begin Patch\n*** Update File: keep.txt\n@@\n-old content line\n+NEW content line\n*** Add File: created/subfile.txt\n+created line 1\n+created line 2\n*** Delete File: del.txt\n*** End Patch",
		}, "present", part, pe)},
		{name: "read-patched", args: seqCall("cave__read", map[string]any{"file_path": "keep.txt"}, "present", part, pe)},
		{name: "read-created", args: seqCall("cave__read", map[string]any{"file_path": "created/subfile.txt"}, "present", part, pe)},
		{name: "read-png", args: seqCall("cave__read", map[string]any{"file_path": "pixel.png"}, "present", part, pe)},
		{name: "read-png-again-stub", args: seqCall("cave__read", map[string]any{"file_path": "pixel.png"}, "present", part, pe)},
		{name: "read-pdf", args: seqCall("cave__read", map[string]any{"file_path": "doc.pdf"}, "present", part, pe)},
		{name: "read-sniffbin", args: seqCall("cave__read", map[string]any{"file_path": "sniffbin"}, "present", part, pe)},
		{name: "bash-2000-lines", args: seqCall("cave__bash", map[string]any{"command": "seq 1 2000", "description": "many lines"}, "present", part, pe),
			extract: []tokenSpec{
				{token: "<ARCH_ID>", re: `archives/[0-9a-f]{2}/([0-9a-f]{64})\.txt`, group: 1, which: "text"},
				{token: "<ARCH_PATH>", re: `at (\/[^ \n\\]+archives\/[^ \n\\]+)`, group: 1, which: "text"},
			}},
		{name: "compress-expand-archive", args: seqCall("cave__compress", map[string]any{"action": "expand", "archive_id": "<ARCH_ID>"}, "present", part, pe)},
		{name: "read-archive-path", args: seqCall("cave__read", map[string]any{"file_path": "<ARCH_PATH>"}, "present", part, pe)},
		{name: "compress-json-structured", args: seqCall("cave__compress", map[string]any{
			"text": `[{"name":"a","value":1},{"name":"b","value":2},{"name":"c","value":3}]`, "structured": true, "tool_name": "read",
		}, "present", part, pe)},
		{name: "bash-redact-secret", args: seqCall("cave__bash", map[string]any{
			"command":     "printf 'key sk-ant-api03-ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcdefGHIJKLMNOPQRSTUVWXYZ0123456789 end\\n'",
			"description": "redact test",
		}, "present", part, pe)},
		{name: "bash-bearer-redact", args: seqCall("cave__bash", map[string]any{
			"command":     "printf 'Authorization: Bearer abcdefghijklmnopqrstuvwxyz1234567890\\n'",
			"description": "bearer redact",
		}, "present", part, pe)},
	}

	must := map[int]string{
		1: "NEW content line", // read after apply_patch shows patched content (non-vacuous)
		7: "cave: full output (2001 lines)",
		8: "2000",
	}
	// Normalize <DATA> in archive path args (wire results themselves have no dataDir except read stub/archive text).
	runRichSequence(t, "patch-media-archive", cwd, steps, must, true, []any{}, pe)
}

func TestSequenceGrepFindLsOnRichTree(t *testing.T) {
	cwd := t.TempDir()
	_ = os.MkdirAll(filepath.Join(cwd, "src", "deep"), 0o755)
	_ = os.MkdirAll(filepath.Join(cwd, "node_modules"), 0o755)
	_ = os.WriteFile(filepath.Join(cwd, ".gitignore"), []byte("ignored.log\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "ignored.log"), []byte("needle ignored\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "src", "a.txt"), []byte("needle one\nplain\ncafé needle\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "src", "b.md"), []byte("Needle two\r\nother\r\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "src", "deep", "c.txt"), []byte("needle deep 😀\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "café-😀.txt"), []byte("needle unicode\n"), 0o600)
	_ = os.WriteFile(filepath.Join(cwd, "badutf8.txt"), []byte{'n', 'e', 'e', 'd', 'l', 'e', ' ', 0xff, 0xfe, '\n'}, 0o600)
	_ = os.WriteFile(filepath.Join(cwd, ".dotfile"), []byte("needle hidden\n"), 0o600)

	pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"})
	part := map[string]any{"session_id": "g", "cwd": cwd, "env": map[string]any{"PATH": "<PATH>"}}

	var steps []seqStep
	grepCases := []struct {
		a      map[string]any
		isDirS bool
	}{
		{map[string]any{"pattern": "needle"}, true},
		{map[string]any{"pattern": "needle", "ignoreCase": true}, true},
		{map[string]any{"pattern": "needle", "literal": true, "context": 1}, true},
		{map[string]any{"pattern": "needle", "glob": "*.txt"}, true},
		{map[string]any{"pattern": "needle", "path": "src"}, true},
		{map[string]any{"pattern": "needle", "path": "."}, true},
		{map[string]any{"pattern": "NEEDLE", "path": "src/deep", "ignoreCase": true}, true},
		{map[string]any{"pattern": "é", "literal": true}, true},
		{map[string]any{"pattern": "needle", "limit": 50}, true},                      // limit above total -> complete match set
		{map[string]any{"pattern": "needle", "path": "src/a.txt"}, false},             // single file: strict raw line order
		{map[string]any{"pattern": "needle", "path": "src/a.txt", "limit": 1}, false}, // single-file limit deterministic
		{map[string]any{"pattern": "é", "path": "src/a.txt", "literal": true, "context": 1}, false},
	}
	for _, gc := range grepCases {
		steps = append(steps, seqStep{args: seqCall("cave__grep", gc.a, "present", part, pe), sortWireLines: gc.isDirS})
	}
	findCases := []map[string]any{
		{"pattern": "*.txt"},
		{"pattern": "*.txt", "path": "src"},
		{"pattern": "*.md", "limit": 10},
		{"pattern": "*", "hidden": true, "limit": 30},
	}
	for _, a := range findCases {
		steps = append(steps, seqStep{args: seqCall("cave__find", a, "present", part, pe)})
	}
	lsCases := []map[string]any{
		{"path": "."},
		{"path": "src"},
		{"path": ".", "limit": 3, "offset": 2},
		{"path": filepath.Join(cwd, "src")},
	}
	for _, a := range lsCases {
		steps = append(steps, seqStep{args: seqCall("cave__ls", a, "present", part, pe)})
	}

	runRichSequence(t, "grep-find-ls-rich-tree", cwd, steps, nil, false, []any{}, pe)
}
