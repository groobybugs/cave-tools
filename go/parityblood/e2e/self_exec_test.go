//go:build parityblood

// Regression tests for a running MCP server whose executable path is renamed,
// replaced, or deleted. Linux self-reexec uses /proc/self/exe so search, shell
// jobs and daemon launch survive; daemon launch prefers a replacement at the
// original path when one exists.
package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type selfSide struct {
	side       *side
	exe        string
	controller string
	marker     string
}

func newSelfSide(t *testing.T, label, binary string, daemon bool) *selfSide {
	t.Helper()
	s := newSide(t, label, binary, nil, fixtureSpec{Files: map[string]fixtureFile{
		"a.txt":    {Content: "needle here\n"},
		"sub/b.md": {Content: "markdown needle\n"},
	}})
	dir := t.TempDir()
	exe := filepath.Join(dir, "cave")
	copyExecutable(t, binary, exe)
	controller := filepath.Join(dir, "controller")
	copyExecutable(t, binary, controller)
	env := selfEnv(s, daemon, nil)
	if daemon {
		t.Cleanup(func() { stopSelfDaemon(controller, s, env) })
	}
	return &selfSide{side: s, exe: exe, controller: controller, marker: filepath.Join(dir, "invoked")}
}

func selfEnv(s *side, daemon bool, extra map[string]string) map[string]string {
	merged := map[string]string{
		"CAVE_TOOLS_PROFILE":           "full",
		"CAVE_TOOLS_DAEMON_IDLE_MS":    "60000",
		"CAVE_TOOLS_DAEMON_BUILD_FILE": fakeBuildFile,
	}
	if daemon {
		merged["CAVE_TOOLS_DAEMON"] = "1"
	}
	for k, v := range extra {
		merged[k] = v
	}
	return s.baseEnv(merged)
}

func copyExecutable(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read executable %s: %v", src, err)
	}
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		t.Fatalf("write executable %s: %v", dst, err)
	}
	if err := os.Chmod(dst, 0o755); err != nil {
		t.Fatalf("chmod executable %s: %v", dst, err)
	}
}

func replaceWithWrapper(t *testing.T, self *selfSide) {
	t.Helper()
	tmp := self.exe + ".new"
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> '%s'\nexec '%s' \"$@\"\n", self.marker, self.controller)
	if err := os.WriteFile(tmp, []byte(script), 0o755); err != nil {
		t.Fatalf("write wrapper: %v", err)
	}
	if err := os.Rename(tmp, self.exe); err != nil {
		t.Fatalf("replace executable: %v", err)
	}
}

func stopSelfDaemon(controller string, s *side, env map[string]string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, controller, "daemon", "stop")
	cmd.Dir = s.root
	cmd.Env = flattenEnv(cleanEnv(env))
	_ = cmd.Run()
}

func startSelfMCP(t *testing.T, self *selfSide, daemon bool) *mcpProcess {
	t.Helper()
	proc := startMCP(t, self.exe, nil, self.side.root, selfEnv(self.side, daemon, nil))
	line := proc.exchangeRaw(t, initializeFrame())
	if decodeMCPLine(t, line)["result"] == nil {
		t.Fatalf("initialize failed: %s", line)
	}
	proc.write(t, initializedNotification())
	return proc
}

func selfMCPCall(t *testing.T, proc *mcpProcess, id int, tool string, args map[string]any) (string, bool) {
	t.Helper()
	line := proc.exchangeRaw(t, callFrame(id, tool, args, nil))
	msg := decodeMCPLine(t, line)
	if msg["error"] != nil {
		t.Fatalf("%s JSON-RPC error: %s", tool, line)
	}
	result, _ := msg["result"].(map[string]any)
	isError, _ := result["isError"].(bool)
	return mcpResultText(t, line), isError
}

type selfToolOutputs struct {
	Grep   string
	Find   string
	Bash   string
	Start  string
	Status string
	PID    int64
}

func parseStartPID(text string) int64 {
	for _, line := range strings.Split(text, "\n") {
		if value, ok := strings.CutPrefix(line, "pid: "); ok {
			var pid int64
			_, _ = fmt.Sscanf(value, "%d", &pid)
			return pid
		}
	}
	return 0
}

func parseStartJobID(t *testing.T, text string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if value, ok := strings.CutPrefix(line, "jobId: "); ok && value != "" {
			return value
		}
	}
	t.Fatalf("bash_start output missing jobId:\n%s", text)
	return ""
}

func runSelfToolSuite(t *testing.T, self *selfSide, proc *mcpProcess, idBase int) selfToolOutputs {
	t.Helper()
	out := selfToolOutputs{}
	callOK := func(id int, tool string, args map[string]any) string {
		t.Helper()
		text, isErr := selfMCPCall(t, proc, id, tool, args)
		if isErr {
			t.Fatalf("%s returned error: %s", tool, text)
		}
		return text
	}
	out.Grep = callOK(idBase, "cave__grep", map[string]any{"pattern": "needle", "path": "a.txt"})
	if out.Grep != "a.txt:1: needle here" {
		t.Fatalf("grep output = %q", out.Grep)
	}
	out.Find = callOK(idBase+1, "cave__find", map[string]any{"pattern": "*.md", "path": "."})
	if out.Find != "sub/b.md" {
		t.Fatalf("find output = %q", out.Find)
	}
	out.Bash = callOK(idBase+2, "cave__bash", map[string]any{"command": "printf 'shell-ok'", "description": "self test"})
	if out.Bash != "shell-ok" {
		t.Fatalf("bash output = %q", out.Bash)
	}
	out.Start = callOK(idBase+3, "cave__bash_start", map[string]any{"command": "printf 'job-ok'", "description": "self test job"})
	if !strings.HasPrefix(out.Start, "Background job started: self test job\n") {
		t.Fatalf("bash_start output = %q", out.Start)
	}
	out.PID = parseStartPID(out.Start)
	if out.PID <= 0 {
		t.Fatalf("bash_start pid = %d:\n%s", out.PID, out.Start)
	}
	jobID := parseStartJobID(t, out.Start)
	deadline := time.Now().Add(15 * time.Second)
	for {
		status, isErr := selfMCPCall(t, proc, idBase+4, "cave__bash_status", map[string]any{"jobId": jobID, "wait": 5, "tail_lines": 10})
		if isErr {
			t.Fatalf("bash_status error: %s", status)
		}
		out.Status = status
		if strings.Contains(status, "exited (code 0)") && strings.Contains(status, "job-ok") {
			break
		}
		if strings.Contains(status, "lost") {
			t.Fatalf("job lost:\n%s", status)
		}
		if time.Now().After(deadline) {
			t.Fatalf("job did not exit 0:\n%s", status)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return out
}

func normalizeSelfOutputs(s *side, out selfToolOutputs) selfToolOutputs {
	norm := func(text string) string {
		text = s.normalize(text)
		text = normalizeLiveJobFields(text)
		return strings.ReplaceAll(text, s.claude, "<CLAUDE>")
	}
	return selfToolOutputs{
		Grep:   norm(out.Grep),
		Find:   norm(out.Find),
		Bash:   norm(out.Bash),
		Start:  norm(out.Start),
		Status: norm(out.Status),
	}
}

func compareSelfOutputs(t *testing.T, refSide, candSide *side, ref, cand selfToolOutputs) {
	t.Helper()
	gotGo := normalizeSelfOutputs(refSide, ref)
	gotBlood := normalizeSelfOutputs(candSide, cand)
	if gotGo != gotBlood {
		t.Fatalf("self-exec outputs differ after mutation\n go:    %#v\n blood: %#v", gotGo, gotBlood)
	}
}

func runSelfMutationPair(t *testing.T, mode string, daemon bool) {
	t.Helper()
	ref := newSelfSide(t, "go", goBin, daemon)
	cand := newSelfSide(t, "blood", bloodBin, daemon)
	refMCP := startSelfMCP(t, ref, daemon)
	candMCP := startSelfMCP(t, cand, daemon)
	switch mode {
	case "rename":
		if err := os.Rename(ref.exe, ref.exe+".moved"); err != nil {
			t.Fatalf("rename go executable: %v", err)
		}
		if err := os.Rename(cand.exe, cand.exe+".moved"); err != nil {
			t.Fatalf("rename blood executable: %v", err)
		}
	case "replace":
		replaceWithWrapper(t, ref)
		replaceWithWrapper(t, cand)
	default:
		t.Fatalf("unknown mutation %q", mode)
	}
	refOut := runSelfToolSuite(t, ref, refMCP, 10)
	candOut := runSelfToolSuite(t, cand, candMCP, 10)
	compareSelfOutputs(t, ref.side, cand.side, refOut, candOut)
	if daemon {
		for label, self := range map[string]*selfSide{"go": ref, "blood": cand} {
			status := runCommandOutcome(t, self.controller, nil, self.side.root, selfEnv(self.side, true, nil), "", "daemon", "status")
			if status.code != 0 || !strings.Contains(status.stdout, "running") {
				t.Fatalf("%s daemon not running after %s: %+v", label, mode, status)
			}
			if mode == "replace" {
				data, err := os.ReadFile(self.marker)
				if err != nil || len(strings.TrimSpace(string(data))) == 0 {
					t.Fatalf("%s daemon launch did not use replacement at original path (marker=%q err=%v)", label, data, err)
				}
			}
		}
	}
	_ = refMCP.stop(t, 5*time.Second)
	_ = candMCP.stop(t, 5*time.Second)
}

func TestServerBinaryRenamedOrReplaced(t *testing.T) {
	for _, mode := range []string{"rename", "replace"} {
		for _, daemon := range []bool{false, true} {
			mode, daemon := mode, daemon
			name := fmt.Sprintf("self-exec/%s/direct=%v", mode, !daemon)
			runCase(t, name, func(t *testing.T) {
				runSelfMutationPair(t, mode, daemon)
			})
		}
	}
}

func TestJobWorkerStartFailureReturnsError(t *testing.T) {
	runCase(t, "self-exec/job-start-failure", func(t *testing.T) {
		s := newSide(t, "blood", bloodBin, nil, fixtureSpec{Files: map[string]fixtureFile{
			"a.txt": {Content: "needle here\n"},
		}})
		env := map[string]string{"CAVE_TOOLS_TEST_JOB_EXECUTABLE": "/bin/true"}
		out := s.run(t, []string{"bash_start", "--command", "echo hi", "--description", "fails"}, "", env)
		if out.code == 0 {
			t.Fatalf("bash_start with failing supervisor succeeded: %+v", out)
		}
		if strings.Contains(out.stdout, "Background job started") || strings.Contains(out.stdout, "pid: 0") || strings.Contains(out.stderr, "pid: 0") {
			t.Fatalf("bash_start reported started with pid 0: %+v", out)
		}
		if !strings.Contains(out.stderr, "Failed to start background job:") {
			t.Fatalf("bash_start stderr missing failure: %+v", out)
		}
	})
}

func TestServerBinaryDeleted(t *testing.T) {
	for _, daemon := range []bool{false, true} {
		daemon := daemon
		name := fmt.Sprintf("self-exec/delete/direct=%v", !daemon)
		runCase(t, name, func(t *testing.T) {
			cand := newSelfSide(t, "blood", bloodBin, daemon)
			proc := startSelfMCP(t, cand, daemon)
			if err := os.Remove(cand.exe); err != nil {
				t.Fatalf("delete running executable: %v", err)
			}
			if _, err := os.Stat(cand.exe); !os.IsNotExist(err) {
				t.Fatalf("executable still exists: %v", err)
			}
			out := runSelfToolSuite(t, cand, proc, 20)
			if out.PID <= 0 || strings.Contains(out.Start, "pid: 0") {
				t.Fatalf("deleted binary job start pid invalid: %s", out.Start)
			}
			if daemon {
				status := runCommandOutcome(t, cand.controller, nil, cand.side.root, selfEnv(cand.side, true, nil), "", "daemon", "status")
				if status.code != 0 || !strings.Contains(status.stdout, "running") {
					t.Fatalf("blood daemon not running after delete: %+v", status)
				}
			}
			_ = proc.stop(t, 5*time.Second)
		})
	}
}
