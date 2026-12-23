//go:build parityblood

package mutateparity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

var benchSink uint64

type benchReply struct {
	NS       uint64 `json:"ns"`
	Iters    uint64 `json:"iters"`
	Checksum uint64 `json:"checksum"`
}

func benchBlood(t *testing.T, probe *probeSession, tool, op string, iters uint64, ctx map[string]any, args any, resetPath, resetContent string) (float64, uint64) {
	t.Helper()
	req := map[string]any{
		"tool":          tool,
		"op":            op,
		"iters":         iters,
		"ctx":           ctx,
		"reset_path":    resetPath,
		"reset_content": resetContent,
	}
	if args != nil {
		req["args"] = args
	}
	raw, err := probe.call(t, "bench", req)
	if err != nil {
		t.Fatalf("probe bench %s/%s: %v", tool, op, err)
	}
	var reply benchReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatalf("decode bench reply: %v %s", err, raw)
	}
	if reply.Iters != iters {
		t.Fatalf("bench iters = %d want %d", reply.Iters, iters)
	}
	return float64(reply.NS) / float64(iters), reply.Checksum
}

func benchGo(t *testing.T, dir, tool, op string, iters uint64, args any, resetPath, resetContent string) (float64, uint64) {
	t.Helper()
	env := map[string]string{"CAVE_TOOLS_MODE": "enforce"}
	ctx := runtime.RunWithContext(context.Background(), &runtime.CallContext{
		SessionID: "mutate-bench",
		Cwd:       dir,
		Env:       env,
		ClientID:  "local",
	}, func(ctx context.Context) context.Context { return ctx })
	compression.ResetCache(ctx)
	compression.ResetStats(ctx)
	if op == "definition" {
		start := time.Now()
		var checksum uint64
		for i := uint64(0); i < iters; i++ {
			def := goTool(tool)
			checksum += uint64(len(def.Name))
		}
		elapsed := time.Since(start)
		benchSink += checksum
		return float64(elapsed.Nanoseconds()) / float64(iters), checksum
	}
	argsMap := decodeArgs(args)
	handler := goTool(tool).Handler
	var checksum uint64
	var elapsed time.Duration
	if resetPath != "" {
		for i := uint64(0); i < iters; i++ {
			if err := os.WriteFile(resetPath, []byte(resetContent), 0o644); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			result, err := handler(ctx, argsMap)
			elapsed += time.Since(start)
			if err != nil {
				t.Fatalf("go bench %s: %v", tool, err)
			}
			checksum += uint64(len(toolResultText(result)))
		}
	} else {
		start := time.Now()
		for i := uint64(0); i < iters; i++ {
			result, err := handler(ctx, argsMap)
			if err != nil {
				t.Fatalf("go bench %s: %v", tool, err)
			}
			checksum += uint64(len(toolResultText(result)))
		}
		elapsed = time.Since(start)
	}
	return float64(elapsed.Nanoseconds()) / float64(iters), checksum
}

func TestBenchmarkComparison(t *testing.T) {
	probe := startProbe(t)
	sizes := []struct {
		label string
		bytes int
		iters uint64
	}{
		{"1KB", 1024, 100},
		{"100KB", 102400, 10},
		{"5MB", 5 * 1024 * 1024, 2},
	}
	type row struct {
		fn   string
		size string
		goNs float64
		blNs float64
	}
	var rows []row
	base := t.TempDir()
	goDir := filepath.Join(base, "g")
	bloodDir := filepath.Join(base, "b")
	for _, dir := range []string{goDir, bloodDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"CAVE_TOOLS_MODE": "enforce"}
	ctxFor := func(dir string) map[string]any {
		return map[string]any{
			"cwd":        dir,
			"env":        env,
			"session_id": "mutate-bench",
			"client_id":  "local",
			"has_call":   true,
		}
	}

	// definition has no input-size dependence.
	for _, tool := range []string{"edit", "write", "apply_patch", "invalidate"} {
		const iters = 5000
		goNs, goSum := benchGo(t, goDir, tool, "definition", iters, nil, "", "")
		blNs, blSum := benchBlood(t, probe, tool, "definition", iters, ctxFor(bloodDir), nil, "", "")
		if goSum != blSum {
			t.Fatalf("definition checksum %s: go=%d blood=%d", tool, goSum, blSum)
		}
		rows = append(rows, row{fn: tool + ".definition", size: "n/a", goNs: goNs, blNs: blNs})
	}

	for _, sz := range sizes {
		// write: content of sz.bytes.
		content := strings.Repeat("a", sz.bytes)
		goPath := filepath.Join(goDir, "write.txt")
		bloodPath := filepath.Join(bloodDir, "write.txt")
		for _, p := range []string{goPath, bloodPath} {
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		goArgs := map[string]any{"file_path": goPath, "content": content}
		bloodArgs := map[string]any{"file_path": bloodPath, "content": content}
		goNs, goSum := benchGo(t, goDir, "write", "handle", sz.iters, goArgs, "", "")
		blNs, blSum := benchBlood(t, probe, "write", "handle", sz.iters, ctxFor(bloodDir), bloodArgs, "", "")
		if goSum != blSum {
			t.Fatalf("write checksum %s: go=%d blood=%d", sz.label, goSum, blSum)
		}
		rows = append(rows, row{fn: "write.handle", size: sz.label, goNs: goNs, blNs: blNs})

		// edit: file content of sz.bytes with a unique needle.
		editContent := strings.Repeat("a", sz.bytes-7) + "needle\n"
		goEdit := filepath.Join(goDir, "edit.txt")
		bloodEdit := filepath.Join(bloodDir, "edit.txt")
		for _, p := range []string{goEdit, bloodEdit} {
			if err := os.WriteFile(p, []byte(editContent), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		goArgs = map[string]any{"file_path": goEdit, "old_string": "needle", "new_string": "changed"}
		bloodArgs = map[string]any{"file_path": bloodEdit, "old_string": "needle", "new_string": "changed"}
		goNs, goSum = benchGo(t, goDir, "edit", "handle", sz.iters, goArgs, goEdit, editContent)
		blNs, blSum = benchBlood(t, probe, "edit", "handle", sz.iters, ctxFor(bloodDir), bloodArgs, bloodEdit, editContent)
		if goSum != blSum {
			t.Fatalf("edit checksum %s: go=%d blood=%d", sz.label, goSum, blSum)
		}
		rows = append(rows, row{fn: "edit.handle", size: sz.label, goNs: goNs, blNs: blNs})

		// apply_patch: patchText of sz.bytes adding a file with one large line.
		goPatchPath := filepath.Join(goDir, "patch.txt")
		bloodPatchPath := filepath.Join(bloodDir, "patch.txt")
		line := strings.Repeat("x", sz.bytes)
		goPatch := "*** Begin Patch\n*** Add File: " + goPatchPath + "\n+" + line + "\n*** End Patch"
		bloodPatch := "*** Begin Patch\n*** Add File: " + bloodPatchPath + "\n+" + line + "\n*** End Patch"
		goArgs = map[string]any{"patchText": goPatch}
		bloodArgs = map[string]any{"patchText": bloodPatch}
		goNs, goSum = benchGo(t, goDir, "apply_patch", "handle", sz.iters, goArgs, "", "")
		blNs, blSum = benchBlood(t, probe, "apply_patch", "handle", sz.iters, ctxFor(bloodDir), bloodArgs, "", "")
		if goSum != blSum {
			t.Fatalf("apply_patch checksum %s: go=%d blood=%d", sz.label, goSum, blSum)
		}
		rows = append(rows, row{fn: "apply_patch.handle", size: sz.label, goNs: goNs, blNs: blNs})

		// invalidate: file_paths array totaling about sz.bytes.
		entry := strings.Repeat("p", 31) + "/"
		count := sz.bytes / len(entry)
		if count < 1 {
			count = 1
		}
		paths := make([]any, count)
		for i := range paths {
			paths[i] = fmt.Sprintf("%s%06d", entry, i)
		}
		goArgs = map[string]any{"file_paths": paths}
		bloodArgs = map[string]any{"file_paths": paths}
		goNs, goSum = benchGo(t, goDir, "invalidate", "handle", sz.iters, goArgs, "", "")
		blNs, blSum = benchBlood(t, probe, "invalidate", "handle", sz.iters, ctxFor(bloodDir), bloodArgs, "", "")
		if goSum != blSum {
			t.Fatalf("invalidate checksum %s: go=%d blood=%d", sz.label, goSum, blSum)
		}
		rows = append(rows, row{fn: "invalidate.handle", size: sz.label, goNs: goNs, blNs: blNs})
	}
	for _, r := range rows {
		t.Logf("BENCH %-24s %-5s go=%12.0f ns/op blood=%12.0f ns/op ratio=%.2fx", r.fn, r.size, r.goNs, r.blNs, r.blNs/r.goNs)
	}
}
