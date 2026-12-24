//go:build parityblood

package readparity

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// overlayPackageFile replaces go/internal/tools/read/read_test.go in memory
// (via `go test -overlay`) with its original contents plus extra imports and
// extra functions/benchmarks. Nothing is ever written inside go/internal.

func buildOverlayFile(t testing.TB, extraFuncs string, extraImports string) (string, string) {
	t.Helper()
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "go", "internal", "tools", "read", "read_test.go")
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	impStart := strings.Index(src, "import (")
	impEndRel := strings.Index(src[impStart:], "\n)\n")
	if impStart < 0 || impEndRel < 0 {
		t.Fatal("unexpected read_test.go import block shape")
	}
	impEnd := impStart + impEndRel
	origImports := src[impStart+len("import (") : impEnd]
	decls := src[impEnd+len("\n)\n"):]

	combined := "package read\n\nimport (\n" + origImports + extraImports + ")\n\n" + decls + "\n\n" + extraFuncs + "\n"
	dir := t.TempDir()
	backing := filepath.Join(dir, "read_test.go")
	if err := os.WriteFile(backing, []byte(combined), 0o600); err != nil {
		t.Fatal(err)
	}
	overlayJSON, err := json.Marshal(map[string]any{
		"Replace": map[string]string{target: backing},
	})
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlayPath, overlayJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	return overlayPath, target
}

func TestDirectPureParityOverlay(t *testing.T) {
	overlayPath, _ := buildOverlayFile(t, directPureParitySource, pureParityExtraImports)
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-overlay="+overlayPath, "-count=1", "-run=^TestBloodDirectPureParity$", "-v", "./internal/tools/read")
	cmd.Dir = filepath.Join(root, "go")
	cmd.Env = append(append([]string{}, nestedGoEnv...), "READ_PROBE_BIN="+probeBinPath)
	out, err := cmd.CombinedOutput()
	t.Logf("direct unexported-Go pure parity output:\n%s", strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("overlay pure parity failed: %v", err)
	}
}

const pureParityExtraImports = `
	"bufio"
	"bytes"
	"encoding/hex"
	"io"
	"io/fs"
	"math"
	"math/rand"
	"os/exec"
	"strconv"
	"syscall"
`

const directPureParitySource = `
type ovProbe struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	br   *bufio.Reader
}

func ovStartProbe(t *testing.T) *ovProbe {
	bin := os.Getenv("READ_PROBE_BIN")
	if bin == "" {
		t.Fatal("READ_PROBE_BIN not set")
	}
	cmd := exec.Command(bin)
	dir := t.TempDir()
	cmd.Env = []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + dir,
		"CAVE_TOOLS_DATA_DIR=" + filepath.Join(dir, "data"),
		"CLAUDE_CONFIG_DIR=" + filepath.Join(dir, "claude"),
		"CAVE_TOOLS_DAEMON=0",
	}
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
	p := &ovProbe{cmd: cmd, in: stdin, br: bufio.NewReaderSize(stdout, 256*1024)}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return p
}

func (p *ovProbe) call(m map[string]any) (json.RawMessage, string) {
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	b = append(b, '\n')
	if _, err := p.in.Write(b); err != nil {
		panic(err)
	}
	line, err := p.br.ReadBytes('\n')
	if err != nil {
		panic(err)
	}
	var rep struct {
		OK     bool
		Result json.RawMessage
		Error  string
	}
	if err := json.Unmarshal(line, &rep); err != nil {
		panic(err)
	}
	if !rep.OK {
		return nil, rep.Error
	}
	return rep.Result, ""
}

func ovStr(v string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func ovRandomJSONValue(r *rand.Rand, depth int) any {
	k := r.Intn(12)
	switch k {
	case 0:
		return nil
	case 1:
		return true
	case 2:
		return false
	case 3, 4:
		switch r.Intn(10) {
		case 0:
			return 0.0
		case 1:
			return -0.0
		case 2:
			return math.Inf(1)
		case 3:
			return math.NaN()
		default:
			return math.Float64frombits(r.Uint64())
		}
	case 5, 6:
		runes := []rune("aA09 .,+-eExXoObB_ \t\n\u00a0\u0085\u2003\u0130\u03a3\u03c2\u4e16🙂éß\x00")
		n := r.Intn(10)
		var sb strings.Builder
		for i := 0; i < n; i++ {
			sb.WriteRune(runes[r.Intn(len(runes))])
		}
		return sb.String()
	case 7, 8:
		if depth < 3 {
			n := r.Intn(4)
			arr := make([]any, n)
			for i := range arr {
				arr[i] = ovRandomJSONValue(r, depth+1)
			}
			return arr
		}
		return "nested"
	default:
		if depth < 3 {
			return map[string]any{"a": ovRandomJSONValue(r, depth+1)}
		}
		return "obj"
	}
}

func ovJSONSafe(v any) any {
	// Replace NaN/Inf with strings since JSON cannot encode non-finite floats
	// into std.json.Value; skip non-finite cases when comparing via JSON.
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 1.25
		}
		return x
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = ovJSONSafe(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = ovJSONSafe(e)
		}
		return out
	default:
		return v
	}
}

func ovRandBytes(r *rand.Rand, maxLen int) []byte {
	n := r.Intn(maxLen + 1)
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Intn(256))
	}
	return b
}

func ovHex(b []byte) string {
	return hex.EncodeToString(b)
}

type ovSelectResult struct {
	Body             string
	LastReadLine     int
	Truncated        bool
	TruncatedByBytes bool
}

type ovBoundedResult struct {
	Hash             string
	Body             string
	LastReadLine     int
	Truncated        bool
	TruncatedByBytes bool
}

func TestBloodDirectPureParity(t *testing.T) {
	p := ovStartProbe(t)
	seed := int64(20261223)
	r := rand.New(rand.NewSource(seed))
	counts := map[string]int{}
	check := func(ok bool, msg string, args ...any) {
		if !ok {
			t.Fatalf(msg, args...)
		}
	}

	// 1. selectLines on 6,000 random inputs (lines incl long lines, unicode, CRLF, empty).
	alphabet := []rune("abcXYZ019 .:-_/()\téüß世界🙂😀\u00a0\u0130")
	mkLine := func() string {
		switch r.Intn(12) {
		case 0:
			return ""
		case 1:
			n := 1900 + r.Intn(400)
			var sb strings.Builder
			for i := 0; i < n; i++ {
				sb.WriteRune(alphabet[r.Intn(len(alphabet))])
			}
			return sb.String()
		default:
			n := r.Intn(40)
			var sb strings.Builder
			for i := 0; i < n; i++ {
				sb.WriteRune(alphabet[r.Intn(len(alphabet))])
			}
			return sb.String()
		}
	}
	specialFloats := []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1e30, 1e30, -10, -1, -0.0, 0, 0.5, 1, 1.5, 2, 2.5, 3, 100, 1e9, 2147483648, 9223372036854775808.0}
	for i := 0; i < 6000; i++ {
		nl := r.Intn(60)
		lines := make([]string, nl)
		for j := range lines {
			lines[j] = mkLine()
		}
		var off, lim float64
		if r.Intn(2) == 0 {
			off = specialFloats[r.Intn(len(specialFloats))]
		} else {
			off = float64(r.Intn(80)) + r.Float64()
		}
		if r.Intn(2) == 0 {
			lim = specialFloats[r.Intn(len(specialFloats))]
		} else {
			lim = float64(r.Intn(80)) - 5 + r.Float64()
		}
		ln := r.Intn(2) == 0
		gsel, gerr := selectLines(lines, off, lim, ln)
		res, perr := p.call(map[string]any{
			"fn": "select_lines", "lines": lines, "offset": strconv.FormatFloat(off, 'g', -1, 64),
			"limit": strconv.FormatFloat(lim, 'g', -1, 64), "line_numbers": ln,
		})
		// strconv 'g' formats Inf as "+Inf"; our probe parse_f64_text accepts +Inf/-Inf.
		_ = res
		if gerr != nil {
			check(perr == gerr.Error(), "selectLines err mismatch (%d): go=%q blood=%q (off=%v lim=%v)", i, gerr.Error(), perr, off, lim)
			continue
		}
		check(perr == "", "selectLines unexpected blood err (%d): %s", i, perr)
		var bs ovSelectResult
		check(json.Unmarshal(res, &bs) == nil, "decode selectLines")
		check(gsel.body == bs.Body && gsel.lastReadLine == bs.LastReadLine && gsel.truncated == bs.Truncated && gsel.truncatedByBytes == bs.TruncatedByBytes,
			"selectLines mismatch case %d off=%v lim=%v ln=%v:\n go=(%q,%d,%v,%v)\n bl=(%q,%d,%v,%v)",
			i, off, lim, ln, gsel.body[:min(80, len(gsel.body))], gsel.lastReadLine, gsel.truncated, gsel.truncatedByBytes,
			bs.Body[:min(80, len(bs.Body))], bs.LastReadLine, bs.Truncated, bs.TruncatedByBytes)
	}
	counts["selectLines"] = 6000

	// Fix NaN/Inf offset/limit probe transport: strings "NaN"/"Infinity"/"-Infinity".
	// (parse_f64_text handles NaN, Infinity, -Infinity; strconv 'g' gave "NaN", "+Inf", "-Inf" — all handled.)

	// 2. jsNumber / jsString / isFalsy on 6,000 random JSON values.
	for i := 0; i < 6000; i++ {
		v := ovJSONSafe(ovRandomJSONValue(r, 0))
		gn := jsNumber(v)
		gj := jsString(v)
		gf := isFalsy(v)
		rawV, _ := json.Marshal(v)

		jnRes, _ := p.call(map[string]any{"fn": "js_number", "value": json.RawMessage(rawV)})
		var jnVal any
		_ = json.Unmarshal(jnRes, &jnVal)
		if s, ok := jnVal.(string); ok {
			if s == "NaN" {
				check(math.IsNaN(gn), "jsNumber NaN mismatch: go=%v", gn)
			} else if s == "Infinity" {
				check(math.IsInf(gn, 1), "jsNumber Inf mismatch: go=%v", gn)
			} else if s == "-Infinity" {
				check(math.IsInf(gn, -1), "jsNumber -Inf mismatch: go=%v", gn)
			}
		} else if f, ok := jnVal.(float64); ok {
			check(gn == f, "jsNumber mismatch %v: go=%v blood=%v (type %T)", v, gn, f, v)
		}

		jjRes, _ := p.call(map[string]any{"fn": "js_string", "value": json.RawMessage(rawV)})
		var jjVal string
		_ = json.Unmarshal(jjRes, &jjVal)
		check(gj == jjVal, "jsString mismatch %v: go=%q blood=%q", v, gj, jjVal)

		jfRes, _ := p.call(map[string]any{"fn": "is_falsy", "value": json.RawMessage(rawV)})
		var jfVal bool
		_ = json.Unmarshal(jfRes, &jfVal)
		check(gf == jfVal, "isFalsy mismatch %v: go=%v blood=%v", v, gf, jfVal)
	}
	counts["jsNumber/jsString/isFalsy"] = 6000

	// 3. jsNumberString on 25,000 float64 values (random bits + boundary values).
	for i := 0; i < 25000; i++ {
		var v float64
		switch i % 5 {
		case 0:
			v = math.Float64frombits(r.Uint64())
		case 1:
			v = math.Pow(10, float64(r.Intn(60)-30)) * (1 + r.Float64())
		case 2:
			v = float64(r.Int63n(1<<53)) / float64(1<<53)
		case 3:
			boundaries := []float64{0, math.Copysign(0, -1), 1e-7, 1e-6, 1e20, 1e21, math.MaxFloat64, math.SmallestNonzeroFloat64, 1.0 / 3.0, 9007199254740992}
			v = boundaries[r.Intn(len(boundaries))] * float64(1-r.Intn(3))
		case 4:
			v = float64(int64(r.Uint64())) // large integers near 2^63
		}
		want := jsNumberString(v)
		txt := strconv.FormatFloat(v, 'e', -1, 64)
		if math.IsNaN(v) {
			txt = "NaN"
		} else if math.IsInf(v, 1) {
			txt = "Infinity"
		} else if math.IsInf(v, -1) {
			txt = "-Infinity"
		}
		res, _ := p.call(map[string]any{"fn": "js_number_string", "number": txt})
		var got string
		_ = json.Unmarshal(res, &got)
		check(want == got, "jsNumberString(%v) = %q, want %q (bits=%x)", v, got, want, math.Float64bits(v))
	}
	counts["jsNumberString"] = 25000

	// 4. utf16Len / utf16Prefix on 8,000 random unicode strings.
	for i := 0; i < 8000; i++ {
		var sb strings.Builder
		runes := []rune("aé中🙂😀\u00a0\u0130ß\u2028\n\r\t\x00\uFFFD\U0001F9D1")
		n := r.Intn(60)
		for j := 0; j < n; j++ {
			sb.WriteRune(runes[r.Intn(len(runes))])
		}
		s := sb.String()
		resLen, _ := p.call(map[string]any{"fn": "utf16_len", "text": s})
		var gotLen int
		_ = json.Unmarshal(resLen, &gotLen)
		check(gotLen == utf16Len(s), "utf16Len(%q) = %d want %d", s, gotLen, utf16Len(s))
		nCut := r.Intn(100) - 5
		resPre, _ := p.call(map[string]any{"fn": "utf16_prefix", "text": s, "n": nCut})
		var gotPre string
		_ = json.Unmarshal(resPre, &gotPre)
		check(gotPre == utf16Prefix(s, nCut), "utf16Prefix(%q, %d) = %q want %q", s, nCut, gotPre, utf16Prefix(s, nCut))
	}
	counts["utf16Len/Prefix"] = 8000

	// 5. jsSliceBounds on 8,000 random bounds.
	for i := 0; i < 8000; i++ {
		vals := []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1e30, 1e30, -20, -3, -2, -1, -0.5, 0, 0.5, 1, 2.5, 3, 10, 50}
		start := vals[r.Intn(len(vals))]
		end := vals[r.Intn(len(vals))]
		length := r.Intn(60)
		gf, gt := jsSliceBounds(start, end, length)
		sStr := strconv.FormatFloat(start, 'g', -1, 64)
		eStr := strconv.FormatFloat(end, 'g', -1, 64)
		if math.IsInf(start, 1) {
			sStr = "Infinity"
		} else if math.IsInf(start, -1) {
			sStr = "-Infinity"
		}
		if math.IsInf(end, 1) {
			eStr = "Infinity"
		} else if math.IsInf(end, -1) {
			eStr = "-Infinity"
		}
		res, _ := p.call(map[string]any{"fn": "js_slice_bounds", "start": sStr, "end": eStr, "length": length})
		var got [2]int64
		_ = json.Unmarshal(res, &got)
		check(int(got[0]) == gf && int(got[1]) == gt, "jsSliceBounds(%v,%v,%d) = (%v,%v) want (%d,%d)", start, end, length, got[0], got[1], gf, gt)
	}
	counts["jsSliceBounds"] = 8000

	// 6. nodeExtname / nodeDirname / nodeBasename on 20,000 random paths.
	pathChars := []rune("aaA..///\\\\é中🙂_x-~012345")
	for i := 0; i < 20000; i++ {
		n := r.Intn(24)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			sb.WriteRune(pathChars[r.Intn(len(pathChars))])
		}
		s := sb.String()
		for fnName, want := range map[string]string{
			"node_extname":  nodeExtname(s),
			"node_dirname":  rt.NodeDirname(s),
			"node_basename": rt.NodeBasename(s),
		} {
			res, _ := p.call(map[string]any{"fn": fnName, "text": s})
			var got string
			_ = json.Unmarshal(res, &got)
			check(want == got, "%s(%q) = %q want %q", fnName, s, got, want)
		}
	}
	counts["nodeExtname/Dirname/Basename"] = 60000

	// 7. isBinaryHeader and detectImageMagic on 6,000 random byte slices.
	exts := []string{"", ".txt", ".png", ".zip", ".BIN", ".ipynb", ".gz", ".svg"}
	for i := 0; i < 6000; i++ {
		var b []byte
		switch r.Intn(4) {
		case 0:
			b = ovRandBytes(r, 128)
		case 1:
			n := 10 + r.Intn(120)
			b = make([]byte, n)
			for j := range b {
				if r.Float64() < 0.32 {
					b[j] = byte(r.Intn(32))
				} else {
					b[j] = 'a'
				}
			}
		case 2:
			n := r.Intn(5000)
			b = make([]byte, n)
			for j := range b {
				b[j] = 'x'
			}
			if n > 0 && r.Intn(2) == 0 {
				b[r.Intn(n)] = 0
			}
		case 3:
			b = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
			extra := r.Intn(10)
			b = append(b, make([]byte, extra)...)
			if r.Intn(2) == 0 {
				b = b[:r.Intn(len(b)+1)]
			}
		}
		ext := exts[r.Intn(len(exts))]
		bres, _ := p.call(map[string]any{"fn": "is_binary_header", "hex": ovHex(b), "ext": ext})
		var bbool bool
		_ = json.Unmarshal(bres, &bbool)
		check(bbool == isBinaryHeader(b, ext), "isBinaryHeader mismatch len=%d ext=%s", len(b), ext)

		mres, _ := p.call(map[string]any{"fn": "detect_image_magic", "hex": ovHex(b)})
		var ms string
		_ = json.Unmarshal(mres, &ms)
		wantM, _ := detectImageMagic(b)
		check(ms == wantM, "detectImageMagic mismatch: got %q want %q", ms, wantM)
	}
	counts["isBinaryHeader+detectImageMagic"] = 12000

	// 8. decodeUTF8Strict on 10,000 random byte slices.
	for i := 0; i < 10000; i++ {
		var b []byte
		switch r.Intn(4) {
		case 0:
			b = ovRandBytes(r, 40)
		case 1:
			b = []byte("hello 世界 🙂 é\n")
			if r.Intn(2) == 0 {
				b = append([]byte{0xef, 0xbb, 0xbf}, b...)
			}
			if len(b) > 0 && r.Intn(2) == 0 {
				b[r.Intn(len(b))] = byte(r.Intn(256))
			}
			if len(b) > 0 && r.Intn(3) == 0 {
				b = b[:r.Intn(len(b))]
			}
		case 2:
			b = []byte{0xef, 0xbb, 0xbf, 0xef, 0xbb, 0xbf, 'a'}
			b = b[:r.Intn(len(b)+1)]
		case 3:
			b = []byte{}
		}
		wantS, wantOK := decodeUTF8Strict(b)
		res, _ := p.call(map[string]any{"fn": "decode_utf8_strict", "hex": ovHex(b)})
		var parsed struct {
			Valid bool
			Text  string
		}
		_ = json.Unmarshal(res, &parsed)
		if wantOK {
			check(parsed.Valid && parsed.Text == wantS, "decodeUTF8Strict valid mismatch hex=%s go=%q bl=%+v", ovHex(b), wantS, parsed)
		} else {
			check(!parsed.Valid, "decodeUTF8Strict expected invalid hex=%s", ovHex(b))
		}
	}
	counts["decodeUTF8Strict"] = 10000

	// 9. isIncompleteUTF8Tail and validateUTF8Chunk on 12,000 cases.
	for i := 0; i < 12000; i++ {
		if i < 6000 {
			tail := ovRandBytes(r, 5)
			res, _ := p.call(map[string]any{"fn": "is_incomplete_utf8_tail", "hex": ovHex(tail)})
			var b bool
			_ = json.Unmarshal(res, &b)
			check(b == isIncompleteUTF8Tail(tail), "isIncompleteUTF8Tail(%x) got %v", tail, b)
		} else {
			var base []byte
			base = append(base, []byte("abc世界🙂é\n")...)
			base = append(base, ovRandBytes(r, 12)...)
			if r.Intn(2) == 0 {
				// Make mostly valid UTF-8 prefix + partial tail.
				base = append([]byte("hello 世界 🙂 "), ovRandBytes(r, 4)...)
			}
			split := 0
			if len(base) > 0 {
				split = r.Intn(len(base) + 1)
			}
			pend := []byte{}
			if len(base) > 3 && r.Intn(2) == 0 {
				pend = base[len(base)-2:]
				base = base[:len(base)-2]
			} else {
				chunk := base
				pend = nil
				res, _ := p.call(map[string]any{"fn": "validate_utf8_chunk", "hex": ovHex(chunk), "pending": ""})
				var parsed struct {
					Valid   bool
					Pending string
				}
				_ = json.Unmarshal(res, &parsed)
				goPend, goOK := validateUTF8Chunk(chunk, nil)
				check(parsed.Valid == goOK, "validateUTF8Chunk ok mismatch")
				if goOK {
					check(parsed.Pending == ovHex(goPend), "validateUTF8Chunk carried mismatch")
				}
				continue
			}
			res, _ := p.call(map[string]any{"fn": "validate_utf8_chunk", "hex": ovHex(base), "pending": ovHex(pend)})
			var parsed struct {
				Valid   bool
				Pending string
			}
			_ = json.Unmarshal(res, &parsed)
			goPend, goOK := validateUTF8Chunk(base, pend)
			check(parsed.Valid == goOK, "validateUTF8Chunk ok mismatch")
			if goOK {
				check(parsed.Pending == ovHex(goPend), "validateUTF8Chunk carried mismatch")
			}
			_ = split
		}
	}
	counts["isIncompleteUTF8Tail+validateUTF8Chunk"] = 12000

	// 10. nodeErrorMessage across errno codes and ops.
	errnos := []syscall.Errno{}
	for c := 0; c <= 200; c++ {
		errnos = append(errnos, syscall.Errno(c))
	}
	ops := []string{"open", "stat", "read", "lstat"}
	for _, code := range errnos {
		for _, op := range ops {
			pth := "/tmp/é🙂 path/" + strconv.Itoa(int(code))
			pe := &fs.PathError{Op: op, Path: pth, Err: code}
			want := nodeErrorMessage(pe)
			res, _ := p.call(map[string]any{"fn": "node_error_message_errno", "errno": int(code), "op": op, "path": pth})
			var got string
			_ = json.Unmarshal(res, &got)
			// Some errno codes map in Go via errors.Is(fs.ErrPermission) (EACCES, EPERM);
			// Blood io_kind maps EACCES/EPERM to Denied and node_error_message_for checks kind==Denied.
			check(want == got, "nodeErrorMessage errno=%d op=%s: go=%q blood=%q", code, op, want, got)
		}
	}
	counts["nodeErrorMessage"] = len(errnos) * len(ops)

	// 11. readBoundedSlice on 200 large/crafted files directly against Go.
	sdir := t.TempDir()
	rbsCount := 0
	for fidx := 0; fidx < 200; fidx++ {
		var b bytes.Buffer
		if fidx%4 == 0 {
			b.Write([]byte{0xef, 0xbb, 0xbf})
		}
		nLines := 1 + r.Intn(9000)
		for j := 0; j < nLines; j++ {
			switch r.Intn(6) {
			case 0:
				b.WriteString("\n")
			case 1:
				b.WriteString(strings.Repeat("😀é中x", 500+r.Intn(200)) + "\n")
			case 2:
				b.WriteString("short\r\n")
			default:
				b.WriteString(fmt.Sprintf("row %d abcdefghijklmnopqrstuvwxyz\n", j))
			}
		}
		if fidx%3 == 0 {
			// Pad to exceed snapshot threshold without newline at end.
			for b.Len() < 263000 {
				b.WriteByte('q')
			}
		}
		data := b.Bytes()
		if fidx%5 == 0 && len(data) > 10 {
			// Inject invalid UTF-8 at random position (tail, chunk boundary or inside line).
			pos := r.Intn(len(data))
			data[pos] = 0xff
		}
		fp := filepath.Join(sdir, fmt.Sprintf("rbs-%d.txt", fidx))
		if err := os.WriteFile(fp, data, 0o600); err != nil {
			t.Fatal(err)
		}
		for k := 0; k < 12; k++ {
			off := float64(r.Intn(7000))
			lim := float64(r.Intn(500))
			if k%4 == 0 {
				off = float64(r.Intn(500)) + 0.5
			}
			gHash, gSel, gErr := readBoundedSlice(fp, off, lim)
			res, perr := p.call(map[string]any{"fn": "read_bounded_slice", "path": fp, "offset": strconv.FormatFloat(off, 'g', -1, 64), "limit": strconv.FormatFloat(lim, 'g', -1, 64)})
			rbsCount++
			if gErr != nil {
				// For UTF-8 errors Go message is err.Error() and Blood ReadError.message matches.
				if strings.Contains(gErr.Error(), "File is not valid UTF-8") {
					check(perr == gErr.Error(), "readBoundedSlice utf8 err mismatch: go=%q blood=%q", gErr.Error(), perr)
				} else {
					// Non-UTF8 PathError: Blood ReadError.message is nodeErrorMessage(err).
					check(perr == nodeErrorMessage(gErr), "readBoundedSlice os err mismatch: go=%q blood=%q", nodeErrorMessage(gErr), perr)
				}
				continue
			}
			check(perr == "", "readBoundedSlice blood unexpected err: %s", perr)
			var bs ovBoundedResult
			_ = json.Unmarshal(res, &bs)
			check(bs.Hash == gHash && bs.Body == gSel.body && bs.LastReadLine == gSel.lastReadLine && bs.Truncated == gSel.truncated && bs.TruncatedByBytes == gSel.truncatedByBytes,
				"readBoundedSlice mismatch file %d off=%v lim=%v hashEq=%v lastGo=%d lastBl=%d trGo=%v trBl=%v lenBodyGo=%d lenBodyBl=%d",
				fidx, off, lim, bs.Hash == gHash, gSel.lastReadLine, bs.LastReadLine, gSel.truncated, bs.Truncated, len(gSel.body), len(bs.Body))
		}
	}
	counts["readBoundedSlice"] = rbsCount

	// 12. suggestPaths on 2,000 random paths in fixture dirs with unicode names.
	dirA := t.TempDir()
	for _, nm := range []string{"alpha.txt", "Alpha.txt", "álpha.txt", "beta.md", ".hidden", "zzz", "\u0130x", "ΑΣ"} {
		_ = os.WriteFile(filepath.Join(dirA, nm), []byte("x"), 0o600)
	}
	for i := 0; i < 2000; i++ {
		cand := []string{"alpha", "ALPHA", "alpha.txt", "beta", "missing", "", ".", "..", ".hid", "\u0130", "ασ", "ας"}[r.Intn(12)]
		pth := filepath.Join(dirA, cand)
		if r.Intn(4) == 0 {
			pth = filepath.Join(dirA, "no-dir", cand)
		}
		want := rt.SuggestPaths(pth, "")
		res, _ := p.call(map[string]any{"fn": "suggest_paths", "path": pth})
		var got string
		_ = json.Unmarshal(res, &got)
		check(got == want, "suggestPaths(%q) = %q want %q", pth, got, want)
	}
	counts["suggestPaths"] = 2000

	total := 0
	for k, v := range counts {
		fmt.Printf("PURE_COUNT %-40s %d\n", k, v)
		total += v
	}
	fmt.Printf("PURE_TOTAL %d\n", total)
}
`
