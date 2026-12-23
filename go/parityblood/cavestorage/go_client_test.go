//go:build parityblood

package cavestorage

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

type caller interface {
	call(fn string, args map[string]any, out any) error
	callRaw(fn string, args map[string]any) (probeEnvelope, error)
}

type goClient struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	errLog string
	ef     *os.File
	mu     sync.Mutex
	closed bool
}

func startGoClient(t *testing.T, st *testState) *goClient {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(st.env(), "CAVE_STORAGE_HELPER=json")
	ef, err := os.CreateTemp(st.root, "go-helper-stderr-*.log")
	if err != nil {
		t.Fatalf("create helper stderr file: %v", err)
	}
	cmd.Stderr = ef
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = ef.Close()
		t.Fatalf("stdin pipe: %v", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = ef.Close()
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		_ = ef.Close()
		t.Fatalf("start go helper: %v", err)
	}
	gc := &goClient{
		t: t, cmd: cmd, stdin: stdin,
		stdout: bufio.NewReaderSize(stdoutPipe, 256*1024),
		errLog: ef.Name(), ef: ef,
	}
	t.Cleanup(func() { gc.close() })
	return gc
}

func (g *goClient) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	g.closed = true
	_ = g.stdin.Close()
	done := make(chan struct{})
	go func() {
		_ = g.cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		_ = g.cmd.Process.Kill()
		<-done
	}
	_ = g.ef.Close()
}

func (g *goClient) stderrText() string {
	b, _ := os.ReadFile(g.errLog)
	return string(b)
}

func (g *goClient) callRaw(fn string, args map[string]any) (probeEnvelope, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return probeEnvelope{}, fmt.Errorf("go client closed")
	}
	if args == nil {
		args = map[string]any{}
	}
	payload, err := json.Marshal(map[string]any{"fn": fn, "args": args})
	if err != nil {
		return probeEnvelope{}, err
	}
	payload = append(payload, '\n')
	if _, err := g.stdin.Write(payload); err != nil {
		return probeEnvelope{}, fmt.Errorf("write go helper request %s: %w (stderr=%s)", fn, err, g.stderrText())
	}
	line, err := g.stdout.ReadBytes('\n')
	if err != nil {
		return probeEnvelope{}, fmt.Errorf("read go helper response for %s: %w (stderr=%s)", fn, err, g.stderrText())
	}
	var env probeEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		return probeEnvelope{}, fmt.Errorf("decode go helper envelope for %s: %w: %s", fn, err, string(line))
	}
	return env, nil
}

func (g *goClient) call(fn string, args map[string]any, out any) error {
	env, err := g.callRaw(fn, args)
	if err != nil {
		return err
	}
	if !env.OK {
		return &probeCallError{msg: env.Error}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return fmt.Errorf("unmarshal go helper result for %s (%s): %w", fn, string(env.Result), err)
	}
	return nil
}
