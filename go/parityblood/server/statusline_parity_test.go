//go:build parityblood

package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type statuslineResult struct {
	side         *side
	status       procStatus
	stderr       string
	content      string
	transcript   []string
	elapsedWrite time.Duration
}

func statuslinePath(s *side) string {
	return filepath.Join(s.claude, ".cave-tools-statusline-suffix")
}

func runStatuslineDebounce(t *testing.T, label, binary string) statuslineResult {
	t.Helper()
	s := newSide(t, label, binary)
	note := s.writeCWD("note.txt", "hello statusline\n")
	p := startServer(t, s, []string{"mcp"}, nil)
	var transcript []string
	transcript = append(transcript, p.initialize(t))
	meta := map[string]any{"sessionID": "s1"}
	transcript = append(transcript, sendCall(t, p, nil, 2, "cave__read", map[string]any{"file_path": note}, meta))
	start := time.Now()
	path := statuslinePath(s)
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("%s statusline existed immediately after call, before debounce", label)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("%s statusline appeared within 200ms, before 300ms debounce", label)
	}
	deadline := time.Now().Add(2 * time.Second)
	var content string
	for {
		data, err := os.ReadFile(path)
		if err == nil && len(data) > 0 {
			content = string(data)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s statusline did not appear after debounce without further input", label)
		}
		time.Sleep(10 * time.Millisecond)
	}
	elapsed := time.Since(start)
	if strings.TrimSpace(content) == "" || !strings.Contains(content, "cache") {
		t.Fatalf("%s statusline content = %q", label, content)
	}
	// No input was sent while waiting; the server stayed alive until EOF.
	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	transcript = append(transcript, p.allLines()...)
	return statuslineResult{
		side: s, status: status, stderr: p.stderr(), content: content,
		transcript: transcript, elapsedWrite: elapsed,
	}
}

func runStatuslineEOF(t *testing.T, label, binary string, allowEmpty bool) statuslineResult {
	t.Helper()
	s := newSide(t, label, binary)
	note := s.writeCWD("note.txt", "hello statusline eof\n")
	p := startServer(t, s, []string{"mcp"}, nil)
	var transcript []string
	transcript = append(transcript, p.initialize(t))
	meta := map[string]any{"sessionID": "s1"}
	transcript = append(transcript, sendCall(t, p, nil, 2, "cave__read", map[string]any{"file_path": note}, meta))
	path := statuslinePath(s)
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("%s statusline existed before EOF flush", label)
	}
	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	transcript = append(transcript, p.allLines()...)
	data, err := os.ReadFile(path)
	if err != nil {
		if allowEmpty {
			return statuslineResult{side: s, status: status, stderr: p.stderr(), content: "", transcript: transcript}
		}
		t.Fatalf("%s statusline was not written at EOF: %v", label, err)
	}
	if strings.TrimSpace(string(data)) == "" {
		if allowEmpty {
			return statuslineResult{side: s, status: status, stderr: p.stderr(), content: string(data), transcript: transcript}
		}
		t.Fatalf("%s statusline at EOF is empty", label)
	}
	return statuslineResult{side: s, status: status, stderr: p.stderr(), content: string(data), transcript: transcript}
}

func TestStatuslineDebounceAndEOFParity(t *testing.T) {
	t.Run("debounce_without_input", func(t *testing.T) {
		goRes := runStatuslineDebounce(t, "go", goBin)
		bloodRes := runStatuslineDebounce(t, "blood", bloodBin)
		compareStatus(t, "status", goRes.status, bloodRes.status)
		compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
		compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.transcript, bloodRes.transcript)
		compareText(t, "statusline content", goRes.side, bloodRes.side, goRes.content, bloodRes.content)
		if bloodRes.elapsedWrite < 250*time.Millisecond {
			t.Fatalf("blood statusline appeared after %v, want >= debounce", bloodRes.elapsedWrite)
		}
	})

	t.Run("flush_at_eof", func(t *testing.T) {
		var goRes statuslineResult
		for attempt := 0; attempt < 10; attempt++ {
			goRes = runStatuslineEOF(t, "go", goBin, true)
			if strings.TrimSpace(goRes.content) != "" {
				break
			}
		}
		if strings.TrimSpace(goRes.content) == "" {
			t.Fatalf("go statusline at EOF is empty after 10 attempts")
		}
		bloodRes := runStatuslineEOF(t, "blood", bloodBin, false)
		compareStatus(t, "status", goRes.status, bloodRes.status)
		compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
		compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.transcript, bloodRes.transcript)
		compareText(t, "statusline content", goRes.side, bloodRes.side, goRes.content, bloodRes.content)
	})
}
