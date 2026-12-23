//go:build parityblood

package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

type inputResult struct {
	side       *side
	status     procStatus
	stderr     string
	transcript []string
}

func sortedResponses(t *testing.T, label string, lines []string, firstID, lastID int) []string {
	t.Helper()
	want := lastID - firstID + 1
	if len(lines) != want {
		t.Fatalf("%s response count = %d, want %d", label, len(lines), want)
	}
	type item struct {
		id   int
		line string
	}
	items := make([]item, 0, len(lines))
	seen := map[int]bool{}
	for _, line := range lines {
		var msg struct {
			ID *int `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg.ID == nil {
			t.Fatalf("%s invalid response line %q: %v", label, line, err)
		}
		id := *msg.ID
		if id < firstID || id > lastID || seen[id] {
			t.Fatalf("%s response id %d out of range or duplicated", label, id)
		}
		seen[id] = true
		items = append(items, item{id: id, line: line})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].id < items[j].id })
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.line
	}
	return out
}

func closeInputResult(t *testing.T, p *serverProc, s *side, transcript []string, initial string) inputResult {
	t.Helper()
	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	remaining := p.allLines()
	if len(remaining) != 0 {
		t.Fatalf("%s had %d unexpected extra stdout lines", s.label, len(remaining))
	}
	all := append([]string{initial}, transcript...)
	return inputResult{side: s, status: status, stderr: p.stderr(), transcript: all}
}

func runPingBurstSide(t *testing.T, label, binary string) inputResult {
	t.Helper()
	const n = 20000
	s := newSide(t, label, binary)
	p := startServer(t, s, []string{"mcp"}, nil)
	initial := p.initialize(t)
	var payload bytes.Buffer
	for i := 0; i < n; i++ {
		fmt.Fprintf(&payload, `{"jsonrpc":"2.0","id":%d,"method":"ping"}`+"\n", i+2)
	}
	if err := p.writeRaw(payload.Bytes()); err != nil {
		t.Fatalf("%s write ping burst: %v", label, err)
	}
	lines := make([]string, 0, n)
	deadline := time.Now().Add(30 * time.Second)
	for i := 0; i < n; i++ {
		line, err := p.recv(time.Until(deadline))
		if err != nil {
			t.Fatalf("%s ping response %d: %v; stderr=%q", label, i, err, p.stderr())
		}
		lines = append(lines, line)
	}
	sorted := sortedResponses(t, label, lines, 2, n+1)
	return closeInputResult(t, p, s, sorted, initial)
}

func runSixtyMBFramesSide(t *testing.T, label, binary string) inputResult {
	t.Helper()
	const frames = 60
	const frameSize = 1 << 20
	s := newSide(t, label, binary)
	p := startServer(t, s, []string{"mcp"}, nil)
	initial := p.initialize(t)
	pad := strings.Repeat("a", frameSize)
	for i := 0; i < frames; i++ {
		id := i + 2
		header := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"ping","params":{"pad":"`, id)
		trailer := `"}}`
		padLen := frameSize - len(header) - len(trailer)
		if padLen < 0 {
			t.Fatalf("frame header too large: %d", len(header))
		}
		if err := p.writeString(header); err != nil {
			t.Fatalf("%s frame %d header: %v", label, id, err)
		}
		if err := p.writeString(pad[:padLen]); err != nil {
			t.Fatalf("%s frame %d pad: %v", label, id, err)
		}
		if err := p.writeString(trailer + "\n"); err != nil {
			t.Fatalf("%s frame %d trailer: %v", label, id, err)
		}
	}
	lines := make([]string, 0, frames)
	deadline := time.Now().Add(30 * time.Second)
	for i := 0; i < frames; i++ {
		line, err := p.recv(time.Until(deadline))
		if err != nil {
			t.Fatalf("%s 1MB frame response %d: %v; stderr=%q", label, i, err, p.stderr())
		}
		lines = append(lines, line)
	}
	sorted := sortedResponses(t, label, lines, 2, frames+1)
	return closeInputResult(t, p, s, sorted, initial)
}

func runThirtyMBFrameSide(t *testing.T, label, binary string) inputResult {
	t.Helper()
	const frameSize = 30 << 20
	s := newSide(t, label, binary)
	p := startServer(t, s, []string{"mcp"}, nil)
	initial := p.initialize(t)
	header := `{"jsonrpc":"2.0","id":2,"method":"ping","params":{"pad":"`
	trailer := `"}}` + "\n"
	padLen := frameSize - len(header) - len(trailer)
	pad := strings.Repeat("a", padLen)
	writeDone := make(chan error, 1)
	go func() {
		err := p.writeString(header)
		if err == nil {
			err = p.writeString(pad)
		}
		if err == nil {
			err = p.writeString(trailer)
		}
		writeDone <- err
	}()
	status := p.waitExit(t, 15*time.Second)
	select {
	case <-writeDone:
	case <-time.After(3 * time.Second):
		t.Fatalf("%s 30MB write did not unblock after server exit", label)
	}
	remaining := p.allLines()
	all := append([]string{initial}, remaining...)
	if status.ExitCode != 1 || status.Signaled {
		t.Fatalf("%s 30MB frame status = %s, want exit 1; stderr=%q", label, status, p.stderr())
	}
	if !strings.Contains(p.stderr(), "Fatal error: inbound JSON-RPC frame exceeded the configured maximum line length") {
		t.Fatalf("%s 30MB stderr = %q", label, p.stderr())
	}
	return inputResult{side: s, status: status, stderr: p.stderr(), transcript: all}
}

func runSplitFrameSide(t *testing.T, label, binary string) inputResult {
	t.Helper()
	s := newSide(t, label, binary)
	p := startServer(t, s, []string{"mcp"}, nil)
	initial := p.initialize(t)
	padSize := 256 << 10
	header := `{"jsonrpc":"2.0","id":2,"method":"ping","params":{"pad":"`
	trailer := `"}}` + "\n"
	frame := header + strings.Repeat("b", padSize) + trailer
	chunkSizes := []int{1, 2, 3, 5, 7, 11, 13, 17, 19, 23, 29, 31, 37, 41, 43, 47, 53, 59, 61, 67, 71, 73, 79, 83, 89, 97, 101, 103, 107, 109, 113, 127, 131, 137, 139, 149, 151, 157, 163, 167, 173, 179, 181, 191, 193, 197, 199, 211, 223, 227, 229, 233, 239, 241, 251, 257, 263, 269, 271, 277, 281, 283, 293, 307, 311, 313, 317, 331, 337, 347, 349, 353, 359, 367, 373, 379, 383, 389, 397, 401, 409, 419, 421, 431, 433, 439, 443, 449, 457, 461, 463, 467, 479, 487, 491, 499, 503, 509, 521, 523, 541}
	offset := 0
	chunkIndex := 0
	for offset < len(frame) {
		size := chunkSizes[chunkIndex%len(chunkSizes)]
		chunkIndex++
		end := offset + size
		if end > len(frame) {
			end = len(frame)
		}
		if err := p.writeString(frame[offset:end]); err != nil {
			t.Fatalf("%s split frame write at %d: %v", label, offset, err)
		}
		offset = end
		if chunkIndex%50 == 0 {
			time.Sleep(time.Millisecond)
		}
	}
	line := p.recvLine(t, 5*time.Second)
	if len(line) == 0 {
		t.Fatalf("%s split frame got empty response", label)
	}
	sorted := sortedResponses(t, label, []string{line}, 2, 2)
	return closeInputResult(t, p, s, sorted, initial)
}

func TestInputStressParity(t *testing.T) {
	t.Run("20000_pings_one_burst", func(t *testing.T) {
		goRes := runPingBurstSide(t, "go", goBin)
		bloodRes := runPingBurstSide(t, "blood", bloodBin)
		compareInputResults(t, goRes, bloodRes)
	})
	t.Run("60_frames_of_1mb", func(t *testing.T) {
		goRes := runSixtyMBFramesSide(t, "go", goBin)
		bloodRes := runSixtyMBFramesSide(t, "blood", bloodBin)
		compareInputResults(t, goRes, bloodRes)
	})
	t.Run("one_frame_of_30mb", func(t *testing.T) {
		goRes := runThirtyMBFrameSide(t, "go", goBin)
		bloodRes := runThirtyMBFrameSide(t, "blood", bloodBin)
		compareInputResults(t, goRes, bloodRes)
	})
	t.Run("frame_split_many_small_writes", func(t *testing.T) {
		goRes := runSplitFrameSide(t, "go", goBin)
		bloodRes := runSplitFrameSide(t, "blood", bloodBin)
		compareInputResults(t, goRes, bloodRes)
	})
}

func compareInputResults(t *testing.T, goRes, bloodRes inputResult) {
	t.Helper()
	compareStatus(t, "status", goRes.status, bloodRes.status)
	compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
	compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.transcript, bloodRes.transcript)
}
