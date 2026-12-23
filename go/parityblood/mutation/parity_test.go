//go:build parityblood

package mutationparity

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func randomPieces(rng *rand.Rand, max int) string {
	pieces := []string{"", "x", "hi", "\ufeff", "\ufeffx", "\ufeff\ufeffy", "é", "🔥", "\u0085", "\u00a0", " "}
	n := rng.Intn(max + 1)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(pieces[rng.Intn(len(pieces))])
	}
	return b.String()
}

func randomDiffText(rng *rand.Rand) string {
	lines := []string{"", "a", "b", "c", "x", "y", "line", "é", "🔥", "  ", "longer line here"}
	n := rng.Intn(15)
	parts := make([]string, 0, n)
	for i := 0; i < n; i++ {
		parts = append(parts, lines[rng.Intn(len(lines))])
	}
	out := strings.Join(parts, "\n")
	if rng.Intn(4) == 0 {
		out += "\n"
	}
	return out
}

func mutateText(rng *rand.Rand, base string) string {
	lines := strings.Split(base, "\n")
	switch rng.Intn(3) {
	case 0:
		if len(lines) == 0 {
			return base
		}
		idx := rng.Intn(len(lines))
		lines[idx] = lines[idx] + " changed"
	case 1:
		idx := rng.Intn(len(lines) + 1)
		lines = append(lines[:idx], append([]string{"inserted"}, lines[idx:]...)...)
	default:
		if len(lines) > 1 {
			idx := rng.Intn(len(lines))
			lines = append(lines[:idx], lines[idx+1:]...)
		}
	}
	return strings.Join(lines, "\n")
}

func TestPureHelpersSeededRandom(t *testing.T) {
	p := startProbe(t)
	rng := rand.New(rand.NewSource(20261223))

	const joinCount = 2500
	for i := 0; i < joinCount; i++ {
		text := randomPieces(rng, 4)
		bom := rng.Intn(2) == 0
		want := runtime.JoinBom(text, bom)
		raw, err := p.call(t, "join_bom", map[string]any{"text": text, "bom": bom})
		if err != nil {
			t.Fatalf("join_bom[%d] probe error: %v", i, err)
		}
		if got := mustString(t, raw); got != want {
			t.Fatalf("join_bom[%d] text=%q bom=%v: got %q want %q", i, text, bom, got, want)
		}
	}

	const sameCount = 2500
	for i := 0; i < sameCount; i++ {
		n := rng.Intn(48)
		left := make([]byte, n)
		right := make([]byte, n)
		for j := range left {
			left[j] = byte(rng.Intn(256))
		}
		copy(right, left)
		if n > 0 && rng.Intn(3) == 0 {
			right[rng.Intn(n)] ^= byte(1 + rng.Intn(255))
		}
		if rng.Intn(10) == 0 {
			right = append(right, byte(rng.Intn(256)))
		}
		want := runtime.SameBytes(left, right)
		raw, err := p.call(t, "same_bytes", map[string]any{
			"left_hex":  hex.EncodeToString(left),
			"right_hex": hex.EncodeToString(right),
		})
		if err != nil {
			t.Fatalf("same_bytes[%d] probe error: %v", i, err)
		}
		if got := mustBool(t, raw); got != want {
			t.Fatalf("same_bytes[%d] got %v want %v", i, got, want)
		}
	}

	const decodeCount = 2500
	for i := 0; i < decodeCount; i++ {
		var content []byte
		if rng.Intn(3) == 0 {
			content = append(content, 0xef, 0xbb, 0xbf)
		}
		switch rng.Intn(4) {
		case 0:
			content = append(content, randomPieces(rng, 3)...)
		case 1:
			n := rng.Intn(12)
			for j := 0; j < n; j++ {
				content = append(content, byte(rng.Intn(256)))
			}
		default:
			chunks := [][]byte{[]byte("ok"), []byte("é"), []byte("🔥"), {0x00}, {0xff}, {0xc0, 0x80}, {0xed, 0xa0, 0x80}, {0xf4, 0x90, 0x80, 0x80}, {0xe2, 0x82}}
			n := rng.Intn(4)
			for j := 0; j < n; j++ {
				content = append(content, chunks[rng.Intn(len(chunks))]...)
			}
		}
		wantText, wantBom, wantErr := runtime.DecodeUtf8PreserveBom(content)
		raw, err := p.call(t, "decode_utf8_preserve_bom", map[string]any{"content_hex": hex.EncodeToString(content)})
		compareErr(t, "decode_utf8_preserve_bom", wantErr, raw, err)
		if wantErr == nil {
			var got struct {
				Text string `json:"text"`
				Bom  bool   `json:"bom"`
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("decode object: %v %s", err, raw)
			}
			if got.Text != wantText || got.Bom != wantBom {
				t.Fatalf("decode[%d] input=%x got (%q,%v) want (%q,%v)", i, content, got.Text, got.Bom, wantText, wantBom)
			}
		}
	}

	const diffCount = 2500
	for i := 0; i < diffCount; i++ {
		oldText := randomDiffText(rng)
		newText := randomDiffText(rng)
		if rng.Intn(2) == 0 {
			newText = mutateText(rng, oldText)
		}
		if rng.Intn(15) == 0 {
			newText = oldText
		}
		want := compression.UnifiedDiff(oldText, newText)
		raw, err := p.call(t, "unified_diff", map[string]any{"old_text": oldText, "new_text": newText})
		if err != nil {
			t.Fatalf("unified_diff[%d] probe error: %v", i, err)
		}
		if want == nil {
			if string(raw) != "null" {
				t.Fatalf("unified_diff[%d] old=%q new=%q: Go nil, Blood %s", i, oldText, newText, raw)
			}
			continue
		}
		if string(raw) == "null" {
			t.Fatalf("unified_diff[%d] old=%q new=%q: Go %q, Blood nil", i, oldText, newText, *want)
		}
		if got := mustString(t, raw); got != *want {
			t.Fatalf("unified_diff[%d] old=%q new=%q\ngot:  %q\nwant: %q", i, oldText, newText, got, *want)
		}
	}
	t.Logf("seeded random cases: join=%d same=%d decode=%d diff=%d", joinCount, sameCount, decodeCount, diffCount)
}

func compareDiffBoth(t *testing.T, p *probeProc, label, oldText, newText string) {
	t.Helper()
	want := compression.UnifiedDiff(oldText, newText)
	raw, err := p.call(t, "unified_diff", map[string]any{"old_text": oldText, "new_text": newText})
	if err != nil {
		t.Fatalf("%s: probe error %v", label, err)
	}
	if want == nil {
		if string(raw) != "null" {
			t.Fatalf("%s: Go nil, Blood %s", label, raw)
		}
		return
	}
	if string(raw) == "null" {
		t.Fatalf("%s: Go %q, Blood nil", label, *want)
	}
	if got := mustString(t, raw); got != *want {
		t.Fatalf("%s: mismatch\ngot:  %q\nwant: %q", label, got, *want)
	}
}

func TestUnifiedDiffLargeParity(t *testing.T) {
	p := startProbe(t)
	line := "0123456789abcdef0123456789\n"
	base := strings.Repeat(line, 200000)
	if len(base) < 5_000_000 {
		t.Fatalf("base len %d", len(base))
	}
	compareDiffBoth(t, p, "5MB equal", base, base)

	const linesCount = 200000
	lines := make([]string, 0, linesCount)
	for i := 0; i < linesCount; i++ {
		lines = append(lines, "0123456789abcdef0123456789")
	}
	oldText := strings.Join(lines, "\n") + "\n"
	lines[100000] = "CHANGED MIDDLE LINE"
	newText := strings.Join(lines, "\n") + "\n"
	compareDiffBoth(t, p, "5MB single change", oldText, newText)

	// All lines changed with a middle too large for the LCS budget.
	bigA := make([]string, 2200)
	bigB := make([]string, 2200)
	for i := range bigA {
		bigA[i] = "a" + strings.Repeat("x", 2400)
		bigB[i] = "b" + strings.Repeat("y", 2400)
	}
	compareDiffBoth(t, p, "5MB changed cap", strings.Join(bigA, "\n"), strings.Join(bigB, "\n"))
}

type statsJSON struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

func checkSnapshotStats(t *testing.T, p *probeProc, label string) {
	t.Helper()
	goFiles, goBytes := compression.GetSnapshotStats()
	raw, err := p.call(t, "get_snapshot_stats", map[string]any{})
	if err != nil {
		t.Fatalf("%s stats probe: %v", label, err)
	}
	var st statsJSON
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("%s stats decode: %v", label, err)
	}
	if int64(goFiles) != st.Files || goBytes != st.Bytes {
		t.Fatalf("%s stats: Go (%d,%d) Blood (%d,%d)", label, goFiles, goBytes, st.Files, st.Bytes)
	}
}

func checkSnapshot(t *testing.T, p *probeProc, label, session, file string) {
	t.Helper()
	want := compression.GetSnapshot(session, file)
	raw, err := p.call(t, "get_snapshot", map[string]any{"session_id": session, "file_path": file})
	if err != nil {
		t.Fatalf("%s get probe: %v", label, err)
	}
	got := mustSnapshot(t, raw)
	if want == nil || got == nil {
		if (want == nil) != (got == nil) {
			t.Fatalf("%s get: Go %+v Blood %+v", label, want, got)
		}
		return
	}
	if got.Hash != want.Hash || got.Content != want.Content || got.Bytes != want.Bytes {
		t.Fatalf("%s get mismatch: Go %+v Blood %+v", label, *want, *got)
	}
}

func rememberBoth(t *testing.T, p *probeProc, label, session, file, hash, content string) {
	t.Helper()
	compression.RememberSnapshot(session, file, hash, content)
	if _, err := p.call(t, "remember_snapshot", map[string]any{
		"session_id": session,
		"file_path":  file,
		"hash":       hash,
		"content":    content,
	}); err != nil {
		t.Fatalf("%s remember probe: %v", label, err)
	}
}

func TestSnapshotsParity(t *testing.T) {
	p := startProbe(t)
	compression.ResetSnapshots()
	if _, err := p.call(t, "reset_snapshots", map[string]any{}); err != nil {
		t.Fatalf("reset probe: %v", err)
	}
	checkSnapshotStats(t, p, "empty")

	chunk := strings.Repeat("y", 204800)
	const count = 46
	for i := 0; i < count; i++ {
		rememberBoth(t, p, "cap", "cap", "/f"+strconv.Itoa(i), "h"+strconv.Itoa(i), chunk)
	}
	checkSnapshotStats(t, p, "cap")
	files, bytes := compression.GetSnapshotStats()
	if files != 40 || bytes != 8_192_000 {
		t.Fatalf("cap stats = (%d,%d), want (40,8192000)", files, bytes)
	}
	checkSnapshot(t, p, "oldest", "cap", "/f0")
	checkSnapshot(t, p, "newest", "cap", "/f45")
	rememberBoth(t, p, "huge", "cap", "/huge", "h", strings.Repeat("z", compression.MaxSnapshotFileBytes+1))
	checkSnapshot(t, p, "huge", "cap", "/huge")

	compression.ResetSnapshots()
	if _, err := p.call(t, "reset_snapshots", map[string]any{}); err != nil {
		t.Fatalf("reset probe2: %v", err)
	}
	checkSnapshotStats(t, p, "after reset")
	for i := 0; i < 40; i++ {
		rememberBoth(t, p, "lru", "s", "/f"+strconv.Itoa(i), "h", chunk)
	}
	checkSnapshot(t, p, "touch oldest", "s", "/f0")
	rememberBoth(t, p, "lru evict", "s", "/new", "n", chunk)
	checkSnapshotStats(t, p, "lru full")
	checkSnapshot(t, p, "lru kept", "s", "/f0")
	checkSnapshot(t, p, "lru evicted", "s", "/f1")
	rememberBoth(t, p, "simple", "s", "/p", "H", "hello")
	checkSnapshot(t, p, "simple get", "s", "/p")
	checkSnapshot(t, p, "missing", "s", "/nope")
	checkSnapshotStats(t, p, "final")
}

type regCase struct {
	name    string
	prepare func(t *testing.T, base, shared, cfg string)
	calls   func(base, shared string) []string
}

func runRegistryPair(t *testing.T, p *probeProc, tc regCase) {
	t.Helper()
	base := t.TempDir()
	shared := filepath.Join(base, "shared")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	goCfg := filepath.Join(base, "go-config")
	bloodCfg := filepath.Join(base, "blood-config")
	tc.prepare(t, base, shared, goCfg)
	tc.prepare(t, base, shared, bloodCfg)
	same := tc.calls(base, shared)
	sharedBefore := snapshotTree(t, shared)

	goEnv := map[string]string{"CLAUDE_CONFIG_DIR": goCfg, "HOME": base}
	gctx := goCtx(base, goEnv)
	for _, file := range same {
		runtime.RegisterReadPathCompat(gctx, file)
	}
	bloodEnv := map[string]string{"CLAUDE_CONFIG_DIR": bloodCfg, "HOME": base}
	for _, file := range same {
		if _, err := p.call(t, "register_read_path_compat", map[string]any{
			"ctx":       ctxArg(base, bloodEnv),
			"file_path": file,
		}); err != nil {
			t.Fatalf("%s: probe register %q: %v", tc.name, file, err)
		}
	}
	sharedAfter := snapshotTree(t, shared)
	if !reflect.DeepEqual(sharedBefore, sharedAfter) {
		t.Fatalf("%s: shared target tree changed\nbefore: %#v\nafter:  %#v", tc.name, sharedBefore, sharedAfter)
	}
	goTree := snapshotTree(t, goCfg)
	bloodTree := snapshotTree(t, bloodCfg)
	if !reflect.DeepEqual(goTree, bloodTree) {
		t.Fatalf("%s: registry trees differ\nGo:    %#v\nBlood: %#v", tc.name, goTree, bloodTree)
	}
}

func writeCfg(t *testing.T, path string, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestReadRegistryParity(t *testing.T) {
	p := startProbe(t)
	cases := []regCase{
		{
			name: "fresh once repeated",
			prepare: func(t *testing.T, base, shared, cfg string) {
				if err := os.MkdirAll(cfg, 0o755); err != nil {
					t.Fatal(err)
				}
			},
			calls: func(base, shared string) []string {
				f := filepath.Join(shared, "target.txt")
				return []string{f, f}
			},
		},
		{
			name: "invalid paths",
			prepare: func(t *testing.T, base, shared, cfg string) {
				if err := os.MkdirAll(cfg, 0o755); err != nil {
					t.Fatal(err)
				}
			},
			calls: func(base, shared string) []string {
				root := filepath.Join(shared, "files")
				return []string{
					root + "/safe\n" + root + "/injected",
					root + "/safe\rx",
					root + "/safe\x00x",
					"relative/path.txt",
					"",
					" " + root + "/padded ",
					"/" + strings.Repeat("a", 4096),
				}
			},
		},
		{
			name: "preserve existing no trailing lf",
			prepare: func(t *testing.T, base, shared, cfg string) {
				legacyA := filepath.Join(shared, "legacy-a.txt")
				legacyB := filepath.Join(shared, "legacy-b.txt")
				writeCfg(t, filepath.Join(cfg, "cave-tools", "read-registry.txt"), legacyA+"\n"+legacyB, 0o600)
				if err := os.Chmod(filepath.Join(cfg, "cave-tools"), 0o700); err != nil {
					t.Fatal(err)
				}
			},
			calls: func(base, shared string) []string {
				return []string{filepath.Join(shared, "new-file.txt")}
			},
		},
		{
			name: "seed tightens modes no duplicate",
			prepare: func(t *testing.T, base, shared, cfg string) {
				known := filepath.Join(shared, "already-known.txt")
				writeCfg(t, filepath.Join(cfg, "cave-tools", "read-registry.txt"), known+"\n", 0o644)
				if err := os.Chmod(filepath.Join(cfg, "cave-tools"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			calls: func(base, shared string) []string {
				return []string{filepath.Join(shared, "already-known.txt")}
			},
		},
		{
			name: "seed keeps js whitespace trim behaviour",
			prepare: func(t *testing.T, base, shared, cfg string) {
				a := filepath.Join(shared, "a.ts")
				b := filepath.Join(shared, "b.ts")
				c := filepath.Join(shared, "c.ts")
				body := "\ufeff" + a + "\n" + b + "\u0085\n\u00a0" + c + "\u00a0\n"
				writeCfg(t, filepath.Join(cfg, "cave-tools", "read-registry.txt"), body, 0o600)
			},
			calls: func(base, shared string) []string {
				return []string{filepath.Join(shared, "d.ts")}
			},
		},
		{
			name: "symlinked dir not traversed",
			prepare: func(t *testing.T, base, shared, cfg string) {
				realDir := filepath.Join(shared, "real-cave-tools")
				if err := os.MkdirAll(realDir, 0o755); err != nil {
					t.Fatal(err)
				}
				known := filepath.Join(shared, "known-in-symlink-dir.txt")
				writeCfg(t, filepath.Join(realDir, "read-registry.txt"), known+"\n", 0o644)
				if err := os.MkdirAll(cfg, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(realDir, filepath.Join(cfg, "cave-tools")); err != nil {
					t.Fatal(err)
				}
			},
			calls: func(base, shared string) []string {
				return []string{filepath.Join(shared, "known-in-symlink-dir.txt")}
			},
		},
		{
			name: "symlinked registry file refused",
			prepare: func(t *testing.T, base, shared, cfg string) {
				sentinel := filepath.Join(shared, "sentinel.txt")
				if err := os.WriteFile(sentinel, []byte("SENTINEL\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(sentinel, 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(cfg, "cave-tools"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(sentinel, filepath.Join(cfg, "cave-tools", "read-registry.txt")); err != nil {
					t.Fatal(err)
				}
			},
			calls: func(base, shared string) []string {
				return []string{filepath.Join(shared, "must-not-leak.txt")}
			},
		},
		{
			name: "seed bounded at 1MiB",
			prepare: func(t *testing.T, base, shared, cfg string) {
				known := filepath.Join(shared, "known-before-cap.txt")
				body := known + "\n" + strings.Repeat("p", 1_048_576+4096)
				writeCfg(t, filepath.Join(cfg, "cave-tools", "read-registry.txt"), body, 0o600)
			},
			calls: func(base, shared string) []string {
				return []string{filepath.Join(shared, "known-before-cap.txt")}
			},
		},
		{
			name: "io blocker swallowed",
			prepare: func(t *testing.T, base, shared, cfg string) {
				if err := os.MkdirAll(cfg, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(cfg, "cave-tools"), []byte("not a directory\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			calls: func(base, shared string) []string {
				return []string{filepath.Join(shared, "still-readable.txt")}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runRegistryPair(t, p, tc)
		})
	}
}

func mergeArgs(base, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func resetDir(t *testing.T, root string) {
	t.Helper()
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writePlain(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestFileMutationParity(t *testing.T) {
	p := startProbe(t)
	root := filepath.Join(t.TempDir(), "root")

	runPair := func(name string, prepare func(root string), target func(root string) string, inspect func(root string) string,
		goOp func(ctx context.Context, path string) (runtime.MutationTarget, error), probeFn string, extra map[string]any) {
		t.Helper()
		resetDir(t, root)
		prepare(root)
		beforePath := inspect(root)
		ino0Go, ex0Go := inodeOf(t, beforePath)
		got, gerr := goOp(goCtx(root, nil), target(root))
		goTree := snapshotTree(t, root)
		ino1Go, ex1Go := inodeOf(t, beforePath)

		resetDir(t, root)
		prepare(root)
		ino0Blood, ex0Blood := inodeOf(t, inspect(root))
		args := mergeArgs(map[string]any{
			"ctx":       ctxArg(root, nil),
			"file_path": target(root),
		}, extra)
		raw, perr := p.call(t, probeFn, args)
		bloodTree := snapshotTree(t, root)
		ino1Blood, ex1Blood := inodeOf(t, inspect(root))

		compareErr(t, name, gerr, raw, perr)
		if gerr == nil {
			pt := mustTarget(t, raw)
			if pt.Canonical != got.Canonical || pt.Existed != got.Existed {
				t.Fatalf("%s: target mismatch Go %+v Blood %+v", name, got, pt)
			}
		}
		if !reflect.DeepEqual(goTree, bloodTree) {
			t.Fatalf("%s: trees differ\nGo:    %#v\nBlood: %#v", name, goTree, bloodTree)
		}
		if ex0Go != ex0Blood || ex1Go != ex1Blood || (ino0Go == ino1Go) != (ino0Blood == ino1Blood) {
			t.Fatalf("%s: inode/existence mismatch Go (ex %v->%v ino %d->%d) Blood (ex %v->%v ino %d->%d)",
				name, ex0Go, ex1Go, ino0Go, ino1Go, ex0Blood, ex1Blood, ino0Blood, ino1Blood)
		}
	}
	targetPath := func(root string) string { return filepath.Join(root, "target.txt") }
	empty := func(root string) {}

	runPair("write bom new", empty, targetPath, targetPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteTextPreservingBom(ctx, path, "\ufeffhello")
		}, "write_text_preserving_bom", map[string]any{"content": "\ufeffhello"})

	runPair("write bom preserves existing bom and mode", func(root string) {
		writePlain(t, targetPath(root), "\ufeffold\n", 0o640)
	}, targetPath, targetPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteTextPreservingBom(ctx, path, "new\n")
		}, "write_text_preserving_bom", map[string]any{"content": "new\n"})

	runPair("write bom adds bom on existing plain", func(root string) {
		writePlain(t, targetPath(root), "plain\n", 0o644)
	}, targetPath, targetPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteTextPreservingBom(ctx, path, "\ufeffwithbom")
		}, "write_text_preserving_bom", map[string]any{"content": "\ufeffwithbom"})

	runPair("write bom existing empty file exists", func(root string) {
		writePlain(t, targetPath(root), "", 0o600)
	}, targetPath, targetPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteTextPreservingBom(ctx, path, "x")
		}, "write_text_preserving_bom", map[string]any{"content": "x"})

	nestedPath := func(root string) string { return filepath.Join(root, "newdir", "sub", "file.txt") }
	runPair("write bom creates parents", empty, nestedPath, nestedPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteTextPreservingBom(ctx, path, "\ufeffnested")
		}, "write_text_preserving_bom", map[string]any{"content": "\ufeffnested"})

	dirPath := func(root string) string { return filepath.Join(root, "adir") }
	runPair("write bom directory error", func(root string) {
		if err := os.MkdirAll(dirPath(root), 0o755); err != nil {
			t.Fatal(err)
		}
	}, dirPath, dirPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteTextPreservingBom(ctx, path, "x")
		}, "write_text_preserving_bom", map[string]any{"content": "x"})

	runPair("write if unchanged stale", func(root string) {
		writePlain(t, targetPath(root), "actual\n", 0o644)
	}, targetPath, targetPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteIfUnchanged(ctx, path, []byte("stale\n"), "overwrite\n")
		}, "write_if_unchanged", map[string]any{"expected_hex": hex.EncodeToString([]byte("stale\n")), "content": "overwrite\n"})

	runPair("write if unchanged matching preserves inode", func(root string) {
		writePlain(t, targetPath(root), "before\n", 0o640)
	}, targetPath, targetPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteIfUnchanged(ctx, path, []byte("before\n"), "after\n")
		}, "write_if_unchanged", map[string]any{"expected_hex": hex.EncodeToString([]byte("before\n")), "content": "after\n"})

	runPair("write if unchanged missing", empty, targetPath, targetPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteIfUnchanged(ctx, path, []byte("x"), "y")
		}, "write_if_unchanged", map[string]any{"expected_hex": hex.EncodeToString([]byte("x")), "content": "y"})

	runPair("write if unchanged directory", func(root string) {
		if err := os.MkdirAll(dirPath(root), 0o755); err != nil {
			t.Fatal(err)
		}
	}, dirPath, dirPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteIfUnchanged(ctx, path, []byte("x"), "y")
		}, "write_if_unchanged", map[string]any{"expected_hex": hex.EncodeToString([]byte("x")), "content": "y"})

	runPair("locked write creates nested", empty, nestedPath, nestedPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.LockedWrite(ctx, path, "data")
		}, "locked_write", map[string]any{"content": "data"})

	runPair("locked write overwrites preserves mode inode", func(root string) {
		writePlain(t, targetPath(root), "old", 0o600)
	}, targetPath, targetPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.LockedWrite(ctx, path, "new")
		}, "locked_write", map[string]any{"content": "new"})

	runPair("locked write directory error", func(root string) {
		if err := os.MkdirAll(dirPath(root), 0o755); err != nil {
			t.Fatal(err)
		}
	}, dirPath, dirPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.LockedWrite(ctx, path, "x")
		}, "locked_write", map[string]any{"content": "x"})

	aliasPath := func(root string) string { return filepath.Join(root, "alias-link.txt") }
	runPair("write bom through symlink alias", func(root string) {
		writePlain(t, targetPath(root), "alias-initial\n", 0o640)
		if err := os.Symlink(targetPath(root), aliasPath(root)); err != nil {
			t.Fatal(err)
		}
	}, aliasPath, targetPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteTextPreservingBom(ctx, path, "\ufeffvia-alias")
		}, "write_text_preserving_bom", map[string]any{"content": "\ufeffvia-alias"})

	runPair("write if unchanged through symlink alias", func(root string) {
		writePlain(t, targetPath(root), "actual\n", 0o644)
		if err := os.Symlink(targetPath(root), aliasPath(root)); err != nil {
			t.Fatal(err)
		}
	}, aliasPath, targetPath,
		func(ctx context.Context, path string) (runtime.MutationTarget, error) {
			return runtime.WriteIfUnchanged(ctx, path, []byte("actual\n"), "via-alias\n")
		}, "write_if_unchanged", map[string]any{"expected_hex": hex.EncodeToString([]byte("actual\n")), "content": "via-alias\n"})

	// WithFileLocks value and nested reentry error parity.
	resetDir(t, root)
	writePlain(t, targetPath(root), "x", 0o644)
	gctx := goCtx(root, nil)
	goVal, goErr := runtime.WithFileLocks(gctx, []string{targetPath(root)}, func(inner context.Context) (string, error) {
		tgt, err := runtime.LockedWrite(inner, targetPath(root), "y")
		return tgt.Canonical, err
	})
	raw, perr := p.call(t, "with_file_locks_value", map[string]any{
		"ctx":       ctxArg(root, nil),
		"file_path": targetPath(root),
		"content":   "y",
	})
	compareErr(t, "with_file_locks_value", goErr, raw, perr)
	if goErr == nil {
		if got := mustString(t, raw); got != goVal {
			t.Fatalf("with_file_locks_value: Go %q Blood %q", goVal, got)
		}
	}
	if body, err := os.ReadFile(targetPath(root)); err != nil || string(body) != "y" {
		t.Fatalf("with_file_locks_value file = %q %v", body, err)
	}
	if q := runtime.FileLockQueueSize(); q != 0 {
		t.Fatalf("FileLockQueueSize = %d", q)
	}

	resetDir(t, root)
	outer := filepath.Join(root, "outer.txt")
	inner := filepath.Join(root, "inner.txt")
	writePlain(t, outer, "outer\n", 0o644)
	writePlain(t, inner, "inner\n", 0o644)
	_, goReentryErr := runtime.WithFileLocks(gctx, []string{outer}, func(innerCtx context.Context) (struct{}, error) {
		_, err := runtime.LockedWrite(innerCtx, inner, "x")
		return struct{}{}, err
	})
	raw, perr = p.call(t, "with_file_locks_reentry", map[string]any{
		"ctx":        ctxArg(root, nil),
		"outer_path": outer,
		"inner_path": inner,
	})
	compareErr(t, "with_file_locks_reentry", goReentryErr, raw, perr)
	if goReentryErr == nil {
		t.Fatal("Go nested incremental with_file_locks unexpectedly succeeded")
	}
	if body, _ := os.ReadFile(inner); string(body) != "inner\n" {
		t.Fatalf("inner changed to %q", body)
	}
	if q := runtime.FileLockQueueSize(); q != 0 {
		t.Fatalf("FileLockQueueSize after reentry = %d", q)
	}
}

func TestFileMutationSameFilesBothDirections(t *testing.T) {
	p := startProbe(t)
	root := t.TempDir()
	path := filepath.Join(root, "interop.txt")
	emptyEnv := map[string]string{}
	gctx := goCtx(root, emptyEnv)

	// Blood writes BOM file; Go reads it and chains writes back.
	raw, perr := p.call(t, "write_text_preserving_bom", map[string]any{
		"ctx":       ctxArg(root, emptyEnv),
		"file_path": path,
		"content":   "\ufeffblood-first",
	})
	if perr != nil {
		t.Fatalf("blood write: %v", perr)
	}
	pt := mustTarget(t, raw)
	if pt.Canonical != path || pt.Existed {
		t.Fatalf("blood first target %+v", pt)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, []byte("\ufeffblood-first")) {
		t.Fatalf("after blood write: % x", body)
	}
	text, bom, err := runtime.DecodeUtf8PreserveBom(body)
	if err != nil || !bom || text != "blood-first" {
		t.Fatalf("Go decode blood file = (%q,%v,%v)", text, bom, err)
	}

	gt, err := runtime.WriteIfUnchanged(gctx, path, body, "go-changed")
	if err != nil {
		t.Fatalf("Go WriteIfUnchanged on Blood file: %v", err)
	}
	if gt.Canonical != path || !gt.Existed {
		t.Fatalf("Go target %+v", gt)
	}
	body, _ = os.ReadFile(path)
	if string(body) != "go-changed" {
		t.Fatalf("after Go write: %q", body)
	}

	raw, perr = p.call(t, "write_if_unchanged", map[string]any{
		"ctx":          ctxArg(root, emptyEnv),
		"file_path":    path,
		"expected_hex": hex.EncodeToString([]byte("go-changed")),
		"content":      "blood-changed",
	})
	if perr != nil {
		t.Fatalf("blood write_if_unchanged on Go file: %v", perr)
	}
	pt = mustTarget(t, raw)
	if pt.Canonical != path || !pt.Existed {
		t.Fatalf("blood second target %+v", pt)
	}
	body, _ = os.ReadFile(path)
	if string(body) != "blood-changed" {
		t.Fatalf("after blood second write: %q", body)
	}

	// Go adds a BOM; Blood preserves it.
	if _, err := runtime.WriteTextPreservingBom(gctx, path, "\ufeffgo-bom"); err != nil {
		t.Fatalf("Go WriteTextPreservingBom: %v", err)
	}
	body, _ = os.ReadFile(path)
	if string(body) != "\ufeffgo-bom" {
		t.Fatalf("after Go BOM write: %q", body)
	}
	raw, perr = p.call(t, "write_text_preserving_bom", map[string]any{
		"ctx":       ctxArg(root, emptyEnv),
		"file_path": path,
		"content":   "blood-bom",
	})
	if perr != nil {
		t.Fatalf("blood write_text_preserving_bom preserve: %v", perr)
	}
	body, _ = os.ReadFile(path)
	if string(body) != "\ufeffblood-bom" {
		t.Fatalf("after Blood preserving write: %q", body)
	}
	text, bom, err = runtime.DecodeUtf8PreserveBom(body)
	if err != nil || !bom || text != "blood-bom" {
		t.Fatalf("Go decode after Blood preserve = (%q,%v,%v)", text, bom, err)
	}

	// Go LockedWrite creates nested parents; Blood WriteIfUnchanged continues on it.
	nested := filepath.Join(root, "nested", "deep", "file.txt")
	if _, err := runtime.LockedWrite(gctx, nested, "from-go"); err != nil {
		t.Fatalf("Go LockedWrite nested: %v", err)
	}
	raw, perr = p.call(t, "write_if_unchanged", map[string]any{
		"ctx":          ctxArg(root, emptyEnv),
		"file_path":    nested,
		"expected_hex": hex.EncodeToString([]byte("from-go")),
		"content":      "from-blood",
	})
	if perr != nil {
		t.Fatalf("blood continue nested: %v", perr)
	}
	if body, _ := os.ReadFile(nested); string(body) != "from-blood" {
		t.Fatalf("nested body %q", body)
	}
	if q := runtime.FileLockQueueSize(); q != 0 {
		t.Fatalf("queue size %d", q)
	}
}
