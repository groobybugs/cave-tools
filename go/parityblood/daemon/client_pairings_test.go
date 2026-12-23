//go:build parityblood

package daemonparity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runFakeScenarioPair(t *testing.T, cfg fakeConfig, env map[string]string, spec map[string]any) ([]scenarioStepOut, []scenarioStepOut, fakeStats, fakeStats, time.Duration, time.Duration) {
	t.Helper()
	f1 := startClientFake(t, env, cfg)
	t0 := time.Now()
	gOut := runScenarioOneShot(t, "go", env, spec)
	gDur := time.Since(t0)
	gStats := f1.stats()
	f1.close()

	f2 := startClientFake(t, env, cfg)
	t0 = time.Now()
	bOut := runScenarioOneShot(t, "blood", env, spec)
	bDur := time.Since(t0)
	bStats := f2.stats()
	f2.close()

	compareScenarioOuts(t, "fake scenario", gOut, bOut, false)
	assertStatsEqual(t, "fake scenario", gStats, bStats)
	return gOut, bOut, gStats, bStats, gDur, bDur
}

func stepResultText(t *testing.T, o scenarioStepOut) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(o.Result, &m); err != nil || m == nil {
		t.Fatalf("step result not object: %s", string(o.Result))
	}
	blocks, _ := m["content"].([]any)
	if len(blocks) == 0 {
		return ""
	}
	b0, _ := blocks[0].(map[string]any)
	s, _ := b0["text"].(string)
	return s
}

func stepResultIsError(t *testing.T, o scenarioStepOut) bool {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(o.Result, &m); err != nil || m == nil {
		return false
	}
	b, _ := m["isError"].(bool)
	return b
}

func callStep(name, tool string, args map[string]any, call map[string]any) map[string]any {
	st := map[string]any{"op": "call", "name": name, "tool": tool}
	if args != nil {
		st["args"] = args
	}
	if call != nil {
		st["call"] = call
	}
	return st
}

func TestClientConcurrentEnsureHandshakeParity(t *testing.T) {
	e := newIsolatedEnv(t, "client-ensure")
	cfg := fakeConfig{
		sleepOnHelloMS: 50,
		onList:         `{"id":{ID},"result":{"tools":[{"name":"cave__fixture_echo","inputSchema":{"type":"object"}}]}}` + "\n",
	}
	spec := map[string]any{
		"steps": []map[string]any{
			{"op": "new", "name": "c"},
			{"op": "parallel_calls", "name": "c", "mode": "list", "n": 2},
		},
	}
	gOut, bOut, gS, _, _, _ := runFakeScenarioPair(t, cfg, e.Env, spec)
	if gS.Conns != 1 || gS.Hello != 1 || gS.List != 2 {
		t.Fatalf("want 1 conn, 1 hello, 2 lists, got %+v (blood %+v)", gS, bOut)
	}
	for _, o := range []scenarioStepOut{gOut[1], gOut[2]} {
		if o.Nil || string(o.Tools) == "null" {
			t.Fatalf("expected non-nil tools in concurrent list: %+v", o)
		}
	}
}

func TestClientMediaAndMetaParity(t *testing.T) {
	e := newIsolatedEnv(t, "client-media")
	cfg := fakeConfig{
		onCall: `{"id":{ID},"result":{"content":[{"type":"text","text":"hello"},{"type":"image","data":"aGk=","mimeType":"image/png"},{"type":"resource","resource":{"uri":"file:///x","mimeType":"application/pdf","blob":"aGk="}}],"_meta":{"caveCli":{"exitCode":0}}}}` + "\n",
	}
	spec := map[string]any{
		"steps": []map[string]any{
			{"op": "new", "name": "c"},
			callStep("c", "cave__fixture_echo", nil, map[string]any{"sessionId": "s", "cwd": "/tmp", "env": map[string]any{}}),
		},
	}
	gOut, _, _, _, _, _ := runFakeScenarioPair(t, cfg, e.Env, spec)
	o := gOut[1]
	if o.Failed || !o.Sent || stepResultIsError(t, o) {
		t.Fatalf("unexpected media outcome: %+v", o)
	}
	if !strings.Contains(string(o.Result), `"mimeType":"image/png"`) || !strings.Contains(string(o.Result), `"uri":"file:///x"`) || !strings.Contains(string(o.Result), `"caveCli"`) {
		t.Fatalf("media/meta lost in scenario result: %s", string(o.Result))
	}
}

func TestClientReplyShapeParity(t *testing.T) {
	cases := []struct {
		name    string
		onCall  string
		wantErr string // expected first text (or error) when deterministic
	}{
		{"error-boom", `{"id":{ID},"error":"boom"}` + "\n", "boom"},
		{"audio-unsupported", `{"id":{ID},"result":{"content":[{"type":"audio","data":"aGk="}]}}` + "\n", daemonConnLostConst()},
		{"result-null", `{"id":{ID},"result":null}` + "\n", ""},
		{"result-missing", `{"id":{ID}}` + "\n", ""},
		{"content-null", `{"id":{ID},"result":{"content":null}}` + "\n", ""},
		{"error-and-result", `{"id":{ID},"result":{"content":[{"type":"text","text":"ok"}]},"error":"x"}` + "\n", "x"},
		{"text-missing-field", `{"id":{ID},"result":{"content":[{"type":"text"}]}}` + "\n", ""},
		{"text-null", `{"id":{ID},"result":{"content":[{"type":"text","text":null}]}}` + "\n", ""},
		{"text-wrong-type", `{"id":{ID},"result":{"content":[{"type":"text","text":5}]}}` + "\n", daemonConnLostConst()},
		{"type-null", `{"id":{ID},"result":{"content":[{"type":null,"text":"x"}]}}` + "\n", daemonConnLostConst()},
		{"type-dup-bad", `{"id":{ID},"result":{"content":[{"type":"text","type":7,"text":"x"}]}}` + "\n", daemonConnLostConst()},
		{"meta-not-map", `{"id":{ID},"result":{"content":[],"_meta":5}}` + "\n", daemonConnLostConst()},
		{"empty-err-string", `{"id":{ID},"error":""}` + "\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newIsolatedEnv(t, "replyshape")
			cfg := fakeConfig{onCall: tc.onCall}
			spec := map[string]any{
				"steps": []map[string]any{
					{"op": "new", "name": "c"},
					callStep("c", "cave__fixture_echo", map[string]any{"text": "x"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
				},
			}
			gOut, _, _, _, _, _ := runFakeScenarioPair(t, cfg, e.Env, spec)
			o := gOut[1]
			if o.Failed {
				t.Fatalf("Call should not fail at Call level for reply shape %s: %+v", tc.name, o)
			}
			if !o.Sent {
				t.Fatalf("expected Sent=true post-send outcome for %s", tc.name)
			}
			if txt := stepResultText(t, o); txt != tc.wantErr {
				t.Fatalf("text = %q, want %q (full result %s)", txt, tc.wantErr, string(o.Result))
			}
		})
	}
}

func daemonConnLostConst() string { return "daemon connection lost; command may or may not have run" }

func TestClientNoResendAndCloseReconnectParity(t *testing.T) {
	t.Run("no-resend-after-disconnect", func(t *testing.T) {
		e := newIsolatedEnv(t, "no-resend")
		cfg := fakeConfig{
			dropOnNth: map[int]bool{1: true},
			onCall:    `{"id":{ID},"result":{"content":[{"type":"text","text":"ok-after-reconnect"}]}}` + "\n",
		}
		spec := map[string]any{
			"steps": []map[string]any{
				{"op": "new", "name": "c"},
				callStep("c", "cave__bash", map[string]any{"command": "echo once"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
				callStep("c", "cave__bash", map[string]any{"command": "echo twice"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
			},
		}
		gOut, _, gS, _, _, _ := runFakeScenarioPair(t, cfg, e.Env, spec)
		if !gOut[1].Sent || !stepResultIsError(t, gOut[1]) || stepResultText(t, gOut[1]) != daemonConnLostConst() {
			t.Fatalf("first outcome should be sent CONNECTION_LOST tool error: %+v %s", gOut[1], string(gOut[1].Result))
		}
		if gOut[2].Failed || !gOut[2].Sent || stepResultIsError(t, gOut[2]) || stepResultText(t, gOut[2]) != "ok-after-reconnect" {
			t.Fatalf("second outcome should succeed after reconnect: %+v", gOut[2])
		}
		if gS.Call != 2 || gS.Conns != 2 || gS.Hello != 2 {
			t.Fatalf("no-resend counters wrong: %+v (call must be exactly 2, conns 2)", gS)
		}
	})

	t.Run("close-then-call-reconnects", func(t *testing.T) {
		e := newIsolatedEnv(t, "close-reconn")
		cfg := fakeConfig{
			onCall: `{"id":{ID},"result":{"content":[{"type":"text","text":"reused"}]}}` + "\n",
		}
		spec := map[string]any{
			"steps": []map[string]any{
				{"op": "new", "name": "c"},
				{"op": "close", "name": "c"},
				callStep("c", "cave__fixture_echo", map[string]any{"text": "1"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
				{"op": "close", "name": "c"},
				callStep("c", "cave__fixture_echo", map[string]any{"text": "2"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
			},
		}
		_, _, gS, _, _, _ := runFakeScenarioPair(t, cfg, e.Env, spec)
		if gS.Conns != 2 || gS.Call != 2 {
			t.Fatalf("expected 2 connections and 2 calls (close before connect must not dial), got %+v", gS)
		}
	})
}

func TestClientListFallbackAndTimeoutParity(t *testing.T) {
	listTemplates := []struct {
		name string
		tmpl string
	}{
		{"tools-string", `{"id":{ID},"result":{"tools":"nope"}}` + "\n"},
		{"tools-missing", `{"id":{ID},"result":{}}` + "\n"},
		{"tools-null", `{"id":{ID},"result":{"tools":null}}` + "\n"},
		{"tools-empty-array", `{"id":{ID},"result":{"tools":[]}}` + "\n"},
		{"tools-valid-mixed", `{"id":{ID},"result":{"tools":[{"name":"a","inputSchema":{"type":"object"},"description":"d","annotations":{"x":1},"extra":5},{"name":"b"},null]}}` + "\n"},
		{"tools-name-num", `{"id":{ID},"result":{"tools":[{"name":7}]}}` + "\n"},
		{"list-error", `{"id":{ID},"error":"list failed"}` + "\n"},
		{"malformed-lines-before-valid-list", "not json\n" + `{"id":"bad","result":{"tools":[]}}` + "\n" + `{"id":null}` + "\n" + `{"id":{ID},"result":{"tools":[{"name":"ok","inputSchema":{"type":"object"}}]}}` + "\n"},
		{"malformed-whole-line-timeout-skip", `{"id":{ID},"result":` + "{bad json" + "}\n"},
	}
	for _, lt := range listTemplates {
		t.Run(lt.name, func(t *testing.T) {
			e := newIsolatedEnv(t, "listfb")
			cfg := fakeConfig{onList: lt.tmpl}
			spec := map[string]any{
				"steps": []map[string]any{
					{"op": "new", "name": "c"},
					{"op": "list", "name": "c"},
				},
			}
			gOut, _, _, _, gDur, bDur := runFakeScenarioPair(t, cfg, e.Env, spec)
			if lt.name == "tools-empty-array" {
				if gOut[1].Nil {
					t.Fatal("tools:[] must return non-nil empty slice (not fallback)")
				}
			}
			if lt.name == "malformed-whole-line-timeout-skip" {
				if !gOut[1].Nil || gDur < 1800*time.Millisecond || bDur < 1800*time.Millisecond {
					t.Fatalf("malformed list line should skip and time out after ~2s: nil=%v gd=%v bd=%v", gOut[1].Nil, gDur, bDur)
				}
			}
		})
	}

	t.Run("silent-server-list-timeout-and-backoff", func(t *testing.T) {
		e := newIsolatedEnv(t, "silentlist")
		cfg := fakeConfig{neverReply: true}
		spec := map[string]any{
			"steps": []map[string]any{
				{"op": "new", "name": "c"},
				{"op": "list", "name": "c"},
				callStep("c", "cave__fixture_echo", map[string]any{}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
			},
		}
		gOut, _, gS, _, gDur, bDur := runFakeScenarioPair(t, cfg, e.Env, spec)
		if !gOut[1].Nil || gOut[2].Sent {
			t.Fatalf("silent server: list must be nil and subsequent call unsent (backoff): listNil=%v callSent=%v", gOut[1].Nil, gOut[2].Sent)
		}
		if gS.Conns != 1 || gS.Hello != 1 {
			t.Fatalf("silent server fake stats want 1 conn & 1 hello, got %+v", gS)
		}
		if gDur < 1900*time.Millisecond || bDur < 1900*time.Millisecond {
			t.Fatalf("list timeout too fast: go=%v blood=%v", gDur, bDur)
		}
	})
}

func TestClientHelloVariantsParity(t *testing.T) {
	cases := []struct {
		name      string
		cfg       fakeConfig
		wantConns int
	}{
		{"hello-error-reply", fakeConfig{onHello: `{"id":{ID},"error":"nope"}` + "\n"}, 2},
		{"hello-wrong-id-close", fakeConfig{onHello: `{"id":999,"result":{"buildId":"x"}}` + "\n", closeAfterHello: true}, 2},
		{"hello-no-result-accepted", fakeConfig{onHello: `{"id":{ID}}` + "\n", onCall: `{"id":{ID},"result":{"content":[{"type":"text","text":"ok"}]}}` + "\n", onList: `{"id":{ID},"result":{"tools":[]}}` + "\n"}, 2},
		{"hello-malformed-then-valid", fakeConfig{onHello: "garbage line\n" + defaultFakeHello(), onCall: `{"id":{ID},"result":{"content":[{"type":"text","text":"ok"}]}}` + "\n", onList: `{"id":{ID},"result":{"tools":[]}}` + "\n"}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newIsolatedEnv(t, "hvariants")
			spec := map[string]any{
				"steps": []map[string]any{
					{"op": "new", "name": "c1"},
					callStep("c1", "cave__fixture_echo", map[string]any{"text": "t"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
					{"op": "new", "name": "c2"},
					{"op": "list", "name": "c2"},
				},
			}
			_, _, gS, _, gDur, bDur := runFakeScenarioPair(t, tc.cfg, e.Env, spec)
			if gS.Conns != tc.wantConns {
				t.Fatalf("%s conns = %d, want %d (stats %+v)", tc.name, gS.Conns, tc.wantConns, gS)
			}
			if tc.name == "hello-error-reply" || tc.name == "hello-wrong-id-close" {
				if gDur > 2*time.Second || bDur > 2*time.Second {
					// wrong-id close must fail fast on lost; hello error closes fast too.
					t.Fatalf("hello failure did not fail fast: go=%v blood=%v", gDur, bDur)
				}
			}
		})
	}
}

func TestClientCancelParity(t *testing.T) {
	baseCfg := fakeConfig{
		onCallNth: map[int]string{1: ""},
		onCall:    `{"id":{ID},"result":{"content":[{"type":"text","text":"after-cancel"}]}}` + "\n",
	}
	for _, mode := range []string{"external", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			e := newIsolatedEnv(t, "client-cancel")
			spec := map[string]any{
				"steps": []map[string]any{
					{"op": "new", "name": "c"},
					{"op": "call_cancel", "name": "c", "mode": mode, "delay_ms": 120, "tool": "cave__fixture_shell", "args": map[string]any{"text": "sleep 30"}, "call": map[string]any{"sessionId": "s", "cwd": "/tmp"}},
					callStep("c", "cave__fixture_echo", map[string]any{}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
				},
			}
			gOut, _, gS, _, _, _ := runFakeScenarioPair(t, baseCfg, e.Env, spec)
			c := gOut[1]
			wantErr := "context canceled"
			if mode == "deadline" {
				wantErr = "context deadline exceeded"
			}
			if !c.Failed || c.Error != wantErr || !c.Sent {
				t.Fatalf("cancel outcome = %+v, want Failed=true Error=%q Sent=true", c, wantErr)
			}
			if gOut[2].Failed || !gOut[2].Sent || stepResultText(t, gOut[2]) != "after-cancel" {
				t.Fatalf("follow-up call after cancel failed: %+v", gOut[2])
			}
			if gS.Conns != 1 || gS.Cancel != 1 || !gS.CancelFirstMatch {
				t.Fatalf("cancel stats wrong: %+v (want Conns=1, Cancel=1, target matches call id)", gS)
			}
		})
	}

	t.Run("cancel-when-server-never-replies", func(t *testing.T) {
		e := newIsolatedEnv(t, "client-cancel2")
		cfg := fakeConfig{neverReplyOnCall: true}
		spec := map[string]any{
			"steps": []map[string]any{
				{"op": "new", "name": "c"},
				{"op": "call_cancel", "name": "c", "mode": "external", "delay_ms": 100, "tool": "cave__fixture_echo", "args": map[string]any{"text": "x"}},
			},
		}
		_, _, gS, _, _, _ := runFakeScenarioPair(t, cfg, e.Env, spec)
		if gS.Cancel != 1 || !gS.CancelFirstMatch {
			t.Fatalf("cancel request not observed with right targetId: %+v", gS)
		}
	})
}

func TestClientParallelDemuxOutOfOrderParity(t *testing.T) {
	e := newIsolatedEnv(t, "demux")
	cfg := fakeConfig{
		echoArgsText:       true,
		sleepReverseBaseMS: 180,
		sleepReverseStepMS: 15,
	}
	spec := map[string]any{
		"steps": []map[string]any{
			{"op": "new", "name": "c"},
			{"op": "parallel_calls", "name": "c", "mode": "call", "n": 8, "tool": "cave__fixture_echo", "args": map[string]any{"text": "item"}, "vary_text": true, "call": map[string]any{"sessionId": "s", "cwd": "/tmp"}},
		},
	}
	gOut, _, gS, _, _, _ := runFakeScenarioPair(t, cfg, e.Env, spec)
	if gS.Conns != 1 {
		t.Fatalf("parallel calls on one client should share one connection, got %d", gS.Conns)
	}
	// Steps: index 0 = new, indices 1..8 = parallel calls
	for i := 0; i < 8; i++ {
		txt := stepResultText(t, gOut[1+i])
		want := fmt.Sprintf("r:item-%d", i)
		if txt != want {
			t.Fatalf("parallel demux idx %d text = %q want %q", i, txt, want)
		}
	}
}

func TestClientListTimeoutDirectParity(t *testing.T) {
	// TestClientListTimeout specifically: fake accepts and never replies; List takes >=2s and returns nil, 1 connection.
	e := newIsolatedEnv(t, "listto")
	cfg := fakeConfig{neverReply: true}
	spec := map[string]any{
		"steps": []map[string]any{
			{"op": "new", "name": "c"},
			{"op": "list", "name": "c"},
		},
	}
	gOut, _, gS, _, gDur, bDur := runFakeScenarioPair(t, cfg, e.Env, spec)
	if !gOut[1].Nil || gS.Conns != 1 {
		t.Fatalf("List timeout fallback wrong: %+v stats %+v", gOut[1], gS)
	}
	if gDur < 2*time.Second || bDur < 2*time.Second {
		t.Fatalf("List timeout <2s: go=%v blood=%v", gDur, bDur)
	}
}

func TestClientRetryBackoffAndUnsafeDirParity(t *testing.T) {
	t.Run("retry-backoff", func(t *testing.T) {
		e := newIsolatedEnv(t, "backoff")
		blocked := filepath.Join(e.Root, "blocked-file")
		writeFileT(t, blocked, "x")
		cfg := fakeConfig{
			onCall: `{"id":{ID},"result":{"content":[{"type":"text","text":"after-backoff"}]}}` + "\n",
		}
		// env has good XDG_RUNTIME_DIR (fake listens there).
		env := e.With(map[string]string{"XDG_RUNTIME_DIR": e.Runtime})
		runOne := func(impl string) (probeResp, fakeStats, time.Duration) {
			f := startClientFake(t, env, cfg)
			t0 := time.Now()
			var r probeResp
			if impl == "go" {
				p := newGoOps(t, env)
				r = p.call("retry_backoff_case", map[string]any{"blocked_xdg": blocked, "good_xdg": e.Runtime})
				p.close()
			} else {
				p := newBloodProbe(t, env)
				r = p.call("retry_backoff_case", map[string]any{"blocked_xdg": blocked, "good_xdg": e.Runtime})
				p.close()
			}
			dur := time.Since(t0)
			st := f.stats()
			f.close()
			return r, st, dur
		}
		gr, gS, gDur := runOne("go")
		br, bS, bDur := runOne("blood")
		cmpExact(t, "retry_backoff result", gr, br)
		if gS.Conns != 1 || bS.Conns != 1 {
			t.Fatalf("backoff: fake should only see fresh client's 1 connection, got go=%d blood=%d", gS.Conns, bS.Conns)
		}
		if gDur > 5*time.Second || bDur > 5*time.Second {
			t.Fatalf("retry backoff case took too long: go=%v blood=%v", gDur, bDur)
		}
		var parsed struct {
			First  struct{ Sent bool } `json:"first"`
			Second struct{ Sent bool } `json:"second"`
			Third  struct{ Sent bool } `json:"third"`
		}
		if err := json.Unmarshal(gr.Result, &parsed); err != nil {
			t.Fatal(err)
		}
		if parsed.First.Sent || parsed.Second.Sent || !parsed.Third.Sent {
			t.Fatalf("unexpected retry backoff sent flags: %+v", parsed)
		}
	})

	t.Run("unavailable-socket-dir", func(t *testing.T) {
		e := newIsolatedEnv(t, "unsafedir")
		blocked := filepath.Join(e.Root, "blocked-file")
		writeFileT(t, blocked, "x")
		env := e.With(map[string]string{"XDG_RUNTIME_DIR": blocked})
		spec := map[string]any{
			"steps": []map[string]any{
				{"op": "new", "name": "c"},
				callStep("c", "cave__bash", map[string]any{"command": "echo x"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
				{"op": "list", "name": "c"},
			},
		}
		// Run scenario one-shot directly on same env (no fake needed; also verify no socket spawned/lock leaked).
		gOut := runScenarioOneShot(t, "go", env, spec)
		bOut := runScenarioOneShot(t, "blood", env, spec)
		compareScenarioOuts(t, "unavailable socket dir", gOut, bOut, false)
		if gOut[1].Sent || !gOut[2].Nil {
			t.Fatalf("unsafe socket dir should leave call unsent and list nil: %+v %+v", gOut[1], gOut[2])
		}

		// Ensure no daemon process started for this socket path / lock file leftover:
		sock := computeEnvString(t, env, "socket_path", nil)
		if socketExists(sock) {
			t.Fatalf("socket unexpectedly exists at %s", sock)
		}
	})
}

func TestClientGetDaemonClientSingletonParity(t *testing.T) {
	e := newIsolatedEnv(t, "singleton")
	cfg := fakeConfig{
		onList: `{"id":{ID},"result":{"tools":[]}}` + "\n",
	}
	spec := map[string]any{
		"steps": []map[string]any{
			{"op": "shared", "name": "s1", "kind": "cli"},
			{"op": "shared", "name": "s2", "kind": "mcp"},
			{"op": "same_client", "name": "s1", "other": "s2"},
			{"op": "new", "name": "n1"},
			{"op": "new", "name": "n2"},
			{"op": "same_client", "name": "n1", "other": "n2"},
			{"op": "list", "name": "s1"},
			{"op": "list", "name": "s2"},
		},
	}
	_, _, gS, _, _, _ := runFakeScenarioPair(t, cfg, e.Env, spec)
	if gS.Conns != 1 || gS.Hello != 1 {
		t.Fatalf("shared singleton clients should share one connection and hello, got %+v", gS)
	}
}

func TestAllFourPairings(t *testing.T) {
	for _, dKind := range []string{"go", "blood"} {
		for _, cKind := range []string{"go", "blood"} {
			name := cKind + "-client-to-" + dKind + "-daemon"
			t.Run(name, func(t *testing.T) {
				e := newIsolatedEnv(t, "pair-"+name)
				env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
				dp := startDaemonProc(t, dKind, env)
				_ = dp
				workDir := filepath.Join(e.Work, "callwork")
				os.MkdirAll(workDir, 0o700)

				spec := map[string]any{
					"steps": []map[string]any{
						{"op": "new", "name": "cli", "kind": "cli", "explicitSession": true},
						{"op": "new", "name": "mcp"},
						{"op": "list", "name": "mcp"},
						callStep("cli", "cave__fixture_echo", map[string]any{"text": "one", "media": true, "meta": true}, map[string]any{"sessionId": "sess-a", "cwd": workDir, "env": map[string]any{"CT_MARK": "m1"}}),
						callStep("mcp", "cave__fixture_echo", map[string]any{"text": "two"}, map[string]any{"sessionId": "sess-b", "cwd": "/tmp", "env": map[string]any{}}),
						callStep("mcp", "cave__fixture_echo", map[string]any{"text": "defaultcall"}, nil),
						callStep("cli", "cave__fixture_error", map[string]any{}, map[string]any{"sessionId": "e", "cwd": "/tmp"}),
						callStep("cli", "cave__fixture_number", map[string]any{"n": json.Number("1e400")}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
						callStep("cli", "cave__fixture_number", map[string]any{"n": "str-not-num"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
						{"op": "call", "name": "cli", "tool": "cave__fixture_echo", "has_raw": true, "raw_args": `{"text":"raw-ok","z": 1e2 }`, "args": map[string]any{"text": "should-be-ignored"}, "call": map[string]any{"sessionId": "raw", "cwd": workDir, "env": map[string]any{}}},
						{"op": "call", "name": "cli", "tool": "cave__fixture_echo", "has_raw": true, "raw_args": `{invalid json`, "call": map[string]any{"sessionId": "raw", "cwd": workDir, "env": map[string]any{}}},
						callStep("cli", "cave__fixture_echo", map[string]any{"text": "after-bad-raw"}, map[string]any{"sessionId": "raw", "cwd": workDir, "env": map[string]any{}}),
						callStep("cli", "cave__fixture_shell", map[string]any{"text": "printf 'out'; printf 'err' >&2"}, map[string]any{"sessionId": "sh", "cwd": workDir, "env": map[string]any{"CT_MARK": "sh"}}),
						{"op": "close", "name": "cli"},
						callStep("cli", "cave__fixture_echo", map[string]any{"text": "after-close"}, map[string]any{"sessionId": "s", "cwd": "/tmp"}),
						{"op": "parallel_calls", "name": "mcp", "mode": "call", "n": 6, "tool": "cave__fixture_echo", "args": map[string]any{"text": "par"}, "vary_text": true, "call": map[string]any{"sessionId": "s", "cwd": "/tmp"}},
						{"op": "client_id", "name": "mcp"},
					},
				}
				// Always compare this pairing against the Go-client->Go-daemon reference run on identical scenario!
				out := runScenarioOneShot(t, cKind, env, spec)
				refEnvGo := newIsolatedEnv(t, "ref-go-go")
				refEnv := refEnvGo.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
				_ = startDaemonProc(t, "go", refEnv)
				refOut := runScenarioOneShot(t, "go", refEnv, spec)

				// Compare step-by-step with refOut (dynamic pid/client masked; cwd for defaultcall uses process HOME same per scenario? HOME differs between e and refEnvGo -> normalize workDir & HOME paths!)
				for i := range out {
					r1 := normScenarioResultForPairing(t, out[i].Result, e, env)
					r2 := normScenarioResultForPairing(t, refOut[i].Result, refEnvGo, refEnv)
					if r1 != r2 {
						t.Fatalf("step %d (%s) result mismatch:\n got: %s\n ref: %s", i, out[i].Op, truncateStr(r1, 600), truncateStr(r2, 600))
					}
					if out[i].Op != refOut[i].Op || out[i].Sent != refOut[i].Sent || out[i].Failed != refOut[i].Failed || out[i].Error != refOut[i].Error || out[i].Nil != refOut[i].Nil || out[i].ClientID != refOut[i].ClientID {
						t.Fatalf("step %d scalar mismatch: got %+v ref %+v", i, out[i], refOut[i])
					}
					if normToolsJSON(out[i].Tools) != normToolsJSON(refOut[i].Tools) {
						t.Fatalf("step %d tools mismatch", i)
					}
				}
				// Specific assertions on this pairing's own outputs:
				if out[2].Nil || string(out[2].Tools) == "null" {
					t.Fatalf("list returned nil in pairing %s", name)
				}
				t1 := stepResultText(t, out[3])
				for _, want := range []string{"echo:one", "cwd=" + workDir, "mark=m1", "session=sess-a", "ns=cli"} {
					if !strings.Contains(t1, want) {
						t.Fatalf("echo text %q missing %q", t1, want)
					}
				}
				t3 := stepResultText(t, out[5])
				if !strings.Contains(t3, "session=default") || !strings.Contains(t3, "cwd="+env["HOME"]) {
					t.Fatalf("nil call ctx default text unexpected: %q", t3)
				}
				if !stepResultIsError(t, out[6]) || stepResultText(t, out[6]) != "fixture failure" {
					t.Fatalf("fixture error result wrong: %s", string(out[6].Result))
				}
				// invalid raw -> CONNECTION_LOST_TEXT sent=true, then after-bad-raw works (index 12 is after-bad-raw? compute dynamically by tool/text):
				if !strings.HasPrefix(stepResultText(t, out[9]), "echo:raw-ok|") {
					t.Fatalf("CallRaw text = %q want raw-ok", stepResultText(t, out[9]))
				}
				if stepResultText(t, out[10]) != daemonConnLostConst() || !out[10].Sent || !stepResultIsError(t, out[10]) {
					t.Fatalf("CallRaw invalid JSON should return CONNECTION_LOST_TEXT Sent=true: %+v", out[10])
				}
				if !strings.HasPrefix(stepResultText(t, out[11]), "echo:after-bad-raw|") {
					t.Fatalf("call after invalid raw failed: %q", stepResultText(t, out[11]))
				}
				// Close then call (index 15 close, 16 after-close) must get new server client id compared to earlier echo!
				extractCID := func(s string) string {
					idx := strings.LastIndex(s, "client=")
					if idx < 0 {
						return ""
					}
					return s[idx+len("client="):]
				}
				if cidBefore, cidAfter := extractCID(stepResultText(t, out[3])), extractCID(stepResultText(t, out[14])); cidBefore == "" || cidBefore == cidAfter {
					t.Fatalf("Close did not drop old server connection: before=%s after=%s", cidBefore, cidAfter)
				}
			})
		}
	}
}

func normScenarioResultForPairing(t *testing.T, raw json.RawMessage, e *isolatedEnv, env map[string]string) string {
	// Normalize client process pid, server per-conn client id, and temp work/root paths unique to each run.
	s := normToolResultJSON(raw, true)
	// Replace specific temp paths with placeholders so cross-env runs compare equal.
	s = strings.ReplaceAll(s, env["HOME"], "<HOME>")
	return s
}
