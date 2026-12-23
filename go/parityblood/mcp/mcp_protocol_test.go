//go:build parityblood

package server

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func (p *mcpPair) expectNoLineBoth(wait time.Duration) {
	p.t.Helper()
	gs, gok := p.goS.pc.recv(wait)
	bs, bok := p.blood.pc.recv(wait)
	if gok || bok {
		p.t.Fatalf("unexpected line: go ok=%v %q; blood ok=%v %q", gok, gs, bok, bs)
	}
}

func TestMCPInitializePingListAndErrors(t *testing.T) {
	p := newMCPPair(t, nil)
	init := p.initLegacy("2025-06-18")
	if !strings.Contains(init, `"protocolVersion":"2025-06-18"`) || !strings.Contains(init, `"serverInfo":{"name":"cave-tools","version":"1.2.3"}`) || !strings.Contains(init, `"capabilities":{"tools":{}}`) {
		t.Fatalf("initialize result = %s", init)
	}
	// notifications/initialized produces no frame.
	p.sendBoth(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	p.expectNoLineBoth(80 * time.Millisecond)
	for _, tc := range []struct {
		raw string
	}{
		{`{"jsonrpc":"2.0","id":2,"method":"ping"}`},
		{`{"jsonrpc":"2.0","id":"abc","method":"ping","params":null}`},
		{`{"jsonrpc":"2.0","id":"\ud83d\ude00","method":"ping"}`},
	} {
		line := p.step(tc.raw)
		if !strings.Contains(line, `"result":{}`) {
			t.Fatalf("ping response = %s", line)
		}
	}
	list := p.step(`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{}}`)
	var listResp struct {
		Result struct {
			Tools []struct {
				Name        string                 `json:"name"`
				Annotations map[string]any         `json:"annotations"`
				Description string                 `json:"description"`
				InputSchema map[string]any         `json:"inputSchema"`
				Meta        map[string]interface{} `json:"_meta"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(list), &listResp); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range listResp.Result.Tools {
		names = append(names, tool.Name)
	}
	wantNames := []string{"cave__bash", "cave__bash_start", "fixture_media", "fixture_slow", "fixture_job_set", "z_fixture_last"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("tools order = %v, want %v", names, wantNames)
	}
	if !strings.Contains(list, `"title":"Bash fixture"`) || !strings.Contains(list, `"readOnlyHint":true`) {
		t.Fatalf("tool annotations missing: %s", list)
	}
	if !strings.Contains(list, `Order fixture <&> with _meta`) || strings.Contains(list, `\u003c`) {
		t.Fatalf("tool listing escaped HTML: %s", list)
	}

	missingArgs := p.step(`{"jsonrpc":"2.0","id":110,"method":"tools/call","params":{"name":"cave__bash"}}`)
	if !strings.Contains(missingArgs, `"text":"<absent>"`) {
		t.Fatalf("missing arguments result = %s", missingArgs)
	}
	errorCases := []string{
		`{"jsonrpc":"2.0","id":4,"method":"nope"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"cave__nope","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"cave__bash","arguments":[]}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"cave__bash","arguments":null}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"cave__bash","arguments":"x"}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"cave__bash","arguments":true}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"cave__bash","arguments":3}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"cave__nope"}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call"}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":null}`,
		`{"jsonrpc":"2.0","id":141,"method":"tools/call","params":[]}`,
		`{"jsonrpc":"2.0","id":142,"method":"tools/call","params":[1,2]}`,
		`{"jsonrpc":"2.0","id":143,"method":"tools/call","params":"x"}`,
		`{"jsonrpc":"2.0","id":144,"method":"tools/call","params":true}`,
		`{"jsonrpc":"2.0","id":145,"method":"tools/call","params":3}`,
		`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"arguments":{}}}`,
		`{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":null,"arguments":{}}}`,
		`{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":123,"arguments":{}}}`,
		`{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"cave__bash","_meta":5}}`,
		`{"jsonrpc":"2.0","id":19,"method":"tools/list","params":[]}`,
		`{"jsonrpc":"2.0","id":20,"method":"tools/list","params":{"cursor":123}}`,
	}
	for _, raw := range errorCases {
		line := p.step(raw)
		if !strings.Contains(line, `"error"`) {
			t.Fatalf("expected error for %s, got %s", raw, line)
		}
	}
	// Duplicate keys: last wins; non-finite/overflow IDs truncate like Go's int64 conversion.
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":1.7,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":1e20,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":-0.0,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":"dupkey","method":"ping","method":"nope"}`,
		`{"jsonrpc":"2.0","id":"methodnull","method":null}`,
		`{"jsonrpc":"2.0","id":999999999999999999999999999999,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":"pnull","method":"ping","params":null}`,
	} {
		p.step(raw)
	}
	p.finishClean()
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
		{"", "2025-11-25"},
		{"2026-07-28", "2025-11-25"},
	} {
		t.Run(tc.requested, func(t *testing.T) {
			p := newMCPPair(t, nil)
			out := p.initLegacy(tc.requested)
			if !strings.Contains(out, `"protocolVersion":"`+tc.want+`"`) {
				t.Fatalf("initialize = %s, want protocolVersion %s", out, tc.want)
			}
			p.finishClean()
		})
	}
}

func TestMCPInstructionsAndCapabilities(t *testing.T) {
	extra := map[string]string{
		"CAVE_MCP_INSTRUCTIONS":    "Use fixtures <&>\ncarefully",
		"CAVE_MCP_CAPABILITIES":    `{"experimental":{"x":1,"a":[true,null]},"extensions":{"vendor/ext":{"k":"v"}},"logging":{},"prompts":{"listChanged":true},"resources":{"subscribe":true,"listChanged":true},"tools":{"listChanged":true},"completions":{}}`,
		"CAVE_TOOLS_TASKS":         "1",
		"CAVE_TOOLS_TASK_AFTER_MS": "100",
	}
	p := newMCPPair(t, extra)
	init := p.initLegacy("2025-06-18")
	if !strings.Contains(init, `"instructions":"Use fixtures <&>\ncarefully"`) || strings.Contains(init, `\u003c`) {
		t.Fatalf("initialize instructions = %s", init)
	}
	if strings.Contains(init, `"extensions"`) {
		t.Fatalf("legacy initialize must hide extensions: %s", init)
	}
	if !strings.Contains(init, `"experimental"`) || !strings.Contains(init, `"resources":{"listChanged":true,"subscribe":true}`) {
		t.Fatalf("custom capabilities = %s", init)
	}
	discover := p.step(`{"jsonrpc":"2.0","id":2,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	wantFragments := []string{
		`"supportedVersions":["2026-07-28","2025-11-25","2025-06-18","2025-03-26","2024-11-05"]`,
		`"extensions":{"io.modelcontextprotocol/tasks":{},"vendor/ext":{"k":"v"}}`,
		`"experimental":{"a":[true,null],"x":1}`,
		`"prompts":{"listChanged":true}`,
		`"tools":{"listChanged":true}`,
		`"instructions":"Use fixtures <&>\ncarefully"`,
	}
	for _, frag := range wantFragments {
		if !strings.Contains(discover, frag) {
			t.Fatalf("discover missing %s: %s", frag, discover)
		}
	}
	// tools/list modern with custom caps unaffected.
	p.step(`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	p.finishClean()
}

func TestMCPPreInitializeRejections(t *testing.T) {
	p := newMCPPair(t, map[string]string{"CAVE_TOOLS_TASKS": "1"})
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"cave__bash"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":4,"method":"server/discover","params":{}}`,
		`{"jsonrpc":"2.0","id":5,"method":"server/discover"}`,
		`{"jsonrpc":"2.0","id":6,"method":"tasks/get","params":{"taskId":"x"}}`,
		`{"jsonrpc":"2.0","id":7,"method":"resources/list","params":{}}`,
		`{"jsonrpc":"2.0","id":8,"method":"prompts/list","params":{}}`,
		`{"jsonrpc":"2.0","id":9,"method":"unknownmethod"}`,
		`{"jsonrpc":"2.0","id":"req","method":"nope","params":{"a":1}}`,
	} {
		p.step(raw)
	}
	p.sendBoth(`{"jsonrpc":"2.0","method":"nope","params":{"a":1}}`)
	p.sendBoth(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	p.sendBoth(`{"jsonrpc":"2.0","id":null,"method":"ping"}`)
	p.expectNoLineBoth(120 * time.Millisecond)
	p.finishClean()
}

func TestMCPInitializeErrors(t *testing.T) {
	p := newMCPPair(t, nil)
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":10,"method":"initialize"}`,
		`{"jsonrpc":"2.0","id":11,"method":"initialize","params":null}`,
		`{"jsonrpc":"2.0","id":12,"method":"initialize","params":[]}`,
		`{"jsonrpc":"2.0","id":13,"method":"initialize","params":{"protocolVersion":123}}`,
		`{"jsonrpc":"2.0","id":14,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":5}}`,
		`{"jsonrpc":"2.0","id":15,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":"bad"}}`,
		`{"jsonrpc":"2.0","id":16,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":5}}}`,
		`{"jsonrpc":"2.0","id":18,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{"roots":5}}}`,
		`{"jsonrpc":"2.0","id":19,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{"extensions":[]}}}`,
	} {
		line := p.step(raw)
		if !strings.Contains(line, `"error"`) {
			t.Fatalf("expected initialize error for %s got %s", raw, line)
		}
	}
	// Successful initialize then duplicate panics the reference server and probe alike.
	p.initLegacy("2025-06-18")
	// initialize params clientInfo/capabilities null accepted (root clientInfo optional).
	p2 := newMCPPair(t, nil)
	p2.step(`{"jsonrpc":"2.0","id":17,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	p2.finishClean()
	p.finishClean()
}

func TestMCPNotificationIDsAndCancelled(t *testing.T) {
	p := newMCPPair(t, nil)
	initLine := p.initLegacy("2025-06-18")
	_ = initLine
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":"n1","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"n2","method":"notifications/cancelled","params":{"requestId":999}}`,
		`{"jsonrpc":"2.0","id":"n3","method":"notifications/cancelled"}`,
		`{"jsonrpc":"2.0","id":"n4","method":"notifications/cancelled","params":null}`,
		`{"jsonrpc":"2.0","id":"np","method":"notifications/progress","params":{"progressToken":"t","progress":1}}`,
		`{"jsonrpc":"2.0","id":"c1","method":"notifications/cancelled","params":{"requestId":true}}`,
		`{"jsonrpc":"2.0","id":"c2","method":"notifications/cancelled","params":{"requestId":{}}}`,
		`{"jsonrpc":"2.0","id":"c3","method":"notifications/cancelled","params":{"requestId":1.7}}`,
	} {
		p.step(raw)
	}
	// Notifications with invalid json/meta are silently dropped (no response).
	p.sendBoth(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"bad","_meta":5}}`)
	p.sendBoth(`{"jsonrpc":"2.0","method":"notifications/cancelled"}`)
	p.sendBoth(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"t"}}`)
	p.expectNoLineBoth(120 * time.Millisecond)
	p.step(`{"jsonrpc":"2.0","id":"after","method":"ping"}`)
	p.finishClean()
}

func TestMCPModernProtocolFlow(t *testing.T) {
	extra := map[string]string{"CAVE_TOOLS_TASKS": "1", "CAVE_MCP_INSTRUCTIONS": "hello <&>"}
	p := newMCPPair(t, extra)
	modernMeta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
	discover := p.step(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + modernMeta + `}}`)
	if !strings.Contains(discover, `"resultType":"complete"`) || !strings.Contains(discover, `"io.modelcontextprotocol/tasks":{}`) || !strings.Contains(discover, `"instructions":"hello <&>"`) {
		t.Fatalf("discover = %s", discover)
	}
	p.step(`{"jsonrpc":"2.0","id":"a","method":"tools/list","params":{` + modernMeta + `}}`)
	p.step(`{"jsonrpc":"2.0","id":"b","method":"tools/call","params":{"name":"cave__bash","arguments":{"text":"ok","isError":true,"meta":{"k":"v","io.modelcontextprotocol/serverInfo":{"x":1}}},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	p.step(`{"jsonrpc":"2.0","id":"c","method":"ping","params":{` + modernMeta + `}}`)
	p.step(`{"jsonrpc":"2.0","id":"d","method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{},"clientInfo":{"name":"c","version":"1"},` + modernMeta + `}}`)
	p.step(`{"jsonrpc":"2.0","id":"e","method":"tools/call","params":{"name":"cave__bash","arguments":{"text":"m"},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":"f","method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":"g","method":"prompts/list","params":{` + modernMeta + `}}`,
		`{"jsonrpc":"2.0","id":"h","method":"resources/list","params":{` + modernMeta + `}}`,
		`{"jsonrpc":"2.0","id":"i","method":"resources/templates/list","params":{` + modernMeta + `}}`,
		`{"jsonrpc":"2.0","id":"j","method":"logging/setLevel","params":{"level":"info",` + modernMeta + `}}`,
		`{"jsonrpc":"2.0","id":"k","method":"resources/subscribe","params":{"uri":"file:///a",` + modernMeta + `}}`,
		`{"jsonrpc":"2.0","id":"k2","method":"resources/unsubscribe","params":{"uri":"file:///a",` + modernMeta + `}}`,
		`{"jsonrpc":"2.0","id":"l","method":"completion/complete","params":{"ref":{"type":"ref/prompt","name":"x"},"argument":{"name":"a","value":"v"},` + modernMeta + `}}`,
		`{"jsonrpc":"2.0","id":"m","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`,
		`{"jsonrpc":"2.0","id":"n","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":"bad"}}}`,
		`{"jsonrpc":"2.0","id":"o","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01","io.modelcontextprotocol/clientCapabilities":{}}}}`,
		`{"jsonrpc":"2.0","id":"p","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{"roots":5}}}}`,
		`{"jsonrpc":"2.0","id":"q","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":null}}}`,
		`{"jsonrpc":"2.0","id":"r","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/logLevel":5}}}`,
		`{"jsonrpc":"2.0","id":"s","method":"prompts/list","params":{"cursor":"bad"}}`,
		`{"jsonrpc":"2.0","id":"t","method":"resources/list","params":{"cursor":"bad"}}`,
		`{"jsonrpc":"2.0","id":"u","method":"resources/templates/list","params":{"cursor":"bad"}}`,
	} {
		p.step(raw)
	}
	p.finishClean()
}

func TestMCPToolsCallContentAndMeta(t *testing.T) {
	p := newMCPPair(t, nil)
	p.initLegacy("2025-06-18")
	media := p.step(`{"jsonrpc":"2.0","id":"c2","method":"tools/call","params":{"name":"fixture_media","arguments":{}}}`)
	if !strings.Contains(media, `"type":"image"`) || !strings.Contains(media, `"blob":"JVBERi0="`) || !strings.Contains(media, `"mimeType":"application/pdf"`) {
		t.Fatalf("media = %s", media)
	}
	body := "a <tag> & b \u2028 \u2029"
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "html", "method": "tools/call", "params": map[string]any{"name": "cave__bash", "arguments": map[string]any{"mode": "echo", "text": body, "isError": true, "meta": map[string]any{"b": 2, "a": "<x>"}}}})
	line := p.step(string(raw))
	if strings.Contains(line, `\u003c`) || strings.Contains(line, `\u0026`) {
		t.Fatalf("HTML escaped: %s", line)
	}
	// Arguments object duplicate keys/numbers and echo go through Go's map JSON encoding.
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":"e1","method":"tools/call","params":{"name":"cave__bash","arguments":{"mode":"echo","a":1,"b":2.5,"c":1e20,"d":-0,"e":true,"f":null,"g":[1,"<&>",{"z":1,"a":2}],"g":2}}}`,
		`{"jsonrpc":"2.0","id":"e2","method":"tools/call","params":{"name":"cave__bash","arguments":{"mode":"media","isError":true,"meta":{"z":2,"a":"<x>","nested":{"b":1,"a":0.0}}}}}`,
		`{"jsonrpc":"2.0","id":"e3","method":"tools/call","params":{"name":"cave__bash","arguments":{"mode":"media","server_info_in_meta":true}}}`,
		`{"jsonrpc":"2.0","id":"e4","method":"tools/call","params":{"name":"cave__bash","arguments":{"mode":"empty","isError":false}}}`,
		`{"jsonrpc":"2.0","id":"e5","method":"tools/call","params":{"name":"cave__bash","arguments":{"mode":"nil_content"}}}`,
		`{"jsonrpc":"2.0","id":"e6","method":"tools/call","params":{"name":"cave__bash","arguments":{"meta":{"a":1},"server_info_in_meta":true,"text":"t"}}}`,
		`{"jsonrpc":"2.0","id":"e7","method":"tools/call","params":{"name":"cave__bash","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":"e8","method":"tools/call","params":{"name":"cave__bash","arguments":{"text":"abs"}}}`,
		`{"jsonrpc":"2.0","id":"e9","method":"tools/call","params":{"name":"fixture_media","arguments":{"isError":true,"meta":{"x":"<&>"}}}}`,
	} {
		line := p.step(raw)
		if strings.Contains(line, `\u003c`) && strings.Contains(raw, `"<`) {
			t.Fatalf("escaped HTML in response: %s", line)
		}
	}
	p.finishClean()
}

func TestMCPProgressAndOutgoingNotifications(t *testing.T) {
	p := newMCPPair(t, nil)
	p.initLegacy("2025-06-18")
	lines := p.expectLines(4, `{"jsonrpc":"2.0","id":"pr1","method":"tools/call","params":{"name":"cave__bash","arguments":{"progress_steps":3,"progress_ms":5,"text":"finished"},"_meta":{"progressToken":"tok-1"}}}`)
	for i := 0; i < 3; i++ {
		if !strings.Contains(lines[i], `"method":"notifications/progress"`) || !strings.Contains(lines[i], fmt.Sprintf(`"message":"step %d"`, i+1)) || !strings.Contains(lines[i], `"progressToken":"tok-1"`) {
			t.Fatalf("progress line %d = %s", i, lines[i])
		}
	}
	if !strings.Contains(lines[3], `"id":"pr1"`) || !strings.Contains(lines[3], `"text":"finished"`) {
		t.Fatalf("call response = %s", lines[3])
	}
	for _, tok := range []string{"42", "true", "1.5", `{"a":1}`, `"str"`} {
		raw := fmt.Sprintf(`{"jsonrpc":"2.0","id":"pt","method":"tools/call","params":{"name":"cave__bash","arguments":{"progress_steps":1},"_meta":{"progressToken":%s}}}`, tok)
		lines = p.expectLines(2, raw)
		if !strings.Contains(lines[0], `"method":"notifications/progress"`) || !strings.Contains(lines[0], `"message":"step 1"`) {
			t.Fatalf("token %s progress = %s", tok, lines[0])
		}
	}
	// Null progress token suppresses notifications.
	lines = p.expectLines(1, `{"jsonrpc":"2.0","id":"pn","method":"tools/call","params":{"name":"cave__bash","arguments":{"progress_steps":2},"_meta":{"progressToken":null}}}`)
	if !strings.Contains(lines[0], `"id":"pn"`) {
		t.Fatalf("null token response = %s", lines[0])
	}
	// Progress with non-integer/large steps and failure after progress.
	p.expectLines(1, `{"jsonrpc":"2.0","id":"pf","method":"tools/call","params":{"name":"cave__bash","arguments":{"progress_steps":1,"fail_protocol":"boom","meta":{"a":1}}}}`)
	p.finishClean()
}

func TestMCPCancellationAndConcurrency(t *testing.T) {
	p := newMCPPair(t, nil)
	p.initLegacy("2025-06-18")
	start := time.Now()
	p.sendBoth(`{"jsonrpc":"2.0","id":"cancelme","method":"tools/call","params":{"name":"fixture_slow","arguments":{"delay_ms":3000,"label":"never"}}}`)
	time.Sleep(80 * time.Millisecond)
	p.sendBoth(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"cancelme","reason":"user"}}`)
	gs, bs := p.recvBoth(2 * time.Second)
	compareRawLine(t, "cancelled response", gs, bs)
	if !strings.Contains(gs, `"code":-32603`) || !strings.Contains(gs, `"context canceled"`) {
		t.Fatalf("cancelled response = %s", gs)
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("cancellation took %v", elapsed)
	}
	// Wrong request ID type does not cancel a numeric-id call.
	p.sendBoth(`{"jsonrpc":"2.0","id":777,"method":"tools/call","params":{"name":"fixture_slow","arguments":{"delay_ms":200,"label":"seven"}}}`)
	time.Sleep(30 * time.Millisecond)
	p.sendBoth(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"777"}}`)
	p.expectNoLineBoth(60 * time.Millisecond)
	p.sendBoth(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":777}}`)
	gs, bs = p.recvBoth(2 * time.Second)
	compareRawLine(t, "numeric cancel", gs, bs)
	if !strings.Contains(gs, `"context canceled"`) {
		t.Fatalf("numeric cancel response = %s", gs)
	}
	// Concurrent calls: slow and fast in flight; fast returns first.
	p.sendBoth(`{"jsonrpc":"2.0","id":"slow","method":"tools/call","params":{"name":"fixture_slow","arguments":{"delay_ms":350,"label":"S"}}}`)
	p.sendBoth(`{"jsonrpc":"2.0","id":"fast","method":"tools/call","params":{"name":"fixture_slow","arguments":{"delay_ms":10,"label":"F"}}}`)
	orderGo := []string{}
	orderBlood := []string{}
	type lineRec struct {
		label string
		line  string
		at    time.Time
	}
	chGo := make(chan lineRec, 2)
	chBlood := make(chan lineRec, 2)
	go func() {
		for i := 0; i < 2; i++ {
			line, ok := p.goS.pc.recv(2 * time.Second)
			if ok {
				chGo <- lineRec{"go", line, time.Now()}
			}
		}
	}()
	go func() {
		for i := 0; i < 2; i++ {
			line, ok := p.blood.pc.recv(2 * time.Second)
			if ok {
				chBlood <- lineRec{"blood", line, time.Now()}
			}
		}
	}()
	gotGo := map[string]string{}
	gotBlood := map[string]string{}
	fastAt := map[string]time.Time{}
	slowAt := map[string]time.Time{}
	for i := 0; i < 4; i++ {
		select {
		case r := <-chGo:
			id := responseID(t, r.line)
			if _, dup := gotGo[id]; dup {
				t.Fatalf("go duplicate response id %s", id)
			}
			gotGo[id] = r.line
			if id == "fast" {
				fastAt["go"] = r.at
			} else {
				slowAt["go"] = r.at
			}
			orderGo = append(orderGo, id)
		case r := <-chBlood:
			id := responseID(t, r.line)
			if _, dup := gotBlood[id]; dup {
				t.Fatalf("blood duplicate response id %s", id)
			}
			gotBlood[id] = r.line
			if id == "fast" {
				fastAt["blood"] = r.at
			} else {
				slowAt["blood"] = r.at
			}
			orderBlood = append(orderBlood, id)
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out collecting concurrent responses; go order=%v blood order=%v", orderGo, orderBlood)
		}
	}
	for _, id := range []string{"fast", "slow"} {
		compareRawLine(t, "concurrent id "+id, gotGo[id], gotBlood[id])
	}
	if !slowAt["go"].After(fastAt["go"]) || !slowAt["blood"].After(fastAt["blood"]) {
		t.Fatalf("fast did not finish before slow: go order=%v blood order=%v", orderGo, orderBlood)
	}
	// Ensure response collection didn't break framing.
	p.step(`{"jsonrpc":"2.0","id":"after-conc","method":"ping"}`)
	p.finishClean()
}

func responseID(t *testing.T, line string) string {
	t.Helper()
	var msg struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("bad response line %q: %v", line, err)
	}
	return string(msg.ID)
}

func TestMCPFramingSplitCoalesced(t *testing.T) {
	p := newMCPPair(t, nil)
	init := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"split","version":"0"}}}`)
	half := len(init) / 2
	for _, side := range []*procClient{p.goS.pc, p.blood.pc} {
		if err := side.writeRaw(init[:half]); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(60 * time.Millisecond)
	for _, side := range []*procClient{p.goS.pc, p.blood.pc} {
		if err := side.writeRaw(append(append([]byte(nil), init[half:]...), '\n')); err != nil {
			t.Fatal(err)
		}
	}
	gs, bs := p.recvBoth(3 * time.Second)
	compareRawLine(t, "split initialize", gs, bs)
	p.sendBoth(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	// Coalesced pings must yield both responses.
	p.sendBoth(`{"jsonrpc":"2.0","id":"p1","method":"ping"}` + "\n" + `{"jsonrpc":"2.0","id":7,"method":"ping"}` + "\n")
	got := map[string]string{}
	for i := 0; i < 2; i++ {
		gs, bs := p.recvBoth(3 * time.Second)
		id := responseID(t, gs)
		if id != responseID(t, bs) {
			t.Fatalf("coalesced order mismatch: go %s blood %s", gs, bs)
		}
		compareRawLine(t, "coalesced ping "+id, gs, bs)
		if len(got) > 0 && got[id] != "" {
			t.Fatalf("duplicate id %s", id)
		}
		got[id] = gs
	}
	if len(got) != 2 {
		t.Fatalf("got %d coalesced responses", len(got))
	}
	// Split tools/call at byte 17.
	callBytes := []byte(`{"jsonrpc":"2.0","id":"split-call","method":"tools/call","params":{"name":"cave__bash","arguments":{"command":"printf split-ok","description":"split","text":"split-ok"}}}`)
	cut := 17
	for _, side := range []*procClient{p.goS.pc, p.blood.pc} {
		if err := side.writeRaw(callBytes[:cut]); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(60 * time.Millisecond)
	for _, side := range []*procClient{p.goS.pc, p.blood.pc} {
		if err := side.writeRaw(append(append([]byte(nil), callBytes[cut:]...), '\n')); err != nil {
			t.Fatal(err)
		}
	}
	gs, bs = p.recvBoth(3 * time.Second)
	compareRawLine(t, "split tools/call", gs, bs)
	// CRLF, blank lines, no newline then newline.
	for _, side := range []*procClient{p.goS.pc, p.blood.pc} {
		if err := side.writeRaw([]byte("\r\n\r\n{\"jsonrpc\":\"2.0\",\"id\":\"cr\",\"method\":\"ping\"}")); err != nil {
			t.Fatal(err)
		}
	}
	gs, bs = p.recvBoth(3 * time.Second)
	compareRawLine(t, "crlf ping", gs, bs)
	if !strings.Contains(gs, `"id":"cr"`) {
		t.Fatalf("crlf response = %s", gs)
	}
	for _, side := range []*procClient{p.goS.pc, p.blood.pc} {
		if err := side.writeRaw([]byte("\r\n")); err != nil {
			t.Fatal(err)
		}
	}
	p.expectNoLineBoth(100 * time.Millisecond)
	p.finishClean()
}

func TestMCPMalformedInputs(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
	}{
		{"bad_json", []byte("{bad_json}\n")},
		{"not_json", []byte("not_json\n")},
		{"empty_obj", []byte("{}\n")},
		{"empty_arr", []byte("[]\n")},
		{"null_line", []byte("null\n")},
		{"wrong_version", []byte("{\"jsonrpc\":\"1.0\",\"id\":1,\"method\":\"ping\"}\n")},
		{"no_version", []byte("{\"id\":1,\"method\":\"ping\"}\n")},
		{"id_bool", []byte("{\"jsonrpc\":\"2.0\",\"id\":true,\"method\":\"ping\"}\n")},
		{"id_obj", []byte("{\"jsonrpc\":\"2.0\",\"id\":{},\"method\":\"ping\"}\n")},
		{"id_arr", []byte("{\"jsonrpc\":\"2.0\",\"id\":[1],\"method\":\"ping\"}\n")},
		{"method_num", []byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":5}\n")},
		{"no_id_no_method", []byte("{\"jsonrpc\":\"2.0\"}\n")},
		{"null_id_no_method", []byte("{\"jsonrpc\":\"2.0\",\"id\":null}\n")},
		{"trailing_space_frames", []byte("{\"jsonrpc\":\"2.0\",\"method\":\"nope\"} {\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\n")},
		{"deep_1001", []byte(`{"jsonrpc":"2.0","id":1,"method":"ping","params":` + strings.Repeat("[", 1001) + strings.Repeat("]", 1001) + "}\n")},
		{"batch_numbers", []byte("[1,2]\n")},
		{"nested_array_msg", []byte("[[{\"jsonrpc\":\"2.0\",\"id\":\"x\",\"method\":\"ping\"}]]\n")},
		{"unexpected_eof", []byte("{\"jsonrpc\":\"2.0\"")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rawFatalCase(t, tc.name, tc.in, nil, nil)
		})
	}
	// Valid initialize followed by malformed input: the first response is flushed,
	// then the transport fails with exit 1 and matching stderr.
	initLine := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"clientInfo\":{\"name\":\"c\",\"version\":\"1\"}}}\n"
	p := newMCPPair(t, nil)
	p.sendBoth(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`)
	gs, bs := p.recvBoth(3 * time.Second)
	compareRawLine(t, "pre-fatal init", gs, bs)
	_ = initLine
	for _, side := range []*procClient{p.goS.pc, p.blood.pc} {
		if err := side.writeRaw([]byte("{bad\n")); err != nil {
			t.Fatal(err)
		}
	}
	gc, ge := p.goS.pc.closeStdinAndWait(4 * time.Second)
	bc, be := p.blood.pc.closeStdinAndWait(4 * time.Second)
	if gc != 1 || bc != 1 {
		t.Fatalf("exit codes after valid+bad: go=%d blood=%d\ngo stderr=%q\nblood stderr=%q", gc, bc, ge, be)
	}
	if ge != be {
		t.Fatalf("fatal stderr differs\ngo:    %q\nblood: %q", ge, be)
	}
}

func TestMCPCrashPaths(t *testing.T) {
	// Duplicate initialize panics inside the Go SDK middleware (nil deref).
	p := newMCPPair(t, nil)
	p.initLegacy("2025-06-18")
	for _, side := range []*procClient{p.goS.pc, p.blood.pc} {
		_ = side.send(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	}
	time.Sleep(120 * time.Millisecond)
	gc, ge := p.goS.pc.closeStdinAndWait(4 * time.Second)
	bc, be := p.blood.pc.closeStdinAndWait(4 * time.Second)
	if gc != 2 || bc != 2 {
		t.Fatalf("duplicate initialize exit codes: go=%d blood=%d\n%s\n%s", gc, bc, ge, be)
	}
	if !strings.Contains(ge, "panic: runtime error") || !strings.Contains(be, "panic: runtime error") {
		t.Fatalf("panic markers missing: go=%q blood=%q", ge, be)
	}
	if !strings.HasPrefix(ge, bootLine+"\n") || !strings.HasPrefix(be, bootLine+"\n") {
		t.Fatalf("boot line missing: go=%q blood=%q", ge, be)
	}
	// tasks/get params:null and missing params dereference nil in both implementations.
	for _, raw := range []string{
		`{"jsonrpc":"2.0","id":4,"method":"tasks/get","params":null}`,
		`{"jsonrpc":"2.0","id":5,"method":"tasks/get"}`,
	} {
		p2 := newMCPPair(t, map[string]string{"CAVE_TOOLS_TASKS": "1"})
		p2.initLegacy("2025-06-18")
		for _, side := range []*procClient{p2.goS.pc, p2.blood.pc} {
			_ = side.send(raw)
		}
		time.Sleep(120 * time.Millisecond)
		gc, ge := p2.goS.pc.closeStdinAndWait(4 * time.Second)
		bc, be := p2.blood.pc.closeStdinAndWait(4 * time.Second)
		if gc != 2 || bc != 2 {
			t.Fatalf("tasks crash %s exit codes: go=%d blood=%d\n%s\n%s", raw, gc, bc, ge, be)
		}
		if !strings.Contains(ge, "panic: runtime error") || !strings.Contains(be, "panic: runtime error") {
			t.Fatalf("tasks crash %s panic markers missing: go=%q blood=%q", raw, ge, be)
		}
	}
}

func TestMCPEOFShutdownAndDrain(t *testing.T) {
	p := newMCPPair(t, nil)
	p.initLegacy("2025-06-18")
	p.step(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	gc, ge := p.goS.pc.closeStdinAndWait(4 * time.Second)
	bc, be := p.blood.pc.closeStdinAndWait(4 * time.Second)
	if gc != 0 || bc != 0 {
		t.Fatalf("EOF exit codes: go=%d blood=%d\n%s\n%s", gc, bc, ge, be)
	}
	if ge != bootLine+"\n" || be != bootLine+"\n" {
		t.Fatalf("EOF stderr = go:%q blood:%q", ge, be)
	}

	// EOF with a cancellable in-flight call drops the response and exits promptly.
	p2 := newMCPPair(t, nil)
	p2.initLegacy("2025-06-18")
	p2.sendBoth(`{"jsonrpc":"2.0","id":"e1","method":"tools/call","params":{"name":"fixture_slow","arguments":{"delay_ms":250,"label":"eof"}}}`)
	time.Sleep(60 * time.Millisecond)
	start := time.Now()
	gc, ge = p2.goS.pc.closeStdinAndWait(3 * time.Second)
	bc, be = p2.blood.pc.closeStdinAndWait(3 * time.Second)
	if gc != 0 || bc != 0 {
		t.Fatalf("EOF in-flight exit codes: go=%d blood=%d\n%s\n%s", gc, bc, ge, be)
	}
	if time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("EOF in-flight cancellation too slow: %v", time.Since(start))
	}
	if gs, bs := drainLines(p2.goS.pc), drainLines(p2.blood.pc); len(gs) != 0 || len(bs) != 0 {
		t.Fatalf("unexpected response after EOF: go=%v blood=%v", gs, bs)
	}
	// EOF while a promoted task runs must not wait for the detached tool.
	p3 := newMCPPair(t, map[string]string{
		"CAVE_TOOLS_TASKS": "1", "CAVE_TOOLS_TASK_AFTER_MS": "50",
		"CAVE_MCP_FIXED_TIME_NS": "1700000000123456789", "CAVE_MCP_DETERMINISTIC_IDS": "1",
	})
	p3.initLegacy("2025-06-18")
	p3.step(`{"jsonrpc":"2.0","id":"t1","method":"tools/call","params":{"name":"cave__bash","arguments":{"text":"late","delay_ms":4000,"ignore_cancel":true},"_meta":{"sessionID":"sessA","io.modelcontextprotocol/clientCapabilities":{"extensions":{"io.modelcontextprotocol/tasks":{}}}}}}`)
	start = time.Now()
	gc, ge = p3.goS.pc.closeStdinAndWait(2 * time.Second)
	bc, be = p3.blood.pc.closeStdinAndWait(2 * time.Second)
	if gc != 0 || bc != 0 {
		t.Fatalf("EOF promoted exit codes: go=%d blood=%d\n%s\n%s", gc, bc, ge, be)
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("EOF promoted task waited %v", elapsed)
	}
}

func TestMCPInvalidUTF8AndLargeMessage(t *testing.T) {
	p := newMCPPair(t, nil)
	p.initLegacy("2025-06-18")
	for _, side := range []*procClient{p.goS.pc, p.blood.pc} {
		if err := side.writeRaw([]byte("{\"jsonrpc\":\"2.0\",\"id\":5,\"method\":\"ping\",\"x\":\"\xff\"}\n")); err != nil {
			t.Fatal(err)
		}
	}
	gs, bs := p.recvBoth(3 * time.Second)
	compareRawLine(t, "invalid UTF-8 ping", gs, bs)
	// 5 MiB text roundtrip; no quadratic buffering, clean stdout.
	var big strings.Builder
	big.Grow(5*1024*1024 + 64)
	for i := 0; i < 5*1024*1024/16; i++ {
		big.WriteString("abcdefghijklm<&>") // 16 chars, includes HTML chars
	}
	bigText := big.String()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": "big", "method": "tools/call",
		"params": map[string]any{"name": "cave__bash", "arguments": map[string]any{"text": bigText, "isError": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	line := p.step(string(payload))
	if !strings.Contains(line, `Order`) && !strings.Contains(line, `abcdefghijklm<&>`) {
		t.Fatalf("large response missing payload")
	}
	if time.Since(start) > 15*time.Second {
		t.Fatalf("5 MiB roundtrip took %v", time.Since(start))
	}
	p.finishClean()
}

func TestMCPBatches(t *testing.T) {
	initLegacy := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`
	for _, tc := range []struct {
		name string
		msgs []string
	}{
		{"one_call", []string{`[{"jsonrpc":"2.0","id":"b1","method":"ping"}]`}},
		{"two_calls", []string{`[{"jsonrpc":"2.0","id":"b1","method":"ping"},{"jsonrpc":"2.0","id":"b2","method":"ping"}]`}},
		{"call_plus_notif", []string{`[{"jsonrpc":"2.0","id":"b1","method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"}]`}},
		{"notif_only_then_ping", []string{`[{"jsonrpc":"2.0","method":"notifications/initialized"}]`, `{"jsonrpc":"2.0","id":"after","method":"ping"}`}},
		{"same_id_later_batch", []string{`[{"jsonrpc":"2.0","id":"x","method":"ping"}]`, `[{"jsonrpc":"2.0","id":"x","method":"ping"}]`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newMCPPair(t, nil)
			p.step(initLegacy)
			for _, m := range tc.msgs {
				if err := p.goS.pc.send(m); err != nil {
					t.Fatal(err)
				}
				if err := p.blood.pc.send(m); err != nil {
					t.Fatal(err)
				}
				time.Sleep(40 * time.Millisecond)
			}
			gs := drainLines(p.goS.pc)
			bs := drainLines(p.blood.pc)
			if strings.Join(gs, "\n") != strings.Join(bs, "\n") {
				t.Fatalf("batch stdout differs\ngo=%q\nblood=%q", gs, bs)
			}
			p.closeBothWait()
		})
	}
	// Batching is rejected for 2025-06-18 and later negotiated sessions.
	p := newMCPPair(t, nil)
	p.initLegacy("2025-06-18")
	p.sendBoth(`[{"jsonrpc":"2.0","id":"b1","method":"ping"}]`)
	gc, ge := p.goS.pc.closeStdinAndWait(3 * time.Second)
	bc, be := p.blood.pc.closeStdinAndWait(3 * time.Second)
	if gc != 1 || bc != 1 {
		t.Fatalf("modern batch exit codes: go=%d blood=%d\n%s\n%s", gc, bc, ge, be)
	}
	if ge != be {
		t.Fatalf("modern batch stderr differs\ngo=%q\nblood=%q", ge, be)
	}
}

func TestMCPBatchFatalCases(t *testing.T) {
	// Duplicate IDs and repeated notification batches are transport-fatal in Go.
	cases := []struct {
		name string
		in   []byte
	}{
		{"dup_id_batch", []byte(`[{"jsonrpc":"2.0","id":"x","method":"ping"},{"jsonrpc":"2.0","id":"x","method":"ping"}]` + "\n")},
		{"two_notif_batches", []byte(`[{"jsonrpc":"2.0","method":"a"}]` + "\n" + `[{"jsonrpc":"2.0","method":"b"}]` + "\n")},
		{"batch_mixed_bad", []byte(`[{"jsonrpc":"2.0","id":"ok","method":"ping"},{"bad":1}]` + "\n")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rawFatalCase(t, tc.name, tc.in, nil, nil)
		})
	}
}
