//go:build parityblood

package dispatchparity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	hRepoRoot   string
	hRoot       string
	hBridgeBin  string
	hBloodBin   string
	hBridgeDir  string
	hLocalBase  string
	hCurlBinDir string
	hBasePath   string
	hLocalReqs  *localReqLog
)

type localReqLog struct {
	mu     sync.Mutex
	paths  []string
	method []string
}

func findBloodTool() (string, error) {
	if v := os.Getenv("BLOOD_BIN"); v != "" {
		if _, err := os.Stat(v); err != nil {
			return "", err
		}
		return v, nil
	}
	if p, err := exec.LookPath("blood"); err == nil {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	cand := filepath.Join(home, ".local", "blood", "blood")
	if _, err := os.Stat(cand); err != nil {
		return "", fmt.Errorf("blood not found at %s", cand)
	}
	return cand, nil
}

func copyDirTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			return os.MkdirAll(target, 0o755)
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			return os.WriteFile(target, data, 0o644)
		}
		return nil
	})
}

func cleanBuildEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "CAVE_TOOLS_DAEMON=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "CAVE_TOOLS_DAEMON=0")
}

func runCmdTimeout(cmd *exec.Cmd, timeout time.Duration) ([]byte, error) {
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		return buf.Bytes(), err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return buf.Bytes(), err
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		return buf.Bytes(), fmt.Errorf("command timed out after %s", timeout)
	}
}

// localWebHandler serves deterministic MCP websearch and webfetch fixtures over
// loopback HTTP only. Every request is logged so tests can assert locality.
func localWebHandler(srvURL *string, log *localReqLog) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		log.mu.Lock()
		log.paths = append(log.paths, r.URL.String())
		log.method = append(log.method, r.Method)
		log.mu.Unlock()

		// MCP JSON-RPC body detection for websearch
		if r.Method == http.MethodPost {
			var rpc struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				} `json:"params"`
			}
			if err := json.Unmarshal(body, &rpc); err == nil && rpc.Method == "tools/call" {
				var am map[string]any
				_ = json.Unmarshal(rpc.Params.Arguments, &am)
				q, _ := am["query"].(string)
				if strings.Contains(q, "http404") {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":"local 404 fixture"}`))
					return
				}
				if strings.Contains(q, "http500") {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"error":"local 500 fixture"}`))
					return
				}
				if strings.Contains(q, "notjson") {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte("not json response"))
					return
				}
				text := "Search result for " + q + "\nline two: <b>bold</b> & café emoji 😀\nthird line with spaces   \n"
				if strings.Contains(q, "lines130") {
					text = ""
					for i := 1; i <= 130; i++ {
						text += fmt.Sprintf("result line %03d short\n", i)
					}
				}
				if strings.Contains(q, "long") {
					for i := 0; i < 90; i++ {
						text += fmt.Sprintf("extra result line %02d repeated content content content\n", i)
					}
				}
				if strings.Contains(q, "emptytext") {
					text = ""
				}
				id := rpc.ID
				if len(id) == 0 {
					id = json.RawMessage(`1`)
				}
				payload, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      json.RawMessage(id),
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": text}},
					},
				})
				if rpc.Params.Name == "web_search_exa" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write(payload)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("event: message\ndata: " + string(payload) + "\n\n"))
				return
			}
		}

		switch r.URL.Path {
		case "/text":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("hello é 世界 😀\r\nsecond line\nthird <tag> & end\n"))
		case "/html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>Título &amp; Title</title><style>p{color:red}</style></head><body><h1>Header</h1><p>Hello <b>world</b> — café 😀 &amp; tea</p><ul><li>one</li><li>two</li></ul><a href="/text">link</a><script>var x=1;</script></body></html>`))
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"n":3,"s":"é😀","list":[1,2,3]}`))
		case "/md":
			w.Header().Set("Content-Type", "text/markdown")
			_, _ = w.Write([]byte("# Title\n\n- one\n- two\n\n`code`\n"))
		case "/redir":
			w.Header().Set("Location", "/text")
			w.WriteHeader(http.StatusFound)
		case "/404":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("missing page"))
		case "/binary":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{0x00, 0x01, 0x02, 0xff})
		case "/badutf8":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte{0x68, 0x69, 0xff, 0xfe, 0x0a})
		case "/lines130":
			w.Header().Set("Content-Type", "text/plain")
			var sb strings.Builder
			for i := 1; i <= 130; i++ {
				sb.WriteString(fmt.Sprintf("result line %03d short\n", i))
			}
			_, _ = w.Write([]byte(sb.String()))
		case "/big":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Repeat("big local page line with content\n", 4000)))
		default:
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("default local body\n"))
		}
	})
}

func writeFakeCurl(dir, localBase string) error {
	curlTmp := filepath.Join(dir, "tmp")
	if err := os.MkdirAll(curlTmp, 0o755); err != nil {
		return err
	}
	script := fmt.Sprintf(`#!/bin/sh
cfg=$(/usr/bin/mktemp %s/cfg.XXXXXX)
/usr/bin/sed -e 's|https://mcp\.exa\.ai|%s|g' -e 's|https://search\.parallel\.ai|%s|g' > "$cfg"
if /usr/bin/grep -i 'url' "$cfg" | /usr/bin/grep -v 'http://127.0.0.1:' >/dev/null; then
    rm -f "$cfg"
    echo "fake curl blocked non-local url" >&2
    exit 97
fi
/usr/bin/curl "$@" < "$cfg"
rc=$?
rm -f "$cfg"
exit $rc
`, curlTmp, localBase, localBase)
	return os.WriteFile(filepath.Join(dir, "curl"), []byte(script), 0o755)
}

func TestMain(m *testing.M) {
	code := runMain(m)
	os.Exit(code)
}

func runMain(m *testing.M) int {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "getwd:", err)
		return 1
	}
	hRepoRoot, err = filepath.Abs(filepath.Join(wd, "..", "..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "repoRoot:", err)
		return 1
	}
	hBasePath = "/usr/bin:/bin:/home/jlopez/.local/bin"

	bloodTool, err := findBloodTool()
	if err != nil {
		fmt.Fprintln(os.Stderr, "find blood:", err)
		return 1
	}

	root, err := os.MkdirTemp("", "dispatch-parity-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdirtemp:", err)
		return 1
	}
	hRoot = root
	defer os.RemoveAll(root)

	modCopy := filepath.Join(root, "repo", "go")
	if err := copyDirTree(filepath.Join(hRepoRoot, "go"), modCopy); err != nil {
		fmt.Fprintln(os.Stderr, "copy go module:", err)
		return 1
	}
	if pkgJSON, err := os.ReadFile(filepath.Join(hRepoRoot, "package.json")); err == nil {
		_ = os.WriteFile(filepath.Join(root, "repo", "package.json"), pkgJSON, 0o644)
	}
	bridgeSrc, err := os.ReadFile("bridge_helper.go.txt")
	if err != nil {
		fmt.Fprintln(os.Stderr, "read bridge_helper.go.txt:", err)
		return 1
	}
	bridgeTestPath := filepath.Join(modCopy, "internal", "server", "zz_dispatch_parityblood_test.go")
	if err := os.WriteFile(bridgeTestPath, bridgeSrc, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write bridge test file:", err)
		return 1
	}
	// Temp-only non-test export in temp copy of compression so bridge can join
	// Go's background persistWG goroutines deterministically before reading DB rows.
	compExport := `//go:build parityblood

package compression

func ParityBloodWaitPersist() {
	persistWG.Wait()
}
`
	if err := os.WriteFile(filepath.Join(modCopy, "internal", "compression", "zz_parityblood_export.go"), []byte(compExport), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write compression export:", err)
		return 1
	}

	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir bin:", err)
		return 1
	}
	hBloodBin = filepath.Join(binDir, "dispatch-probe")
	{
		cmd := exec.Command(bloodTool, "build", "probes/dispatch.blood", "-o", hBloodBin)
		cmd.Dir = filepath.Join(hRepoRoot, "blood", "cave")
		cmd.Env = cleanBuildEnv()
		out, err := runCmdTimeout(cmd, 8*time.Minute)
		if err != nil {
			fmt.Fprintf(os.Stderr, "blood build probe failed: %v\n%s\n", err, out)
			return 1
		}
	}

	hBridgeBin = filepath.Join(binDir, "server-bridge.test")
	{
		goTool, err := exec.LookPath("go")
		if err != nil {
			goTool = filepath.Join(os.Getenv("GOROOT"), "bin", "go")
		}
		cmd := exec.Command(goTool, "test", "-c", "-tags", "parityblood", "-o", hBridgeBin, "./internal/server")
		cmd.Dir = modCopy
		cmd.Env = cleanBuildEnv()
		out, err := runCmdTimeout(cmd, 8*time.Minute)
		if err != nil {
			fmt.Fprintf(os.Stderr, "go test -c bridge failed: %v\n%s\n", err, out)
			return 1
		}
	}
	hBridgeDir = modCopy // process cwd set per pair by caller

	hLocalReqs = &localReqLog{}
	srvURL := ""
	srv := httptest.NewServer(localWebHandler(&srvURL, hLocalReqs))
	defer srv.Close()
	srvURL = srv.URL
	hLocalBase = srv.URL

	hCurlBinDir = filepath.Join(root, "curlbin")
	if err := writeFakeCurl(hCurlBinDir, srv.URL); err != nil {
		fmt.Fprintln(os.Stderr, "write fake curl:", err)
		return 1
	}

	return m.Run()
}

// sideEnv holds per-side sandbox directories and normalized path replacements.
type sideEnv struct {
	root      string
	home      string
	data      string
	claude    string
	cache     string
	config    string
	tmp       string
	cwd       string
	path      string
	dataDir   string // effective process CAVE_TOOLS_DATA_DIR (from bridge_info for Go)
	claudeDir string // effective process CLAUDE_CONFIG_DIR (from bridge_info for Go)
	homeDir   string // effective process HOME
}

func makeSideEnv(base, label string) *sideEnv {
	r := filepath.Join(base, label)
	s := &sideEnv{
		root:   r,
		home:   filepath.Join(r, "home"),
		data:   filepath.Join(r, "data"),
		claude: filepath.Join(r, "claude"),
		cache:  filepath.Join(r, "cache"),
		config: filepath.Join(r, "config"),
		tmp:    filepath.Join(r, "tmp"),
		cwd:    filepath.Join(r, "cwd"),
		path:   "",
	}
	for _, d := range []string{s.home, s.data, s.claude, s.cache, s.config, s.tmp, s.cwd} {
		_ = os.MkdirAll(d, 0o700)
	}
	return s
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type procClient struct {
	label   string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	lines   chan string
	doneCh  chan error
	stderr  *lockedBuf
	mu      sync.Mutex
	startEn []string
}

func startProcClient(label, bin string, args []string, dir string, env []string) (*procClient, error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr := &lockedBuf{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	c := &procClient{
		label:   label,
		cmd:     cmd,
		stdin:   stdin,
		lines:   make(chan string, 128),
		doneCh:  make(chan error, 1),
		stderr:  stderr,
		startEn: env,
	}
	go func() {
		r := bufio.NewReaderSize(stdout, 256*1024)
		for {
			line, err := r.ReadString('\n')
			if len(line) > 0 {
				trimmed := strings.TrimRight(line, "\r\n")
				if strings.HasPrefix(trimmed, "@@") {
					c.lines <- strings.TrimPrefix(trimmed, "@@")
				}
			}
			if err != nil {
				close(c.lines)
				return
			}
		}
	}()
	go func() { c.doneCh <- cmd.Wait() }()
	return c, nil
}

func (c *procClient) close() {
	_ = c.stdin.Close()
	select {
	case <-c.doneCh:
	case <-time.After(5 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.doneCh
	}
}

func (c *procClient) call(fn string, args map[string]any) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	payload, err := json.Marshal(map[string]any{"fn": fn, "args": args})
	if err != nil {
		return "", err
	}
	payload = append(payload, '\n')
	if _, err := c.stdin.Write(payload); err != nil {
		return "", fmt.Errorf("%s write: %w (stderr=%s)", c.label, err, c.stderr.String())
	}
	deadline := time.After(120 * time.Second)
	for {
		select {
		case line, ok := <-c.lines:
			if !ok {
				select {
				case werr := <-c.doneCh:
					return "", fmt.Errorf("%s exited early: %v stderr=%s", c.label, werr, c.stderr.String())
				default:
					return "", fmt.Errorf("%s stdout closed stderr=%s", c.label, c.stderr.String())
				}
			}
			return line, nil
		case <-deadline:
			return "", fmt.Errorf("%s timed out waiting for response stderr=%s", c.label, c.stderr.String())
		}
	}
}

// pair is one fresh Go bridge process + one fresh Blood probe process sharing
// an identical working directory cwd, each with its own temp HOME/data/claude dirs.
type pair struct {
	t           *testing.T
	goP         *procClient
	bloodP      *procClient
	goEnv       *sideEnv
	bloodEnv    *sideEnv
	rawEqual    int
	normEqual   int
	compared    int
	sharedCWD   string
	processBase map[string]string // common env vars before per-side dirs
}

func baseSandboxProcessEnv(s *sideEnv) map[string]string {
	return map[string]string{
		"PATH":              s.path,
		"TMPDIR":            s.tmp,
		"LANG":              "C.UTF-8",
		"LC_ALL":            "C.UTF-8",
		"CAVE_TOOLS_DAEMON": "0",
	}
}

func newPair(t *testing.T, sharedCWD string, extraProcessEnv map[string]string) *pair {
	t.Helper()
	base := t.TempDir()
	goEnv := makeSideEnv(base, "go")
	bloodEnv := makeSideEnv(base, "blood")
	goEnv.path = hCurlBinDir + ":" + hBasePath
	bloodEnv.path = hCurlBinDir + ":" + hBasePath

	if sharedCWD == "" {
		sharedCWD = filepath.Join(base, "shared-cwd")
		_ = os.MkdirAll(sharedCWD, 0o700)
	}

	goStartEnvMap := baseSandboxProcessEnv(goEnv)
	goStartEnvMap["HOME"] = goEnv.home
	goStartEnvMap["CAVE_TOOLS_DATA_DIR"] = goEnv.data
	goStartEnvMap["CLAUDE_CONFIG_DIR"] = goEnv.claude
	goStartEnvMap["XDG_CACHE_HOME"] = goEnv.cache
	goStartEnvMap["XDG_CONFIG_HOME"] = goEnv.config
	goStartEnvMap["CAVE_PB_LOCAL_WEB_BASE"] = hLocalBase
	for k, v := range extraProcessEnv {
		goStartEnvMap[k] = v
	}
	goEnvMapSetdir(goStartEnvMap, goEnv)

	bloodStartEnvMap := baseSandboxProcessEnv(bloodEnv)
	bloodStartEnvMap["HOME"] = bloodEnv.home
	bloodStartEnvMap["CAVE_TOOLS_DATA_DIR"] = bloodEnv.data
	bloodStartEnvMap["CLAUDE_CONFIG_DIR"] = bloodEnv.claude
	bloodStartEnvMap["XDG_CACHE_HOME"] = bloodEnv.cache
	bloodStartEnvMap["XDG_CONFIG_HOME"] = bloodEnv.config
	bloodStartEnvMap["CAVE_PB_LOCAL_WEB_BASE"] = hLocalBase
	// Existing parity cases compare against Go's external rg/fd order and
	// availability; default-mode built-in cases opt out through extraProcessEnv.
	bloodStartEnvMap["CAVE_TOOLS_SEARCH"] = "external"
	for k, v := range extraProcessEnv {
		bloodStartEnvMap[k] = v
	}

	goP, err := startProcClient("go-bridge", hBridgeBin,
		[]string{"-test.run=^TestParityBloodBridge$", "-test.timeout=25m"},
		sharedCWD, envMapToSlice(goStartEnvMap))
	if err != nil {
		t.Fatalf("start go bridge: %v", err)
	}
	bloodP, err := startProcClient("blood-probe", hBloodBin, nil, sharedCWD, envMapToSlice(bloodStartEnvMap))
	if err != nil {
		goP.close()
		t.Fatalf("start blood probe: %v", err)
	}

	goEnv.cwd = sharedCWD
	bloodEnv.cwd = sharedCWD
	p := &pair{
		t:         t,
		goP:       goP,
		bloodP:    bloodP,
		goEnv:     goEnv,
		bloodEnv:  bloodEnv,
		sharedCWD: sharedCWD,
	}
	t.Cleanup(func() {
		goP.close()
		bloodP.close()
	})

	goInfo, err := goP.call("bridge_info", map[string]any{})
	if err != nil {
		t.Fatalf("go bridge_info: %v", err)
	}
	bloodInfo, err := bloodP.call("bridge_info", map[string]any{})
	if err != nil {
		t.Fatalf("blood bridge_info: %v", err)
	}
	goDirs := decodeResultMap(t, goInfo)
	bloodDirs := decodeResultMap(t, bloodInfo)

	goEnv.dataDir = strVal(goDirs, "data_dir")
	goEnv.claudeDir = strVal(goDirs, "claude_dir")
	goEnv.homeDir = strVal(goDirs, "home_dir")
	bloodEnv.dataDir = strVal(bloodDirs, "data_dir")
	bloodEnv.claudeDir = strVal(bloodDirs, "claude_dir")
	bloodEnv.homeDir = strVal(bloodDirs, "home_dir")
	return p
}

func goEnvMapSetdir(m map[string]string, s *sideEnv) {
	s.dataDir = m["CAVE_TOOLS_DATA_DIR"]
	s.claudeDir = m["CLAUDE_CONFIG_DIR"]
	s.homeDir = m["HOME"]
}

func envMapToSlice(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func decodeResultMap(t *testing.T, line string) map[string]any {
	t.Helper()
	var resp struct {
		OK     bool           `json:"ok"`
		Result map[string]any `json:"result"`
		Error  string         `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &resp); err != nil || !resp.OK {
		t.Fatalf("bad response %s (err=%v)", line, err)
	}
	return resp.Result
}

func strVal(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

// substituteTokens replaces <DATA>, <HOME>, <CLAUDE>, <CWD>, <LOCAL_BASE> in any
// string values of a JSON-like value tree for one side.
func substituteTokens(v any, s *sideEnv) any {
	switch x := v.(type) {
	case string:
		out := strings.ReplaceAll(x, "<DATA>", s.dataDir)
		out = strings.ReplaceAll(out, "<HOME>", s.homeDir)
		out = strings.ReplaceAll(out, "<CLAUDE>", s.claudeDir)
		out = strings.ReplaceAll(out, "<CWD>", s.cwd)
		out = strings.ReplaceAll(out, "<LOCAL_BASE>", hLocalBase)
		out = strings.ReplaceAll(out, "<TMP>", s.tmp)
		out = strings.ReplaceAll(out, "<PATH>", s.path)
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = substituteTokens(val, s)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = substituteTokens(item, s)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(x))
		for k, val := range x {
			if sv, ok := substituteTokens(val, s).(string); ok {
				out[k] = sv
			} else {
				out[k] = val
			}
		}
		return out
	default:
		return v
	}
}

func (p *pair) normalizeSide(line string, s *sideEnv) string {
	out := line
	// Replace longer paths first so nested replacements do not partial-match.
	repl := [][2]string{
		{s.dataDir, "<DATA>"},
		{s.claudeDir, "<CLAUDE>"},
		{s.homeDir, "<HOME>"},
		{s.tmp, "<TMP>"},
	}
	sort.Slice(repl, func(i, j int) bool { return len(repl[i][0]) > len(repl[j][0]) })
	for _, r := range repl {
		if r[0] != "" {
			out = strings.ReplaceAll(out, r[0], r[1])
		}
	}
	return out
}

func (p *pair) normalizeBoth(goLine, bloodLine string) (string, string) {
	return p.normalizeSide(goLine, p.goEnv), p.normalizeSide(bloodLine, p.bloodEnv)
}

// equal compares raw response lines (byte-for-byte by default; normalizes only
// per-side sandbox path prefixes when normalizePaths=true).
func (p *pair) compareRaw(fn string, args map[string]any, normalizePaths bool) (goLine, bloodLine string, err error) {
	p.t.Helper()
	goArgs := substituteTokens(args, p.goEnv).(map[string]any)
	bloodArgs := substituteTokens(args, p.bloodEnv).(map[string]any)

	gLine, gErr := p.goP.call(fn, goArgs)
	bLine, bErr := p.bloodP.call(fn, bloodArgs)
	p.compared++
	if gErr == nil && bErr == nil && gLine == bLine {
		p.rawEqual++
	}
	var gn, bn string
	if gErr == nil {
		gn = p.normalizeSide(gLine, p.goEnv)
	}
	if bErr == nil {
		bn = p.normalizeSide(bLine, p.bloodEnv)
	}
	if gErr != nil || bErr != nil {
		return gn, bn, fmt.Errorf("%s transport error: goErr=%v bloodErr=%v", fn, gErr, bErr)
	}
	if normalizePaths {
		if gn == bn {
			p.normEqual++
			return gn, bn, nil
		}
	} else if gLine == bLine {
		p.normEqual++
		return gn, bn, nil
	}
	return gn, bn, fmt.Errorf("PARITY MISMATCH fn=%s\nargs=%s\ngo  = %s\nblood= %s", fn, truncStr(mustJSON(args), 3000), truncStr(gn, 4000), truncStr(bn, 4000))
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func truncStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("... [truncated total=%d bytes]", len(s))
}

// withProcessEnv attaches a process_env map (substituted per side) to args for
// fns that honor process_env (call_tool, listed_tools, stats, error_log, etc.).
func withProcessEnv(args map[string]any, procEnv map[string]string) map[string]any {
	out := map[string]any{}
	for k, v := range args {
		out[k] = v
	}
	out["has_process_env"] = true
	if procEnv != nil {
		pe := make(map[string]any, len(procEnv))
		for k, v := range procEnv {
			pe[k] = v
		}
		out["process_env"] = pe
	}
	return out
}

// standardProcessEnv returns a clean base process environment for one side's
// process_env (contains <DATA>, <HOME> etc. tokens substituted per side).
func standardProcessEnv(extra map[string]string) map[string]string {
	m := map[string]string{
		"PATH":                "<PATH>",
		"TMPDIR":              "<TMP>",
		"HOME":                "<HOME>",
		"CAVE_TOOLS_DATA_DIR": "<DATA>",
		"CLAUDE_CONFIG_DIR":   "<CLAUDE>",
		"LANG":                "C.UTF-8",
		"LC_ALL":              "C.UTF-8",
		"CAVE_TOOLS_DAEMON":   "0",
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}
