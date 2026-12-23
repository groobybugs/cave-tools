//go:build parityblood

package statuslineparity

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/statusline"
	"github.com/groobybugs/cave-tools/go/internal/storage"
	_ "modernc.org/sqlite"
)

var probeBin string

func findBlood() (string, error) {
	if v := os.Getenv("BLOOD_BIN"); v != "" {
		return v, nil
	}
	if v, err := exec.LookPath("blood"); err == nil {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(home, ".local", "blood", "blood")
	if _, err := os.Stat(candidate); err != nil {
		return "", fmt.Errorf("no BLOOD_BIN, no blood in PATH, and %s: %w", candidate, err)
	}
	return candidate, nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "blood", "cave", "package.blood")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("repository root not found")
		}
		dir = parent
	}
}

func TestMain(m *testing.M) {
	blood, err := findBlood()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tmp, err := os.MkdirTemp("", "statusline-parity-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin := filepath.Join(tmp, "statusline-probe")
	build := exec.Command(blood, "build", "probes/statusline.blood", "-o", bin)
	build.Dir = filepath.Join(root, "blood", "cave")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probe: %v\n%s\n", err, out)
		_ = os.RemoveAll(tmp)
		os.Exit(1)
	}
	probeBin = bin
	// Keep the Go reference off the developer's real data directory.
	goRoot, err := os.MkdirTemp("", "statusline-parity-go-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		_ = os.RemoveAll(tmp)
		os.Exit(1)
	}
	for _, pair := range [][2]string{
		{"HOME", filepath.Join(goRoot, "home")},
		{"CLAUDE_CONFIG_DIR", filepath.Join(goRoot, "cfg")},
		{"CAVE_TOOLS_DATA_DIR", filepath.Join(goRoot, "data")},
		{"CAVE_TOOLS_DAEMON", "0"},
	} {
		_ = os.MkdirAll(pair[1], 0o755)
		_ = os.Setenv(pair[0], pair[1])
	}
	code := m.Run()
	_ = os.RemoveAll(tmp)
	_ = os.RemoveAll(goRoot)
	os.Exit(code)
}

// filteredEnviron drops the variables each probe run sets explicitly.
func filteredEnviron(drop ...string) []string {
	out := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		keep := true
		for _, key := range drop {
			if strings.HasPrefix(entry, key+"=") {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, entry)
		}
	}
	return out
}

func withEnv(base []string, pairs ...string) []string {
	out := append([]string{}, base...)
	for i := 0; i+1 < len(pairs); i += 2 {
		prefix := pairs[i] + "="
		kept := out[:0]
		for _, entry := range out {
			if !strings.HasPrefix(entry, prefix) {
				kept = append(kept, entry)
			}
		}
		out = append(kept, prefix+pairs[i+1])
	}
	return out
}

var probeEnvKeys = []string{"HOME", "CLAUDE_CONFIG_DIR", "CAVE_TOOLS_DATA_DIR", "CAVE_TOOLS_DAEMON", "CAVE_TOOLS_ASCII", "CAVE_TOOLS_STATUSLINE_SAVINGS"}

type probeEnv struct {
	root   string
	home   string
	cfg    string
	data   string
	claude string
	env    []string
}

func newProbeEnv(t *testing.T) *probeEnv {
	t.Helper()
	root := t.TempDir()
	pe := &probeEnv{
		root:   root,
		home:   filepath.Join(root, "home"),
		cfg:    filepath.Join(root, "cfg"),
		data:   filepath.Join(root, "data"),
		claude: filepath.Join(root, "claude"),
	}
	for _, d := range []string{pe.home, pe.cfg, pe.data, pe.claude} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pe.env = withEnv(filteredEnviron(probeEnvKeys...),
		"HOME", pe.home,
		"CLAUDE_CONFIG_DIR", pe.claude,
		"CAVE_TOOLS_DATA_DIR", pe.data,
		"CAVE_TOOLS_DAEMON", "0",
	)
	return pe
}

type probeReply struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func replyRequest(fn string, args map[string]any) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	return map[string]any{"fn": fn, "args": args}
}

func runProbe(t *testing.T, env []string, reqs []map[string]any) []probeReply {
	t.Helper()
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	enc.SetEscapeHTML(false)
	for _, r := range reqs {
		if err := enc.Encode(r); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	cmd := exec.Command(probeBin)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(in.Bytes())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run probe: %v\nstderr:\n%s", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != len(reqs) {
		t.Fatalf("probe returned %d lines, want %d\nstdout:\n%s\nstderr:\n%s", len(lines), len(reqs), stdout.String(), stderr.String())
	}
	replies := make([]probeReply, 0, len(reqs))
	for _, line := range lines {
		var r probeReply
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("decode probe reply %q: %v", line, err)
		}
		if !r.OK {
			t.Fatalf("probe call failed: %s", r.Error)
		}
		replies = append(replies, r)
	}
	return replies
}

func runProbeOne(t *testing.T, env []string, fn string, args map[string]any) json.RawMessage {
	t.Helper()
	return runProbe(t, env, []map[string]any{replyRequest(fn, args)})[0].Result
}

func decodeValue(t *testing.T, raw json.RawMessage, into any) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}

func hexStr(s string) string { return hex.EncodeToString([]byte(s)) }

func hex64(x float64) string { return fmt.Sprintf("%016x", math.Float64bits(x)) }

func pushBool(b *strings.Builder, key string, v bool) {
	b.WriteString(key)
	b.WriteByte('=')
	if v {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte('|')
}

func pushI64(b *strings.Builder, key string, v int64) {
	fmt.Fprintf(b, "%s=%d|", key, v)
}

func pushF64(b *strings.Builder, key string, v float64) {
	fmt.Fprintf(b, "%s=%s|", key, hex64(v))
}

// summaryText mirrors cave.statusline.stp_summary_text exactly.
func summaryText(s statusline.Summary) string {
	var b strings.Builder
	pushBool(&b, "rtk", s.RtkAvailable)
	pushF64(&b, "red", s.ReductionPct)
	pushF64(&b, "hit", s.HitRatePct)
	pushI64(&b, "ch", s.CacheHits)
	pushI64(&b, "cm", s.CacheMisses)
	pushI64(&b, "ft", s.FilesTracked)
	pushI64(&b, "rr", s.RtkRewrites)
	pushI64(&b, "rw", s.RtkAlreadyWrapped)
	pushI64(&b, "rp", s.RtkPassthrough)
	pushI64(&b, "tc", s.TotalCalls)
	pushI64(&b, "raw", s.RawChars)
	pushI64(&b, "cmp", s.CompressedChars)
	pushI64(&b, "cs", s.CompressionSavedChars)
	pushI64(&b, "ds", s.DedupSavedChars)
	pushI64(&b, "sv", s.SavedChars)
	pushI64(&b, "tok", s.TokensSaved)
	pushI64(&b, "live", s.LiveSessions)
	pushI64(&b, "ended", s.EndedSessions)
	pushI64(&b, "vis", s.VisibleSessions)
	pushI64(&b, "lu", s.LastUpdate)
	pushBool(&b, "has", s.HasData)
	b.WriteString("budgets=")
	b.WriteString(budgetEntriesText(s.Budgets))
	b.WriteString("|by=")
	for _, tool := range s.ByTool {
		b.WriteString(hexStr(tool.Name))
		fmt.Fprintf(&b, ":%d,%d,%d;", tool.Calls, tool.RawChars, tool.SavedChars)
	}
	return b.String()
}

func budgetEntriesText(entries []statusline.BudgetEntry) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(hexStr(e.Name))
		b.WriteByte(':')
		b.WriteString(hex64(e.Value.MaxLines))
		b.WriteByte(',')
		b.WriteString(hex64(e.Value.HeadLines))
		b.WriteByte(',')
		b.WriteString(hex64(e.Value.TailLines))
		b.WriteByte(';')
	}
	return b.String()
}

// copyGoDBTo snapshots the Go process's database (with its WAL) into dir so
// the probe reads exactly the same rows.
func copyGoDBTo(t *testing.T, dir string) {
	t.Helper()
	src := storage.DBPath()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, sfx := range []string{"", "-wal"} {
		raw, err := os.ReadFile(src + sfx)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(src)+sfx), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func clearGoDB(t *testing.T) {
	t.Helper()
	_, _ = storage.ListSessionStats(true)
	conn, err := sql.Open("sqlite", storage.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, table := range []string{"sessions", "tool_stats", "bounce_stats", "read_registry", "lifetime_baseline", "meta", "jobs", "archive_meta"} {
		if _, err := conn.Exec("DELETE FROM " + table); err != nil {
			t.Fatalf("clear %s: %v", table, err)
		}
	}
}

// dumpStatusDB is the DB state the statusline aggregate can change: session
// rows (ended_at as a flag, since Go and the probe clock stamp different
// millisecond values) and the lifetime baseline.
func dumpStatusDB(t *testing.T, path string) string {
	t.Helper()
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	var out strings.Builder
	rows, err := conn.Query(`SELECT pid, ended_at IS NOT NULL, updated_at, cache_hits, cache_misses, files_tracked,
		total_calls, raw_chars, compressed_chars, compression_saved_chars, dedup_saved_chars, saved_chars,
		rtk_rewrites, rtk_already_wrapped, rtk_passthrough, budgets_json FROM sessions ORDER BY pid`)
	if err != nil {
		t.Fatalf("dump sessions: %v", err)
	}
	for rows.Next() {
		var pid, updated, hits, misses, files, calls, raw, comp, cs, ds, sv, rr, rw, rp int64
		var ended bool
		var budgets string
		if err := rows.Scan(&pid, &ended, &updated, &hits, &misses, &files, &calls, &raw, &comp, &cs, &ds, &sv, &rr, &rw, &rp, &budgets); err != nil {
			t.Fatalf("scan session: %v", err)
		}
		fmt.Fprintf(&out, "session\t%d\t%v\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%s\n",
			pid, ended, updated, hits, misses, files, calls, raw, comp, cs, ds, sv, rr, rw, rp, budgets)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("session rows: %v", err)
	}
	rows.Close()
	return out.String()
}
