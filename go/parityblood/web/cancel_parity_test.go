//go:build parityblood

package webparity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/webfetch"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

func TestWebfetchLiveCancellationMatchesGo(t *testing.T) {
	waitHeaders := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}
	readBody := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/wait-headers":
			waitHeaders(w, r)
		case "/read-body":
			readBody(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	cases := []struct {
		name        string
		path        string
		cancelAfter time.Duration
	}{
		{"wait headers", "/wait-headers", 80 * time.Millisecond},
		{"read body", "/read-body", 120 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, cancel := context.WithCancel(context.Background())
			ctx := runtime.RunWithContext(base, &runtime.CallContext{Env: map[string]string{}}, func(c context.Context) context.Context { return c })
			go func() {
				time.Sleep(tc.cancelAfter)
				cancel()
			}()
			result, err := webfetch.Tool.Handler(ctx, map[string]any{
				"url":            server.URL + tc.path,
				"redact_secrets": false,
			})
			cancel()
			if err != nil {
				t.Fatalf("go handler error: %v", err)
			}
			if len(result.Content) != 1 {
				t.Fatalf("go content blocks = %d", len(result.Content))
			}
			goBlock, ok := result.Content[0].(types.TextContent)
			if !ok {
				t.Fatalf("go content type = %T", result.Content[0])
			}

			reply := runProbe(t, "webfetch_handler", map[string]any{
				"args": map[string]any{
					"url":            server.URL + tc.path,
					"redact_secrets": false,
				},
				"live_cancel_ms": tc.cancelAfter.Milliseconds(),
				"env":            map[string]string{},
			})
			if !reply.OK {
				t.Fatalf("probe failed: %s", reply.Error)
			}
			var bloodResult toolResultJSON
			if err := json.Unmarshal(reply.Result, &bloodResult); err != nil {
				t.Fatalf("decode probe result: %v (%s)", err, string(reply.Result))
			}
			if len(bloodResult.Content) != 1 || bloodResult.Content[0].Type != "text" {
				t.Fatalf("blood content = %+v", bloodResult.Content)
			}
			if bloodResult.Content[0].Text != goBlock.Text || bloodResult.IsError != result.IsError {
				t.Fatalf("cancellation parity: blood=(%q, %v) go=(%q, %v)",
					bloodResult.Content[0].Text, bloodResult.IsError, goBlock.Text, result.IsError)
			}
			want := map[string]string{
				"wait headers": "Unable to fetch " + server.URL + "/wait-headers: fetch failed",
				"read body":    "Unable to fetch " + server.URL + "/read-body: context canceled",
			}[tc.name]
			if goBlock.Text != want {
				t.Fatalf("go result = %q, want %q", goBlock.Text, want)
			}
		})
	}
}
