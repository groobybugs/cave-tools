//go:build parityblood

// Local web fixtures: httptest servers for webfetch and a local CONNECT/TLS
// proxy for the fixed HTTPS websearch endpoints. Both implementations receive
// the same CA via SSL_CERT_FILE/CURL_CA_BUNDLE and the same proxy env.
package e2e

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// webFixture owns the local HTTP server, HTTPS CONNECT proxy and CA file.
type webFixture struct {
	textURL     string
	htmlURL     string
	jsonURL     string
	redirectURL string
	notFoundURL string
	secretURL   string
	binaryURL   string
	gzipURL     string
	httpsURL    string
	caFile      string
	proxyURL    string
	cleanup     func()
}

// newWebFixture creates the local servers and a CA trusted by both
// implementations.
func newWebFixture(t *testing.T) *webFixture {
	t.Helper()
	caCert, caKey, caPEM := generateCA(t)
	serverCert := generateServerCert(t, caCert, caKey)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/text", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = io.WriteString(w, "plain body\n")
	})
	mux.HandleFunc("/html", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>T</title><script>bad()</script><style>.x{}</style></head><body><h1>Title</h1><p>Hello &amp; <a href="https://example.com/x">link</a></p><ul><li>one</li><li>two</li></ul><hr><blockquote>quote</blockquote></body></html>`)
	})
	mux.HandleFunc("/json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"n":1}`)
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/text", http.StatusFound)
	})
	mux.HandleFunc("/notfound", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "nope")
	})
	mux.HandleFunc("/secret", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		_, _ = io.WriteString(w, "token=ghp_abcdefghijklmnopqrstuvwxyz0123456789 and ghp_zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz\n")
	})
	mux.HandleFunc("/binary", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/octet-stream")
		_, _ = w.Write([]byte{0, 1, 2, 3, 0xff})
	})
	mux.HandleFunc("/gzip", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/plain")
		w.Header().Set("content-encoding", "gzip")
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write([]byte("hello gzip\n"))
		_ = zw.Close()
		_, _ = w.Write(buf.Bytes())
	})
	server := httptest.NewServer(mux)

	// Local proxy server handling CONNECT then a single TLS HTTP request.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			// For direct HTTP proxy requests (not used by these cases) serve
			// the target path with a small deterministic body.
			w.Header().Set("content-type", "text/plain")
			_, _ = io.WriteString(w, "proxied\n")
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
			return
		}
		tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{serverCert}})
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		defer func() { _ = tlsConn.Close() }()
		req, err := http.ReadRequest(bufio.NewReader(tlsConn))
		if err != nil {
			return
		}
		host := strings.ToLower(req.Host)
		if colon := strings.LastIndex(host, ":"); colon >= 0 {
			host = host[:colon]
		}
		body := ""
		contentType := "text/plain"
		switch {
		case host == "mcp.exa.ai" || host == "search.parallel.ai":
			contentType = "application/json"
			if host == "search.parallel.ai" && strings.Contains(req.URL.Path, "mcp") {
				payload := websearchPayload("parallel local result token=ghp_abcdefghijklmnopqrstuvwxyz0123456789")
				body = "event: message\ndata: " + payload + "\n\n"
				contentType = "text/event-stream"
			} else {
				body = websearchPayload("exa local result token=ghp_abcdefghijklmnopqrstuvwxyz0123456789")
			}
		case host == "example.test":
			body = "secure hello\n"
		default:
			body = "unknown host\n"
		}
		response := fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", contentType, len(body), body)
		_, _ = io.WriteString(tlsConn, response)
	}))
	proxyAddr := proxy.Listener.Addr().String()

	wf := &webFixture{
		textURL:     server.URL + "/text",
		htmlURL:     server.URL + "/html",
		jsonURL:     server.URL + "/json",
		redirectURL: server.URL + "/redirect",
		notFoundURL: server.URL + "/notfound",
		secretURL:   server.URL + "/secret",
		binaryURL:   server.URL + "/binary",
		gzipURL:     server.URL + "/gzip",
		httpsURL:    "https://example.test/secure",
		caFile:      caFile,
		proxyURL:    "http://" + proxyAddr,
	}
	wf.cleanup = func() {
		server.Close()
		proxy.Close()
	}
	t.Cleanup(wf.cleanup)
	return wf
}

// websearchPayload renders a JSON-RPC tools/call result with one text block.
func websearchPayload(text string) string {
	payload, _ := json.Marshal(map[string]any{
		"result": map[string]any{
			"content": []any{map[string]any{"type": "text", "text": text}},
		},
	})
	return string(payload)
}

// env returns the proxy and CA environment shared by both binaries.
func (w *webFixture) env() map[string]string {
	return map[string]string{
		"HTTPS_PROXY":           w.proxyURL,
		"https_proxy":           w.proxyURL,
		"NO_PROXY":              "127.0.0.1,localhost",
		"no_proxy":              "127.0.0.1,localhost",
		"SSL_CERT_FILE":         w.caFile,
		"CURL_CA_BUNDLE":        w.caFile,
		"CAVE_TOOLS_ENABLE_EXA": "1",
	}
}

func generateCA(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("CA key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "cave-e2e-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return cert, key, pemBytes
}

func generateServerCert(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("server key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "cave-e2e-test-server"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"mcp.exa.ai", "search.parallel.ai", "example.test"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create server certificate: %v", err)
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  key,
	}
}

// TestCLIWebTools runs webfetch and websearch CLI commands against the local
// httptest servers and compare bytes.
func TestCLIWebTools(t *testing.T) {
	web := newWebFixture(t)
	cases := []cliCase{
		{name: "webfetch.text", steps: []cliStep{{args: []string{"webfetch", web.textURL}, env: web.env()}}},
		{name: "webfetch.html-markdown", steps: []cliStep{{args: []string{"webfetch", web.htmlURL, "--format", "markdown"}, env: web.env()}}},
		{name: "webfetch.html-raw", steps: []cliStep{{args: []string{"webfetch", web.htmlURL, "--format", "html"}, env: web.env()}}},
		{name: "webfetch.json", steps: []cliStep{{args: []string{"webfetch", web.jsonURL}, env: web.env()}}},
		{name: "webfetch.redirect", steps: []cliStep{{args: []string{"webfetch", web.redirectURL}, env: web.env()}}},
		{name: "webfetch.notfound", steps: []cliStep{{args: []string{"webfetch", web.notFoundURL}, env: web.env()}}},
		{name: "webfetch.secret-redacted", steps: []cliStep{{args: []string{"webfetch", web.secretURL}, env: web.env()}}},
		{name: "webfetch.secret-raw", steps: []cliStep{{args: []string{"webfetch", web.secretURL, "--redact_secrets=false"}, env: web.env()}}},
		{name: "webfetch.binary", steps: []cliStep{{args: []string{"webfetch", web.binaryURL}, env: web.env()}}},
		{name: "webfetch.gzip", steps: []cliStep{{args: []string{"webfetch", web.gzipURL}, env: web.env()}}},
		{name: "webfetch.https-proxy", steps: []cliStep{{args: []string{"webfetch", web.httpsURL}, env: web.env()}}},
		{name: "webfetch.timeout", steps: []cliStep{{args: []string{"webfetch", web.textURL, "--timeout", "0"}, env: web.env()}}},
		{name: "websearch.exa", steps: []cliStep{{args: []string{"websearch", "cave parity", "--provider", "exa", "--numResults", "2"}, env: web.env()}}},
		{name: "websearch.exa-redact-off", steps: []cliStep{{args: []string{"websearch", "cave parity", "--provider", "exa", "--redact_secrets=false"}, env: web.env()}}},
		{name: "websearch.exa-context", steps: []cliStep{{args: []string{"websearch", "cave parity", "--provider", "exa", "--contextMaxCharacters", "250", "--livecrawl", "preferred", "--type", "deep"}, env: web.env()}}},
		{name: "websearch.parallel", steps: []cliStep{{args: []string{"websearch", "cave parity", "--provider", "parallel", "--numResults", "3", "--timeout", "5"}, env: web.env()}}},
		{name: "websearch.tool-command", steps: []cliStep{{args: []string{"tool", "websearch", "cave parity", "--provider", "exa"}, env: web.env()}}},
		{name: "webfetch.tool-command", steps: []cliStep{{args: []string{"tool", "webfetch", web.textURL}, env: web.env()}}},
	}
	for _, testCase := range cases {
		testCase := testCase
		runCase(t, groupPrefix("web", testCase.name), func(t *testing.T) {
			runCLICase(t, testCase)
		})
	}
}

// TestWebSearchCLIRequiresQuery covers the validation path with local env.
func TestWebSearchCLIRequiresQuery(t *testing.T) {
	web := newWebFixture(t)
	runCase(t, "web/websearch.required-query", func(t *testing.T) {
		runCLICase(t, cliCase{
			name:  "websearch-empty",
			steps: []cliStep{{args: []string{"websearch", "   "}, env: web.env()}},
		})
	})
}
