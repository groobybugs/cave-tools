//go:build parityblood

package daemonparity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func runBothBatchDir(t *testing.T, env map[string]string, dir string, reqs []map[string]any, check func(idx int, g, b probeResp)) {
	t.Helper()
	gp := newGoOpsInDir(t, env, dir)
	bp := newBloodProbeInDir(t, env, dir)
	defer gp.close()
	defer bp.close()
	for i := 0; i < len(reqs); i++ {
		g := gp.callBatch([]map[string]any{reqs[i]})[0]
		b := bp.callBatch([]map[string]any{reqs[i]})[0]
		check(i, g, b)
	}
}

func TestPathsAndBuildIDParity(t *testing.T) {
	baseReqs := []map[string]any{
		{"fn": "build_id", "args": map[string]any{}},
		{"fn": "daemon_key", "args": map[string]any{}},
		{"fn": "ts_dist_dir", "args": map[string]any{}},
		{"fn": "claude_config_dir", "args": map[string]any{}},
		{"fn": "socket_dir", "args": map[string]any{}},
		{"fn": "socket_dir", "args": map[string]any{"has_key": true, "key": "k1"}},
		{"fn": "socket_dir", "args": map[string]any{"has_key": true, "key": ""}},
		{"fn": "socket_path", "args": map[string]any{}},
		{"fn": "socket_path", "args": map[string]any{"has_key": true, "key": "customkey"}},
		{"fn": "lock_path", "args": map[string]any{}},
		{"fn": "lock_path", "args": map[string]any{"has_key": true, "key": "customkey"}},
		{"fn": "daemon_log_path", "args": map[string]any{}},
		{"fn": "cli_entry_path", "args": map[string]any{}},
	}

	cases := []struct {
		name string
		env  func(e *isolatedEnv) map[string]string
	}{
		{"default-runtime-dir", func(e *isolatedEnv) map[string]string { return e.Env }},
		{"runtime-unset", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"XDG_RUNTIME_DIR": "\x00unset"})
		}},
		{"runtime-ws-trim", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"XDG_RUNTIME_DIR": "\t \u00a0" + e.Runtime + " \n\ufeff"})
		}},
		{"runtime-only-nbsp", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"XDG_RUNTIME_DIR": "\u00a0"})
		}},
		{"runtime-nel-kept", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"XDG_RUNTIME_DIR": "\u0085"})
		}},
		{"claude-config-unset", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"CLAUDE_CONFIG_DIR": "\x00unset"})
		}},
		{"claude-config-empty", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"CLAUDE_CONFIG_DIR": ""})
		}},
		{"claude-config-custom", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"CLAUDE_CONFIG_DIR": "/custom/cfg\u00e9"})
		}},
		{"fallback-tmpdir", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"XDG_RUNTIME_DIR": strings.Repeat("x", 80)})
		}},
		{"fallback-tmpdir-long", func(e *isolatedEnv) map[string]string {
			longTmp := filepath.Join(e.Tmp, strings.Repeat("t", 50))
			return e.With(map[string]string{"XDG_RUNTIME_DIR": strings.Repeat("x", 80), "TMPDIR": longTmp})
		}},
		{"fallback-tmp-trailing-slash", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"XDG_RUNTIME_DIR": strings.Repeat("x", 80), "TMPDIR": e.Tmp + "/"})
		}},
		{"fallback-tmp-root", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"XDG_RUNTIME_DIR": strings.Repeat("x", 80), "TMPDIR": "/"})
		}},
		{"fallback-env-order-TMP", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{
				"XDG_RUNTIME_DIR": strings.Repeat("x", 80), "TMPDIR": "", "TMP": e.Tmp + "/", "TEMP": "/other/temp", "TEMPDIR": "/other/td",
			})
		}},
		{"fallback-env-order-TEMP", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{
				"XDG_RUNTIME_DIR": strings.Repeat("x", 80), "TMPDIR": "\x00unset", "TMP": "\x00unset", "TEMP": e.Tmp, "TEMPDIR": "/other/td",
			})
		}},
		{"dist-hint-not-dir", func(e *isolatedEnv) map[string]string {
			bad := filepath.Join(e.Root, "plainfile")
			writeFileT(t, bad, "x")
			return e.With(map[string]string{"CAVE_TOOLS_GO_DIST_DIR": bad})
		}},
		{"dist-hint-missing", func(e *isolatedEnv) map[string]string {
			return e.With(map[string]string{"CAVE_TOOLS_GO_DIST_DIR": filepath.Join(e.Root, "no-such-dir")})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newIsolatedEnv(t, tc.name)
			env := tc.env(e)
			dir := e.Work
			if tc.name == "dist-hint-not-dir" || tc.name == "dist-hint-missing" {
				// Run from work dir (no dist above work), ts_dist_dir should fail identically.
				runBothBatchDir(t, env, e.Work, baseReqs, func(i int, g, b probeResp) {
					cmpExact(t, fmt.Sprintf("%s req %d (%v)", tc.name, i, baseReqs[i]["fn"]), g, b)
				})
				return
			}
			runBothBatchDir(t, env, dir, baseReqs, func(i int, g, b probeResp) {
				cmpExact(t, fmt.Sprintf("%s req %d (%v)", tc.name, i, baseReqs[i]["fn"]), g, b)
			})
		})
	}

	// Exact UTF-16 boundary for maxSocketPath = 100.
	t.Run("utf16-socket-path-boundary", func(t *testing.T) {
		for _, delta := range []int{-2, -1, 0, 1, 2} {
			e := newIsolatedEnv(t, "utf16b")
			key := "abcdefghijkl"
			suffix := "/" + filepath.Join("cave-tools", "daemon-"+key+".sock")
			suffixUnits := refJsLen(suffix)
			wantRTUnits := 100 + delta - suffixUnits
			base := e.Runtime + "/"
			var rt string
			if refJsLen(base) <= wantRTUnits {
				tailUnits := wantRTUnits - refJsLen(base)
				tail := ""
				if tailUnits >= 2 {
					tail = strings.Repeat("a", tailUnits-2) + "\U0001F600"
				} else if tailUnits == 1 {
					tail = "a"
				}
				rt = base + tail
			} else {
				// Relative path fallback to test pure length rule
				want := 100 + delta - suffixUnits
				if want < 1 {
					want = 1
				}
				rt = strings.Repeat("a", want)
			}
			env := e.With(map[string]string{"XDG_RUNTIME_DIR": rt})
			reqs := []map[string]any{
				{"fn": "socket_dir", "args": map[string]any{"has_key": true, "key": key}},
				{"fn": "socket_path", "args": map[string]any{"has_key": true, "key": key}},
			}
			runBothBatch(t, env, reqs, func(i int, g, b probeResp) {
				cmpExact(t, fmt.Sprintf("boundary delta=%d req %d rtUnits=%d totalUnits=%d", delta, i, refJsLen(rt), refJsLen(filepath.Join(rt, "cave-tools", "daemon-"+key+".sock"))), g, b)
			})
		}
	})
}

func TestBuildIDDistTreeVariations(t *testing.T) {
	runWith := func(t *testing.T, e *isolatedEnv, extraEnv map[string]string, extraFiles map[string]string) {
		t.Helper()
		for rel, content := range extraFiles {
			p := filepath.Join(e.Proj, rel)
			os.MkdirAll(filepath.Dir(p), 0o700)
			writeFileT(t, p, content)
		}
		env := e.With(extraEnv)
		reqs := []map[string]any{
			{"fn": "build_id", "args": map[string]any{}},
			{"fn": "daemon_key", "args": map[string]any{}},
		}
		runBothBatch(t, env, reqs, func(i int, g, b probeResp) {
			cmpExact(t, fmt.Sprintf("buildid var req %d", i), g, b)
		})
	}

	t.Run("normal-version", func(t *testing.T) {
		e := newIsolatedEnv(t, "b1")
		writeFileT(t, filepath.Join(e.Proj, "package.json"), `{"version":"9.8.7"}`)
		runWith(t, e, nil, map[string]string{"dist/deep/dir/c.js": "abc", "dist/.hidden.js": "h"})
	})
	t.Run("package-json-missing", func(t *testing.T) {
		e := newIsolatedEnv(t, "b2")
		os.Remove(filepath.Join(e.Proj, "package.json"))
		runWith(t, e, nil, nil)
	})
	t.Run("package-json-invalid", func(t *testing.T) {
		e := newIsolatedEnv(t, "b3")
		writeFileT(t, filepath.Join(e.Proj, "package.json"), `{"version":`)
		runWith(t, e, nil, nil)
	})
	t.Run("version-non-string", func(t *testing.T) {
		for _, pkg := range []string{`{"version":123}`, `{"version":null}`, `{"version":true}`, `{"version":["x"]}`, `null`, `[]`, `"str"`} {
			e := newIsolatedEnv(t, "b4")
			writeFileT(t, filepath.Join(e.Proj, "package.json"), pkg)
			runWith(t, e, nil, nil)
		}
	})
	t.Run("version-case-fold-duplicates", func(t *testing.T) {
		for _, pkg := range []string{`{"version":"1.0","Version":"2.0"}`, `{"Version":"1.0","version":"2.0"}`, `{"VERSION":"9.9"}`} {
			e := newIsolatedEnv(t, "b5")
			writeFileT(t, filepath.Join(e.Proj, "package.json"), pkg)
			runWith(t, e, nil, nil)
		}
	})
	t.Run("mtimes-and-sizes-varied", func(t *testing.T) {
		e := newIsolatedEnv(t, "b6")
		runWith(t, e, nil, map[string]string{"dist/m.js": "some longer content 12345"})
		for _, f := range []string{filepath.Join(e.Dist, "m.js"), filepath.Join(e.Dist, "a.js")} {
			ts := time.Unix(1699999999, 987654321)
			os.Chtimes(f, ts, ts)
		}
	})
	t.Run("case-sensitive-js-suffix", func(t *testing.T) {
		e := newIsolatedEnv(t, "b7")
		runWith(t, e, nil, map[string]string{"dist/upper.JS": "no", "dist/nojs": "no", "dist/endjs.js": "yes"})
	})
	t.Run("symlink-js-and-symlink-dir", func(t *testing.T) {
		e := newIsolatedEnv(t, "b8")
		outside := filepath.Join(e.Root, "outside")
		os.MkdirAll(outside, 0o700)
		writeFileT(t, filepath.Join(outside, "target.js"), "target content")
		writeFileT(t, filepath.Join(outside, "other.js"), "other target content")
		os.Symlink(filepath.Join(outside, "target.js"), filepath.Join(e.Dist, "link.js"))
		os.Symlink(outside, filepath.Join(e.Dist, "dirlink"))
		runWith(t, e, nil, nil)
	})
	t.Run("broken-symlink-js-stat-error", func(t *testing.T) {
		e := newIsolatedEnv(t, "b9")
		os.Symlink(filepath.Join(e.Root, "missing-target"), filepath.Join(e.Dist, "broken.js"))
		env := e.Env
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		g := gp.call("build_id", map[string]any{})
		b := bp.call("build_id", map[string]any{})
		gp.close()
		bp.close()
		cmpExact(t, "broken symlink stat error", g, b)
	})
	t.Run("negative-mtime", func(t *testing.T) {
		e := newIsolatedEnv(t, "b10")
		for _, f := range []string{filepath.Join(e.Dist, "cli.js"), filepath.Join(e.Dist, "a.js"), filepath.Join(e.Dist, "sub", "b.js")} {
			ts := time.Unix(-5, 123456789)
			os.Chtimes(f, ts, ts)
		}
		runWith(t, e, nil, nil)
	})
}

func TestEnsureSocketDirParity(t *testing.T) {
	// Each subcase uses private XDG_RUNTIME_DIR inside its own temp dir (never shared /tmp).
	// Case 1: fresh creation + tightening
	t.Run("create-and-tighten", func(t *testing.T) {
		e := newIsolatedEnv(t, "ens1")
		env := e.Env
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		defer gp.close()
		defer bp.close()

		// Go first then Blood on same path (both must produce same path string and 0700 mode).
		rg := gp.call("ensure_socket_dir", map[string]any{"has_key": true, "key": "abc"})
		rb := bp.call("ensure_socket_dir", map[string]any{"has_key": true, "key": "abc"})
		cmpExact(t, "create 0700", rg, rb)
		dir := filepath.Join(e.Runtime, "cave-tools")
		if !strings.HasPrefix(dir, e.Runtime+string(filepath.Separator)) {
			t.Fatalf("unsafe test socket dir outside temp runtime dir: %s", dir)
		}
		fi, err := os.Lstat(dir)
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("expected 0700 dir, got %v err=%v", fi, err)
		}
		// Make loose 0755 -> tighten
		os.Chmod(dir, 0o755)
		rg = gp.call("ensure_socket_dir", map[string]any{"has_key": true, "key": "abc"})
		rb = bp.call("ensure_socket_dir", map[string]any{"has_key": true, "key": "abc"})
		cmpExact(t, "tighten 0755", rg, rb)
		fi, _ = os.Lstat(dir)
		if fi.Mode().Perm() != 0o700 {
			t.Fatalf("mode after tighten = %o, want 700", fi.Mode().Perm())
		}
	})
	t.Run("symlink-refusal", func(t *testing.T) {
		e := newIsolatedEnv(t, "ens2")
		realDir := filepath.Join(e.Runtime, "real")
		os.MkdirAll(realDir, 0o700)
		link := filepath.Join(e.Runtime, "cave-tools")
		os.Symlink(realDir, link)
		env := e.Env
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		defer gp.close()
		defer bp.close()
		rg := gp.call("ensure_socket_dir", map[string]any{"has_key": true, "key": "abc"})
		rb := bp.call("ensure_socket_dir", map[string]any{"has_key": true, "key": "abc"})
		cmpExact(t, "symlink refusal exact error", rg, rb)
		if rg.OK {
			t.Fatal("expected refusal")
		}
	})
	t.Run("existing-file-not-dir", func(t *testing.T) {
		e := newIsolatedEnv(t, "ens3")
		link := filepath.Join(e.Runtime, "cave-tools")
		writeFileT(t, link, "file")
		env := e.Env
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		defer gp.close()
		defer bp.close()
		rg := gp.call("ensure_socket_dir", map[string]any{"has_key": true, "key": "abc"})
		rb := bp.call("ensure_socket_dir", map[string]any{"has_key": true, "key": "abc"})
		// Both must fail (ok=false). Error text from mkdir may differ in errno (EEXIST vs ENOTDIR) - compare & report.
		cmpExact(t, "existing-file error strings", rg, rb)
		if rg.OK {
			t.Fatal("expected error on existing non-dir socket dir")
		}
	})
	t.Run("unsafe-xdg-parent-file", func(t *testing.T) {
		e := newIsolatedEnv(t, "ens4")
		blocked := filepath.Join(e.Root, "blocked-file")
		writeFileT(t, blocked, "x")
		env := e.With(map[string]string{"XDG_RUNTIME_DIR": blocked})
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		defer gp.close()
		defer bp.close()
		rg := gp.call("ensure_socket_dir", map[string]any{"has_key": true, "key": "abc"})
		rb := bp.call("ensure_socket_dir", map[string]any{"has_key": true, "key": "abc"})
		cmpExact(t, "blocked parent errors", rg, rb)
		if rg.OK {
			t.Fatal("expected failure on blocked XDG_RUNTIME_DIR")
		}
	})
}

// Fake control daemon helper matching control_test.go startFakeDaemon.
type fakeControl struct {
	listener net.Listener
	wg       sync.WaitGroup
}

func startFakeControl(t *testing.T, socketPath string, reply func(conn net.Conn, id int, method string) bool) *fakeControl {
	t.Helper()
	os.Remove(socketPath)
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o700); err != nil {
		t.Fatalf("mkdir socket dir: %v", err)
	}
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("listen %s: %v", socketPath, err)
	}
	f := &fakeControl{listener: ln}
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			f.wg.Add(1)
			go func(conn net.Conn) {
				defer f.wg.Done()
				defer conn.Close()
				scanner := bufio.NewScanner(conn)
				scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
				for scanner.Scan() {
					var request struct {
						ID     int    `json:"id"`
						Method string `json:"method"`
					}
					if json.Unmarshal(scanner.Bytes(), &request) != nil {
						continue
					}
					if !reply(conn, request.ID, request.Method) {
						return
					}
				}
			}(conn)
		}
	}()
	return f
}

func (f *fakeControl) close() {
	f.listener.Close()
	os.Remove(f.listener.Addr().String())
	f.wg.Wait()
}

type controlOut struct {
	Code int64  `json:"code"`
	Out  string `json:"out"`
}

type controlCase struct {
	name  string
	reply func(conn net.Conn, id int, method string) bool
	calls []map[string]any
}

func TestControlStatusAndStopParity(t *testing.T) {
	cases := []controlCase{
		{
			name: "status-running",
			reply: func(conn net.Conn, id int, method string) bool {
				if method == "hello" {
					fmt.Fprint(conn, `{"id":1,"result":{"pid":4321,"buildId":"feedface"}}`+"\n")
				}
				return true
			},
			calls: []map[string]any{{"fn": "daemon_status", "args": map[string]any{}}, {"fn": "rpc", "args": map[string]any{"method": "hello"}}},
		},
		{
			name: "status-running-missing-fields",
			reply: func(conn net.Conn, id int, method string) bool {
				if method == "hello" {
					fmt.Fprint(conn, `{"id":1,"result":{}}`+"\n")
				}
				return true
			},
			calls: []map[string]any{{"fn": "daemon_status", "args": map[string]any{}}},
		},
		{
			name: "status-error-reply-not-running",
			reply: func(conn net.Conn, id int, method string) bool {
				if method == "hello" {
					fmt.Fprint(conn, `{"id":1,"error":"nope"}`+"\n")
				}
				return true
			},
			calls: []map[string]any{{"fn": "daemon_status", "args": map[string]any{}}},
		},
		{
			name: "status-result-null",
			reply: func(conn net.Conn, id int, method string) bool {
				if method == "hello" {
					fmt.Fprint(conn, `{"id":1,"result":null}`+"\n")
				}
				return true
			},
			calls: []map[string]any{{"fn": "daemon_status", "args": map[string]any{}}},
		},
		{
			name: "status-skips-malformed",
			reply: func(conn net.Conn, id int, method string) bool {
				if method == "hello" {
					fmt.Fprint(conn, "not json\n"+
						`{"id":"1","result":{"pid":9}}`+"\n"+
						`{"id":1.0,"result":{"pid":9}}`+"\n"+
						`{"id":1e0,"result":{"pid":9}}`+"\n"+
						`{"id":1,"result":{"pid":1.5}}`+"\n"+
						`{"id":1,"result":[]}`+"\n"+
						`{"id":1,"result":{"pid":9223372036854775808}}`+"\n"+
						`{"id":2,"result":{"pid":999,"buildId":"wrong"}}`+"\n")
					fmt.Fprint(conn, `{"id":1,"result":{"pid":42,"buildId":"b<x>"}}`+"\n")
				}
				return true
			},
			calls: []map[string]any{{"fn": "daemon_status", "args": map[string]any{}}, {"fn": "rpc", "args": map[string]any{"method": "hello"}}},
		},
		{
			name: "status-very-long-build-line",
			reply: func(conn net.Conn, id int, method string) bool {
				if method == "hello" {
					longB := strings.Repeat("Z", 200000)
					fmt.Fprint(conn, `{"id":1,"result":{"pid":7,"buildId":"`+longB+`"}}`+"\n")
				}
				return true
			},
			calls: []map[string]any{{"fn": "daemon_status", "args": map[string]any{}}},
		},
		{
			name: "stop-ok",
			reply: func(conn net.Conn, id int, method string) bool {
				switch method {
				case "hello":
					fmt.Fprint(conn, `{"id":1,"result":{"pid":1,"buildId":"b"}}`+"\n")
				case "shutdown":
					fmt.Fprint(conn, `{"id":2,"result":{"ok":true}}`+"\n")
					return false
				}
				return true
			},
			calls: []map[string]any{{"fn": "daemon_stop", "args": map[string]any{}}, {"fn": "rpc", "args": map[string]any{"method": "shutdown"}}},
		},
		{
			name: "stop-result-empty-object",
			reply: func(conn net.Conn, id int, method string) bool {
				if method == "shutdown" {
					fmt.Fprint(conn, `{"id":2,"result":{}}`+"\n")
				}
				return true
			},
			calls: []map[string]any{{"fn": "daemon_stop", "args": map[string]any{}}},
		},
		{
			name: "stop-error-reply",
			reply: func(conn net.Conn, id int, method string) bool {
				if method == "shutdown" {
					fmt.Fprint(conn, `{"id":2,"error":"cannot"}`+"\n")
				}
				return true
			},
			calls: []map[string]any{{"fn": "daemon_stop", "args": map[string]any{}}},
		},
		{
			name: "stop-wrong-id-then-right",
			reply: func(conn net.Conn, id int, method string) bool {
				if method == "shutdown" {
					fmt.Fprint(conn, `{"id":1,"result":{"ok":true}}`+"\n"+`{"id":null}`+"\n"+`{"id":2,"result":{"ok":true}}`+"\n")
				}
				return true
			},
			calls: []map[string]any{{"fn": "daemon_stop", "args": map[string]any{}}, {"fn": "rpc", "args": map[string]any{"method": "shutdown"}}},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newIsolatedEnv(t, "ctrl")
			env := e.Env
			path := computeEnvString(t, env, "socket_path", nil)
			runOne := func(impl string) []probeResp {
				f := startFakeControl(t, path, c.reply)
				defer f.close()
				var out []probeResp
				if impl == "go" {
					p := newGoOps(t, env)
					for _, call := range c.calls {
						out = append(out, p.call(call["fn"].(string), argMapAny(call, "args")))
					}
					p.close()
				} else {
					p := newBloodProbe(t, env)
					for _, call := range c.calls {
						out = append(out, p.call(call["fn"].(string), argMapAny(call, "args")))
					}
					p.close()
				}
				return out
			}
			gres := runOne("go")
			bres := runOne("blood")
			for i := range c.calls {
				cmpExact(t, fmt.Sprintf("%s call %d", c.name, i), gres[i], bres[i])
			}
			if c.name == "status-running" {
				var co controlOut
				if err := json.Unmarshal(gres[0].Result, &co); err != nil {
					t.Fatalf("decode status result: %v", err)
				}
				want := "running pid 4321 build feedface socket " + path + "\n"
				if co.Code != 0 || co.Out != want {
					t.Fatalf("unexpected status: %+v want out %q", co, want)
				}
			}
		})
	}
}

func TestControlNotRunningAndTimeoutParity(t *testing.T) {
	t.Run("not-running-both", func(t *testing.T) {
		e := newIsolatedEnv(t, "ctrlnr")
		env := e.Env
		gp := newGoOps(t, env)
		bp := newBloodProbe(t, env)
		defer gp.close()
		defer bp.close()
		g1, b1 := gp.call("daemon_status", map[string]any{}), bp.call("daemon_status", map[string]any{})
		cmpExact(t, "status not running", g1, b1)
		g2, b2 := gp.call("daemon_stop", map[string]any{}), bp.call("daemon_stop", map[string]any{})
		cmpExact(t, "stop not running", g2, b2)
	})

	t.Run("missing-dist-error-text", func(t *testing.T) {
		e := newIsolatedEnv(t, "ctrldist")
		// Point hint to nonexistent dir and cwd to isolated work dir with no dist anywhere above.
		env := e.With(map[string]string{"CAVE_TOOLS_GO_DIST_DIR": filepath.Join(e.Root, "missing-dist")})
		gp := newGoOpsInDir(t, env, e.Work)
		bp := newBloodProbeInDir(t, env, e.Work)
		defer gp.close()
		defer bp.close()
		for _, fn := range []string{"daemon_status", "daemon_stop", "rpc", "build_id", "daemon_key"} {
			args := map[string]any{}
			if fn == "rpc" {
				args["method"] = "hello"
			}
			g := gp.call(fn, args)
			b := bp.call(fn, args)
			cmpExact(t, "missing dist "+fn, g, b)
			if g.OK {
				t.Fatalf("expected error for %s with missing dist", fn)
			}
		}
	})

	t.Run("silent-server-2s-timeout", func(t *testing.T) {
		e := newIsolatedEnv(t, "ctrlto")
		env := e.Env
		path := computeEnvString(t, env, "socket_path", nil)
		runOne := func(impl string) (probeResp, time.Duration) {
			f := startFakeControl(t, path, func(conn net.Conn, id int, method string) bool {
				return true // stay silent, keep connection open
			})
			defer f.close()
			t0 := time.Now()
			var r probeResp
			if impl == "go" {
				p := newGoOps(t, env)
				r = p.call("daemon_status", map[string]any{})
				p.close()
			} else {
				p := newBloodProbe(t, env)
				r = p.call("daemon_status", map[string]any{})
				p.close()
			}
			return r, time.Since(t0)
		}
		gr, gdur := runOne("go")
		br, bdur := runOne("blood")
		cmpExact(t, "silent status result", gr, br)
		if gdur < 1900*time.Millisecond || bdur < 1900*time.Millisecond {
			t.Fatalf("timeout returned too early: go=%v blood=%v", gdur, bdur)
		}
		if gdur > 4500*time.Millisecond || bdur > 4500*time.Millisecond {
			t.Fatalf("timeout took too long: go=%v blood=%v", gdur, bdur)
		}
		t.Logf("timeout durations: go=%v blood=%v", gdur, bdur)
	})
}
