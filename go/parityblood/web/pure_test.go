//go:build parityblood

package webparity

import (
	"context"
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/webfetch"
	"github.com/groobybugs/cave-tools/go/internal/tools/websearch"
)

func callCtx(env map[string]string) context.Context {
	return runtime.RunWithContext(context.Background(), &runtime.CallContext{Env: env}, func(ctx context.Context) context.Context {
		return ctx
	})
}

func TestToolMetadataParity(t *testing.T) {
	got := probeValue[map[string]string](t, "webfetch_metadata", map[string]any{})
	want := map[string]string{
		"name":        webfetch.Tool.Name,
		"annotations": string(webfetch.Tool.Annotations),
		"description": webfetch.Tool.Description,
		"schema":      string(webfetch.Tool.InputSchema),
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("webfetch %s = %q, want %q", key, got[key], value)
		}
	}

	search := probeValue[map[string]string](t, "websearch_metadata", map[string]any{"year": time.Now().Year()})
	wantSearch := map[string]string{
		"name":        websearch.Tool.Name,
		"annotations": string(websearch.Tool.Annotations),
		"description": websearch.Tool.Description,
		"schema":      string(websearch.Tool.InputSchema),
	}
	for key, value := range wantSearch {
		if search[key] != value {
			t.Errorf("websearch %s = %q, want %q", key, search[key], value)
		}
	}
}

func TestWebsearchConstantsParity(t *testing.T) {
	got := probeValue[map[string]any](t, "websearch_constants", map[string]any{})
	want := map[string]any{
		"exa_url":                 websearch.ExaURL,
		"parallel_url":            websearch.ParallelURL,
		"no_results":              websearch.NoResults,
		"max_num_results":         float64(websearch.MaxNumResults),
		"max_context_characters":  float64(websearch.MaxContextCharacters),
		"max_response_bytes":      float64(websearch.MaxResponseBytes),
		"default_timeout_seconds": float64(websearch.DefaultTimeoutSeconds),
		"max_timeout_seconds":     float64(websearch.MaxTimeoutSeconds),
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("websearch constant %s = %v, want %v", key, got[key], value)
		}
	}
}

func TestSelectProviderParity(t *testing.T) {
	cases := []struct {
		name     string
		query    string
		override string
		env      map[string]string
	}{
		{"override wins", "latest cave tools news", "exa", map[string]string{"CAVE_TOOLS_ENABLE_PARALLEL": "1"}},
		{"env provider", "abc", "", map[string]string{"CAVE_TOOLS_WEBSEARCH_PROVIDER": "parallel"}},
		{"opencode env provider", "abc", "", map[string]string{"OPENCODE_WEBSEARCH_PROVIDER": "exa"}},
		{"invalid env provider", "abc", "", map[string]string{"CAVE_TOOLS_WEBSEARCH_PROVIDER": "bogus"}},
		{"parallel flag", "abc", "", map[string]string{"CAVE_TOOLS_ENABLE_PARALLEL": "yes"}},
		{"opencode parallel flag", "abc", "", map[string]string{"OPENCODE_ENABLE_PARALLEL": "on"}},
		{"exa flag", "query one", "", map[string]string{"CAVE_TOOLS_ENABLE_EXA": "TRUE"}},
		{"opencode exa flag", "query one", "", map[string]string{"OPENCODE_ENABLE_EXA": "1"}},
		{"experimental exa flag", "query one", "", map[string]string{"OPENCODE_EXPERIMENTAL_EXA": "On"}},
		{"checksum even", "abc", "", map[string]string{}},
		{"checksum odd", "hello", "", map[string]string{}},
		{"empty env", "abc", "", nil},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			want := websearch.SelectProvider(callCtx(test.env), test.query, test.override)
			got := probeValue[string](t, "select_provider", map[string]any{
				"query":    test.query,
				"override": test.override,
				"env":      test.env,
			})
			if got != want {
				t.Fatalf("select_provider = %q, want %q", got, want)
			}
		})
	}
}

func TestSelectProviderRandomParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5eed_0f))
	keys := []string{
		"CAVE_TOOLS_ENABLE_PARALLEL", "OPENCODE_ENABLE_PARALLEL",
		"CAVE_TOOLS_ENABLE_EXA", "OPENCODE_ENABLE_EXA", "OPENCODE_EXPERIMENTAL_EXA",
		"CAVE_TOOLS_WEBSEARCH_PROVIDER", "OPENCODE_WEBSEARCH_PROVIDER",
	}
	values := []string{"", "1", "0", "true", "TRUE", "yes", "on", "off", "exa", "parallel", "bogus", "On", " 1 "}
	alphabet := []string{"a", "b", "c", "hello", "é", "💩", " ", "\n", "0", "9", "z"}
	for i := 0; i < 1000; i++ {
		env := map[string]string{}
		for _, key := range keys {
			if rng.Intn(3) == 0 {
				env[key] = values[rng.Intn(len(values))]
			}
		}
		var query strings.Builder
		for n := rng.Intn(12); n > 0; n-- {
			query.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		override := ""
		if rng.Intn(4) == 0 {
			override = []string{"exa", "parallel", "bogus"}[rng.Intn(3)]
		}
		want := websearch.SelectProvider(callCtx(env), query.String(), override)
		got := probeValue[string](t, "select_provider", map[string]any{
			"query":    query.String(),
			"override": override,
			"env":      env,
		})
		if got != want {
			t.Fatalf("case %d: select_provider(%q, %q, %v) = %q, want %q", i, query.String(), override, env, got, want)
		}
	}
}

func TestParseWebsearchResponseParity(t *testing.T) {
	payload := `{"result":{"content":[{"type":"text","text":"direct web result"}]}}`
	cases := []string{
		payload,
		"event: message\ndata: " + payload + "\n\n",
		`{"result":{"content":[{"type":"text","text":"overflow ok"}],"usage":{"count":1e400,"ratio":1e-400}}}`,
		"",
		"not json",
		`["array"]`,
		`{"result":{}}`,
		`{"result":{"content":[]}}`,
		`{"result":{"content":[{"text":""}]}}`,
		`{"result":{"content":[{"text":1}]}}`,
		"\n\n",
		`data: {"result":{"content":[{"text":"sse"}]}}`,
		"  {\"result\":{\"content\":[{\"text\":\"spaced\"}]}}  ",
		`{"result":{"content":[{"text":"first"},{"text":"second"}]}}`,
	}
	for _, body := range cases {
		want, wantOK := websearch.ParseWebsearchResponse(body)
		var got *string
		raw := runProbe(t, "parse_websearch_response", map[string]any{"body": body})
		if !raw.OK {
			t.Fatalf("probe failed: %s", raw.Error)
		}
		if err := json.Unmarshal(raw.Value, &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		gotOK := got != nil
		if gotOK != wantOK || (gotOK && *got != want) {
			t.Fatalf("ParseWebsearchResponse(%q) = %q,%v want %q,%v", body, deref(got), gotOK, want, wantOK)
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestParseWebsearchResponseRandomParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0xfeed_42))
	fragments := []string{
		`{"result":`, `{"content":`, `[`, `]`, `}`, `{"text":"`, `"}`, `"x"`, `1`, `null`,
		`{"type":"text","text":"hello"}`, `data: `, `event: message`, "\n", "\n\n", ` `,
		`"é"`, `"💩"`, `1e400`, `[1,2]`, `{}`, `"result"`, `:`, `,`,
	}
	for i := 0; i < 1000; i++ {
		var body strings.Builder
		for n := rng.Intn(10); n >= 0; n-- {
			body.WriteString(fragments[rng.Intn(len(fragments))])
		}
		want, wantOK := websearch.ParseWebsearchResponse(body.String())
		var got *string
		raw := runProbe(t, "parse_websearch_response", map[string]any{"body": body.String()})
		if !raw.OK {
			t.Fatalf("probe failed: %s", raw.Error)
		}
		if err := json.Unmarshal(raw.Value, &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		gotOK := got != nil
		if gotOK != wantOK || (gotOK && *got != want) {
			t.Fatalf("case %d: ParseWebsearchResponse(%q) = %q,%v want %q,%v", i, body.String(), deref(got), gotOK, want, wantOK)
		}
	}
}
