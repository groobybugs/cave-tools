//go:build parityblood

package perfparity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/jsre"
)

var (
	clicpuProbeOnce sync.Once
	clicpuProbeBin  string
	clicpuProbeErr  error
	clicpuBloodTool = findBloodTool()
	clicpuBuildEnv  = os.Environ()
)

func ensureClicpuProbe(t *testing.T) string {
	t.Helper()
	clicpuProbeOnce.Do(func() {
		pkgDir := filepath.Join(buildRoot, "pkg")
		srcPath := filepath.Join(repoRoot, "blood", "cave", "probes", "clicpu.blood")
		src, err := os.ReadFile(srcPath)
		if err != nil {
			clicpuProbeErr = fmt.Errorf("read %s: %w", srcPath, err)
			return
		}
		if err := os.MkdirAll(filepath.Join(pkgDir, "probes"), 0o755); err != nil {
			clicpuProbeErr = fmt.Errorf("mkdir probes: %w", err)
			return
		}
		if err := os.WriteFile(filepath.Join(pkgDir, "probes", "clicpu.blood"), src, 0o644); err != nil {
			clicpuProbeErr = fmt.Errorf("write clicpu probe: %w", err)
			return
		}
		bin := filepath.Join(buildRoot, "clicpu-probe-bin")
		args := []string{"build", "probes/clicpu.blood", "-o", bin}
		args = append(args, buildFlags...)
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, clicpuBloodTool, args...)
		cmd.Dir = pkgDir
		cmd.Env = clicpuBuildEnv
		out, buildErr := cmd.CombinedOutput()
		if buildErr != nil {
			clicpuProbeErr = fmt.Errorf("blood build probes/clicpu.blood failed: %w\n%s", buildErr, out)
			return
		}
		clicpuProbeBin = bin
	})
	if clicpuProbeErr != nil {
		t.Fatal(clicpuProbeErr)
	}
	return clicpuProbeBin
}

func clicpuProbeRun(t *testing.T, bin string, reqs []map[string]any) []probeReply {
	t.Helper()
	out := make([]probeReply, 0, len(reqs))
	const chunk = 750
	for start := 0; start < len(reqs); start += chunk {
		end := start + chunk
		if end > len(reqs) {
			end = len(reqs)
		}
		var in bytes.Buffer
		enc := json.NewEncoder(&in)
		enc.SetEscapeHTML(false)
		for _, r := range reqs[start:end] {
			if err := enc.Encode(r); err != nil {
				t.Fatalf("encode request: %v", err)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		cmd := exec.CommandContext(ctx, bin)
		cmd.Env = probeEnv
		cmd.Stdin = bytes.NewReader(in.Bytes())
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		cancel()
		if runErr != nil {
			t.Fatalf("clicpu probe failed: %v\n%s", runErr, stderr.String())
		}
		lines := bytes.Split(stdout.Bytes(), []byte("\n"))
		for _, line := range lines {
			if len(line) == 0 {
				continue
			}
			var pr probeReply
			if err := json.Unmarshal(line, &pr); err != nil {
				t.Fatalf("decode clicpu reply %s: %v", string(line), err)
			}
			if !pr.OK {
				t.Fatalf("clicpu request failed: %s", pr.Error)
			}
			out = append(out, pr)
		}
	}
	if len(out) != len(reqs) {
		t.Fatalf("clicpu probe replied %d times, want %d", len(out), len(reqs))
	}
	return out
}

func clicpuReq(fn, s1, s2 string) map[string]any {
	req := map[string]any{"f": fn}
	if s1 != "" {
		req["s1"] = s1
	}
	if s2 != "" {
		req["s2"] = s2
	}
	return req
}

func clicpuRandomString(rng *rand.Rand, alphabet []string, maxParts int) string {
	n := rng.Intn(maxParts + 1)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(alphabet[rng.Intn(len(alphabet))])
	}
	return b.String()
}

type orcaRuleRef struct {
	re   interface{ ReplaceAllString(string, string) string }
	repl string
}

var orcaRulesRef = []orcaRuleRef{
	{jsre.MustCompile(`(bearer\s+)([a-zA-Z0-9\-_.]{8,})`, "gi"), "${1}[REDACTED:Bearer token]"},
	{jsre.MustCompile(`(authorization:\s*(?:basic|bearer|token)\s+)([^\s\r\n\[]+)`, "gi"), "${1}[REDACTED:Authorization header]"},
	{jsre.MustCompile(`(AKIA[0-9A-Z]{16})`, "g"), "[REDACTED:AWS key]"},
	{jsre.MustCompile(`((?:api[_-]?key|apikey|access[_-]?key|secret[_-]?key|token|password|passwd|pwd|secret)\s*[=:]\s*)([^\s\r\n,;&"'\[]+)`, "gi"), "${1}[REDACTED:API key param]"},
	{jsre.MustCompile(`(-----BEGIN\s+(?:RSA\s+)?PRIVATE\s+KEY-----)([\s\S]*?)(-----END\s+(?:RSA\s+)?PRIVATE\s+KEY-----)`, "g"), "${1}[REDACTED:Private key block]${3}"},
	{jsre.MustCompile(`(gh[pousr]_[a-zA-Z0-9]{20,})`, "g"), "[REDACTED:GitHub token]"},
	{jsre.MustCompile(`(glpat-[A-Za-z0-9_\-]{20,})`, "g"), "[REDACTED:GitLab PAT]"},
	{jsre.MustCompile(`(sk-[A-Za-z0-9]{20,})`, "g"), "[REDACTED:OpenAI key]"},
	{jsre.MustCompile(`(sk-ant-[A-Za-z0-9_\-]{20,})`, "g"), "[REDACTED:Anthropic key]"},
	{jsre.MustCompile(`(npm_[A-Za-z0-9]{10,})`, "g"), "[REDACTED:npm token]"},
	{jsre.MustCompile(`(eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]*)`, "g"), "[REDACTED:JWT]"},
	{jsre.MustCompile(`((?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|rediss?):\/\/[^\s]*:)([^\s]+)(@)`, "g"), "${1}[REDACTED:Database URL]${3}"},
	{jsre.MustCompile(`((?:key|token|secret|password|credential|auth)\s*[=:]\s*['"]?)([a-zA-Z0-9+/=\-_]{32,})(['"]?)`, "gi"), "${1}[REDACTED:Generic long secret]${3}"},
}

func orcaRedactRef(s string) string {
	for _, rule := range orcaRulesRef {
		s = rule.re.ReplaceAllString(s, rule.repl)
	}
	return s
}

func randomSecretPieces() []string {
	return []string{
		"Authorization: Bearer ", "bearer abcdefgh12345678", "bearer abcdefg",
		"authorization: Basic dXNlcjpwYXNz", "authorization:\u00a0Bearer abcdefgh",
		"api_key=", "api-key: ", "apikey=", "access-key=", "access_key=",
		"secret_key=", "secret-key: ", "token=", "password = ", "passwd=", "pwd:", "secret=",
		"AKIAABCDEFGHIJKLMNOP", "AKIAIOSFODNN7EXAMPLE",
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789", "gho_abcdefghijklmnopqrst",
		"glpat-abcdefghijklmnopqrst", "sk-abcdefghijklmnopqrstuvwxyz12345",
		"sk-ant-abcdefghijklmnopqrstuvwxyz12345", "npm_abcdefghijklmnop",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghij",
		"postgres://user:s3cr3tp4ss@host:5432/db", "mysql://u:p@host/db",
		"mongodb+srv://u:pw1@c.example.net/db", "redis://:pw@cache:6379",
		"rediss://u:pw2@cache:6380",
		"-----BEGIN PRIVATE KEY-----\nMIIEow\n-----END PRIVATE KEY-----",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----",
		"key=" + strings.Repeat("a", 32), "token='" + strings.Repeat("b", 33) + "'",
		"credential:", "auth=\"", "\"", "'", "=", ":", " ", "\n", "\t", "\u00a0", "\ufeff",
		"\u017f", "\u212a", "café", "日本語", "😀", "[REDACTED:Bearer token]",
	}
}

func TestClicpuSeededShortcutParity(t *testing.T) {
	bin := ensureClicpuProbe(t)
	rng := rand.New(rand.NewSource(0x51C9C10F))
	const randomCount = 2000

	// Compression redaction: every rule and the literal prefilter.
	secretPieces := randomSecretPieces()
	secretInputs := []string{"", "nothing secret here", "bearer abcdefgh", "café 😀 token=abcdefghijklmnopqrstuvwxyz0123456789"}
	for i := 0; i < randomCount; i++ {
		n := rng.Intn(7)
		var b strings.Builder
		for j := 0; j < n; j++ {
			b.WriteString(secretPieces[rng.Intn(len(secretPieces))])
		}
		secretInputs = append(secretInputs, b.String())
	}
	reqs := make([]map[string]any, len(secretInputs))
	labels := make([]string, len(secretInputs))
	wants := make([]any, len(secretInputs))
	for i, in := range secretInputs {
		reqs[i] = clicpuReq("redact_secrets", in, "")
		labels[i] = shortLabel("redact_secrets", in)
		wants[i] = compression.RedactSecrets(in)
	}
	compareProbeValues(t, labels, clicpuProbeRun(t, bin, reqs), wants)

	// Classification: cheap prechecks must never hide a matching pattern.
	classifyFixed := []string{
		"", "   ", "auth login", "auth   logout", "AUTH\tstatus", "gh auth login", "gh auth",
		"npm login", "pnpm login", "yarn login", "ssh host", "scp a b", "rsync x",
		"docker exec sh", "kubectl exec pod -- sh", "vim file", "nano x", "less x", "more x",
		"man ls", "git commit -m x", "npm run dev", "pnpm dev", "pnpm run dev", "yarn dev",
		"cargo watch", "next dev", "vite", "vitepress dev", "astro dev", "nuxt dev", "webpack serve",
		"curl https://x", "wget https://x", "gh api repos/x", "glab api x", "jq .", "yq .",
		"cat x", "head x", "tail x", "docker inspect x", "kubectl get pods", "terraform show",
		"aws s3 ls --output json", "aws s3 ls --output=json", "  \u00a0ssh\u00a0host  ",
		"\ufeffpnpm\u3000dev", "vi\u00a0m file", "ſsh host", "café auth login",
		"authé login", "git\tcommit", "npm  run  dev", "aws s3 --output=json", "aws s3 --output json",
	}
	classifyInputs := append([]string{}, classifyFixed...)
	prefixes := []string{"auth", "gh", "npm", "pnpm", "yarn", "ssh", "scp", "rsync", "docker", "kubectl",
		"vim", "nano", "less", "more", "man", "git", "cargo", "next", "vite", "vitepress", "astro", "nuxt",
		"webpack", "curl", "wget", "glab", "jq", "yq", "cat", "head", "tail", "terraform", "aws", "unknown"}
	actions := []string{"login", "logout", "status", "auth", "exec", "commit", "run", "dev", "watch", "serve",
		"api", "inspect", "get", "show", "--output", "json", "x", ""}
	seps := []string{"", " ", "  ", "\t", "\n", "\u00a0", "\u3000", ":", "-", "/"}
	cases := []string{"", " ", "\t", "x", "a=b", "A:1", "é", "😀"}
	for i := 0; i < randomCount; i++ {
		var b strings.Builder
		if rng.Intn(4) == 0 {
			b.WriteString(seps[rng.Intn(len(seps))])
		}
		b.WriteString(prefixes[rng.Intn(len(prefixes))])
		b.WriteString(seps[rng.Intn(len(seps))])
		if rng.Intn(5) != 0 {
			b.WriteString(actions[rng.Intn(len(actions))])
		}
		if rng.Intn(3) == 0 {
			b.WriteString(seps[rng.Intn(len(seps))])
			b.WriteString(actions[rng.Intn(len(actions))])
		}
		if rng.Intn(4) == 0 {
			b.WriteString(cases[rng.Intn(len(cases))])
		}
		classifyInputs = append(classifyInputs, b.String())
	}
	for i := 0; i < 500; i++ {
		alphabet := []string{"a", "u", "t", "h", "g", "n", "p", "m", "s", "c", "d", "e", "k", "r", "v", "w",
			" ", "\t", "\n", "\u00a0", "\u3000", "é", "😀", "ſ", "K", "A", "G", "Z", "-", "/", "="}
		classifyInputs = append(classifyInputs, clicpuRandomString(rng, alphabet, 18))
	}
	reqs = make([]map[string]any, len(classifyInputs))
	labels = make([]string, len(classifyInputs))
	wants = make([]any, len(classifyInputs))
	for i, in := range classifyInputs {
		reqs[i] = clicpuReq("classify_command", in, "")
		labels[i] = shortLabel("classify_command", in)
		wants[i] = string(compression.ClassifyCommand(in))
	}
	compareProbeValues(t, labels, clicpuProbeRun(t, bin, reqs), wants)

	// StatsRegex shortcuts: direct hand-written matchers and prechecks.
	digitsRE := jsre.MustCompile(`\d+`, "g")
	letterRE := jsre.MustCompile(`[a-zA-Z]`, "")
	runMarkerRE := jsre.MustCompile(`^\[\.\.\. \d+ similar lines omitted`, "")
	taskIDRE := jsre.MustCompile(`(?:^|_)TASK_ID$`, "")
	unknownRE := jsre.MustCompile(`(?:SUBAGENT|^CLAUDE_CODE_)`, "")
	envPrefixRE := jsre.MustCompile(`^(?:[A-Za-z_][A-Za-z0-9_]*\s*=\s*(?:'[^']*'|"[^"]*"|\S*)\s+)`, "")
	driveRE := jsre.MustCompile(`^[A-Za-z]:[\\/]`, "")
	envNameRE := jsre.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`, "")
	betweenTagsRE := jsre.MustCompile(`>\s+<`, "g")
	spaceRunRE := jsre.MustCompile(`\s{2,}`, "g")
	statsAlphabet := []string{
		"a", "b", "Z", "0", "9", "7", "_", "=", ":", "-", ".", "/", "\\", " ", "\t", "\n", "\v", "\f", "\r",
		">", "<", "[", "]", "...", "\x1b[31m", "\x1b[0m", "\u009b31m", "\u00a0", "\u3000", "\ufeff", "é", "😀",
		"TASK_ID", "_TASK_ID", "SUBAGENT", "CLAUDE_CODE_", "TASK_ID$", "A=", "A=B", "C:\\", "C:/",
		"[... 12 similar lines omitted", "CLAUDE_CODE_SUBAGENT",
	}
	statsInputs := []string{
		"", "x", "TASK_ID", "_TASK_ID", "X_TASK_ID", "TASK_ID\n", "SUBAGENT", "CLAUDE_CODE_",
		"CLAUDE_CODE_SUBAGENT", "A:", "C:\\", "C:/", "1A:", "é1", "a=b=c", " A=1 ",
		">   <", "> \u00a0 <", "a  b", "a\t\nb", "\x1b[31mred\x1b[0m",
		"[... 1 similar lines omitted", "[... 12 similar lines omitted\n",
	}
	for i := 0; i < randomCount; i++ {
		statsInputs = append(statsInputs, clicpuRandomString(rng, statsAlphabet, 12))
	}
	type statsCase struct {
		fn   string
		want func(string) any
	}
	statsOps := []statsCase{
		{"statsregex_mask_digit_runs", func(s string) any { return digitsRE.ReplaceAllString(s, "#") }},
		{"statsregex_has_letter", func(s string) any { return letterRE.MatchString(s) }},
		{"statsregex_is_run_marker", func(s string) any { return runMarkerRE.MatchString(s) }},
		{"statsregex_is_task_id_style", func(s string) any { return taskIDRE.MatchString(s) }},
		{"statsregex_is_unknown_subagent_candidate", func(s string) any { return unknownRE.MatchString(s) }},
		{"statsregex_env_assign_prefix_end", func(s string) any {
			idx := envPrefixRE.FindStringIndex(s)
			if idx != nil && idx[0] == 0 {
				return int64(idx[1])
			}
			return int64(-1)
		}},
		{"statsregex_is_drive_path", func(s string) any { return driveRE.MatchString(s) }},
		{"statsregex_is_env_name_eq", func(s string) any { return envNameRE.MatchString(s) }},
		{"statsregex_replace_between_tags", func(s string) any { return betweenTagsRE.ReplaceAllString(s, "><") }},
		{"statsregex_replace_space_runs", func(s string) any { return spaceRunRE.ReplaceAllString(s, " ") }},
	}
	for _, op := range statsOps {
		reqs = make([]map[string]any, len(statsInputs))
		labels = make([]string, len(statsInputs))
		wants = make([]any, len(statsInputs))
		for i, in := range statsInputs {
			reqs[i] = clicpuReq(op.fn, in, "")
			labels[i] = shortLabel(op.fn, in)
			wants[i] = op.want(in)
		}
		compareProbeValues(t, labels, clicpuProbeRun(t, bin, reqs), wants)
	}

	// strip_ansi, collapse_repeated_lines and extract_structured_data exercise
	// the remaining StatsRegex callers through random inputs.
	textAlphabet := []string{
		"line", " ", "\t", "\n", "\r\n", "\x1b[31m", "\x1b[0m", "\u009b0m", "😀", "中文",
		"<item>", "</item>", ">", "<", "  ", "\u00a0", "0", "12", "TASK_ID", "same",
	}
	var collapseInputs, structuredInputs []string
	for i := 0; i < 700; i++ {
		collapseInputs = append(collapseInputs, clicpuRandomString(rng, textAlphabet, 30))
		structuredInputs = append(structuredInputs,
			"<root>"+clicpuRandomString(rng, textAlphabet, 12)+"</root>",
			"  { \"a\" :\t1 }  "+clicpuRandomString(rng, textAlphabet, 6))
	}
	reqs = make([]map[string]any, 0, len(collapseInputs)*3)
	labels = labels[:0]
	wants = wants[:0]
	for _, in := range collapseInputs {
		reqs = append(reqs, clicpuReq("strip_ansi", in, ""))
		labels = append(labels, shortLabel("strip_ansi", in))
		wants = append(wants, compression.StripAnsi(in))
		reqs = append(reqs, clicpuReq("collapse_repeated_lines", in, ""))
		labels = append(labels, shortLabel("collapse_repeated_lines", in))
		wants = append(wants, compression.CollapseRepeatedLines(in))
	}
	for _, in := range structuredInputs {
		reqs = append(reqs, clicpuReq("extract_structured_data", in, ""))
		labels = append(labels, shortLabel("extract_structured_data", in))
		wants = append(wants, compression.ExtractStructuredData(in, ""))
	}
	compareProbeValues(t, labels, clicpuProbeRun(t, bin, reqs), wants)

	// Orca lazy handle matcher and lazy per-pattern redaction.
	handleRE := jsre.MustCompile(`^[A-Za-z0-9_.:-]+$`, "")
	handleAlphabet := []string{"a", "Z", "4", "_", ".", ":", "-", " ", "/", "$", "@", "\n", "é"}
	handles := []string{"", "-", "--bad", "-leading", "has space", "line\nbreak", "bad$handle", "é",
		"a/b", "a\\b", "a@b", strings.Repeat("a", 127), strings.Repeat("a", 128),
		strings.Repeat("a", 129), strings.Repeat("a", 130), "term_abc-123:foo.bar", "a"}
	for i := 0; i < randomCount; i++ {
		handles = append(handles, clicpuRandomString(rng, handleAlphabet, 20))
	}
	reqs = make([]map[string]any, len(handles))
	labels = make([]string, len(handles))
	wants = make([]any, len(handles))
	for i, h := range handles {
		reqs[i] = clicpuReq("orca_valid_handle", h, "")
		labels[i] = shortLabel("orca_valid_handle", h)
		ok := h != "" && len(h) <= 128 && !strings.HasPrefix(h, "-") && handleRE.MatchString(h)
		wants[i] = ok
	}
	compareProbeValues(t, labels, clicpuProbeRun(t, bin, reqs), wants)

	orcaInputs := []string{"", "nothing here", "Authorization: Bearer supersecret123456",
		"AKIAABCDEFGHIJKLMNOP", "ghp_ABCDEFGHIJKLMNOPQRSTUVWX",
		"postgres://user:secret@host/db", "key=" + strings.Repeat("x", 32),
		"café Bearer abcdefgh12345678", "token=abcdefgh\npassword: x"}
	for i := 0; i < 1500; i++ {
		n := rng.Intn(6)
		var b strings.Builder
		for j := 0; j < n; j++ {
			b.WriteString(secretPieces[rng.Intn(len(secretPieces))])
		}
		orcaInputs = append(orcaInputs, b.String())
	}
	reqs = make([]map[string]any, len(orcaInputs))
	labels = make([]string, len(orcaInputs))
	wants = make([]any, len(orcaInputs))
	for i, in := range orcaInputs {
		reqs[i] = clicpuReq("orca_redact_secrets", in, "")
		labels[i] = shortLabel("orca_redact_secrets", in)
		wants[i] = orcaRedactRef(in)
	}
	compareProbeValues(t, labels, clicpuProbeRun(t, bin, reqs), wants)

	// bashstatus regex prechecks.
	decimalRE := jsre.MustCompile(`^[+-]?(?:[0-9]+\.?[0-9]*|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`, "")
	wsRE := jsre.MustCompile(`\s+`, "g")
	decimalInputs := []string{"", "0", "-0", "+1", ".5", "1.", "1e3", "1E-3", "1e", "-", "+.", "1_0",
		"NaN", "Infinity", "é", "١٢", " \t1", "1 ", "0x10", "+.5e+2", "-123.456e789"}
	decimalAlphabet := []string{"0", "1", "9", "+", "-", ".", "e", "E", " ", "x", "_", "é", "\u00a0"}
	wsInputs := []string{"", "a", "a b", "a  b", " a\tb ", "\u00a0a\u3000b", "é", "a\n\nb", "\v\f\r"}
	wsAlphabet := []string{"a", "b", " ", "\t", "\n", "\v", "\f", "\r", "\u00a0", "\u3000", "é"}
	for i := 0; i < 1000; i++ {
		decimalInputs = append(decimalInputs, clicpuRandomString(rng, decimalAlphabet, 12))
		wsInputs = append(wsInputs, clicpuRandomString(rng, wsAlphabet, 12))
	}
	reqs = make([]map[string]any, len(decimalInputs))
	labels = make([]string, len(decimalInputs))
	wants = make([]any, len(decimalInputs))
	for i, in := range decimalInputs {
		reqs[i] = clicpuReq("bashstatus_is_decimal_literal", in, "")
		labels[i] = shortLabel("bashstatus_is_decimal_literal", in)
		wants[i] = decimalRE.MatchString(in)
	}
	compareProbeValues(t, labels, clicpuProbeRun(t, bin, reqs), wants)
	reqs = make([]map[string]any, len(wsInputs))
	labels = make([]string, len(wsInputs))
	wants = make([]any, len(wsInputs))
	for i, in := range wsInputs {
		reqs[i] = clicpuReq("bashstatus_collapse_whitespace", in, "")
		labels[i] = shortLabel("bashstatus_collapse_whitespace", in)
		wants[i] = wsRE.ReplaceAllString(in, " ")
	}
	compareProbeValues(t, labels, clicpuProbeRun(t, bin, reqs), wants)
}
