//go:build parityblood

package bashparity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/bash"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

var archiveNoticeRE = regexp.MustCompile(`\[cave: full output \((\d+) lines\) at (\S+) — cave__read offset/limit or cave__grep\]`)

// filterBoth compares Go's FilterShellOutput and the Blood probe reply.
func filterBoth(t *testing.T, p *probe, ctxSpec map[string]any, input bash.ShellOutput, req map[string]any) bash.FilteredShellOutput {
	t.Helper()
	req["fn"] = "filter"
	req["ctx"] = ctxSpec
	reply := p.call(t, req)
	if !reply.OK {
		t.Fatalf("filter probe failed: %s", reply.Error)
	}
	var got struct {
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
	}
	if err := json.Unmarshal(reply.Result, &got); err != nil {
		t.Fatal(err)
	}
	call := &rt.CallContext{SessionID: "parity", Cwd: "/", Env: processEnv(), ClientID: "local"}
	var want bash.FilteredShellOutput
	rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
		want = bash.FilterShellOutput(ctx, input)
		return struct{}{}
	})
	if got.Stdout != want.Stdout || got.Stderr != want.Stderr {
		t.Fatalf("filter differs (len go=%d/%d blood=%d/%d)\ngo stdout start=%q\nblood stdout start=%q",
			len(want.Stdout), len(want.Stderr), len(got.Stdout), len(got.Stderr),
			truncateForLog(want.Stdout), truncateForLog(got.Stdout))
	}
	return want
}

func truncateForLog(s string) string {
	if len(s) > 400 {
		return s[:400] + "..."
	}
	return s
}

func repeatToSize(unit string, size int) string {
	var b strings.Builder
	b.Grow(size + len(unit))
	i := 0
	for b.Len() < size {
		b.WriteString(fmt.Sprintf(unit, i))
		i++
	}
	return b.String()[:size]
}

func TestLargeInputFilterParity(t *testing.T) {
	const size = 5 << 20
	p := startProbe(t)
	env := processEnv()
	ctxSpec := ctxJSON("/", env, nil)

	compressible := repeatToSize("line %06d hé🙂 payload 0123456789abcdef\n", size)
	filterBoth(t, p, ctxSpec,
		bash.ShellOutput{Command: "seq 1 100000", Stdout: compressible, Redact: boolPtr(false)},
		map[string]any{"command": "seq 1 100000", "stdout": compressible, "redact": false},
	)

	verbatim := repeatToSize("row %06d é🙂 payload\n", size)
	filterBoth(t, p, ctxSpec,
		bash.ShellOutput{Command: "cat note.txt", Stdout: verbatim, Redact: boolPtr(false)},
		map[string]any{"command": "cat note.txt", "stdout": verbatim, "redact": false},
	)

	passthrough := repeatToSize("stream %06d héllo🙂 line\r\n", size)
	filterBoth(t, p, ctxSpec,
		bash.ShellOutput{Command: "git commit -m msg", Stdout: passthrough, Redact: boolPtr(false)},
		map[string]any{"command": "git commit -m msg", "stdout": passthrough, "redact": false},
	)
}

func TestLargeRedactionBudgetParity(t *testing.T) {
	const size = 5 << 20
	p := startProbe(t)
	env := processEnv()
	ctxSpec := ctxJSON("/", env, nil)
	secretLines := repeatToSize("line %06d Authorization: Bearer sk-live-abc123xyz789secret payload\n", size)
	filterBoth(t, p, ctxSpec,
		bash.ShellOutput{Command: "echo x", Stdout: secretLines},
		map[string]any{"command": "echo x", "stdout": secretLines},
	)
}

func boolPtr(v bool) *bool { return &v }

func TestLargeHandlerHugeOutputParity(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	// Runtime caps capture at 100KB / 2000 lines; this exercises the cap and
	// downstream budget/archive pipeline on both sides.
	args := map[string]any{
		"command":      "head -c 300000 /dev/zero | tr '\\0' x; printf '\\nend\\n'",
		"description":  "huge output",
		"allowFailure": true,
	}
	checkHandle(t, p, dir, env, args)
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveNoticeExactParity(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	ctxSpec := ctxJSON(dir, env, nil)
	args := map[string]any{
		"command":      "yes 'abcdefghijklmnopqrstuvwxyz0123456789-abcdefghij' | head -n 2000",
		"description":  "archive-sized output",
		"allowFailure": true,
	}
	result, err := callGo(t, ctxSpec, args)
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError || len(result.Content) != 1 {
		t.Fatalf("unexpected go result: %+v", result)
	}
	goText := ""
	switch c := result.Content[0].(type) {
	case types.TextContent:
		goText = c.Text
	default:
		t.Fatalf("unexpected content type %T", result.Content[0])
	}
	reply := p.call(t, map[string]any{"fn": "handle", "ctx": ctxSpec, "args": args})
	if !reply.OK {
		t.Fatalf("probe: %s", reply.Error)
	}
	var got struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(reply.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Content) != 1 || got.IsError != result.IsError {
		t.Fatalf("result shape differs: %+v", got)
	}
	if got.Content[0].Text != goText {
		t.Fatalf("text differs\ngo: %q\nblood: %q", truncateForLog(goText), truncateForLog(got.Content[0].Text))
	}
	m := archiveNoticeRE.FindStringSubmatch(goText)
	if m == nil {
		t.Fatalf("no archive notice in %q", truncateForLog(goText))
	}
	archived, err := os.ReadFile(m[2])
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(archived), "\n")
	var wantLines int
	fmt.Sscanf(m[1], "%d", &wantLines)
	if len(lines) != wantLines {
		t.Fatalf("archive split lines = %d, notice says %d", len(lines), wantLines)
	}
	if lines[len(lines)-1] != "" {
		t.Fatal("archive should end with newline")
	}
	lines = lines[:len(lines)-1]
	if len(lines) < 1999 {
		t.Fatalf("archive has %d real lines, want at least 1999", len(lines))
	}
	for _, line := range lines {
		if line != "abcdefghijklmnopqrstuvwxyz0123456789-abcdefghij" {
			t.Fatalf("unexpected archived line %q", line)
		}
	}
}
