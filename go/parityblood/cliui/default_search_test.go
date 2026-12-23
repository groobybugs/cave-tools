//go:build parityblood

package cliui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDefaultBuiltinBinsAndStatus covers the default-mode CLI behavior that
// replaces Go's user-PATH bins and adds the status search line.
func TestDefaultBuiltinBinsAndStatus(t *testing.T) {
	s := newProcessSandbox(t, "blood")
	for _, name := range []string{"rg", "fd"} {
		path := filepath.Join(s.bin, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bins := bloodCLI(t, s, []string{"bins"}, nil, nil, 0)
	if bins.code != 0 || bins.stderr != "" ||
		!strings.Contains(bins.stdout, "rg: built-in search (bgrep)\n") ||
		!strings.Contains(bins.stdout, "fd: built-in search (bfd)\n") {
		t.Fatalf("default bins = %+v", bins)
	}
	statusEnv := map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1"}
	for _, args := range [][]string{{"status"}, {"status", "--verbose"}} {
		out := bloodCLI(t, s, args, nil, statusEnv, 0)
		if out.code != 0 || out.stderr != "" {
			t.Fatalf("%v = %+v", args, out)
		}
		if got := strings.Count(out.stdout, builtinSearchStatusLine); got != 1 {
			t.Fatalf("%v built-in line count = %d\n%s", args, got, out.stdout)
		}
		if !strings.HasSuffix(out.stdout, builtinSearchStatusLine+"\n") {
			t.Fatalf("%v built-in line not at end:\n%s", args, out.stdout)
		}
	}
	emit := bloodCLI(t, s, []string{"status", "--emit-statusline"}, nil, statusEnv, 0)
	if emit.code != 0 || strings.Contains(emit.stdout, builtinSearchStatusLine) {
		t.Fatalf("emit-statusline unexpectedly has built-in line: %+v", emit)
	}
	extEnv := map[string]string{"NO_COLOR": "1", "CAVE_TOOLS_ASCII": "1", "CAVE_TOOLS_SEARCH": "external"}
	ext := bloodCLI(t, s, []string{"status"}, nil, extEnv, 0)
	if ext.code != 0 || strings.Contains(ext.stdout, builtinSearchStatusLine) {
		t.Fatalf("external status unexpectedly has built-in line: %+v", ext)
	}
}
