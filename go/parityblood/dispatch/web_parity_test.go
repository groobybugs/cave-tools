//go:build parityblood

package dispatchparity

import (
	"encoding/json"
	"fmt"
	"os"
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

func TestWebToolsLocalHTTPSuccessWireAndBudgetStubEvidence(t *testing.T) {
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

	webStatsDeltaSum := 0.0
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
		// Stats comparison: dispatch stats identical except web savings from apply_budget.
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
		// Blood's ws_apply_budget/wf_apply_budget identity stub skips apply_budget entirely,
		// so successful web handlers add N web savings calls on Go and 0 on Blood.
		if bloodWebCalls != 0 {
			t.Fatalf("case %s: expected Blood web budget stub to record 0 web savings calls, got %v", tc.label, bloodWebCalls)
		}
		webStatsDeltaSum += goWebCalls
		t.Logf("case %s wire result EXACT match; Go recorded web budget calls=%v Blood=%v (known stub websearch.blood:507 / webfetch.blood:245)", tc.label, goWebCalls, bloodWebCalls)
	}

	hLocalReqs.mu.Lock()
	afterReqs := len(hLocalReqs.paths)
	hLocalReqs.mu.Unlock()
	t.Logf("local HTTP server requests before=%d after=%d (all loopback; external hosts blocked by bridge transport guard and fake curl wrapper)", beforeReqs, afterReqs)
	if afterReqs <= beforeReqs {
		t.Fatal("expected local HTTP server to receive web requests")
	}

	// Budget-overflow reproducers with compact outputs quoted verbatim in report.
	type evItem struct {
		Label      string `json:"label"`
		FileLine   string `json:"file_line"`
		Input      string `json:"input"`
		GoWire     string `json:"go_wire"`
		BloodWire  string `json:"blood_wire"`
		GoText     string `json:"go_text"`
		BloodText  string `json:"blood_text"`
		GoStats    string `json:"go_web_stats"`
		BloodStats string `json:"blood_web_stats"`
	}
	var evidence []evItem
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
		gt := wireFirstText(gw)
		bt := wireFirstText(bw)
		stG, _ := pp.goP.call("stats", map[string]any{"pids": []any{}, "include_local": true, "include_db_rows": false})
		stB, _ := pp.bloodP.call("stats", map[string]any{"pids": []any{}, "include_local": true, "include_db_rows": false})
		if gt == bt {
			t.Fatalf("expected budget truncation difference for %s (both equal)", oc.label)
		}
		if !strings.Contains(bt, "result line 130 short") {
			t.Fatalf("expected Blood unbudgeted output to contain line 130 for %s; blood len=%d", oc.label, len(bt))
		}
		fl := "blood/cave/src/tools/webfetch/webfetch.blood:245 (wf_apply_budget; Go webfetch.go:725 ApplyBudget)"
		if oc.name == "cave__websearch" {
			fl = "blood/cave/src/tools/websearch/websearch.blood:507 (ws_apply_budget; Go websearch.go:537 ApplyBudget)"
		}
		item := evItem{
			Label:      oc.label,
			FileLine:   fl,
			Input:      mustJSON(m),
			GoWire:     gw,
			BloodWire:  bw,
			GoText:     gt,
			BloodText:  bt,
			GoStats:    stG,
			BloodStats: stB,
		}
		evidence = append(evidence, item)
		t.Logf("KNOWN BUDGET STUB DIFF %s:\ninput=%s\ngoText(len=%d)=%q\nbloodText(len=%d)=%q", oc.label, item.Input, len(gt), gt, len(bt), bt)
	}
	if err := os.MkdirAll("/tmp/opencode", 0o755); err == nil {
		_ = os.WriteFile("/tmp/opencode/web_budget_evidence.json", []byte(mustJSON(evidence)), 0o644)
	}
}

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
