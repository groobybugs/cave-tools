//go:build parityblood

package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type exitCaseResult struct {
	side   *side
	status procStatus
	stdout []string
	stderr string
	db     []string
	metric []string
}

func waitForFile(t *testing.T, label, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %s did not appear", label, path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func runExitCase(t *testing.T, label, binary, mode, state string) exitCaseResult {
	t.Helper()
	s := newSide(t, label, binary)
	big := s.writeCWD("big.txt", strings.Repeat("line\n", 500))
	p := startServer(t, s, []string{"mcp"}, nil)
	var transcript []string
	transcript = append(transcript, p.initialize(t))
	meta := map[string]any{"sessionID": "s1"}
	for i := 0; i < 2; i++ {
		sendCall(t, p, &transcript, i+2, "cave__read", map[string]any{"file_path": big, "limit": 500}, meta)
	}
	// The Go reference persists statistics from coalesced background writes;
	// let those finish, then trigger one persist of the settled bucket through
	// a cache invalidation so the persisted bounce value is deterministic.
	time.Sleep(100 * time.Millisecond)
	sendCall(t, p, &transcript, 4, "cave__invalidate", map[string]any{"file_paths": []string{big}}, meta)
	waitStatsSettled(t, s)
	if state == "running_bash" {
		marker := filepath.Join(s.cwd, "bash-started")
		command := fmt.Sprintf("touch %s; sleep 0.8; printf bash-done", marker)
		p.sendJSON(t, map[string]any{
			"jsonrpc": "2.0",
			"id":      10,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "cave__bash",
				"arguments": map[string]any{"command": command},
				"_meta":     meta,
			},
		})
		waitForFile(t, label, marker, 3*time.Second)
		time.Sleep(50 * time.Millisecond)
	}

	var status procStatus
	switch mode {
	case "eof":
		_ = p.closeStdin()
		status = p.waitExit(t, 5*time.Second)
	case "sigterm":
		if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("%s SIGTERM: %v", label, err)
		}
		status = p.waitExit(t, 5*time.Second)
	case "sigint":
		if err := p.cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatalf("%s SIGINT: %v", label, err)
		}
		status = p.waitExit(t, 5*time.Second)
	default:
		t.Fatalf("unknown mode %q", mode)
	}
	transcript = append(transcript, p.allLines()...)
	return exitCaseResult{
		side:   s,
		status: status,
		stdout: transcript,
		stderr: p.stderr(),
		db:     snapshotDB(t, s),
		metric: readMetricLines(t, s),
	}
}

func TestExitPersistenceParity(t *testing.T) {
	modes := []struct {
		name string
		mode string
		want procStatus
	}{
		{"EOF", "eof", procStatus{ExitCode: 0}},
		{"SIGTERM", "sigterm", procStatus{Signaled: true, Signal: syscall.SIGTERM, ExitCode: 128 + int(syscall.SIGTERM)}},
		{"SIGINT", "sigint", procStatus{Signaled: true, Signal: syscall.SIGINT, ExitCode: 128 + int(syscall.SIGINT)}},
	}
	states := []string{"idle", "running_bash"}
	for _, m := range modes {
		for _, state := range states {
			m, state := m, state
			t.Run(m.name+"/"+state, func(t *testing.T) {
				goRes := runExitCase(t, "go", goBin, m.mode, state)
				// Go can exit at EOF before its background writer saves the last
				// call. Repeat only the Go side; Blood must save it every time.
				for i := 0; i < 5 && m.mode == "eof" && state == "running_bash" &&
					!strings.Contains(strings.Join(goRes.db, " "), `"bash",1`); i++ {
					goRes = runExitCase(t, "go", goBin, m.mode, state)
				}
				bloodRes := runExitCase(t, "blood", bloodBin, m.mode, state)

				if goRes.status != m.want {
					t.Fatalf("go status = %s, want %s", goRes.status, m.want)
				}
				if bloodRes.status != m.want {
					t.Fatalf("blood status = %s, want %s", bloodRes.status, m.want)
				}
				compareStatus(t, "status", goRes.status, bloodRes.status)
				compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
				compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.stdout, bloodRes.stdout)
				compareStringSlices(t, "persisted database", goRes.side, bloodRes.side, goRes.db, bloodRes.db)
				compareStringSlices(t, "call metrics", goRes.side, bloodRes.side, goRes.metric, bloodRes.metric)

				wantMetrics := 3
				if state == "running_bash" && m.mode == "eof" {
					wantMetrics = 4
				}
				if len(goRes.metric) != wantMetrics {
					t.Fatalf("go metric count = %d, want %d", len(goRes.metric), wantMetrics)
				}
				if len(bloodRes.metric) != wantMetrics {
					t.Fatalf("blood metric count = %d, want %d", len(bloodRes.metric), wantMetrics)
				}
				// The persisted snapshot must actually exercise the four stores:
				// sessions/tool_stats/bounce_stats/read_registry and the metrics log.
				joined := strings.Join(goRes.db, "\n")
				for _, table := range []string{"sessions:", "tool_stats:", "bounce_stats:", "read_registry:"} {
					if !strings.Contains(joined, table) {
						t.Fatalf("go database snapshot missing %s\n%s", table, joined)
					}
				}
				if !strings.Contains(joined, `"read"`) || !strings.Contains(joined, `".txt"`) {
					t.Fatalf("go database snapshot missing read/bounce rows\n%s", joined)
				}
			})
		}
	}
}
