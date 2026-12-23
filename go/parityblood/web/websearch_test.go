//go:build parityblood

package webparity

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/tools/websearch"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

func searchPayload(text string) string {
	return `{"result":{"content":[{"type":"text","text":` + jsonQuote(text) + `}]}}`
}

func jsonQuote(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range text {
		switch r {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte('"')
	return out.String()
}

func mergedEnv(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range a {
		out[key] = value
	}
	for key, value := range b {
		out[key] = value
	}
	return out
}

func websearchGo(t *testing.T, args map[string]any, env map[string]string) (string, bool) {
	t.Helper()
	result, err := websearch.Tool.Handler(callCtx(env), args)
	if err != nil {
		t.Fatalf("websearch handler: %v", err)
	}
	if len(result.Content) != 1 {
		t.Fatalf("content blocks = %d", len(result.Content))
	}
	block, ok := result.Content[0].(types.TextContent)
	if !ok {
		t.Fatalf("content type = %T", result.Content[0])
	}
	return block.Text, result.IsError
}

func compareRecords(t *testing.T, goRecords, bloodRecords []recordedRequest) {
	t.Helper()
	if len(goRecords) != len(bloodRecords) {
		t.Fatalf("requests: go=%d blood=%d", len(goRecords), len(bloodRecords))
	}
	for i := range goRecords {
		a := goRecords[i]
		b := bloodRecords[i]
		if a.Method != b.Method || a.Host != b.Host || a.Path != b.Path {
			t.Fatalf("request %d: go %s %s%s, blood %s %s%s", i, a.Method, a.Host, a.Path, b.Method, b.Host, b.Path)
		}
		if a.Body != b.Body {
			t.Fatalf("request %d body: go %q, blood %q", i, a.Body, b.Body)
		}
		for _, name := range []string{"authorization", "accept", "content-type", "accept-encoding", "user-agent"} {
			if a.Headers[name] != b.Headers[name] {
				t.Fatalf("request %d header %s: go %q, blood %q", i, name, a.Headers[name], b.Headers[name])
			}
		}
	}
}

func TestWebsearchHandlerParity(t *testing.T) {
	proxyEnv := testProxy.env()
	gzipBody := func() []byte {
		return gzipBytes(t, []byte(searchPayload("gzip result")))
	}
	cases := []struct {
		name     string
		args     map[string]any
		env      map[string]string
		response proxyResponse
		queue    []proxyResponse
	}{
		{
			name:     "exa-direct",
			args:     map[string]any{"query": "latest cave tools news", "provider": "exa", "numResults": 2, "timeout": 5},
			env:      map[string]string{"EXA_API_KEY": "test-key"},
			response: proxyResponse{Status: 200, Body: []byte(searchPayload("direct web result"))},
		},
		{
			name:     "exa-sse",
			args:     map[string]any{"query": "abc", "provider": "exa", "timeout": 5},
			env:      map[string]string{"EXA_API_KEY": "test-key"},
			response: proxyResponse{Status: 200, ContentType: "text/event-stream", Body: []byte("event: message\ndata: " + searchPayload("sse result") + "\n\n")},
		},
		{
			name:     "exa-context-null",
			args:     map[string]any{"query": "abc", "provider": "exa", "contextMaxCharacters": nil, "timeout": 5},
			env:      map[string]string{},
			response: proxyResponse{Status: 200, Body: []byte(searchPayload("ok"))},
		},
		{
			name:     "exa-context-missing",
			args:     map[string]any{"query": "abc", "provider": "exa", "timeout": 5},
			env:      map[string]string{},
			response: proxyResponse{Status: 200, Body: []byte(searchPayload("ok"))},
		},
		{
			name:     "exa-special-key",
			args:     map[string]any{"query": "abc", "provider": "exa", "timeout": 5},
			env:      map[string]string{"EXA_API_KEY": "a b+c/d~e"},
			response: proxyResponse{Status: 200, Body: []byte(searchPayload("ok"))},
		},
		{
			name:     "exa-escapes",
			args:     map[string]any{"query": "a\\b\"c\n\t<&>", "provider": "exa", "timeout": 5},
			env:      map[string]string{},
			response: proxyResponse{Status: 200, Body: []byte(searchPayload("ok"))},
		},
		{
			name:     "parallel",
			args:     map[string]any{"query": "abc", "provider": "parallel", "contextMaxCharacters": 250, "timeout": 5},
			env:      map[string]string{"PARALLEL_API_KEY": "pk"},
			response: proxyResponse{Status: 200, ContentType: "text/event-stream", Body: []byte("event: message\ndata: " + searchPayload("parallel result") + "\n\n")},
		},
		{
			name:     "exa-redact",
			args:     map[string]any{"query": "abc", "provider": "exa", "timeout": 5},
			env:      map[string]string{},
			response: proxyResponse{Status: 200, Body: []byte(searchPayload("Authorization: Bearer zbcd1234efgh5678ijkl9012mnop3456"))},
		},
		{
			name:     "http-500",
			args:     map[string]any{"query": "abc", "provider": "exa", "timeout": 5},
			env:      map[string]string{},
			response: proxyResponse{Status: 500},
		},
		{
			name:     "too-large",
			args:     map[string]any{"query": "abc", "provider": "exa", "timeout": 5},
			env:      map[string]string{},
			response: proxyResponse{Status: 200, Body: []byte(strings.Repeat("x", int(websearch.MaxResponseBytes)+1))},
		},
		{
			name:     "no-results",
			args:     map[string]any{"query": "abc", "provider": "exa", "timeout": 5},
			env:      map[string]string{},
			response: proxyResponse{Status: 200, Body: []byte(`{"result":{"content":[]}}`)},
		},
		{
			name:     "malformed",
			args:     map[string]any{"query": "abc", "provider": "exa", "timeout": 5},
			env:      map[string]string{},
			response: proxyResponse{Status: 200, Body: []byte("not json")},
		},
		{
			name:     "gzip",
			args:     map[string]any{"query": "abc", "provider": "exa", "timeout": 5},
			env:      map[string]string{},
			response: proxyResponse{Status: 200, ContentEncoding: "gzip", Body: gzipBody()},
		},
		{
			name: "redirect-same-origin-keeps-auth",
			args: map[string]any{"query": "abc", "provider": "parallel", "timeout": 5},
			env:  map[string]string{"PARALLEL_API_KEY": "pk"},
			queue: []proxyResponse{
				{Status: 302, ExtraHeaders: map[string]string{"Location": "https://search.parallel.ai/mcp2"}},
				{Status: 200, Body: []byte(searchPayload("after redirect"))},
			},
		},
		{
			name: "redirect-cross-origin-drops-auth",
			args: map[string]any{"query": "abc", "provider": "parallel", "timeout": 5},
			env:  map[string]string{"PARALLEL_API_KEY": "pk"},
			queue: []proxyResponse{
				{Status: 302, ExtraHeaders: map[string]string{"Location": "https://mcp.exa.ai/other"}},
				{Status: 200, Body: []byte(searchPayload("cross origin"))},
			},
		},
		{
			name: "redirect-same-host-keeps-auth",
			args: map[string]any{"query": "abc", "provider": "parallel", "timeout": 5},
			env:  map[string]string{"PARALLEL_API_KEY": "pk"},
			queue: []proxyResponse{
				{Status: 302, ExtraHeaders: map[string]string{"Location": "https://search.parallel.ai/mcp2"}},
				{Status: 200, Body: []byte(searchPayload("same host"))},
			},
		},
		{
			name: "redirect-other-port-drops-auth",
			args: map[string]any{"query": "abc", "provider": "parallel", "timeout": 5},
			env:  map[string]string{"PARALLEL_API_KEY": "pk"},
			queue: []proxyResponse{
				{Status: 302, ExtraHeaders: map[string]string{"Location": "https://search.parallel.ai:8443/mcp2"}},
				{Status: 200, Body: []byte(searchPayload("other port"))},
			},
		},
		{
			name: "redirect-subdomain-drops-auth",
			args: map[string]any{"query": "abc", "provider": "parallel", "timeout": 5},
			env:  map[string]string{"PARALLEL_API_KEY": "pk"},
			queue: []proxyResponse{
				{Status: 302, ExtraHeaders: map[string]string{"Location": "https://sub.search.parallel.ai/mcp2"}},
				{Status: 200, Body: []byte(searchPayload("subdomain"))},
			},
		},
		{
			name: "redirect-other-host-drops-auth",
			args: map[string]any{"query": "abc", "provider": "parallel", "timeout": 5},
			env:  map[string]string{"PARALLEL_API_KEY": "pk"},
			queue: []proxyResponse{
				{Status: 302, ExtraHeaders: map[string]string{"Location": "https://mcp.exa.ai/other"}},
				{Status: 200, Body: []byte(searchPayload("other host"))},
			},
		},
		{
			name: "redirect-there-and-back-drops-auth",
			args: map[string]any{"query": "abc", "provider": "parallel", "timeout": 5},
			env:  map[string]string{"PARALLEL_API_KEY": "pk"},
			queue: []proxyResponse{
				{Status: 302, ExtraHeaders: map[string]string{"Location": "https://mcp.exa.ai/other"}},
				{Status: 302, ExtraHeaders: map[string]string{"Location": "https://search.parallel.ai/back"}},
				{Status: 200, Body: []byte(searchPayload("back home"))},
			},
		},
		{
			name:     "timeout",
			args:     map[string]any{"query": "abc", "provider": "exa", "timeout": 1},
			env:      map[string]string{},
			response: proxyResponse{Status: 200, Body: []byte(searchPayload("late")), Delay: 2 * time.Second},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fullEnv := mergedEnv(test.env, proxyEnv)
			if test.queue != nil {
				testProxy.setQueue(test.queue)
			} else {
				testProxy.setResponse(test.response)
			}
			testProxy.resetRecords()
			wantText, wantError := websearchGo(t, test.args, fullEnv)
			goRecords := testProxy.takeRecords()

			testProxy.resetRecords()
			if test.queue != nil {
				testProxy.setQueue(test.queue)
			}
			gotText, gotError := probeToolResult(t, "websearch_handler", map[string]any{
				"args": test.args,
				"env":  fullEnv,
			})
			bloodRecords := testProxy.takeRecords()

			if gotError != wantError {
				t.Fatalf("isError = %v, want %v: %q", gotError, wantError, gotText)
			}
			if gotText != wantText {
				t.Fatalf("text = %q, want %q", gotText, wantText)
			}
			compareRecords(t, goRecords, bloodRecords)
		})
	}
}

func TestArchiveHandleParity(t *testing.T) {
	dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
	full := strings.Repeat("alpha beta gamma delta ", 100)
	shown := strings.Repeat("alpha beta gamma delta ", 5)
	command := "webfetch:http://example.test/x"
	want := compression.ArchiveHandle(full, shown, command)
	got := probeValue[string](t, "archive_handle", map[string]any{
		"full":    full,
		"shown":   shown,
		"command": command,
		"env":     map[string]string{"CAVE_TOOLS_DATA_DIR": dataDir},
	})
	if got != want {
		t.Fatalf("archive handle = %q, want %q", got, want)
	}
	small := compression.ArchiveHandle("short", "shorter", command)
	if small != "" {
		t.Fatalf("small archive handle = %q, want empty", small)
	}
	smallProbe := probeValue[string](t, "archive_handle", map[string]any{
		"full":    "short",
		"shown":   "shorter",
		"command": command,
		"env":     map[string]string{"CAVE_TOOLS_DATA_DIR": dataDir},
	})
	if smallProbe != small {
		t.Fatalf("small archive handle = %q, want %q", smallProbe, small)
	}
}
