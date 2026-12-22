//go:build parityblood

package hostparity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type mcpClient struct {
	t        *testing.T
	label    string
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	lines    chan string
	stderr   *lockedBuffer
	done     chan error
	writeMu  sync.Mutex
	exited   bool
	waitErr  error
	exitCode int
	env      map[string]string
}

func startMCPClient(t *testing.T, label, bin string, env map[string]string) *mcpClient {
	t.Helper()
	cmd := exec.Command(bin, "mcp")
	cmd.Env = envSlice(env)
	cmd.Dir = repoRoot
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("%s: stdin pipe: %v", label, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("%s: stdout pipe: %v", label, err)
	}
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("%s: start %s: %v", label, bin, err)
	}
	client := &mcpClient{
		t:      t,
		label:  label,
		cmd:    cmd,
		stdin:  stdin,
		lines:  make(chan string, 1024),
		stderr: stderr,
		done:   make(chan error, 1),
		env:    env,
	}
	go func() {
		reader := bufio.NewReaderSize(stdout, 4*1024*1024)
		for {
			line, err := reader.ReadString('\n')
			if line != "" {
				client.lines <- strings.TrimRight(line, "\r\n")
			}
			if err != nil {
				close(client.lines)
				return
			}
		}
	}()
	go func() {
		client.done <- cmd.Wait()
	}()
	t.Cleanup(func() { client.Close() })
	return client
}

func (c *mcpClient) Close() {
	if c == nil {
		return
	}
	_ = c.stdin.Close()
	if c.exited {
		return
	}
	select {
	case err := <-c.done:
		c.exited = true
		c.waitErr = err
		if c.cmd.ProcessState != nil {
			c.exitCode = c.cmd.ProcessState.ExitCode()
		}
	case <-time.After(4 * time.Second):
		_ = c.cmd.Process.Kill()
		select {
		case err := <-c.done:
			c.exited = true
			c.waitErr = err
			if c.cmd.ProcessState != nil {
				c.exitCode = c.cmd.ProcessState.ExitCode()
			}
		case <-time.After(2 * time.Second):
		}
		c.t.Errorf("%s: server did not exit on cleanup; killed pid %d", c.label, c.cmd.Process.Pid)
	}
}

func (c *mcpClient) WaitExit(timeout time.Duration) int {
	c.t.Helper()
	if c.exited {
		return c.exitCode
	}
	select {
	case err := <-c.done:
		c.exited = true
		c.waitErr = err
		if c.cmd.ProcessState != nil {
			c.exitCode = c.cmd.ProcessState.ExitCode()
		}
		return c.exitCode
	case <-time.After(timeout):
		_ = c.cmd.Process.Kill()
		<-c.done
		c.t.Fatalf("%s: server did not exit within %s (stderr=%q)", c.label, timeout, c.stderr.String())
		return -1
	}
}

func (c *mcpClient) WriteRaw(data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err := c.stdin.Write(data)
	return err
}

func (c *mcpClient) SendRawJSON(data []byte) error {
	return c.WriteRaw(append(append([]byte(nil), data...), '\n'))
}

func (c *mcpClient) Send(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		c.t.Fatalf("%s: marshal request: %v", c.label, err)
	}
	return c.SendRawJSON(data)
}

func (c *mcpClient) collectAfterExit(timeout time.Duration) []map[string]any {
	c.t.Helper()
	deadline := time.Now().Add(timeout)
	out := []map[string]any{}
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			c.t.Fatalf("%s: stdout did not close within %s", c.label, timeout)
		}
		select {
		case line, ok := <-c.lines:
			if !ok {
				return out
			}
			var parsed map[string]any
			if err := json.Unmarshal([]byte(line), &parsed); err != nil {
				c.t.Fatalf("%s: stdout contained non-JSON line %q: %v", c.label, line, err)
			}
			if parsed["jsonrpc"] != "2.0" {
				c.t.Fatalf("%s: non-protocol JSON on stdout: %q", c.label, line)
			}
			out = append(out, parsed)
		case <-time.After(remaining):
			c.t.Fatalf("%s: stdout did not close within %s", c.label, timeout)
		}
	}
}

func processVMHWMKB(t *testing.T, pid int) int {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		t.Fatalf("read /proc/%d/status: %v", pid, err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				t.Fatalf("unexpected VmHWM line %q", line)
			}
			kb, err := strconv.Atoi(fields[1])
			if err != nil {
				t.Fatalf("parse VmHWM %q: %v", line, err)
			}
			return kb
		}
	}
	t.Fatalf("/proc/%d/status has no VmHWM line", pid)
	return 0
}

type latencyStats struct {
	P50   time.Duration
	P90   time.Duration
	P99   time.Duration
	Max   time.Duration
	Over5 int
	Count int
}

func percentileDuration(sorted []time.Duration, percent int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := (len(sorted)*percent+99)/100 - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func summarizeLatencies(values []time.Duration) latencyStats {
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	stats := latencyStats{Count: len(sorted)}
	if len(sorted) == 0 {
		return stats
	}
	stats.P50 = percentileDuration(sorted, 50)
	stats.P90 = percentileDuration(sorted, 90)
	stats.P99 = percentileDuration(sorted, 99)
	stats.Max = sorted[len(sorted)-1]
	for _, value := range sorted {
		if value > 5*time.Millisecond {
			stats.Over5++
		}
	}
	return stats
}

func processCPUSeconds(t *testing.T, pid int) float64 {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		t.Fatalf("read /proc/%d/stat: %v", pid, err)
	}
	text := string(data)
	idx := strings.LastIndex(text, ") ")
	if idx < 0 {
		t.Fatalf("unexpected /proc/%d/stat %q", pid, text)
	}
	fields := strings.Fields(text[idx+2:])
	if len(fields) <= 13 {
		t.Fatalf("/proc/%d/stat too short: %q", pid, text)
	}
	utime, err := strconv.ParseInt(fields[11], 10, 64)
	if err != nil {
		t.Fatalf("parse utime: %v", err)
	}
	stime, err := strconv.ParseInt(fields[12], 10, 64)
	if err != nil {
		t.Fatalf("parse stime: %v", err)
	}
	ticks := 100.0
	if hz := os.Getenv("CLK_TCK"); hz != "" {
		if parsed, err := strconv.ParseFloat(hz, 64); err == nil && parsed > 0 {
			ticks = parsed
		}
	}
	return float64(utime+stime) / ticks
}

func (c *mcpClient) recvMaybe(timeout time.Duration) (map[string]any, string, bool) {
	c.t.Helper()
	select {
	case line, ok := <-c.lines:
		if !ok {
			return nil, "", false
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(line), &parsed); err != nil {
			c.t.Fatalf("%s: stdout contained non-JSON line %q: %v (stderr=%q)", c.label, line, err, c.stderr.String())
		}
		if parsed["jsonrpc"] != "2.0" {
			c.t.Fatalf("%s: non-protocol JSON on stdout: %q", c.label, line)
		}
		return parsed, line, true
	case <-time.After(timeout):
		return nil, "", false
	}
}

func (c *mcpClient) Recv(timeout time.Duration) (map[string]any, string) {
	c.t.Helper()
	msg, line, ok := c.recvMaybe(timeout)
	if !ok {
		c.t.Fatalf("%s: timed out waiting for response (stderr=%q)", c.label, c.stderr.String())
	}
	return msg, line
}

func (c *mcpClient) RecvID(id any, timeout time.Duration) (map[string]any, string) {
	c.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			c.t.Fatalf("%s: timed out waiting for response id %v (stderr=%q)", c.label, id, c.stderr.String())
		}
		msg, line := c.Recv(remaining)
		if idEqual(msg["id"], id) {
			return msg, line
		}
		c.t.Fatalf("%s: unexpected response id %v while waiting for %v: %s", c.label, msg["id"], id, line)
	}
}

func idEqual(a, b any) bool {
	if af, ok := a.(float64); ok {
		if bf, okB := b.(float64); okB {
			return af == bf
		}
		if bi, okB := b.(int); okB {
			return af == float64(bi)
		}
		return false
	}
	if ai, ok := a.(int); ok {
		if bf, okB := b.(float64); okB {
			return float64(ai) == bf
		}
		if bi, okB := b.(int); okB {
			return ai == bi
		}
		return false
	}
	return reflect.DeepEqual(a, b)
}

func (c *mcpClient) Initialize(version string, id any) map[string]any {
	c.t.Helper()
	err := c.Send(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "parity", "version": "0"},
		},
	})
	if err != nil {
		c.t.Fatalf("%s: initialize write: %v", c.label, err)
	}
	resp, line := c.Recv(6 * time.Second)
	result, ok := resp["result"].(map[string]any)
	if !ok {
		c.t.Fatalf("%s: initialize response missing result: %s", c.label, line)
	}
	if err := c.Send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		c.t.Fatalf("%s: initialized write: %v", c.label, err)
	}
	return result
}

func (c *mcpClient) Call(id any, method string, params any) (map[string]any, string) {
	c.t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := c.Send(req); err != nil {
		c.t.Fatalf("%s: write %s: %v", c.label, method, err)
	}
	return c.Recv(10 * time.Second)
}

func (c *mcpClient) ToolCall(id any, name string, args map[string]any) (map[string]any, string) {
	c.t.Helper()
	return c.Call(id, "tools/call", map[string]any{"name": name, "arguments": args})
}

func compareResponses(t *testing.T, label string, goResp, bloodResp map[string]any) {
	t.Helper()
	if !reflect.DeepEqual(goResp, bloodResp) {
		gj, _ := json.Marshal(goResp)
		bj, _ := json.Marshal(bloodResp)
		t.Fatalf("%s mismatch\n go:    %s\n blood: %s", label, gj, bj)
	}
}

func extractToolText(t *testing.T, resp map[string]any) string {
	t.Helper()
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("tool response missing result: %#v", resp)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("tool response missing content: %#v", resp)
	}
	block, ok := content[0].(map[string]any)
	if !ok {
		t.Fatalf("tool content block not object: %#v", resp)
	}
	text, _ := block["text"].(string)
	return text
}

func fdCount(t *testing.T, pid int) int {
	t.Helper()
	entries, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		t.Fatalf("read /proc/%d/fd: %v", pid, err)
	}
	return len(entries)
}

func waitForCondition(t *testing.T, timeout time.Duration, label string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if check() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", label)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitForStderrContains(t *testing.T, client *mcpClient, want string) {
	t.Helper()
	waitForCondition(t, 3*time.Second, client.label+" stderr contains "+want, func() bool {
		return strings.Contains(client.stderr.String(), want)
	})
}
