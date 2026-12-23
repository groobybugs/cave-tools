//go:build parityblood

package daemonparity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeStats struct {
	Conns            int
	Hello            int
	List             int
	Call             int
	Cancel           int
	CancelTargets    []int
	CallIDs          []int
	CancelFirstMatch bool
	Requests         int
}

type clientFake struct {
	ln     net.Listener
	mu     sync.Mutex
	conns  map[net.Conn]bool
	connsN int
	reqs   []map[string]any
	callN  int
	closed bool
	wg     sync.WaitGroup
}

type fakeConfig struct {
	name string
	// templates use {ID} placeholder replaced with request id JSON.
	onHello            string
	onList             string
	onCall             string
	onCallNth          map[int]string // specific 1-based call number -> raw write template (or special "DROP")
	dropOnNth          map[int]bool
	sleepOnCallMS      int
	neverReply         bool
	neverReplyOnCall   bool
	sleepOnHelloMS     int
	closeAfterHello    bool
	sleepReverseBaseMS int
	sleepReverseStepMS int
	echoArgsText       bool
}

func defaultFakeHello() string {
	return `{"id":{ID},"result":{"buildId":"test","pid":1}}` + "\n"
}

func (f *clientFake) nextCallNum() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callN++
	return f.callN
}

func (f *clientFake) stats() fakeStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := fakeStats{Conns: f.connsN, Requests: len(f.reqs)}
	var cancelTargets []int
	var callIDs []int
	for _, r := range f.reqs {
		m, _ := r["method"].(string)
		switch m {
		case "hello":
			out.Hello++
		case "list":
			out.List++
		case "call":
			out.Call++
			if idf, ok := r["id"].(float64); ok {
				callIDs = append(callIDs, int(idf))
			}
		case "cancel":
			out.Cancel++
			if tf, ok := r["targetId"].(float64); ok {
				cancelTargets = append(cancelTargets, int(tf))
			}
		}
	}
	out.CancelTargets = cancelTargets
	out.CallIDs = callIDs
	if len(cancelTargets) > 0 && len(callIDs) > 0 && cancelTargets[0] == callIDs[0] {
		out.CancelFirstMatch = true
	}
	return out
}

func (f *clientFake) close() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	ln := f.ln
	for c := range f.conns {
		_ = c.Close()
	}
	f.mu.Unlock()
	_ = ln.Close()
	addr := ln.Addr().String()
	_ = os.Remove(addr)
	f.wg.Wait()
}

func startClientFake(t *testing.T, env map[string]string, cfg fakeConfig) *clientFake {
	t.Helper()
	path := computeEnvString(t, env, "socket_path", nil)
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("fake listen %s: %v", path, err)
	}
	f := &clientFake{ln: ln, conns: map[net.Conn]bool{}}
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			if f.closed {
				f.mu.Unlock()
				_ = c.Close()
				return
			}
			f.conns[c] = true
			f.connsN++
			f.mu.Unlock()
			f.wg.Add(1)
			go f.serve(c, cfg)
		}
	}()
	return f
}

func (f *clientFake) serve(conn net.Conn, cfg fakeConfig) {
	defer f.wg.Done()
	defer func() {
		f.mu.Lock()
		delete(f.conns, conn)
		f.mu.Unlock()
		_ = conn.Close()
	}()

	reader := bufio.NewReaderSize(conn, 256*1024)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		var req map[string]any
		if json.Unmarshal([]byte(line), &req) != nil {
			continue
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, req)
		f.mu.Unlock()

		idRaw, _ := json.Marshal(req["id"])
		idStr := string(idRaw)
		render := func(tmpl string) string {
			return strings.ReplaceAll(tmpl, "{ID}", idStr)
		}
		method, _ := req["method"].(string)

		if cfg.neverReply {
			continue
		}

		switch method {
		case "hello":
			if cfg.sleepOnHelloMS > 0 {
				time.Sleep(time.Duration(cfg.sleepOnHelloMS) * time.Millisecond)
			}
			tmpl := cfg.onHello
			if tmpl == "" {
				tmpl = defaultFakeHello()
			}
			if _, err := io.WriteString(conn, render(tmpl)); err != nil {
				return
			}
			if cfg.closeAfterHello {
				return
			}
		case "list":
			tmpl := cfg.onList
			if tmpl != "" {
				if _, err := io.WriteString(conn, render(tmpl)); err != nil {
					return
				}
			}
		case "call":
			callNum := f.nextCallNum()
			if cfg.dropOnNth[callNum] {
				return
			}
			if cfg.neverReplyOnCall {
				continue
			}
			if cfg.sleepOnCallMS > 0 {
				time.Sleep(time.Duration(cfg.sleepOnCallMS) * time.Millisecond)
			}
			if cfg.sleepReverseBaseMS > 0 {
				ms := cfg.sleepReverseBaseMS - (callNum-1)*cfg.sleepReverseStepMS
				if ms > 0 {
					time.Sleep(time.Duration(ms) * time.Millisecond)
				}
			}
			if cfg.onCallNth != nil {
				if tmpl, ok := cfg.onCallNth[callNum]; ok {
					if tmpl == "DROP" {
						return
					}
					if _, err := io.WriteString(conn, render(tmpl)); err != nil {
						return
					}
					continue
				}
			}
			if cfg.echoArgsText {
				txt := ""
				if am, ok := req["args"].(map[string]any); ok {
					txt, _ = am["text"].(string)
				}
				tb, _ := json.Marshal(map[string]any{"content": []map[string]any{{"type": "text", "text": "r:" + txt}}})
				msg := fmt.Sprintf(`{"id":%s,"result":%s}`+"\n", idStr, string(tb))
				if _, err := io.WriteString(conn, msg); err != nil {
					return
				}
				continue
			}
			if cfg.onCall != "" {
				if _, err := io.WriteString(conn, render(cfg.onCall)); err != nil {
					return
				}
			}
		case "cancel":
			// Recorded in f.reqs; no reply for fire-and-forget cancel from client.
		}
	}
}

func runScenarioOneShot(t *testing.T, clientLang string, env map[string]string, spec map[string]any) []scenarioStepOut {
	t.Helper()
	dir, err := os.MkdirTemp(shortBase, "sc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sp := filepath.Join(dir, "scenario.json")
	raw, _ := json.Marshal(spec)
	if err := os.WriteFile(sp, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	runEnv := cloneMap(env)
	runEnv["CAVE_TOOLS_DAEMON_SCENARIO_FILE"] = sp
	delete(runEnv, "DAEMON_PARITY_ROLE")
	var p *bgProc
	if clientLang == "go" {
		runEnv["DAEMON_PARITY_ROLE"] = "scenario"
		p = startBgProc(t, os.Args[0], nil, runEnv, env["HOME"])
	} else {
		p = startBgProc(t, bloodProbeBin, nil, runEnv, env["HOME"])
	}
	if _, ok := p.wait(60 * time.Second); !ok {
		p.killIfRunning()
		t.Fatalf("%s scenario timed out\nstderr: %s\nstdout: %s", clientLang, p.errBuf.String(), truncateStr(p.out.String(), 500))
	}
	if code := p.exitCode(); code != 0 {
		t.Fatalf("%s scenario exited %d\nstderr: %s\nstdout: %s", clientLang, code, p.errBuf.String(), truncateStr(p.out.String(), 800))
	}
	var out []scenarioStepOut
	if err := json.Unmarshal([]byte(p.out.String()), &out); err != nil {
		t.Fatalf("unmarshal %s scenario out: %v\nout: %s", clientLang, err, truncateStr(p.out.String(), 500))
	}
	return out
}

var (
	pidDigitsRe    = regexp.MustCompile(`\|pid=[0-9]+\|`)
	clientIDMaskRe = regexp.MustCompile(`client=c[0-9a-f]{12}`)
)

func normToolResultJSON(raw json.RawMessage, normEcho bool) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "null"
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return "BADJSON:" + string(raw)
	}
	if c, ok := m["content"]; !ok || c == nil {
		if ok {
			m["content"] = []any{}
		}
	}
	if normEcho {
		if content, ok := m["content"].([]any); ok {
			for _, b := range content {
				if bm, ok := b.(map[string]any); ok {
					if txt, ok := bm["text"].(string); ok {
						txt = pidDigitsRe.ReplaceAllString(txt, "|pid=<CPID>|")
						txt = clientIDMaskRe.ReplaceAllString(txt, "client=<CID>")
						bm["text"] = txt
					}
				}
			}
		}
	}
	if meta, ok := m["_meta"]; ok {
		if mm, ok := meta.(map[string]any); ok && len(mm) == 0 {
			delete(m, "_meta")
		}
	}
	return canonValue(m)
}

func normToolsJSON(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "null"
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var ts []any
	if err := dec.Decode(&ts); err != nil {
		return "BADTOOLS:" + string(raw)
	}
	if ts == nil {
		ts = []any{}
	}
	return canonValue(ts)
}

func compareScenarioOuts(t *testing.T, label string, g, b []scenarioStepOut, normEcho bool) {
	t.Helper()
	if len(g) != len(b) {
		t.Fatalf("%s: scenario step count mismatch go=%d blood=%d", label, len(g), len(b))
	}
	for i := range g {
		gi, bi := g[i], b[i]
		if gi.Op != bi.Op || gi.Sent != bi.Sent || gi.Failed != bi.Failed || gi.Error != bi.Error || gi.Nil != bi.Nil || gi.ClientID != bi.ClientID {
			t.Fatalf("%s step %d scalar fields differ:\n  go:    %+v\n  blood: %+v", label, i, gi, bi)
		}
		gr := normToolResultJSON(gi.Result, normEcho)
		br := normToolResultJSON(bi.Result, normEcho)
		if gr != br {
			t.Fatalf("%s step %d result differs:\n  go:    %s\n  blood: %s", label, i, truncateStr(gr, 600), truncateStr(br, 600))
		}
		gt := normToolsJSON(gi.Tools)
		bt := normToolsJSON(bi.Tools)
		if gt != bt {
			t.Fatalf("%s step %d tools differ:\n  go:    %s\n  blood: %s", label, i, truncateStr(gt, 600), truncateStr(bt, 600))
		}
	}
}

func assertStatsEqual(t *testing.T, label string, g, b fakeStats) {
	t.Helper()
	if g.Conns != b.Conns || g.Hello != b.Hello || g.List != b.List || g.Call != b.Call || g.Cancel != b.Cancel || g.CancelFirstMatch != b.CancelFirstMatch {
		t.Fatalf("%s fake stats differ: go=%+v blood=%+v", label, g, b)
	}
}
