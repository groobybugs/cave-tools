package runtime

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/groobybugs/cave-tools/go/internal/jsre"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

const (
	orcaNotifyTimeout      = 5 * time.Second
	orcaTailMaxBytes       = 16384
	orcaTailMaxLines       = 20
	orcaTailMaxChars       = 1500
	orcaLineMaxChars       = 240
	orcaTerminalMaxLength  = 128
	orcaTruncationHintFmt  = `... (truncated; call cave__bash_status { "jobId": "%s" } for full output)`
	orcaRedactedPathMarker = "[REDACTED:path]"
)

var orcaTerminalHandlePattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`)

// orcaRedactRules mirrors compression.RedactSecrets pattern order and
// replacements. runtime cannot import internal/compression because that
// package imports runtime (structured.go/utils.go), so the rules are kept in
// exact parity here.
var orcaRedactRules = []struct {
	regex       *regexp.Regexp
	replacement string
}{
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

func orcaRedactSecrets(input string) string {
	result := input
	for _, rule := range orcaRedactRules {
		result = rule.regex.ReplaceAllString(result, rule.replacement)
	}
	return result
}

func orcaNotifyEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CAVE_TOOLS_ORCA_NOTIFY"))) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}

func orcaJobSucceeded(exitCode *int64, signal *string) bool {
	return exitCode != nil && *exitCode == 0 && (signal == nil || *signal == "")
}

func orcaOutputMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CAVE_TOOLS_JOB_NOTIFY_OUTPUT"))) {
	case "off":
		return "off"
	case "failures":
		return "failures"
	default:
		return "all"
	}
}

func validOrcaTerminalHandle(handle string) bool {
	if handle == "" || len(handle) > orcaTerminalMaxLength || strings.HasPrefix(handle, "-") {
		return false
	}
	return orcaTerminalHandlePattern.MatchString(handle)
}

func allowlistedOrcaCommand(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	base := strings.ToLower(filepath.Base(trimmed))
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, ".cmd")
	switch base {
	case "orca-ide", "orca-dev", "orca":
		return trimmed
	default:
		return ""
	}
}

func orcaTruncationHint(jobID string) string {
	return strings.Replace(orcaTruncationHintFmt, "%s", jobID, 1)
}

func stripJobLogHeader(lines []string) []string {
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "# cave-job ") {
		return lines
	}
	for i := 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "# started: ") {
			next := i + 1
			if next < len(lines) && strings.TrimSpace(lines[next]) == "" {
				next++
			}
			return lines[next:]
		}
	}
	// Fallback for a truncated header: drop the known metadata prefixes.
	next := 1
	for next < len(lines) {
		line := lines[next]
		if strings.HasPrefix(line, "# command: ") || strings.HasPrefix(line, "# started: ") {
			next++
			continue
		}
		break
	}
	return lines[next:]
}

func scrubOrcaPaths(text, logPath string) string {
	replacements := make([]string, 0, 2)
	if path := strings.TrimSpace(logPath); path != "" {
		replacements = append(replacements, path)
	}
	if dataDir := strings.TrimSpace(storage.CaveToolsDataDir()); dataDir != "" {
		replacements = append(replacements, dataDir)
	}
	sort.Slice(replacements, func(i, j int) bool {
		return len(replacements[i]) > len(replacements[j])
	})
	for _, path := range replacements {
		text = strings.ReplaceAll(text, path, orcaRedactedPathMarker)
	}
	return text
}

func truncateOrcaRunes(text string, maxChars int) (string, bool) {
	if utf8.RuneCountInString(text) <= maxChars {
		return text, false
	}
	runes := []rune(text)
	return string(runes[:maxChars]), true
}

// readOrcaTail returns the bounded, redacted tail of a regular job log.
// Missing, symlinked, non-regular, and empty logs fail closed (empty tail).
func readOrcaTail(logPath string) (string, bool) {
	info, err := os.Lstat(logPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() <= 0 {
		return "", false
	}
	size := info.Size()
	start := int64(0)
	truncated := false
	if size > orcaTailMaxBytes {
		start = size - orcaTailMaxBytes
		truncated = true
	}
	file, err := os.Open(logPath)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()
	if start > 0 {
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return "", false
		}
	}
	data, err := io.ReadAll(io.LimitReader(file, orcaTailMaxBytes))
	if err != nil || len(data) == 0 {
		return "", false
	}
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	text = orcaRedactSecrets(text)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = scrubOrcaPaths(text, logPath)

	lines := stripJobLogHeader(strings.Split(text, "\n"))
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return "", false
	}
	if len(lines) > orcaTailMaxLines {
		lines = lines[len(lines)-orcaTailMaxLines:]
		truncated = true
	}
	for i, line := range lines {
		trimmed, cut := truncateOrcaRunes(line, orcaLineMaxChars)
		if cut {
			lines[i] = trimmed
			truncated = true
		}
	}
	for len(lines) > 1 {
		joined := strings.Join(lines, "\n")
		if utf8.RuneCountInString(joined) <= orcaTailMaxChars {
			break
		}
		lines = lines[1:]
		truncated = true
	}
	joined := strings.Join(lines, "\n")
	if trimmed, cut := truncateOrcaRunes(joined, orcaTailMaxChars); cut {
		joined = trimmed
		truncated = true
	}
	return joined, truncated
}

func buildOrcaNotificationBody(jobID, logPath string, exitCode *int64, signal *string) string {
	header := "cave job " + jobID + " exited with exit code "
	if exitCode == nil {
		header += "null"
	} else {
		header += strconv.FormatInt(*exitCode, 10)
	}
	if signal != nil && *signal != "" {
		header += " (signal " + *signal + ")"
	}
	mode := orcaOutputMode()
	if mode == "off" || (mode == "failures" && orcaJobSucceeded(exitCode, signal)) {
		return header
	}
	tail, truncated := readOrcaTail(logPath)
	if tail == "" {
		return header
	}
	body := header + "\n" + tail
	if truncated {
		body += "\n" + orcaTruncationHint(jobID)
	}
	return body
}

// notifyOrcaJobDone sends a best-effort, fail-open completion notice to the
// Orca terminal that owns this session. It never returns an error and never
// changes the worker's exit code.
func notifyOrcaJobDone(jobID, logPath string, exitCode *int64, signal *string) {
	defer func() { _ = recover() }()

	if !orcaNotifyEnabled() {
		return
	}
	if strings.ToLower(strings.TrimSpace(os.Getenv("CAVE_TOOLS_JOB_NOTIFY"))) == "off" {
		return
	}
	handle := strings.TrimSpace(os.Getenv("ORCA_TERMINAL_HANDLE"))
	if !validOrcaTerminalHandle(handle) {
		return
	}
	orcaCmd := allowlistedOrcaCommand(os.Getenv("ORCA_CLI_COMMAND"))
	if orcaCmd == "" {
		return
	}
	if strings.ToLower(strings.TrimSpace(os.Getenv("CAVE_TOOLS_JOB_NOTIFY_MODE"))) == "failures" &&
		orcaJobSucceeded(exitCode, signal) {
		return
	}

	body := buildOrcaNotificationBody(jobID, logPath, exitCode, signal)
	ctx, cancel := context.WithTimeout(context.Background(), orcaNotifyTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, orcaCmd,
		"orchestration", "send",
		"--to", handle,
		"--subject", "cave job done",
		"--body", body,
	)
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	_ = cmd.Run()
}
