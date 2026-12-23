//go:build parityblood

package webparity

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/tools/webfetch"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

const fixturePage = `<!DOCTYPE html><html><head><script>var x=1;</script><style>body{}</style></head><body><h1>Title</h1><p>Hello <a href="/x">link</a> world</p><p>Second paragraph.</p></body></html>`

const fixtureMeta = `<!DOCTYPE html><html><head><meta charset="utf-8"><link rel="stylesheet" href="/x.css"><title>Test</title></head><body><h1>Body Title</h1><p>Body text survives.</p><p>alpha<br>beta</p><hr><pre><code>code line 1
line 2</code></pre></body></html>`

var brotliHelloBR = []byte{0x8b, 0x03, 0x80, 0x68, 0x65, 0x6c, 0x6c, 0x6f, 0x20, 0x62, 0x72, 0x03}

var truncatedGzipHello = []byte{
	0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x03,
	0xcb, 0x48, 0xcd, 0xc9, 0xc9, 0x57, 0x28, 0x29, 0x2a, 0xcd,
	0x4b, 0x4e, 0x2c, 0x49, 0x4d, 0x51, 0x48, 0xaf, 0xca, 0x2c,
	0x50, 0x48, 0xca,
}

var malformedUTF8Cases = map[string][]byte{
	"empty":             nil,
	"bom":               {0xEF, 0xBB, 0xBF, 'A'},
	"valid multibyte":   []byte("héllo 💩"),
	"lone continuation": {0x80},
	"invalid lead":      {0xFF},
	"overlong":          {0xC0, 0xAF},
	"bad second byte":   {0xE0, 0x80},
	"truncated 4":       {0xF0, 0x9F, 0x92},
	"surrogate":         {0xED, 0xA0, 0x80},
	"mid-string":        {'a', 0x80, 'b'},
}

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

func newFetchServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/text", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("hello plain text"))
	})
	mux.HandleFunc("/html", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(fixturePage))
	})
	mux.HandleFunc("/meta", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(fixtureMeta))
	})
	mux.HandleFunc("/headers", func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("ua=" + request.Header.Get("User-Agent") +
			"\naccept=" + request.Header.Get("Accept") +
			"\nlang=" + request.Header.Get("Accept-Language") +
			"\nenc=" + request.Header.Get("Accept-Encoding") +
			"\nauth=" + request.Header.Get("Authorization") +
			"\ncustom=" + request.Header.Get("X-Custom")))
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write(body)
	})
	mux.HandleFunc("/echo-headers", func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("x-empty=[" + request.Header.Get("X-Empty") + "] custom=[" + request.Header.Get("X-Custom") + "] has-empty=" + strconv.FormatBool(len(request.Header.Values("X-Empty")) > 0)))
	})
	mux.HandleFunc("/folded", func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nX-Folded: first\r\n second\r\n\tthird\r\nContent-Length: 5\r\n\r\nhello"))
	})
	mux.HandleFunc("/secret", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("Authorization: Bearer zbcd1234efgh5678ijkl9012mnop3456"))
	})
	mux.HandleFunc("/img", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "image/png")
		_, _ = w.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	})
	mux.HandleFunc("/svg", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "image/svg+xml")
		_, _ = w.Write([]byte("<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>"))
	})
	mux.HandleFunc("/bin", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/octet-stream")
		_, _ = w.Write([]byte{0x00, 0x01, 0x02, 0x03})
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("x", 6*1024*1024)))
	})
	mux.HandleFunc("/long", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/html; charset=utf-8")
		var page strings.Builder
		page.WriteString("<html><body>")
		for i := 0; i < 200; i++ {
			page.WriteString("<p>" + strings.Repeat("word ", 20) + "</p>")
		}
		page.WriteString("</body></html>")
		_, _ = w.Write([]byte(page.String()))
	})
	mux.HandleFunc("/lists", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<ul><li>one</li><li>two</li></ul><ol><li>first</li><li>second</li></ol><blockquote>quoted</blockquote>"))
	})
	mux.HandleFunc("/prototype", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<constructor>Alpha</constructor><toString>Beta</toString><h2>Real</h2>"))
	})
	mux.HandleFunc("/challenge", func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "opencode" {
			w.Header().Set("cf-mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("challenge"))
			return
		}
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("honest bot"))
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(2 * time.Second)
		_, _ = w.Write([]byte("late"))
	})
	mux.HandleFunc("/chain", func(w http.ResponseWriter, request *http.Request) {
		n, _ := strconv.Atoi(request.URL.Query().Get("n"))
		if n > 0 {
			http.Redirect(w, request, "/chain?n="+strconv.Itoa(n-1), http.StatusFound)
			return
		}
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("chain end"))
	})
	mux.HandleFunc("/to-ftp", func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Location", "ftp://example.com/x")
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/to-creds", func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Location", "http://user:pass@"+request.Host+"/text")
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/to-cross-origin", func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Location", "http://example.test/x")
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/no-location", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/auth", func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte("auth: " + request.Header.Get("Authorization")))
	})
	mux.HandleFunc("/gzip", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "gzip")
		_, _ = w.Write(gzipBytes(t, []byte("hello gzip")))
	})
	mux.HandleFunc("/zlib", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "deflate")
		_, _ = w.Write(zlibBytes(t, []byte("hello zlib")))
	})
	mux.HandleFunc("/rawdeflate", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "deflate")
		_, _ = w.Write(rawDeflateBytes(t, []byte("hello raw")))
	})
	bigCompressed := bytes.Repeat([]byte("x"), 5*1024*1024+1024)
	mux.HandleFunc("/gzip-big", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "gzip")
		_, _ = w.Write(gzipBytes(t, bigCompressed))
	})
	mux.HandleFunc("/br", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "br")
		_, _ = w.Write(brotliHelloBR)
	})
	mux.HandleFunc("/gzip-lying-cl", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "gzip")
		w.Header().Set("content-length", strconv.Itoa(5*1024*1024+1))
		_, _ = w.Write(gzipBytes(t, []byte("hello gzip")))
	})
	mux.HandleFunc("/gzip-empty", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "gzip")
	})
	mux.HandleFunc("/gzip-onebyte", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "gzip")
		_, _ = w.Write([]byte{0x1F})
	})
	mux.HandleFunc("/gzip-corrupt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "gzip")
		_, _ = w.Write([]byte("not gzip at all"))
	})
	mux.HandleFunc("/gzip-truncated", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "gzip")
		_, _ = w.Write(truncatedGzipHello)
	})
	mux.HandleFunc("/gzip-checksum", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "gzip")
		body := gzipBytes(t, []byte("hello checksum gzip body"))
		body[len(body)-5] ^= 0xFF
		_, _ = w.Write(body)
	})
	mux.HandleFunc("/sized", func(w http.ResponseWriter, request *http.Request) {
		n, _ := strconv.Atoi(request.URL.Query().Get("bytes"))
		if request.URL.Query().Get("type") == "html" {
			w.Header().Set("content-type", "text/html; charset=utf-8")
			chunk := "<p>word <a href=\"/x\">link</a> &amp; more</p>"
			page := strings.Repeat(chunk, n/len(chunk)+2)
			_, _ = w.Write([]byte(page[:n]))
			return
		}
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("x", n)))
	})
	mux.HandleFunc("/utf8", func(w http.ResponseWriter, request *http.Request) {
		data, ok := malformedUTF8Cases[request.URL.Query().Get("case")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("content-type", "text/plain")
		_, _ = w.Write(data)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("not found"))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func webfetchGo(t *testing.T, url string, args map[string]any) (string, bool) {
	t.Helper()
	full := map[string]any{"url": url}
	for key, value := range args {
		full[key] = value
	}
	if _, ok := full["redact_secrets"]; !ok {
		full["redact_secrets"] = false
	}
	result, err := webfetch.Tool.Handler(callCtx(map[string]string{}), full)
	if err != nil {
		t.Fatalf("webfetch handler: %v", err)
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

func TestWebfetchHandlerParity(t *testing.T) {
	server := newFetchServer(t)
	base := server.URL
	cases := []struct {
		name string
		url  string
		args map[string]any
	}{
		{"text", base + "/text", nil},
		{"headers", base + "/headers", nil},
		{"html-markdown", base + "/html", nil},
		{"html-text", base + "/html", map[string]any{"format": "text"}},
		{"html-raw", base + "/html", map[string]any{"format": "html"}},
		{"meta-markdown", base + "/meta", nil},
		{"meta-text", base + "/meta", map[string]any{"format": "text"}},
		{"lists", base + "/lists", nil},
		{"prototype", base + "/prototype", nil},
		{"image", base + "/img", nil},
		{"binary", base + "/bin", nil},
		{"svg-text", base + "/svg", map[string]any{"format": "text"}},
		{"big", base + "/big", nil},
		{"notfound", base + "/nonexistent", nil},
		{"chain-3", base + "/chain?n=3", nil},
		{"chain-11", base + "/chain?n=11", nil},
		{"gzip", base + "/gzip", nil},
		{"zlib", base + "/zlib", nil},
		{"rawdeflate", base + "/rawdeflate", nil},
		{"gzip-big", base + "/gzip-big", nil},
		{"br", base + "/br", nil},
		{"gzip-lying-cl", base + "/gzip-lying-cl", nil},
		{"gzip-empty", base + "/gzip-empty", nil},
		{"gzip-onebyte", base + "/gzip-onebyte", nil},
		{"gzip-corrupt", base + "/gzip-corrupt", nil},
		{"gzip-truncated", base + "/gzip-truncated", nil},
		{"gzip-checksum", base + "/gzip-checksum", nil},
		{"utf8-bom", base + "/utf8?case=bom", nil},
		{"utf8-valid", base + "/utf8?case=valid%20multibyte", nil},
		{"utf8-lone", base + "/utf8?case=lone%20continuation", nil},
		{"utf8-overlong", base + "/utf8?case=overlong", nil},
		{"utf8-surrogate", base + "/utf8?case=surrogate", nil},
		{"utf8-truncated", base + "/utf8?case=truncated%204", nil},
		{"challenge", base + "/challenge", nil},
		{"slow-timeout", base + "/slow", map[string]any{"timeout": 1}},
		{"to-ftp", base + "/to-ftp", nil},
		{"to-creds", base + "/to-creds", nil},
		{"no-location", base + "/no-location", nil},
		{"empty-userinfo", strings.Replace(base, "http://", "http://@", 1) + "/auth", nil},
		{"invalid-url", "http://", nil},
		{"not-a-url", "not a url", nil},
		{"ftp", "ftp://example.com/x", nil},
		{"credentials", "http://user:pass@example.com/x", nil},
		{"closed-port", "http://127.0.0.1:1/x", nil},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			wantText, wantError := webfetchGo(t, test.url, test.args)
			probeArgs := map[string]any{"args": map[string]any{"url": test.url, "redact_secrets": false}}
			if test.args != nil {
				for key, value := range test.args {
					probeArgs["args"].(map[string]any)[key] = value
				}
			}
			probeArgs["env"] = map[string]string{}
			gotText, gotError := probeToolResult(t, "webfetch_handler", probeArgs)
			if gotError != wantError {
				t.Fatalf("isError = %v, want %v: %q", gotError, wantError, gotText)
			}
			if gotText != wantText {
				t.Fatalf("text = %q, want %q", gotText, wantText)
			}
		})
	}
}

func TestWebfetchRedactionParity(t *testing.T) {
	server := newFetchServer(t)
	url := server.URL + "/secret"
	result, err := webfetch.Tool.Handler(callCtx(map[string]string{}), map[string]any{"url": url})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	want := result.Content[0].(types.TextContent).Text
	got, _ := probeToolResult(t, "webfetch_handler", map[string]any{
		"args": map[string]any{"url": url},
		"env":  map[string]string{},
	})
	if got != want {
		t.Fatalf("redacted text = %q, want %q", got, want)
	}
	if strings.Contains(got, "zbcd1234efgh5678ijkl9012mnop3456") {
		t.Fatalf("secret leaked: %q", got)
	}
}

func TestCurlConfigEdgeCases(t *testing.T) {
	server := newFetchServer(t)

	bodies := []string{
		"@/etc/passwd",
		"@not-a-file",
		"<html>",
		"line1\nline2",
		`quoted "value" and \ backslash`,
		"\x01\x02 control",
	}
	for i, body := range bodies {
		request, err := http.NewRequest(http.MethodPost, server.URL+"/echo", strings.NewReader(body))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		request.Header.Set("Content-Type", "text/plain")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatalf("post: %v", err)
		}
		want, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()

		reply := probeValue[map[string]any](t, "http_fetch", map[string]any{
			"url":     server.URL + "/echo",
			"method":  "POST",
			"body":    body,
			"headers": map[string]string{"Content-Type": "text/plain"},
			"timeout": 5,
			"env":     map[string]string{},
		})
		if errText, ok := reply["error"].(string); ok {
			t.Fatalf("case %d: probe error %q", i, errText)
		}
		var echoed []byte
		hexText, _ := reply["body_hex"].(string)
		for j := 0; j+1 < len(hexText); j += 2 {
			var b byte
			_, _ = fmt.Sscanf(hexText[j:j+2], "%02x", &b)
			echoed = append(echoed, b)
		}
		if string(echoed) != string(want) {
			t.Fatalf("case %d body: blood %q, go %q", i, string(echoed), string(want))
		}
	}

	request, err := http.NewRequest(http.MethodGet, server.URL+"/echo-headers", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	request.Header.Set("X-Empty", "")
	request.Header.Set("X-Custom", "yes")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	want, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()

	reply := probeValue[map[string]any](t, "http_fetch", map[string]any{
		"url":     server.URL + "/echo-headers",
		"headers": map[string]string{"X-Empty": "", "X-Custom": "yes"},
		"timeout": 5,
		"env":     map[string]string{},
	})
	if errText, ok := reply["error"].(string); ok {
		t.Fatalf("headers probe error %q", errText)
	}
	hexText, _ := reply["body_hex"].(string)
	var got []byte
	for j := 0; j+1 < len(hexText); j += 2 {
		var b byte
		_, _ = fmt.Sscanf(hexText[j:j+2], "%02x", &b)
		got = append(got, b)
	}
	if string(got) != string(want) {
		t.Fatalf("header echo: blood %q, go %q", string(got), string(want))
	}
}

func TestFoldedHeaderParity(t *testing.T) {
	server := newFetchServer(t)
	response, err := http.Get(server.URL + "/folded")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	want := response.Header.Get("X-Folded")
	_ = response.Body.Close()
	if want != "first second third" {
		t.Fatalf("go folded header = %q", want)
	}
	reply := probeValue[map[string]any](t, "http_fetch", map[string]any{
		"url":     server.URL + "/folded",
		"timeout": 5,
		"env":     map[string]string{},
	})
	if errText, ok := reply["error"].(string); ok {
		t.Fatalf("probe error %q", errText)
	}
	rawHeaders, _ := reply["headers"].([]any)
	got := ""
	for _, entry := range rawHeaders {
		pair, _ := entry.([]any)
		if len(pair) == 2 && pair[0] == "x-folded" {
			got, _ = pair[1].(string)
		}
	}
	if got != want {
		t.Fatalf("folded header: blood %q, go %q", got, want)
	}
}
