//go:build parityblood

package e2e

import (
	"os"
	"strings"
	"testing"
)

// TestDefaultBuiltinBins pins that the default mode reports the linked
// bgrep/bfd sentinels even when rg/fd are installed on PATH.
func TestDefaultBuiltinBins(t *testing.T) {
	runCase(t, "cli/default.bins-builtin", func(t *testing.T) {
		fixture := fixtureWith(map[string]fixtureFile{
			"bin/rg": {Content: "#!/bin/sh\nexit 0\n", Mode: 0o755},
			"bin/fd": {Content: "#!/bin/sh\nexit 0\n", Mode: 0o755},
		})
		cand := newSide(t, "blood", bloodBin, nil, fixture)
		env := map[string]string{"PATH": "bin" + string(os.PathListSeparator) + os.Getenv("PATH")}
		out := cand.run(t, []string{"bins"}, "", env)
		if out.code != 0 || out.stderr != "" {
			t.Fatalf("bins default = %+v", out)
		}
		if !strings.Contains(out.stdout, "rg: built-in search (bgrep)\n") ||
			!strings.Contains(out.stdout, "fd: built-in search (bfd)\n") {
			t.Fatalf("default bins missing built-in sentinels:\n%s", out.stdout)
		}
	})
}

// TestDefaultBuiltinStatusCLI pins that default human status output shows the
// built-in search line exactly once (empty and seeded), and that
// --emit-statusline/external omit it.
func TestDefaultBuiltinStatusCLI(t *testing.T) {
	runCase(t, "cli/default.status-builtin", func(t *testing.T) {
		cand := newSide(t, "blood", bloodBin, nil, baseFixture())
		ascii := map[string]string{"CAVE_TOOLS_ASCII": "1", "NO_COLOR": "1"}
		check := func(label string, out outcome) {
			t.Helper()
			if out.code != 0 || out.stderr != "" {
				t.Fatalf("%s = %+v", label, out)
			}
			if got := strings.Count(out.stdout, builtinSearchStatusLine); got != 1 {
				t.Fatalf("%s built-in line count = %d\n%s", label, got, out.stdout)
			}
			if !strings.HasSuffix(out.stdout, builtinSearchStatusLine+"\n") {
				t.Fatalf("%s built-in line not at end:\n%s", label, out.stdout)
			}
		}
		check("status empty", cand.run(t, []string{"status"}, "", ascii))
		check("status verbose empty", cand.run(t, []string{"status", "--verbose"}, "", ascii))
		seedSession(t, cand)
		check("status seeded", cand.run(t, []string{"status"}, "", ascii))
		check("status verbose seeded", cand.run(t, []string{"status", "--verbose"}, "", ascii))
		for _, tc := range []struct {
			label string
			args  []string
			env   map[string]string
		}{
			{"emit-statusline", []string{"status", "--emit-statusline"}, ascii},
			{"external status", []string{"status"}, map[string]string{"CAVE_TOOLS_ASCII": "1", "NO_COLOR": "1", "CAVE_TOOLS_SEARCH": "external"}},
		} {
			out := cand.run(t, tc.args, "", tc.env)
			if out.code != 0 || strings.Contains(out.stdout, builtinSearchStatusLine) {
				t.Fatalf("%s unexpectedly contains built-in line: %+v", tc.label, out)
			}
		}
	})
}

// TestDefaultBuiltinStatusMCP pins that cave__status carries the same single
// built-in line appended by the status builder.
func TestDefaultBuiltinStatusMCP(t *testing.T) {
	runCase(t, "mcp/default.status-builtin", func(t *testing.T) {
		pair := startMCPPair(t, baseFixture(), "full", nil)
		handshake(t, pair)
		frame := callFrame(2, "cave__status", map[string]any{}, nil)
		refText := mcpResultText(t, pair.ref.exchangeRaw(t, frame))
		candText := mcpResultText(t, pair.cand.exchangeRaw(t, frame))
		if got := strings.Count(candText, builtinSearchStatusLine); got != 1 {
			t.Fatalf("MCP status built-in line count = %d\n%s", got, candText)
		}
		if candText != refText+"\n"+builtinSearchStatusLine {
			t.Fatalf("MCP status differs from Go plus one line\n--- go ---\n%s\n--- blood ---\n%s", refText, candText)
		}
		closePair(t, pair)
	})
}

// TestDefaultBuiltinGrepEmptyPath pins built-in grep without any PATH tools.
func TestDefaultBuiltinGrepEmptyPath(t *testing.T) {
	runCase(t, "cli/default.grep-empty-path", func(t *testing.T) {
		cand := newSide(t, "blood", bloodBin, nil, baseFixture())
		empty := t.TempDir()
		out := cand.run(t, []string{"grep", "needle", "sub/a.txt", "--limit", "5"}, "", map[string]string{"PATH": empty})
		if out.code != 0 || out.stderr != "" {
			t.Fatalf("default grep empty PATH = %+v", out)
		}
		if !strings.Contains(out.stdout, "needle one") || !strings.Contains(out.stdout, "needle two") {
			t.Fatalf("default grep output:\n%s", out.stdout)
		}
	})
}

// TestDefaultBuiltinFindEmptyPath pins built-in find without any PATH tools.
func TestDefaultBuiltinFindEmptyPath(t *testing.T) {
	runCase(t, "cli/default.find-empty-path", func(t *testing.T) {
		cand := newSide(t, "blood", bloodBin, nil, baseFixture())
		empty := t.TempDir()
		out := cand.run(t, []string{"find", "*.md", "sub"}, "", map[string]string{"PATH": empty})
		if out.code != 0 || out.stderr != "" || out.stdout != "b.md\n" {
			t.Fatalf("default find empty PATH = %+v", out)
		}
	})
}
