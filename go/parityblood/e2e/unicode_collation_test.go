//go:build parityblood

// Black-box parity for locale collation: directory listings (ls, read) and the
// fallback file finder sort names with locale-aware collation. The fixture
// differs only by case, accents, Turkish dotted/dotless i, width, script and
// punctuation so byte-order sorting would diverge.
package e2e

import (
	"path/filepath"
	"testing"
)

var unicodeCollationNames = map[string]string{
	"uni/apple.txt": "apple\n",
	"uni/Apple.txt": "Apple\n",
	"uni/APPLE.txt": "APPLE\n",
	"uni/zebra.txt": "zebra\n",
	"uni/Zebra.txt": "Zebra\n",

	"uni/arger.txt":           "arger\n",
	"uni/\u00c4rger.txt":      "\u00c4rger\n",
	"uni/eclair.md":           "eclair\n",
	"uni/\u00e9clair.md":      "\u00e9clair\n",
	"uni/cafe\u0301.txt":      "decomposed cafe\n",
	"uni/caf\u00e9.txt":       "composed cafe\n",
	"uni/nandu.txt":           "nandu\n",
	"uni/\u00f1and\u00fa.txt": "\u00f1and\u00fa\n",

	"uni/istanbul.txt":      "istanbul\n",
	"uni/\u0131stanbul.txt": "dotless istanbul\n",
	"uni/\u0130stanbul.txt": "dotted istanbul\n",

	"uni/strasse.txt":     "strasse\n",
	"uni/stra\u00dfe.txt": "strasse sharp s\n",
	"uni/oeuvre.txt":      "oeuvre\n",
	"uni/\u0153uvre.txt":  "oeuvre ligature\n",

	"uni/file1.txt":  "one\n",
	"uni/file2.txt":  "two\n",
	"uni/file10.txt": "ten\n",

	"uni/\u4e2d\u6587.txt":       "chinese\n",
	"uni/\u65e5\u672c\u8a9e.md":  "japanese\n",
	"uni/\ud55c\uad6d\uc5b4.txt": "korean\n",
	"uni/emoji\U0001F600.txt":    "emoji\n",

	"uni/.hidden":         "hidden\n",
	"uni/_underscore.txt": "underscore\n",
	"uni/-dash.txt":       "dash\n",
}

func unicodeCollationFixture() fixtureSpec {
	fixture := baseFixture()
	for name, content := range unicodeCollationNames {
		fixture.Files[name] = fixtureFile{Content: content}
	}
	fixture.Dirs = append(fixture.Dirs,
		filepath.ToSlash("uni/adir"),
		filepath.ToSlash("uni/\u00c4dir"),
		filepath.ToSlash("uni/\u4e2d\u6587dir"),
	)
	return fixture
}

// TestCLIUnicodeCollationDifferential covers the three visible name sorting
// sites: ls, read of a directory, and the fallback finder.
func TestCLIUnicodeCollationDifferential(t *testing.T) {
	emptyBin := t.TempDir()
	cases := []cliCase{
		{
			name:    "ls.unicode-collation",
			fixture: unicodeCollationFixture(),
			steps:   []cliStep{{args: []string{"ls", "uni", "--limit", "100"}}},
		},
		{
			name:    "ls.unicode-collation-paged",
			fixture: unicodeCollationFixture(),
			steps:   []cliStep{{args: []string{"ls", "uni", "--offset", "5", "--limit", "7"}}},
		},
		{
			name:    "read.unicode-collation",
			fixture: unicodeCollationFixture(),
			steps:   []cliStep{{args: []string{"read", "uni", "--limit", "100"}}},
		},
		{
			name:         "find.unicode-collation",
			fixture:      unicodeCollationFixture(),
			candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"},
			steps: []cliStep{{
				args: []string{"find", "*.txt", "uni", "--limit", "100"},
				env:  map[string]string{"PATH": emptyBin},
			}},
		},
		{
			name:         "find.unicode-collation-md",
			fixture:      unicodeCollationFixture(),
			candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"},
			steps: []cliStep{{
				args: []string{"find", "*.md", "uni", "--limit", "100"},
				env:  map[string]string{"PATH": emptyBin},
			}},
		},
	}
	for _, testCase := range cases {
		testCase := testCase
		runCase(t, groupPrefix("cli", testCase.name), func(t *testing.T) {
			runCLICase(t, testCase)
		})
	}
}
