//go:build parityblood

package searchparity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

var benchSizes = []struct {
	name  string
	bytes int
}{
	{name: "1KB", bytes: 1 << 10},
	{name: "100KB", bytes: 100 << 10},
	{name: "5MB", bytes: 5 << 20},
}

// makeTextFile writes a file of at least total bytes whose every tenth line
// contains ALPHA; lines vary so CollapseRepetition has nothing to elide.
func makeTextFile(tb testing.TB, dir string, total int) string {
	tb.Helper()
	path := filepath.Join(dir, "input.txt")
	var content []byte
	for i := 0; len(content) < total; i++ {
		token := "beta"
		if i%10 == 0 {
			token = "ALPHA"
		}
		content = append(content, fmt.Sprintf("line %06d %s payload %s\n", i, token, "0123456789abcdef")...)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		tb.Fatal(err)
	}
	return path
}

// makeFlatTree writes count files with fixed 100-byte names in dir.
func makeFlatTree(tb testing.TB, dir string, total int) int {
	tb.Helper()
	const nameBytes = 100
	count := total / (nameBytes + 1)
	if count < 1 {
		count = 1
	}
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("%0*d.txt", nameBytes-4, i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
	}
	return count
}

// measureBlood runs the Blood handler inside the probe with its own clock and
// reports the mean handler nanoseconds per op.
func measureBlood(b *testing.B, p *probe, cwd, tool string, args map[string]any) {
	b.Helper()
	var total uint64
	env := processEnv()
	for i := 0; i < b.N; i++ {
		reply := p.call(b, map[string]any{
			"fn":         "time_handle",
			"tool":       tool,
			"args":       args,
			"ctx":        map[string]any{"cwd": cwd, "env": env},
			"iterations": 1,
		})
		if !reply.OK {
			b.Fatalf("probe: %s", reply.Error)
		}
		var elapsed uint64
		if err := json.Unmarshal(reply.Result, &elapsed); err != nil {
			b.Fatal(err)
		}
		total += elapsed
	}
	b.ReportMetric(float64(total)/float64(b.N), "handler-ns/op")
}

func measureGo(b *testing.B, cwd string, tool string, args map[string]any) {
	b.Helper()
	env := processEnv()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		result, err := callGoTB(b, cwd, env, tool, args)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := json.Marshal(result); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGrepHandle(b *testing.B) {
	p := startProbe(b)
	dir := b.TempDir()
	for _, size := range benchSizes {
		b.Run(size.name, func(b *testing.B) {
			file := makeTextFile(b, dir, size.bytes)
			args := map[string]any{"pattern": "ALPHA", "path": file, "limit": float64(1e9)}
			b.Run("go", func(b *testing.B) { measureGo(b, dir, "grep", args) })
			b.Run("blood", func(b *testing.B) { measureBlood(b, p, dir, "grep", args) })
		})
	}
}

func BenchmarkFlatTree(b *testing.B) {
	p := startProbe(b)
	for _, size := range benchSizes {
		b.Run(size.name, func(b *testing.B) {
			dir := b.TempDir()
			makeFlatTree(b, dir, size.bytes)
			findArgs := map[string]any{"pattern": "*", "path": ".", "limit": float64(1e9)}
			lsArgs := map[string]any{"path": ".", "limit": float64(1e9)}
			b.Run("find/go", func(b *testing.B) { measureGo(b, dir, "find", findArgs) })
			b.Run("find/blood", func(b *testing.B) { measureBlood(b, p, dir, "find", findArgs) })
			b.Run("ls/go", func(b *testing.B) { measureGo(b, dir, "ls", lsArgs) })
			b.Run("ls/blood", func(b *testing.B) { measureBlood(b, p, dir, "ls", lsArgs) })
		})
	}
}
