//go:build parityblood

package serverpoolparity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

type testCall struct {
	id     int
	name   string
	args   map[string]any
	cancel bool
}

func buildMixedCalls(workspace, slowURL string) []testCall {
	abs := func(rel string) string { return filepath.Join(workspace, rel) }
	calls := make([]testCall, 0, 32)
	id := 100
	add := func(name string, args map[string]any) {
		calls = append(calls, testCall{id: id, name: name, args: args})
		id++
	}
	add("cave__grep", map[string]any{"pattern": "needle", "path": abs("readonly/a.txt")})
	add("cave__grep", map[string]any{"pattern": "alpha", "path": abs("readonly/a.txt")})
	add("cave__grep", map[string]any{"pattern": "beta", "path": abs("readonly/a.txt")})
	add("cave__grep", map[string]any{"pattern": "NEEDLE", "path": abs("readonly/sub/c.txt"), "ignoreCase": true})
	add("cave__grep", map[string]any{"pattern": "needle deep", "path": abs("readonly/sub/c.txt"), "literal": true, "limit": 2})
	add("cave__grep", map[string]any{"pattern": "needle", "path": abs("readonly/a.txt"), "context": 1})

	for _, pattern := range []string{"*.txt", "*.md", "**/*.txt", "c.txt", "*.txt", "*.txt"} {
		add("cave__find", map[string]any{"pattern": pattern, "path": abs("readonly")})
	}
	for i := 0; i < 4; i++ {
		add("cave__ls", map[string]any{"path": abs("readonly"), "limit": 20, "offset": i + 1})
	}
	for i := 0; i < 4; i++ {
		add("cave__edit", map[string]any{
			"file_path":  abs(fmt.Sprintf("edit-%d.txt", i)),
			"old_string": fmt.Sprintf("old value %d", i),
			"new_string": fmt.Sprintf("new value %d", i),
		})
	}
	for i := 0; i < 4; i++ {
		add("cave__write", map[string]any{
			"file_path": abs(fmt.Sprintf("written-%d.txt", i)),
			"content":   fmt.Sprintf("written content %d\n", i),
		})
	}
	for i := 0; i < 4; i++ {
		add("cave__webfetch", map[string]any{
			"url":            fmt.Sprintf("%s/fast?i=%d", slowURL, i),
			"timeout":        10,
			"redact_secrets": false,
		})
	}
	slow := []struct {
		path string
		tag  string
	}{
		{"/slow-headers", "h1"},
		{"/slow-headers", "h2"},
		{"/slow-body", "b1"},
		{"/slow-body", "b2"},
	}
	for _, s := range slow {
		calls = append(calls, testCall{
			id:     id,
			name:   "cave__webfetch",
			args:   map[string]any{"url": slowURL + s.path + "?tag=" + s.tag, "timeout": 10, "redact_secrets": false},
			cancel: true,
		})
		id++
	}
	return calls
}

type runResult struct {
	initLine  string
	listLine  string
	responses map[int]string
	stderr    string
	exitCode  int
	elapsed   time.Duration
	maxRSSKB  int64
	liveKeys  int64
	liveProg  int64
	endKeys   int64
	endProg   int64
}

func decodeID(t *testing.T, msg map[string]any) int {
	t.Helper()
	v, ok := msg["id"]
	if !ok {
		return 0
	}
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("non-numeric response id %#v", v)
	}
	return int(f)
}

func runScenario(t *testing.T, label string, slow *httptestServer, tracker *slowTracker, workspace, root, marker string, wantStats bool) runResult {
	t.Helper()
	setupWorkspace(t, workspace)
	var bin string
	var args []string
	if label == "go" {
		bin = os.Args[0]
		args = []string{"-test.run=TestServerPoolHelperNoop"}
	} else {
		bin = bloodServerBin
	}
	proc := startServer(t, label, bin, args, workspace, root, marker)
	stopRSS := sampleRSS(proc.cmd.Process.Pid)

	proc.sendJSON(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-11-25",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "serverpool", "version": "1.0"},
		},
	})
	initMsg := proc.recvJSON(t, 5*time.Second)
	if decodeID(t, initMsg) != 1 {
		t.Fatalf("%s initialize id = %#v", label, initMsg["id"])
	}
	initLine := responseLine(t, initMsg)

	proc.sendJSON(t, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{}})
	listMsg := proc.recvJSON(t, 5*time.Second)
	if decodeID(t, listMsg) != 2 {
		t.Fatalf("%s tools/list id = %#v", label, listMsg["id"])
	}
	listLine := responseLine(t, listMsg)

	calls := buildMixedCalls(workspace, slow.URL())
	if len(calls) != 32 {
		t.Fatalf("mixed calls = %d, want 32", len(calls))
	}
	slowCh := tracker.reset()
	for _, call := range calls {
		proc.sendJSON(t, map[string]any{
			"jsonrpc": "2.0",
			"id":      call.id,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      call.name,
				"arguments": call.args,
				"_meta":     map[string]any{"progressToken": fmt.Sprintf("tok-%d", call.id)},
			},
		})
	}
	// Wait until all four slow HTTP requests are observed in the right state,
	// then cancel those four calls while they are still in flight.
	wantedTags := map[string]bool{"h1": true, "h2": true, "b1": true, "b2": true}
	seenTags := map[string]bool{}
	deadline := time.After(5 * time.Second)
	for len(seenTags) < len(wantedTags) {
		select {
		case tag := <-slowCh:
			if wantedTags[tag] {
				seenTags[tag] = true
			}
		case <-deadline:
			t.Fatalf("%s timed out waiting for slow requests; saw %v; stderr=%s", label, seenTags, proc.stderr.String())
		}
	}
	// The server has written the headers, but each client still has to read
	// them; the error text depends on that, so give both sides time.
	time.Sleep(250 * time.Millisecond)
	for _, call := range calls {
		if call.cancel {
			proc.sendJSON(t, map[string]any{
				"jsonrpc": "2.0",
				"method":  "notifications/cancelled",
				"params":  map[string]any{"requestId": call.id},
			})
		}
	}

	responses := map[int]string{}
	expected := map[int]bool{}
	for _, call := range calls {
		expected[call.id] = true
	}
	readDeadline := time.After(6 * time.Second)
	for len(responses) < len(expected) {
		lineCh := make(chan string, 1)
		okCh := make(chan bool, 1)
		go func() { line, ok := proc.recvRaw(6 * time.Second); lineCh <- line; okCh <- ok }()
		select {
		case <-readDeadline:
			t.Fatalf("%s timed out reading responses: got %d/%d; stderr=%s", label, len(responses), len(expected), proc.stderr.String())
		case ok := <-okCh:
			if !ok {
				t.Fatalf("%s stdout closed early: got %d/%d; stderr=%s", label, len(responses), len(expected), proc.stderr.String())
			}
			line := <-lineCh
			var msg map[string]any
			if err := json.Unmarshal([]byte(line), &msg); err != nil {
				t.Fatalf("%s invalid response JSON %q: %v", label, line, err)
			}
			id := decodeID(t, msg)
			if id == 0 {
				continue
			}
			responses[id] = line
		}
	}

	var liveKeys, liveProg int64
	if wantStats {
		proc.sendJSON(t, map[string]any{
			"jsonrpc": "2.0",
			"id":      999,
			"method":  "ping",
			"params":  map[string]any{"_meta": map[string]any{"serverpool_stats": true}},
		})
		statsMsg := proc.recvJSON(t, 5*time.Second)
		result, ok := statsMsg["result"].(map[string]any)
		if !ok {
			t.Fatalf("%s stats response = %#v", label, statsMsg)
		}
		liveKeys = int64(result["keys"].(float64))
		liveProg = int64(result["progress"].(float64))
		if liveKeys != 0 || liveProg != 0 {
			t.Fatalf("%s live keys=%d progress=%d after calls", label, liveKeys, liveProg)
		}
	}

	code, elapsed, _ := proc.closeAndWait(t, 5*time.Second)
	maxRSS := stopRSS()
	stderr := proc.stderr.String()
	if code != 0 {
		t.Fatalf("%s exit code=%d stderr=%s", label, code, stderr)
	}
	var endKeys, endProg int64
	if wantStats {
		endKeys, endProg = parseServerpoolStats(t, stderr)
		if endKeys != 0 || endProg != 0 {
			t.Fatalf("%s final keys=%d progress=%d stderr=%s", label, endKeys, endProg, stderr)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if survivors := scanMarkerProcesses(marker); len(survivors) > 0 {
		t.Fatalf("%s leftover child processes: %v", label, survivors)
	}
	return runResult{
		initLine:  initLine,
		listLine:  listLine,
		responses: responses,
		stderr:    stderr,
		exitCode:  code,
		elapsed:   elapsed,
		maxRSSKB:  maxRSS,
		liveKeys:  liveKeys,
		liveProg:  liveProg,
		endKeys:   endKeys,
		endProg:   endProg,
	}
}

func TestServerPoolMixedParity(t *testing.T) {
	slow, tracker := newSlowServer(t)
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	marker := fmt.Sprintf("serverpool-mixed-%d", os.Getpid())
	goRes := runScenario(t, "go", slow, tracker, workspace, filepath.Join(base, "go"), marker+"-go", false)
	goTree := snapshotWorkspace(t, workspace)
	bloodRes := runScenario(t, "blood", slow, tracker, workspace, filepath.Join(base, "blood"), marker+"-blood", true)
	bloodTree := snapshotWorkspace(t, workspace)

	if goRes.initLine != bloodRes.initLine {
		if canonicalJSON(t, goRes.initLine) != canonicalJSON(t, bloodRes.initLine) {
			t.Fatalf("initialize mismatch\n go:    %s\n blood: %s", goRes.initLine, bloodRes.initLine)
		}
	}
	var goList, bloodList struct {
		Result struct {
			Tools []map[string]any `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(goRes.listLine), &goList); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(bloodRes.listLine), &bloodList); err != nil {
		t.Fatal(err)
	}
	goByName := map[string]string{}
	for _, tool := range goList.Result.Tools {
		name, _ := tool["name"].(string)
		if b, err := json.Marshal(tool); err == nil {
			goByName[name] = string(b)
		}
	}
	if len(bloodList.Result.Tools) != 6 {
		t.Fatalf("blood tools/list has %d tools, want 6", len(bloodList.Result.Tools))
	}
	for _, tool := range bloodList.Result.Tools {
		name, _ := tool["name"].(string)
		want, ok := goByName[name]
		if !ok {
			t.Fatalf("go server missing tool %s", name)
		}
		got, _ := json.Marshal(tool)
		if string(got) != want {
			t.Fatalf("tool %s definition mismatch\n go:    %s\n blood: %s", name, want, string(got))
		}
	}

	for id, goLine := range goRes.responses {
		bloodLine, ok := bloodRes.responses[id]
		if !ok {
			t.Fatalf("blood missing response id %d (go=%s)", id, goLine)
		}
		if canonicalJSON(t, goLine) != canonicalJSON(t, bloodLine) {
			t.Fatalf("response id %d mismatch\n go:    %s\n blood: %s", id, goLine, bloodLine)
		}
	}
	if len(bloodRes.responses) != len(goRes.responses) {
		t.Fatalf("response count go=%d blood=%d", len(goRes.responses), len(bloodRes.responses))
	}
	if !reflect.DeepEqual(goTree, bloodTree) {
		t.Fatalf("workspace tree mismatch after mixed calls\ngo=%v\nblood=%v", goTree, bloodTree)
	}
	if bloodRes.liveKeys != 0 || bloodRes.liveProg != 0 || bloodRes.endKeys != 0 || bloodRes.endProg != 0 {
		t.Fatalf("blood keys did not return to zero: live=(%d,%d) end=(%d,%d)", bloodRes.liveKeys, bloodRes.liveProg, bloodRes.endKeys, bloodRes.endProg)
	}
	t.Logf("mixed: go exit=%d elapsed=%v rss=%dKB; blood exit=%d elapsed=%v rss=%dKB keys=0 progress=0",
		goRes.exitCode, goRes.elapsed, goRes.maxRSSKB, bloodRes.exitCode, bloodRes.elapsed, bloodRes.maxRSSKB)
	if bloodRes.maxRSSKB <= 0 || bloodRes.maxRSSKB > 300*1024 {
		t.Fatalf("blood memory not bounded: max RSS %d KB", bloodRes.maxRSSKB)
	}
}

func TestServerPoolClosedConnectionCancels(t *testing.T) {
	slow, tracker := newSlowServer(t)
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	marker := fmt.Sprintf("serverpool-close-%d", os.Getpid())

	runClose := func(label string, wantStats bool) (int, time.Duration, int64, int64) {
		setupWorkspace(t, workspace)
		var bin string
		var args []string
		if label == "go" {
			bin = os.Args[0]
			args = []string{"-test.run=TestServerPoolHelperNoop"}
		} else {
			bin = bloodServerBin
		}
		proc := startServer(t, label, bin, args, workspace, filepath.Join(base, label), marker+"-"+label)
		proc.sendJSON(t, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params": map[string]any{
				"protocolVersion": "2025-11-25",
				"capabilities":    map[string]any{},
				"clientInfo":      map[string]any{"name": "serverpool", "version": "1.0"},
			},
		})
		initMsg := proc.recvJSON(t, 5*time.Second)
		if decodeID(t, initMsg) != 1 {
			t.Fatalf("%s initialize failed", label)
		}
		slowCh := tracker.reset()
		urls := []string{
			slow.URL() + "/slow-headers?tag=ch1",
			slow.URL() + "/slow-headers?tag=ch2",
			slow.URL() + "/slow-body?tag=cb1",
			slow.URL() + "/slow-body?tag=cb2",
		}
		for i, url := range urls {
			proc.sendJSON(t, map[string]any{
				"jsonrpc": "2.0",
				"id":      200 + i,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      "cave__webfetch",
					"arguments": map[string]any{"url": url, "timeout": 10, "redact_secrets": false},
				},
			})
		}
		want := map[string]bool{"ch1": true, "ch2": true, "cb1": true, "cb2": true}
		seen := map[string]bool{}
		deadline := time.After(5 * time.Second)
		for len(seen) < len(want) {
			select {
			case tag := <-slowCh:
				if want[tag] {
					seen[tag] = true
				}
			case <-deadline:
				t.Fatalf("%s timed out waiting for slow requests; saw %v; stderr=%s", label, seen, proc.stderr.String())
			}
		}
		code, elapsed, _ := proc.closeAndWait(t, 5*time.Second)
		time.Sleep(50 * time.Millisecond)
		if survivors := scanMarkerProcesses(marker + "-" + label); len(survivors) > 0 {
			t.Fatalf("%s leftover child processes: %v", label, survivors)
		}
		var keys, prog int64
		if wantStats {
			if code != 0 {
				t.Fatalf("%s exit code=%d stderr=%s", label, code, proc.stderr.String())
			}
			keys, prog = parseServerpoolStats(t, proc.stderr.String())
			if keys != 0 || prog != 0 {
				t.Fatalf("%s final keys=%d progress=%d stderr=%s", label, keys, prog, proc.stderr.String())
			}
		}
		return code, elapsed, keys, prog
	}
	goCode, goElapsed, _, _ := runClose("go", false)
	bloodCode, bloodElapsed, keys, prog := runClose("blood", true)
	if goCode != bloodCode {
		t.Fatalf("closed-connection exit code go=%d blood=%d", goCode, bloodCode)
	}
	if goElapsed > 4*time.Second || bloodElapsed > 4*time.Second {
		t.Fatalf("closed-connection shutdown too slow: go=%v blood=%v", goElapsed, bloodElapsed)
	}
	t.Logf("closed-connection: go exit=%d elapsed=%v; blood exit=%d elapsed=%v keys=%d progress=%d", goCode, goElapsed, bloodCode, bloodElapsed, keys, prog)
}
