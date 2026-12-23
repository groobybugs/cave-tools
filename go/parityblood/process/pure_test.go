//go:build parityblood

package processparity

import (
	"context"
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func randBytes(r *rand.Rand, maxLen int) []byte {
	n := r.Intn(maxLen + 1)
	b := make([]byte, n)
	r.Read(b)
	return b
}

var runePool = []rune("abcdeXYZ019 _-./\\'\"`$*?[](){}^+|~@#%&=:,;\n\t\réüñ€✓😀🦀🚀\u00a0\u0085\ufeff\u2000\u2028\u3000\u202f")

func randUnicodeString(r *rand.Rand, maxRunes int) string {
	n := r.Intn(maxRunes + 1)
	var sb strings.Builder
	for i := 0; i < n; i++ {
		if r.Intn(4) == 0 {
			// occasional random codepoint
			cp := rune(r.Intn(0x110000))
			if cp >= 0xd800 && cp <= 0xdfff {
				cp = 'x'
			}
			sb.WriteRune(cp)
		} else {
			sb.WriteRune(runePool[r.Intn(len(runePool))])
		}
	}
	return sb.String()
}

func TestPureCompactOutput(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "", nil...)
	defer pc.close()

	cases := [][2]string{
		{"out", "err"}, {"", "err"}, {"out", ""}, {"", ""},
		{"a\n", "b\n"}, {"same", "same"},
	}
	r := rand.New(rand.NewSource(101))
	for i := 0; i < 2000; i++ {
		cases = append(cases, [2]string{randUnicodeString(r, 20), randUnicodeString(r, 20)})
	}
	reqs := make([]map[string]any, len(cases))
	for i, c := range cases {
		reqs[i] = req("compact_output", map[string]any{"stdout": c[0], "stderr": c[1]})
	}
	resps := pc.callBatch(reqs)
	for i, pr := range resps {
		got := mustResultStr(t, pr)
		want := runtime.CompactOutput(cases[i][0], cases[i][1])
		if got != want {
			t.Fatalf("case %d: CompactOutput(%q,%q) blood=%q want=%q", i, cases[i][0], cases[i][1], got, want)
		}
	}
}

func TestPureCaptureNotice(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "", nil...)
	cases := [][2]bool{{true, true}, {true, false}, {false, true}, {false, false}}
	r := rand.New(rand.NewSource(102))
	reqs := make([]map[string]any, 0, 2004)
	for i := 0; i < 2000; i++ {
		cases = append(cases, [2]bool{r.Intn(2) == 0, r.Intn(2) == 0})
	}
	for _, c := range cases {
		reqs = append(reqs, req("capture_notice", map[string]any{"stdout_truncated": c[0], "stderr_truncated": c[1]}))
	}
	resps := pc.callBatch(reqs)
	for i, pr := range resps {
		want := runtime.CaptureNotice(cases[i][0], cases[i][1])
		var got *string
		if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("case %d mismatch: got=%v want=%v", i, got, want)
		}
	}
}

func TestPureDecodeUTF8Replace(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "", nil...)

	known := [][]byte{
		[]byte("hello"), []byte("caf\xc3\xa9"), []byte("€"), []byte("😀"),
		{0xe2, 0x82}, {0x80, 0x80}, {0xff, 'a'}, {0xc0, 0x80}, nil, {},
		{0xed, 0xa0, 0x80}, {0xed, 0x9f, 0xbf}, {0xed, 0xbf, 0xbf}, // surrogates & boundary
		{0xe0, 0x80, 0x80}, {0xe0, 0x9f, 0xbf}, {0xe0, 0xa0}, {0xf0, 0x80, 0x80, 0x80},
		{0xf0, 0x8f, 0xbf, 0xbf}, {0xf4, 0x8f, 0xbf, 0xbf}, {0xf4, 0x90, 0x80, 0x80},
		{0xe2, 0x28, 0xa1}, {0xf0, 0x9f, 0x98}, {0xf0, 0x90, 0x28, 0x41},
	}
	r := rand.New(rand.NewSource(103))
	for i := 0; i < 5000; i++ {
		switch i % 4 {
		case 0:
			known = append(known, randBytes(r, 64))
		case 1:
			b := []byte(randUnicodeString(r, 20))
			// mutate a few random bytes
			for m := 0; m < 1+r.Intn(3) && len(b) > 0; m++ {
				b[r.Intn(len(b))] = byte(r.Intn(256))
			}
			known = append(known, b)
		case 2:
			// random valid UTF-8 prefix + random invalid tail
			b := append([]byte(randUnicodeString(r, 10)), randBytes(r, 12)...)
			known = append(known, b)
		default:
			// bytes biased toward multibyte lead and continuation ranges
			n := r.Intn(32)
			b := make([]byte, n)
			for j := range b {
				b[j] = byte(0x80 + r.Intn(0x80))
			}
			known = append(known, b)
		}
	}
	reqs := make([]map[string]any, len(known))
	for i, b := range known {
		reqs[i] = req("decode_utf8_replace", map[string]any{"bytes_hex": hexOf(b)})
	}
	resps := pc.callBatch(reqs)
	for i, pr := range resps {
		got := mustResultStr(t, pr)
		want := runtime.DecodeUTF8Replace(known[i])
		if got != want {
			t.Fatalf("case %d bytes=%x: blood=%q want=%q", i, known[i], got, want)
		}
	}
}

func TestPureTailUTF8SafeAndBoundedCapture(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "", nil...)

	// tailUTF8Safe table from TestTailUTF8Safe plus seeded random
	type tailCase struct {
		raw      string
		maxLines int
		maxBytes int
	}
	tails := []tailCase{
		{"a\nb\n", 10, 100}, {"a\nb\nc\n", 2, 100}, {"a\nb\nc", 2, 100},
		{"abcdefghij", 2000, 4}, {"é", 2000, 1}, {"a\nb\nc", 0, 100}, {"", 5, 10}, {"abc", 5, 0},
	}
	r := rand.New(rand.NewSource(104))
	for i := 0; i < 3000; i++ {
		tails = append(tails, tailCase{randUnicodeString(r, 60), r.Intn(20), r.Intn(80)})
	}
	tailReqs := make([]map[string]any, len(tails))
	for i, tc := range tails {
		tailReqs[i] = req("tail_utf8_safe", map[string]any{"raw": tc.raw, "max_lines": tc.maxLines, "max_bytes": tc.maxBytes})
	}
	tailResps := pc.callBatch(tailReqs)
	for i, pr := range tailResps {
		got := mustResultStr(t, pr)
		want := refTailUTF8Safe(tails[i].raw, tails[i].maxLines, tails[i].maxBytes)
		if got != want {
			t.Fatalf("tail case %d (%q, %d, %d): blood=%q want=%q", i, tails[i].raw, tails[i].maxLines, tails[i].maxBytes, got, want)
		}
	}

	// boundedCapture random chunk sequences (chunks passed in fixed-size 32KB pieces in real loop;
	// our push chunks chunks into <=32768 pieces like process push loop; mirror push uses same 32KB piece splitting here
	// and we also cross-check with real RunCommand in process tests).
	type capOut struct {
		Text string `json:"text"`
		Cut  bool   `json:"cut"`
	}
	type capCase struct {
		maxBytes int
		maxLines int
		chunks   [][]byte
	}
	cases := []capCase{
		{5, 100, [][]byte{[]byte("aaaaa"), []byte("bbbbb"), []byte("ccccc")}},
		{4, 100, [][]byte{[]byte("0123456789")}},
		{4, 100, [][]byte{[]byte("hi")}},
	}
	for i := 0; i < 2500; i++ {
		nc := 1 + r.Intn(8)
		chunks := make([][]byte, 0, nc)
		for j := 0; j < nc; j++ {
			// half arbitrary raw bytes, half text
			if r.Intn(2) == 0 {
				chunks = append(chunks, randBytes(r, 300))
			} else {
				chunks = append(chunks, []byte(randUnicodeString(r, 80)))
			}
		}
		cases = append(cases, capCase{1 + r.Intn(150), r.Intn(15), chunks})
	}
	capReqs := make([]map[string]any, len(cases))
	for i, cc := range cases {
		hexes := make([]string, len(cc.chunks))
		for j, ch := range cc.chunks {
			hexes[j] = hexOf(ch)
		}
		capReqs[i] = req("bounded_capture", map[string]any{"max_bytes": cc.maxBytes, "max_lines": cc.maxLines, "chunks_hex": hexes})
	}
	capResps := pc.callBatch(capReqs)
	for i, pr := range capResps {
		var got capOut
		if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
			t.Fatalf("cap unmarshal: %v", err)
		}
		// mirror using 32KB piece splitting (as in run_command loop reads)
		ref := newRefBoundedCapture(cases[i].maxBytes, cases[i].maxLines)
		for _, ch := range cases[i].chunks {
			ref.push(ch)
		}
		wantText, wantCut := ref.finalize()
		if got.Text != wantText || got.Cut != wantCut {
			t.Fatalf("capture case %d: blood=(%q,%v) want=(%q,%v) maxBytes=%d maxLines=%d", i, got.Text, got.Cut, wantText, wantCut, cases[i].maxBytes, cases[i].maxLines)
		}
	}
}

func TestPureUTF16AndTruncateUTF16(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "", nil...)
	type uCase struct {
		s string
		n int
	}
	cases := []uCase{}
	r := rand.New(rand.NewSource(105))
	for i := 0; i < 2500; i++ {
		n := r.Intn(30)
		if i%5 == 0 {
			n = 495 + r.Intn(12)
		}
		cases = append(cases, uCase{randUnicodeString(r, 40), n})
	}
	cases = append(cases, uCase{strings.Repeat("a", 499) + "😀" + "b", 500})
	lenReqs := make([]map[string]any, len(cases))
	trReqs := make([]map[string]any, len(cases))
	for i, c := range cases {
		lenReqs[i] = req("utf16_length", map[string]any{"s": c.s})
		trReqs[i] = req("truncate_utf16", map[string]any{"s": c.s, "n": c.n})
	}
	lenResps := pc.callBatch(lenReqs)
	trResps := pc.callBatch(trReqs)
	for i, c := range cases {
		var gotLen int64
		if err := json.Unmarshal(mustResultJSON(t, lenResps[i]), &gotLen); err != nil {
			t.Fatal(err)
		}
		if gotLen != int64(refUTF16Length(c.s)) {
			t.Fatalf("case %d utf16_length(%q) = %d want %d", i, c.s, gotLen, refUTF16Length(c.s))
		}
		gotTr := mustResultStr(t, trResps[i])
		wantTr := refTruncateUTF16(c.s, c.n)
		if gotTr != wantTr {
			t.Fatalf("case %d truncate_utf16(%q,%d) = %q want %q", i, c.s, c.n, gotTr, wantTr)
		}
	}
}

func TestPureToPosixContainsResolveAndEnvFromEnviron(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "", nil...)
	r := rand.New(rand.NewSource(106))

	// ToPosixPath (2,200 cases)
	posixInputs := []string{`a\b\c`, "a/b/c", `a\b/c`, "", `\`, `\\a\\b`, "\uFFFD"}
	for i := 0; i < 2200; i++ {
		posixInputs = append(posixInputs, randUnicodeString(r, 40))
	}
	pReqs := make([]map[string]any, len(posixInputs))
	for i, s := range posixInputs {
		pReqs[i] = req("to_posix_path", map[string]any{"value": s})
	}
	pResps := pc.callBatch(pReqs)
	for i, pr := range pResps {
		want := runtime.ToPosixPath(posixInputs[i])
		if got := mustResultStr(t, pr); got != want {
			t.Fatalf("ToPosixPath(%q): got %q want %q", posixInputs[i], got, want)
		}
	}

	// ContainsPath (2,200 cases + TestContainsPath cases)
	base := t.TempDir()
	contInputs := [][2]string{
		{base, base}, {base, base + "/file.txt"}, {base, base + "/a/b/c.txt"},
		{base + "/a", base + "/a/./b"}, {base, filepath.Dir(base)}, {base, base + "-sibling"},
		{base, "/definitely/elsewhere"},
	}
	segments := []string{"a", "b", "..", ".", "file", "dir", "ab", "", "a..b", "..a", ".." + "/", "/.."}
	for i := 0; i < 2200; i++ {
		mk := func() string {
			parts := []string{}
			np := r.Intn(6)
			for j := 0; j < np; j++ {
				parts = append(parts, segments[r.Intn(len(segments))])
			}
			sep := "/"
			s := strings.Join(parts, sep)
			if r.Intn(3) != 0 {
				s = "/" + s
			}
			if r.Intn(4) == 0 {
				s += "/"
			}
			if s == "" {
				s = "."
			}
			return s
		}
		contInputs = append(contInputs, [2]string{mk(), mk()})
	}
	cReqs := make([]map[string]any, len(contInputs))
	rpReqs := make([]map[string]any, len(contInputs))
	for i, pair := range contInputs {
		cReqs[i] = req("contains_path", map[string]any{"parent": pair[0], "child": pair[1]})
		rpReqs[i] = req("resolve_path", map[string]any{"cwd": pair[0], "value": pair[1]})
	}
	cResps := pc.callBatch(cReqs)
	rpResps := pc.callBatch(rpReqs)
	for i, pair := range contInputs {
		want := runtime.ContainsPath(pair[0], pair[1])
		got := mustBool(t, cResps[i])
		if got != want {
			t.Fatalf("case %d ContainsPath(%q,%q) = %v want %v", i, pair[0], pair[1], got, want)
		}
		wantRP := refResolvePath(pair[0], pair[1])
		gotRP := mustResultStr(t, rpResps[i])
		if gotRP != wantRP {
			t.Fatalf("case %d resolvePath(%q,%q) = %q want %q", i, pair[0], pair[1], gotRP, wantRP)
		}
	}

	// EnvFromEnviron (2,200 random lists)
	type envCase struct {
		entries []string
	}
	envCases := []envCase{{entries: []string{"A=1", "B=x=y", "NOEQUALS"}}}
	for i := 0; i < 2200; i++ {
		n := r.Intn(15)
		entries := make([]string, 0, n)
		keys := []string{"A", "B", "PATH", "HOME", "", "X", "CAVE"}
		for j := 0; j < n; j++ {
			switch r.Intn(6) {
			case 0:
				entries = append(entries, "NOEQ")
			case 1:
				entries = append(entries, "")
			default:
				entries = append(entries, keys[r.Intn(len(keys))]+"="+randUnicodeString(r, 8))
			}
		}
		envCases = append(envCases, envCase{entries})
	}
	eReqs := make([]map[string]any, len(envCases))
	for i, ec := range envCases {
		eReqs[i] = req("env_from_environ", map[string]any{"environ": ec.entries})
	}
	eResps := pc.callBatch(eReqs)
	for i, pr := range eResps {
		var got map[string]string
		if err := json.Unmarshal(mustResultJSON(t, pr), &got); err != nil {
			t.Fatal(err)
		}
		want := runtime.EnvFromEnviron(envCases[i].entries)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("EnvFromEnviron case %d: got=%v want=%v", i, got, want)
		}
	}
}

func filepathDir(p string) string {
	return filepath.Dir(p)
}

func TestPureContextAndLocalContext(t *testing.T) {
	// LocalContext and process fallbacks via real Go helper process with controlled env.
	procEnv := processEnvForTest(t, map[string]string{"CAVE_TOOLS_CONTEXT_PROBE": "set", "CUSTOM_VAR": "custom123", "PARITY_CTX_HELPER": "1"})
	tmpCwd := t.TempDir()

	// Go helper subprocess for background context (no CallContext attached)
	helperCmd := exec.Command(os.Args[0], "-test.run=^$")
	helperCmd.Env = envMapToSlice(procEnv)
	helperCmd.Dir = tmpCwd
	hOut, err := helperCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("context helper failed: %v: %s", err, hOut)
	}
	var goBg struct {
		Cwd      string            `json:"cwd"`
		Env      map[string]string `json:"env"`
		ClientID string            `json:"client_id"`
	}
	if err := json.Unmarshal(hOut, &goBg); err != nil {
		t.Fatalf("helper json: %v: %s", err, hOut)
	}

	bgCtxMap := map[string]any{"has_call": false}
	pc := newProbeClient(t, procEnv, tmpCwd)
	batch := pc.callBatch([]map[string]any{
		req("get_cwd", map[string]any{"ctx": bgCtxMap}),
		req("get_env", map[string]any{"ctx": bgCtxMap}),
		req("get_client_id", map[string]any{"ctx": bgCtxMap}),
		req("get_context", map[string]any{"ctx": bgCtxMap}),
		req("local_context", map[string]any{"session_id": "session-9"}),
	})
	if got := mustResultStr(t, batch[0]); got != goBg.Cwd {
		t.Fatalf("GetCwd fallback: got %q want %q", got, goBg.Cwd)
	}
	var gotEnv map[string]string
	if err := json.Unmarshal(mustResultJSON(t, batch[1]), &gotEnv); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotEnv, goBg.Env) {
		t.Fatalf("GetEnv fallback differs: got %d vars, want %d vars", len(gotEnv), len(goBg.Env))
	}
	if got := mustResultStr(t, batch[2]); got != "local" || got != goBg.ClientID {
		t.Fatalf("GetClientID = %q want %q", got, goBg.ClientID)
	}
	if string(mustResultJSON(t, batch[3])) != "null" {
		t.Fatalf("GetContext on background = %s, want null", batch[3].Result)
	}
	// LocalContext fields
	var lc struct {
		SessionID        string            `json:"session_id"`
		Cwd              string            `json:"cwd"`
		ClientID         string            `json:"client_id"`
		SessionNamespace string            `json:"session_namespace"`
		ClientPID        *int              `json:"client_pid"`
		Env              map[string]string `json:"env"`
	}
	if err := json.Unmarshal(mustResultJSON(t, batch[4]), &lc); err != nil {
		t.Fatal(err)
	}
	if lc.SessionID != "session-9" || lc.ClientID != "local" || lc.Cwd != goBg.Cwd || lc.ClientPID != nil || lc.SessionNamespace != "" {
		t.Fatalf("LocalContext fields = %+v", lc)
	}
	if !reflect.DeepEqual(lc.Env, goBg.Env) {
		t.Fatalf("LocalContext Env does not match process env")
	}
	// Also real Go LocalContext check directly in-process:
	goLC := runtime.LocalContext("session-9")
	if goLC.SessionID != lc.SessionID || goLC.ClientID != lc.ClientID {
		t.Fatalf("Go LocalContext sanity failed: %+v", goLC)
	}

	// 2,000 random explicit contexts for GetCwd/GetEnv/GetClientID/GetContext and RunWithContext
	r := rand.New(rand.NewSource(107))
	type ctxCase struct {
		cwd      string
		clientID string
		session  string
		ns       string
		env      map[string]string
		hasCall  bool
	}
	cases := make([]ctxCase, 0, 2000)
	for i := 0; i < 2000; i++ {
		env := map[string]string{}
		for k := 0; k < r.Intn(8); k++ {
			env[[]string{"A", "PATH", "HOME", "B"}[r.Intn(4)]] = randUnicodeString(r, 10)
		}
		cases = append(cases, ctxCase{randUnicodeString(r, 15), randUnicodeString(r, 8), randUnicodeString(r, 8), randUnicodeString(r, 5), env, r.Intn(5) != 0})
	}
	reqs := make([]map[string]any, 0, 8000)
	for _, cc := range cases {
		cm := map[string]any{
			"cwd": cc.cwd, "client_id": cc.clientID, "session_id": cc.session,
			"session_namespace": cc.ns, "env": cc.env, "has_call": cc.hasCall,
		}
		reqs = append(reqs,
			req("get_cwd", map[string]any{"ctx": cm}),
			req("get_env", map[string]any{"ctx": cm}),
			req("get_client_id", map[string]any{"ctx": cm}),
			req("get_context", map[string]any{"ctx": cm}),
		)
	}
	resps := pc.callBatch(reqs)
	for i, cc := range cases {
		base := context.Background()
		if cc.hasCall {
			call := &runtime.CallContext{SessionID: cc.session, Cwd: cc.cwd, Env: cc.env, ClientID: cc.clientID, SessionNamespace: cc.ns}
			base = runtime.RunWithContext(base, call, func(ctx context.Context) context.Context { return ctx })
		}
		wantCwd := runtime.GetCwd(base)
		// For has_call=false cases Cwd comes from process cwd of probe; compare only when has_call true or same proc cwd.
		if cc.hasCall {
			if got := mustResultStr(t, resps[4*i]); got != wantCwd {
				t.Fatalf("case %d GetCwd got %q want %q", i, got, wantCwd)
			}
			var gotEnv map[string]string
			json.Unmarshal(mustResultJSON(t, resps[4*i+1]), &gotEnv)
			if !reflect.DeepEqual(gotEnv, runtime.GetEnv(base)) {
				t.Fatalf("case %d GetEnv mismatch", i)
			}
		}
		if got := mustResultStr(t, resps[4*i+2]); got != runtime.GetClientID(base) {
			t.Fatalf("case %d GetClientID got %q want %q", i, got, runtime.GetClientID(base))
		}
		var gotCtx *struct {
			SessionID string `json:"session_id"`
			Cwd       string `json:"cwd"`
			ClientID  string `json:"client_id"`
		}
		if err := json.Unmarshal(mustResultJSON(t, resps[4*i+3]), &gotCtx); err != nil {
			t.Fatal(err)
		}
		wantCall := runtime.GetContext(base)
		if (wantCall == nil) != (gotCtx == nil) {
			t.Fatalf("case %d GetContext nil mismatch: got=%v want=%v", i, gotCtx != nil, wantCall != nil)
		}
		if wantCall != nil && (gotCtx.SessionID != wantCall.SessionID || gotCtx.Cwd != wantCall.Cwd || gotCtx.ClientID != wantCall.ClientID) {
			t.Fatalf("case %d GetContext mismatch", i)
		}
	}

	// Explicit RunWithContext + nested isolation from TestContextIsolation semantics
	baseCtx := map[string]any{"cwd": "/outer-process", "has_call": false}
	call1 := map[string]any{"session_id": "s1", "cwd": "/tmp/example", "env": map[string]string{"CAVE": "yes"}, "client_id": "conn-7"}
	call2 := map[string]any{"session_id": "s2", "cwd": "/other", "env": map[string]string{}, "client_id": "c2"}
	rwBatch := pc.callBatch([]map[string]any{
		req("run_with_context", map[string]any{"ctx": baseCtx, "call": call1}),
		req("run_with_context", map[string]any{"ctx": baseCtx, "call": call2}),
	})
	var rw1, rw2 struct {
		Cwd string `json:"cwd"`
	}
	json.Unmarshal(mustResultJSON(t, rwBatch[0]), &rw1)
	json.Unmarshal(mustResultJSON(t, rwBatch[1]), &rw2)
	goC1 := runtime.RunWithContext(context.Background(), &runtime.CallContext{Cwd: "/tmp/example"}, func(ctx context.Context) string { return runtime.GetCwd(ctx) })
	if rw1.Cwd != goC1 || rw1.Cwd != "/tmp/example" {
		t.Fatalf("RunWithContext cwd = %q want %q", rw1.Cwd, goC1)
	}
}

func refResolvePath(cwd, value string) string {
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Join(cwd, value)
}

func TestPureLineWindowFromLinesAndSliceAndNumbers(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "", nil...)
	r := rand.New(rand.NewSource(108))

	// LineWindowFromLines through REAL exported Go runtime.LineWindowFromLines (2,500 cases)
	type lwCase struct {
		lines  []string
		line   float64
		ctxVal float64
		ctxArg any
		lnArg  any
	}
	cases := make([]lwCase, 0, 2500)
	linesBase := []string{"alpha", "beta\ngamma", "", strings.Repeat("y", 600), strings.Repeat("a", 499) + "😀" + "b", "é\u0301😀尾"}
	for i := 0; i < 2500; i++ {
		n := r.Intn(8)
		ls := make([]string, 0, n)
		for j := 0; j < n; j++ {
			ls = append(ls, linesBase[r.Intn(len(linesBase))])
		}
		line := float64(r.Intn(12)) - 2
		ctxv := float64(r.Intn(8))
		if i%3 == 0 {
			line += 0.5
		}
		if i%7 == 0 {
			ctxv += 1.5
		}
		ctxArg := any(ctxv)
		lnArg := any(line)
		if i%97 == 0 {
			ctxv = math.NaN()
			ctxArg = "NaN"
		}
		if i%131 == 0 {
			ctxv = math.Inf(1)
			ctxArg = "Infinity"
		}
		if i%173 == 0 {
			line = math.NaN()
			lnArg = "NaN"
		}
		cases = append(cases, lwCase{ls, line, ctxv, ctxArg, lnArg})
	}
	reqs := make([]map[string]any, len(cases))
	for i, c := range cases {
		reqs[i] = req("line_window_from_lines", map[string]any{"lines": c.lines, "line": c.lnArg, "line_context": c.ctxArg})
	}
	resps := pc.callBatch(reqs)
	for i, c := range cases {
		want := runtime.LineWindowFromLines(c.lines, c.line, c.ctxVal)
		var got []runtime.LineWindow
		if err := json.Unmarshal(mustResultJSON(t, resps[i]), &got); err != nil {
			t.Fatalf("case %d unmarshal: %v raw=%s", i, err, resps[i].Result)
		}
		if len(got) == 0 && len(want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("case %d LineWindowFromLines mismatch: got=%+v want=%+v", i, got, want)
		}
	}

	// jsNumberString (2,500 random float64 bit patterns + Go unit cases)
	floatCases := []float64{1000, 2.5, 1e21, 1e19, math.Inf(1), math.Inf(-1), math.NaN(), 0, math.Copysign(0, -1), 1e-6, 1e-7, 1e20, 0.1, -0.0000012, 123456789012345678.0}
	for i := 0; i < 2500; i++ {
		switch i % 3 {
		case 0:
			floatCases = append(floatCases, math.Float64frombits(r.Uint64()))
		case 1:
			floatCases = append(floatCases, math.Ldexp(r.Float64(), r.Intn(1400)-700))
		default:
			floatCases = append(floatCases, math.Trunc(r.Float64()*1e22)/100)
		}
	}
	fReqs := make([]map[string]any, len(floatCases))
	for i, v := range floatCases {
		var arg any = v
		if math.IsNaN(v) {
			arg = "NaN"
		} else if math.IsInf(v, 1) {
			arg = "Infinity"
		} else if math.IsInf(v, -1) {
			arg = "-Infinity"
		}
		fReqs[i] = req("js_number_string", map[string]any{"value": arg})
	}
	fResps := pc.callBatch(fReqs)
	for i, v := range floatCases {
		want := refJSNumberString(v)
		got := mustResultStr(t, fResps[i])
		if got != want {
			t.Fatalf("case %d jsNumberString(%v) blood=%q want=%q", i, v, got, want)
		}
	}

	// jsSliceEnd + parse_path_lines (2,200 random cases)
	type ppCase struct {
		stdout string
		limit  float64
		arg    any
	}
	ppCases := []ppCase{
		{strings.Join([]string{"./a.txt", `.\b.txt`, "/abs/c.txt", ".//d.txt", `..\e.txt`, "", "  spaced.txt  ", `nested\f.txt`}, "\n"), 10, 10.0},
		{"a\nb\nc\nd\ne\n", 2.5, 2.5},
		{"a\nb\nc\nd\ne\n", -1, -1.0},
		{"a\nb\nc\nd\ne\n", math.NaN(), "NaN"},
		{"a\nb\nc\nd\ne\n", math.Inf(1), "Infinity"},
		{"a\nb\nc\nd\ne\n", math.Inf(-1), "-Infinity"},
		{"\ufeffa.ts\nb.ts\u0085\n", 10, 10.0},
	}
	for i := 0; i < 2200; i++ {
		var sb strings.Builder
		nl := r.Intn(20)
		for j := 0; j < nl; j++ {
			sb.WriteString([]string{"./", `.\`, "/", `\`, "  ", "\ufeff", "..\\", "./", ""}[r.Intn(9)])
			sb.WriteString(randUnicodeString(r, 8))
			if r.Intn(3) == 0 {
				sb.WriteString("  ")
			}
			if j < nl-1 || r.Intn(2) == 0 {
				sb.WriteByte('\n')
			}
		}
		lim := float64(r.Intn(30)) - 10
		arg := any(lim)
		if i%23 == 0 {
			lim = 0.5*float64(r.Intn(40)) - 10
			arg = lim
		}
		if i%89 == 0 {
			lim = math.NaN()
			arg = "NaN"
		}
		ppCases = append(ppCases, ppCase{sb.String(), lim, arg})
	}
	ppReqs := make([]map[string]any, len(ppCases))
	for i, c := range ppCases {
		ppReqs[i] = req("parse_path_lines", map[string]any{"stdout": c.stdout, "limit": c.arg})
	}
	ppResps := pc.callBatch(ppReqs)
	for i, c := range ppCases {
		want := refParsePathLines(c.stdout, c.limit)
		var got []string
		if err := json.Unmarshal(mustResultJSON(t, ppResps[i]), &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("case %d parse_path_lines limit=%v: got=%q want=%q (stdout=%q)", i, c.limit, got, want, c.stdout)
		}
	}
}

func TestPureSignalAndCmdlineAndGlob(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "", nil...)
	r := rand.New(rand.NewSource(109))

	// signalFromName
	sigNames := []string{"", "SIGTERM", "SIGKILL", "sigterm", "TERM", "SIGNOTREAL", "SIGINT", "SIGHUP"}
	for num, name := range refSignalNumbers {
		_ = num
		sigNames = append(sigNames, name)
	}
	for i := 0; i < 2000; i++ {
		sigNames = append(sigNames, "SIG"+randUnicodeString(r, 8))
	}
	sReqs := make([]map[string]any, len(sigNames))
	for i, s := range sigNames {
		sReqs[i] = req("signal_from_name", map[string]any{"name": s})
	}
	sResps := pc.callBatch(sReqs)
	for i, s := range sigNames {
		wantSig, wantOK := refSignalFromName(s)
		var got struct {
			Sig *int `json:"sig"`
		}
		if err := json.Unmarshal(mustResultJSON(t, sResps[i]), &got); err != nil {
			t.Fatal(err)
		}
		if wantOK {
			if got.Sig == nil || *got.Sig != wantSig {
				t.Fatalf("signal_from_name(%q) got=%v want=%d", s, got.Sig, wantSig)
			}
		} else if got.Sig != nil {
			t.Fatalf("signal_from_name(%q) got=%v want nil", s, *got.Sig)
		}
	}

	// signal_name
	numReqs := make([]map[string]any, 0, 300)
	for n := -2; n < 70; n++ {
		numReqs = append(numReqs, req("signal_name", map[string]any{"number": n}))
	}
	numResps := pc.callBatch(numReqs)
	idx := 0
	for n := -2; n < 70; n++ {
		want := refSignalName(n)
		if n < 0 {
			// signal_number_name takes u8 in process_unix only receives signals > 0
			idx++
			continue
		}
		if got := mustResultStr(t, numResps[idx]); got != want {
			t.Fatalf("signal_name(%d) = %q want %q", n, got, want)
		}
		idx++
	}

	// cmdExeCommandLine
	cmdCases := [][2]string{{`C:\Windows\system32\cmd.exe`, `echo "a b" & dir "C:\x y"`}}
	for i := 0; i < 2000; i++ {
		cmdCases = append(cmdCases, [2]string{randUnicodeString(r, 12), randUnicodeString(r, 30)})
	}
	cmReqs := make([]map[string]any, len(cmdCases))
	for i, c := range cmdCases {
		cmReqs[i] = req("cmd_exe_command_line", map[string]any{"shell": c[0], "command": c[1]})
	}
	cmResps := pc.callBatch(cmReqs)
	for i, c := range cmdCases {
		if got := mustResultStr(t, cmResps[i]); got != refCmdExeCommandLine(c[0], c[1]) {
			t.Fatalf("cmdExe case %d mismatch: got %q", i, got)
		}
	}

	// glob_match: Go TestGlobToRegExp table + 2,200 random globs/candidates via refGlobToRegExp (jsre.MustCompile)
	globPatterns := []string{
		"*", "**/*.ts", "?", "a.b", "[a]$", "a\u00a0*", "\ufeffa?", "**", "**/**", "a/**/b", "*.*", "**.ts", "***", "[a]*",
	}
	globTests := []struct {
		pat     string
		match   []string
		nomatch []string
	}{
		{"*", []string{"a", "a.ts", ".hidden"}, []string{"a/b", "sub/deep.ts"}},
		{"**/*.ts", []string{"sub/deep.ts", "a/b/c.ts"}, []string{"deep.ts", "deep.tsx"}},
		{"?", []string{"a"}, []string{"ab", "a/b"}},
		{"a.b", []string{"a.b"}, []string{"axb"}},
		{"[a]$", []string{"[a]$"}, []string{"a", "[a]"}},
		{"a\u00a0*", []string{"a\u00a0b", "a\u00a0"}, []string{"a b", "ab"}},
		{"\ufeffa?", []string{"\ufeffab"}, []string{"\ufeffa", "ab"}},
	}
	type gmCase struct {
		pat  string
		cand string
	}
	gmList := []gmCase{}
	for _, gp := range globPatterns {
		for _, gc := range []string{"a", "a.ts", "sub/deep.ts", "deep.ts", ".hidden", "a\u00a0b", "\uFEFFa?", "a/b"} {
			gmList = append(gmList, gmCase{gp, gc})
		}
	}
	for _, gt := range globTests {
		for _, m := range gt.match {
			gmList = append(gmList, gmCase{gt.pat, m})
		}
		for _, nm := range gt.nomatch {
			gmList = append(gmList, gmCase{gt.pat, nm})
		}
	}
	globChars := []rune{'*', '*', '*', '?', '.', 'a', 'b', '/', '[', ']', '$', '+', '\\', '\n', '\r', '\u2028', '\u00a0', '😀'}
	for i := 0; i < 2300; i++ {
		np := r.Intn(10)
		pr := make([]rune, 0, np)
		for j := 0; j < np; j++ {
			pr = append(pr, globChars[r.Intn(len(globChars))])
		}
		pat := string(pr)
		cand := string(pr)
		if r.Intn(2) == 0 {
			cand = randUnicodeString(r, 10)
		}
		gmList = append(gmList, gmCase{pat, cand})
	}
	gmReqs := make([]map[string]any, len(gmList))
	for i, g := range gmList {
		gmReqs[i] = req("glob_match", map[string]any{"pattern": g.pat, "candidate": g.cand})
	}
	gmResps := pc.callBatch(gmReqs)
	for i, g := range gmList {
		re := refGlobToRegExp(g.pat)
		want := re.MatchString(g.cand)
		got := mustBool(t, gmResps[i])
		if got != want {
			t.Fatalf("glob case %d pattern=%q cand=%q: blood=%v go(jsre)=%v", i, g.pat, g.cand, got, want)
		}
	}
}

func TestPureWithKillOnCancelAndProgress(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "", nil...)
	ctx := map[string]any{"cwd": "/tmp", "has_call": true, "kill_on_cancel": false, "progress_enabled": false}
	batch := pc.callBatch([]map[string]any{
		req("with_kill_on_cancel", map[string]any{"ctx": ctx}),
		req("with_progress_reporter", map[string]any{"ctx": ctx, "enabled": true}),
		req("with_progress_reporter", map[string]any{"ctx": map[string]any{"progress_enabled": true}, "enabled": false}),
	})
	var wk struct {
		KillOnCancel bool `json:"kill_on_cancel"`
	}
	json.Unmarshal(mustResultJSON(t, batch[0]), &wk)
	if !wk.KillOnCancel {
		t.Fatal("with_kill_on_cancel did not set flag")
	}
	if !mustBool(t, batch[1]) || mustBool(t, batch[2]) {
		t.Fatal("progress reporter flag mismatch")
	}
	goCtx := runtime.WithKillOnCancel(context.Background())
	_ = goCtx
	// verify Go WithProgressReporter + ProgressReporterFrom directly
	called := false
	pctx := runtime.WithProgressReporter(context.Background(), func(progress, total float64, message string) {
		called = true
	})
	rep := runtime.ProgressReporterFrom(pctx)
	if rep == nil {
		t.Fatal("Go ProgressReporterFrom returned nil")
	}
	rep(1, 2, "m")
	if !called {
		t.Fatal("Go reporter closure was not called")
	}
}
