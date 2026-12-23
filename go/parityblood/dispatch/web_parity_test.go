//go:build parityblood

package dispatchparity

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func callWireParts(line string) (wire string, threw bool, errStr string, err error) {
	var outer struct {
		OK     bool `json:"ok"`
		Result struct {
			Wire  string `json:"wire"`
			Error string `json:"error"`
			Threw bool   `json:"threw"`
		} `json:"result"`
	}
	if e := json.Unmarshal([]byte(line), &outer); e != nil {
		return "", false, "", e
	}
	return outer.Result.Wire, outer.Result.Threw, outer.Result.Error, nil
}

func webCallArgs(name string, toolArgs any, state string, partialEnv map[string]any, cwd string, pe map[string]string) map[string]any {
	return withProcessEnv(map[string]any{
		"name":  name,
		"args":  toolArgs,
		"state": state,
		"partial": map[string]any{
			"session_id": "web-sess",
			"cwd":        cwd,
			"env":        partialEnv,
		},
	}, pe)
}

func TestWebToolsLocalHTTPPreBudgetParity(t *testing.T) {
	cwd := t.TempDir()
	pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"})
	p := newPair(t, cwd, nil)
	penv := map[string]any{"PATH": "<PATH>"}

	steps := []seqStep{}
	// webfetch pre-budget cases
	wfArgs := []struct {
		args  any
		state string
	}{
		{nil, "undefined"},
		{nil, "null"},
		{map[string]any{}, "present"},
		{map[string]any{"url": "not-a-valid-url-scheme"}, "present"},
		{map[string]any{"url": "http://127.0.0.1:1/closed-port"}, "present"},
		{map[string]any{"url": hLocalBase + "/404"}, "present"},
		{map[string]any{"url": hLocalBase + "/text", "format": "bogus-format"}, "present"},
	}
	for i, w := range wfArgs {
		steps = append(steps, seqStep{
			name: fmt.Sprintf("wf-pre-%d", i),
			args: webCallArgs("cave__webfetch", w.args, w.state, penv, cwd, pe),
		})
	}
	// websearch pre-budget / transport-error cases (HTTP 404/500 fail before budget).
	wsArgs := []any{
		nil,
		map[string]any{},
		map[string]any{"query": nil},
		map[string]any{"query": ""},
		map[string]any{"query": "http404 query"},
		map[string]any{"query": "http500 query", "provider": "parallel"},
		map[string]any{"query": "http404 query exa", "provider": "exa"},
	}
	for i, a := range wsArgs {
		state := "present"
		if a == nil {
			state = "undefined"
		}
		steps = append(steps, seqStep{
			name: fmt.Sprintf("ws-pre-%d", i),
			args: webCallArgs("cave__websearch", a, state, penv, cwd, pe),
		})
	}
	errLogArgs := withProcessEnv(map[string]any{}, pe)
	if err := p.compareSequence("web-pre-budget", steps, nil, errLogArgs, true); err != nil {
		t.Fatal(err)
	}
	stArgs := withProcessEnv(map[string]any{"pids": []any{}, "include_local": true, "include_db_rows": false}, pe)
	stG, err := p.goP.call("stats", substituteTokens(stArgs, p.goEnv).(map[string]any))
	if err != nil {
		t.Fatal(err)
	}
	stB, err := p.bloodP.call("stats", substituteTokens(stArgs, p.bloodEnv).(map[string]any))
	if err != nil {
		t.Fatal(err)
	}
	if err := compareNonWebStats(stG, stB); err != nil {
		t.Fatalf("non-web stats mismatch in web pre-budget batch: %v", err)
	}
}

func compareNonWebStats(goSt, bloodSt string) error {
	clean := func(line string) string {
		var outer map[string]any
		_ = json.Unmarshal([]byte(line), &outer)
		res, _ := outer["result"].(map[string]any)
		stripLocal := func(m map[string]any) {
			if m == nil {
				return
			}
			sav, _ := m["savings"].(map[string]any)
			if sav == nil {
				return
			}
			bt, _ := sav["byTool"].(map[string]any)
			if bt != nil {
				delete(bt, "web")
			}
			// Keep only non-web byTool and non-savings blocks to avoid aggregate sums including web.
			for k := range sav {
				if k != "byTool" {
					delete(sav, k)
				}
			}
		}
		stripLocal(res["local"].(map[string]any))
		if buckets, ok := res["buckets"].([]any); ok {
			for _, b := range buckets {
				if bm, ok := b.(map[string]any); ok {
					stripLocal(bm)
				}
			}
		}
		out, _ := marshalGoNoEscape(outer)
		return string(out)
	}
	g := clean(goSt)
	b := clean(bloodSt)
	if g != b {
		return fmt.Errorf("go=%s\nblood=%s", g, b)
	}
	return nil
}

func TestWebToolsLocalHTTPWireAndBudgetParity(t *testing.T) {
	cwd := t.TempDir()
	pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"})
	penv := map[string]any{"PATH": "<PATH>"}

	type webCase struct {
		label string
		name  string
		args  map[string]any
	}
	cases := []webCase{
		{"wf-text-md", "cave__webfetch", map[string]any{"url": hLocalBase + "/text", "format": "markdown"}},
		{"wf-text-raw-text", "cave__webfetch", map[string]any{"url": hLocalBase + "/text", "format": "text"}},
		{"wf-html-md", "cave__webfetch", map[string]any{"url": hLocalBase + "/html", "format": "markdown"}},
		{"wf-html-text", "cave__webfetch", map[string]any{"url": hLocalBase + "/html", "format": "text"}},
		{"wf-html-html", "cave__webfetch", map[string]any{"url": hLocalBase + "/html", "format": "html"}},
		{"wf-json-md", "cave__webfetch", map[string]any{"url": hLocalBase + "/json", "format": "markdown"}},
		{"wf-md-md", "cave__webfetch", map[string]any{"url": hLocalBase + "/md", "format": "markdown"}},
		{"wf-redir", "cave__webfetch", map[string]any{"url": hLocalBase + "/redir", "format": "text"}},
		{"wf-badutf8", "cave__webfetch", map[string]any{"url": hLocalBase + "/badutf8", "format": "text"}},
		{"ws-exa-basic", "cave__websearch", map[string]any{"query": "cave tools basic", "provider": "exa"}},
		{"ws-parallel-basic", "cave__websearch", map[string]any{"query": "cave tools parallel", "provider": "parallel"}},
		{"ws-exa-notjson", "cave__websearch", map[string]any{"query": "notjson query", "provider": "exa"}},
	}

	beforeReqs := 0
	hLocalReqs.mu.Lock()
	beforeReqs = len(hLocalReqs.paths)
	hLocalReqs.mu.Unlock()

	for _, tc := range cases {
		// Use fresh pair per case for clean stats attribution.
		pp := newPair(t, cwd, nil)
		m := webCallArgs(tc.name, tc.args, "present", penv, cwd, pe)
		gLine, err := pp.goP.call("call_tool", substituteTokens(m, pp.goEnv).(map[string]any))
		if err != nil {
			t.Fatal(err)
		}
		bLine, err := pp.bloodP.call("call_tool", substituteTokens(m, pp.bloodEnv).(map[string]any))
		if err != nil {
			t.Fatal(err)
		}
		gw, gThrew, gErr, _ := callWireParts(gLine)
		bw, bThrew, bErr, _ := callWireParts(bLine)
		if gThrew != bThrew || gErr != bErr || gw != bw {
			t.Fatalf("web case %s wire/tool result mismatch:\ninput=%s\ngo wire  =%s\nblood wire=%s\ngo err=%s blood err=%s", tc.label, mustJSON(m), gw, bw, gErr, bErr)
		}
		stG, err := pp.goP.call("stats", map[string]any{"pids": []any{}, "include_local": true, "include_db_rows": false})
		if err != nil {
			t.Fatal(err)
		}
		stB, err := pp.bloodP.call("stats", map[string]any{"pids": []any{}, "include_local": true, "include_db_rows": false})
		if err != nil {
			t.Fatal(err)
		}
		goWebCalls := statsWebCalls(stG)
		bloodWebCalls := statsWebCalls(stB)
		if goWebCalls != bloodWebCalls {
			t.Fatalf("case %s: web savings calls go=%v blood=%v", tc.label, goWebCalls, bloodWebCalls)
		}
	}

	hLocalReqs.mu.Lock()
	afterReqs := len(hLocalReqs.paths)
	hLocalReqs.mu.Unlock()
	t.Logf("local HTTP server requests before=%d after=%d (all loopback; external hosts blocked by bridge transport guard and fake curl wrapper)", beforeReqs, afterReqs)
	if afterReqs <= beforeReqs {
		t.Fatal("expected local HTTP server to receive web requests")
	}

	// Results over the budget are cut and archived the same way.
	overCases := []webCase{
		{"webfetch lines130", "cave__webfetch", map[string]any{"url": hLocalBase + "/lines130", "format": "text", "redact_secrets": false}},
		{"websearch lines130 exa", "cave__websearch", map[string]any{"query": "lines130", "provider": "exa", "redact_secrets": false}},
	}
	for _, oc := range overCases {
		pp := newPair(t, cwd, nil)
		m := webCallArgs(oc.name, oc.args, "present", penv, cwd, pe)
		gLine, err := pp.goP.call("call_tool", substituteTokens(m, pp.goEnv).(map[string]any))
		if err != nil {
			t.Fatal(err)
		}
		bLine, err := pp.bloodP.call("call_tool", substituteTokens(m, pp.bloodEnv).(map[string]any))
		if err != nil {
			t.Fatal(err)
		}
		gw, _, _, _ := callWireParts(gLine)
		bw, _, _, _ := callWireParts(bLine)
		if strings.Contains(wireFirstText(bw), "result line 070 short") {
			t.Fatalf("%s: output over the budget was not cut", oc.label)
		}
		// The archive lives in each side's own data directory.
		gw = archiveRootRE.ReplaceAllString(gw, "at <DATA>/archives/")
		bw = archiveRootRE.ReplaceAllString(bw, "at <DATA>/archives/")
		if gw != bw {
			t.Fatalf("%s differs:\ngo   =%s\nblood=%s", oc.label, gw, bw)
		}
	}
}

var archiveRootRE = regexp.MustCompile(`at /[^ ]*/data/archives/`)

func wireFirstText(wire string) string {
	var wr struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal([]byte(wire), &wr) != nil || len(wr.Content) == 0 {
		return ""
	}
	return wr.Content[0].Text
}

func statsWebCalls(stLine string) float64 {
	var outer struct {
		Result struct {
			Local struct {
				Savings struct {
					ByTool map[string]struct {
						Calls float64 `json:"calls"`
					} `json:"byTool"`
				} `json:"savings"`
			} `json:"local"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(stLine), &outer) != nil {
		return -1
	}
	return outer.Result.Local.Savings.ByTool["web"].Calls
}
