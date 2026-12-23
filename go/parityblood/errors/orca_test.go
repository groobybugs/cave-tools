//go:build parityblood

package errorsparity

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func writeFakeOrca(t *testing.T, dir, name string) string {
	t.Helper()
	if filepath.Separator != '/' {
		t.Skip("fake orca script requires POSIX")
	}
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\n" +
		"if [ -n \"$ORCA_TEST_CAPTURE\" ]; then\n" +
		"  printf '%s\\0' \"$@\" > \"$ORCA_TEST_CAPTURE\"\n" +
		"fi\n" +
		"exit \"${ORCA_TEST_EXIT:-0}\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake orca: %v", err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatalf("chmod fake orca: %v", err)
	}
	return path
}

func readCapturedArgv(t *testing.T, capturePath string) []string {
	t.Helper()
	data, err := os.ReadFile(capturePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read capture: %v", err)
	}
	if len(data) == 0 {
		return []string{}
	}
	parts := bytes.Split(data, []byte{0})
	if len(parts) > 0 && len(parts[len(parts)-1]) == 0 {
		parts = parts[:len(parts)-1]
	}
	argv := make([]string, len(parts))
	for i, part := range parts {
		argv[i] = string(part)
	}
	return argv
}

func probeOrcaEnv(base map[string]string, extra map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

var orcaKeys = []string{
	"CAVE_TOOLS_ORCA_NOTIFY", "CAVE_TOOLS_JOB_NOTIFY", "CAVE_TOOLS_JOB_NOTIFY_MODE",
	"CAVE_TOOLS_JOB_NOTIFY_OUTPUT", "ORCA_TERMINAL_HANDLE", "ORCA_CLI_COMMAND",
	"ORCA_TEST_CAPTURE", "ORCA_TEST_EXIT",
}

func setGoOrcaEnv(t *testing.T, values map[string]string) {
	t.Helper()
	for _, k := range orcaKeys {
		t.Setenv(k, "")
	}
	for k, v := range values {
		t.Setenv(k, v)
	}
}

func TestOrcaPureFunctions(t *testing.T) {
	// Redaction: curated secrets plus seeded random text.
	secrets := []string{
		"Authorization: Bearer supersecret123456",
		"bearer abcdefgh",
		"BEARER 12345678",
		"authorization: Basic dXNlcjpwYXNz",
		"Authorization: token abc",
		"AKIAABCDEFGHIJKLMNOP",
		"api_key=abcdef123456",
		"apikey: zzz",
		"access-key=foo",
		"secret_key=bar",
		"token = baz",
		"password: hunter2",
		"passwd=x&y=1",
		"pwd=hello;next",
		"secret=\"quoted\"",
		"-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIE\n-----END RSA PRIVATE KEY-----",
		"ghp_ABCDEFGHIJKLMNOPQRSTUVWX",
		"gho_12345678901234567890",
		"glpat-ABCDEFGHIJKLMNOPQRSTUV",
		"sk-ABCDEFGHIJKLMNOPQRSTUVWX",
		"sk-ant-ABCDEFGHIJKLMNOPQRSTUVWX",
		"npm_ABCDEFGHIJ",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signature",
		"postgres://user:secret@host/db",
		"postgresql://u:p@h",
		"mysql://u:p@h",
		"mongodb+srv://u:p@h",
		"redis://u:p@h",
		"REDIS://u:p@h",
		"key=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"token: 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb'",
		"secret=cccccccccccccccccccccccccccccccc\"",
		"credential=dddddddddddddddddddddddddddddddd",
		"auth = eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		"nothing to redact here",
		"",
	}
	r := rand.New(rand.NewSource(20260101))
	redactRand := make([]string, 0, 2200)
	for i := 0; i < 2200; i++ {
		var sb strings.Builder
		n := r.Intn(5)
		for j := 0; j < n; j++ {
			if r.Intn(2) == 0 {
				sb.WriteString(secrets[r.Intn(len(secrets))])
			} else {
				sb.WriteString(randUnicode(r, 12))
			}
			sb.WriteString(" ")
		}
		sb.WriteString(randUnicode(r, 10))
		redactRand = append(redactRand, sb.String())
	}
	allRedact := append(append([]string{}, secrets...), redactRand...)
	redactReqs := make([]probeRequest, len(allRedact))
	for i, s := range allRedact {
		redactReqs[i] = req("orca_redact_secrets", map[string]any{"input": s})
	}
	redactReplies := runProbeLines(t, redactReqs)
	for i, s := range allRedact {
		want := goOrcaRedactSecrets(s)
		got := mustStr(t, redactReplies[i])
		if got != want {
			t.Fatalf("redact %d input=%q: blood=%q go=%q", i, s, got, want)
		}
	}

	// valid_orca_terminal_handle
	handles := []string{"term_abc-123:foo.bar", "term_123", "a", "A_z:1.2-3", "", "-", "--bad", "-leading",
		"has space", "line\nbreak", "bad$handle", "é", strings.Repeat("a", 128), strings.Repeat("a", 129),
		"a/b", "a\\b", "a@b"}
	for i := 0; i < 1200; i++ {
		n := r.Intn(12)
		var sb strings.Builder
		for j := 0; j < n; j++ {
			alphabet := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.:- /$@é"
			sb.WriteByte(alphabet[r.Intn(len(alphabet))])
		}
		handles = append(handles, sb.String())
	}
	handleReqs := make([]probeRequest, len(handles))
	for i, h := range handles {
		handleReqs[i] = req("valid_orca_terminal_handle", map[string]any{"handle": h})
	}
	handleReplies := runProbeLines(t, handleReqs)
	for i, h := range handles {
		want := goValidOrcaTerminalHandle(h)
		got := mustBool(t, handleReplies[i])
		if got != want {
			t.Fatalf("handle %q: blood=%v go=%v", h, got, want)
		}
	}

	// allowlisted_orca_command
	commands := []string{
		"orca-ide", "/usr/bin/orca-ide", " /usr/bin/ORCA-DEV.EXE ", "orca", "orca.cmd",
		"orca.exe.cmd", "orca-ide.exe", "ORCA-IDE.CMD", "sh", "curl", "", "   ",
		"/tmp/dir/orca-ide/", "./orca-ide", "foo/orca-ide.bat", "C:\\bin\\orca-ide.exe",
		"/usr/bin/orca-ide.exe.exe", "orca_ide", "orca-dev", "/bin/sh/orca", "ice",
	}
	for i := 0; i < 1200; i++ {
		names := []string{"orca-ide", "orca-dev", "orca", "sh", "curl", "orca-ide.exe", "orca-ide.cmd", "orca.exe"}
		dirs := []string{"", "/usr/bin/", "/tmp/x/", "./", "a/b/"}
		pad := []string{"", " ", "\t", "\n", "\u00a0"}
		commands = append(commands, pad[r.Intn(len(pad))]+dirs[r.Intn(len(dirs))]+names[r.Intn(len(names))]+pad[r.Intn(len(pad))])
	}
	cmdReqs := make([]probeRequest, len(commands))
	for i, c := range commands {
		cmdReqs[i] = req("allowlisted_orca_command", map[string]any{"raw": c})
	}
	cmdReplies := runProbeLines(t, cmdReqs)
	for i, c := range commands {
		want := goAllowlistedOrcaCommand(c)
		got := mustStr(t, cmdReplies[i])
		if got != want {
			t.Fatalf("command %q: blood=%q go=%q", c, got, want)
		}
	}

	// orca_job_succeeded
	type exitSig struct {
		code *int64
		sig  *string
	}
	esCases := []exitSig{
		{nil, nil}, {ptrI64(0), nil}, {ptrI64(1), nil}, {ptrI64(-1), nil},
		{ptrI64(0), ptrStr("")}, {ptrI64(0), ptrStr("SIGKILL")}, {nil, ptrStr("SIGTERM")},
		{ptrI64(255), ptrStr("")},
	}
	esReqs := make([]probeRequest, len(esCases))
	for i, c := range esCases {
		args := map[string]any{"exit_code": nil, "signal": nil}
		if c.code != nil {
			args["exit_code"] = *c.code
		}
		if c.sig != nil {
			args["signal"] = *c.sig
		}
		esReqs[i] = req("orca_job_succeeded", args)
	}
	esReplies := runProbeLines(t, esReqs)
	for i, c := range esCases {
		want := goOrcaJobSucceeded(c.code, c.sig)
		got := mustBool(t, esReplies[i])
		if got != want {
			t.Fatalf("job_succeeded %d: blood=%v go=%v", i, got, want)
		}
	}

	// orca_truncation_hint
	hintIDs := []string{"", "job-1", "%s", "a%s", "é😀"}
	for i := 0; i < 100; i++ {
		hintIDs = append(hintIDs, randUnicode(r, 20))
	}
	hintReqs := make([]probeRequest, len(hintIDs))
	for i, id := range hintIDs {
		hintReqs[i] = req("orca_truncation_hint", map[string]any{"job_id": id})
	}
	hintReplies := runProbeLines(t, hintReqs)
	for i, id := range hintIDs {
		want := goOrcaTruncationHint(id)
		got := mustStr(t, hintReplies[i])
		if got != want {
			t.Fatalf("hint %q: blood=%q go=%q", id, got, want)
		}
	}
}

func TestOrcaStripHeaderAndTruncate(t *testing.T) {
	lineCases := [][]string{
		{},
		{"body"},
		{"# cave-job j", "# command: x", "# started: now", "", "body1", "body2"},
		{"# cave-job j", "# command: x", "# started: now", "body1"},
		{"# cave-job j", "# started: now", "", "", "body"},
		{"# cave-job j", "# command: x", "body"},
		{"# cave-job j", "body"},
		{"# cave-job j"},
		{"# cave-job j", "# started: now", "   ", "body"},
		{"# cave-job j", "# started: now", "\u00a0\t", "body"},
		{"body", "# cave-job j", "# started: now", ""},
		{"# cave-job ", "# started: now", "", "x"},
	}
	r := rand.Rand{}
	_ = r
	rng := rand.New(rand.NewSource(20260102))
	linePool := []string{"# cave-job j", "# command: x", "# started: now", "", " ", "\u00a0", "body", "é😀", "# other"}
	for i := 0; i < 1500; i++ {
		n := rng.Intn(8)
		lines := make([]string, n)
		for j := range lines {
			lines[j] = linePool[rng.Intn(len(linePool))] + randUnicode(rng, 3)
		}
		lineCases = append(lineCases, lines)
	}
	lineReqs := make([]probeRequest, len(lineCases))
	for i, lines := range lineCases {
		lineReqs[i] = req("strip_job_log_header", map[string]any{"lines": lines})
	}
	lineReplies := runProbeLines(t, lineReqs)
	for i, lines := range lineCases {
		want := goStripJobLogHeader(lines)
		got := mustResult[[]string](t, lineReplies[i])
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("strip header %d %#v: blood=%#v go=%#v", i, lines, got, want)
		}
	}

	// truncate_orca_runes
	type truncCase struct {
		text string
		max  int
	}
	truncs := []truncCase{{"", 0}, {"", 5}, {"abc", 0}, {"abc", 2}, {"abc", 5}, {"a😀b", 0}, {"a😀b", 1}, {"a😀b", 2}, {"a😀b", 3}, {"éüñ", 2}}
	for i := 0; i < 1500; i++ {
		truncs = append(truncs, truncCase{randUnicode(rng, 20), rng.Intn(12)})
	}
	trReqs := make([]probeRequest, len(truncs))
	for i, c := range truncs {
		trReqs[i] = req("truncate_orca_runes", map[string]any{"text": c.text, "max_chars": c.max})
	}
	trReplies := runProbeLines(t, trReqs)
	for i, c := range truncs {
		wantText, wantCut := goTruncateOrcaRunes(c.text, c.max)
		var got struct {
			Text string `json:"text"`
			Cut  bool   `json:"cut"`
		}
		if err := json.Unmarshal(trReplies[i].Result, &got); err != nil {
			t.Fatalf("decode truncate: %v", err)
		}
		if got.Text != wantText || got.Cut != wantCut {
			t.Fatalf("truncate %q max=%d: blood=(%q,%v) go=(%q,%v)", c.text, c.max, got.Text, got.Cut, wantText, wantCut)
		}
	}
}

func TestOrcaScrubAndTail(t *testing.T) {
	dir := isolateEnv(t)
	dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
	extra := map[string]string{"CAVE_TOOLS_DATA_DIR": dataDir}
	logPath := filepath.Join(dir, "jobs", "job.log")
	textCases := []string{
		"", "plain", "see " + logPath + " now", "data " + dataDir + " here",
		"both " + logPath + " and " + dataDir, "  " + logPath + "  ", "a" + logPath + logPath + "b",
	}
	rng := rand.New(rand.NewSource(20260103))
	for i := 0; i < 800; i++ {
		textCases = append(textCases, randUnicode(rng, 8)+logPath+randUnicode(rng, 5)+dataDir+randUnicode(rng, 4))
	}
	scrubReqs := make([]probeRequest, len(textCases))
	for i, s := range textCases {
		scrubReqs[i] = req("scrub_orca_paths", map[string]any{"text": s, "log_path": "  " + logPath + "  "})
	}
	scrubReplies := runProbeLinesEnv(t, scrubReqs, extra)
	for i, s := range textCases {
		want := goScrubOrcaPaths(s, "  "+logPath+"  ")
		got := mustStr(t, scrubReplies[i])
		if got != want {
			t.Fatalf("scrub %d: blood=%q go=%q", i, got, want)
		}
	}

	// read_orca_tail
	dir2 := t.TempDir()
	realLog := filepath.Join(dir2, "real.log")
	if err := os.WriteFile(realLog, []byte("secret-from-target\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkLog := filepath.Join(dir2, "link.log")
	if err := os.Symlink(realLog, symlinkLog); err != nil {
		t.Fatal(err)
	}
	emptyLog := filepath.Join(dir2, "empty.log")
	os.WriteFile(emptyLog, nil, 0o600)
	dirLog := filepath.Join(dir2, "logdir")
	os.Mkdir(dirLog, 0o700)
	missing := filepath.Join(dir2, "missing.log")
	crlf := filepath.Join(dir2, "crlf.log")
	os.WriteFile(crlf, []byte("hello\r\nworld\r\n\r\n"), 0o600)
	headerLog := filepath.Join(dir2, "header.log")
	os.WriteFile(headerLog, []byte("# cave-job j1\n# command: printf x\n# started: 2026-01-01T00:00:00.000Z\n\nout line\nAuthorization: Bearer supersecret123456\nleak "+logPath+" and "+dataDir+"\n"), 0o600)
	headerNoStart := filepath.Join(dir2, "header-nostart.log")
	os.WriteFile(headerNoStart, []byte("# cave-job j1\n# command: printf x\nbody\n"), 0o600)
	invalid := filepath.Join(dir2, "invalid.log")
	os.WriteFile(invalid, []byte{0xff, 0xff, 'a', '\n'}, 0o600)
	blankLog := filepath.Join(dir2, "blank.log")
	os.WriteFile(blankLog, []byte("   \n\n\t\n"), 0o600)
	var manyLines strings.Builder
	for i := 1; i <= 25; i++ {
		manyLines.WriteString("line-")
		if i < 10 {
			manyLines.WriteString("0")
		}
		manyLines.WriteString(
			func() string {
				b, _ := json.Marshal(i)
				return string(b)
			}(),
		)
		manyLines.WriteString("-" + strings.Repeat("a", 300) + "\n")
	}
	manyLog := filepath.Join(dir2, "many.log")
	os.WriteFile(manyLog, []byte(manyLines.String()), 0o600)
	longLine := filepath.Join(dir2, "longline.log")
	os.WriteFile(longLine, []byte(strings.Repeat("é", 300)+"\n"), 0o600)
	bigLog := filepath.Join(dir2, "big.log")
	os.WriteFile(bigLog, []byte(strings.Repeat("z", 20000)+"\n"), 0o600)
	tailCases := []string{missing, symlinkLog, dirLog, emptyLog, crlf, headerLog, headerNoStart, invalid, blankLog, manyLog, longLine, bigLog}
	reqs := make([]probeRequest, len(tailCases))
	for i, p := range tailCases {
		reqs[i] = req("read_orca_tail", map[string]any{"log_path": p})
	}
	replies := runProbeLinesEnv(t, reqs, extra)
	type tailResult struct {
		Tail      string `json:"tail"`
		Truncated bool   `json:"truncated"`
	}
	for i, p := range tailCases {
		wantText, wantCut := goReadOrcaTail(p)
		var got tailResult
		if err := json.Unmarshal(replies[i].Result, &got); err != nil {
			t.Fatalf("decode tail: %v", err)
		}
		if got.Tail != wantText || got.Truncated != wantCut {
			t.Fatalf("read_orca_tail %q: blood=(%d,%v) go=(%d,%v)\nblood=%q\ngo=%q", p, len(got.Tail), got.Truncated, len(wantText), wantCut, got.Tail, wantText)
		}
	}
}

func TestOrcaEnvModes(t *testing.T) {
	dir := isolateEnv(t)
	dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
	extra := map[string]string{"CAVE_TOOLS_DATA_DIR": dataDir}

	notifyVals := []string{"", "1", "true", "TRUE", " on ", "yes", "Yes", "0", "false", "off", "no", "yesplease", "\u00a0true\u00a0", "\u0085true\u0085"}
	for _, v := range notifyVals {
		t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", v)
		probeEnv := probeOrcaEnv(extra, map[string]string{"CAVE_TOOLS_ORCA_NOTIFY": v})
		got := mustBool(t, runProbeEnv(t, "orca_notify_enabled", nil, probeEnv))
		want := goOrcaNotifyEnabled()
		if got != want {
			t.Fatalf("orcaNotifyEnabled(%q): blood=%v go=%v", v, got, want)
		}
	}

	outVals := []string{"", "off", " OFF ", "failures", " Failures ", "all", "weird", "\u0085off\u0085"}
	for _, v := range outVals {
		t.Setenv("CAVE_TOOLS_JOB_NOTIFY_OUTPUT", v)
		probeEnv := probeOrcaEnv(extra, map[string]string{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": v})
		got := mustStr(t, runProbeEnv(t, "orca_output_mode", nil, probeEnv))
		want := goOrcaOutputMode()
		if got != want {
			t.Fatalf("orcaOutputMode(%q): blood=%q go=%q", v, got, want)
		}
	}

	// build body across modes, exit/signal and a few logs
	logPath := filepath.Join(dir, "job.log")
	os.WriteFile(logPath, []byte("line one\nline two\n"), 0o600)
	bigLog := filepath.Join(dir, "big.log")
	os.WriteFile(bigLog, []byte(strings.Repeat("abcd", 6000)+"\n"), 0o600)
	exits := []*int64{nil, ptrI64(0), ptrI64(7), ptrI64(-1)}
	signals := []*string{nil, ptrStr(""), ptrStr("SIGKILL")}
	for _, mode := range []string{"all", "off", "failures"} {
		t.Setenv("CAVE_TOOLS_JOB_NOTIFY_OUTPUT", mode)
		probeEnv := probeOrcaEnv(extra, map[string]string{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": mode})
		reqs := []probeRequest{}
		type bc struct {
			job  string
			log  string
			code *int64
			sig  *string
		}
		var cases []bc
		for _, code := range exits {
			for _, sig := range signals {
				for _, lp := range []string{logPath, bigLog, filepath.Join(dir, "missing.log")} {
					cases = append(cases, bc{"job-x", lp, code, sig})
				}
			}
		}
		for _, c := range cases {
			args := map[string]any{"job_id": c.job, "log_path": c.log, "exit_code": nil, "signal": nil}
			if c.code != nil {
				args["exit_code"] = *c.code
			}
			if c.sig != nil {
				args["signal"] = *c.sig
			}
			reqs = append(reqs, req("build_orca_notification_body", args))
		}
		replies := runProbeLinesEnv(t, reqs, probeEnv)
		for i, c := range cases {
			want := goBuildOrcaNotificationBody(c.job, c.log, c.code, c.sig)
			got := mustStr(t, replies[i])
			if got != want {
				t.Fatalf("body mode=%q code=%v sig=%v log=%q: blood=%q go=%q", mode, c.code, c.sig, c.log, got, want)
			}
		}
	}
}

func TestOrcaNotifyDelivery(t *testing.T) {
	dir := isolateEnv(t)
	dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
	fake := writeFakeOrca(t, dir, "orca-ide")
	logPath := filepath.Join(dir, "job.log")
	os.WriteFile(logPath, []byte("hello line\r\nAuthorization: Bearer supersecret123456\r\nleak "+logPath+" and "+dataDir+"\n\n"), 0o600)

	type scenario struct {
		name    string
		env     map[string]string
		jobID   string
		logPath string
		code    *int64
		sig     *string
		expect  []string
	}
	scenarios := []scenario{
		{
			name: "delivers redacted tail", jobID: "job-1", logPath: logPath, code: ptrI64(7),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "  TrUe ", "ORCA_CLI_COMMAND": fake,
				"ORCA_TERMINAL_HANDLE": "  term_abc-123:foo.bar  ",
			},
			expect: []string{"orchestration", "send", "--to", "term_abc-123:foo.bar", "--subject", "cave job done", "--body",
				"cave job job-1 exited with exit code 7\nhello line\nAuthorization: Bearer [REDACTED:Bearer token]\nleak [REDACTED:path] and [REDACTED:path]"},
		},
		{
			name: "output off header only", jobID: "job-out", logPath: logPath, code: ptrI64(3),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "CAVE_TOOLS_JOB_NOTIFY_OUTPUT": " OFF ",
				"ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "term_out",
			},
			expect: []string{"orchestration", "send", "--to", "term_out", "--subject", "cave job done", "--body", "cave job job-out exited with exit code 3"},
		},
		{
			name: "output failures success header only", jobID: "job-ok", logPath: logPath, code: ptrI64(0),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "failures",
				"ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "term_out",
			},
			expect: []string{"orchestration", "send", "--to", "term_out", "--subject", "cave job done", "--body", "cave job job-ok exited with exit code 0"},
		},
		{
			name: "output failures error includes tail", jobID: "job-bad", logPath: logPath, code: ptrI64(5),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "failures",
				"ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "term_out",
			},
			expect: []string{"orchestration", "send", "--to", "term_out", "--subject", "cave job done", "--body",
				"cave job job-bad exited with exit code 5\nhello line\nAuthorization: Bearer [REDACTED:Bearer token]\nleak [REDACTED:path] and [REDACTED:path]"},
		},
		{
			name: "failures mode suppresses exit 0", jobID: "job-zero", logPath: logPath, code: ptrI64(0),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "CAVE_TOOLS_JOB_NOTIFY_MODE": " Failures ",
				"ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "term_fail",
			},
			expect: nil,
		},
		{
			name: "failures mode sends exit 7", jobID: "job-seven", logPath: logPath, code: ptrI64(7),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "CAVE_TOOLS_JOB_NOTIFY_MODE": " Failures ",
				"ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "term_fail",
			},
			expect: []string{"orchestration", "send", "--to", "term_fail", "--subject", "cave job done", "--body",
				"cave job job-seven exited with exit code 7\nhello line\nAuthorization: Bearer [REDACTED:Bearer token]\nleak [REDACTED:path] and [REDACTED:path]"},
		},
		{
			name: "disabled default", jobID: "job-disabled", logPath: logPath, code: ptrI64(7),
			env:    map[string]string{"ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "term_test"},
			expect: nil,
		},
		{
			name: "disabled zero", jobID: "job-disabled", logPath: logPath, code: ptrI64(7),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "0", "ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "term_test",
			},
			expect: nil,
		},
		{
			name: "notify off", jobID: "job-off", logPath: logPath, code: ptrI64(2),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "CAVE_TOOLS_JOB_NOTIFY": "  OfF ",
				"ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "term_test",
			},
			expect: nil,
		},
		{
			name: "invalid handles", jobID: "job-sec", logPath: logPath, code: ptrI64(1),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "--bad",
			},
			expect: nil,
		},
		{
			name: "reject sh", jobID: "job-sec", logPath: logPath, code: ptrI64(1),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "ORCA_CLI_COMMAND": writeFakeOrca(t, dir, "sh"),
				"ORCA_TERMINAL_HANDLE": "term_good",
			},
			expect: nil,
		},
		{
			name: "reject curl", jobID: "job-sec", logPath: logPath, code: ptrI64(1),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "ORCA_CLI_COMMAND": writeFakeOrca(t, dir, "curl"),
				"ORCA_TERMINAL_HANDLE": "term_good",
			},
			expect: nil,
		},
		{
			name: "uppercase exe accepted", jobID: "job-sec", logPath: logPath, code: ptrI64(1),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "ORCA_CLI_COMMAND": writeFakeOrca(t, dir, "ORCA-IDE.EXE"),
				"ORCA_TERMINAL_HANDLE": "term_good",
			},
			expect: []string{"orchestration", "send", "--to", "term_good", "--subject", "cave job done", "--body",
				"cave job job-sec exited with exit code 1\nhello line\nAuthorization: Bearer [REDACTED:Bearer token]\nleak [REDACTED:path] and [REDACTED:path]"},
		},
		{
			name: "fail open on nonzero fake", jobID: "job-failopen", logPath: logPath, code: ptrI64(4),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "ORCA_TEST_EXIT": "9",
				"ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "term_failopen",
			},
			expect: []string{"orchestration", "send", "--to", "term_failopen", "--subject", "cave job done", "--body",
				"cave job job-failopen exited with exit code 4\nhello line\nAuthorization: Bearer [REDACTED:Bearer token]\nleak [REDACTED:path] and [REDACTED:path]"},
		},
		{
			name: "missing signal empty", jobID: "job-sig", logPath: logPath, code: nil, sig: ptrStr("SIGKILL"),
			env: map[string]string{
				"CAVE_TOOLS_ORCA_NOTIFY": "1", "ORCA_CLI_COMMAND": fake, "ORCA_TERMINAL_HANDLE": "term_sig",
			},
			expect: []string{"orchestration", "send", "--to", "term_sig", "--subject", "cave job done", "--body",
				"cave job job-sig exited with exit code null (signal SIGKILL)\nhello line\nAuthorization: Bearer [REDACTED:Bearer token]\nleak [REDACTED:path] and [REDACTED:path]"},
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			goCapture := filepath.Join(t.TempDir(), "go-capture.bin")
			bloodCapture := filepath.Join(t.TempDir(), "blood-capture.bin")
			base := probeOrcaEnv(map[string]string{"CAVE_TOOLS_DATA_DIR": dataDir}, sc.env)
			base["ORCA_TEST_CAPTURE"] = goCapture
			setGoOrcaEnv(t, base)
			goNotifyOrcaJobDone(sc.jobID, sc.logPath, sc.code, sc.sig)
			gotGo := readCapturedArgv(t, goCapture)

			bloodEnv := probeOrcaEnv(map[string]string{"CAVE_TOOLS_DATA_DIR": dataDir}, sc.env)
			bloodEnv["ORCA_TEST_CAPTURE"] = bloodCapture
			args := map[string]any{"job_id": sc.jobID, "log_path": sc.logPath, "exit_code": nil, "signal": nil}
			if sc.code != nil {
				args["exit_code"] = *sc.code
			}
			if sc.sig != nil {
				args["signal"] = *sc.sig
			}
			_ = mustBool(t, runProbeEnv(t, "notify_orca_job_done", args, bloodEnv))
			gotBlood := readCapturedArgv(t, bloodCapture)
			if !reflect.DeepEqual(gotGo, sc.expect) {
				t.Fatalf("go notify argv = %#v, want %#v", gotGo, sc.expect)
			}
			if !reflect.DeepEqual(gotBlood, gotGo) {
				t.Fatalf("blood notify argv = %#v, go = %#v", gotBlood, gotGo)
			}
		})
	}
}

func TestOrcaNotifyTimeoutFailOpen(t *testing.T) {
	dir := isolateEnv(t)
	dataDir := os.Getenv("CAVE_TOOLS_DATA_DIR")
	script := filepath.Join(dir, "orca-ide")
	body := "#!/bin/sh\nprintf 'started' > \"$ORCA_TEST_CAPTURE\"\nexec sleep 20\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"CAVE_TOOLS_DATA_DIR":    dataDir,
		"CAVE_TOOLS_ORCA_NOTIFY": "1",
		"ORCA_CLI_COMMAND":       script,
		"ORCA_TERMINAL_HANDLE":   "term_timeout",
		"ORCA_TEST_CAPTURE":      filepath.Join(dir, "capture"),
	}
	t.Setenv("CAVE_TOOLS_DATA_DIR", dataDir)
	t.Setenv("CAVE_TOOLS_ORCA_NOTIFY", "1")
	t.Setenv("ORCA_CLI_COMMAND", script)
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_timeout")
	t.Setenv("ORCA_TEST_CAPTURE", filepath.Join(dir, "capture-go"))

	goStart := time.Now()
	goNotifyOrcaJobDone("job-timeout", filepath.Join(dir, "missing.log"), ptrI64(1), nil)
	goElapsed := time.Since(goStart)
	if goElapsed > 12*time.Second {
		t.Fatalf("go notify did not time out promptly: %v", goElapsed)
	}

	bloodStart := time.Now()
	_ = mustBool(t, runProbeEnv(t, "notify_orca_job_done", map[string]any{"job_id": "job-timeout", "log_path": filepath.Join(dir, "missing.log"), "exit_code": 1}, env))
	bloodElapsed := time.Since(bloodStart)
	if bloodElapsed > 12*time.Second {
		t.Fatalf("blood notify did not time out promptly: %v", bloodElapsed)
	}
	if _, err := os.Stat(filepath.Join(dir, "capture")); err != nil {
		t.Fatalf("blood fake orca did not start: %v", err)
	}
}
