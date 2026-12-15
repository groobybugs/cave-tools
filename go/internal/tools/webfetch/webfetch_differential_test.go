package webfetch

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// gzipBytes is a helper for the forced Content-Encoding fixtures.
func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write(data); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buffer.Bytes()
}

// zlibBytes wraps data in a zlib stream ("deflate" per HTTP).
func zlibBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zlib.NewWriter(&buffer)
	if _, err := writer.Write(data); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	return buffer.Bytes()
}

// rawDeflateBytes is an unframed DEFLATE stream ("deflate" fallback).
func rawDeflateBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer, err := flate.NewWriter(&buffer, flate.DefaultCompression)
	if err != nil {
		t.Fatalf("flate writer: %v", err)
	}
	if _, err := writer.Write(data); err != nil {
		t.Fatalf("flate write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("flate close: %v", err)
	}
	return buffer.Bytes()
}

// brotliHelloBR is `brotliCompressSync(Buffer.from("hello br"))` from Node.
// Go decodes it with github.com/andybalholm/brotli.
var brotliHelloBR = []byte{0x8b, 0x03, 0x80, 0x68, 0x65, 0x6c, 0x6c, 0x6f, 0x20, 0x62, 0x72, 0x03}

// truncatedGzipHello is Node's zlib.gzipSync("hello truncated gzip body") cut
// before its trailer. Node returns the decompressed prefix
// "hello truncated gzip b" for these exact bytes.
var truncatedGzipHello = []byte{
	0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x03,
	0xcb, 0x48, 0xcd, 0xc9, 0xc9, 0x57, 0x28, 0x29, 0x2a, 0xcd,
	0x4b, 0x4e, 0x2c, 0x49, 0x4d, 0x51, 0x48, 0xaf, 0xca, 0x2c,
	0x50, 0x48, 0xca,
}

// malformedUTF8Cases is the Node TextDecoder corpus for webfetch.
var malformedUTF8Cases = map[string]struct {
	bytes []byte
	want  string
}{
	"empty":            {nil, ""},
	"ascii":            {[]byte("AB"), "AB"},
	"bom only":         {[]byte{0xEF, 0xBB, 0xBF}, ""},
	"bom text":         {[]byte{0xEF, 0xBB, 0xBF, 0x41}, "A"},
	"bom mid":          {[]byte{0x41, 0xEF, 0xBB, 0xBF, 0x42}, "A\uFEFFB"},
	"bom truncated":    {[]byte{0xEF, 0xBB}, "\uFFFD"},
	"lone 80":          {[]byte{0x80}, "\uFFFD"},
	"lone BF":          {[]byte{0xBF}, "\uFFFD"},
	"overlong 2":       {[]byte{0xC0, 0x80}, "\uFFFD\uFFFD"},
	"overlong E0":      {[]byte{0xE0, 0x80, 0x80}, "\uFFFD\uFFFD\uFFFD"},
	"surrogate ED":     {[]byte{0xED, 0xA0, 0x80}, "\uFFFD\uFFFD\uFFFD"},
	"surrogate max":    {[]byte{0xED, 0xBF, 0xBF}, "\uFFFD\uFFFD\uFFFD"},
	"truncated 4":      {[]byte{0xF0, 0x9F, 0x92}, "\uFFFD"},
	"truncated 3":      {[]byte{0xE2, 0x82}, "\uFFFD"},
	"bad lead F5":      {[]byte{0xF5, 0x80, 0x80, 0x80}, "\uFFFD\uFFFD\uFFFD\uFFFD"},
	"stray then ascii": {[]byte{0x41, 0xFF, 0x42}, "A\uFFFDB"},
	"stray after lead": {[]byte{0xE2, 0x28, 0xA1}, "\uFFFD(\uFFFD"},
	"cesu surrogate":   {[]byte{0xED, 0xA0, 0xBD, 0xED, 0xB8, 0x80}, "\uFFFD\uFFFD\uFFFD\uFFFD\uFFFD\uFFFD"},
	"bad third byte":   {[]byte{0xE1, 0x80, 0x41}, "\uFFFDA"},
	"truncated e1":     {[]byte{0xE1}, "\uFFFD"},
}

// testCapture collects the requests a fixture server receives.
type testCapture struct {
	mu       sync.Mutex
	requests []capturedHTTP
}

type capturedHTTP struct {
	method  string
	path    string
	headers http.Header
	body    string
}

func (c *testCapture) record(request *http.Request) {
	body, _ := io.ReadAll(request.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = append(c.requests, capturedHTTP{
		method:  request.Method,
		path:    request.URL.Path,
		headers: request.Header.Clone(),
		body:    string(body),
	})
}

func (c *testCapture) snapshot() []capturedHTTP {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capturedHTTP(nil), c.requests...)
}

// TestHandlerRedirectLimitMatchesNodeFetch proves the default net/http limit
// (10) is not Node fetch's 20. Node follows twenty redirects and fails on the
// twenty-first with "fetch failed".
func TestHandlerRedirectLimitMatchesNodeFetch(t *testing.T) {
	server := newFixtureServer(t)

	for _, redirects := range []int{12, 20} {
		result := run(t, map[string]any{
			"url":     fmt.Sprintf("%s/chain?n=%d", server.URL, redirects),
			"timeout": float64(5),
		})
		if result.IsError {
			t.Fatalf("%d redirects: isError: %s", redirects, resultText(t, result))
		}
		if got := resultText(t, result); got != "chain end" {
			t.Fatalf("%d redirects: text = %q", redirects, got)
		}
	}

	result := run(t, map[string]any{
		"url":     server.URL + "/chain?n=21",
		"timeout": float64(5),
	})
	if !result.IsError {
		t.Fatalf("21 redirects: expected isError, got %q", resultText(t, result))
	}
	want := fmt.Sprintf("Unable to fetch %s/chain?n=21: fetch failed", server.URL)
	if got := resultText(t, result); got != want {
		t.Fatalf("21 redirects: text = %q, want %q", got, want)
	}
}

// TestRedirectPreservesNodeFetchSemantics checks the redirect header rules:
// same-origin keeps every header; a cross-origin hop drops Authorization but
// keeps ordinary headers (undici's fetch does exactly this).
func TestRedirectPreservesNodeFetchSemantics(t *testing.T) {
	t.Run("same origin keeps authorization", func(t *testing.T) {
		capture := &testCapture{}
		mux := http.NewServeMux()
		mux.HandleFunc("/start", func(w http.ResponseWriter, request *http.Request) {
			http.Redirect(w, request, "/final", http.StatusFound)
		})
		mux.HandleFunc("/final", func(w http.ResponseWriter, request *http.Request) {
			capture.record(request)
			w.Header().Set("content-type", "text/plain")
			_, _ = w.Write([]byte("ok"))
		})
		server := httptest.NewServer(mux)
		t.Cleanup(server.Close)

		headers := map[string]string{
			"User-Agent":      "ua-test",
			"Accept":          "text/plain",
			"Accept-Language": "en-US,en;q=0.9",
			"Authorization":   "Bearer sekret",
			"X-Custom":        "yes",
		}
		if _, err := fetchBounded(context.Background(), server.URL+"/start", headers, 5); err != nil {
			t.Fatalf("fetchBounded: %v", err)
		}
		requests := capture.snapshot()
		if len(requests) != 1 {
			t.Fatalf("requests = %d", len(requests))
		}
		got := requests[0]
		if got.method != http.MethodGet {
			t.Fatalf("method = %q", got.method)
		}
		for header, want := range map[string]string{
			"Authorization":   "Bearer sekret",
			"X-Custom":        "yes",
			"Accept-Language": "en-US,en;q=0.9",
			"User-Agent":      "ua-test",
			"Accept":          "text/plain",
			"Accept-Encoding": "gzip, deflate",
		} {
			if value := got.headers.Get(header); value != want {
				t.Fatalf("%s = %q, want %q", header, value, want)
			}
		}
	})

	t.Run("cross origin drops authorization", func(t *testing.T) {
		capture := &testCapture{}
		final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			capture.record(request)
			w.Header().Set("content-type", "text/plain")
			_, _ = w.Write([]byte("ok"))
		}))
		t.Cleanup(final.Close)
		start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			http.Redirect(w, request, final.URL+"/final", http.StatusFound)
		}))
		t.Cleanup(start.Close)

		headers := map[string]string{
			"User-Agent":      "ua-test",
			"Accept":          "text/plain",
			"Accept-Language": "en-US,en;q=0.9",
			"Authorization":   "Bearer sekret",
			"X-Custom":        "yes",
		}
		if _, err := fetchBounded(context.Background(), start.URL+"/start", headers, 5); err != nil {
			t.Fatalf("fetchBounded: %v", err)
		}
		requests := capture.snapshot()
		if len(requests) != 1 {
			t.Fatalf("requests = %d", len(requests))
		}
		got := requests[0]
		if authorization := got.headers.Get("Authorization"); authorization != "" {
			t.Fatalf("Authorization = %q, want empty", authorization)
		}
		for header, want := range map[string]string{
			"X-Custom":        "yes",
			"Accept-Language": "en-US,en;q=0.9",
			"User-Agent":      "ua-test",
			"Accept":          "text/plain",
			"Accept-Encoding": "gzip, deflate",
		} {
			if value := got.headers.Get(header); value != want {
				t.Fatalf("%s = %q, want %q", header, value, want)
			}
		}
	})
}

// TestOutgoingHeaders asserts the exact webfetch request shape: GET, the
// format-specific Accept, the OpenCode user agent, Accept-Language, and the
// Node-fetch-accept-encoding set. The Cloudflare retry keeps every header and
// only changes the user agent.
func TestOutgoingHeaders(t *testing.T) {
	capture := &testCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		capture.record(request)
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(server.Close)

	for _, format := range []string{"markdown", "text", "html"} {
		result := run(t, map[string]any{"url": server.URL + "/x", "format": format})
		if result.IsError {
			t.Fatalf("%s: isError: %s", format, resultText(t, result))
		}
	}
	requests := capture.snapshot()
	if len(requests) != 3 {
		t.Fatalf("requests = %d", len(requests))
	}
	for index, format := range []string{"markdown", "text", "html"} {
		request := requests[index]
		if request.method != http.MethodGet {
			t.Fatalf("%s: method = %q", format, request.method)
		}
		if got := request.headers.Get("User-Agent"); got != opencodeUserAgent {
			t.Fatalf("%s: User-Agent = %q", format, got)
		}
		if got := request.headers.Get("Accept"); got != acceptFor(format) {
			t.Fatalf("%s: Accept = %q, want %q", format, got, acceptFor(format))
		}
		if got := request.headers.Get("Accept-Language"); got != "en-US,en;q=0.9" {
			t.Fatalf("%s: Accept-Language = %q", format, got)
		}
		if got := request.headers.Get("Accept-Encoding"); got != "gzip, deflate" {
			t.Fatalf("%s: Accept-Encoding = %q, want %q", format, got, "gzip, deflate")
		}
	}

	// Cloudflare challenge: first request uses the honest bot UA, retry uses
	// "opencode" and preserves Accept/Accept-Language/Accept-Encoding.
	challengeCapture := &testCapture{}
	challenge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		challengeCapture.record(request)
		if request.UserAgent() != "opencode" {
			w.Header().Set("cf-mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("challenge"))
			return
		}
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("honest bot"))
	}))
	t.Cleanup(challenge.Close)

	challengeResult := run(t, map[string]any{"url": challenge.URL + "/x", "format": "text"})
	if challengeResult.IsError {
		t.Fatalf("challenge: isError: %s", resultText(t, challengeResult))
	}
	challengeRequests := challengeCapture.snapshot()
	if len(challengeRequests) != 2 {
		t.Fatalf("challenge requests = %d", len(challengeRequests))
	}
	if got := challengeRequests[0].headers.Get("User-Agent"); got != opencodeUserAgent {
		t.Fatalf("challenge first User-Agent = %q", got)
	}
	retry := challengeRequests[1]
	if got := retry.headers.Get("User-Agent"); got != "opencode" {
		t.Fatalf("retry User-Agent = %q", got)
	}
	if got := retry.headers.Get("Accept"); got != acceptFor("text") {
		t.Fatalf("retry Accept = %q", got)
	}
	if got := retry.headers.Get("Accept-Language"); got != "en-US,en;q=0.9" {
		t.Fatalf("retry Accept-Language = %q", got)
	}
	if got := retry.headers.Get("Accept-Encoding"); got != "gzip, deflate" {
		t.Fatalf("retry Accept-Encoding = %q", got)
	}
}

// TestHandlerContentEncoding proves forced gzip and both deflate framings are
// decoded, and that the 5MB cap counts decoded bytes.
func TestHandlerContentEncoding(t *testing.T) {
	tests := []struct {
		name     string
		encoding string
		body     []byte
		want     string
	}{
		{"gzip", "gzip", gzipBytes(t, []byte("hello gzip")), "hello gzip"},
		{"zlib deflate", "deflate", zlibBytes(t, []byte("hello zlib")), "hello zlib"},
		{"raw deflate", "deflate", rawDeflateBytes(t, []byte("hello raw")), "hello raw"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("content-type", "text/plain")
				w.Header().Set("content-encoding", test.encoding)
				_, _ = w.Write(test.body)
			}))
			t.Cleanup(server.Close)

			result := run(t, map[string]any{"url": server.URL + "/x", "format": "text"})
			if result.IsError {
				t.Fatalf("isError: %s", resultText(t, result))
			}
			if got := resultText(t, result); got != test.want {
				t.Fatalf("text = %q, want %q", got, test.want)
			}
		})
	}

	big := bytes.Repeat([]byte("x"), maxResponseBytes+1024)
	largeTests := []struct {
		name     string
		encoding string
		body     []byte
	}{
		{"gzip", "gzip", gzipBytes(t, big)},
		{"zlib deflate", "deflate", zlibBytes(t, big)},
		{"raw deflate", "deflate", rawDeflateBytes(t, big)},
	}
	for _, test := range largeTests {
		t.Run(test.name+" decoded too large", func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("content-type", "text/plain")
				w.Header().Set("content-encoding", test.encoding)
				_, _ = w.Write(test.body)
			}))
			t.Cleanup(server.Close)

			result := run(t, map[string]any{"url": server.URL + "/x", "format": "text", "timeout": float64(10)})
			if !result.IsError {
				t.Fatalf("expected isError, got %q", resultText(t, result))
			}
			want := fmt.Sprintf("Unable to fetch %s/x: Response too large (exceeds 5MB limit)", server.URL)
			if got := resultText(t, result); got != want {
				t.Fatalf("text = %q, want %q", got, want)
			}
		})
	}
}

// TestMalformedUTF8TextDecoder pins the TextDecoder (BOM-stripping) corpus.
func TestMalformedUTF8TextDecoder(t *testing.T) {
	for name, test := range malformedUTF8Cases {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("content-type", "text/plain")
				_, _ = w.Write(test.bytes)
			}))
			t.Cleanup(server.Close)

			result := run(t, map[string]any{"url": server.URL + "/utf8", "format": "text"})
			if result.IsError {
				t.Fatalf("isError: %s", resultText(t, result))
			}
			if got := resultText(t, result); got != test.want {
				t.Fatalf("text = %q, want %q", got, test.want)
			}
		})
	}
}

// TestClosedPortTransportFailure compares the local closed-port failure with
// Node fetch: both surface as "fetch failed".
func TestClosedPortTransportFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	result := run(t, map[string]any{"url": url, "timeout": float64(5)})
	if !result.IsError {
		t.Fatalf("expected isError, got %q", resultText(t, result))
	}
	want := "Unable to fetch " + url + ": fetch failed"
	if got := resultText(t, result); got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}

// TestJSCoercionMatrix covers Number(value) and String(value) for arrays,
// overrides, strings and scalars. Values come from the JSON shapes a handler
// receives; missing keys are tested through parseInput.
func TestJSCoercionMatrix(t *testing.T) {
	numberTests := []struct {
		name  string
		value any
		want  float64
		nan   bool
	}{
		{"null", nil, 0, false},
		{"true", true, 1, false},
		{"false", false, 0, false},
		{"number", float64(7), 7, false},
		{"empty string", "", 0, false},
		{"space string", " ", 0, false},
		{"decimal string", " 12.5 ", 12.5, false},
		{"hex string", "0x10", 16, false},
		{"infinity string", "Infinity", math.Inf(1), false},
		{"negative infinity string", "-Infinity", math.Inf(-1), false},
		{"empty array", []any{}, 0, false},
		{"singleton null", []any{nil}, 0, false},
		{"singleton empty array", []any{[]any{}}, 0, false},
		{"singleton number", []any{float64(7)}, 7, false},
		{"singleton string", []any{"7"}, 7, false},
		{"singleton exponent", []any{"1e3"}, 1000, false},
		{"singleton large", []any{float64(1e21)}, 1e21, false},
		{"singleton small", []any{float64(1e-7)}, 1e-7, false},
		{"singleton true", []any{true}, 0, true},
		{"multi", []any{float64(1), float64(2)}, 0, true},
		{"nested", []any{[]any{float64(1), float64(2)}}, 0, true},
		{"object element", []any{map[string]any{}}, 0, true},
		{"object", map[string]any{}, 0, true},
	}
	for _, test := range numberTests {
		t.Run("Number/"+test.name, func(t *testing.T) {
			got := jsNumber(test.value)
			if test.nan {
				if got == got {
					t.Fatalf("jsNumber(%v) = %v, want NaN", test.value, got)
				}
				return
			}
			if got != test.want {
				t.Fatalf("jsNumber(%v) = %v, want %v", test.value, got, test.want)
			}
		})
	}

	stringTests := []struct {
		name  string
		value any
		want  string
	}{
		{"empty array", []any{}, ""},
		{"singleton null", []any{nil}, ""},
		{"singleton empty array", []any{[]any{}}, ""},
		{"array holes", []any{float64(1), nil, float64(2)}, "1,,2"},
		{"nested array", []any{[]any{float64(1), float64(2)}}, "1,2"},
		{"array object", []any{map[string]any{}}, "[object Object]"},
		{"number", float64(42), "42"},
		{"negative zero", math.Copysign(0, -1), "0"},
		{"large", float64(1e21), "1e+21"},
		{"small", float64(1e-7), "1e-7"},
	}
	for _, test := range stringTests {
		t.Run("String/"+test.name, func(t *testing.T) {
			if got := jsString(test.value); got != test.want {
				t.Fatalf("jsString(%v) = %q, want %q", test.value, got, test.want)
			}
		})
	}
}

// TestParseInputScalarMatrix pins webfetch's Number(args.timeout) semantics.
func TestParseInputScalarMatrix(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
		want int
	}{
		{"missing", map[string]any{"url": "http://x"}, 30},
		{"null", map[string]any{"url": "http://x", "timeout": nil}, 30},
		{"empty array", map[string]any{"url": "http://x", "timeout": []any{}}, 30},
		{"singleton null", map[string]any{"url": "http://x", "timeout": []any{nil}}, 30},
		{"singleton number", map[string]any{"url": "http://x", "timeout": []any{float64(5)}}, 5},
		{"singleton string", map[string]any{"url": "http://x", "timeout": []any{"7"}}, 7},
		{"multielement", map[string]any{"url": "http://x", "timeout": []any{float64(1), float64(2)}}, 30},
		{"object array", map[string]any{"url": "http://x", "timeout": []any{map[string]any{}}}, 30},
		{"nested empty", map[string]any{"url": "http://x", "timeout": []any{[]any{}}}, 30},
		{"true", map[string]any{"url": "http://x", "timeout": true}, 1},
		{"false", map[string]any{"url": "http://x", "timeout": false}, 30},
		{"string exponent", map[string]any{"url": "http://x", "timeout": "1e2"}, 100},
		{"fraction truncates", map[string]any{"url": "http://x", "timeout": float64(120.9)}, 120},
		{"infinity is not finite", map[string]any{"url": "http://x", "timeout": "Infinity"}, 30},
		{"negative infinity defaults", map[string]any{"url": "http://x", "timeout": "-Infinity"}, 30},
		{"negative defaults", map[string]any{"url": "http://x", "timeout": float64(-5)}, 30},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := parseInput(test.args).timeout; got != test.want {
				t.Fatalf("timeout = %d, want %d", got, test.want)
			}
		})
	}
}

// TestChainFixture is a guard so the redirect fixture keeps its contract.
func TestChainFixture(t *testing.T) {
	server := newFixtureServer(t)
	response, err := http.Get(server.URL + "/chain?n=0")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	if string(body) != "chain end" {
		t.Fatalf("body = %q", body)
	}
}

// fetchRoundTripFunc lets tests return a synthetic response.
type fetchRoundTripFunc func(*http.Request) (*http.Response, error)

func (function fetchRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}

// fetchTrackingBody records whether a rejected response was read at all.
type fetchTrackingBody struct {
	data   []byte
	offset int
	reads  int
	closed bool
}

func (body *fetchTrackingBody) Read(buffer []byte) (int, error) {
	if body.offset >= len(body.data) {
		return 0, io.EOF
	}
	count := copy(buffer, body.data[body.offset:])
	body.offset += count
	body.reads++
	return count, nil
}

func (body *fetchTrackingBody) Close() error {
	body.closed = true
	return nil
}

func installFetchResponse(t *testing.T, header http.Header, body io.ReadCloser) {
	t.Helper()
	previous := httpClient
	httpClient = &http.Client{Transport: fetchRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			Status:     "200 OK",
			StatusCode: http.StatusOK,
			Header:     header,
			Body:       body,
			Request:    request,
		}, nil
	})}
	t.Cleanup(func() { httpClient = previous })
}

// TestDeclaredLengthRejectsEncodedBodyWithoutReading pins Node's rule: the
// declared Content-Length is checked before any decoding. Node 24 keeps the
// header on gzip responses.
func TestDeclaredLengthRejectsEncodedBodyWithoutReading(t *testing.T) {
	body := &fetchTrackingBody{data: gzipBytes(t, []byte("hello gzip"))}
	installFetchResponse(t, http.Header{
		"Content-Type":     []string{"text/plain"},
		"Content-Encoding": []string{"gzip"},
		"Content-Length":   []string{fmt.Sprintf("%d", maxResponseBytes+1)},
	}, body)

	_, err := fetchBounded(context.Background(), "http://example.test/x", nil, 5)
	if err == nil {
		t.Fatal("expected error")
	}
	if err.Error() != errResponseTooLarge.Error() {
		t.Fatalf("error = %q, want %q", err.Error(), errResponseTooLarge.Error())
	}
	if body.reads != 0 || body.offset != 0 {
		t.Fatalf("read %d times (%d bytes), want zero", body.reads, body.offset)
	}
}

// TestGzipBodyErrors pins the Node body-read results for empty, one-byte,
// corrupt, truncated and checksum-failing gzip bodies.
func TestGzipBodyErrors(t *testing.T) {
	full := gzipBytes(t, []byte("hello truncated gzip body"))
	checksum := append([]byte(nil), full...)
	checksum[len(checksum)-5] ^= 0xFF

	tests := []struct {
		name    string
		body    []byte
		want    string
		isError bool
	}{
		{"empty", nil, "", false},
		{"one byte", []byte{0x1F}, "", false},
		{"corrupt header", []byte("not gzip at all"), "terminated", true},
		{"truncated trailer", truncatedGzipHello, "hello truncated gzip b", false},
		{"bad checksum", checksum, "terminated", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("content-type", "text/plain")
				w.Header().Set("content-encoding", "gzip")
				_, _ = w.Write(test.body)
			}))
			t.Cleanup(server.Close)

			result := run(t, map[string]any{"url": server.URL + "/gzip", "format": "text"})
			if result.IsError != test.isError {
				t.Fatalf("isError = %v, want %v: %q", result.IsError, test.isError, resultText(t, result))
			}
			if test.isError {
				want := "Unable to fetch " + server.URL + "/gzip: " + test.want
				if got := resultText(t, result); got != want {
					t.Fatalf("text = %q, want %q", got, want)
				}
				return
			}
			if got := resultText(t, result); got != test.want {
				t.Fatalf("text = %q, want %q", got, test.want)
			}
		})
	}
}

// TestURLUserInfoCredentials mirrors Node fetch: nonempty username/password is
// rejected before any request; empty userinfo is allowed and sends no
// Authorization header.
func TestURLUserInfoCredentials(t *testing.T) {
	type observation struct {
		authorization string
	}
	var mu sync.Mutex
	var seen []observation
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		mu.Lock()
		seen = append(seen, observation{authorization: request.Header.Get("Authorization")})
		mu.Unlock()
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("echo"))
	}))
	t.Cleanup(server.Close)

	take := func() []observation {
		mu.Lock()
		defer mu.Unlock()
		return append([]observation(nil), seen...)
	}

	for _, credentials := range []string{"user:pass", "user", ":pass"} {
		t.Run("rejects "+credentials, func(t *testing.T) {
			url := "http://" + credentials + "@" + strings.TrimPrefix(server.URL, "http://") + "/echo"
			before := len(take())
			result := run(t, map[string]any{"url": url, "format": "text"})
			if !result.IsError {
				t.Fatalf("expected isError, got %q", resultText(t, result))
			}
			want := "Unable to fetch " + url + ": Request cannot be constructed from a URL that includes credentials: " + url
			if got := resultText(t, result); got != want {
				t.Fatalf("text = %q, want %q", got, want)
			}
			if after := len(take()); after != before {
				t.Fatalf("server received %d request(s), want zero", after-before)
			}
		})
	}

	for _, credentials := range []string{"", ":"} {
		t.Run("allows empty "+credentials, func(t *testing.T) {
			url := "http://" + credentials + "@" + strings.TrimPrefix(server.URL, "http://") + "/echo"
			before := len(take())
			result := run(t, map[string]any{"url": url, "format": "text"})
			if result.IsError {
				t.Fatalf("isError: %s", resultText(t, result))
			}
			if got := resultText(t, result); got != "echo" {
				t.Fatalf("text = %q", got)
			}
			requests := take()[before:]
			if len(requests) != 1 {
				t.Fatalf("server requests = %d, want 1", len(requests))
			}
			if requests[0].authorization != "" {
				t.Fatalf("Authorization = %q, want empty", requests[0].authorization)
			}
		})
	}
}

// contentEncodingFixture is one Node-generated Content-Encoding case.
type contentEncodingFixture struct {
	Name     string `json:"name"`
	Encoding string `json:"encoding"`
	Status   int    `json:"status"`
	Body     string `json:"body"`
	Text     string `json:"text"`
	IsError  bool   `json:"isError"`
}

// loadContentEncodingFixtures reads the checked-in corpus captured by running
// dist/tools/webfetch.js against a local server (see content-encoding.json).
func loadContentEncodingFixtures(t *testing.T, key string) []contentEncodingFixture {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "content-encoding.json"))
	if err != nil {
		t.Fatalf("content-encoding fixture: %v", err)
	}
	var file struct {
		GeneratedBy string                   `json:"generatedBy"`
		Cases       []contentEncodingFixture `json:"cases"`
		KnownGaps   []contentEncodingFixture `json:"knownGaps"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("content-encoding fixture: %v", err)
	}
	if key == "knownGaps" {
		return file.KnownGaps
	}
	return file.Cases
}

// encodeFixtureBodies decodes the base64 bodies from a fixture list.
func encodeFixtureBodies(t *testing.T, cases []contentEncodingFixture) [][]byte {
	t.Helper()
	bodies := make([][]byte, len(cases))
	for index, testCase := range cases {
		body, err := base64.StdEncoding.DecodeString(testCase.Body)
		if err != nil {
			t.Fatalf("%s body: %v", testCase.Name, err)
		}
		bodies[index] = body
	}
	return bodies
}

// serveContentEncodingFixtures serves each case at /<index> with its header.
func serveContentEncodingFixtures(t *testing.T, cases []contentEncodingFixture, bodies [][]byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		index, err := strconv.Atoi(strings.TrimPrefix(request.URL.Path, "/"))
		if err != nil || index < 0 || index >= len(cases) {
			http.NotFound(w, request)
			return
		}
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", cases[index].Encoding)
		if cases[index].Status != 0 {
			w.WriteHeader(cases[index].Status)
		}
		_, _ = w.Write(bodies[index])
	}))
	t.Cleanup(server.Close)
	return server
}

// TestContentEncodingFixtures replays the Node Content-Encoding corpus: brotli,
// every stacked order Go can decode, unsupported-token passthrough, the
// five-coding cap, corrupt bodies and truncated streams.
func TestContentEncodingFixtures(t *testing.T) {
	cases := loadContentEncodingFixtures(t, "cases")
	bodies := encodeFixtureBodies(t, cases)
	server := serveContentEncodingFixtures(t, cases, bodies)
	for index, testCase := range cases {
		t.Run(testCase.Name, func(t *testing.T) {
			result := run(t, map[string]any{
				"url":    server.URL + "/" + strconv.Itoa(index),
				"format": "text",
			})
			want := strings.Replace(testCase.Text, "http://fixture.invalid", server.URL, 1)
			if got := resultText(t, result); got != want {
				t.Fatalf("text = %q, want %q", got, want)
			}
			if result.IsError != testCase.IsError {
				t.Fatalf("isError = %v, want %v", result.IsError, testCase.IsError)
			}
		})
	}
}

// TestContentEncodingZstdKnownGap pins the remaining transport gap: Node 24
// undici decodes Zstandard, Go cannot, so Go fails the body as "terminated"
// rather than returning compressed bytes as text. See known-gaps.md.
func TestContentEncodingZstdKnownGap(t *testing.T) {
	gaps := loadContentEncodingFixtures(t, "knownGaps")
	bodies := encodeFixtureBodies(t, gaps)
	server := serveContentEncodingFixtures(t, gaps, bodies)
	for index, testCase := range gaps {
		t.Run(testCase.Name, func(t *testing.T) {
			result := run(t, map[string]any{
				"url":    server.URL + "/" + strconv.Itoa(index),
				"format": "text",
			})
			if !result.IsError {
				t.Fatalf("go did not fail on undecodable zstd: %s", resultText(t, result))
			}
			want := "Unable to fetch " + server.URL + "/" + strconv.Itoa(index) + ": terminated"
			if got := resultText(t, result); got != want {
				t.Fatalf("text = %q, want %q", got, want)
			}
			if testCase.Text == want {
				t.Fatalf("fixture text equals the Go error; the gap may have closed")
			}
		})
	}
}
