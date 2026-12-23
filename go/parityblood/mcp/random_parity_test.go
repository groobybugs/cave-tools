//go:build parityblood

package server

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
	"time"
)

var randomStrings = []string{
	"", "plain", "héllo 世界 🙂", "a <tag> & b", "line1\nline2\r\n\ttab", "quote \" slash \\ end",
	"\u2028\u2029", "\u0000\u0001\u001f", "é<&>\u007f", strings.Repeat("x", 40),
}

var randomNumbers = []float64{0, -0.0, 1, -1, 2.5, 0.1, 1e20, 1e-7, 1.5e-7, 1e-6, 123456.789, 9007199254740992, -3.25}

func randString(rng *rand.Rand) string {
	if rng.Intn(4) == 0 {
		return randomStrings[rng.Intn(len(randomStrings))]
	}
	runes := []rune("abcXYZ019_-<&>\"\\\n\té世🙂")
	n := rng.Intn(8)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteRune(runes[rng.Intn(len(runes))])
	}
	return b.String()
}

func randJSONValue(rng *rand.Rand, depth int) any {
	max := 7
	if depth <= 0 {
		max = 4
	}
	switch rng.Intn(max) {
	case 0:
		return nil
	case 1:
		return rng.Intn(2) == 0
	case 2:
		return randomNumbers[rng.Intn(len(randomNumbers))]
	case 3:
		return randString(rng)
	case 4:
		n := rng.Intn(4)
		arr := make([]any, n)
		for i := range arr {
			arr[i] = randJSONValue(rng, depth-1)
		}
		return arr
	case 5:
		n := rng.Intn(4)
		obj := map[string]any{}
		for i := 0; i < n; i++ {
			obj[randString(rng)] = randJSONValue(rng, depth-1)
		}
		return obj
	default:
		return rng.Intn(100)
	}
}

func randMeta(rng *rand.Rand, modern bool) map[string]any {
	meta := map[string]any{}
	if modern {
		meta["io.modelcontextprotocol/protocolVersion"] = "2026-07-28"
		meta["io.modelcontextprotocol/clientCapabilities"] = map[string]any{}
		return meta
	}
	if rng.Intn(2) == 0 {
		meta["sessionID"] = randString(rng)
	}
	if rng.Intn(5) == 0 {
		meta["ai.opencode/sessionID"] = randJSONValue(rng, 1)
	}
	if rng.Intn(4) == 0 {
		meta["progressToken"] = nil
	}
	return meta
}

func randomArguments(rng *rand.Rand) any {
	switch rng.Intn(10) {
	case 0:
		return nil
	case 1:
		return []any{}
	case 2:
		return "not-a-record"
	case 3:
		return 7
	case 4:
		return true
	case 5:
		return map[string]any{}
	default:
		args := map[string]any{}
		keys := []string{"text", "mode", "isError", "meta", "delay_ms", "progress_steps", "progress_ms", "ignore_cancel", "server_info_in_meta", "fail_protocol", "x", "nested", "jobId", "state", "end_ms", "start_fail"}
		for i := 0; i < 1+rng.Intn(5); i++ {
			k := keys[rng.Intn(len(keys))]
			switch k {
			case "mode":
				args[k] = []string{"", "media", "empty", "nil_content", "echo", "other"}[rng.Intn(6)]
			case "isError", "ignore_cancel", "server_info_in_meta", "start_fail":
				args[k] = rng.Intn(2) == 0
			case "delay_ms", "progress_ms":
				args[k] = []float64{0, 0.5, 1, 2, -1}[rng.Intn(5)]
			case "progress_steps":
				args[k] = 0
			case "fail_protocol":
				if rng.Intn(4) == 0 {
					args[k] = randString(rng)
				}
			case "meta":
				if rng.Intn(2) == 0 {
					args[k] = map[string]any{"a": randJSONValue(rng, 2), "z": randJSONValue(rng, 1)}
				} else {
					args[k] = randJSONValue(rng, 2)
				}
			case "text", "jobId", "state":
				args[k] = randString(rng)
			default:
				args[k] = randJSONValue(rng, 2)
			}
		}
		return args
	}
}

func randomRequestLine(rng *rand.Rand, seq int) []byte {
	id := seq
	var method string
	params := map[string]any{}
	switch rng.Intn(16) {
	case 0, 1, 2:
		method = "ping"
		if rng.Intn(2) == 0 {
			params = nil
		}
	case 3, 4:
		method = "tools/list"
		if rng.Intn(3) == 0 {
			params = map[string]any{"cursor": randString(rng)}
			if rng.Intn(4) == 0 {
				params = map[string]any{"cursor": randJSONValue(rng, 1)}
			}
		}
		if rng.Intn(3) == 0 {
			params["_meta"] = randMeta(rng, true)
		}
	case 5, 6, 7, 8, 9, 10, 11:
		method = "tools/call"
		names := []string{"cave__bash", "cave__bash_start", "fixture_media", "fixture_slow", "fixture_job_set", "unknown__tool", "", "fixture_slow"}
		name := names[rng.Intn(len(names))]
		args := randomArguments(rng)
		params = map[string]any{"name": name}
		if rng.Intn(10) != 0 {
			params["arguments"] = args
		}
		if rng.Intn(4) == 0 {
			params["_meta"] = randMeta(rng, rng.Intn(3) == 0)
		}
		if name == "fixture_slow" {
			if a, ok := params["arguments"].(map[string]any); ok {
				a["delay_ms"] = []float64{0, 0.5, 1}[rng.Intn(3)]
			} else {
				params["arguments"] = map[string]any{"delay_ms": 0, "label": randString(rng)}
			}
		}
		if name == "cave__bash_start" {
			if a, ok := params["arguments"].(map[string]any); ok {
				a["start_fail"] = rng.Intn(2) == 0
				a["jobId"] = "job-rand-" + string(rune('a'+rng.Intn(5)))
			} else {
				params["arguments"] = map[string]any{"jobId": "job-rand-a", "start_fail": rng.Intn(2) == 0}
			}
		}
		if name == "cave__bash" {
			if a, ok := params["arguments"].(map[string]any); ok {
				a["delay_ms"] = []float64{0, 0.5, 1}[rng.Intn(3)]
				a["progress_steps"] = 0
				if rng.Intn(2) == 0 {
					a["mode"] = []string{"", "media", "empty", "nil_content", "echo", "bogus"}[rng.Intn(6)]
				}
			}
		}
	case 12, 13:
		method = []string{"tasks/get", "tasks/update", "tasks/cancel"}[rng.Intn(3)]
		params = map[string]any{"taskId": randString(rng)}
		if rng.Intn(2) == 0 {
			params["_meta"] = randMeta(rng, rng.Intn(2) == 0)
		}
	case 14:
		method = []string{"prompts/list", "resources/list", "resources/templates/list"}[rng.Intn(3)]
		if rng.Intn(2) == 0 {
			params = map[string]any{"cursor": randString(rng)}
		}
		if rng.Intn(2) == 0 {
			params["_meta"] = randMeta(rng, rng.Intn(2) == 0)
		}
	case 15:
		methods := []string{"logging/setLevel", "resources/subscribe", "resources/unsubscribe", "completion/complete", "prompts/get", "resources/read", "server/discover", "unknown/method"}
		method = methods[rng.Intn(len(methods))]
		switch method {
		case "logging/setLevel":
			params["level"] = []any{"info", "debug", "bad", 5}[rng.Intn(4)]
		case "resources/subscribe", "resources/unsubscribe":
			params["uri"] = randString(rng)
		case "resources/read":
			params["uri"] = "file:///fixture/" + strings.Repeat("p", rng.Intn(5))
		case "prompts/get":
			params["name"] = randString(rng)
		case "completion/complete":
			params["ref"] = map[string]any{"type": "ref/prompt", "name": randString(rng)}
			if rng.Intn(2) == 0 {
				params["argument"] = map[string]any{"name": randString(rng), "value": randString(rng)}
			}
		case "server/discover":
			if rng.Intn(2) == 0 {
				params["_meta"] = randMeta(rng, true)
			}
		}
	}
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	raw, err := json.Marshal(req)
	if err != nil {
		panic(err)
	}
	return raw
}

func TestMCPSeededRandomMessages(t *testing.T) {
	const seed = int64(20261223)
	const count = 2000
	rng := rand.New(rand.NewSource(seed))
	p := newMCPPair(t, map[string]string{"CAVE_TOOLS_TASKS": "1", "CAVE_TOOLS_TASK_AFTER_MS": "10000"})
	p.initLegacy("2025-06-18")
	for i := 1; i <= count; i++ {
		raw := randomRequestLine(rng, i)
		line := p.step(string(raw))
		if !strings.Contains(line, `"jsonrpc":"2.0"`) || !strings.Contains(line, `"id":`) {
			t.Fatalf("seed=%d iteration=%d malformed response %q for %s", seed, i, line, raw)
		}
	}
	p.finishClean()
}

func TestMCPManyConcurrentCalls(t *testing.T) {
	p := newMCPPair(t, nil)
	p.initLegacy("2025-06-18")
	const n = 30
	start := time.Now()
	for i := 0; i < n; i++ {
		args, _ := json.Marshal(map[string]any{"name": "fixture_slow", "arguments": map[string]any{"delay_ms": 25, "label": "call-" + string(rune('A'+i))}})
		p.sendBoth(`{"jsonrpc":"2.0","id":` + jsonNumber(float64(100+i)) + `,"method":"tools/call","params":` + string(args) + `}`)
	}
	collect := func(side procSide) map[string]string {
		out := map[string]string{}
		for len(out) < n {
			line, ok := side.pc.recv(5 * time.Second)
			if !ok {
				t.Fatalf("%s timed out at %d/%d concurrent calls; stderr=%q", side.pc.label, len(out), n, side.pc.errBuf.String())
			}
			id := responseID(t, line)
			if _, dup := out[id]; dup {
				t.Fatalf("%s duplicate concurrent response id %s", side.pc.label, id)
			}
			out[id] = line
		}
		return out
	}
	goOut := collect(p.goS)
	bloodOut := collect(p.blood)
	if len(goOut) != n || len(bloodOut) != n {
		t.Fatalf("counts go=%d blood=%d", len(goOut), len(bloodOut))
	}
	for id, gl := range goOut {
		compareRawLine(t, "concurrent response "+id, gl, bloodOut[id])
	}
	if time.Since(start) > 4*time.Second {
		t.Fatalf("30 concurrent 25ms calls took %v", time.Since(start))
	}
	p.finishClean()
}
