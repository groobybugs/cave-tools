//go:build parityblood

package processparity

// Verbatim reference mirrors of UNEXPORTED functions/types in go/internal/runtime.
// They cannot be imported from an external test package, so they are copied
// unchanged from the reference files (cited per function), delegating to exported
// helpers (jsre.Trim, jsre.MustCompile, runtime.DecodeUTF8Replace) where the
// original does. Exported functions are tested directly in the parity tests.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/groobybugs/cave-tools/go/internal/jsre"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

// refTailUTF8Safe mirrors process.go:TailUTF8Safe.
func refTailUTF8Safe(raw string, maxLines, maxBytes int) string {
	lines := raw
	if maxLines > 0 {
		all := strings.Split(raw, "\n")
		if len(all) > maxLines {
			lines = strings.Join(all[len(all)-maxLines:], "\n")
		}
	}
	if len(lines) <= maxBytes {
		return lines
	}
	end := len(lines)
	start := end - maxBytes
	if start < 0 {
		start = 0
	}
	for start < end && lines[start]&0xc0 == 0x80 {
		start++
	}
	return lines[start:end]
}

// refBoundedCapture mirrors process.go:boundedCapture.
type refBoundedCapture struct {
	maxBytes int
	maxLines int
	keep     int
	chunks   [][]byte
	used     int
	cut      bool
}

func newRefBoundedCapture(maxBytes, maxLines int) *refBoundedCapture {
	return &refBoundedCapture{maxBytes: maxBytes, maxLines: maxLines, keep: maxBytes * 2}
}

func (c *refBoundedCapture) push(chunk []byte) {
	if len(chunk) > c.keep {
		chunk = chunk[len(chunk)-c.keep:]
		c.cut = true
	}
	c.chunks = append(c.chunks, append([]byte(nil), chunk...))
	c.used += len(chunk)
	for c.used > c.keep && len(c.chunks) > 0 {
		dropped := c.chunks[0]
		c.chunks = c.chunks[1:]
		c.used -= len(dropped)
		c.cut = true
	}
}

func (c *refBoundedCapture) finalize() (string, bool) {
	raw := make([]byte, 0, c.used)
	for _, chunk := range c.chunks {
		raw = append(raw, chunk...)
	}
	decoded := runtime.DecodeUTF8Replace(raw)
	text := refTailUTF8Safe(decoded, c.maxLines, c.maxBytes)
	return text, c.cut || len(text) != len(decoded)
}

// refUTF16Length and refTruncateUTF16 mirror process.go:utf16Length/truncateUTF16.
func refUTF16Length(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xffff {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func refTruncateUTF16(s string, n int) string {
	if refUTF16Length(s) <= n {
		return s
	}
	units := utf16.Encode([]rune(s))
	return string(utf16.Decode(units[:n]))
}

// refCmdExeCommandLine mirrors cmdline.go:cmdExeCommandLine.
func refCmdExeCommandLine(shell, command string) string {
	return shell + ` /d /s /c "` + command + `"`
}

// refParsePathLines, refJSSliceEnd, refJSNumberString mirror ripgrep.go helpers.
func refParsePathLines(stdout string, limit float64) []string {
	lines := strings.Split(stdout, "\n")
	result := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := jsre.Trim(line)
		for strings.HasPrefix(trimmed, "./") || strings.HasPrefix(trimmed, `.\`) {
			trimmed = trimmed[2:]
		}
		trimmed = strings.TrimLeft(trimmed, `/\`)
		trimmed = strings.ReplaceAll(trimmed, "\\", "/")
		if trimmed == "" {
			continue
		}
		result = append(result, trimmed)
	}
	return result[:refJSSliceEnd(limit, len(result))]
}

func refJSSliceEnd(limit float64, length int) int {
	if math.IsNaN(limit) {
		return 0
	}
	truncated := math.Trunc(limit)
	if truncated >= float64(length) {
		return length
	}
	if truncated < 0 {
		truncated += float64(length)
		if truncated < 0 {
			return 0
		}
	}
	return int(truncated)
}

func refJSNumberString(value float64) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "Infinity"
	case math.IsInf(value, -1):
		return "-Infinity"
	case value == 0:
		return "0"
	}
	abs := math.Abs(value)
	if abs >= 1e-6 && abs < 1e21 {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	formatted := strconv.FormatFloat(value, 'e', -1, 64)
	if index := strings.IndexByte(formatted, 'e'); index >= 0 {
		mantissa, exponent := formatted[:index], formatted[index+1:]
		exponentSign := ""
		if strings.HasPrefix(exponent, "+") || strings.HasPrefix(exponent, "-") {
			exponentSign, exponent = exponent[:1], exponent[1:]
		}
		exponent = strings.TrimLeft(exponent, "0")
		if exponent == "" {
			exponent = "0"
		}
		formatted = mantissa + "e" + exponentSign + exponent
	}
	return formatted
}

// refGlobToRegExp mirrors ripgrep.go:globToRegExp using exported jsre.MustCompile.
func refGlobToRegExp(pattern string) *regexp.Regexp {
	var source strings.Builder
	const escapable = ".+^${}()|[]\\"
	for i := 0; i < len(pattern); i++ {
		char := pattern[i]
		if char == '*' && i+1 < len(pattern) && pattern[i+1] == '*' {
			source.WriteString(".*")
			i++
		} else if char == '*' {
			source.WriteString("[^/]*")
		} else if char == '?' {
			source.WriteString("[^/]")
		} else if strings.IndexByte(escapable, char) >= 0 {
			source.WriteByte('\\')
			source.WriteByte(char)
		} else {
			source.WriteByte(char)
		}
	}
	return jsre.MustCompile("^"+source.String()+"$", "")
}

// Signal tables from process_unix.go.
var refSignalNumbers = map[int]string{
	1: "SIGHUP", 2: "SIGINT", 3: "SIGQUIT", 4: "SIGILL", 5: "SIGTRAP",
	6: "SIGABRT", 7: "SIGBUS", 8: "SIGFPE", 9: "SIGKILL", 10: "SIGUSR1",
	11: "SIGSEGV", 12: "SIGUSR2", 13: "SIGPIPE", 14: "SIGALRM", 15: "SIGTERM",
	17: "SIGCHLD", 18: "SIGCONT", 19: "SIGSTOP", 20: "SIGTSTP", 21: "SIGTTIN",
	22: "SIGTTOU", 23: "SIGURG", 24: "SIGXCPU", 25: "SIGXFSZ", 26: "SIGVTALRM",
	27: "SIGPROF", 28: "SIGWINCH", 29: "SIGIO", 31: "SIGSYS",
}

func refSignalName(num int) string {
	if name, ok := refSignalNumbers[num]; ok {
		return name
	}
	return "SIG" + strconv.Itoa(num)
}

func refSignalFromName(name string) (int, bool) {
	if name == "" {
		name = "SIGTERM"
	}
	for value, n := range refSignalNumbers {
		if n == name {
			return value, true
		}
	}
	return 0, false
}

// bins.go mirrors for pure/sha256/download/extract/find tests.
type refArchiveSpec struct {
	triple    string
	extension string
	sha256    string
}

var refRGArchives = map[string]refArchiveSpec{
	"x64-linux":    {"x86_64-unknown-linux-musl", "tar.gz", "1c9297be4a084eea7ecaedf93eb03d058d6faae29bbc57ecdaf5063921491599"},
	"arm64-linux":  {"aarch64-unknown-linux-gnu", "tar.gz", "2b661c6ef508e902f388e9098d9c4c5aca72c87b55922d94abdba830b4dc885e"},
	"x64-darwin":   {"x86_64-apple-darwin", "tar.gz", "64811cb24e77cac3057d6c40b63ac9becf9082eedd54ca411b475b755d334882"},
	"arm64-darwin": {"aarch64-apple-darwin", "tar.gz", "378e973289176ca0c6054054ee7f631a065874a352bf43f0fa60ef079b6ba715"},
	"x64-win32":    {"x86_64-pc-windows-msvc", "zip", "124510b94b6baa3380d051fdf4650eaa80a302c876d611e9dba0b2e18d87493a"},
	"arm64-win32":  {"aarch64-pc-windows-msvc", "zip", "00d931fb5237c9696ca49308818edb76d8eb6fc132761cb2a1bd616b2df02f8e"},
	"ia32-win32":   {"i686-pc-windows-msvc", "zip", "725be85a1e8f92878a548f40ee4f6df64bc93b809586462b3c6d884e1de1e83a"},
}

var refFDArchives = map[string]refArchiveSpec{
	"x64-linux":    {"x86_64-unknown-linux-musl", "tar.gz", "2b6bfaae8c48f12050813c2ffe1884c61ea26e750d803df9c9114550a314cd14"},
	"arm64-linux":  {"aarch64-unknown-linux-musl", "tar.gz", "996b9b1366433b211cb3bbedba91c9dbce2431842144d925428ead0adf32020b"},
	"x64-darwin":   {"x86_64-apple-darwin", "tar.gz", "50d30f13fe3d5914b14c4fff5abcbd4d0cdab4b855970a6956f4f006c17117a3"},
	"arm64-darwin": {"aarch64-apple-darwin", "tar.gz", "0570263812089120bc2a5d84f9e65cd0c25e4a4d724c80075c357239c74ae904"},
	"x64-win32":    {"x86_64-pc-windows-msvc", "zip", "318aa2a6fa664325933e81fda60d523fff29444129e91ebf0726b5b3bcd8b059"},
	"arm64-win32":  {"aarch64-pc-windows-msvc", "zip", "bf9b1e31bcac71c1e95d49c56f0d872f525b95d03854e94b1d4dd6786f825cc5"},
}

func refSHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// refDownload mirrors bins.go:download verbatim.
func refDownload(url string) ([]byte, error) {
	response, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("download failed %d: %s", response.StatusCode, url)
	}
	bytes, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if len(bytes) == 0 {
		return nil, fmt.Errorf("empty download: %s", url)
	}
	return bytes, nil
}

// refRun mirrors bins.go:run.
func refRun(ctx context.Context, command string, args []string) (code int, stderr string) {
	cmd := exec.Command(command, args...)
	var errBuf strings.Builder
	cmd.Stderr = &errBuf
	if err := cmd.Run(); cmd.ProcessState == nil {
		return -1, refSpawnErrorText(command, err)
	}
	return cmd.ProcessState.ExitCode(), errBuf.String()
}

func refSpawnErrorText(command string, err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Sprintf("spawn %s ENOENT", command)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Sprintf("spawn %s EACCES", command)
	}
	return err.Error()
}

func refFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// refExtractArchive mirrors bins.go:extractArchive on Linux.
func refExtractArchive(archivePath, destDir, extension string) error {
	if extension == "tar.gz" {
		code, stderr := refRun(context.Background(), "tar", []string{"-xzf", archivePath, "-C", destDir})
		if code != 0 {
			return fmt.Errorf("%s", refFirstNonEmpty(jsre.Trim(stderr), "tar extract failed"))
		}
		return nil
	}
	code, stderr := refRun(context.Background(), "tar", []string{"-xf", archivePath, "-C", destDir})
	if code == 0 {
		return nil
	}
	return fmt.Errorf("%s", refFirstNonEmpty(jsre.Trim(stderr), "zip extract failed"))
}

// refFindExtractedBinary mirrors bins.go:findExtractedBinary.
func refFindExtractedBinary(root, tool string) (string, error) {
	want := tool
	stack := []string{root}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			full := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				stack = append(stack, full)
				continue
			}
			if entry.Type().IsRegular() && entry.Name() == want {
				return full, nil
			}
		}
	}
	return "", fmt.Errorf("archive did not contain %s", want)
}

// refFindWithNode mirrors ripgrep.go:findWithNode using exported helpers.
func refFindWithNode(cwd, pattern string, limit float64, hidden bool) []string {
	matcherPattern := pattern
	if !strings.Contains(pattern, "/") {
		matcherPattern = "**/" + pattern
	}
	matcher := refGlobToRegExp(matcherPattern)
	var basenameMatcher *regexp.Regexp
	if !strings.Contains(pattern, "/") {
		basenameMatcher = refGlobToRegExp(pattern)
	}
	results := []string{}
	stack := []string{cwd}
	for len(stack) > 0 && float64(len(results)) < limit {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.Name() == ".git" {
				continue
			}
			if !hidden && strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			full := filepath.Join(dir, entry.Name())
			relativePath, err := filepath.Rel(cwd, full)
			if err != nil {
				continue
			}
			relative := runtime.ToPosixPath(relativePath)
			if entry.IsDir() {
				stack = append(stack, full)
			}
			if !entry.Type().IsRegular() {
				continue
			}
			if matcher.MatchString(relative) ||
				(basenameMatcher != nil && basenameMatcher.MatchString(filepath.Base(relative))) {
				results = append(results, relative)
			}
			if float64(len(results)) >= limit {
				break
			}
		}
	}
	runtime.SortStringsLocale(results)
	return results
}
