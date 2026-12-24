package compression

import (
	"fmt"
	"strings"
	"testing"
)

func TestLostDiagnosticsPrefixMoreThan20Items(t *testing.T) {
	lines := make([]string, 0, 25)
	for i := 1; i <= 25; i++ {
		lines = append(lines, fmt.Sprintf("error: failure number %d", i))
	}
	full := strings.Join(lines, "\n")
	budgeted := "noise only"

	got := LostDiagnosticsPrefix(full, budgeted)
	shown := make([]string, 20)
	for i := 0; i < 20; i++ {
		shown[i] = fmt.Sprintf("error: failure number %d", i+1)
	}
	want := "[cave: 25 diagnostics from the trimmed output]\n" + strings.Join(shown, "\n") + "\n+5 more\n\n"
	if got != want {
		t.Fatalf("prefix = %q, want %q", got, want)
	}
}
