//go:build parityblood

package server

import (
	"strings"
	"testing"
	"time"
)

type cliResult struct {
	side   *side
	status procStatus
	stderr string
	stdout []string
}

func runCLIArgvSide(t *testing.T, label, binary string, args []string) cliResult {
	t.Helper()
	s := newSide(t, label, binary)
	p := startServer(t, s, args, nil)
	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	return cliResult{side: s, status: status, stderr: p.stderr(), stdout: p.allLines()}
}

func TestCommandLineParity(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"no_argument", nil},
		{"mcp", []string{"mcp"}},
		{"mcp_extra", []string{"mcp", "extra"}},
		{"mcp_help", []string{"mcp", "--help"}},
		{"mcp_bogus", []string{"mcp", "--bogus"}},
	}
	const bootLine = "Cave Tools MCP server running on stdio"
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			goRes := runCLIArgvSide(t, "go", goBin, tc.args)
			bloodRes := runCLIArgvSide(t, "blood", bloodBin, tc.args)
			if strings.TrimSpace(goRes.stderr) != bootLine {
				t.Fatalf("go stderr = %q, want boot line", goRes.stderr)
			}
			if strings.TrimSpace(bloodRes.stderr) != bootLine {
				t.Fatalf("blood stderr = %q, want boot line", bloodRes.stderr)
			}
			if goRes.status.ExitCode != 0 || goRes.status.Signaled {
				t.Fatalf("go status = %s, want exit 0", goRes.status)
			}
			if bloodRes.status.ExitCode != 0 || bloodRes.status.Signaled {
				t.Fatalf("blood status = %s, want exit 0", bloodRes.status)
			}
			compareStatus(t, "status", goRes.status, bloodRes.status)
			compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
			compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.stdout, bloodRes.stdout)
			if len(goRes.stdout) != 0 {
				t.Fatalf("go stdout = %#v, want empty", goRes.stdout)
			}
		})
	}
}
