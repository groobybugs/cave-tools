//go:build parityblood

package server

import (
	"strings"
	"testing"
	"time"
)

type fdResult struct {
	side       *side
	status     procStatus
	stderr     string
	transcript []string
	normalized string
}

func runChildFDSide(t *testing.T, label, binary string) fdResult {
	t.Helper()
	s := newSide(t, label, binary)
	p := startServer(t, s, []string{"mcp"}, nil)
	var transcript []string
	transcript = append(transcript, p.initialize(t))
	line := sendCall(t, p, &transcript, 2, "cave__bash", map[string]any{
		"command": "ls -l /proc/self/fd",
	}, map[string]any{"sessionID": "s1"})
	texts := contentTexts(t, line)
	if len(texts) != 1 {
		t.Fatalf("%s fd listing content = %#v", label, texts)
	}
	normalized := normalizeText(s, texts[0])
	lines := strings.Split(strings.TrimSpace(normalized), "\n")
	if len(lines) != 4 {
		t.Fatalf("%s child inherited %d descriptors, want 4 (stdin/stdout/stderr + listing): %q", label, len(lines), normalized)
	}
	for _, expected := range []struct {
		fd   string
		kind string
	}{
		{" 0 -> pipe:", "pipe"},
		{" 1 -> pipe:", "pipe"},
		{" 2 -> pipe:", "pipe"},
		{" 3 -> /proc/<PID>/fd", "proc dir"},
	} {
		found := false
		for _, line := range lines {
			if strings.Contains(line, expected.fd) {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s fd %s (%s) missing from %q", label, expected.fd, expected.kind, normalized)
		}
	}
	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	transcript = append(transcript, p.allLines()...)
	return fdResult{side: s, status: status, stderr: p.stderr(), transcript: transcript, normalized: normalized}
}

func TestCaveBashChildDescriptorsParity(t *testing.T) {
	goRes := runChildFDSide(t, "go", goBin)
	bloodRes := runChildFDSide(t, "blood", bloodBin)
	compareStatus(t, "status", goRes.status, bloodRes.status)
	compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
	compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.transcript, bloodRes.transcript)
	if goRes.normalized != bloodRes.normalized {
		t.Fatalf("normalized fd listing differs\n--- go ---\n%s\n--- blood ---\n%s", goRes.normalized, bloodRes.normalized)
	}
}
