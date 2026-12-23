//go:build parityblood

package statsparity

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

func TestFileCacheExplicitFieldsParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	compression.ResetCache(ctx)
	compression.ResetStats(ctx)

	dir := t.TempDir()
	sample := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(sample, []byte("abcdefghij"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(sample)
	if err != nil {
		t.Fatal(err)
	}
	mtimeMs := float64(info.ModTime().UnixNano()) / 1e6
	missing := filepath.Join(dir, "missing.txt")
	sum := compression.HashContent([]byte("abcdefghij"))

	emitted100 := 100

	steps := []seqStep{
		{label: "reset cache", fn: "reset_cache", goFn: func() any {
			compression.ResetCache(ctx)
			return nil
		}},
		{label: "reset stats", fn: "reset_stats", goFn: func() any {
			compression.ResetStats(ctx)
			return nil
		}},
		{label: "explicit update", fn: "update_file_cache", args: map[string]any{
			"file_path": sample, "session_id": "explicit",
			"update": map[string]any{
				"content": "abcdefghij", "mtime_ms": mtimeMs, "emitted_chars": 100,
			},
		}, goFn: func() any {
			m := mtimeMs
			compression.UpdateFileCache(ctx, sample, "explicit", compression.FileCacheUpdate{
				Content:      []byte("abcdefghij"),
				MtimeMs:      &m,
				EmittedChars: &emitted100,
			})
			return nil
		}},
		{label: "explicit stubs", fn: "is_file_unchanged", args: map[string]any{
			"file_path": sample, "session_id": "explicit", "delivery_key": compression.DefaultDeliveryKey,
		}, goFn: func() any {
			return compression.IsFileUnchanged(ctx, sample, "explicit", compression.DefaultDeliveryKey)
		}},
		{label: "explicit cache stats", fn: "get_cache_stats", goFn: func() any {
			return compression.GetCacheStats(ctx)
		}},
		{label: "explicit build stats", fn: "build_stats_normalized", goFn: func() any {
			s := compression.BuildStats(ctx, nil)
			s.Pid, s.SessionStart, s.UpdatedAt = 0, 0, 0
			return s
		}},
		{label: "hash-only update", fn: "update_file_cache", args: map[string]any{
			"file_path": sample, "session_id": "hashonly",
			"update": map[string]any{
				"hash": sum, "mtime_ms": mtimeMs,
			},
		}, goFn: func() any {
			m := mtimeMs
			compression.UpdateFileCache(ctx, sample, "hashonly", compression.FileCacheUpdate{
				Hash:    sum,
				MtimeMs: &m,
			})
			return nil
		}},
		{label: "hash-only stubs", fn: "is_file_unchanged", args: map[string]any{
			"file_path": sample, "session_id": "hashonly", "delivery_key": compression.DefaultDeliveryKey,
		}, goFn: func() any {
			return compression.IsFileUnchanged(ctx, sample, "hashonly", compression.DefaultDeliveryKey)
		}},
		{label: "build stats after hash-only", fn: "build_stats_normalized", goFn: func() any {
			s := compression.BuildStats(ctx, nil)
			s.Pid, s.SessionStart, s.UpdatedAt = 0, 0, 0
			return s
		}},
		{label: "missing file content update", fn: "update_file_cache", args: map[string]any{
			"file_path": missing, "session_id": "missing",
			"update": map[string]any{"content": "abc", "mtime_ms": 1.0},
		}, goFn: func() any {
			m := 1.0
			compression.UpdateFileCache(ctx, missing, "missing", compression.FileCacheUpdate{
				Content: []byte("abc"),
				MtimeMs: &m,
			})
			return nil
		}},
		{label: "missing never stubs", fn: "is_file_unchanged", args: map[string]any{
			"file_path": missing, "session_id": "missing", "delivery_key": compression.DefaultDeliveryKey,
		}, goFn: func() any {
			return compression.IsFileUnchanged(ctx, missing, "missing", compression.DefaultDeliveryKey)
		}},
		{label: "cache stats end", fn: "get_cache_stats", goFn: func() any {
			return compression.GetCacheStats(ctx)
		}},
	}
	runParitySeq(t, pe.env, steps)
}

func TestFileCacheRehashParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	compression.ResetCache(ctx)
	compression.ResetStats(ctx)

	dir := t.TempDir()
	bloodFile := filepath.Join(dir, "blood.txt")
	goFile := filepath.Join(dir, "go.txt")
	if err := os.WriteFile(bloodFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	steps := []seqStep{
		{label: "update", fn: "update_file_cache", args: map[string]any{
			"file_path": bloodFile, "session_id": "rehash", "update": map[string]any{},
		}, goFn: func() any {
			compression.UpdateFileCache(ctx, goFile, "rehash", compression.FileCacheUpdate{})
			return nil
		}},
		{label: "first stub", fn: "is_file_unchanged", args: map[string]any{
			"file_path": bloodFile, "session_id": "rehash", "delivery_key": compression.DefaultDeliveryKey,
		}, goFn: func() any {
			return compression.IsFileUnchanged(ctx, goFile, "rehash", compression.DefaultDeliveryKey)
		}},
		{label: "same content new mtime", fn: "fs_write", args: map[string]any{
			"path": bloodFile, "content": "hello", "mtime_ms": int64(1700000000000),
		}, goFn: func() any {
			if err := os.WriteFile(goFile, []byte("hello"), 0o600); err != nil {
				t.Fatal(err)
			}
			future := time.Unix(1700000000, 0)
			if err := os.Chtimes(goFile, future, future); err != nil {
				t.Fatal(err)
			}
			return true
		}},
		{label: "rehash stub", fn: "is_file_unchanged", args: map[string]any{
			"file_path": bloodFile, "session_id": "rehash", "delivery_key": compression.DefaultDeliveryKey,
		}, goFn: func() any {
			return compression.IsFileUnchanged(ctx, goFile, "rehash", compression.DefaultDeliveryKey)
		}},
		{label: "changed content", fn: "fs_write", args: map[string]any{
			"path": bloodFile, "content": "world", "mtime_ms": int64(1700000005000),
		}, goFn: func() any {
			if err := os.WriteFile(goFile, []byte("world"), 0o600); err != nil {
				t.Fatal(err)
			}
			future := time.Unix(1700000005, 0)
			if err := os.Chtimes(goFile, future, future); err != nil {
				t.Fatal(err)
			}
			return true
		}},
		{label: "changed content fresh", fn: "is_file_unchanged", args: map[string]any{
			"file_path": bloodFile, "session_id": "rehash", "delivery_key": compression.DefaultDeliveryKey,
		}, goFn: func() any {
			return compression.IsFileUnchanged(ctx, goFile, "rehash", compression.DefaultDeliveryKey)
		}},
	}
	runParitySeq(t, pe.env, steps)
}

func TestFileCacheDeliveryCapParity(t *testing.T) {
	pe := newProbeEnv(t)
	isolateGoStorage(t)
	ctx := context.Background()
	compression.ResetCache(ctx)
	compression.ResetStats(ctx)

	dir := t.TempDir()
	capFile := filepath.Join(dir, "cap.txt")
	if err := os.WriteFile(capFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(capFile)
	if err != nil {
		t.Fatal(err)
	}
	mtimeMs := float64(info.ModTime().UnixNano()) / 1e6

	steps := make([]seqStep, 0, 257+8)
	for i := 0; i < 257; i++ {
		key := "k" + itoa(i)
		steps = append(steps, seqStep{
			label: "update " + key,
			fn:    "update_file_cache",
			args: map[string]any{
				"file_path": capFile, "session_id": "cap",
				"update": map[string]any{
					"delivery_key":  key,
					"content":       "x",
					"mtime_ms":      mtimeMs,
					"emitted_chars": i,
				},
			},
			goFn: func() any {
				m := mtimeMs
				emitted := i
				compression.UpdateFileCache(ctx, capFile, "cap", compression.FileCacheUpdate{
					DeliveryKey:  &key,
					Content:      []byte("x"),
					MtimeMs:      &m,
					EmittedChars: &emitted,
				})
				return nil
			},
		})
	}
	steps = append(steps,
		seqStep{label: "evicted key fresh", fn: "is_file_unchanged", args: map[string]any{
			"file_path": capFile, "session_id": "cap", "delivery_key": "k0",
		}, goFn: func() any {
			return compression.IsFileUnchanged(ctx, capFile, "cap", "k0")
		}},
		seqStep{label: "kept key stubs", fn: "is_file_unchanged", args: map[string]any{
			"file_path": capFile, "session_id": "cap", "delivery_key": "k1",
		}, goFn: func() any {
			return compression.IsFileUnchanged(ctx, capFile, "cap", "k1")
		}},
		seqStep{label: "cap cache stats", fn: "get_cache_stats", goFn: func() any {
			return compression.GetCacheStats(ctx)
		}},
		seqStep{label: "evicted delivery seq gone", fn: "has_delivered_since_last_edit", args: map[string]any{
			"file_path": capFile, "session_id": "cap", "delivery_key": "k0",
		}, goFn: func() any {
			return compression.HasDeliveredSinceLastEdit(capFile, "cap", "k0")
		}},
		seqStep{label: "kept delivery seq exists", fn: "has_delivered_since_last_edit", args: map[string]any{
			"file_path": capFile, "session_id": "cap", "delivery_key": "k1",
		}, goFn: func() any {
			return compression.HasDeliveredSinceLastEdit(capFile, "cap", "k1")
		}},
	)
	runParitySeq(t, pe.env, steps)
}

func TestGetFileHashParity(t *testing.T) {
	pe := newProbeEnv(t)
	dir := t.TempDir()
	present := filepath.Join(dir, "hash.txt")
	if err := os.WriteFile(present, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.txt")
	raw := runProbe(t, pe.env, "get_file_hash", map[string]any{"paths": []string{present, missing, dir}})
	want := make([]any, 0, 3)
	for _, path := range []string{present, missing, dir} {
		if h := compression.GetFileHash(path); h != nil {
			want = append(want, *h)
		} else {
			want = append(want, nil)
		}
	}
	assertSameJSON(t, "get_file_hash", want, raw)
}

func TestRedactionRulesParity(t *testing.T) {
	pe := newProbeEnv(t)
	inputs := []string{
		"Authorization: Bearer abcdefgh12345678",
		"authorization: Basic dXNlcjpwYXNz",
		"AKIAABCDEFGHIJKLMNOP",
		"api_key=abcdefghijklmnop",
		"token: super-secret-token",
		"-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----",
		"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----",
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"glpat-abcdefghijklmnopqrst",
		"sk-abcdefghijklmnopqrstuvwx",
		"sk-ant-abcdefghijklmnopqrstuvwx",
		"npm_abcdefghijklmnop",
		"eyJabcdefghij.klmnopqrst.uvwxyz",
		"postgresql://user:secret@localhost/db",
		"mysql://u:p@h/d",
		"mongodb+srv://u:p@h/d",
		"redis://:pass@host:6379/0",
		"secret=abcdefghijklmnopqrstuvwxyz0123456789",
		`password: "abcdefghijklmnopqrstuvwxyz0123456789"`,
		"plain text with no secret",
		"Bearer small",
		"Bearer abcdefgh\u0020abcdefgh",
	}
	raw := runProbe(t, pe.env, "redact_secrets", map[string]any{"inputs": inputs})
	want := make([]string, 0, len(inputs))
	for _, input := range inputs {
		want = append(want, compression.RedactSecrets(input))
	}
	assertSameJSON(t, "redact_secrets rules", want, raw)
}
