//go:build parityblood

// Five-megabyte input acceptance check: exercises parsing/scanning code paths
// that must stay linear on both implementations and compares exact bytes.
package e2e

import (
	"fmt"
	"strings"
	"testing"
)

func largeFixture() fixtureSpec {
	var builder strings.Builder
	const targetBytes = 5 * 1024 * 1024
	line := 0
	for builder.Len() < targetBytes {
		line++
		fmt.Fprintf(&builder, "row %06d token alpha beta gamma delta\n", line)
	}
	builder.WriteString("row LAST NEEDLE-AT-END\n")
	return fixtureWith(map[string]fixtureFile{
		"large.txt": {Content: builder.String()},
	})
}

func TestLargeInputs(t *testing.T) {
	runCase(t, "cli/large-input.read-grep", func(t *testing.T) {
		runCLICase(t, cliCase{
			name:    "large-input",
			fixture: largeFixture(),
			steps: []cliStep{
				{args: []string{"read", "large.txt", "--limit", "5"}},
				{args: []string{"grep", "NEEDLE-AT-END", "large.txt", "--limit", "1"}},
			},
		})
	})
}
