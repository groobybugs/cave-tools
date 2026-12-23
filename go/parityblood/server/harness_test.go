//go:build parityblood

package server

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// side is one isolated implementation sandbox. root contains home, data,
// claude, cwd, run and tmp, so normalizing root normalizes every side path.
type side struct {
	label  string
	binary string
	root   string
	home   string
	data   string
	claude string
	cwd    string
	runDir string
	tmp    string
}

func newSide(t *testing.T, label, binary string) *side {
	t.Helper()
	base, err := os.MkdirTemp("", "cave-server-parity-"+label+"-")
	if err != nil {
		t.Fatalf("mktemp side: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	s := &side{
		label:  label,
		binary: binary,
		root:   base,
		home:   filepath.Join(base, "home"),
		data:   filepath.Join(base, "data"),
		claude: filepath.Join(base, "claude"),
		cwd:    filepath.Join(base, "cwd"),
		runDir: filepath.Join(base, "run"),
		tmp:    filepath.Join(base, "tmp"),
	}
	for _, dir := range []string{s.home, s.data, s.claude, s.cwd, s.runDir, s.tmp} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	return s
}

func (s *side) writeCWD(rel, content string) string {
	full := filepath.Join(s.cwd, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		panic(err)
	}
	return full
}

func cleanEnv(extra map[string]string) map[string]string {
	env := map[string]string{
		"PATH":    os.Getenv("PATH"),
		"TMPDIR":  os.Getenv("TMPDIR"),
		"LANG":    "C.UTF-8",
		"LC_ALL":  "C.UTF-8",
		"TZ":      "UTC",
		"SHELL":   "/bin/sh",
		"USER":    os.Getenv("USER"),
		"LOGNAME": os.Getenv("LOGNAME"),
	}
	if env["TMPDIR"] == "" {
		env["TMPDIR"] = "/tmp"
	}
	for key, value := range extra {
		env[key] = value
	}
	return env
}

func (s *side) baseEnv(extra map[string]string) map[string]string {
	merged := map[string]string{
		"CAVE_TOOLS_DATA_DIR":   s.data,
		"CLAUDE_CONFIG_DIR":     s.claude,
		"XDG_RUNTIME_DIR":       s.runDir,
		"HOME":                  s.home,
		"TMPDIR":                s.tmp,
		"CAVE_TOOLS_DAEMON":     "0",
		"CAVE_TOOLS_STATUS_RTK": "0",
		"CAVE_TOOLS_ERROR_LOG":  "1",
	}
	for key, value := range extra {
		merged[key] = value
	}
	return cleanEnv(merged)
}

func flattenEnv(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	flat := make([]string, 0, len(keys))
	for _, key := range keys {
		flat = append(flat, key+"="+env[key])
	}
	return flat
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type procStatus struct {
	Signaled bool
	Signal   syscall.Signal
	ExitCode int
}

func (s procStatus) String() string {
	if s.Signaled {
		return fmt.Sprintf("signal %s (shell code %d)", signalName(s.Signal), s.ExitCode)
	}
	return fmt.Sprintf("exit %d", s.ExitCode)
}

func signalName(sig syscall.Signal) string {
	switch sig {
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGKILL:
		return "SIGKILL"
	default:
		return sig.String()
	}
}

type serverProc struct {
	label   string
	side    *side
	cmd     *exec.Cmd
	stdin   *os.File
	lines   chan string
	outDone chan struct{}
	exited  chan struct{}
	waitErr error
	errBuf  *syncBuf

	writeMu     sync.Mutex
	stdinClosed bool
}

func startServer(t *testing.T, s *side, args []string, extra map[string]string) *serverProc {
	t.Helper()
	cmd := exec.Command(s.binary, args...)
	cmd.Dir = s.cwd
	cmd.Env = flattenEnv(s.baseEnv(extra))

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("%s stdin pipe: %v", s.label, err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		t.Fatalf("%s stdout pipe: %v", s.label, err)
	}
	errBuf := &syncBuf{}
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = errBuf

	if err := cmd.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		t.Fatalf("start %s (%s %v): %v", s.label, s.binary, args, err)
	}
	_ = inR.Close()
	_ = outW.Close()

	p := &serverProc{
		label:   s.label,
		side:    s,
		cmd:     cmd,
		stdin:   inW,
		lines:   make(chan string, 65536),
		outDone: make(chan struct{}),
		exited:  make(chan struct{}),
		errBuf:  errBuf,
	}
	go func() {
		defer close(p.outDone)
		defer close(p.lines)
		defer func() { _ = outR.Close() }()
		reader := bufio.NewReaderSize(outR, 1024*1024)
		for {
			line, err := reader.ReadString('\n')
			if len(line) > 0 {
				line = strings.TrimSuffix(line, "\n")
				line = strings.TrimSuffix(line, "\r")
				if line != "" {
					p.lines <- line
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		p.waitErr = cmd.Wait()
		close(p.exited)
	}()
	t.Cleanup(func() {
		p.cleanup()
	})
	return p
}

func (p *serverProc) cleanup() {
	select {
	case <-p.exited:
		_ = p.stdin.Close()
		return
	default:
	}
	_ = p.closeStdin()
	_ = p.cmd.Process.Signal(syscall.SIGKILL)
	select {
	case <-p.exited:
	case <-time.After(2 * time.Second):
	}
}

func (p *serverProc) writeRaw(data []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.stdinClosed {
		return io.ErrClosedPipe
	}
	_, err := p.stdin.Write(data)
	return err
}

func (p *serverProc) writeString(data string) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.stdinClosed {
		return io.ErrClosedPipe
	}
	_, err := io.WriteString(p.stdin, data)
	return err
}

func (p *serverProc) closeStdin() error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.stdinClosed {
		return nil
	}
	p.stdinClosed = true
	return p.stdin.Close()
}

func (p *serverProc) sendJSON(t *testing.T, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	data = append(data, '\n')
	if err := p.writeRaw(data); err != nil {
		t.Fatalf("%s write: %v", p.label, err)
	}
}

var errRecvTimeout = errors.New("timeout waiting for stdout line")

func (p *serverProc) recv(timeout time.Duration) (string, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case line, ok := <-p.lines:
		if !ok {
			return "", io.EOF
		}
		return line, nil
	case <-timer.C:
		return "", errRecvTimeout
	}
}

func (p *serverProc) recvLine(t *testing.T, timeout time.Duration) string {
	t.Helper()
	line, err := p.recv(timeout)
	if err != nil {
		t.Fatalf("%s recv (%v): %v; stderr=%q", p.label, timeout, err, p.errBuf.String())
	}
	return line
}

func (p *serverProc) initialize(t *testing.T) string {
	t.Helper()
	p.sendJSON(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "parity", "version": "1"},
		},
	})
	return p.recvLine(t, 5*time.Second)
}

func (p *serverProc) status() procStatus {
	err := p.waitErr
	if err == nil {
		return procStatus{ExitCode: 0}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return procStatus{Signaled: true, Signal: ws.Signal(), ExitCode: 128 + int(ws.Signal())}
		}
		return procStatus{ExitCode: exitErr.ExitCode()}
	}
	return procStatus{ExitCode: -1}
}

func (p *serverProc) waitExit(t *testing.T, timeout time.Duration) procStatus {
	t.Helper()
	select {
	case <-p.exited:
	case <-time.After(timeout):
		t.Fatalf("%s did not exit within %v; stderr=%q", p.label, timeout, p.errBuf.String())
	}
	status := p.status()
	select {
	case <-p.outDone:
	case <-time.After(2 * time.Second):
	}
	return status
}

// allLines drains lines not already consumed. It is called after waitExit,
// when the stdout reader is normally closed; the timeout tolerates a child
// that still holds the pipe open.
func (p *serverProc) allLines() []string {
	var out []string
	for {
		select {
		case line, ok := <-p.lines:
			if !ok {
				return out
			}
			out = append(out, line)
		case <-p.outDone:
			for line := range p.lines {
				out = append(out, line)
			}
			return out
		case <-time.After(200 * time.Millisecond):
			return out
		}
	}
}

func (p *serverProc) stderr() string { return p.errBuf.String() }

type sideSnapshot struct {
	status  procStatus
	stdout  []string
	stderr  string
	db      []string
	metrics []string
}

func snapshotOf(t *testing.T, p *serverProc) sideSnapshot {
	t.Helper()
	return sideSnapshot{
		status:  p.status(),
		stdout:  p.allLines(),
		stderr:  p.stderr(),
		db:      snapshotDB(t, p.side),
		metrics: readMetricLines(t, p.side),
	}
}

// --- normalization ---------------------------------------------------------

var (
	reJobTaskID = regexp.MustCompile(`j[0-9a-z]{10,}\.[0-9a-f]{64}`)
	reCaveTask  = regexp.MustCompile(`cave-[0-9a-f]{32}`)
	reUUID      = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	reJobID     = regexp.MustCompile(`\bj[0-9a-z]{10,}\b`)
	reISO8601   = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z`)
	reTTL       = regexp.MustCompile(`"ttlMs":[0-9]+`)
	rePIDJSON   = regexp.MustCompile(`"pid":[0-9]+`)
	rePIDText   = regexp.MustCompile(`pid: [0-9]+`)
	reProcFD    = regexp.MustCompile(`/proc/[0-9]+/fd`)
	rePipeNum   = regexp.MustCompile(`pipe:\[[0-9]+\]`)
	reDate      = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	reMetricTs  = regexp.MustCompile(`"ts":[0-9]+`)
	reMetricMs  = regexp.MustCompile(`"ms":[^,}]+`)
	reMetricLag = regexp.MustCompile(`"lagMs":[^,}]+`)
)

func normalizeText(s *side, text string) string {
	out := strings.ReplaceAll(text, s.root, "<SIDE>")
	out = reJobTaskID.ReplaceAllString(out, "<JOBTASK>")
	out = reCaveTask.ReplaceAllString(out, "cave-<TASK>")
	out = reUUID.ReplaceAllString(out, "<UUID>")
	out = reISO8601.ReplaceAllString(out, "<TIME>")
	out = reTTL.ReplaceAllString(out, `"ttlMs":<TTL>`)
	out = rePIDJSON.ReplaceAllString(out, `"pid":<PID>`)
	out = rePIDText.ReplaceAllString(out, "pid: <PID>")
	out = reProcFD.ReplaceAllString(out, "/proc/<PID>/fd")
	out = rePipeNum.ReplaceAllString(out, "pipe:[<ID>]")
	out = reJobID.ReplaceAllString(out, "<JOB>")
	return out
}

func compareText(t *testing.T, label string, goSide, bloodSide *side, goText, bloodText string) {
	t.Helper()
	gn := normalizeText(goSide, goText)
	bn := normalizeText(bloodSide, bloodText)
	if gn != bn {
		t.Fatalf("%s differs\n--- go ---\n%s\n--- blood ---\n%s", label, gn, bn)
	}
}

func compareStringSlices(t *testing.T, label string, goSide, bloodSide *side, goItems, bloodItems []string) {
	t.Helper()
	g := make([]string, len(goItems))
	for i, item := range goItems {
		g[i] = normalizeText(goSide, item)
	}
	b := make([]string, len(bloodItems))
	for i, item := range bloodItems {
		b[i] = normalizeText(bloodSide, item)
	}
	if !reflect.DeepEqual(g, b) {
		t.Fatalf("%s differ\n--- go ---\n%s\n--- blood ---\n%s", label, strings.Join(g, "\n"), strings.Join(b, "\n"))
	}
}

func compareStatus(t *testing.T, label string, goStatus, bloodStatus procStatus) {
	t.Helper()
	if goStatus != bloodStatus {
		t.Fatalf("%s status differs: go=%s blood=%s", label, goStatus, bloodStatus)
	}
}

func compareSnapshots(t *testing.T, goSnap, bloodSnap sideSnapshot, goSide, bloodSide *side) {
	t.Helper()
	compareStatus(t, "exit status", goSnap.status, bloodSnap.status)
	compareText(t, "stderr", goSide, bloodSide, goSnap.stderr, bloodSnap.stderr)
	compareStringSlices(t, "stdout", goSide, bloodSide, goSnap.stdout, bloodSnap.stdout)
	compareStringSlices(t, "database", goSide, bloodSide, goSnap.db, bloodSnap.db)
	compareStringSlices(t, "call metrics", goSide, bloodSide, goSnap.metrics, bloodSnap.metrics)
}

// --- SQLite helpers --------------------------------------------------------

func openSQLite(path string) (*sql.DB, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(5000)"
	return sql.Open("sqlite", dsn)
}

var (
	dbTimeCols = map[string]bool{
		"session_start": true, "updated_at": true, "ended_at": true,
		"last_read_at": true, "started_at": true, "created_at": true,
	}
)

func normalizeDBValue(s *side, column string, value any) any {
	if value == nil {
		return nil
	}
	if column == "pid" {
		return "<PID>"
	}
	if dbTimeCols[column] {
		return "<TIME>"
	}
	switch v := value.(type) {
	case []byte:
		return normalizeText(s, string(v))
	case string:
		return normalizeText(s, v)
	case int64:
		return v
	case float64:
		return v
	case bool:
		return v
	default:
		return normalizeText(s, fmt.Sprint(v))
	}
}

func snapshotDB(t *testing.T, s *side) []string {
	t.Helper()
	dbPath := filepath.Join(s.data, "cave-tools.db")
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return []string{"<no-database>"}
	}
	db, err := openSQLite(dbPath)
	if err != nil {
		return []string{"<open-error: " + err.Error() + ">"}
	}
	defer db.Close()

	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return []string{"<schema-error: " + err.Error() + ">"}
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	_ = rows.Close()

	var lines []string
	for _, table := range tables {
		q, err := db.Query("SELECT * FROM " + table)
		if err != nil {
			lines = append(lines, table+": <query-error: "+err.Error()+">")
			continue
		}
		cols, err := q.Columns()
		if err != nil {
			_ = q.Close()
			t.Fatalf("columns %s: %v", table, err)
		}
		lines = append(lines, table+": "+strings.Join(cols, ","))
		var rowLines []string
		for q.Next() {
			values := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := q.Scan(ptrs...); err != nil {
				t.Fatalf("scan %s: %v", table, err)
			}
			normalized := make([]any, len(cols))
			for i, col := range cols {
				normalized[i] = normalizeDBValue(s, col, values[i])
			}
			encoded, err := json.Marshal(normalized)
			if err != nil {
				t.Fatalf("marshal row %s: %v", table, err)
			}
			rowLines = append(rowLines, table+": "+string(encoded))
		}
		if err := q.Err(); err != nil {
			rowLines = append(rowLines, table+": <rows-error: "+err.Error()+">")
		}
		_ = q.Close()
		sort.Strings(rowLines)
		lines = append(lines, rowLines...)
	}
	return lines
}

func queryInt(t *testing.T, dbPath, query string) (int64, error) {
	t.Helper()
	db, err := openSQLite(dbPath)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var value int64
	if err := db.QueryRow(query).Scan(&value); err != nil {
		return 0, err
	}
	return value, nil
}

func waitStatsSettled(t *testing.T, s *side) {
	t.Helper()
	dbPath := filepath.Join(s.data, "cave-tools.db")
	deadline := time.Now().Add(5 * time.Second)
	var sessions, bounces, toolRows, registryRows, tracked int64
	var lastErr error
	for {
		db, err := openSQLite(dbPath)
		if err == nil {
			err1 := db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessions)
			err2 := db.QueryRow("SELECT COALESCE(SUM(total_bounces), 0) FROM sessions").Scan(&bounces)
			err3 := db.QueryRow("SELECT COUNT(*) FROM tool_stats").Scan(&toolRows)
			err4 := db.QueryRow("SELECT COUNT(*) FROM read_registry WHERE hash IS NOT NULL").Scan(&registryRows)
			// The invalidation leaves no tracked file: zero proves its own save landed.
			err5 := db.QueryRow("SELECT COALESCE(SUM(files_tracked), 0) FROM sessions").Scan(&tracked)
			_ = db.Close()
			lastErr = errors.Join(err1, err2, err3, err4, err5)
			if lastErr == nil && sessions >= 1 && bounces >= 1 && toolRows >= 1 && registryRows >= 1 && tracked == 0 {
				return
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s stats did not settle: sessions=%d bounces=%d toolRows=%d registryRows=%d err=%v",
				s.label, sessions, bounces, toolRows, registryRows, lastErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitJobFinished(t *testing.T, s *side, jobID string) {
	t.Helper()
	resultPath := filepath.Join(s.data, "jobs", jobID+".result.json")
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(resultPath)
		if err == nil && len(data) > 0 {
			var record map[string]any
			if json.Unmarshal(data, &record) == nil {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s job %s did not finish", s.label, jobID)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// --- metrics helpers -------------------------------------------------------

func metricFiles(s *side) []string {
	dir := filepath.Join(s.data, "metrics")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

func readMetricLines(t *testing.T, s *side) []string {
	t.Helper()
	dir := filepath.Join(s.data, "metrics")
	var out []string
	for _, name := range metricFiles(s) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read metrics %s: %v", name, err)
		}
		label := reDate.ReplaceAllString(name, "<DATE>")
		for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
			if line == "" {
				continue
			}
			norm := reMetricTs.ReplaceAllString(line, `"ts":<TIME>`)
			norm = reMetricMs.ReplaceAllString(norm, `"ms":<MS>`)
			norm = reMetricLag.ReplaceAllString(norm, `"lagMs":<MS>`)
			// Each runtime writes its own name; anything else fails.
			own := `"runtime":"` + s.label + `"`
			if strings.Count(norm, own) != 1 {
				t.Fatalf("%s metric line lacks %s: %s", s.label, own, norm)
			}
			norm = strings.Replace(norm, own, `"runtime":<OWN>`, 1)
			out = append(out, label+":"+norm)
		}
	}
	return out
}

func readMetricRecords(t *testing.T, s *side) []map[string]any {
	t.Helper()
	dir := filepath.Join(s.data, "metrics")
	var out []map[string]any
	for _, name := range metricFiles(s) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read metrics %s: %v", name, err)
		}
		for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
			if line == "" {
				continue
			}
			var record map[string]any
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				t.Fatalf("parse metric line %q: %v", line, err)
			}
			out = append(out, record)
		}
	}
	return out
}

func waitMetricCount(t *testing.T, s *side, want int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		records := readMetricRecords(t, s)
		if len(records) >= want {
			return records
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s metrics count = %d, want %d", s.label, len(records), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func requireMetrics(t *testing.T, s *side, records []map[string]any, tool string, ok bool, event string) {
	t.Helper()
	if len(records) != 1 {
		t.Fatalf("%s metrics = %#v, want one record", s.label, records)
	}
	record := records[0]
	if got, _ := record["tool"].(string); tool == "" {
		if _, present := record["tool"]; present {
			t.Fatalf("%s metric tool = %v, want omitted", s.label, record["tool"])
		}
	} else if got != tool {
		t.Fatalf("%s metric tool = %q, want %q", s.label, got, tool)
	}
	if got, _ := record["ok"].(bool); got != ok {
		t.Fatalf("%s metric ok = %v, want %v", s.label, record["ok"], ok)
	}
	if got, _ := record["event"].(string); got != event {
		t.Fatalf("%s metric event = %q, want %q", s.label, got, event)
	}
	if got, _ := record["runtime"].(string); got != s.label {
		t.Fatalf("%s metric runtime = %q, want %s", s.label, got, s.label)
	}
	if got, _ := record["host"].(string); got != "unknown" {
		t.Fatalf("%s metric host = %q, want unknown", s.label, got)
	}
}
