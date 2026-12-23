//go:build parityblood

package dispatchparity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

type fileSnap struct {
	isDir  bool
	isLink bool
	mode   fs.FileMode
	data   []byte
}

type treeSnap map[string]fileSnap

func snapshotTree(root string) treeSnap {
	snap := treeSnap{}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		info, ierr := os.Lstat(path)
		if ierr != nil {
			return ierr
		}
		ent := fileSnap{mode: info.Mode().Perm()}
		switch {
		case info.IsDir():
			ent.isDir = true
		case info.Mode()&os.ModeSymlink != 0:
			ent.isLink = true
			target, _ := os.Readlink(path)
			ent.data = []byte(target)
		case info.Mode().IsRegular():
			b, _ := os.ReadFile(path)
			ent.data = b
		default:
			return nil
		}
		snap[rel] = ent
		return nil
	})
	return snap
}

// restoreTree restores directory contents in place WITHOUT deleting root
// itself, preserving root's inode as process cwd of bridge/probe children.
func restoreTree(root string, snap treeSnap) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(root, e.Name()))
	}
	keys := make([]string, 0, len(snap))
	for k := range snap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s := snap[k]
		if s.isDir {
			if err := os.MkdirAll(filepath.Join(root, k), 0o755); err != nil {
				return err
			}
		}
	}
	for _, k := range keys {
		s := snap[k]
		p := filepath.Join(root, k)
		if s.isDir {
			_ = os.Chmod(p, s.mode)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if s.isLink {
			if err := os.Symlink(string(s.data), p); err != nil {
				return err
			}
			continue
		}
		if err := os.WriteFile(p, s.data, os.FileMode(s.mode)); err != nil {
			return err
		}
	}
	return nil
}

func compareTreeSnaps(a, b treeSnap) error {
	if len(a) != len(b) {
		ka := make([]string, 0, len(a))
		kb := make([]string, 0, len(b))
		for k := range a {
			ka = append(ka, k)
		}
		for k := range b {
			kb = append(kb, k)
		}
		sort.Strings(ka)
		sort.Strings(kb)
		return fmt.Errorf("snapshot entry count differs: go=%d blood=%d\ngoKeys=%v\nbloodKeys=%v", len(a), len(b), ka, kb)
	}
	for k, sa := range a {
		sb, ok := b[k]
		if !ok {
			return fmt.Errorf("entry %q present only in Go", k)
		}
		if sa.isDir != sb.isDir || sa.isLink != sb.isLink || sa.mode != sb.mode || !bytes.Equal(sa.data, sb.data) {
			return fmt.Errorf("entry %q differs: go(mode=%v dir=%v len=%d) blood(mode=%v dir=%v len=%d)", k, sa.mode, sa.isDir, len(sa.data), sb.mode, sb.isDir, len(sb.data))
		}
	}
	return nil
}

func (p *pair) callSideLine(c *procClient, s *sideEnv, fn string, args map[string]any) (raw string, norm string, err error) {
	a := substituteTokens(args, s).(map[string]any)
	rawLine, err := c.call(fn, a)
	if err != nil {
		return "", "", err
	}
	return rawLine, p.normalizeSide(rawLine, s), nil
}

// compareIsolated runs one call on Go and one on Blood from the SAME initial
// filesystem state and compares both response and resulting file tree.
func (p *pair) compareIsolated(fn string, args map[string]any, normalizePaths bool) error {
	p.t.Helper()
	snap0 := snapshotTree(p.sharedCWD)
	gRaw, gn, gErr := p.callSideLine(p.goP, p.goEnv, fn, args)
	snapGo := snapshotTree(p.sharedCWD)
	if err := restoreTree(p.sharedCWD, snap0); err != nil {
		p.t.Fatalf("restore after go: %v", err)
	}
	bRaw, bn, bErr := p.callSideLine(p.bloodP, p.bloodEnv, fn, args)
	snapBlood := snapshotTree(p.sharedCWD)
	if err := restoreTree(p.sharedCWD, snap0); err != nil {
		p.t.Fatalf("restore after blood: %v", err)
	}
	p.compared++
	if gRaw != "" && gRaw == bRaw {
		p.rawEqual++
	}
	if gErr != nil || bErr != nil {
		return fmt.Errorf("%s transport error: go=%v blood=%v", fn, gErr, bErr)
	}
	if (normalizePaths && gn != bn) || (!normalizePaths && gRaw != bRaw) {
		return fmt.Errorf("PARITY MISMATCH fn=%s\nargs=%s\ngo  = %s\nblood= %s", fn, truncStr(mustJSON(args), 3000), truncStr(gn, 4000), truncStr(bn, 4000))
	}
	p.normEqual++
	if terr := compareTreeSnaps(snapGo, snapBlood); terr != nil {
		return fmt.Errorf("filesystem mismatch after %s: %v", fn, terr)
	}
	return nil
}

type tokenSpec struct {
	token string // e.g. "<HASH_A>"
	re    string // regexp applied to extracted text
	group int    // capture group (0 = whole match)
	which string // "text" (first text block of wire result) | "wire" | "error" | "line"
}

type seqStep struct {
	name          string
	fn            string
	args          map[string]any
	normalizePath bool
	extract       []tokenSpec
	sortWireLines bool
}

// canonicalWireLinesSorted canonicalizes a call_tool response line with the
// lines of every text block sorted lexicographically (used ONLY for multi-file
// directory grep where ripgrep's parallel traversal order is nondeterministic
// in Go itself — same rule as go/parityblood/search grepSearchesDirectory).
func canonicalWireLinesSorted(line string) string {
	var outer map[string]any
	if err := json.Unmarshal([]byte(line), &outer); err != nil {
		return line
	}
	res, ok := outer["result"].(map[string]any)
	if !ok {
		return line
	}
	w, _ := res["wire"].(string)
	if w != "" {
		var wr map[string]any
		if json.Unmarshal([]byte(w), &wr) == nil {
			if content, ok := wr["content"].([]any); ok {
				for _, c := range content {
					if cm, ok := c.(map[string]any); ok {
						if txt, ok := cm["text"].(string); ok {
							lines := strings.Split(txt, "\n")
							sort.Strings(lines)
							cm["text"] = strings.Join(lines, "\n")
						}
					}
				}
			}
			wb, _ := marshalGoNoEscape(wr)
			res["wire"] = string(wb)
		}
	}
	b, _ := marshalGoNoEscape(outer)
	return string(b)
}

type seqResult struct {
	raws   []string
	lines  []string
	snaps  []treeSnap
	stats  string
	errLog string
	tokens map[string]string
}

func deepCopyMap(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func applyTokenMap(v any, tokens map[string]string) any {
	switch x := v.(type) {
	case string:
		if strings.HasPrefix(x, "NUM:<") && strings.HasSuffix(x, ">") {
			key := strings.TrimPrefix(x, "NUM:")
			if v, ok := tokens[key]; ok {
				if n, err := strconv.Atoi(v); err == nil {
					return n
				}
			}
		}
		out := x
		keys := make([]string, 0, len(tokens))
		for k := range tokens {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
		for _, k := range keys {
			out = strings.ReplaceAll(out, k, tokens[k])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = applyTokenMap(val, tokens)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = applyTokenMap(item, tokens)
		}
		return out
	default:
		return v
	}
}

func extractFromResponse(line string, spec tokenSpec) string {
	var outer struct {
		OK     bool `json:"ok"`
		Result struct {
			Wire  string `json:"wire"`
			Error string `json:"error"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(line), &outer) != nil {
		return ""
	}
	var text string
	switch spec.which {
	case "error":
		text = outer.Result.Error
	case "wire":
		text = outer.Result.Wire
	case "line":
		text = line
	default:
		w := outer.Result.Wire
		if w != "" {
			var wr struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			}
			if json.Unmarshal([]byte(w), &wr) == nil {
				for _, c := range wr.Content {
					if c.Type == "text" {
						text = c.Text
						break
					}
				}
			}
		}
		if text == "" {
			text = outer.Result.Error
		}
	}
	re := regexp.MustCompile(spec.re)
	m := re.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	if spec.group > 0 && spec.group < len(m) {
		return m[spec.group]
	}
	if len(m) > 1 {
		return m[1]
	}
	return m[0]
}

func runSeqOnSide(t *testing.T, p *pair, c *procClient, s *sideEnv, steps []seqStep, statsArgs, errLogArgs map[string]any) seqResult {
	t.Helper()
	out := seqResult{tokens: map[string]string{}}
	for i, st := range steps {
		fn := st.fn
		if fn == "" {
			fn = "call_tool"
		}
		argsWithTok := applyTokenMap(st.args, out.tokens).(map[string]any)
		argsFinal := substituteTokens(argsWithTok, s).(map[string]any)
		rawLine, err := c.call(fn, argsFinal)
		if err != nil {
			t.Fatalf("seq step %d (%s) %s transport error on %s: %v stderr=%s", i, st.name, fn, s.root, err, c.stderr.String())
		}
		norm := p.normalizeSide(rawLine, s)
		out.raws = append(out.raws, rawLine)
		out.lines = append(out.lines, norm)
		out.snaps = append(out.snaps, snapshotTree(p.sharedCWD))
		for _, spec := range st.extract {
			val := extractFromResponse(rawLine, spec)
			if val == "" {
				t.Fatalf("sequence step %d (%s): required token %s extraction regex %q matched empty in response %s", i, st.name, spec.token, spec.re, truncStr(norm, 1200))
			}
			valNorm := p.normalizeSide(val, s)
			out.tokens[spec.token] = valNorm
		}
	}
	if statsArgs != nil {
		sl, err := c.call("stats", substituteTokens(statsArgs, s).(map[string]any))
		if err != nil {
			t.Fatalf("seq stats error: %v", err)
		}
		out.stats = sl
	}
	if errLogArgs != nil {
		el, err := c.call("error_log", substituteTokens(errLogArgs, s).(map[string]any))
		if err != nil {
			t.Fatalf("seq error_log error: %v", err)
		}
		out.errLog = el
	}
	return out
}

// compareStatsLines compares in-memory BuildStats buckets/local byte-for-byte
// between real Go and Blood, then verifies Blood's actual SQLite session_stats
// rows (persisted by save_pending_stats) match those Go BuildStats projections
// exactly and that every bucket with recorded savings/cache activity was persisted.
// (Go's own async persistStats goroutines can upsert stale snapshots out of order
// into SQLite, so Go's raw SQLite rows are not used as the expected values.)
func compareStatsLines(goStatsLine, bloodStatsLine string) error {
	type outerStats struct {
		OK     bool `json:"ok"`
		Result struct {
			Buckets json.RawMessage `json:"buckets"`
			Local   json.RawMessage `json:"local"`
			DBRows  []string        `json:"db_rows"`
		} `json:"result"`
	}
	var g, b outerStats
	if err := json.Unmarshal([]byte(goStatsLine), &g); err != nil || !g.OK {
		return fmt.Errorf("bad go stats envelope: %s", goStatsLine)
	}
	if err := json.Unmarshal([]byte(bloodStatsLine), &b); err != nil || !b.OK {
		return fmt.Errorf("bad blood stats envelope: %s", bloodStatsLine)
	}
	if len(g.Result.Buckets) > 0 || len(b.Result.Buckets) > 0 {
		var gb, bb []map[string]any
		_ = json.Unmarshal(g.Result.Buckets, &gb)
		_ = json.Unmarshal(b.Result.Buckets, &bb)
		gbB, _ := marshalGoNoEscape(gb)
		bbB, _ := marshalGoNoEscape(bb)
		if string(gbB) != string(bbB) {
			return fmt.Errorf("buckets differ:\ngo=%s\nblood=%s", string(gbB), string(bbB))
		}
	}
	if len(g.Result.Local) > 0 || len(b.Result.Local) > 0 {
		if string(g.Result.Local) != string(b.Result.Local) {
			return fmt.Errorf("local stats differ:\ngo=%s\nblood=%s", string(g.Result.Local), string(b.Result.Local))
		}
	}
	// DB rows check applies when db_rows requested (both sides emit it together).
	if b.Result.DBRows == nil {
		return nil
	}
	expected := map[string]string{}
	addExpected := func(raw json.RawMessage) {
		if len(raw) == 0 {
			return
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			return
		}
		pidStr := fmt.Sprintf("%v", m["pid"])
		if f, ok := m["pid"].(float64); ok {
			pidStr = fmt.Sprintf("%d", int64(f))
		}
		m["ended"] = false
		b, _ := marshalGoNoEscape(m)
		expected[pidStr] = string(b)
	}
	addExpected(g.Result.Local)
	var gbList []map[string]any
	_ = json.Unmarshal(g.Result.Buckets, &gbList)
	for _, m := range gbList {
		rawB, _ := marshalGoNoEscape(m)
		addExpected(rawB)
	}

	seenPids := map[string]bool{}
	for _, rowStr := range b.Result.DBRows {
		var rm map[string]any
		if json.Unmarshal([]byte(rowStr), &rm) != nil {
			return fmt.Errorf("blood db_row not JSON: %s", rowStr)
		}
		pidStr := fmt.Sprintf("%d", int64(rm["pid"].(float64)))
		seenPids[pidStr] = true
		exp, ok := expected[pidStr]
		if !ok {
			return fmt.Errorf("unexpected blood db_row pid=%s: %s", pidStr, rowStr)
		}
		if exp != rowStr {
			return fmt.Errorf("blood db_row pid=%s does not match Go BuildStats:\nexpected=%s\ndb_row  =%s", pidStr, exp, rowStr)
		}
	}
	// Every bucket with savings/cache activity must have been persisted by save_pending_stats.
	checkActivity := func(pidStr string, raw json.RawMessage) error {
		var m map[string]any
		if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
			return nil
		}
		sav, _ := m["savings"].(map[string]any)
		cach, _ := m["cache"].(map[string]any)
		calls := numOf(sav, "totalCalls")
		hits := numOf(cach, "hits")
		misses := numOf(cach, "misses")
		rawChars := numOf(sav, "rawChars")
		if calls > 0 || hits > 0 || misses > 0 || rawChars > 0 {
			if !seenPids[pidStr] {
				return fmt.Errorf("active stats bucket pid=%s (calls=%v raw=%v) was NOT persisted to SQLite by save_pending_stats", pidStr, calls, rawChars)
			}
		}
		return nil
	}
	if err := checkActivity("0", g.Result.Local); err != nil {
		return err
	}
	for _, m := range gbList {
		pidStr := fmt.Sprintf("%d", int64(m["pid"].(float64)))
		rawB, _ := marshalGoNoEscape(m)
		if err := checkActivity(pidStr, rawB); err != nil {
			return err
		}
	}
	return nil
}

func numOf(m map[string]any, k string) float64 {
	if m == nil {
		return 0
	}
	if v, ok := m[k].(float64); ok {
		return v
	}
	return 0
}

func marshalGoNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// compareSequence runs a whole multi-step sequence on Go and the identical
// sequence on Blood from the SAME initial file tree, comparing every step's
// response, every per-step filesystem snapshot, and final stats/error log.
func (p *pair) compareSequence(label string, steps []seqStep, statsArgs, errLogArgs map[string]any, normalizeSteps bool) error {
	p.t.Helper()
	snap0 := snapshotTree(p.sharedCWD)
	goRes := runSeqOnSide(p.t, p, p.goP, p.goEnv, steps, statsArgs, errLogArgs)
	if err := restoreTree(p.sharedCWD, snap0); err != nil {
		return fmt.Errorf("restore before blood seq: %v", err)
	}
	bloodRes := runSeqOnSide(p.t, p, p.bloodP, p.bloodEnv, steps, statsArgs, errLogArgs)
	if err := restoreTree(p.sharedCWD, snap0); err != nil {
		return fmt.Errorf("restore after blood seq: %v", err)
	}

	for i := range steps {
		p.compared++
		rawMatch := goRes.raws[i] == bloodRes.raws[i]
		normMatch := goRes.lines[i] == bloodRes.lines[i]
		if rawMatch {
			p.rawEqual++
		}
		if normMatch {
			p.normEqual++
		}
		if (!normalizeSteps && !rawMatch) || !normMatch {
			return fmt.Errorf("sequence %s step %d (%s) PARITY MISMATCH\nargs=%s\ngo  = %s\nblood= %s",
				label, i, steps[i].name, truncStr(mustJSON(steps[i].args), 2500), truncStr(goRes.lines[i], 3500), truncStr(bloodRes.lines[i], 3500))
		}
		if terr := compareTreeSnaps(goRes.snaps[i], bloodRes.snaps[i]); terr != nil {
			return fmt.Errorf("sequence %s step %d (%s) filesystem mismatch: %v", label, i, steps[i].name, terr)
		}
	}
	if statsArgs != nil {
		p.compared++
		if serr := compareStatsLines(goRes.stats, bloodRes.stats); serr != nil {
			var inSummary []string
			for i := range steps {
				if len(inSummary) >= 24 {
					break
				}
				inSummary = append(inSummary, fmt.Sprintf("%d:%s", i, truncStr(mustJSON(steps[i].args["args"]), 90)))
			}
			return fmt.Errorf("sequence %s final stats mismatch: %v\ninputs=%v\ngo  = %s\nblood= %s", label, serr, inSummary, truncStr(goRes.stats, 2500), truncStr(bloodRes.stats, 2500))
		}
	}
	if errLogArgs != nil {
		p.compared++
		if goRes.errLog != bloodRes.errLog {
			return fmt.Errorf("sequence %s error_log mismatch\ngo  = %s\nblood= %s", label, truncStr(goRes.errLog, 3500), truncStr(bloodRes.errLog, 3500))
		}
	}
	return nil
}
