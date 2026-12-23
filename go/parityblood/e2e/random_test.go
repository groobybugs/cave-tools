//go:build parityblood

// Seeded deterministic random CLI differential cases: fixed seed, fixed
// fixture generation and byte comparison against the Go reference.
package e2e

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func TestSeededRandomCLICases(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5eed2026))
	words := []string{"alpha", "beta", "gamma", "token", "needle", "delta", "café", "日本"}
	pick := func() string { return words[rng.Intn(len(words))] }
	pickLine := func() string {
		var parts []string
		for i := 0; i < 1+rng.Intn(4); i++ {
			parts = append(parts, pick())
		}
		return strings.Join(parts, " ")
	}

	for i := 0; i < 36; i++ {
		var testCase cliCase
		switch i % 6 {
		case 0:
			var builder strings.Builder
			lineCount := 8 + rng.Intn(20)
			for line := 0; line < lineCount; line++ {
				fmt.Fprintf(&builder, "%s %d\n", pickLine(), line+1)
			}
			name := fmt.Sprintf("rnd%02d.txt", i)
			offset := 1 + rng.Intn(lineCount)
			limit := 1 + rng.Intn(6)
			args := []string{"read", name, "--offset", fmt.Sprint(offset), "--limit", fmt.Sprint(limit)}
			if rng.Intn(2) == 0 {
				args = append(args, "--line_numbers")
			}
			testCase = cliCase{
				name:    fmt.Sprintf("random.read.%02d", i),
				fixture: fixtureWith(map[string]fixtureFile{name: {Content: builder.String()}}),
				steps:   []cliStep{{args: args}},
			}
		case 1:
			needle := "needle"
			var builder strings.Builder
			for line := 0; line < 1+rng.Intn(10); line++ {
				if rng.Intn(3) == 0 {
					builder.WriteString("prefix " + needle + " suffix\n")
				} else {
					builder.WriteString(pickLine() + "\n")
				}
			}
			builder.WriteString("tail needle\n")
			name := fmt.Sprintf("rnd%02d.txt", i)
			pattern := needle
			if rng.Intn(2) == 0 {
				pattern = "NEEDLE"
			}
			args := []string{"grep", pattern, name, "--limit", fmt.Sprint(1 + rng.Intn(5))}
			if pattern == "NEEDLE" {
				args = append(args, "--ignoreCase")
			}
			if rng.Intn(2) == 0 {
				args = append(args, "--literal")
			}
			if rng.Intn(2) == 0 {
				args = append(args, "--context", fmt.Sprint(rng.Intn(3)))
			}
			testCase = cliCase{
				name:    fmt.Sprintf("random.grep.%02d", i),
				fixture: fixtureWith(map[string]fixtureFile{name: {Content: builder.String()}}),
				steps:   []cliStep{{args: args}},
			}
		case 2:
			path := fmt.Sprintf("rnddir%d/new.txt", i)
			content := pickLine() + " " + pickLine()
			if rng.Intn(2) == 0 {
				content += "\n"
			}
			testCase = cliCase{
				name:  fmt.Sprintf("random.write.%02d", i),
				steps: []cliStep{{args: []string{"write", path, "--content", content}}},
			}
		case 3:
			var builder strings.Builder
			for line := 0; line < 5+rng.Intn(10); line++ {
				fmt.Fprintf(&builder, "line %d %s\n", line, pickLine())
			}
			oldText := pick()
			newText := oldText + "-replaced"
			name := fmt.Sprintf("rnd%02d.txt", i)
			fixture := fixtureWith(map[string]fixtureFile{name: {Content: builder.String()}})
			if !strings.Contains(builder.String(), oldText) {
				// pick() can only come from the word list; ensure presence.
				fixture.Files[name] = fixtureFile{Content: builder.String() + oldText + "\n"}
			}
			args := []string{"edit", name, "--old_string", oldText, "--new_string", newText}
			if rng.Intn(2) == 0 {
				args = append(args, "--replace_all")
			}
			testCase = cliCase{
				name:    fmt.Sprintf("random.edit.%02d", i),
				fixture: fixture,
				steps:   []cliStep{{args: args}},
			}
		case 4:
			text := ""
			for j := 0; j < 20+rng.Intn(60); j++ {
				text += pick() + " "
			}
			args := []string{"compress", text}
			if rng.Intn(2) == 0 {
				args = append(args, "--tool_name", "read")
			}
			testCase = cliCase{
				name:  fmt.Sprintf("random.compress.%02d", i),
				steps: []cliStep{{args: args}},
			}
		case 5:
			stdout := pickLine() + "\n" + pickLine() + "\n"
			stderr := ""
			if rng.Intn(2) == 0 {
				stderr = "warning " + pickLine()
			}
			command := "cmd-" + pick()
			payload := fmt.Sprintf(`{"command":%q,"stdout":%q,"stderr":%q,"exitCode":%d}`,
				command, stdout, stderr, rng.Intn(4))
			testCase = cliCase{
				name:  fmt.Sprintf("random.filter.%02d", i),
				steps: []cliStep{{args: []string{"filter", "--json"}, stdin: payload}},
			}
		}
		tc := testCase
		runCase(t, groupPrefix("random", tc.name), func(t *testing.T) {
			runCLICase(t, tc)
		})
	}
}
