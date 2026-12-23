//go:build parityblood

package webparity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// proxyDecisionEnv is the environment with every proxy variable removed, so
// each case starts from a known state (TestMain installs a proxy globally).
func proxyDecisionEnv() []string {
	blocked := map[string]bool{
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "ALL_PROXY": true,
		"REQUEST_METHOD": true,
	}
	out := []string{}
	for _, entry := range os.Environ() {
		name := entry
		if eq := strings.IndexByte(entry, '='); eq >= 0 {
			name = entry[:eq]
		}
		if blocked[strings.ToUpper(name)] {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func envEntries(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

// TestProxyDecisionHelper is re-executed as a child so each environment gets a
// fresh ProxyFromEnvironment cache. It prints one "DEC <decision>" line per URL.
func TestProxyDecisionHelper(t *testing.T) {
	if os.Getenv("WEB_PROXY_HELPER") != "1" {
		t.Skip("helper process only")
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 65536), 1<<20)
	for scanner.Scan() {
		raw := scanner.Text()
		decision := "parse-error"
		if parsed, err := url.Parse(raw); err == nil {
			proxy, proxyErr := http.ProxyFromEnvironment(&http.Request{URL: parsed})
			switch {
			case proxyErr != nil:
				decision = "error:cgi"
			case proxy == nil:
				decision = "none"
			default:
				decision = "proxy:" + proxy.String()
			}
		}
		fmt.Printf("DEC %s\n", decision)
	}
}

func goProxyDecisions(t *testing.T, env map[string]string, urls []string) []string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProxyDecisionHelper$")
	cmd.Env = append(proxyDecisionEnv(), envEntries(env)...)
	cmd.Env = append(cmd.Env, "WEB_PROXY_HELPER=1")
	cmd.Stdin = strings.NewReader(strings.Join(urls, "\n") + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("proxy helper: %v\n%s", err, stderr.String())
	}
	out := []string{}
	for _, line := range strings.Split(stdout.String(), "\n") {
		if strings.HasPrefix(line, "DEC ") {
			out = append(out, strings.TrimPrefix(line, "DEC "))
		}
	}
	if len(out) != len(urls) {
		t.Fatalf("proxy helper returned %d decisions, want %d; stderr=%s", len(out), len(urls), stderr.String())
	}
	return out
}

func bloodProxyDecisions(t *testing.T, env map[string]string, urls []string) []string {
	t.Helper()
	var input bytes.Buffer
	encoder := json.NewEncoder(&input)
	for _, raw := range urls {
		if err := encoder.Encode(map[string]any{"fn": "proxy_for_url", "args": map[string]any{"url": raw}}); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}
	childEnv := append(proxyDecisionEnv(), envEntries(env)...)
	raws := runProbeRawEnv(t, input.Bytes(), len(urls), childEnv)
	out := make([]string, len(raws))
	for i, raw := range raws {
		var reply struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatalf("decode reply %s: %v", string(raw), err)
		}
		if !reply.OK {
			t.Fatalf("probe failed: %s", reply.Error)
		}
		out[i] = reply.Value
	}
	return out
}

func checkProxyGroup(t *testing.T, env map[string]string, urls []string) {
	t.Helper()
	want := goProxyDecisions(t, env, urls)
	got := bloodProxyDecisions(t, env, urls)
	for i := range urls {
		if got[i] != want[i] {
			t.Fatalf("proxy for %q with env %v = %q, want %q", urls[i], env, got[i], want[i])
		}
	}
}

func TestProxyDecisionParity(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		urls []string
	}{
		{"https proxy", map[string]string{"HTTPS_PROXY": "http://proxy.local:8080"}, []string{"https://example.com/x"}},
		{"http proxy", map[string]string{"HTTP_PROXY": "http://proxy.local:8080"}, []string{"http://example.com/x", "https://example.com/x"}},
		{"cgi refuses http", map[string]string{"HTTP_PROXY": "http://proxy.local:8080", "REQUEST_METHOD": "GET"}, []string{"http://example.com/x", "https://example.com/x"}},
		{"no_proxy domain", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "example.com"}, []string{"https://example.com/x", "https://sub.example.com/x", "https://other.com/x"}},
		{"no_proxy leading dot", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": ".example.com"}, []string{"https://example.com/x", "https://sub.example.com/x"}},
		{"no_proxy star", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "*"}, []string{"https://example.com/x", "http://example.com/x"}},
		{"localhost exception", map[string]string{"HTTPS_PROXY": "http://p:1"}, []string{"https://localhost/x", "https://127.0.0.1:9/x", "https://[::1]:9/x", "https://LOCALHOST/x"}},
		{"no_proxy ip", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "127.0.0.1"}, []string{"https://127.0.0.1:9/x", "https://127.0.0.2:9/x"}},
		{"no_proxy cidr", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "10.0.0.0/8"}, []string{"https://10.1.2.3/x", "https://11.1.2.3/x"}},
		{"no_proxy ipv6 cidr", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "::1/128"}, []string{"https://[::1]:9/x", "https://[::2]:9/x"}},
		{"no_proxy port", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "example.com:443"}, []string{"https://example.com/x", "https://example.com:8443/x"}},
		{"no_proxy wildcard domain", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "*.example.com"}, []string{"https://example.com/x", "https://sub.example.com/x"}},
		{"proxy without scheme", map[string]string{"HTTPS_PROXY": "proxy.local:8080"}, []string{"https://example.com/x"}},
		{"lowercase variables", map[string]string{"https_proxy": "http://lower:2", "no_proxy": "example.com"}, []string{"https://example.com/x", "https://other.com/x"}},
		{"uppercase wins", map[string]string{"HTTPS_PROXY": "http://upper:1", "https_proxy": "http://lower:2"}, []string{"https://example.com/x"}},
		{"ipv6 no_proxy bracket", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "[::1]:9"}, []string{"https://[::1]:9/x", "https://[::1]:10/x"}},
		{"no proxy var", map[string]string{}, []string{"https://example.com/x"}},
		{"no_proxy unicode leading dot", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": ".示例.com"}, []string{"https://www.示例.com/x", "https://www.xn--fsq092h.com/x", "https://example.com/x"}},
		{"no_proxy punycode entry unicode host", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "xn--fsq092h.com"}, []string{"https://www.示例.com/x", "https://www.xn--fsq092h.com/x"}},
		{"no_proxy unicode entry punycode host", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "示例.com"}, []string{"https://www.xn--fsq092h.com/x", "https://www.示例.com/x"}},
		{"no_proxy uppercase unicode", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": ".BÜCHER.example"}, []string{"https://www.bücher.example/x", "https://www.xn--bcher-kva.example/x", "https://other.example/x"}},
		{"no_proxy punycode entry uppercase unicode host", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "xn--bcher-kva.example"}, []string{"https://www.BÜCHER.example/x", "https://www.xn--bcher-kva.example/x", "https://other.example/x"}},
		{"no_proxy unicode port", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "示例.com:443"}, []string{"https://www.示例.com/x", "https://www.示例.com:8443/x"}},
		{"no_proxy spaces and empty entries", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": " example.com , ,.foo.com "}, []string{"https://example.com/x", "https://foo.com/x", "https://sub.foo.com/x", "https://other.com/x"}},
		{"ipv6 zone host", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "example.com"}, []string{"https://[1000::%25.example.com]:123/x", "https://[1000::%25.other.com]:123/x"}},
		{"no_proxy wildcard unicode", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "*.示例.com"}, []string{"https://www.示例.com/x", "https://示例.com/x", "https://other.com/x"}},
		{"no_proxy unicode decomposed", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "xn--bcher-kva.example"}, []string{"https://www.bu\u0308cher.example/x", "https://www.bücher.example/x", "https://other.example/x"}},
		{"no_proxy fullwidth unicode", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "ＦＯＯ.example"}, []string{"https://www.foo.example/x", "https://www.ＦＯＯ.example/x"}},
		{"no_proxy multi-mark canonical order", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "xn--lsa752l.com"}, []string{"https://a\u0301\u0323.com/x", "https://a\u0323\u0301.com/x", "https://other.com/x"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			checkProxyGroup(t, test.env, test.urls)
		})
	}
}

func TestProxyDecisionRandomParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x9e0b))
	envs := []map[string]string{
		{"HTTPS_PROXY": "http://p:1"},
		{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "example.com,10.0.0.0/8"},
		{"HTTP_PROXY": "http://p:2", "HTTPS_PROXY": "http://p:3", "NO_PROXY": ".corp.example,192.168.0.0/16"},
		{"HTTP_PROXY": "http://p:2", "REQUEST_METHOD": "POST"},
		{"https_proxy": "http://lower:4", "no_proxy": "*"},
		{"HTTPS_PROXY": "proxy.local:8080", "NO_PROXY": "localhost,127.0.0.1,::1"},
		{"HTTPS_PROXY": "http://p:5", "NO_PROXY": "foo.com:443,bar.com:80"},
		{"HTTPS_PROXY": "http://p:6", "NO_PROXY": "*.wild.com,[2001:db8::]/32"},
	}
	hosts := []string{"example.com", "sub.example.com", "corp.example", "x.corp.example", "localhost", "127.0.0.1", "10.1.2.3", "192.168.4.5", "foo.com", "bar.com", "wild.com", "a.wild.com", "[2001:db8::1]", "[2001:db9::1]", "other.test"}
	schemes := []string{"http", "https", "ftp"}
	ports := []string{"", ":80", ":443", ":8080", ":9"}
	grouped := make([][]string, len(envs))
	for i := 0; i < 2000; i++ {
		envIndex := rng.Intn(len(envs))
		scheme := schemes[rng.Intn(len(schemes))]
		host := hosts[rng.Intn(len(hosts))]
		port := ports[rng.Intn(len(ports))]
		grouped[envIndex] = append(grouped[envIndex], scheme+"://"+host+port+"/path?q=1")
	}
	for i := range envs {
		if len(grouped[i]) == 0 {
			continue
		}
		checkProxyGroup(t, envs[i], grouped[i])
	}
}

// TestExplicitEmptyProxyOverridesEnv proves curl never applies its own proxy
// rules: the process environment names a dead proxy for a loopback URL (which
// Go's rules never proxy), and the fetch must still succeed.
func TestExplicitEmptyProxyOverridesEnv(t *testing.T) {
	server := newFetchServer(t)
	var input bytes.Buffer
	encoder := json.NewEncoder(&input)
	_ = encoder.Encode(map[string]any{
		"fn": "webfetch_handler",
		"args": map[string]any{
			"args": map[string]any{"url": server.URL + "/text", "redact_secrets": false},
			"env":  map[string]string{},
		},
	})
	childEnv := append(proxyDecisionEnv(),
		"HTTP_PROXY=http://127.0.0.1:9",
		"http_proxy=http://127.0.0.1:9",
		"HTTPS_PROXY=http://127.0.0.1:9",
		"https_proxy=http://127.0.0.1:9",
	)
	raws := runProbeRawEnv(t, input.Bytes(), 1, childEnv)
	var reply struct {
		OK     bool `json:"ok"`
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raws[0], &reply); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !reply.OK || reply.Result.IsError {
		t.Fatalf("reply = %s", string(raws[0]))
	}
	if reply.Result.Content[0].Text != "hello plain text" {
		t.Fatalf("text = %q", reply.Result.Content[0].Text)
	}
}
