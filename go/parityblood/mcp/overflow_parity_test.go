//go:build parityblood

package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestMCPNumericOverflowParity covers JSON numbers outside float64 range in
// tool arguments (JS JSON.parse yields ±Infinity) and in params._meta (Go
// encoding/json rejects them with a field-path unmarshal error).
func TestMCPNumericOverflowParity(t *testing.T) {
	p := newMCPPair(t, map[string]string{"CAVE_TOOLS_TASKS": "1"})
	p.initLegacy("2025-06-18")

	// Tool-handler argument overflow: echo marshaling fails with Go's
	// unsupported-value error, sorted map traversal picks the first bad value,
	// while sleep durations overflow to a negative Go time.Duration (immediate).
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":"echo-delay","method":"tools/call","params":{"name":"cave__bash","arguments":{"mode":"echo","delay_ms":1e400}}}`,
		`{"jsonrpc":"2.0","id":"echo-meta-plus","method":"tools/call","params":{"name":"cave__bash","arguments":{"mode":"echo","meta":{"x":1e400,"y":-1e400}}}}`,
		`{"jsonrpc":"2.0","id":"echo-meta-neg","method":"tools/call","params":{"name":"cave__bash","arguments":{"mode":"echo","meta":{"y":-1e400}}}}`,
		`{"jsonrpc":"2.0","id":"echo-sorted","method":"tools/call","params":{"name":"cave__bash","arguments":{"mode":"echo","z":-1e400,"a":1e400}}}`,
		`{"jsonrpc":"2.0","id":"echo-arr","method":"tools/call","params":{"name":"cave__bash","arguments":{"mode":"echo","a":[-1e400,1e400]}}}`,
		`{"jsonrpc":"2.0","id":"slow-inf","method":"tools/call","params":{"name":"fixture_slow","arguments":{"delay_ms":1e400}}}`,
		`{"jsonrpc":"2.0","id":"bash-neg-inf","method":"tools/call","params":{"name":"cave__bash","arguments":{"text":"ok","delay_ms":-1e400}}}`,
		`{"jsonrpc":"2.0","id":"bash-steps-inf","method":"tools/call","params":{"name":"cave__bash","arguments":{"text":"ok","progress_steps":1e400}}}`,
		`{"jsonrpc":"2.0","id":"bash-progress-inf","method":"tools/call","params":{"name":"cave__bash","arguments":{"text":"ok","progress_steps":1,"progress_ms":1e400}}}`,
	} {
		p.step(raw)
	}

	// Request _meta overflow is rejected by Go struct unmarshaling; nested
	// maps and lists extend the struct/field path the same way.
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":"meta-call","method":"tools/call","params":{"name":"fixture_media","_meta":{"x":1e400},"arguments":{}}}`,
		`{"jsonrpc":"2.0","id":"meta-call-nested","method":"tools/call","params":{"name":"fixture_media","_meta":{"x":{"y":1e400}},"arguments":{}}}`,
		`{"jsonrpc":"2.0","id":"meta-call-arr","method":"tools/call","params":{"name":"fixture_media","_meta":{"x":[1e400]},"arguments":{}}}`,
		`{"jsonrpc":"2.0","id":"meta-call-neg","method":"tools/call","params":{"name":"fixture_media","_meta":{"x":-1e400},"arguments":{}}}`,
		`{"jsonrpc":"2.0","id":"meta-call-overmax","method":"tools/call","params":{"name":"fixture_media","_meta":{"x":1.7976931348623159e308},"arguments":{}}}`,
		`{"jsonrpc":"2.0","id":"meta-call-max","method":"tools/call","params":{"name":"fixture_media","_meta":{"x":1.7976931348623157e308},"arguments":{}}}`,
		`{"jsonrpc":"2.0","id":"meta-ping","method":"ping","params":{"_meta":{"x":1e400}}}`,
		`{"jsonrpc":"2.0","id":"meta-list","method":"tools/list","params":{"_meta":{"x":1e400}}}`,
		`{"jsonrpc":"2.0","id":"meta-task","method":"tasks/get","params":{"taskId":"x","_meta":{"x":1e400}}}`,
	} {
		p.step(raw)
	}

	// Result _meta with a non-finite number fails response marshaling in Go:
	// the response line is dropped and later requests still work.
	for _, side := range []*procClient{p.goS.pc, p.blood.pc} {
		if err := side.send(`{"jsonrpc":"2.0","id":"drop","method":"tools/call","params":{"name":"fixture_media","arguments":{"meta":{"a":1e400}}}}`); err != nil {
			t.Fatal(err)
		}
	}
	gl, gok := p.goS.pc.recv(250 * time.Millisecond)
	bl, bok := p.blood.pc.recv(250 * time.Millisecond)
	if gok || bok {
		t.Fatalf("non-finite result _meta should drop response: go ok=%v %q; blood ok=%v %q", gok, gl, bok, bl)
	}
	p.step(`{"jsonrpc":"2.0","id":"after-drop","method":"ping"}`)
	p.finishClean()

	// First initialize with overflow _meta: both reject with initialize's
	// unmarshal error wrapper.
	p2 := newMCPPair(t, nil)
	p2.step(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"},"_meta":{"x":1e400}}}`)
	p2.finishClean()
}

func TestMCPTaskResultOverflowMeta(t *testing.T) {
	p := newMCPPair(t, tasksEnv("100"))
	p.initLegacy("2025-06-18")
	raw := `{"jsonrpc":"2.0","id":"tmeta","method":"tools/call","params":{` + taskRequestMeta(true, "sessA") + `,"name":"cave__bash","arguments":{"text":"x","delay_ms":260,"mode":"media","meta":{"a":1e400}}}}`
	handle := p.step(raw)
	var parsed struct {
		Result struct {
			TaskID string `json:"taskId"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(handle), &parsed); err != nil || parsed.Result.TaskID == "" {
		t.Fatalf("task handle = %s err=%v", handle, err)
	}
	time.Sleep(380 * time.Millisecond)
	got := p.step(tasksGetLine("tg", parsed.Result.TaskID, true, "sessA"))
	if !strings.Contains(got, `"status":"failed"`) || !strings.Contains(got, `"message":"json: error calling MarshalJSON for type *server.mcpToolCallResult: json: unsupported value: +Inf"`) {
		t.Fatalf("task overflow result = %s", got)
	}
	p.finishClean()
}
