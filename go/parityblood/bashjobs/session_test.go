//go:build parityblood

package bashjobsparity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// sideSession keeps the Blood probe or Go helper process alive across
// requests, like a real server process (Go's force-kill timer is an in-process
// goroutine; the probe's is a detached helper).
type sideSession struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader *bufio.Reader
	stderr *bytes.Buffer
	closed bool
}

func openSide(t *testing.T, d sideDirs, goSide bool) *sideSession {
	t.Helper()
	bin := probeBin
	helper := false
	if goSide {
		bin = os.Args[0]
		helper = true
	}
	cmd := exec.Command(bin)
	cmd.Dir = d.work
	cmd.Env = sideEnv(d, goSide, helper)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start side: %v", err)
	}
	return &sideSession{
		t:      t,
		cmd:    cmd,
		stdin:  stdin,
		reader: bufio.NewReaderSize(stdout, 16*1024*1024),
		stderr: stderr,
	}
}

func (s *sideSession) call(req map[string]any) sideResponse {
	s.t.Helper()
	line, err := json.Marshal(req)
	if err != nil {
		s.t.Fatalf("marshal request: %v", err)
	}
	if _, err := s.stdin.Write(append(line, '\n')); err != nil {
		s.t.Fatalf("write request: %v (stderr: %s)", err, s.stderr.String())
	}
	respLine, err := s.reader.ReadBytes('\n')
	if err != nil {
		s.t.Fatalf("read response: %v (stderr: %s)", err, s.stderr.String())
	}
	var resp sideResponse
	if err := json.Unmarshal(respLine, &resp); err != nil {
		s.t.Fatalf("decode response %q: %v", string(respLine), err)
	}
	return resp
}

func (s *sideSession) close() {
	if s.closed {
		return
	}
	s.closed = true
	_ = s.stdin.Close()
	if err := s.cmd.Wait(); err != nil {
		s.t.Fatalf("side process exit: %v (stderr: %s)", err, s.stderr.String())
	}
}

func sideCall(t *testing.T, session *sideSession, fn string, args map[string]any) sideResponse {
	t.Helper()
	return session.call(map[string]any{"fn": fn, "args": args})
}

func sideResult(t *testing.T, resp sideResponse) json.RawMessage {
	t.Helper()
	if !resp.Ok {
		t.Fatalf("side error: %s", resp.Error)
	}
	return resp.Result
}

func procGone(pid int) bool {
	if pid <= 0 {
		return true
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	s := string(data)
	i := strings.LastIndexByte(s, ')')
	if i < 0 || i+2 >= len(s) {
		return false
	}
	fields := strings.Fields(s[i+2:])
	if len(fields) == 0 {
		return false
	}
	return fields[0] == "Z" || fields[0] == "X" || fields[0] == "x"
}

func waitProcGone(t *testing.T, pid int, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if procGone(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}
