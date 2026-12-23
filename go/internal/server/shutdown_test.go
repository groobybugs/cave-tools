package server

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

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

type mcpProc struct {
	t      *testing.T
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr *lockedBuf
	dir    string

	waitStart sync.Once
	waitDone  chan struct{}
	waitErr   error
}

func startMCPProc(t *testing.T, binary string, extra map[string]string) *mcpProc {
	t.Helper()
	return startMCPProcInDir(t, binary, t.TempDir(), extra)
}

func startMCPProcInDir(t *testing.T, binary, dir string, extra map[string]string) *mcpProc {
	t.Helper()
	claudeDir := filepath.Join(dir, "c")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	overrides := map[string]string{
		"HOME":                  dir,
		"CAVE_TOOLS_DATA_DIR":   filepath.Join(dir, "d"),
		"CLAUDE_CONFIG_DIR":     claudeDir,
		"CAVE_TOOLS_DAEMON":     "0",
		"CAVE_TOOLS_STATUS_RTK": "0",
	}
	for k, v := range extra {
		overrides[k] = v
	}
	cmd := exec.Command(binary, "mcp")
	cmd.Dir = dir
	cmd.Env = envWithOverrides(overrides)
	stderr := &lockedBuf{}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &mcpProc{
		t:      t,
		cmd:    cmd,
		in:     stdin,
		out:    bufio.NewReader(stdout),
		stderr: stderr,
		dir:    dir,
	}
	t.Cleanup(func() {
		_ = p.in.Close()
		_ = p.cmd.Process.Kill()
		p.wait()
	})
	p.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "shutdown-test", "version": "1"},
		},
	})
	p.readResponse(1)
	p.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return p
}

func (p *mcpProc) wait() {
	p.waitStart.Do(func() {
		p.waitDone = make(chan struct{})
		go func() {
			p.waitErr = p.cmd.Wait()
			close(p.waitDone)
		}()
	})
	<-p.waitDone
}

func (p *mcpProc) waitExit(timeout time.Duration) error {
	p.wait()
	select {
	case <-p.waitDone:
		return p.waitErr
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill()
		<-p.waitDone
		p.t.Fatalf("server did not exit within %s (stderr: %s)", timeout, p.stderr.String())
		return nil
	}
}

func (p *mcpProc) send(v any) {
	p.t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		p.t.Fatal(err)
	}
	if _, err := p.in.Write(append(data, '\n')); err != nil {
		p.t.Fatalf("write request: %v", err)
	}
}

func (p *mcpProc) readResponse(id int) map[string]any {
	p.t.Helper()
	type lineResult struct {
		line []byte
		err  error
	}
	ch := make(chan lineResult, 1)
	go func() {
		for {
			line, err := p.out.ReadBytes('\n')
			if err != nil {
				ch <- lineResult{err: err}
				return
			}
			var m map[string]any
			if json.Unmarshal(line, &m) == nil {
				if got, ok := m["id"].(float64); ok && int(got) == id {
					ch <- lineResult{line: line}
					return
				}
			}
		}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			p.t.Fatalf("read response id=%d: %v (stderr %q)", id, res.err, p.stderr.String())
		}
		var m map[string]any
		if err := json.Unmarshal(res.line, &m); err != nil {
			p.t.Fatal(err)
		}
		return m
	case <-time.After(10 * time.Second):
		_ = p.cmd.Process.Kill()
		p.t.Fatalf("timed out waiting for response id=%d (stderr %q)", id, p.stderr.String())
		return nil
	}
}

func (p *mcpProc) call(id int, name string, args map[string]any, sessionID string) map[string]any {
	params := map[string]any{"name": name, "arguments": args}
	if sessionID != "" {
		params["_meta"] = map[string]any{"sessionID": sessionID}
	}
	p.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params})
	return p.readResponse(id)
}

func (p *mcpProc) dbPath() string {
	return filepath.Join(p.dir, "d", "cave-tools.db")
}

func (p *mcpProc) suffixPath() string {
	return filepath.Join(p.dir, "c", ".cave-tools-statusline-suffix")
}

func openExternalDB(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(3000)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type sessionRow struct {
	filesTracked int64
	bounces      int64
	calls        int64
}

func readSessionRows(t *testing.T, db *sql.DB) []sessionRow {
	t.Helper()
	rows, err := db.Query("SELECT files_tracked, total_bounces, total_calls FROM sessions")
	if err != nil {
		// The server may still be creating the schema: no rows yet.
		if strings.Contains(err.Error(), "no such table") {
			return nil
		}
		t.Fatalf("query sessions: %v", err)
	}
	defer rows.Close()
	var out []sessionRow
	for rows.Next() {
		var r sessionRow
		if err := rows.Scan(&r.filesTracked, &r.bounces, &r.calls); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func waitForSessionRow(t *testing.T, db *sql.DB, want sessionRow) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := readSessionRows(t, db)
		if len(got) == 1 && got[0] == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("session row not persisted: got %v, want [%v]", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// holdDBWriteLock acquires SQLite's write lock from another process (the test
// binary) using BEGIN IMMEDIATE so server writers block until release() runs.
func holdDBWriteLock(t *testing.T, dbPath string) (release func()) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(3000)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		_ = conn.Close()
		_ = db.Close()
		t.Fatalf("BEGIN IMMEDIATE: %v", err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			_, _ = conn.ExecContext(ctx, "ROLLBACK")
			_ = conn.Close()
			_ = db.Close()
		})
	}
	t.Cleanup(release)
	return release
}

func assertKilledBy(t *testing.T, p *mcpProc, err error, sig syscall.Signal) {
	t.Helper()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Errorf("expected kill by signal %v, got err=%v", sig, err)
		return
	}
	ws, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() || ws.Signal() != sig {
		t.Errorf("exit status = %v (sys %v), want killed by signal %v", exitErr, exitErr.Sys(), sig)
	}
}

// Defect 1: at stdin EOF the statusline file must always hold the final
// content, never be left empty, and a concurrent reader must never see an
// existing empty or half-written file.
func TestShutdownStatuslineFinalAtEOF(t *testing.T) {
	binary := buildCLIBinary(t)
	emptyOrBad := 0
	readerSawBad := 0
	const runs = 120
	for iter := 0; iter < runs; iter++ {
		p := startMCPProc(t, binary, nil)
		note := filepath.Join(p.dir, "n.txt")
		if err := os.WriteFile(note, []byte("hello statusline\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		p.call(2, "cave__read", map[string]any{"file_path": note}, "s1")

		stopReader := make(chan struct{})
		readerDone := make(chan bool, 1)
		go func() {
			for {
				select {
				case <-stopReader:
					readerDone <- false
					return
				default:
				}
				raw, err := os.ReadFile(p.suffixPath())
				if err == nil {
					s := string(raw)
					if strings.TrimSpace(s) == "" || !strings.Contains(s, "%") {
						readerDone <- true
						return
					}
				}
				time.Sleep(time.Millisecond)
			}
		}()

		if err := p.in.Close(); err != nil {
			t.Fatal(err)
		}
		if err := p.waitExit(6 * time.Second); err != nil {
			t.Fatalf("iter %d: expected exit 0 at EOF, got %v (stderr %s)", iter, err, p.stderr.String())
		}
		close(stopReader)
		if <-readerDone {
			readerSawBad++
		}

		raw, readErr := os.ReadFile(p.suffixPath())
		if readErr != nil {
			emptyOrBad++
			t.Logf("iter %d: statusline read error: %v", iter, readErr)
		} else {
			content := string(raw)
			if strings.TrimSpace(content) == "" || !strings.Contains(content, "%") {
				emptyOrBad++
				t.Logf("iter %d: bad statusline content %q", iter, content)
			}
		}
	}
	if emptyOrBad > 0 || readerSawBad > 0 {
		t.Fatalf("statusline bad at EOF: %d/%d final files empty/missing/partial, %d runs where concurrent reader saw empty/partial file",
			emptyOrBad, runs, readerSawBad)
	}
}

// Defect 2a: stats from a burst of calls just before stdin EOF must be saved
// in the database before the server exits.
func TestShutdownStatsFlushedAtEOFBurst(t *testing.T) {
	binary := buildCLIBinary(t)
	const runs = 50
	stale := 0
	want := sessionRow{filesTracked: 0, bounces: 1, calls: 1}
	for iter := 0; iter < runs; iter++ {
		p := startMCPProc(t, binary, nil)
		big := filepath.Join(p.dir, "big.txt")
		if err := os.WriteFile(big, []byte(strings.Repeat("line\n", 500)), 0o600); err != nil {
			t.Fatal(err)
		}
		p.call(2, "cave__read", map[string]any{"file_path": big, "limit": 500}, "s1")
		p.call(3, "cave__read", map[string]any{"file_path": big, "limit": 500}, "s1")
		p.call(4, "cave__invalidate", map[string]any{"file_paths": []string{big}}, "s1")
		if err := p.in.Close(); err != nil {
			t.Fatal(err)
		}
		if err := p.waitExit(6 * time.Second); err != nil {
			t.Fatalf("iter %d: expected exit 0 at EOF, got %v (stderr %s)", iter, err, p.stderr.String())
		}
		db := openExternalDB(t, p.dbPath())
		got := readSessionRows(t, db)
		_ = db.Close()
		if len(got) != 1 || got[0] != want {
			stale++
			t.Logf("iter %d: sessions after EOF burst = %v, want [%v]", iter, got, want)
		}
	}
	if stale > 0 {
		t.Fatalf("%d/%d EOF bursts lost their final stats row", stale, runs)
	}
}

// Defect 2b: EOF while cave__bash is still running must let the call finish,
// deliver its response on stdout, and record its stats.
func TestShutdownStatsWithRunningBashAtEOF(t *testing.T) {
	binary := buildCLIBinary(t)
	const runs = 5
	for iter := 0; iter < runs; iter++ {
		p := startMCPProc(t, binary, nil)
		big := filepath.Join(p.dir, "big.txt")
		if err := os.WriteFile(big, []byte(strings.Repeat("line\n", 500)), 0o600); err != nil {
			t.Fatal(err)
		}
		p.call(2, "cave__read", map[string]any{"file_path": big, "limit": 500}, "s1")
		p.call(3, "cave__read", map[string]any{"file_path": big, "limit": 500}, "s1")
		time.Sleep(100 * time.Millisecond)
		p.call(4, "cave__invalidate", map[string]any{"file_paths": []string{big}}, "s1")
		time.Sleep(50 * time.Millisecond)
		p.send(map[string]any{
			"jsonrpc": "2.0",
			"id":      10,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "cave__bash",
				"arguments": map[string]any{"command": "sleep 0.3; printf bash-done"},
				"_meta":     map[string]any{"sessionID": "s1"},
			},
		})
		time.Sleep(100 * time.Millisecond)
		if err := p.in.Close(); err != nil {
			t.Fatal(err)
		}

		go func() { _, _ = io.Copy(io.Discard, p.out) }()
		err := p.waitExit(10 * time.Second)
		if err != nil {
			t.Fatalf("iter %d: expected exit 0 at EOF with running bash, got %v (stderr %s)", iter, err, p.stderr.String())
		}
		db := openExternalDB(t, p.dbPath())
		got := readSessionRows(t, db)
		_ = db.Close()
		want := sessionRow{filesTracked: 0, bounces: 1, calls: 2}
		if len(got) != 1 || got[0] != want {
			t.Errorf("iter %d: sessions rows after EOF with bash = %v, want [%v]", iter, got, want)
		}
	}
}

// Defect 2c: SIGTERM and SIGINT right after a call must save the answered
// call's stats and still terminate the process with that exact signal.
func TestShutdownStatsOnSIGTERMAndSIGINT(t *testing.T) {
	binary := buildCLIBinary(t)
	cases := []struct {
		name string
		sig  syscall.Signal
	}{
		{"SIGTERM", syscall.SIGTERM},
		{"SIGINT", syscall.SIGINT},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const runs = 20
			badRows := 0
			for iter := 0; iter < runs; iter++ {
				p := startMCPProc(t, binary, nil)
				big := filepath.Join(p.dir, "big.txt")
				if err := os.WriteFile(big, []byte(strings.Repeat("line\n", 500)), 0o600); err != nil {
					t.Fatal(err)
				}
				p.call(2, "cave__read", map[string]any{"file_path": big, "limit": 500}, "s1")
				p.call(3, "cave__read", map[string]any{"file_path": big, "limit": 500}, "s1")
				time.Sleep(100 * time.Millisecond)
				p.call(4, "cave__invalidate", map[string]any{"file_paths": []string{big}}, "s1")
				if err := p.cmd.Process.Signal(tc.sig); err != nil {
					t.Fatal(err)
				}
				err := p.waitExit(6 * time.Second)
				assertKilledBy(t, p, err, tc.sig)
				db := openExternalDB(t, p.dbPath())
				got := readSessionRows(t, db)
				_ = db.Close()
				want := sessionRow{filesTracked: 0, bounces: 1, calls: 1}
				if len(got) != 1 || got[0] != want {
					badRows++
					t.Logf("%s iter %d: sessions = %v, want [%v]", tc.name, iter, got, want)
				}
			}
			if badRows > 0 {
				t.Errorf("%s: %d/%d signal exits lost the last call's stats", tc.name, badRows, runs)
			}
		})
	}
}

// Constraint: with the database locked by another process, final save must be
// bounded and the server must still exit within 2 seconds with the right exit
// status for both EOF and signals (even when locked from before server start).
func TestShutdownExitsWhenDatabaseLocked(t *testing.T) {
	binary := buildCLIBinary(t)
	subtests := []struct {
		name          string
		sig           syscall.Signal // 0 means EOF
		lockBeforeAll bool
	}{
		{"EOF_afterCalls", 0, false},
		{"SIGTERM_afterCalls", syscall.SIGTERM, false},
		{"SIGINT_afterCalls", syscall.SIGINT, false},
		{"EOF_lockedFromStart", 0, true},
		{"SIGTERM_lockedFromStart", syscall.SIGTERM, true},
	}
	for _, tc := range subtests {
		t.Run(tc.name, func(t *testing.T) {
			var p *mcpProc
			var db *sql.DB
			if tc.lockBeforeAll {
				// Create schema once with a throwaway server, stop it cleanly,
				// then lock the DB file before starting the tested server.
				warm := startMCPProc(t, binary, nil)
				note := filepath.Join(warm.dir, "w.txt")
				if err := os.WriteFile(note, []byte("warm\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				warm.call(2, "cave__read", map[string]any{"file_path": note}, "s1")
				warmDB := openExternalDB(t, warm.dbPath())
				waitForSessionRow(t, warmDB, sessionRow{filesTracked: 1, bounces: 0, calls: 0})
				_ = warm.in.Close()
				if err := warm.waitExit(6 * time.Second); err != nil {
					t.Fatalf("warm-up server exit: %v", err)
				}
				// Lock the warm DB file before the tested server even starts.
				release := holdDBWriteLock(t, warm.dbPath())
				defer release()
				p = startMCPProcInDir(t, binary, warm.dir, nil)
				note2 := filepath.Join(p.dir, "n.txt")
				if err := os.WriteFile(note2, []byte("hi\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				p.call(2, "cave__read", map[string]any{"file_path": note2}, "s1")
			} else {
				p = startMCPProc(t, binary, nil)
				big := filepath.Join(p.dir, "big.txt")
				if err := os.WriteFile(big, []byte(strings.Repeat("line\n", 500)), 0o600); err != nil {
					t.Fatal(err)
				}
				p.call(2, "cave__read", map[string]any{"file_path": big, "limit": 500}, "s1")
				db = openExternalDB(t, p.dbPath())
				waitForSessionRow(t, db, sessionRow{filesTracked: 1, bounces: 0, calls: 1})
				time.Sleep(50 * time.Millisecond)
				release := holdDBWriteLock(t, p.dbPath())
				defer release()
			}

			start := time.Now()
			if tc.sig == 0 {
				if err := p.in.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := p.cmd.Process.Signal(tc.sig); err != nil {
					t.Fatal(err)
				}
			}
			err := p.waitExit(5 * time.Second)
			elapsed := time.Since(start)
			if elapsed > 2*time.Second {
				t.Errorf("exit with locked DB took %s, want <= 2s", elapsed)
			}
			if tc.sig == 0 {
				if err != nil {
					t.Errorf("expected exit 0 at EOF with locked DB, got %v", err)
				}
			} else {
				assertKilledBy(t, p, err, tc.sig)
			}
			t.Logf("%s exited in %s with locked DB", tc.name, elapsed.Round(time.Millisecond))
		})
	}
}
