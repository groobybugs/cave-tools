package write

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

func TestWriteCreateOnly(t *testing.T) {
	dir := t.TempDir()
	ctx := testCtx(t, dir)
	compression.ResetCache(ctx)

	path := filepath.Join(dir, "nested", "new.txt")
	// Seed a stale cache entry to prove successful create_only preserves
	// invalidation/edit cache side effects.
	compression.UpdateFileCache(ctx, path, "cache-sess", compression.FileCacheUpdate{Hash: "stale"})
	if !compression.HasCacheEntry(path, "cache-sess") {
		t.Fatal("precondition: cache entry missing")
	}
	result := run(t, dir, map[string]any{
		"file_path": path, "content": "fresh", "create_only": true,
	})
	if result.IsError {
		t.Fatalf("create_only new file failed: %s", textOf(result))
	}
	if got := textOf(result); !strings.Contains(got, "Wrote 5 chars") || !strings.Contains(got, "created new file") {
		t.Fatalf("create_only success message = %q", got)
	}
	if got := readFile(t, path); got != "fresh" {
		t.Fatalf("create_only content = %q", got)
	}
	if compression.HasCacheEntry(path, "cache-sess") {
		t.Fatal("create_only success must invalidate cache")
	}
	if !compression.ShouldForceFull(ctx, path) {
		t.Fatal("create_only success must record edit")
	}

	// Existing file: reject with generic message and preserve bytes.
	if err := os.WriteFile(path, []byte("preserve"), 0o644); err != nil {
		t.Fatal(err)
	}
	result = run(t, dir, map[string]any{
		"file_path": path, "content": "overwrite", "create_only": true,
	})
	wantErr := "Error: cannot create " + path + " (create_only: path exists or is not writable)\nexisting: 8 bytes, file_hash: " + compression.HashContent([]byte("preserve"))[:16]
	if !result.IsError || textOf(result) != wantErr {
		t.Fatalf("existing create_only = isError=%v text=%q want=%q", result.IsError, textOf(result), wantErr)
	}
	if got := readFile(t, path); got != "preserve" {
		t.Fatalf("create_only overwrote existing file: %q", got)
	}

	// Existing directory: same generic failure.
	dirTarget := filepath.Join(dir, "dir-target")
	if err := os.MkdirAll(dirTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	result = run(t, dir, map[string]any{
		"file_path": dirTarget, "content": "x", "create_only": true,
	})
	if !result.IsError || textOf(result) != "Error: cannot create "+dirTarget+" (create_only: path exists or is not writable)" {
		t.Fatalf("directory create_only = %q", textOf(result))
	}

	// Existing symlink to an existing file must not overwrite its target.
	target := filepath.Join(dir, "target.txt")
	if err := os.WriteFile(target, []byte("target-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "existing-link")
	if err := os.Symlink(target, link); err == nil {
		result = run(t, dir, map[string]any{
			"file_path": link, "content": "bad", "create_only": true,
		})
		if !result.IsError || textOf(result) != "Error: cannot create "+link+" (create_only: path exists or is not writable)" {
			t.Fatalf("existing symlink create_only = %q", textOf(result))
		}
		if got := readFile(t, target); got != "target-bytes" {
			t.Fatalf("create_only followed symlink and overwrote target: %q", got)
		}
	}

	// Dangling symlink must fail and must not create its missing target.
	dangling := filepath.Join(dir, "dangling-link")
	missingTarget := filepath.Join(dir, "missing-target")
	if err := os.Symlink(missingTarget, dangling); err == nil {
		result = run(t, dir, map[string]any{
			"file_path": dangling, "content": "bad", "create_only": true,
		})
		if !result.IsError || textOf(result) != "Error: cannot create "+dangling+" (create_only: path exists or is not writable)" {
			t.Fatalf("dangling symlink create_only = %q", textOf(result))
		}
		if _, err := os.Stat(missingTarget); !os.IsNotExist(err) {
			t.Fatalf("dangling symlink target must not be created (err=%v)", err)
		}
	}

	// Non-writable layout (parent is a file) gets the generic message.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	blockedPath := filepath.Join(blocker, "child.txt")
	result = run(t, dir, map[string]any{
		"file_path": blockedPath, "content": "x", "create_only": true,
	})
	if !result.IsError || textOf(result) != "Error: cannot create "+blockedPath+" (create_only: path exists or is not writable)" {
		t.Fatalf("blocked create_only = %q", textOf(result))
	}

	// create_only type contract.
	result = run(t, dir, map[string]any{
		"file_path": filepath.Join(dir, "typed.txt"), "content": "x", "create_only": "yes",
	})
	if !result.IsError || !strings.Contains(textOf(result), "create_only must be a boolean") {
		t.Fatalf("create_only type error = %q", textOf(result))
	}
}

func TestWriteCreateOnlySchema(t *testing.T) {
	wantDescription := "Create exclusively; fail if the path already exists."
	if Tool.Description != "Create or overwrite one file and refresh the read cache. Empty content or truncate=true writes an empty file. For cache-only refresh use cave__invalidate." {
		t.Fatalf("tool description changed: %q", Tool.Description)
	}
	raw := string(Tool.InputSchema)
	truncateIndex := strings.Index(raw, `"truncate"`)
	createIndex := strings.Index(raw, `"create_only"`)
	if !(truncateIndex >= 0 && createIndex > truncateIndex) {
		t.Fatalf("create_only schema must sit after truncate: %d %d", truncateIndex, createIndex)
	}
	if !strings.Contains(raw, `"description": "`+wantDescription+`"`) {
		t.Fatalf("create_only description mismatch in %s", raw)
	}
	var schema map[string]any
	if err := json.Unmarshal(Tool.InputSchema, &schema); err != nil {
		t.Fatalf("inputSchema is not JSON: %v", err)
	}
	properties, _ := schema["properties"].(map[string]any)
	createOnly, ok := properties["create_only"].(map[string]any)
	if !ok {
		t.Fatal("properties.create_only missing")
	}
	if createOnly["type"] != "boolean" || createOnly["description"] != wantDescription || createOnly["default"] != false {
		t.Fatalf("properties.create_only = %#v", createOnly)
	}
}
