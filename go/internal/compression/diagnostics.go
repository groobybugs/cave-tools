package compression

import (
	"strconv"
	"strings"

	"github.com/groobybugs/cave-tools/go/internal/jsre"
)

var (
	diagnosticLineRE     = jsre.MustCompile(`^(?:\S.*?\(\d+,\d+\): error |\S.*?:\d+(?::\d+)?(?::| -) (?:fatal )?error\b|\S+\.go:\d+:\d+: |error(?:\[E\d+\])?: |\s*--- FAIL: |FAILED \S|FAIL\s+\S|not ok \d|\s*[●✕×] \S)`, "")
	diagnosticLocationRE = jsre.MustCompile(`^\s*--> (\S+)$`, "")
)

// LostDiagnosticsPrefix builds the diagnostic summary block prepended to
// budgeted text when trimming dropped diagnostics from full.
func LostDiagnosticsPrefix(full, budgeted string) string {
	if utf16Length(full)-utf16Length(budgeted) <= 200 {
		return ""
	}

	rawLines := strings.Split(StripAnsi(full), "\n")
	lines := make([]string, len(rawLines))
	for i, line := range rawLines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}

	items := make([]string, 0, 16)
	seen := make(map[string]bool, 16)
	for i, line := range lines {
		if utf16Length(line) > 1000 || !diagnosticLineRE.MatchString(line) {
			continue
		}
		if strings.Contains(budgeted, line) {
			continue
		}
		item := line
		if strings.HasPrefix(line, "error") && i+1 < len(lines) {
			if match := diagnosticLocationRE.FindStringSubmatch(lines[i+1]); match != nil {
				item = line + " (" + match[1] + ")"
			}
		}
		if seen[item] {
			continue
		}
		seen[item] = true
		items = append(items, item)
	}

	if len(items) == 0 {
		return ""
	}

	shownCount := min(20, len(items))
	shown := make([]string, 0, shownCount)
	for _, item := range items[:shownCount] {
		if utf16Length(item) > 240 {
			item = utf16Prefix(item, 240) + "..."
		}
		shown = append(shown, item)
	}

	n := len(items)
	plural := "s"
	if n == 1 {
		plural = ""
	}
	out := "[cave: " + strconv.Itoa(n) + " diagnostic" + plural + " from the trimmed output]\n" + strings.Join(shown, "\n")
	if n > 20 {
		out += "\n+" + strconv.Itoa(n-20) + " more"
	}
	return out + "\n\n"
}
