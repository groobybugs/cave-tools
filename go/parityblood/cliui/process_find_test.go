//go:build parityblood

package cliui

import (
	"os"
	"path/filepath"
	"testing"
)

// TestProcessFindKeepsFinderOrder: Go sorts names only in its own fallback
// walk. The order of an installed fd must reach the caller untouched.
func TestProcessFindKeepsFinderOrder(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'fd 10.2.0'; exit 0; fi\n" +
		"printf './zebra.txt\\n./Ärger.txt\\n./apple.txt\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "fd"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	extra := map[string]string{"PATH": bin + string(os.PathListSeparator) + os.Getenv("PATH"), "CAVE_TOOLS_SEARCH": "external"}
	work := t.TempDir()
	compareProcess(t, []string{"find", "*.txt", work}, nil, extra, func(goSide, bloodSide *processSandbox) {
		got := bloodCLI(t, bloodSide, []string{"find", "*.txt", work}, nil, extra, 0)
		if want := "zebra.txt\nÄrger.txt\napple.txt\n"; string(got.stdout) != want {
			t.Fatalf("finder order lost: %q (stderr %q)", got.stdout, got.stderr)
		}
	})
}
