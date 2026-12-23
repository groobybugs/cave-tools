//go:build parityblood

package mutateparity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/edit"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

func TestParallelParity(t *testing.T) {
	probe := startProbe(t)
	const count = 8
	var lines strings.Builder
	for i := 0; i < count; i++ {
		fmt.Fprintf(&lines, "tok%d\n", i)
	}
	content := lines.String()

	base := t.TempDir()
	goDir := filepath.Join(base, "go")
	bloodDir := filepath.Join(base, "blood")
	for _, dir := range []string{goDir, bloodDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		applyFixtures(t, dir, []fixture{fileFixture("par.txt", content)})
	}
	env := map[string]string{"CAVE_TOOLS_MODE": "enforce"}
	bloodFile := filepath.Join(bloodDir, "par.txt")
	resetMutateStates(t, probe, goDir, bloodDir, env)
	raw, err := probe.call(t, "parallel", map[string]any{
		"ctx": map[string]any{
			"cwd":        bloodDir,
			"env":        env,
			"session_id": "mutate-parity",
			"client_id":  "local",
			"has_call":   true,
		},
		"file":  bloodFile,
		"count": count,
	})
	if err != nil {
		t.Fatalf("probe parallel: %v", err)
	}
	var blood struct {
		Results []string `json:"results"`
		Content string   `json:"content"`
	}
	if err := json.Unmarshal(raw, &blood); err != nil {
		t.Fatalf("decode blood parallel: %v %s", err, raw)
	}

	var wg sync.WaitGroup
	goResults := make([]string, count)
	goErrs := make([]error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := runtime.RunWithContext(context.Background(), &runtime.CallContext{
				SessionID: "mutate-parity",
				Cwd:       goDir,
				Env:       env,
				ClientID:  "local",
			}, func(ctx context.Context) context.Context { return ctx })
			args := map[string]any{
				"file_path":  filepath.Join(goDir, "par.txt"),
				"old_string": fmt.Sprintf("tok%d", i),
				"new_string": fmt.Sprintf("TOK%d", i),
			}
			result, err := edit.Tool.Handler(ctx, args)
			goErrs[i] = err
			if err == nil {
				goResults[i] = toolResultText(result)
			}
		}(i)
	}
	wg.Wait()
	for i, err := range goErrs {
		if err != nil {
			t.Fatalf("go parallel call %d: %v", i, err)
		}
	}
	sort.Strings(goResults)
	for i := range goResults {
		goResults[i] = strings.ReplaceAll(goResults[i], goDir, "$DIR")
		goResults[i] = strings.ReplaceAll(goResults[i], bloodDir, "$DIR")
	}
	for i := range blood.Results {
		blood.Results[i] = strings.ReplaceAll(blood.Results[i], goDir, "$DIR")
		blood.Results[i] = strings.ReplaceAll(blood.Results[i], bloodDir, "$DIR")
	}
	if !reflect.DeepEqual(goResults, blood.Results) {
		t.Fatalf("parallel results mismatch\n go:    %v\n blood: %v", goResults, blood.Results)
	}
	goContentBytes, err := os.ReadFile(filepath.Join(goDir, "par.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(goContentBytes) != blood.Content {
		t.Fatalf("parallel content mismatch\n go:    %q\n blood: %q", string(goContentBytes), blood.Content)
	}
	want := ""
	for i := 0; i < count; i++ {
		want += fmt.Sprintf("TOK%d\n", i)
	}
	if string(goContentBytes) != want {
		t.Fatalf("go parallel final content = %q, want %q", string(goContentBytes), want)
	}
	checkMutateStateParity(t, probe, goDir, bloodDir, env)
}

func toolResultText(result types.ToolResult) string {
	for _, block := range result.Content {
		if text, ok := block.(types.TextContent); ok {
			return text.Text
		}
	}
	return ""
}
