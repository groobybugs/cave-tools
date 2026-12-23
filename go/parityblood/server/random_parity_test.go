//go:build parityblood

package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type randomOp struct {
	kind           string
	rel            string
	limit          int
	expectResponse bool
}

type randomPlan struct {
	files      map[string]string
	ops        []randomOp
	chunkSizes []int
}

func makeRandomPlan(seed int64) randomPlan {
	rng := rand.New(rand.NewSource(seed))
	words := []string{"alpha", "beta", "gamma", "token", "needle", "delta", "café", "日本"}
	pick := func() string { return words[rng.Intn(len(words))] }
	files := map[string]string{}
	for f := 0; f < 2; f++ {
		var b strings.Builder
		lineCount := 4 + rng.Intn(10)
		for line := 0; line < lineCount; line++ {
			parts := make([]string, 0, 3)
			for p := 0; p < 1+rng.Intn(4); p++ {
				parts = append(parts, pick())
			}
			fmt.Fprintf(&b, "%s %d\n", strings.Join(parts, " "), line+1)
		}
		files[fmt.Sprintf("rnd%d.txt", f)] = b.String()
	}

	count := 8 + rng.Intn(5)
	ops := make([]randomOp, 0, count)
	for i := 0; i < count; i++ {
		switch n := rng.Intn(10); {
		case n < 2:
			ops = append(ops, randomOp{kind: "ping", expectResponse: true})
		case n < 8:
			ops = append(ops, randomOp{
				kind:           "read",
				rel:            fmt.Sprintf("rnd%d.txt", rng.Intn(2)),
				limit:          1 + rng.Intn(8),
				expectResponse: true,
			})
		case n == 8:
			ops = append(ops, randomOp{kind: "ls", limit: 1 + rng.Intn(10), expectResponse: true})
		default:
			ops = append(ops, randomOp{kind: "notification", expectResponse: false})
		}
	}
	chunks := make([]int, 64)
	for i := range chunks {
		chunks[i] = 1 + rng.Intn(257)
	}
	return randomPlan{files: files, ops: ops, chunkSizes: chunks}
}

func buildRandomRequest(t *testing.T, s *side, op randomOp, id int) []byte {
	t.Helper()
	var request map[string]any
	switch op.kind {
	case "ping":
		request = map[string]any{"jsonrpc": "2.0", "id": id, "method": "ping"}
	case "read":
		request = map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "cave__read",
				"arguments": map[string]any{"file_path": filepath.Join(s.cwd, op.rel), "limit": op.limit},
				"_meta":     map[string]any{"sessionID": "rnd-session"},
			},
		}
	case "ls":
		request = map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "cave__ls",
				"arguments": map[string]any{"path": s.cwd, "limit": op.limit},
				"_meta":     map[string]any{"sessionID": "rnd-session"},
			},
		}
	case "notification":
		request = map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}
	default:
		t.Fatalf("unknown random op %q", op.kind)
	}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("marshal random request: %v", err)
	}
	var payload bytes.Buffer
	payload.Write(data)
	payload.WriteByte('\n')
	return payload.Bytes()
}

func runRandomSide(t *testing.T, label, binary string, seed int64) inputResult {
	t.Helper()
	plan := makeRandomPlan(seed)
	s := newSide(t, label, binary)
	for name, content := range plan.files {
		s.writeCWD(name, content)
	}
	p := startServer(t, s, []string{"mcp"}, nil)
	initial := p.initialize(t)
	nextID := 2
	responseCount := 0
	chunkIndex := 0
	var lines []string
	for _, op := range plan.ops {
		id := 0
		if op.expectResponse {
			id = nextID
			nextID++
			responseCount++
		}
		payload := buildRandomRequest(t, s, op, id)
		offset := 0
		for offset < len(payload) {
			size := plan.chunkSizes[chunkIndex%len(plan.chunkSizes)]
			chunkIndex++
			end := offset + size
			if end > len(payload) {
				end = len(payload)
			}
			if err := p.writeRaw(payload[offset:end]); err != nil {
				t.Fatalf("%s random write at %d: %v", label, offset, err)
			}
			offset = end
		}
		if op.expectResponse {
			line := p.recvLine(t, 5*time.Second)
			lines = append(lines, line)
		}
	}
	sorted := sortedResponses(t, label, lines, 2, responseCount+1)
	return closeInputResult(t, p, s, sorted, initial)
}

func TestSeededRandomWireParity(t *testing.T) {
	const iterations = 12
	for i := 0; i < iterations; i++ {
		i := i
		t.Run(fmt.Sprintf("case_%02d", i), func(t *testing.T) {
			seed := int64(0x5eed2026) + int64(i)*7919
			goRes := runRandomSide(t, "go", goBin, seed)
			bloodRes := runRandomSide(t, "blood", bloodBin, seed)
			compareInputResults(t, goRes, bloodRes)
		})
	}
}
