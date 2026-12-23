//go:build parityblood

package daemonparity

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

type rawConn struct {
	conn net.Conn
	r    *bufio.Reader
}

func dialRaw(t *testing.T, path string) *rawConn {
	t.Helper()
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", path, err)
	}
	return &rawConn{conn: conn, r: bufio.NewReaderSize(conn, 256*1024)}
}

func (c *rawConn) close() {
	_ = c.conn.Close()
}

func (c *rawConn) sendLine(t *testing.T, line string) {
	t.Helper()
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c.conn, line+"\n"); err != nil {
		t.Fatalf("send line: %v", err)
	}
}

func (c *rawConn) sendBytes(t *testing.T, b []byte) {
	t.Helper()
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.conn.Write(b); err != nil {
		t.Fatalf("send bytes: %v", err)
	}
}

func (c *rawConn) readLine(t *testing.T, timeout time.Duration) string {
	t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	line, err := readLineBytes(c.r)
	if err != nil {
		t.Fatalf("read reply line: %v", err)
	}
	return string(line)
}

var clientIDRe = regexp.MustCompile(`client=c[0-9a-f]{12}`)

func maskWireLine(t *testing.T, line string) string {
	t.Helper()
	// Mask only dynamic server pid in hello result and per-connection client id in echo text.
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("maskWireLine non-JSON line %q: %v", truncateStr(line, 200), err)
	}
	if m == nil {
		return "null"
	}
	if res, ok := m["result"].(map[string]any); ok {
		if _, hasBuild := res["buildId"]; hasBuild {
			res["buildId"] = "<BUILD>"
			if pid, ok := res["pid"].(json.Number); ok {
				if pidStr := pid.String(); pidStr != "" {
					res["pid"] = "<PID>"
				}
			}
		}
		if content, ok := res["content"].([]any); ok {
			for _, b := range content {
				if bm, ok := b.(map[string]any); ok {
					if txt, ok := bm["text"].(string); ok {
						if !strings.Contains(txt, "client=") {
							continue
						}
						bm["text"] = clientIDRe.ReplaceAllString(txt, "client=<CID>")
					}
				}
			}
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("remarshal masked: %v", err)
	}
	return canonicalJSON(b)
}

func assertWireEqual(t *testing.T, label string, g, b string) {
	t.Helper()
	if !strings.Contains(g, `"buildId"`) && !strings.Contains(b, `"buildId"`) {
		gn := clientIDRe.ReplaceAllString(g, "client=<CID>")
		bn := clientIDRe.ReplaceAllString(b, "client=<CID>")
		if gn != bn {
			t.Fatalf("%s: raw wire bytes differ\n  go:    %s\n  blood: %s", label, truncateStr(gn, 500), truncateStr(bn, 500))
		}
		return
	}
	if maskWireLine(t, g) != maskWireLine(t, b) {
		t.Fatalf("%s: masked wire mismatch\n  go:    %s\n  blood: %s", label, truncateStr(maskWireLine(t, g), 500), truncateStr(maskWireLine(t, b), 500))
	}
}

// twoServers runs fn with a Go daemon and a Blood daemon (separate isolated envs).
func withTwoServers(t *testing.T, fn func(t *testing.T, goD, bD *daemonProc)) {
	t.Helper()
	eGo := newIsolatedEnv(t, "srv-go")
	eB := newIsolatedEnv(t, "srv-blood")
	goD := startDaemonProc(t, "go", eGo.Env)
	bD := startDaemonProc(t, "blood", eB.Env)
	// Verify both daemons report build IDs equal to real Go daemon.BuildID() on their dist trees.
	for _, pair := range []struct {
		dp   *daemonProc
		want string
	}{{goD, goD.Build}, {bD, bD.Build}} {
		c := dialRaw(t, pair.dp.SocketPath)
		c.sendLine(t, `{"id":1,"method":"hello"}`)
		line := c.readLine(t, 5*time.Second)
		c.close()
		var m map[string]any
		_ = json.Unmarshal([]byte(line), &m)
		bid := m["result"].(map[string]any)["buildId"].(string)
		if bid != pair.want {
			t.Fatalf("daemon at %s reported buildId %s, Go BuildID() = %s", pair.dp.SocketPath, bid, pair.want)
		}
	}
	fn(t, goD, bD)
}

func TestServerWireParity(t *testing.T) {
	withTwoServers(t, func(t *testing.T, goD, bD *daemonProc) {
		t.Run("socket-permissions", func(t *testing.T) {
			for _, dp := range []*daemonProc{goD, bD} {
				fi, err := os.Lstat(dp.SocketPath)
				if err != nil {
					t.Fatalf("lstat socket: %v", err)
				}
				if fi.Mode().Perm() != 0o600 {
					t.Fatalf("socket mode = %o, want 600", fi.Mode().Perm())
				}
				di, err := os.Lstat(filepath.Dir(dp.SocketPath))
				if err != nil || di.Mode().Perm() != 0o700 {
					t.Fatalf("socket dir mode wrong: %v %v", di, err)
				}
			}
		})

		t.Run("hello-list-malformed-unknown", func(t *testing.T) {
			g := dialRaw(t, goD.SocketPath)
			b := dialRaw(t, bD.SocketPath)
			defer g.close()
			defer b.close()

			pairs := [][2]string{
				{`{"id":1,"method":"hello","clientPid":4242}`, `{"id":1,"method":"hello","clientPid":4242}`},
				{`{"id":2,"method":"list"}`, `{"id":2,"method":"list"}`},
				{"{not json", "{not json"},
				{`{"id":3,"method":"nope"}`, `{"id":3,"method":"nope"}`},
				{`{"id":4}`, `{"id":4}`},
				{`{"id":5,"method":null}`, `{"id":5,"method":null}`},
				{`{"id":6,"method":7}`, `{"id":6,"method":7}`},
				{`{"id":7,"method":true}`, `{"id":7,"method":true}`},
				{`{"id":8,"method":{"a": 1}}`, `{"id":8,"method":{"a": 1}}`},
				{`{"id":9,"method":["x"]}`, `{"id":9,"method":["x"]}`},
				{`{"method":"nope"}`, `{"method":"nope"}`},
				{`{"id":null,"method":"nope"}`, `{"id":null,"method":"nope"}`},
				{`{"id":"s","method":"nope"}`, `{"id":"s","method":"nope"}`},
				{`{"id":1e2,"method":"nope"}`, `{"id":1e2,"method":"nope"}`},
				{`{"id":2.50,"method":"nope"}`, `{"id":2.50,"method":"nope"}`},
				{`{"id":[1, 2],"method":"nope"}`, `{"id":[1, 2],"method":"nope"}`},
				{`{"id":{"a": 1},"method":"nope"}`, `{"id":{"a": 1},"method":"nope"}`},
				{`{"id":5,"id":6,"method":"nope"}`, `{"id":5,"id":6,"method":"nope"}`},
				{"null", "null"},
				{"[]", "[]"},
				{"123", "123"},
				{"true", "true"},
				{`"str"`, `"str"`},
				{`{"id":10,"method":"cancel","targetId":999}`, `{"id":10,"method":"cancel","targetId":999}`},
				{`{"id":11,"method":"cancel","targetId":"999"}`, `{"id":11,"method":"cancel","targetId":"999"}`},
			}
			for i, p := range pairs {
				g.sendLine(t, p[0])
				gr := g.readLine(t, 5*time.Second)
				b.sendLine(t, p[1])
				br := b.readLine(t, 5*time.Second)
				assertWireEqual(t, fmt.Sprintf("pair %d %s", i, p[0]), gr, br)
			}
			// Fire-and-forget cancel without id: verify no reply precedes sentinel.
			g.sendLine(t, `{"method":"cancel","targetId":999}`+"\n"+`{"id":777,"method":"nope"}`)
			gr := g.readLine(t, 5*time.Second)
			b.sendLine(t, `{"method":"cancel","targetId":999}`+"\n"+`{"id":777,"method":"nope"}`)
			br := b.readLine(t, 5*time.Second)
			assertWireEqual(t, "cancel fire-and-forget + sentinel", gr, br)
			if gr != `{"id":777,"error":"unknown method: nope"}` {
				t.Fatalf("unexpected sentinel reply: %s", gr)
			}

			// List tools exact structure & names.
			g.sendLine(t, `{"id":50,"method":"list"}`)
			gr = g.readLine(t, 5*time.Second)
			b.sendLine(t, `{"id":50,"method":"list"}`)
			br = b.readLine(t, 5*time.Second)
			var gl, bl struct {
				Result struct {
					Tools []struct {
						Name string `json:"name"`
					} `json:"tools"`
				} `json:"result"`
			}
			if err := json.Unmarshal([]byte(gr), &gl); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(br), &bl); err != nil {
				t.Fatal(err)
			}
			if len(gl.Result.Tools) != 6 || len(bl.Result.Tools) != 6 {
				t.Fatalf("tool counts wrong: %d %d", len(gl.Result.Tools), len(bl.Result.Tools))
			}
			for i := 0; i < 6; i++ {
				if gl.Result.Tools[i].Name != bl.Result.Tools[i].Name {
					t.Fatalf("tool %d name mismatch", i)
				}
			}
		})

		t.Run("blank-crlf-partial-utf8", func(t *testing.T) {
			g := dialRaw(t, goD.SocketPath)
			b := dialRaw(t, bD.SocketPath)
			defer g.close()
			defer b.close()

			// Blank lines (incl ECMAScript NBSP-only line and CRLF) are skipped.
			blankPayload := "\n\r\n   \n\t \n\u00a0\n\ufeff\n"
			g.sendBytes(t, []byte(blankPayload+`{"id":20,"method":"nope"}`+"\r\n"))
			gr := g.readLine(t, 5*time.Second)
			b.sendBytes(t, []byte(blankPayload+`{"id":20,"method":"nope"}`+"\r\n"))
			br := b.readLine(t, 5*time.Second)
			assertWireEqual(t, "blank lines skipped", gr, br)

			// Partial line: no reply before newline, then complete reply.
			full := `{"id":21,"method":"nope"}`
			g.sendBytes(t, []byte(full[:10]))
			b.sendBytes(t, []byte(full[:10]))
			_ = g.conn.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
			_, ge := g.r.Peek(1)
			_ = b.conn.SetReadDeadline(time.Now().Add(120 * time.Millisecond))
			_, be := b.r.Peek(1)
			if ge == nil || be == nil {
				t.Fatalf("partial line produced reply early: goErr=%v bloodErr=%v", ge, be)
			}
			// Check timeout specifically (deadline exceeded) vs closed.
			var ne net.Error
			if !errors.As(ge, &ne) || !ne.Timeout() || !errors.As(be, &ne) || !ne.Timeout() {
				t.Fatalf("expected read timeouts on partial line, got %v %v", ge, be)
			}
			g.sendBytes(t, []byte(full[10:]+"\n"))
			b.sendBytes(t, []byte(full[10:]+"\n"))
			gr = g.readLine(t, 5*time.Second)
			br = b.readLine(t, 5*time.Second)
			assertWireEqual(t, "partial completed", gr, br)

			// Byte-by-byte streaming of a UTF-8 line with emoji/accents.
			uniLine := `{"id":22,"method":"call","tool":"cave__fixture_echo","args":{"text":"héllo 🚀 中文"},"ctx":{"cwd":"/tmp"}}` + "\n"
			for i := 0; i < len(uniLine); i++ {
				g.sendBytes(t, []byte{uniLine[i]})
				b.sendBytes(t, []byte{uniLine[i]})
			}
			gr = g.readLine(t, 5*time.Second)
			br = b.readLine(t, 5*time.Second)
			assertWireEqual(t, "byte by byte emoji", gr, br)

			// Invalid UTF-8 byte inside string literal -> U+FFFD replacement.
			pre := []byte(`{"id":23,"method":"call","tool":"cave__fixture_echo","args":{"text":"`)
			post := []byte(`"},"ctx":{"cwd":"/tmp"}}` + "\n")
			g.sendBytes(t, append(append(append([]byte{}, pre...), 0xff), post...))
			b.sendBytes(t, append(append(append([]byte{}, pre...), 0xff), post...))
			gr = g.readLine(t, 5*time.Second)
			br = b.readLine(t, 5*time.Second)
			assertWireEqual(t, "invalid utf8 in string", gr, br)

			// Invalid UTF-8 byte outside string -> invalid JSON.
			g.sendBytes(t, []byte{0xff, '\n'})
			b.sendBytes(t, []byte{0xff, '\n'})
			gr = g.readLine(t, 5*time.Second)
			br = b.readLine(t, 5*time.Second)
			assertWireEqual(t, "invalid utf8 outside string", gr, br)
		})

		t.Run("partial-line-close-drops", func(t *testing.T) {
			g := dialRaw(t, goD.SocketPath)
			g.sendBytes(t, []byte(`{"id":99,"met`))
			g.close()
			b := dialRaw(t, bD.SocketPath)
			b.sendBytes(t, []byte(`{"id":99,"met`))
			b.close()
			time.Sleep(60 * time.Millisecond)

			g2 := dialRaw(t, goD.SocketPath)
			defer g2.close()
			b2 := dialRaw(t, bD.SocketPath)
			defer b2.close()
			g2.sendLine(t, `{"id":100,"method":"nope"}`)
			b2.sendLine(t, `{"id":100,"method":"nope"}`)
			gr := g2.readLine(t, 5*time.Second)
			br := b2.readLine(t, 5*time.Second)
			assertWireEqual(t, "after partial close server alive", gr, br)
		})

		t.Run("call-validation", func(t *testing.T) {
			g := dialRaw(t, goD.SocketPath)
			b := dialRaw(t, bD.SocketPath)
			defer g.close()
			defer b.close()
			g.sendLine(t, `{"id":1,"method":"hello"}`)
			gr0 := g.readLine(t, 5*time.Second)
			b.sendLine(t, `{"id":1,"method":"hello"}`)
			br0 := b.readLine(t, 5*time.Second)
			assertWireEqual(t, "hello", gr0, br0)

			cases := []string{
				`{"id":2,"method":"call","tool":"cave__fixture_echo","args":{}}`,
				`{"id":3,"method":"call","ctx":{"cwd":"/tmp"},"args":{}}`,
				`{"id":4,"method":"call","tool":7,"ctx":{"cwd":"/tmp"},"args":{}}`,
				`{"id":5,"method":"call","tool":"cave__fixture_echo","ctx":{"cwd":7},"args":{}}`,
				`{"id":6,"method":"call","tool":"cave__fixture_echo","ctx":{},"args":{}}`,
				`{"id":7,"method":"call","tool":"cave__fixture_echo","ctx":null,"args":{}}`,
				`{"id":8,"method":"call","tool":"cave__fixture_echo","ctx":7,"args":{}}`,
				`{"id":9,"method":"call","tool":"cave__fixture_echo","ctx":[],"args":{}}`,
				`{"id":10,"method":"call","tool":null,"ctx":{"cwd":"/tmp"},"args":{}}`,
				`{"id":11,"method":"call","tool":"cave__fixture_echo","ctx":{"cwd":null},"args":{"text":"nullcwd"}}`,
				`{"id":12,"method":"call","tool":"cave__fixture_echo","ctx":{"cwd":"/tmp"},"args":null}`,
				`{"id":13,"method":"call","tool":"cave__fixture_echo","ctx":{"cwd":"/tmp"},"args":[1,2]}`,
				`{"id":14,"method":"call","tool":"cave__fixture_echo","ctx":{"cwd":"/tmp"}}`,
			}
			for i, c := range cases {
				g.sendLine(t, c)
				gr := g.readLine(t, 5*time.Second)
				b.sendLine(t, c)
				br := b.readLine(t, 5*time.Second)
				assertWireEqual(t, fmt.Sprintf("call validation %d %s", i, c), gr, br)
			}
		})

		t.Run("ctx-env-session-args", func(t *testing.T) {
			g := dialRaw(t, goD.SocketPath)
			b := dialRaw(t, bD.SocketPath)
			defer g.close()
			defer b.close()

			g.sendLine(t, `{"id":1,"method":"hello","clientPid":777,"kind":"cli","explicitSession":true}`)
			gr := g.readLine(t, 5*time.Second)
			b.sendLine(t, `{"id":1,"method":"hello","clientPid":777,"kind":"cli","explicitSession":true}`)
			br := b.readLine(t, 5*time.Second)
			assertWireEqual(t, "hello ctx", gr, br)

			lines := []string{
				`{"id":2,"method":"call","tool":"cave__fixture_echo","args":{"text":"ctx","media":true,"meta":true},"ctx":{"sessionId":"sess-1","cwd":"/tmp/fixture-cwd","env":{"CT_MARK":"hello"}}}`,
				`{"id":3,"method":"call","tool":"cave__fixture_echo","args":{"text":"nons"},"ctx":{"sessionId":"s","cwd":"/tmp","env":{}}}`,
				`{"id":4,"method":"call","tool":"cave__fixture_echo","args":{},"ctx":{"cwd":"/tmp","env":{"CT_MARK":5}}}`,
				`{"id":5,"method":"call","tool":"cave__fixture_echo","args":{},"ctx":{"cwd":"/tmp","env":{"CT_MARK":"yes","BAD":5}}}`,
				`{"id":6,"method":"call","tool":"cave__fixture_echo","args":{},"ctx":{"cwd":"/tmp","env":"notmap"}}`,
				`{"id":7,"method":"call","tool":"cave__fixture_echo","args":{},"ctx":{"cwd":"/tmp","sessionId":42}}`,
				`{"id":8,"method":"call","tool":"cave__fixture_echo","args":{},"ctx":{"cwd":"/tmp","sessionId":1e2}}`,
				`{"id":9,"method":"call","tool":"cave__fixture_echo","args":{},"ctx":{"cwd":"/tmp","sessionId":null}}`,
				`{"id":10,"method":"call","tool":"cave__fixture_echo","args":{},"ctx":{"cwd":"/tmp","sessionId":{"a": 1}}}`,
				`{"id":11,"method":"call","tool":"cave__fixture_echo","args":{},"ctx":{"cwd":"/tmp","sessionId":true}}`,
				`{"id":12,"method":"call","tool":"cave__fixture_echo","args":{},"ctx":{"cwd":"/tmp","sessionId":false}}`,
				`{"id":13,"method":"call","tool":"cave__fixture_echo","ctx":{"cwd":"/tmp"}}`,
				`{"id":14,"method":"call","tool":"cave__fixture_error","args":{},"ctx":{"cwd":"/tmp"}}`,
				`{"id":15,"method":"call","tool":"cave__fixture_echo","args":{"text":"dup-ctx"},"ctx":{"cwd":"/first"},"ctx":{"sessionId":"merged"},"ctx":{"cwd":"/tmp/merged"}}`,
				`{"id":16,"method":"call","tool":"cave__fixture_echo","args":{"text":"dup-ctx"},"ctx":{"cwd":"/first"},"ctx":null}`,
				`{"id":17,"method":"call","tool":"cave__fixture_echo","args":{"text":"after"},"ctx":{"cwd":"/tmp"}}`,
			}
			for i, l := range lines {
				g.sendLine(t, l)
				gr := g.readLine(t, 5*time.Second)
				b.sendLine(t, l)
				br := b.readLine(t, 5*time.Second)
				assertWireEqual(t, fmt.Sprintf("ctx line %d", i), gr, br)
			}

			// Second hello on same conn: clientPid sticks (777), namespace stays cli, explicitSession string "true" vs bool true.
			moreHello := []string{
				`{"id":20,"method":"hello","clientPid":888,"kind":"other"}`,
				`{"id":21,"method":"hello","clientPid":999,"kind":"cli","explicitSession":"true"}`,
			}
			for i, l := range moreHello {
				g.sendLine(t, l)
				gr := g.readLine(t, 5*time.Second)
				b.sendLine(t, l)
				br := b.readLine(t, 5*time.Second)
				assertWireEqual(t, fmt.Sprintf("second hello %d", i), gr, br)
			}
			g.sendLine(t, `{"id":22,"method":"call","tool":"cave__fixture_echo","args":{"text":"after-hello"},"ctx":{"cwd":"/tmp","sessionId":"s"}}`)
			gr = g.readLine(t, 5*time.Second)
			b.sendLine(t, `{"id":22,"method":"call","tool":"cave__fixture_echo","args":{"text":"after-hello"},"ctx":{"cwd":"/tmp","sessionId":"s"}}`)
			br = b.readLine(t, 5*time.Second)
			assertWireEqual(t, "after second hello", gr, br)

			// Other connection hello explicitSession string "true" (not bool true) -> ns empty; clientPid variants.
			go2 := dialRaw(t, goD.SocketPath)
			bo2 := dialRaw(t, bD.SocketPath)
			defer go2.close()
			defer bo2.close()
			go2.sendLine(t, `{"id":1,"method":"hello","clientPid":1e2,"kind":"cli","explicitSession":"true"}`)
			gr = go2.readLine(t, 5*time.Second)
			bo2.sendLine(t, `{"id":1,"method":"hello","clientPid":1e2,"kind":"cli","explicitSession":"true"}`)
			br = bo2.readLine(t, 5*time.Second)
			assertWireEqual(t, "explicitSession string", gr, br)
			go2.sendLine(t, `{"id":2,"method":"call","tool":"cave__fixture_echo","args":{"text":"t"},"ctx":{"cwd":"/tmp"}}`)
			gr = go2.readLine(t, 5*time.Second)
			bo2.sendLine(t, `{"id":2,"method":"call","tool":"cave__fixture_echo","args":{"text":"t"},"ctx":{"cwd":"/tmp"}}`)
			br = bo2.readLine(t, 5*time.Second)
			assertWireEqual(t, "explicitSession string call", gr, br)
			// pid must be 100 from 1e2 and ns empty:
			if !strings.Contains(gr, "pid=100|") || !strings.Contains(gr, "ns=|") {
				t.Fatalf("expected pid=100 and ns=, got %s", gr)
			}

			// Non-integer clientPid (12.5, "123", null) -> pid=nil; later valid integer hello sets pid.
			go3 := dialRaw(t, goD.SocketPath)
			bo3 := dialRaw(t, bD.SocketPath)
			defer go3.close()
			defer bo3.close()
			for _, hl := range []string{
				`{"id":1,"method":"hello","clientPid":12.5}`,
				`{"id":2,"method":"hello","clientPid":"123"}`,
				`{"id":3,"method":"hello","clientPid":null}`,
				`{"id":4,"method":"hello","clientPid":55}`,
				`{"id":5,"method":"hello","clientPid":66}`,
			} {
				go3.sendLine(t, hl)
				_ = go3.readLine(t, 5*time.Second)
				bo3.sendLine(t, hl)
				_ = bo3.readLine(t, 5*time.Second)
			}
			go3.sendLine(t, `{"id":6,"method":"call","tool":"cave__fixture_echo","args":{"text":"pidcheck"},"ctx":{"cwd":"/tmp"}}`)
			gr = go3.readLine(t, 5*time.Second)
			bo3.sendLine(t, `{"id":6,"method":"call","tool":"cave__fixture_echo","args":{"text":"pidcheck"},"ctx":{"cwd":"/tmp"}}`)
			br = bo3.readLine(t, 5*time.Second)
			assertWireEqual(t, "clientPid integer stickiness", gr, br)
			if !strings.Contains(gr, "pid=55|") {
				t.Fatalf("expected pid=55, got %s", gr)
			}
		})

		t.Run("number-overflow-and-g-format", func(t *testing.T) {
			g := dialRaw(t, goD.SocketPath)
			b := dialRaw(t, bD.SocketPath)
			defer g.close()
			defer b.close()
			g.sendLine(t, `{"id":1,"method":"hello"}`)
			_ = g.readLine(t, 5*time.Second)
			b.sendLine(t, `{"id":1,"method":"hello"}`)
			_ = b.readLine(t, 5*time.Second)

			nums := []string{"1e400", "-1e400", "null", "1e2", "1e6", "1e5", "1e-5", "0.0001", "1.50", "-0", "123456789.123456789", "1e20", "1e21", "5e-324", "1.7976931348623157e308"}
			for i, n := range nums {
				l := `{"id":` + strconv.Itoa(100+i) + `,"method":"call","tool":"cave__fixture_number","args":{"n":` + n + `,"text":"kept"},"ctx":{"cwd":"/tmp"}}`
				g.sendLine(t, l)
				gr := g.readLine(t, 5*time.Second)
				b.sendLine(t, l)
				br := b.readLine(t, 5*time.Second)
				assertWireEqual(t, "number "+n, gr, br)
			}
			// absent n
			g.sendLine(t, `{"id":900,"method":"call","tool":"cave__fixture_number","args":{},"ctx":{"cwd":"/tmp"}}`)
			gr := g.readLine(t, 5*time.Second)
			b.sendLine(t, `{"id":900,"method":"call","tool":"cave__fixture_number","args":{},"ctx":{"cwd":"/tmp"}}`)
			br := b.readLine(t, 5*time.Second)
			assertWireEqual(t, "number absent", gr, br)
			g.sendLine(t, `{"id":950,"method":"call","tool":"cave__fixture_number","args":{"n":1e400},"ctx":{"cwd":"/tmp"}}`)
			gr = g.readLine(t, 5*time.Second)
			if !strings.Contains(gr, `"+Inf"`) {
				t.Fatalf("expected +Inf for raw 1e400, got %s", gr)
			}
		})

		t.Run("concurrent-calls-one-and-many-conns", func(t *testing.T) {
			// One connection: slow id 10 (300ms) sent before fast id 11 (10ms) -> fast replies first on both servers!
			for _, tc := range []struct {
				name string
				dp   *daemonProc
			}{{"go", goD}, {"blood", bD}} {
				c := dialRaw(t, tc.dp.SocketPath)
				c.sendLine(t, `{"id":1,"method":"hello"}`)
				_ = c.readLine(t, 5*time.Second)
				slow := `{"id":10,"method":"call","tool":"cave__fixture_slow","args":{"text":"slow","ms":300},"ctx":{"cwd":"/tmp"}}`
				fast := `{"id":11,"method":"call","tool":"cave__fixture_slow","args":{"text":"fast","ms":10},"ctx":{"cwd":"/tmp"}}`
				c.sendLine(t, slow)
				c.sendLine(t, fast)
				r1 := c.readLine(t, 5*time.Second)
				r2 := c.readLine(t, 5*time.Second)
				if !strings.Contains(r1, `"id":11`) || !strings.Contains(r2, `"id":10`) {
					t.Fatalf("%s: fast call did not overtake slow on one conn: r1=%s r2=%s", tc.name, r1, r2)
				}
				c.close()
			}

			// Also cross compare reply sets of many concurrent ids on one connection and on several connections.
			getReplies := func(path string, conns int, perConn int) map[string]string {
				type resT struct {
					id  string
					txt string
				}
				ch := make(chan resT, conns*perConn)
				for ci := 0; ci < conns; ci++ {
					go func(ci int) {
						c, err := net.DialTimeout("unix", path, 2*time.Second)
						if err != nil {
							ch <- resT{id: "dial-err", txt: err.Error()}
							return
						}
						defer c.Close()
						r := bufio.NewReaderSize(c, 128*1024)
						_ = c.SetDeadline(time.Now().Add(10 * time.Second))
						fmt.Fprintf(c, `{"id":"h%d","method":"hello"}`+"\n", ci)
						_, _ = r.ReadString('\n')
						want := perConn
						for k := 0; k < perConn; k++ {
							id := ci*1000 + k
							fmt.Fprintf(c, `{"id":%d,"method":"call","tool":"cave__fixture_echo","args":{"text":"msg-%d"},"ctx":{"cwd":"/tmp"}}`+"\n", id, id)
						}
						got := 0
						seen := map[int]bool{}
						for got < want {
							line, err := r.ReadString('\n')
							if err != nil {
								ch <- resT{id: "read-err", txt: err.Error()}
								return
							}
							var m map[string]any
							_ = json.Unmarshal([]byte(line), &m)
							idFloat, _ := m["id"].(float64)
							id := int(idFloat)
							if !seen[id] {
								seen[id] = true
								got++
								// extract text
								res := m["result"].(map[string]any)
								blocks := res["content"].([]any)
								b0 := blocks[0].(map[string]any)
								txt := b0["text"].(string)
								txt = clientIDRe.ReplaceAllString(txt, "client=<CID>")
								ch <- resT{id: strconv.Itoa(id), txt: txt}
							}
						}
					}(ci)
				}
				out := map[string]string{}
				for i := 0; i < conns*perConn; i++ {
					r := <-ch
					out[r.id] = r.txt
				}
				return out
			}
			gm := getReplies(goD.SocketPath, 3, 8)
			bm := getReplies(bD.SocketPath, 3, 8)
			if len(gm) != 24 || len(bm) != 24 {
				t.Fatalf("concurrent reply counts wrong: %d %d", len(gm), len(bm))
			}
			for k, gv := range gm {
				bv, ok := bm[k]
				if !ok {
					t.Fatalf("missing id %s in blood replies", k)
				}
				// go uses sessionId default per conn (same), client masked -> exact match
				if gv != bv {
					t.Fatalf("concurrent reply id %s mismatch:\n go: %s\n bl: %s", k, gv, bv)
				}
			}
		})

		t.Run("large-messages-up-to-5mb", func(t *testing.T) {
			sizes := []int{1024, 100 * 1024, 5 * 1024 * 1024}
			for _, sz := range sizes {
				// Multi-byte content to cross 64KB read chunk boundaries at non-ASCII positions.
				unit := "αβ🚀xyz"
				payload := strings.Repeat(unit, sz/len(unit)+1)
				payload = payload[:sz/len(unit)*len(unit)]
				argLine, _ := json.Marshal(map[string]any{
					"id": 123, "method": "call", "tool": "cave__fixture_echo",
					"args": map[string]any{"text": payload},
					"ctx":  map[string]any{"cwd": "/tmp"},
				})
				extract := func(path string) (string, string) {
					c2 := dialRaw(t, path)
					defer c2.close()
					c2.sendLine(t, `{"id":1,"method":"hello"}`)
					_ = c2.readLine(t, 5*time.Second)
					c2.sendBytes(t, append(append([]byte{}, argLine...), '\n'))
					reply := c2.readLine(t, 30*time.Second)
					var m map[string]any
					if err := json.Unmarshal([]byte(reply), &m); err != nil {
						t.Fatalf("unmarshal large reply (sz=%d): %v", sz, err)
					}
					res := m["result"].(map[string]any)
					blocks := res["content"].([]any)
					txt := blocks[0].(map[string]any)["text"].(string)
					txt = clientIDRe.ReplaceAllString(txt, "client=<CID>")
					return txt, reply
				}
				gtxt, _ := extract(goD.SocketPath)
				btxt, _ := extract(bD.SocketPath)
				wantTxt := "echo:" + payload + "|cwd=/tmp|mark=|session=default|ns=|pid=nil|client=<CID>"
				if gtxt != wantTxt || btxt != wantTxt {
					t.Fatalf("large unicode echo mismatch at sz=%d (payload %d): goMatch=%v bloodMatch=%v", sz, len(payload), gtxt == wantTxt, btxt == wantTxt)
				}
				if btxt != gtxt {
					t.Fatalf("large echo mismatch at sz=%d: len go=%d blood=%d", sz, len(gtxt), len(btxt))
				}
			}
		})
	})
}

func TestServerLargeExact(t *testing.T) {
	// Separate clean 5MB ASCII exact-size test (valid UTF-8 slice boundary safe).
	withTwoServers(t, func(t *testing.T, goD, bD *daemonProc) {
		for _, sz := range []int{1024, 100 * 1024, 5 * 1024 * 1024} {
			payload := strings.Repeat("a", sz)
			payload = strings.Repeat("a", sz)
			argObj := map[string]any{
				"id": 7, "method": "call", "tool": "cave__fixture_echo",
				"args": map[string]any{"text": payload},
				"ctx":  map[string]any{"cwd": "/tmp"},
			}
			raw, _ := json.Marshal(argObj)
			call := func(path string) string {
				c := dialRaw(t, path)
				defer c.close()
				c.sendLine(t, `{"id":1,"method":"hello"}`)
				_ = c.readLine(t, 5*time.Second)
				c.sendBytes(t, append(raw, '\n'))
				line := c.readLine(t, 30*time.Second)
				var m map[string]any
				if err := json.Unmarshal([]byte(line), &m); err != nil {
					t.Fatalf("sz %d reply parse: %v", sz, err)
				}
				res := m["result"].(map[string]any)
				txt := res["content"].([]any)[0].(map[string]any)["text"].(string)
				return txt
			}
			gt := clientIDRe.ReplaceAllString(call(goD.SocketPath), "client=<CID>")
			bt := clientIDRe.ReplaceAllString(call(bD.SocketPath), "client=<CID>")
			wantSuffix := "|cwd=/tmp|mark=|session=default|ns=|pid=nil|client="
			if !strings.HasPrefix(gt, "echo:"+payload+wantSuffix+"<CID>") {
				t.Fatalf("unexpected Go reply content at size %d", sz)
			}
			if gt != bt {
				hg := sha256.Sum256([]byte(gt))
				hb := sha256.Sum256([]byte(bt))
				t.Fatalf("large reply differs at %d: sha go=%s blood=%s len go=%d blood=%d", sz, hex.EncodeToString(hg[:]), hex.EncodeToString(hb[:]), len(gt), len(bt))
			}
			sum := sha256.Sum256([]byte(gt))
			t.Logf("large echo exact size %d OK (reply len %d, sha %x)", sz, len(gt), sum[:4])
		}
	})
}

func TestServerStartupAndShutdownCases(t *testing.T) {
	t.Run("already-running-all-language-combos", func(t *testing.T) {
		for _, first := range []string{"go", "blood"} {
			for _, second := range []string{"go", "blood"} {
				name := first + "-then-" + second
				t.Run(name, func(t *testing.T) {
					e := newIsolatedEnv(t, "already")
					env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "600000"})
					d1 := startDaemonProc(t, first, env)
					// Start second daemon process on same env; expect quick exit 0 and "already running at" log, d1 undisturbed.
					var secondProc *bgProc
					if second == "go" {
						secondProc = startBgProc(t, os.Args[0], nil, withRole(env, "daemon"), "")
					} else {
						secondProc = startBgProc(t, bloodProbeBin, []string{"daemon", "start"}, env, "")
					}
					if _, ok := secondProc.wait(5 * time.Second); !ok {
						secondProc.killIfRunning()
						t.Fatalf("second StartDaemon did not return quickly")
					}
					if code := secondProc.exitCode(); code != 0 {
						t.Fatalf("second StartDaemon exit code = %d want 0; stderr: %s", code, secondProc.errBuf.String())
					}
					if !waitPathAlive(d1.SocketPath, true, 2*time.Second) {
						t.Fatal("first daemon disturbed")
					}
					logBytes, _ := os.ReadFile(filepath.Join(env["CAVE_TOOLS_DATA_DIR"], "daemon.log"))
					if !strings.Contains(string(logBytes), "already running at") {
						t.Fatalf("log missing already running line: %s", string(logBytes))
					}
					shutdownDaemonPath(d1.SocketPath, 2*time.Second)
					d1.wait(5 * time.Second)
				})
			}
		}
	})

	t.Run("replaces-stale-socket-file", func(t *testing.T) {
		for _, which := range []string{"go", "blood"} {
			t.Run(which, func(t *testing.T) {
				e := newIsolatedEnv(t, "stale")
				env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "600000"})
				// Ensure socket dir via probe/Go ops ensure_socket_dir on private runtime dir.
				sdir := computeEnvString(t, env, "socket_path", nil)
				if err := os.MkdirAll(filepath.Dir(sdir), 0o700); err != nil {
					t.Fatal(err)
				}
				writeFileT(t, sdir, "") // plain file at socket path (no listener)
				dp := startDaemonProc(t, which, env)
				c := dialRaw(t, dp.SocketPath)
				c.sendLine(t, `{"id":1,"method":"hello"}`)
				_ = c.readLine(t, 5*time.Second)
				c.close()
				shutdownDaemonPath(dp.SocketPath, 2*time.Second)
				if err, ok := dp.wait(5 * time.Second); !ok {
					t.Fatalf("daemon did not exit after shutdown (err %v)", err)
				}
				if !waitSocketFile(dp.SocketPath, false, 2*time.Second) {
					t.Fatal("socket file not removed after shutdown")
				}
			})
		}
	})

	t.Run("context-cancel-shutdown", func(t *testing.T) {
		for _, mode := range []string{"pre", "timeout"} {
			t.Run(mode, func(t *testing.T) {
				// Go real StartDaemon via role daemon_ctx
				eGo := newIsolatedEnv(t, "ctxgo")
				envGo := eGo.Env
				if mode == "pre" {
					envGo = eGo.With(map[string]string{"DAEMON_PARITY_CTX_MODE": "pre"})
				} else {
					envGo = eGo.With(map[string]string{"DAEMON_PARITY_CTX_TIMEOUT_MS": "200"})
				}
				pGo := startBgProc(t, os.Args[0], nil, withRole(envGo, "daemon_ctx"), "")
				goSocket := computeEnvString(t, envGo, "socket_path", nil)
				if _, ok := pGo.wait(5 * time.Second); !ok {
					pGo.killIfRunning()
					t.Fatal("Go StartDaemon did not return on ctx cancel")
				}
				var gOut map[string]any
				_ = json.Unmarshal([]byte(strings.TrimSpace(pGo.out.String())), &gOut)
				gLogB, _ := os.ReadFile(filepath.Join(envGo["CAVE_TOOLS_DATA_DIR"], "daemon.log"))
				gLog := string(gLogB)

				// Blood start_daemon_inproc via probe pure command on its own isolated env
				eB := newIsolatedEnv(t, "ctxblood")
				bctx := map[string]any{}
				if mode == "pre" {
					bctx["cancelled"] = true
				} else {
					bctx["cancel_after_ms"] = 200
				}
				envB := eB.Env
				bp := newBloodProbe(t, envB)
				t0 := time.Now()
				br := bp.call("start_daemon_inproc", map[string]any{"ctx": bctx})
				bdur := time.Since(t0)
				bp.close()
				bSocket := computeEnvString(t, envB, "socket_path", nil)
				bLogB, _ := os.ReadFile(filepath.Join(envB["CAVE_TOOLS_DATA_DIR"], "daemon.log"))
				bLog := string(bLogB)

				{
					var bVal bool
					_ = json.Unmarshal(br.Result, &bVal)
					if !br.OK || !bVal {
						t.Fatalf("blood ctx start_daemon failed: ok=%v err=%s res=%s", br.OK, br.Error, string(br.Result))
					}
					if gOut["err"] != nil && gOut["err"].(string) != "" {
						t.Fatalf("go StartDaemon err = %v", gOut["err"])
					}
				}
				if socketExists(goSocket) || socketExists(bSocket) {
					t.Fatalf("socket left after ctx shutdown: go=%v blood=%v", socketExists(goSocket), socketExists(bSocket))
				}
				if !strings.Contains(gLog, "shutting down: context canceled") || !strings.Contains(bLog, "shutting down: context canceled") {
					t.Fatalf("missing context canceled log:\n go: %s\n blood: %s", gLog, bLog)
				}
				if mode == "timeout" && bdur < 180*time.Millisecond {
					t.Fatalf("blood ctx timeout returned too early: %v", bdur)
				}
			})
		}
	})
}
