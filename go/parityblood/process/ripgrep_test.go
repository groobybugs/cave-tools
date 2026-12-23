//go:build parityblood

package processparity

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

type rgMockState struct {
	binDir string
	ctxEnv map[string]string
	fdMock string
	rgMock string
	fdArgs string
	rgArgs string
}

func newRgMocks(t *testing.T, withFd bool) *rgMockState {
	t.Helper()
	binDir := t.TempDir()
	writeScriptFile(t, binDir, "rg", `#!/bin/sh
if [ -n "$RGARGS" ]; then printf '%s\n' "$@" > "$RGARGS"; fi
/bin/cat "$RGMOCK"
if [ -n "$RGMOCK_ERR" ]; then printf '%s' "$RGMOCK_ERR" >&2; fi
exit "${RGMOCK_EXIT:-0}"
`)
	if withFd {
		writeScriptFile(t, binDir, "fd", `#!/bin/sh
if [ -n "$FDARGS" ]; then printf '%s\n' "$@" > "$FDARGS"; fi
/bin/cat "$FDMOCK"
exit "${FDMOCK_EXIT:-0}"
`)
	}
	home := t.TempDir()
	outDir := t.TempDir()
	rgMock := filepath.Join(outDir, "stdout.json")
	fdMock := filepath.Join(outDir, "fd.txt")
	mustWriteFile(t, rgMock, "", 0o600)
	mustWriteFile(t, fdMock, "", 0o600)

	baseEnv := map[string]string{
		"PATH":        binDir,
		"HOME":        home,
		"RGMOCK":      rgMock,
		"RGMOCK_ERR":  "",
		"RGMOCK_EXIT": "",
	}
	if withFd {
		baseEnv["FDMOCK"] = fdMock
		baseEnv["FDMOCK_EXIT"] = "0"
	}
	return &rgMockState{binDir: binDir, ctxEnv: baseEnv, fdMock: fdMock, rgMock: rgMock, fdArgs: filepath.Join(outDir, "fd.args"), rgArgs: filepath.Join(outDir, "rg.args")}
}

func (m *rgMockState) goEnv(fdArgsPath, rgArgsPath string) map[string]string {
	out := map[string]string{}
	for k, v := range m.ctxEnv {
		out[k] = v
	}
	if fdArgsPath != "" {
		out["FDARGS"] = fdArgsPath
	}
	if rgArgsPath != "" {
		out["RGARGS"] = rgArgsPath
	}
	return out
}

func rgCallBoth(t *testing.T, pc *probeClient, m *rgMockState, cwd, pattern string, limit float64, limitArg any, hidden bool) ([]string, error, []string, error) {
	t.Helper()
	goEnv := m.goEnv(m.fdArgs+".go", m.rgArgs+".go")
	os.Remove(m.fdArgs + ".go")
	os.Remove(m.rgArgs + ".go")
	goCtx := newGoCtx(cwd, goEnv)
	runtime.ResetBinsCache()
	goRes, goErr := runtime.RgFiles(goCtx, cwd, pattern, limit, hidden)

	blEnv := m.goEnv(m.fdArgs+".bl", m.rgArgs+".bl")
	os.Remove(m.fdArgs + ".bl")
	os.Remove(m.rgArgs + ".bl")
	blCtxMap := contextMap(cwd, blEnv)
	blCtxMap["disable_bin_download"] = true // prevent any real network attempt (Go proxy already blocks downloads)
	pr := pc.callBatch([]map[string]any{req("rg_files", map[string]any{
		"ctx": blCtxMap, "cwd": cwd, "pattern": pattern, "limit": limitArg, "hidden": hidden,
	})})[0]

	// Compare recorded argv files too
	for _, pair := range [][2]string{{m.fdArgs + ".go", m.fdArgs + ".bl"}, {m.rgArgs + ".go", m.rgArgs + ".bl"}} {
		gb, ge := os.ReadFile(pair[0])
		bb, be := os.ReadFile(pair[1])
		if (ge == nil) != (be == nil) || (ge == nil && string(gb) != string(bb)) {
			t.Errorf("argv file mismatch %s vs %s: go(err=%v)=%q blood(err=%v)=%q", pair[0], pair[1], ge, gb, be, bb)
		}
	}

	var blRes []string
	var blErr error
	if pr.OK {
		if err := json.Unmarshal(mustResultJSON(t, pr), &blRes); err != nil {
			t.Fatalf("unmarshal rg_files: %v", err)
		}
	} else {
		blErr = fmt.Errorf("%s", pr.Error)
	}
	return goRes, goErr, blRes, blErr
}

func rgGrepBoth(t *testing.T, pc *probeClient, m *rgMockState, in runtime.RgGrepInput) (runtime.RgGrepResult, error, runtime.RgGrepResult, error) {
	t.Helper()
	goCtx := newGoCtx(in.Cwd, m.goEnv("", ""))
	runtime.ResetBinsCache()
	goRes, goErr := runtime.RgGrep(goCtx, in)

	blCtx := contextMap(in.Cwd, m.goEnv("", ""))
	blCtx["disable_bin_download"] = true
	pr := pc.callBatch([]map[string]any{req("rg_grep", map[string]any{
		"ctx": blCtx, "input": rgInputMap(in),
	})})[0]

	var blRes runtime.RgGrepResult
	var blErr error
	if pr.OK {
		if err := json.Unmarshal(mustResultJSON(t, pr), &blRes); err != nil {
			t.Fatalf("unmarshal rg_grep: %v raw=%s", err, pr.Result)
		}
	} else {
		blErr = fmt.Errorf("%s", pr.Error)
	}
	return goRes, goErr, blRes, blErr
}

func assertRgGrepSame(t *testing.T, label string, goRes runtime.RgGrepResult, goErr error, blRes runtime.RgGrepResult, blErr error) {
	t.Helper()
	if goErr != nil {
		if blErr == nil || blErr.Error() != goErr.Error() {
			t.Fatalf("%s error: go=%q blood=%v", label, goErr.Error(), blErr)
		}
		return
	}
	if blErr != nil {
		t.Fatalf("%s: go ok (%+v), blood err=%v", label, goRes, blErr)
	}
	if len(goRes.Matches) != len(blRes.Matches) || goRes.Truncated != blRes.Truncated {
		t.Fatalf("%s mismatch: go(len=%d,tr=%v)=%+v blood(len=%d,tr=%v)=%+v", label, len(goRes.Matches), goRes.Truncated, goRes, len(blRes.Matches), blRes.Truncated, blRes)
	}
	for i := range goRes.Matches {
		if goRes.Matches[i] != blRes.Matches[i] {
			t.Fatalf("%s match[%d]: go=%+v blood=%+v", label, i, goRes.Matches[i], blRes.Matches[i])
		}
	}
}

func TestRipgrepFilesMockedParity(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "")
	cwd := t.TempDir()

	t.Run("uses fd", func(t *testing.T) {
		m := newRgMocks(t, true)
		mustWriteFile(t, m.fdMock, "./x.ts\n./sub/y.ts\n", 0o600)
		goRes, goErr, blRes, blErr := rgCallBoth(t, pc, m, cwd, "*.ts", 10, 10.0, true)
		if goErr != nil || blErr != nil || !slices.Equal(goRes, blRes) || len(goRes) != 2 || goRes[0] != "x.ts" || goRes[1] != "sub/y.ts" {
			t.Fatalf("mismatch go=(%q,%v) blood=(%q,%v)", goRes, goErr, blRes, blErr)
		}
	})

	t.Run("falls back to rg on fd exit 2", func(t *testing.T) {
		m := newRgMocks(t, true)
		m.ctxEnv["FDMOCK_EXIT"] = "2"
		mustWriteFile(t, m.rgMock, "./r.ts\n", 0o600)
		goRes, goErr, blRes, blErr := rgCallBoth(t, pc, m, cwd, "*.ts", 10, 10.0, true)
		if goErr != nil || blErr != nil || !slices.Equal(goRes, blRes) || len(goRes) != 1 || goRes[0] != "r.ts" {
			t.Fatalf("mismatch go=(%q,%v) blood=(%q,%v)", goRes, goErr, blRes, blErr)
		}
	})

	t.Run("fd not found uses rg", func(t *testing.T) {
		m := newRgMocks(t, false) // only rg script on PATH
		mustWriteFile(t, m.rgMock, "a.ts\nb.ts\n", 0o600)
		goRes, goErr, blRes, blErr := rgCallBoth(t, pc, m, cwd, "*.ts", 10, 10.0, false)
		if goErr != nil || blErr != nil || !slices.Equal(goRes, blRes) {
			t.Fatalf("mismatch go=(%q,%v) blood=(%q,%v)", goRes, goErr, blRes, blErr)
		}
	})

	t.Run("ripgrep error messages with JS trim", func(t *testing.T) {
		m := newRgMocks(t, false)
		for _, stderr := range []string{"boom\n", "boom\ufeff", "  \ufeff  ", "", "\u00a0err\u3000"} {
			m.ctxEnv["RGMOCK_EXIT"] = "2"
			m.ctxEnv["RGMOCK_ERR"] = stderr
			goRes, goErr, blRes, blErr := rgCallBoth(t, pc, m, cwd, "*.ts", 10, 10.0, true)
			if goErr != nil {
				if blErr == nil || blErr.Error() != goErr.Error() {
					t.Fatalf("stderr=%q: go err=%q blood err=%v", stderr, goErr.Error(), blErr)
				}
			} else if blErr != nil || !slices.Equal(goRes, blRes) {
				t.Fatalf("stderr=%q expected ok: go=%q blood=(%q,%v)", stderr, goRes, blRes, blErr)
			}
		}
		// exit 1 is success for rg
		m.ctxEnv["RGMOCK_EXIT"] = "1"
		m.ctxEnv["RGMOCK_ERR"] = ""
		mustWriteFile(t, m.rgMock, "./z.ts\n", 0o600)
		goRes, goErr, blRes, blErr := rgCallBoth(t, pc, m, cwd, "*.ts", 10, 10.0, true)
		if goErr != nil || blErr != nil || !slices.Equal(goRes, blRes) {
			t.Fatalf("exit 1 mismatch go=(%q,%v) blood=(%q,%v)", goRes, goErr, blRes, blErr)
		}
	})

	t.Run("fd invalid --max-results JS number formatting", func(t *testing.T) {
		m := newRgMocks(t, true)
		m.ctxEnv["FDMOCK_EXIT"] = "2" // fd rejects non-integer limits
		mustWriteFile(t, m.rgMock, "one.ts\ntwo.ts\nthree.ts\n", 0o600)
		cases := []struct {
			limit float64
			arg   any
		}{{1000, 1000.0}, {2.5, 2.5}, {1e21, 1e21}, {1e19, 1e19}, {math.Inf(1), "Infinity"}, {math.Inf(-1), "-Infinity"}, {math.NaN(), "NaN"}}
		for _, tc := range cases {
			goRes, goErr, blRes, blErr := rgCallBoth(t, pc, m, cwd, "*.ts", tc.limit, tc.arg, true)
			if goErr != nil || blErr != nil || !slices.Equal(goRes, blRes) {
				t.Fatalf("limit=%v mismatch go=(%q,%v) blood=(%q,%v)", tc.limit, goRes, goErr, blRes, blErr)
			}
			// Verify expected max-results arg value
			data, err := os.ReadFile(m.fdArgs + ".go")
			if err == nil {
				arg := maxResultsArgHelper(t, string(data))
				if arg != refJSNumberString(tc.limit) {
					t.Fatalf("fd max-results = %q want %q", arg, refJSNumberString(tc.limit))
				}
			}
		}
	})

	t.Run("fd success JS slice limits", func(t *testing.T) {
		m := newRgMocks(t, true)
		mustWriteFile(t, m.fdMock, "a.ts\nb.ts\nc.ts\nd.ts\ne.ts\n", 0o600)
		limits := []struct {
			v   float64
			arg any
		}{{2.5, 2.5}, {2, 2.0}, {-1, -1.0}, {0, 0.0}, {math.NaN(), "NaN"}, {math.Inf(1), "Infinity"}, {math.Inf(-1), "-Infinity"}, {100, 100.0}}
		for _, l := range limits {
			goRes, goErr, blRes, blErr := rgCallBoth(t, pc, m, cwd, "*.ts", l.v, l.arg, true)
			if goErr != nil || blErr != nil || len(goRes) != len(blRes) || !slices.Equal(goRes, blRes) {
				t.Fatalf("limit %v mismatch go=(%q,%v) blood=(%q,%v)", l.v, goRes, goErr, blRes, blErr)
			}
		}
	})

	t.Run("no bins uses node finder via real RgFiles", func(t *testing.T) {
		root := t.TempDir()
		for _, name := range []string{"B.ts", "a.ts", "C.ts", "b.ts", "null", "undefined", ".hidden.ts"} {
			mustWriteFile(t, filepath.Join(root, name), "x", 0o600)
		}
		mustWriteFile(t, filepath.Join(root, ".git", "ignored.ts"), "x", 0o600)
		env := map[string]string{"PATH": "", "HOME": t.TempDir()}
		goCtx := newGoCtx(root, env)
		runtime.ResetBinsCache()
		for _, pat := range []string{"*", "*.ts"} {
			for _, hidden := range []bool{true, false} {
				goRes, goErr := runtime.RgFiles(goCtx, root, pat, 100, hidden)
				blPr := pc.callBatch([]map[string]any{req("rg_files", map[string]any{
					"ctx": func() map[string]any { c := contextMap(root, env); c["disable_bin_download"] = true; return c }(),
					"cwd": root, "pattern": pat, "limit": 100.0, "hidden": hidden,
				})})[0]
				if goErr != nil || !blPr.OK {
					t.Fatalf("no bins RgFiles error: go=%v blood=%+v", goErr, blPr)
				}
				var blRes []string
				json.Unmarshal(mustResultJSON(t, blPr), &blRes)
				if !slices.Equal(goRes, blRes) {
					t.Fatalf("no bins RgFiles(%q, hidden=%v): go=%q blood=%q", pat, hidden, goRes, blRes)
				}
				if pat == "*" && !hidden {
					// locale order check explicit: a.ts,b.ts,B.ts,C.ts,... (or with null/undefined)
					t.Logf("RgFiles locale fallback order (%s hidden=false): %v", pat, blRes)
				}
			}
		}
	})
}

func maxResultsArgHelper(t *testing.T, argvText string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(argvText, "\n"), "\n")
	for i := 0; i+1 < len(lines); i++ {
		if lines[i] == "--max-results" {
			return lines[i+1]
		}
	}
	t.Fatalf("no --max-results in argv:\n%s", argvText)
	return ""
}

func TestFindWithNodeDirectParity(t *testing.T) {
	root := t.TempDir()
	files := []string{
		"a.ts", ".hidden.ts", "b.txt", "sub/deep.ts", "sub/other.txt", "dir/c.ts", ".git/ignored.ts",
		"B.ts", "C.ts", "b.ts", "null", "undefined", "deep name with space.ts", "_under.ts", "-dash.ts",
		"!bang.ts", "10.ts", "2.ts", "Zed.ts", "zed.ts", "a.b.ts", "a-b.ts", "a b.ts", "[x].ts", "Z.ts", "A.ts",
	}
	for _, name := range files {
		mustWriteFile(t, filepath.Join(root, name), "x", 0o644)
	}
	// symlink cases: symlink to file, symlink to dir (findWithNode skips non-regular and does not descend symlink dirs? Go os.ReadDir DirEntry.IsDir false for symlink and Type().IsRegular false -> skipped as file and NOT pushed? Check Go: `if entry.IsDir() { stack = append(stack, full) }` then `if !entry.Type().IsRegular() { continue }` — symlink IsDir false -> not pushed, not regular -> skipped!)
	mustSymlink(t, filepath.Join(root, "a.ts"), filepath.Join(root, "link-to-a.ts"))
	mustSymlink(t, filepath.Join(root, "sub"), filepath.Join(root, "link-to-sub"))

	pc := newProbeClient(t, processEnvForTest(t, nil), root)
	patterns := []string{"*.ts", "*", "sub/*.ts", "**/*.ts", "**/*.txt", "?", "**/deep*", "*😀*", "a.b", "nonexistent-*", "**"}
	for i := 0; i < 400; i++ {
		patterns = append(patterns, "*.ts")
	}
	r := seededRand(501)
	globChars := []byte{'*', '?', '.', 'a', 'b', 'A', 'B', '/', '-', '_', ' ', '1', '2', 'x', 's'}
	for i := 0; i < 250; i++ {
		np := 1 + r.Intn(6)
		pb := make([]byte, 0, np)
		for j := 0; j < np; j++ {
			pb = append(pb, globChars[r.Intn(len(globChars))])
		}
		patterns = append(patterns, string(pb))
	}
	reqs := []map[string]any{}
	type fc struct {
		pat    string
		lim    float64
		arg    any
		hidden bool
	}
	cases := []fc{}
	for i, p := range patterns {
		lim := float64(1 + (i*7)%60)
		arg := any(lim)
		if i%11 == 0 {
			lim = 0
			arg = 0.0
		}
		if i%17 == 0 {
			lim = 2.5
			arg = 2.5
		}
		if i%23 == 0 {
			lim = -2
			arg = -2.0
		}
		if i%31 == 0 {
			lim = math.NaN()
			arg = "NaN"
		}
		cases = append(cases, fc{p, lim, arg, i%2 == 0})
		reqs = append(reqs, req("find_with_node", map[string]any{"cwd": root, "pattern": p, "limit": arg, "hidden": i%2 == 0}))
	}
	resps := pc.callBatch(reqs)
	for i, c := range cases {
		want := refFindWithNode(root, c.pat, c.lim, c.hidden)
		var got []string
		if err := json.Unmarshal(mustResultJSON(t, resps[i]), &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("case %d find_with_node(%q, %v, %v) mismatch:\n got=%q\nwant=%q", i, c.pat, c.lim, c.hidden, got, want)
		}
	}

}

func TestRipgrepGrepMockedParity(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "")
	cwd := t.TempDir()

	t.Run("core and limits and errors", func(t *testing.T) {
		m := newRgMocks(t, true)
		bodies := []string{
			strings.Join([]string{
				`{"type":"begin","data":{"path":{"text":"./src/a.ts"}}}`,
				`{"type":"match","data":{"path":{"text":"./src/a.ts"},"lines":{"text":"hello\n"},"line_number":7}}`,
				`{"type":"match","data":{"path":{"text":"src\\b.ts"},"lines":{"text":"world\r\n"},"line_number":9}}`,
				"",
			}, "\n"),
			// long line 2500 x's
			`{"type":"match","data":{"path":{"text":"a.ts"},"lines":{"text":"` + strings.Repeat("x", 2500) + `\n"},"line_number":1}}` + "\n",
			// astral surrogate cut at 2000 units: 1999 'a's + '😀' + 'b' -> 1999 a + U+FFFD + ...
			`{"type":"match","data":{"path":{"text":"a.ts"},"lines":{"text":"` + strings.Repeat("a", 1999) + "😀b" + `"},"line_number":1}}` + "\n",
			// missing line_number and string line_number
			`{"type":"match","data":{"path":{"text":"a.txt"},"lines":{"text":"héllo ✓\n"}}}` + "\n" +
				`{"type":"match","data":{"path":{"text":"b.txt"},"lines":{"text":"x\n"},"line_number":"5"}}` + "\n" +
				`{"type":"match","data":{"path":{"text":"c.txt"},"lines":{"text":"x\n"},"line_number":5.9}}` + "\n" +
				`{"type":"match","data":{"path":{"text":"d.txt"},"lines":{"text":"x\n"},"line_number":null}}` + "\n" +
				`{"type":"match","data":{"path":{"text":"e.txt"},"lines":{"text":"x\n"},"line_number":-2.7}}` + "\n" +
				`{"type":"match","data":{"path":{"text":"f.txt"},"lines":{"text":"x\n"},"line_number":true}}` + "\n" +
				`{"type":"match","data":{"path":{"text":"g.txt"},"lines":{"text":"x\n"},"line_number":1e20}}` + "\n",
			// null data, null path, null lines, leading slashes and backslashes
			`{"type":"match","data":null}` + "\n" +
				`{"type":"match","data":{"path":null,"lines":null}}` + "\n" +
				`{"type":"match","data":{"path":{"text":"///.\\..\\\\lead.txt"},"lines":{"text":"t\n\n"},"line_number":2}}` + "\n" +
				`{"type":"other","data":{"foo":1}}` + "\n",
			// bom-only line + blank whitespace line skipped
			"\ufeff\n   \t \n" + `{"type":"match","data":{"path":{"text":"a.ts"},"lines":{"text":"x\n"},"line_number":1}}` + "\n",
			// invalid JSON
			"not json\n",
			// non-object JSON values
			"[]\n", "123\n", `"str"` + "\n", "null\n",
			// wrong field types that fail Go struct unmarshal
			`{"type":123}` + "\n",
			`{"type":"match","data":123}` + "\n",
			`{"type":"match","data":{"path":{"text":123}}}` + "\n",
			`{"type":"match","data":{"lines":{"text":true}}}` + "\n",
			// oversized record (70000 bytes)
			strings.Repeat("a", 70000) + "\n",
			// NaN limit: record after match still parsed (malformed record later -> error)
			`{"type":"match","data":{"path":{"text":"a.ts"},"lines":{"text":"one\n"},"line_number":1}}` + "\n" + "not json\n",
			// valid two records for NaN limit success
			`{"type":"match","data":{"path":{"text":"a.ts"},"lines":{"text":"one\n"},"line_number":1}}` + "\n" +
				`{"type":"match","data":{"path":{"text":"a.ts"},"lines":{"text":"two\n"},"line_number":2}}` + "\n",
		}
		for bi, body := range bodies {
			mustWriteFile(t, m.rgMock, body, 0o600)
			// reset env exit/stderr defaults
			m.ctxEnv["RGMOCK_EXIT"] = ""
			m.ctxEnv["RGMOCK_ERR"] = ""
			limits := []struct {
				v   float64
				arg any
			}{{50, 50.0}}
			if bi == len(bodies)-2 || bi == len(bodies)-1 {
				limits = append(limits, struct {
					v   float64
					arg any
				}{math.NaN(), "NaN"})
			}
			limits = append(limits, struct {
				v   float64
				arg any
			}{2.5, 2.5}, struct {
				v   float64
				arg any
			}{math.Inf(1), "Infinity"}, struct {
				v   float64
				arg any
			}{-1, -1.0}, struct {
				v   float64
				arg any
			}{0, 0.0})
			for _, l := range limits {
				for _, flags := range [][2]bool{{false, false}, {true, false}, {false, true}} {
					in := runtime.RgGrepInput{Cwd: cwd, Pattern: "x", Limit: l.v, IgnoreCase: flags[0], Literal: flags[1], Include: "*.ts", File: "sub/file"}
					goRes, goErr, blRes, blErr := rgGrepBoth(t, pc, m, in)
					assertRgGrepSame(t, fmt.Sprintf("body=%d limit=%v flags=%v", bi, l.v, flags), goRes, goErr, blRes, blErr)
				}
			}
		}

	})

	t.Run("exit codes and pattern error text", func(t *testing.T) {
		m := newRgMocks(t, true)
		mustWriteFile(t, m.rgMock, "", 0o600)
		cases := []struct {
			exit   string
			stderr string
		}{
			{"2", "regex parse error: bad\n"},
			{"2", "regex parse error: bad\ufeff"},
			{"2", "error parsing regex: bad"},
			{"2", "some other rg error\n"},
			{"3", "boom\ufeff"},
			{"3", "   "},
			{"", ""},  // exit 0
			{"1", ""}, // exit 1
		}
		for _, tc := range cases {
			m.ctxEnv["RGMOCK_EXIT"] = tc.exit
			m.ctxEnv["RGMOCK_ERR"] = tc.stderr
			in := runtime.RgGrepInput{Cwd: cwd, Pattern: "[", Limit: 10}
			goRes, goErr, blRes, blErr := rgGrepBoth(t, pc, m, in)
			assertRgGrepSame(t, fmt.Sprintf("exit=%s stderr=%q", tc.exit, tc.stderr), goRes, goErr, blRes, blErr)
		}
	})

	t.Run("ripgrep not available", func(t *testing.T) {
		m := newRgMocks(t, false)
		// Remove rg from PATH dir: use empty dir on PATH
		emptyBin := t.TempDir()
		m.ctxEnv["PATH"] = emptyBin
		in := runtime.RgGrepInput{Cwd: cwd, Pattern: "x", Limit: 10}
		goRes, goErr, blRes, blErr := rgGrepBoth(t, pc, m, in)
		assertRgGrepSame(t, "no ripgrep", goRes, goErr, blRes, blErr)
	})

	t.Run("spawn bin exec errors on non-executable or bad format rg", func(t *testing.T) {
		for _, kind := range []string{"noexec", "no-shebang-exec", "bad-cwd"} {
			binDir := t.TempDir()
			rgPath := filepath.Join(binDir, "rg")
			if kind == "noexec" {
				mustWriteFile(t, rgPath, "#!/bin/sh\necho hi\n", 0o644)
				os.Chmod(rgPath, 0o644)
			} else {
				mustWriteFile(t, rgPath, "plain text no shebang\n", 0o755)
				os.Chmod(rgPath, 0o755)
			}
			home := t.TempDir()
			env := map[string]string{"PATH": binDir, "HOME": home}
			inCwd := cwd
			if kind == "bad-cwd" {
				// valid executable script, but input.Cwd doesn't exist
				mustWriteFile(t, rgPath, "#!/bin/sh\nexit 1\n", 0o755)
				os.Chmod(rgPath, 0o755)
				inCwd = filepath.Join(binDir, "missing-cwd")
			}
			m := &rgMockState{ctxEnv: env}
			goRes, goErr, blRes, blErr := rgGrepBoth(t, pc, m, runtime.RgGrepInput{Cwd: inCwd, Pattern: "x", Limit: 10})
			t.Logf("spawn error kind=%s: goErr=%v bloodErr=%v", kind, goErr, blErr)
			assertRgGrepSame(t, "spawn-"+kind, goRes, goErr, blRes, blErr)

			// RgFiles also falls back to findWithNode on spawn failure
			goFiles, goFErr := runtime.RgFiles(newGoCtx(cwd, env), cwd, "*.ts", 10, true)
			blPr := pc.callBatch([]map[string]any{req("rg_files", map[string]any{
				"ctx": func() map[string]any { c := contextMap(cwd, env); c["disable_bin_download"] = true; return c }(),
				"cwd": cwd, "pattern": "*.ts", "limit": 10.0, "hidden": true,
			})})[0]
			if goFErr != nil {
				if blPr.OK || blPr.Error != goFErr.Error() {
					t.Fatalf("RgFiles fallback err mismatch kind=%s: go=%q blood=%q", kind, goFErr.Error(), blPr.Error)
				}
			} else {
				var bf []string
				json.Unmarshal(mustResultJSON(t, blPr), &bf)
				if strings.Join(bf, ",") != strings.Join(goFiles, ",") {
					t.Fatalf("RgFiles fallback files mismatch: go=%q blood=%q", goFiles, bf)
				}
			}
		}
	})
}

func TestReadWindowLinesAndReadLineWindowParity(t *testing.T) {
	dir := t.TempDir()
	pc := newProbeClient(t, processEnvForTest(t, nil), dir)

	// file contents covering CRLF, CR, LF, trailing LF, invalid UTF-8, long lines, empty file
	contents := []string{
		"l1\r\nl2\rl3\nl4",
		"alpha\nbeta\ngamma\ndelta\n",
		"",
		"\n\n",
		"\r\n\r\n",
		strings.Repeat("y", 600) + "\n" + strings.Repeat("a", 499) + "😀z\n",
	}
	for i, c := range contents {
		p := filepath.Join(dir, fmt.Sprintf("f%d.txt", i))
		mustWriteFile(t, p, c, 0o600)

		goLines, goErr := runtime.ReadWindowLines(p)
		pr := pc.callBatch([]map[string]any{req("read_window_lines", map[string]any{"file_path": p})})[0]
		if goErr != nil {
			if pr.OK {
				t.Fatalf("ReadWindowLines(%q) expected error", p)
			}
		} else {
			var blLines []string
			json.Unmarshal(mustResultJSON(t, pr), &blLines)
			if !slices.Equal(goLines, blLines) {
				t.Fatalf("ReadWindowLines(%q): go=%q blood=%q", p, goLines, blLines)
			}
			if len(goLines) != len(blLines) {
				t.Fatalf("ReadWindowLines(%q) len: go=%d blood=%d", p, len(goLines), len(blLines))
			}
		}
		for _, lc := range [][2]float64{{2, 1}, {4, 10}, {3, 1.5}, {1, 1.5}, {1, 0}, {0, 0}, {-1, 2}} {
			goW, goWErr := runtime.ReadLineWindow(p, lc[0], lc[1])
			blPr := pc.callBatch([]map[string]any{req("read_line_window", map[string]any{"file_path": p, "line": lc[0], "line_context": lc[1]})})[0]
			if goWErr != nil {
				if blPr.OK {
					t.Fatalf("ReadLineWindow expected error")
				}
			} else {
				var blW []runtime.LineWindow
				json.Unmarshal(mustResultJSON(t, blPr), &blW)
				if len(goW) != len(blW) {
					t.Fatalf("ReadLineWindow(%q, %v) len: go=%d blood=%d", p, lc, len(goW), len(blW))
				}
				for j := range goW {
					if goW[j] != blW[j] {
						t.Fatalf("ReadLineWindow(%q, %v)[%d]: go=%+v blood=%+v", p, lc, j, goW[j], blW[j])
					}
				}
			}
		}
	}

	// Invalid UTF-8 bytes file (raw bytes written directly)
	badFile := filepath.Join(dir, "bad.bin")
	os.WriteFile(badFile, []byte{0xff, 0xfe, 'a', '\r', '\n', 0xe2, 0x82, '\n'}, 0o600)
	goLines, goErr := runtime.ReadWindowLines(badFile)
	pr := pc.callBatch([]map[string]any{req("read_window_lines", map[string]any{"file_path": badFile})})[0]
	var blLines []string
	json.Unmarshal(mustResultJSON(t, pr), &blLines)
	if goErr != nil || !pr.OK || !slices.Equal(goLines, blLines) || len(goLines) != len(blLines) {
		t.Fatalf("invalid utf8 ReadWindowLines: go=%q blood=%q", goLines, blLines)
	}

	// missing file error text
	missing := filepath.Join(dir, "missing.txt")
	_, goMErr := runtime.ReadWindowLines(missing)
	pr = pc.callBatch([]map[string]any{req("read_window_lines", map[string]any{"file_path": missing})})[0]
	if goMErr == nil || pr.OK || pr.Error != goMErr.Error() {
		t.Fatalf("missing file ReadWindowLines error: go=%v blood(ok=%v err=%q)", goMErr, pr.OK, pr.Error)
	}
	_, goLMErr := runtime.ReadLineWindow(missing, 1, 0)
	pr = pc.callBatch([]map[string]any{req("read_line_window", map[string]any{"file_path": missing, "line": 1, "line_context": 0})})[0]
	if goLMErr == nil || pr.OK || pr.Error != goLMErr.Error() {
		t.Fatalf("missing file ReadLineWindow error: go=%v blood(ok=%v err=%q)", goLMErr, pr.OK, pr.Error)
	}
}

func TestFindWithNodeNonASCIIDifference(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.ts", "z.ts", "é.ts", "emoji😀.ts", "b.ts"} {
		mustWriteFile(t, filepath.Join(root, name), "x", 0o600)
	}
	pc := newProbeClient(t, processEnvForTest(t, nil), root)
	goRes := refFindWithNode(root, "*", 100, true)
	blPr := pc.callBatch([]map[string]any{req("find_with_node", map[string]any{"cwd": root, "pattern": "*", "limit": 100.0, "hidden": true})})[0]
	var blRes []string
	json.Unmarshal(mustResultJSON(t, blPr), &blRes)
	if !slices.Equal(goRes, blRes) {
		t.Fatalf("find_with_node non-ASCII sort: go=%q blood=%q", goRes, blRes)
	}
	// Sorting of single non-ASCII match is exact regardless of comparator:
	single := refFindWithNode(root, "é.ts", 100, true)
	singleBl := mustStrSlice(t, pc.callBatch([]map[string]any{req("find_with_node", map[string]any{"cwd": root, "pattern": "é.ts", "limit": 100.0, "hidden": true})})[0])
	if !slices.Equal(single, singleBl) {
		t.Fatalf("single non-ASCII result mismatch: go=%q blood=%q", single, singleBl)
	}
}

func mustStrSlice(t *testing.T, pr probeResp) []string {
	t.Helper()
	var out []string
	if err := json.Unmarshal(mustResultJSON(t, pr), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
