//go:build parityblood

package hostparity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const bootLine = "Cave Tools MCP server running on stdio"

func startPair(t *testing.T) (*mcpClient, *mcpClient) {
	t.Helper()
	goEnv := mcpEnv(t)
	goEnv["PARITY_MCP_ENV"] = "hello-mcp-env"
	bloodEnv := mcpEnv(t)
	bloodEnv["PARITY_MCP_ENV"] = "hello-mcp-env"
	goClient := startMCPClient(t, "go", goBinary, goEnv)
	bloodClient := startMCPClient(t, "blood", bloodBin, bloodEnv)
	return goClient, bloodClient
}

func TestMCPInitializePingToolsAndErrors(t *testing.T) {
	goClient, bloodClient := startPair(t)

	goInit := goClient.Initialize("2025-06-18", 1)
	bloodInit := bloodClient.Initialize("2025-06-18", 1)
	if !reflect.DeepEqual(goInit, bloodInit) {
		t.Fatalf("initialize mismatch\n go:    %#v\n blood: %#v", goInit, bloodInit)
	}
	if goInit["protocolVersion"] != "2025-06-18" {
		t.Fatalf("go protocolVersion = %v", goInit["protocolVersion"])
	}

	for _, tc := range []struct {
		label string
		id    any
	}{
		{"numeric id", 2},
		{"string id", "abc"},
		{"unicode id", "\U0001F600"},
	} {
		goResp, _ := goClient.Call(tc.id, "ping", nil)
		bloodResp, _ := bloodClient.Call(tc.id, "ping", nil)
		compareResponses(t, tc.label, goResp, bloodResp)
		if goResp["result"] == nil {
			t.Fatalf("%s ping missing result: %#v", tc.label, goResp)
		}
	}

	goList, _ := goClient.Call(3, "tools/list", map[string]any{})
	bloodList, _ := bloodClient.Call(3, "tools/list", map[string]any{})
	goResult := goList["result"].(map[string]any)
	bloodResult := bloodList["result"].(map[string]any)
	var goBash map[string]any
	for _, item := range goResult["tools"].([]any) {
		tool := item.(map[string]any)
		if tool["name"] == "cave__bash" {
			goBash = tool
		}
	}
	if goBash == nil {
		t.Fatal("go tools/list has no cave__bash")
	}
	bloodTools := bloodResult["tools"].([]any)
	if len(bloodTools) != 1 {
		t.Fatalf("blood tools/list advertised %d tools, want only cave__bash", len(bloodTools))
	}
	if !reflect.DeepEqual(goBash, bloodTools[0].(map[string]any)) {
		gj, _ := json.Marshal(goBash)
		bj, _ := json.Marshal(bloodTools[0])
		t.Fatalf("cave__bash schema mismatch\n go:    %s\n blood: %s", gj, bj)
	}

	errorCases := []struct {
		label string
		req   map[string]any
	}{
		{"unknown method", map[string]any{"jsonrpc": "2.0", "id": 4, "method": "nope"}},
		{"unknown tool", map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "cave__nope", "arguments": map[string]any{}}}},
		{"arguments array", map[string]any{"jsonrpc": "2.0", "id": 6, "method": "tools/call", "params": map[string]any{"name": "cave__bash", "arguments": []any{}}}},
		{"arguments null", map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": "cave__bash", "arguments": nil}}},
		{"arguments string", map[string]any{"jsonrpc": "2.0", "id": 8, "method": "tools/call", "params": map[string]any{"name": "cave__bash", "arguments": "x"}}},
		{"arguments boolean", map[string]any{"jsonrpc": "2.0", "id": 9, "method": "tools/call", "params": map[string]any{"name": "cave__bash", "arguments": true}}},
		{"arguments number", map[string]any{"jsonrpc": "2.0", "id": 10, "method": "tools/call", "params": map[string]any{"name": "cave__bash", "arguments": 3}}},
		{"missing arguments", map[string]any{"jsonrpc": "2.0", "id": 11, "method": "tools/call", "params": map[string]any{"name": "cave__bash"}}},
		{"unknown tool missing arguments", map[string]any{"jsonrpc": "2.0", "id": 12, "method": "tools/call", "params": map[string]any{"name": "cave__nope"}}},
		{"missing params", map[string]any{"jsonrpc": "2.0", "id": 13, "method": "tools/call"}},
		{"params null", map[string]any{"jsonrpc": "2.0", "id": 14, "method": "tools/call", "params": nil}},
		{"params array", map[string]any{"jsonrpc": "2.0", "id": 141, "method": "tools/call", "params": []any{}}},
		{"params array numbers", map[string]any{"jsonrpc": "2.0", "id": 142, "method": "tools/call", "params": []any{1, 2}}},
		{"params string", map[string]any{"jsonrpc": "2.0", "id": 143, "method": "tools/call", "params": "x"}},
		{"params boolean", map[string]any{"jsonrpc": "2.0", "id": 144, "method": "tools/call", "params": true}},
		{"params number", map[string]any{"jsonrpc": "2.0", "id": 145, "method": "tools/call", "params": 3}},
		{"missing params name", map[string]any{"jsonrpc": "2.0", "id": 15, "method": "tools/call", "params": map[string]any{"arguments": map[string]any{}}}},
		{"missing tool name", map[string]any{"jsonrpc": "2.0", "id": 16, "method": "tools/call", "params": map[string]any{"name": nil, "arguments": map[string]any{}}}},
	}
	for _, tc := range errorCases {
		if err := goClient.Send(tc.req); err != nil {
			t.Fatal(err)
		}
		if err := bloodClient.Send(tc.req); err != nil {
			t.Fatal(err)
		}
		goResp, _ := goClient.Recv(5 * time.Second)
		bloodResp, _ := bloodClient.Recv(5 * time.Second)
		compareResponses(t, tc.label, goResp, bloodResp)
	}

	toolCases := []struct {
		label string
		id    any
		args  map[string]any
	}{
		{"bash true", 20, map[string]any{"command": "true", "description": "run true"}},
		{"bash printf", 21, map[string]any{"command": "printf hi", "description": "echo"}},
		{"bash stderr and exit", 22, map[string]any{"command": "echo out; echo err >&2; exit 7", "description": "fail"}},
		{"bash stdout stderr", 23, map[string]any{"command": "echo out; echo err >&2", "description": "streams"}},
		{"bash signal", 24, map[string]any{"command": "kill -9 $$", "description": "signal"}},
		{"bash empty command", 25, map[string]any{"command": "", "description": "empty"}},
		{"bash missing command key", 26, map[string]any{"description": "missing"}},
		{"bash cmd alias", 27, map[string]any{"cmd": "x", "description": "alias"}},
		{"bash command number", 28, map[string]any{"command": 123, "description": "number"}},
		{"bash timeout negative", 29, map[string]any{"command": "printf ok", "description": "neg", "timeout": -1}},
		{"bash timeout too large", 30, map[string]any{"command": "printf ok", "description": "big", "timeout": 700000}},
		{"bash timeout string invalid", 31, map[string]any{"command": "printf ok", "description": "bad", "timeout": "abc"}},
		{"bash timeout null", 32, map[string]any{"command": "printf ok", "description": "null", "timeout": nil}},
		{"bash timeout string number", 33, map[string]any{"command": "printf ok", "description": "strnum", "timeout": "100"}},
		{"bash allowFailure exit", 35, map[string]any{"command": "exit 3", "description": "allow", "allowFailure": true}},
		{"bash missing workdir", 36, map[string]any{"command": "printf ok", "description": "cwd", "workdir": "/nonexistent/parity-workdir"}},
		{"bash empty workdir", 37, map[string]any{"command": "printf ok", "description": "cwd", "workdir": ""}},
		{"bash redact false", 38, map[string]any{"command": "printf ok", "description": "redact", "redact_secrets": false}},
		{"bash timeout", 39, map[string]any{"command": "sleep 5", "description": "timeout", "timeout": 150}},
		{"bash timeout allowFailure", 40, map[string]any{"command": "sleep 5", "description": "timeout", "timeout": 150, "allowFailure": true}},
		{"bash unicode", 41, map[string]any{"command": "printf 'h\u00e9llo \U0001F600'", "description": "unicode"}},
		{"bash env", 42, map[string]any{"command": `printf '%s' "$PARITY_MCP_ENV"`, "description": "env"}},
		{"bash missing description", 43, map[string]any{"command": "printf ok"}},
	}
	for _, tc := range toolCases {
		goResp, _ := goClient.ToolCall(tc.id, "cave__bash", tc.args)
		bloodResp, _ := bloodClient.ToolCall(tc.id, "cave__bash", tc.args)
		compareResponses(t, tc.label, goResp, bloodResp)
	}

	overflowFrame := []byte(`{"jsonrpc":"2.0","id":34,"method":"tools/call","params":{"name":"cave__bash","arguments":{"command":"printf ok","description":"overflow","timeout":1e400}}}`)
	if err := goClient.SendRawJSON(overflowFrame); err != nil {
		t.Fatal(err)
	}
	if err := bloodClient.SendRawJSON(overflowFrame); err != nil {
		t.Fatal(err)
	}
	goOverflow, _ := goClient.Recv(5 * time.Second)
	bloodOverflow, _ := bloodClient.Recv(5 * time.Second)
	compareResponses(t, "bash timeout overflow", goOverflow, bloodOverflow)

	// Valid workdir is necessarily a different absolute path per side; the
	// observed output must still match.
	goWorkdir := filepath.Join(filepath.Dir(goClient.env["HOME"]), "valid-workdir")
	bloodWorkdir := filepath.Join(filepath.Dir(bloodClient.env["HOME"]), "valid-workdir")
	if err := os.MkdirAll(goWorkdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bloodWorkdir, 0o700); err != nil {
		t.Fatal(err)
	}
	goResp, _ := goClient.ToolCall(44, "cave__bash", map[string]any{"command": "test -d . && printf ok", "description": "cwd", "workdir": goWorkdir})
	bloodResp, _ := bloodClient.ToolCall(44, "cave__bash", map[string]any{"command": "test -d . && printf ok", "description": "cwd", "workdir": bloodWorkdir})
	compareResponses(t, "bash valid workdir", goResp, bloodResp)

	waitForStderrContains(t, goClient, bootLine)
	waitForStderrContains(t, bloodClient, bootLine)
}

func TestMCPProtocolVersionNegotiation(t *testing.T) {
	for _, tc := range []struct {
		requested string
		want      string
	}{
		{"2024-11-05", "2024-11-05"},
		{"2025-03-26", "2025-03-26"},
		{"2025-06-18", "2025-06-18"},
		{"2025-11-25", "2025-11-25"},
		{"2099-01-01", "2025-11-25"},
		{"bogus", "2025-11-25"},
	} {
		t.Run(tc.requested, func(t *testing.T) {
			goClient, bloodClient := startPair(t)
			goInit := goClient.Initialize(tc.requested, 1)
			bloodInit := bloodClient.Initialize(tc.requested, 1)
			if !reflect.DeepEqual(goInit, bloodInit) {
				t.Fatalf("initialize mismatch for %s\n go:    %#v\n blood: %#v", tc.requested, goInit, bloodInit)
			}
			if goInit["protocolVersion"] != tc.want || bloodInit["protocolVersion"] != tc.want {
				t.Fatalf("protocolVersion = %v/%v, want %s", goInit["protocolVersion"], bloodInit["protocolVersion"], tc.want)
			}
		})
	}
}

func TestMCPPreInitializeRejections(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goList, _ := goClient.Call(1, "tools/list", map[string]any{})
	bloodList, _ := bloodClient.Call(1, "tools/list", map[string]any{})
	compareResponses(t, "tools/list before initialize", goList, bloodList)
	goCall, _ := goClient.ToolCall(2, "cave__bash", map[string]any{"command": "true", "description": "x"})
	bloodCall, _ := bloodClient.ToolCall(2, "cave__bash", map[string]any{"command": "true", "description": "x"})
	compareResponses(t, "tools/call before initialize", goCall, bloodCall)
	goPing, _ := goClient.Call("p", "ping", nil)
	bloodPing, _ := bloodClient.Call("p", "ping", nil)
	compareResponses(t, "ping before initialize", goPing, bloodPing)
}

func TestMCPFramingSplitCoalesced(t *testing.T) {
	goClient, bloodClient := startPair(t)

	initReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "split", "version": "0"},
		},
	}
	initBytes, _ := json.Marshal(initReq)
	half := len(initBytes) / 2
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.WriteRaw(initBytes[:half]); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(60 * time.Millisecond)
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.WriteRaw(append(append([]byte(nil), initBytes[half:]...), '\n')); err != nil {
			t.Fatal(err)
		}
	}
	goResp, _ := goClient.Recv(5 * time.Second)
	bloodResp, _ := bloodClient.Recv(5 * time.Second)
	compareResponses(t, "split initialize", goResp, bloodResp)

	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.Send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
			t.Fatal(err)
		}
	}
	ping1 := []byte(`{"jsonrpc":"2.0","id":"p1","method":"ping"}`)
	ping2 := []byte(`{"jsonrpc":"2.0","id":7,"method":"ping"}`)
	coalesced := append(append(append([]byte(nil), ping1...), '\n'), append(ping2, '\n')...)
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.WriteRaw(coalesced); err != nil {
			t.Fatal(err)
		}
	}
	readPings := func(client *mcpClient) map[string]map[string]any {
		out := map[string]map[string]any{}
		for i := 0; i < 2; i++ {
			resp, line := client.Recv(5 * time.Second)
			key := fmt.Sprintf("%v", resp["id"])
			if _, dup := out[key]; dup {
				t.Fatalf("%s: duplicate coalesced ping response id in %s", client.label, line)
			}
			out[key] = resp
		}
		return out
	}
	goPings := readPings(goClient)
	bloodPings := readPings(bloodClient)
	if len(goPings) != 2 || len(bloodPings) != 2 {
		t.Fatalf("coalesced ping responses = %#v / %#v", goPings, bloodPings)
	}
	for key, goResp := range goPings {
		compareResponses(t, "coalesced ping "+key, goResp, bloodPings[key])
	}

	callReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      "split-call",
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "cave__bash",
			"arguments": map[string]any{"command": "printf split-ok", "description": "split"},
		},
	}
	callBytes, _ := json.Marshal(callReq)
	cut := 17
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.WriteRaw(callBytes[:cut]); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(60 * time.Millisecond)
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.WriteRaw(append(append([]byte(nil), callBytes[cut:]...), '\n')); err != nil {
			t.Fatal(err)
		}
	}
	goCallResp, _ := goClient.Recv(5 * time.Second)
	bloodCallResp, _ := bloodClient.Recv(5 * time.Second)
	compareResponses(t, "split tools/call", goCallResp, bloodCallResp)
}

func TestMCPCoalescedPingsFresh(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goInit := goClient.Initialize("2025-06-18", 1)
	bloodInit := bloodClient.Initialize("2025-06-18", 1)
	if !reflect.DeepEqual(goInit, bloodInit) {
		t.Fatalf("init mismatch")
	}
	coalesced := []byte("{\"jsonrpc\":\"2.0\",\"id\":\"p1\",\"method\":\"ping\"}\n{\"jsonrpc\":\"2.0\",\"id\":7,\"method\":\"ping\"}\n")
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.WriteRaw(coalesced); err != nil {
			t.Fatal(err)
		}
	}
	readResponses := func(client *mcpClient) map[string]map[string]any {
		out := map[string]map[string]any{}
		for i := 0; i < 2; i++ {
			resp, line := client.Recv(5 * time.Second)
			key := fmt.Sprintf("%v", resp["id"])
			if _, dup := out[key]; dup {
				t.Fatalf("%s: duplicate response id in %q", client.label, line)
			}
			out[key] = resp
		}
		return out
	}
	goOut := readResponses(goClient)
	bloodOut := readResponses(bloodClient)
	if len(goOut) != 2 || len(bloodOut) != 2 {
		t.Fatalf("coalesced ping responses = %#v / %#v", goOut, bloodOut)
	}
	for key, goResp := range goOut {
		compareResponses(t, "coalesced ping "+key, goResp, bloodOut[key])
	}
}

func TestMCPLargeMessageUnicode(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)

	pad := strings.Repeat("x", 1024*1024+1000)
	args := map[string]any{"command": "printf big-ok", "description": "big", "pad": pad}
	goResp, _ := goClient.ToolCall("large", "cave__bash", args)
	bloodResp, _ := bloodClient.ToolCall("large", "cave__bash", args)
	compareResponses(t, "message over 1MB", goResp, bloodResp)
	if got := extractToolText(t, goResp); got != "big-ok" {
		t.Fatalf("large message result = %q", got)
	}

	unicodeCall := map[string]any{
		"jsonrpc": "2.0",
		"id":      "\U0001F600",
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "cave__bash",
			"arguments": map[string]any{"command": "printf 'h\u00e9llo \U0001F600'", "description": "unicode"},
		},
	}
	if err := goClient.Send(unicodeCall); err != nil {
		t.Fatal(err)
	}
	if err := bloodClient.Send(unicodeCall); err != nil {
		t.Fatal(err)
	}
	goResp, _ = goClient.Recv(5 * time.Second)
	bloodResp, _ = bloodClient.Recv(5 * time.Second)
	compareResponses(t, "unicode message", goResp, bloodResp)
	if got := extractToolText(t, goResp); got != "h\u00e9llo \U0001F600" {
		t.Fatalf("unicode result = %q", got)
	}
}

func TestMCPMalformedJSON(t *testing.T) {
	for _, bad := range []string{"{bad json}\n", "not json\n", "{}\n", "[]\n", "null\n"} {
		t.Run(strings.TrimSpace(bad), func(t *testing.T) {
			goClient, bloodClient := startPair(t)
			goInit := goClient.Initialize("2025-06-18", 1)
			bloodInit := bloodClient.Initialize("2025-06-18", 1)
			if !reflect.DeepEqual(goInit, bloodInit) {
				t.Fatalf("init mismatch")
			}
			for _, client := range []*mcpClient{goClient, bloodClient} {
				if err := client.WriteRaw([]byte(bad)); err != nil {
					t.Fatal(err)
				}
			}
			if msg, line, ok := goClient.recvMaybe(300 * time.Millisecond); ok {
				t.Fatalf("go emitted protocol frame after malformed input: %s", line)
			} else {
				_ = msg
			}
			if _, line, ok := bloodClient.recvMaybe(300 * time.Millisecond); ok {
				t.Fatalf("blood emitted protocol frame after malformed input: %s", line)
			}
			goCode := goClient.WaitExit(4 * time.Second)
			bloodCode := bloodClient.WaitExit(4 * time.Second)
			if goCode != 1 || bloodCode != 1 {
				t.Fatalf("malformed exit codes = go:%d blood:%d, want 1/1", goCode, bloodCode)
			}
			for _, client := range []*mcpClient{goClient, bloodClient} {
				waitForStderrContains(t, client, "Fatal error:")
			}
			t.Logf("malformed stderr differ: go=%q blood=%q", strings.TrimSpace(goClient.stderr.String()), strings.TrimSpace(bloodClient.stderr.String()))
		})
	}
}

func TestMCPEOFShutdown(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)
	goPing, _ := goClient.Call(2, "ping", nil)
	bloodPing, _ := bloodClient.Call(2, "ping", nil)
	compareResponses(t, "ping before EOF", goPing, bloodPing)
	if err := goClient.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := bloodClient.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	goCode := goClient.WaitExit(5 * time.Second)
	bloodCode := bloodClient.WaitExit(5 * time.Second)
	if goCode != 0 || bloodCode != 0 {
		t.Fatalf("EOF exit codes = go:%d blood:%d, want 0/0", goCode, bloodCode)
	}
	if !strings.Contains(goClient.stderr.String(), bootLine) || !strings.Contains(bloodClient.stderr.String(), bootLine) {
		t.Fatalf("boot line missing: go=%q blood=%q", goClient.stderr.String(), bloodClient.stderr.String())
	}
}

func TestMCPCancelledInFlightCall(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)
	call := map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "cave__bash",
			"arguments": map[string]any{"command": "sleep 0.4; printf DONE", "description": "cancel"},
		},
	}
	start := time.Now()
	if err := goClient.Send(call); err != nil {
		t.Fatal(err)
	}
	if err := bloodClient.Send(call); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	cancelNote := map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/cancelled",
		"params":  map[string]any{"requestId": 2, "reason": "test"},
	}
	if err := goClient.Send(cancelNote); err != nil {
		t.Fatal(err)
	}
	if err := bloodClient.Send(cancelNote); err != nil {
		t.Fatal(err)
	}
	goResp, _ := goClient.Recv(5 * time.Second)
	bloodResp, _ := bloodClient.Recv(5 * time.Second)
	elapsed := time.Since(start)
	compareResponses(t, "cancelled in-flight call", goResp, bloodResp)
	if got := extractToolText(t, goResp); got != "DONE" {
		t.Fatalf("cancelled call text = %q", got)
	}
	if elapsed < 300*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("cancelled call elapsed = %v", elapsed)
	}
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if _, line, ok := client.recvMaybe(200 * time.Millisecond); ok {
			t.Fatalf("%s emitted extra frame after cancelled call: %s", client.label, line)
		}
	}
}

func TestMCPConcurrentCalls(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)
	slow := map[string]any{
		"jsonrpc": "2.0",
		"id":      50,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "cave__bash",
			"arguments": map[string]any{"command": "sleep 0.5; printf A", "description": "slow"},
		},
	}
	fast := map[string]any{
		"jsonrpc": "2.0",
		"id":      51,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "cave__bash",
			"arguments": map[string]any{"command": "printf B", "description": "fast"},
		},
	}
	start := time.Now()
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.Send(slow); err != nil {
			t.Fatal(err)
		}
		if err := client.Send(fast); err != nil {
			t.Fatal(err)
		}
	}
	goResponses := map[float64]map[string]any{}
	bloodResponses := map[float64]map[string]any{}
	goLatency := map[float64]time.Duration{}
	bloodLatency := map[float64]time.Duration{}
	deadline := time.Now().Add(5 * time.Second)
	for len(goResponses) < 2 || len(bloodResponses) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out collecting concurrent responses: go=%d blood=%d", len(goResponses), len(bloodResponses))
		}
		if len(goResponses) < 2 {
			if resp, line, ok := goClient.recvMaybe(5 * time.Millisecond); ok {
				id, isNum := resp["id"].(float64)
				if !isNum {
					t.Fatalf("%s: concurrent response id not number: %s", goClient.label, line)
				}
				if _, dup := goResponses[id]; dup {
					t.Fatalf("%s: duplicate concurrent response id %v", goClient.label, id)
				}
				goResponses[id] = resp
				goLatency[id] = time.Since(start)
			}
		}
		if len(bloodResponses) < 2 {
			if resp, line, ok := bloodClient.recvMaybe(5 * time.Millisecond); ok {
				id, isNum := resp["id"].(float64)
				if !isNum {
					t.Fatalf("%s: concurrent response id not number: %s", bloodClient.label, line)
				}
				if _, dup := bloodResponses[id]; dup {
					t.Fatalf("%s: duplicate concurrent response id %v", bloodClient.label, id)
				}
				bloodResponses[id] = resp
				bloodLatency[id] = time.Since(start)
			}
		}
	}
	if len(goResponses) != 2 || len(bloodResponses) != 2 {
		t.Fatalf("concurrent responses = %#v / %#v", goResponses, bloodResponses)
	}
	for _, id := range []float64{50, 51} {
		compareResponses(t, fmt.Sprintf("concurrent id %v", id), goResponses[id], bloodResponses[id])
		if goLatency[id] > 3*time.Second || bloodLatency[id] > 3*time.Second {
			t.Fatalf("concurrent id %v too slow: go=%v blood=%v", id, goLatency[id], bloodLatency[id])
		}
	}
	if goLatency[51] >= 350*time.Millisecond || bloodLatency[51] >= 350*time.Millisecond {
		t.Fatalf("fast call was not concurrent: go=%v blood=%v", goLatency[51], bloodLatency[51])
	}
	if goLatency[50] < 400*time.Millisecond || bloodLatency[50] < 400*time.Millisecond {
		t.Fatalf("slow call returned too early: go=%v blood=%v", goLatency[50], bloodLatency[50])
	}
}

func TestMCPFiftyConcurrentChildrenNoFDLeak(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)

	runSide := func(client *mcpClient) int {
		workDir := filepath.Join(filepath.Dir(client.env["HOME"]), "children50")
		if err := os.MkdirAll(workDir, 0o700); err != nil {
			t.Fatal(err)
		}
		baseline := fdCount(t, client.cmd.Process.Pid)
		releasePath := filepath.Join(workDir, "go")
		t.Cleanup(func() { _ = os.WriteFile(releasePath, []byte("go"), 0o600) })
		const n = 50
		for i := 0; i < n; i++ {
			command := fmt.Sprintf(`touch "%s/r%d"; while [ ! -e "%s/go" ]; do sleep 0.02; done; printf "R%d"`, workDir, i, workDir, i)
			if err := client.Send(map[string]any{
				"jsonrpc": "2.0",
				"id":      1000 + i,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      "cave__bash",
					"arguments": map[string]any{"command": command, "description": "child"},
				},
			}); err != nil {
				t.Fatal(err)
			}
		}
		waitForCondition(t, 15*time.Second, client.label+" 50 ready markers", func() bool {
			entries, err := os.ReadDir(workDir)
			if err != nil {
				return false
			}
			ready := 0
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), "r") {
					ready++
				}
			}
			return ready >= n
		})
		if err := os.WriteFile(releasePath, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for i := 0; i < n; i++ {
			resp, line := client.Recv(15 * time.Second)
			id, _ := resp["id"].(float64)
			if id < 1000 || id >= 1050 {
				t.Fatalf("%s: unexpected id in %s", client.label, line)
			}
			text := extractToolText(t, resp)
			if seen[text] {
				t.Fatalf("%s: duplicate child output %q", client.label, text)
			}
			seen[text] = true
		}
		for i := 0; i < n; i++ {
			if !seen[fmt.Sprintf("R%d", i)] {
				t.Fatalf("%s: missing child output R%d", client.label, i)
			}
		}
		if client.label == "blood" {
			waitForCondition(t, 5*time.Second, client.label+" fd count settle", func() bool {
				return fdCount(t, client.cmd.Process.Pid) <= baseline
			})
		}
		return fdCount(t, client.cmd.Process.Pid) - baseline
	}

	goDelta := runSide(goClient)
	bloodDelta := runSide(bloodClient)
	t.Logf("fd deltas after 50 concurrent children: go=%d blood=%d", goDelta, bloodDelta)
	if bloodDelta != 0 {
		t.Fatalf("blood leaked file descriptors after 50 concurrent children: delta=%d", bloodDelta)
	}
}

func TestMCPInvalidUTF8RequestLine(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)

	pingFrame := []byte("{\"jsonrpc\":\"2.0\",\"id\":5,\"method\":\"ping\",\"x\":\"\xff\"}\n")
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.WriteRaw(pingFrame); err != nil {
			t.Fatal(err)
		}
	}
	goPing, _ := goClient.Recv(5 * time.Second)
	bloodPing, _ := bloodClient.Recv(5 * time.Second)
	compareResponses(t, "invalid UTF-8 in request line ping", goPing, bloodPing)
	if goPing["result"] == nil {
		t.Fatalf("ping with invalid UTF-8 byte produced no result: %#v", goPing)
	}

	bashFrame := []byte("{\"jsonrpc\":\"2.0\",\"id\":6,\"method\":\"tools/call\",\"params\":{\"name\":\"cave__bash\",\"arguments\":{\"command\":\"printf 'A")
	bashFrame = append(bashFrame, 0xff)
	bashFrame = append(bashFrame, []byte("B'\",\"description\":\"bad utf8\"}}}\n")...)
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.WriteRaw(bashFrame); err != nil {
			t.Fatal(err)
		}
	}
	goBash, _ := goClient.Recv(5 * time.Second)
	bloodBash, _ := bloodClient.Recv(5 * time.Second)
	compareResponses(t, "invalid UTF-8 inside bash command", goBash, bloodBash)
	text := extractToolText(t, goBash)
	if !strings.Contains(text, "\ufffd") || !strings.HasPrefix(text, "A") || !strings.HasSuffix(text, "B") {
		t.Fatalf("invalid UTF-8 bash command text = %q, want A<U+FFFD>B", text)
	}
}

func TestMCPEOFWithCallInFlight(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)

	goMarker := filepath.Join(filepath.Dir(goClient.env["HOME"]), "inflight-started")
	bloodMarker := filepath.Join(filepath.Dir(bloodClient.env["HOME"]), "inflight-started")
	if err := goClient.Send(map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "cave__bash",
			"arguments": map[string]any{"command": fmt.Sprintf(`touch %q; sleep 0.4; printf EOF-INFLIGHT`, goMarker), "description": "inflight"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := bloodClient.Send(map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "cave__bash",
			"arguments": map[string]any{"command": fmt.Sprintf(`touch %q; sleep 0.4; printf EOF-INFLIGHT`, bloodMarker), "description": "inflight"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 5*time.Second, "both in-flight commands started", func() bool {
		_, goErr := os.Stat(goMarker)
		_, bloodErr := os.Stat(bloodMarker)
		return goErr == nil && bloodErr == nil
	})

	start := time.Now()
	if err := goClient.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := bloodClient.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	goCode := goClient.WaitExit(5 * time.Second)
	goElapsed := time.Since(start)
	goFrames := goClient.collectAfterExit(3 * time.Second)
	bloodCode := bloodClient.WaitExit(5 * time.Second)
	bloodElapsed := time.Since(start)
	bloodFrames := bloodClient.collectAfterExit(3 * time.Second)

	findID7 := func(frames []map[string]any) (map[string]any, bool) {
		for _, frame := range frames {
			if id, ok := frame["id"].(float64); ok && id == 7 {
				return frame, true
			}
		}
		return nil, false
	}
	_, goHas := findID7(goFrames)
	bloodResp, bloodHas := findID7(bloodFrames)
	t.Logf("EOF in-flight behaviour: go exit=%d elapsed=%v response=%v; blood exit=%d elapsed=%v response=%v", goCode, goElapsed, goHas, bloodCode, bloodElapsed, bloodHas)
	if goCode != 0 || bloodCode != 0 {
		t.Fatalf("EOF in-flight exit codes = go:%d blood:%d", goCode, bloodCode)
	}
	if goHas {
		t.Fatalf("go unexpectedly sent response for in-flight call on EOF: %#v", goFrames)
	}
	if !bloodHas {
		t.Fatalf("blood did not send the in-flight call response on EOF: %#v", bloodFrames)
	}
	if got := extractToolText(t, bloodResp); got != "EOF-INFLIGHT" {
		t.Fatalf("blood in-flight EOF response text = %q", got)
	}
	// Go exits without waiting for the child; Blood completes the call and
	// sends its response before exiting. Record the expected difference.
	if goElapsed >= bloodElapsed {
		t.Logf("timing: go=%v blood=%v (go usually exits faster; timing is not asserted)", goElapsed, bloodElapsed)
	}
}

func TestMCPConcurrent120CallsFastCallNotBlocked(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)

	const n = 120
	workDir := func(client *mcpClient) string {
		dir := filepath.Join(filepath.Dir(client.env["HOME"]), "children120")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	goWork := workDir(goClient)
	bloodWork := workDir(bloodClient)
	releaseGo := filepath.Join(goWork, "go")
	releaseBlood := filepath.Join(bloodWork, "go")
	t.Cleanup(func() {
		_ = os.WriteFile(releaseGo, []byte("go"), 0o600)
		_ = os.WriteFile(releaseBlood, []byte("go"), 0o600)
	})

	sendSlow := func(client *mcpClient, work string) {
		for i := 0; i < n; i++ {
			command := fmt.Sprintf(`touch "%s/r%d"; while [ ! -e "%s/go" ]; do sleep 0.02; done; printf "C%d"`, work, i, work, i)
			if err := client.Send(map[string]any{
				"jsonrpc": "2.0",
				"id":      2000 + i,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      "cave__bash",
					"arguments": map[string]any{"command": command, "description": "slow"},
				},
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	sendSlow(goClient, goWork)
	sendSlow(bloodClient, bloodWork)
	waitForCondition(t, 15*time.Second, "120 slow children ready on both sides", func() bool {
		countReady := func(dir string) int {
			entries, err := os.ReadDir(dir)
			if err != nil {
				return 0
			}
			count := 0
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), "r") {
					count++
				}
			}
			return count
		}
		return countReady(goWork) >= n && countReady(bloodWork) >= n
	})

	fastStart := time.Now()
	for _, client := range []*mcpClient{goClient, bloodClient} {
		if err := client.Send(map[string]any{
			"jsonrpc": "2.0",
			"id":      3000,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "cave__bash",
				"arguments": map[string]any{"command": "printf FAST", "description": "fast"},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	collect := func(client *mcpClient) (map[float64]map[string]any, map[float64]time.Duration) {
		responses := map[float64]map[string]any{}
		latencies := map[float64]time.Duration{}
		deadline := time.Now().Add(10 * time.Second)
		for len(responses) < 1 {
			if time.Now().After(deadline) {
				t.Fatalf("%s: fast call did not answer while 120 calls were blocked", client.label)
			}
			if resp, line, ok := client.recvMaybe(5 * time.Millisecond); ok {
				id, isNum := resp["id"].(float64)
				if !isNum || id != 3000 {
					t.Fatalf("%s: unexpected response while waiting for fast call: %s", client.label, line)
				}
				responses[id] = resp
				latencies[id] = time.Since(fastStart)
			}
		}
		return responses, latencies
	}
	goResp, goLatency := collect(goClient)
	bloodResp, bloodLatency := collect(bloodClient)
	compareResponses(t, "fast call while 120 in flight", goResp[3000], bloodResp[3000])
	if goLatency[3000] > 500*time.Millisecond || bloodLatency[3000] > 500*time.Millisecond {
		t.Fatalf("fast call waited behind 120 calls: go=%v blood=%v", goLatency[3000], bloodLatency[3000])
	}
	if err := os.WriteFile(releaseGo, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(releaseBlood, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	collectSlow := func(client *mcpClient) map[float64]string {
		out := map[float64]string{}
		deadline := time.Now().Add(15 * time.Second)
		for len(out) < n {
			if time.Now().After(deadline) {
				t.Fatalf("%s: timed out collecting 120 responses, got %d", client.label, len(out))
			}
			if resp, line, ok := client.recvMaybe(5 * time.Millisecond); ok {
				id, isNum := resp["id"].(float64)
				if !isNum || id < 2000 || id >= 2000+n {
					t.Fatalf("%s: unexpected response in slow collection: %s", client.label, line)
				}
				if _, dup := out[id]; dup {
					t.Fatalf("%s: duplicate response id %v", client.label, id)
				}
				out[id] = extractToolText(t, resp)
			}
		}
		return out
	}
	goSlow := collectSlow(goClient)
	bloodSlow := collectSlow(bloodClient)
	for i := 0; i < n; i++ {
		want := fmt.Sprintf("C%d", i)
		id := float64(2000 + i)
		if goSlow[id] != want || bloodSlow[id] != want {
			t.Fatalf("slow response %d = go:%q blood:%q, want %q", i, goSlow[id], bloodSlow[id], want)
		}
	}
	t.Logf("120 concurrent calls: fast latency go=%v blood=%v", goLatency[3000], bloodLatency[3000])
}

func TestMCPIdleCallsLowCPU(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)

	runSide := func(client *mcpClient) float64 {
		before := processCPUSeconds(t, client.cmd.Process.Pid)
		for i := 0; i < 20; i++ {
			if err := client.Send(map[string]any{
				"jsonrpc": "2.0",
				"id":      4000 + i,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      "cave__bash",
					"arguments": map[string]any{"command": "sleep 1", "description": "idle"},
				},
			}); err != nil {
				t.Fatal(err)
			}
		}
		got := 0
		deadline := time.Now().Add(10 * time.Second)
		for got < 20 {
			if time.Now().After(deadline) {
				t.Fatalf("%s: timed out collecting idle calls (%d/20)", client.label, got)
			}
			if resp, _, ok := client.recvMaybe(5 * time.Millisecond); ok {
				if id, isNum := resp["id"].(float64); isNum && id >= 4000 && id < 4020 {
					got++
				}
			}
		}
		after := processCPUSeconds(t, client.cmd.Process.Pid)
		return after - before
	}
	goCPU := runSide(goClient)
	bloodCPU := runSide(bloodClient)
	t.Logf("CPU seconds during 20 concurrent sleep 1 calls: go=%.3fs blood=%.3fs", goCPU, bloodCPU)
	if bloodCPU > 0.08 {
		t.Fatalf("blood used %.3fs CPU during idle sleep calls, want <= 0.08s", bloodCPU)
	}
}

func TestMCPSequentialCallLatencyTail(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)

	for _, command := range []string{"true", "echo hi"} {
		args := map[string]any{"command": command, "description": "latency"}
		goLatencies := make([]time.Duration, 0, 300)
		bloodLatencies := make([]time.Duration, 0, 300)
		for i := 0; i < 300; i++ {
			start := time.Now()
			if _, _ = goClient.ToolCall(5000+i, "cave__bash", args); false {
				t.Fatal("unreachable")
			}
			goLatencies = append(goLatencies, time.Since(start))
			start = time.Now()
			if _, _ = bloodClient.ToolCall(6000+i, "cave__bash", args); false {
				t.Fatal("unreachable")
			}
			bloodLatencies = append(bloodLatencies, time.Since(start))
		}
		goStats := summarizeLatencies(goLatencies)
		bloodStats := summarizeLatencies(bloodLatencies)
		t.Logf("sequential latency cmd=%q n=300 go p50=%.3fms p90=%.3fms p99=%.3fms max=%.3fms over5=%d/300 (%.1f%%); blood p50=%.3fms p90=%.3fms p99=%.3fms max=%.3fms over5=%d/300 (%.1f%%)",
			command,
			float64(goStats.P50)/float64(time.Millisecond), float64(goStats.P90)/float64(time.Millisecond), float64(goStats.P99)/float64(time.Millisecond), float64(goStats.Max)/float64(time.Millisecond), goStats.Over5, float64(goStats.Over5)*100/300,
			float64(bloodStats.P50)/float64(time.Millisecond), float64(bloodStats.P90)/float64(time.Millisecond), float64(bloodStats.P99)/float64(time.Millisecond), float64(bloodStats.Max)/float64(time.Millisecond), bloodStats.Over5, float64(bloodStats.Over5)*100/300)
		goFraction := float64(goStats.Over5) / 300
		bloodFraction := float64(bloodStats.Over5) / 300
		if goFraction <= 0.02 && bloodFraction > 0.02 {
			t.Fatalf("latency tail for %q: blood exceeds 5ms on %.1f%% of calls (go %.1f%%)", command, bloodFraction*100, goFraction*100)
		}
	}
}

func TestMCPMemoryBound(t *testing.T) {
	cases := []struct {
		label string
		args  map[string]any
	}{
		{"head 1500000000 bytes", map[string]any{"command": "head -c 1500000000 /dev/zero", "description": "1.5GB output"}},
		{"yes timeout 2s", map[string]any{"command": "yes", "description": "yes", "timeout": 2000}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			goClient, bloodClient := startPair(t)
			goClient.Initialize("2025-06-18", 1)
			bloodClient.Initialize("2025-06-18", 1)
			if resp, line := goClient.ToolCall(7000, "cave__bash", tc.args); resp["result"] == nil {
				t.Fatalf("go tool call failed: %s", line)
			}
			goMem := processVMHWMKB(t, goClient.cmd.Process.Pid)
			if resp, line := bloodClient.ToolCall(7001, "cave__bash", tc.args); resp["result"] == nil {
				t.Fatalf("blood tool call failed: %s", line)
			}
			bloodMem := processVMHWMKB(t, bloodClient.cmd.Process.Pid)
			t.Logf("VmHWM %s: go=%d kB blood=%d kB (limit 64 MB = 65536 kB)", tc.label, goMem, bloodMem)
			if bloodMem > 64*1024 {
				t.Fatalf("blood VmHWM %d kB exceeds 64 MB", bloodMem)
			}
		})
	}
}

func TestMCPClosedStreamsChildTimeoutLowCPU(t *testing.T) {
	goClient, bloodClient := startPair(t)
	goClient.Initialize("2025-06-18", 1)
	bloodClient.Initialize("2025-06-18", 1)

	runSide := func(client *mcpClient, baseID int) (map[float64]map[string]any, float64, time.Duration) {
		beforeCPU := processCPUSeconds(t, client.cmd.Process.Pid)
		start := time.Now()
		for i := 0; i < 5; i++ {
			if err := client.Send(map[string]any{
				"jsonrpc": "2.0",
				"id":      baseID + i,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      "cave__bash",
					"arguments": map[string]any{"command": "exec 1>&- 2>&-; sleep 5", "description": "closed streams", "timeout": 600},
				},
			}); err != nil {
				t.Fatal(err)
			}
		}
		got := map[float64]map[string]any{}
		deadline := time.Now().Add(6 * time.Second)
		for len(got) < 5 {
			if time.Now().After(deadline) {
				t.Fatalf("%s: timed out collecting closed-stream calls (%d/5)", client.label, len(got))
			}
			if resp, line, ok := client.recvMaybe(5 * time.Millisecond); ok {
				id, isNum := resp["id"].(float64)
				if !isNum || id < float64(baseID) || id >= float64(baseID+5) {
					t.Fatalf("%s: unexpected response %s", client.label, line)
				}
				got[id] = resp
			}
		}
		elapsed := time.Since(start)
		afterCPU := processCPUSeconds(t, client.cmd.Process.Pid)
		return got, afterCPU - beforeCPU, elapsed
	}
	goGot, goCPU, goElapsed := runSide(goClient, 8000)
	bloodGot, bloodCPU, bloodElapsed := runSide(bloodClient, 8100)
	for i := 0; i < 5; i++ {
		goResp := goGot[float64(8000+i)]
		bloodResp := bloodGot[float64(8100+i)]
		// ids differ only for collection; compare result payloads.
		goResult := goResp["result"].(map[string]any)
		bloodResult := bloodResp["result"].(map[string]any)
		if !reflect.DeepEqual(goResult, bloodResult) {
			t.Fatalf("closed-stream result %d mismatch: go=%#v blood=%#v", i, goResult, bloodResult)
		}
		if !strings.Contains(extractToolText(t, bloodResp), "timed out after 600ms") {
			t.Fatalf("closed-stream result %d did not time out: %#v", i, bloodResp)
		}
	}
	t.Logf("closed-stream timeout: go elapsed=%v cpu=%.3fs; blood elapsed=%v cpu=%.3fs", goElapsed, goCPU, bloodElapsed, bloodCPU)
	if bloodElapsed < 500*time.Millisecond || bloodElapsed > 4*time.Second {
		t.Fatalf("blood closed-stream timeout elapsed = %v", bloodElapsed)
	}
	if bloodCPU > 0.08 {
		t.Fatalf("blood used %.3fs CPU waiting on closed-stream child, want <= 0.08s", bloodCPU)
	}
}
