//go:build parityblood

package server

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func readThreadContextSwitches(t *testing.T, pid int) map[string]int64 {
	t.Helper()
	taskDir := fmt.Sprintf("/proc/%d/task", pid)
	entries, err := os.ReadDir(taskDir)
	if err != nil {
		t.Fatalf("read %s: %v", taskDir, err)
	}
	out := make(map[string]int64, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(taskDir, entry.Name(), "status"))
		if err != nil {
			continue // thread exited between ReadDir and ReadFile
		}
		var total int64
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "voluntary_ctxt_switches:") ||
				strings.HasPrefix(line, "nonvoluntary_ctxt_switches:") {
				parts := strings.SplitN(line, ":", 2)
				if len(parts) != 2 {
					continue
				}
				value, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
				if err != nil {
					t.Fatalf("parse %s in %s: %v", line, entry.Name(), err)
				}
				total += value
			}
		}
		out[entry.Name()] = total
	}
	return out
}

func TestIdleContextSwitchCost(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("context switch cost reads /proc/<pid>/task/*/status on Linux")
	}
	s := newSide(t, "blood", bloodBin)
	note := s.writeCWD("note.txt", "idle cost fixture\n")
	p := startServer(t, s, []string{"mcp"}, nil)
	_ = p.initialize(t)
	sendCall(t, p, nil, 2, "cave__read", map[string]any{"file_path": note}, map[string]any{"sessionID": "s1"})

	before := readThreadContextSwitches(t, p.cmd.Process.Pid)
	start := time.Now()
	time.Sleep(10 * time.Second)
	elapsed := time.Since(start)
	select {
	case <-p.exited:
		t.Fatalf("blood server exited during idle measurement: stderr=%q", p.stderr())
	default:
	}
	after := readThreadContextSwitches(t, p.cmd.Process.Pid)

	total := int64(0)
	var perThread []string
	seen := map[string]bool{}
	for tid := range before {
		seen[tid] = true
	}
	for tid := range after {
		seen[tid] = true
	}
	for tid := range seen {
		delta := after[tid] - before[tid]
		total += delta
		perThread = append(perThread, fmt.Sprintf("tid=%s before=%d after=%d delta=%d", tid, before[tid], after[tid], delta))
	}
	if total > 10 {
		t.Fatalf("blood idle context switches over %v = %d, want <= 10 (%s)", elapsed, total, strings.Join(perThread, "; "))
	}

	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	if status.ExitCode != 0 || status.Signaled {
		t.Fatalf("blood exit status = %s, stderr=%q", status, p.stderr())
	}
}
