//go:build parityblood

package webparity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

func budgetPtr(v float64) *float64 { return &v }

func longResponseBody() string {
	var b strings.Builder
	for i := 0; i < 220; i++ {
		b.WriteString("line ")
		b.WriteString(strconv.Itoa(i))
		b.WriteString(" unique-content-")
		b.WriteString(strings.Repeat("x", 20))
		b.WriteByte('\n')
	}
	return b.String()
}

func probeBudgetResult(t *testing.T, fn string, ctxArgs map[string]any, budget map[string]any) (string, bool) {
	t.Helper()
	replies := runProbeLines(t, []map[string]any{
		{"fn": "set_budget", "args": budget},
		{"fn": fn, "args": ctxArgs},
	})
	if !replies[0].OK {
		t.Fatalf("set_budget failed: %s", replies[0].Error)
	}
	if !replies[1].OK {
		t.Fatalf("%s failed: %s", fn, replies[1].Error)
	}
	var result toolResultJSON
	if err := json.Unmarshal(replies[1].Result, &result); err != nil {
		t.Fatalf("decode %s result: %v (%s)", fn, err, string(replies[1].Result))
	}
	if len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("%s content = %+v", fn, result.Content)
	}
	return result.Content[0].Text, result.IsError
}

func TestWebfetchBudgetParity(t *testing.T) {
	body := longResponseBody()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
	env := map[string]string{
		"CAVE_TOOLS_DATA_DIR": dataDir,
		"HOME":                os.Getenv("HOME"),
		"CLAUDE_CONFIG_DIR":   os.Getenv("CLAUDE_CONFIG_DIR"),
	}
	orig := compression.GetBudget("web")
	defer compression.SetBudget(callCtx(env), "web", 120, 60, 60, orig.MaxChars)

	cases := []struct {
		name    string
		maxLine float64
		head    float64
		tail    float64
		maxChar *float64
		json    map[string]any
	}{
		{"line-budget", 12, 4, 4, nil, map[string]any{"tool": "web", "max_lines": 12.0, "head_lines": 4.0, "tail_lines": 4.0}},
		{"char-budget", 1000, 4, 4, budgetPtr(120), map[string]any{"tool": "web", "max_lines": 1000.0, "head_lines": 4.0, "tail_lines": 4.0, "max_chars": 120.0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			compression.SetBudget(callCtx(env), "web", tc.maxLine, tc.head, tc.tail, tc.maxChar)
			wantText, wantErr := webfetchGo(t, server.URL, map[string]any{"redact_secrets": false})
			gotText, gotErr := probeBudgetResult(t, "webfetch_handler", map[string]any{
				"args": map[string]any{"url": server.URL, "redact_secrets": false},
				"env":  env,
			}, tc.json)
			if gotErr != wantErr || gotText != wantText {
				t.Fatalf("webfetch budget parity: got=(%v, %q) want=(%v, %q)", gotErr, gotText, wantErr, wantText)
			}
			if !strings.Contains(gotText, "output_truncated") && tc.name == "line-budget" {
				// apply_budget itself uses its own truncation marker; verify the
				// output really shrank below the raw body.
				if len(gotText) >= len(body) {
					t.Fatalf("webfetch output was not budgeted: len=%d raw=%d", len(gotText), len(body))
				}
			}
		})
	}
}

func TestWebsearchBudgetParity(t *testing.T) {
	proxyEnv := testProxy.env()
	env := mergedEnv(map[string]string{"EXA_API_KEY": "test-key"}, proxyEnv)
	dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
	env = mergedEnv(env, map[string]string{
		"CAVE_TOOLS_DATA_DIR": dataDir,
		"HOME":                os.Getenv("HOME"),
		"CLAUDE_CONFIG_DIR":   os.Getenv("CLAUDE_CONFIG_DIR"),
	})
	orig := compression.GetBudget("web")
	defer compression.SetBudget(callCtx(env), "web", 120, 60, 60, orig.MaxChars)
	compression.SetBudget(callCtx(env), "web", 12, 4, 4, nil)
	testProxy.setResponse(proxyResponse{Status: 200, Body: []byte(searchPayload(longResponseBody()))})
	args := map[string]any{"query": "budget parity", "provider": "exa", "timeout": 5}
	wantText, wantErr := websearchGo(t, args, env)
	gotText, gotErr := probeBudgetResult(t, "websearch_handler", map[string]any{
		"args": args,
		"env":  env,
	}, map[string]any{"tool": "web", "max_lines": 12.0, "head_lines": 4.0, "tail_lines": 4.0})
	if gotErr != wantErr || gotText != wantText {
		t.Fatalf("websearch budget parity: got=(%v, %q) want=(%v, %q)", gotErr, gotText, wantErr, wantText)
	}
	if len(gotText) >= len(longResponseBody()) {
		t.Fatalf("websearch output was not budgeted: len=%d", len(gotText))
	}
}
