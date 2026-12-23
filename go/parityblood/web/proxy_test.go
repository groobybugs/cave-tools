//go:build parityblood

package webparity

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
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
	"sync"
	"time"
)

type recordedRequest struct {
	Method  string
	Host    string
	Path    string
	Headers map[string]string
	Body    string
}

type proxyResponse struct {
	Status          int
	ContentType     string
	Body            []byte
	ContentEncoding string
	ExtraHeaders    map[string]string
	Delay           time.Duration
}

// webProxy serves CONNECT plus one TLS HTTP request, so both the Go reference
// (via HTTPS_PROXY/SSL_CERT_FILE) and the Blood probe (via curl) reach the
// fixed https endpoints. It records what each implementation sent.
type webProxy struct {
	URL        string
	CAFile     string
	serverCert tls.Certificate
	server     *httptest.Server

	mu       sync.Mutex
	response proxyResponse
	queue    []proxyResponse
	records  []recordedRequest
}

func generateTestCA() (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("CA key: %w", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "cave-web-parity-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("create CA certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse CA certificate: %w", err)
	}
	return cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

func generateTestServerCert(ca *x509.Certificate, caKey *ecdsa.PrivateKey) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("server key: %w", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "cave-web-parity-server"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"mcp.exa.ai", "search.parallel.ai", "sub.search.parallel.ai", "example.test"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("create server certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func newWebProxy(dir string) (*webProxy, error) {
	ca, caKey, caPEM, err := generateTestCA()
	if err != nil {
		return nil, err
	}
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		return nil, fmt.Errorf("write CA: %w", err)
	}
	serverCert, err := generateTestServerCert(ca, caKey)
	if err != nil {
		return nil, err
	}
	proxy := &webProxy{
		CAFile:     caFile,
		serverCert: serverCert,
		response:   proxyResponse{Status: 200},
	}
	proxy.server = httptest.NewServer(http.HandlerFunc(proxy.serve))
	proxy.URL = proxy.server.URL
	return proxy, nil
}

func (p *webProxy) env() map[string]string {
	return map[string]string{
		"HTTPS_PROXY":    p.URL,
		"https_proxy":    p.URL,
		"NO_PROXY":       "127.0.0.1,localhost",
		"no_proxy":       "127.0.0.1,localhost",
		"SSL_CERT_FILE":  p.CAFile,
		"CURL_CA_BUNDLE": p.CAFile,
	}
}

func (p *webProxy) setResponse(response proxyResponse) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.response = response
	p.queue = nil
}

func (p *webProxy) setQueue(responses []proxyResponse) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = responses
}

func (p *webProxy) resetRecords() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.records = nil
}

func (p *webProxy) takeRecords() []recordedRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.records
	p.records = nil
	return out
}

func (p *webProxy) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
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
	tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{p.serverCert}})
	if err := tlsConn.Handshake(); err != nil {
		return
	}
	defer func() { _ = tlsConn.Close() }()
	reader := bufio.NewReader(tlsConn)
	request, err := http.ReadRequest(reader)
	if err != nil {
		return
	}
	body, _ := io.ReadAll(request.Body)
	headers := map[string]string{}
	for _, name := range []string{"Authorization", "Accept", "Content-Type", "Accept-Encoding", "User-Agent", "Referer"} {
		headers[strings.ToLower(name)] = request.Header.Get(name)
	}
	record := recordedRequest{
		Method:  request.Method,
		Host:    request.Host,
		Path:    request.URL.RequestURI(),
		Headers: headers,
		Body:    string(body),
	}
	p.mu.Lock()
	p.records = append(p.records, record)
	spec := p.response
	if len(p.queue) > 0 {
		spec = p.queue[0]
		p.queue = p.queue[1:]
	}
	p.mu.Unlock()

	if spec.Delay > 0 {
		time.Sleep(spec.Delay)
	}
	status := spec.Status
	if status == 0 {
		status = 200
	}
	contentType := spec.ContentType
	if contentType == "" {
		contentType = "application/json"
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "HTTP/1.1 %d %s\r\n", status, http.StatusText(status))
	fmt.Fprintf(&builder, "Content-Type: %s\r\n", contentType)
	fmt.Fprintf(&builder, "Content-Length: %d\r\n", len(spec.Body))
	if spec.ContentEncoding != "" {
		fmt.Fprintf(&builder, "Content-Encoding: %s\r\n", spec.ContentEncoding)
	}
	for name, value := range spec.ExtraHeaders {
		fmt.Fprintf(&builder, "%s: %s\r\n", name, value)
	}
	builder.WriteString("Connection: close\r\n\r\n")
	_, _ = io.WriteString(tlsConn, builder.String())
	_, _ = tlsConn.Write(spec.Body)
}
