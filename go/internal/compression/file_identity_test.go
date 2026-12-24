package compression

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func statIdentity(t *testing.T, path string) (os.FileInfo, FileIdentity) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info, FileIdentityFromInfo(info)
}

func TestFileIdentityCacheVerification(t *testing.T) {
	t.Cleanup(waitPendingPersists)
	ResetSubagentContextCache()
	ctx := context.Background()
	ResetCache(ctx)

	dir := t.TempDir()
	file := filepath.Join(dir, "identity.txt")
	if err := os.WriteFile(file, []byte("alpha v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, identity := statIdentity(t, file)
	UpdateFileCache(ctx, file, "sess", FileCacheUpdate{Observed: &identity})

	if IsFileUnchangedObserved(ctx, file, "sess", DefaultDeliveryKey, &identity, true, nil) != identity.Available {
		t.Fatal("only reliable metadata should hit without hashing")
	}

	// Touching same bytes changes metadata, so metadata-only misses but hash
	// verification still deduplicates and refreshes the observation.
	time.Sleep(2 * time.Millisecond)
	touched := info.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(file, touched, touched); err != nil {
		t.Fatal(err)
	}
	touchedInfo, touchedID := statIdentity(t, file)
	if IsFileUnchangedObserved(ctx, file, "sess", DefaultDeliveryKey, &touchedID, true, nil) {
		t.Fatal("metadata-only check must miss after touch")
	}
	if !IsFileUnchangedObserved(ctx, file, "sess", DefaultDeliveryKey, &touchedID, false, nil) {
		t.Fatal("touch with same bytes must dedup via hash")
	}
	if IsFileUnchangedObserved(ctx, file, "sess", DefaultDeliveryKey, &touchedID, true, nil) != touchedID.Available {
		t.Fatal("verified touch must refresh only reliable metadata")
	}
	utilsMu.Lock()
	cachedMtime := fileCache["sess"][file].mtime
	utilsMu.Unlock()
	if cachedMtime != mtimeMsMillis(touchedInfo) {
		t.Fatalf("cached mtime = %v, want %v", cachedMtime, mtimeMsMillis(touchedInfo))
	}

	// Same-size in-place write with restored mtime: ctime changed, so hash
	// verification must reject the stale cache entry.
	before, _ := statIdentity(t, file)
	originalMtime := before.ModTime()
	time.Sleep(2 * time.Millisecond)
	if err := os.WriteFile(file, []byte("alpha v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, originalMtime, originalMtime); err != nil {
		t.Fatal(err)
	}
	_, forgedID := statIdentity(t, file)
	if IsFileUnchangedObserved(ctx, file, "sess", DefaultDeliveryKey, &forgedID, false, nil) {
		t.Fatal("same-size restored-mtime write must not stub")
	}

	// Atomic swap with same size and restored mtime: inode changed, so the
	// stale cache entry must miss.
	swapPath := filepath.Join(dir, "swap.txt")
	if err := os.WriteFile(swapPath, []byte("swap v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapInfo, swapID := statIdentity(t, swapPath)
	UpdateFileCache(ctx, swapPath, "swap-sess", FileCacheUpdate{Observed: &swapID})
	replacement := filepath.Join(dir, "replacement.txt")
	if err := os.WriteFile(replacement, []byte("swap v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, swapInfo.ModTime(), swapInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, swapPath); err != nil {
		t.Fatal(err)
	}
	if IsFileUnchanged(ctx, swapPath, "swap-sess", DefaultDeliveryKey) {
		t.Fatal("atomic swap with matching size/mtime must not stub")
	}
}

func TestFileIdentityFallbackHashWhenUnavailable(t *testing.T) {
	t.Cleanup(waitPendingPersists)
	ResetSubagentContextCache()
	ctx := context.Background()
	ResetCache(ctx)

	dir := t.TempDir()
	file := filepath.Join(dir, "fallback.txt")
	if err := os.WriteFile(file, []byte("fallback!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	unavailable := FileIdentity{}
	UpdateFileCache(ctx, file, "fallback", FileCacheUpdate{
		Hash:     HashContent([]byte("fallback!\n")),
		Observed: &unavailable,
	})
	if IsFileUnchangedObserved(ctx, file, "fallback", DefaultDeliveryKey, &unavailable, true, nil) {
		t.Fatal("metadata-only must not trust unavailable identity")
	}
	if !IsFileUnchangedObserved(ctx, file, "fallback", DefaultDeliveryKey, &unavailable, false, nil) {
		t.Fatal("hash fallback must dedup matching bytes")
	}
	if err := os.WriteFile(file, []byte("changed!!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if IsFileUnchangedObserved(ctx, file, "fallback", DefaultDeliveryKey, &unavailable, false, nil) {
		t.Fatal("hash fallback must reject changed bytes")
	}
}

func TestFileIdentityRefreshGuardAgainstReplacedEntry(t *testing.T) {
	t.Cleanup(waitPendingPersists)
	ResetSubagentContextCache()
	ctx := context.Background()
	ResetCache(ctx)

	dir := t.TempDir()
	file := filepath.Join(dir, "guard.txt")
	if err := os.WriteFile(file, []byte("guard\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, identity := statIdentity(t, file)
	UpdateFileCache(ctx, file, "guard", FileCacheUpdate{Observed: &identity})
	utilsMu.Lock()
	oldEntry := fileCache["guard"][file]
	utilsMu.Unlock()

	// Replace the cache entry with a new one carrying an unavailable identity.
	unavailable := FileIdentity{}
	UpdateFileCache(ctx, file, "guard", FileCacheUpdate{Observed: &unavailable})

	_, currentID := statIdentity(t, file)
	utilsMu.Lock()
	_, ok := refreshObservedIfCurrentLocked("guard", file, oldEntry, currentID, DefaultDeliveryKey)
	newEntry := fileCache["guard"][file]
	utilsMu.Unlock()
	if ok || newEntry == oldEntry {
		t.Fatal("refresh must not certify a replaced cache entry")
	}
	if newEntry.observed.Available {
		t.Fatal("replaced entry observation must not be overwritten by stale refresh")
	}
}

func TestFileIdentityConcurrentReplace(t *testing.T) {
	t.Cleanup(waitPendingPersists)
	ResetSubagentContextCache()
	ctx := context.Background()
	ResetCache(ctx)

	dir := t.TempDir()
	file := filepath.Join(dir, "large.txt")
	body := []byte(strings.Repeat("0123456789abcdef", 1<<16))
	if err := os.WriteFile(file, body, 0o600); err != nil {
		t.Fatal(err)
	}
	_, identity := statIdentity(t, file)
	UpdateFileCache(ctx, file, "race", FileCacheUpdate{Observed: &identity})

	// Force the hash fallback path while another goroutine replaces entries.
	stale := FileIdentity{}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			IsFileUnchangedObserved(ctx, file, "race", DefaultDeliveryKey, &stale, false, nil)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			copyID := identity
			UpdateFileCache(ctx, file, "race", FileCacheUpdate{Observed: &copyID})
		}
	}()
	wg.Wait()
}

func BenchmarkIsFileUnchangedTrustedMetadata(b *testing.B) {
	ctx := context.Background()
	ResetCache(ctx)
	dir := b.TempDir()
	file := filepath.Join(dir, "bench.txt")
	if err := os.WriteFile(file, []byte(strings.Repeat("line\n", 4096)), 0o600); err != nil {
		b.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		b.Fatal(err)
	}
	identity := FileIdentityFromInfo(info)
	if !identity.Available {
		b.Skip("filesystem has no reliable change timestamp or inode")
	}
	UpdateFileCache(ctx, file, "bench", FileCacheUpdate{Observed: &identity})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !IsFileUnchangedObserved(ctx, file, "bench", DefaultDeliveryKey, &identity, true, nil) {
			b.Fatal("expected metadata hit")
		}
	}
}
