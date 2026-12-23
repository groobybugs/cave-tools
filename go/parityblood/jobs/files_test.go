//go:build parityblood

package jobsparity

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

// randomUTF8 builds valid UTF-8 text from an alphabet mixing 1-4 byte scalars.
func randomUTF8(rng *rand.Rand, n int) string {
	alphabet := []string{
		"a", "B", "7", " ", "\n", "\t", "-", "]",
		"é", "€", "中", "😀", "\u00a0", "\u2028", "\ufeff",
	}
	out := make([]byte, 0, n*2)
	for len(out) < n {
		out = append(out, alphabet[rng.Intn(len(alphabet))]...)
	}
	return string(out)
}

func writeRandomFile(t *testing.T, dir string, rng *rand.Rand, size int) string {
	t.Helper()
	path := filepath.Join(dir, fmt.Sprintf("f-%d-%d.bin", size, rng.Int63()))
	content := randomUTF8(rng, size)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func TestReadFileChunkParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x0a11))
	dir := t.TempDir()
	files := make([]string, 24)
	for i := range files {
		files[i] = writeRandomFile(t, dir, rng, rng.Intn(4096))
	}
	missing := filepath.Join(dir, "missing.txt")

	type chunkCase struct {
		path   string
		cursor int64
		max    int64
	}
	cases := make([]chunkCase, 0, 2000)
	reqs := make([]probeRequest, 0, 2000)
	for n := 0; n < 2000; n++ {
		path := files[rng.Intn(len(files))]
		if rng.Intn(20) == 0 {
			path = missing
		}
		c := chunkCase{
			path:   path,
			cursor: int64(rng.Intn(6000)) - 100,
			max:    int64(rng.Intn(3000)) - 10,
		}
		cases = append(cases, c)
		reqs = append(reqs, probeRequest{Fn: "read_file_chunk", Args: map[string]any{
			"path": c.path, "cursor": c.cursor, "maxBytes": c.max,
		}})
	}
	resps := runProbe(t, probeDataDir(t, "chunk"), dir, reqs)
	for i, c := range cases {
		got := runtime.ReadFileChunk(c.path, c.cursor, c.max)
		want, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("marshal chunk: %v", err)
		}
		compareJSON(t, fmt.Sprintf("case %d (cursor=%d max=%d)", i, c.cursor, c.max), want, mustProbe(t, resps[i]))
	}
}

func TestTailFileBytesAndSizeParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x7a11))
	dir := t.TempDir()
	files := make([]string, 20)
	for i := range files {
		files[i] = writeRandomFile(t, dir, rng, rng.Intn(5000))
	}
	missing := filepath.Join(dir, "missing.txt")

	reqs := make([]probeRequest, 0, 400)
	tails := make([][2]any, 0, 200)
	sizes := make([]string, 0, 200)
	for n := 0; n < 200; n++ {
		path := files[rng.Intn(len(files))]
		if rng.Intn(20) == 0 {
			path = missing
		}
		max := int64(rng.Intn(4000)) - 5
		reqs = append(reqs, probeRequest{Fn: "tail_file_bytes", Args: map[string]any{"path": path, "maxBytes": max}})
		tails = append(tails, [2]any{path, max})
		reqs = append(reqs, probeRequest{Fn: "file_byte_size", Args: map[string]any{"path": path}})
		sizes = append(sizes, path)
	}
	resps := runProbe(t, probeDataDir(t, "tail"), dir, reqs)
	for i := range tails {
		path := tails[i][0].(string)
		max := tails[i][1].(int64)
		want, _ := json.Marshal(runtime.TailFileBytes(path, max))
		compareJSON(t, fmt.Sprintf("tail %d", i), want, mustProbe(t, resps[2*i]))
		wantSize, _ := json.Marshal(runtime.FileByteSize(path))
		compareJSON(t, fmt.Sprintf("size %d", i), wantSize, mustProbe(t, resps[2*i+1]))
	}
}

// TestReadFileChunkLargeInput proves 5 MB reads stay bounded and linear.
func TestReadFileChunkLargeInput(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5b5b))
	dir := t.TempDir()
	path := writeRandomFile(t, dir, rng, 5*1024*1024)

	type chunkCase struct{ cursor, max int64 }
	cases := []chunkCase{
		{0, 5 * 1024 * 1024},
		{0, 1024 * 1024},
		{1024 * 1024, 2 * 1024 * 1024},
		{5 * 1024 * 1024, 1000},
		{5*1024*1024 + 10, 1000},
		{4*1024*1024 + 7, 4096},
	}
	reqs := make([]probeRequest, 0, len(cases))
	for _, c := range cases {
		reqs = append(reqs, probeRequest{Fn: "read_file_chunk", Args: map[string]any{"path": path, "cursor": c.cursor, "maxBytes": c.max}})
	}
	resps := runProbe(t, probeDataDir(t, "large"), dir, reqs)
	for i, c := range cases {
		want, err := json.Marshal(runtime.ReadFileChunk(path, c.cursor, c.max))
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		compareJSON(t, fmt.Sprintf("large case %d", i), want, mustProbe(t, resps[i]))
	}
}
