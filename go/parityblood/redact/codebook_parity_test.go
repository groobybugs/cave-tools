//go:build parityblood

package redactparity

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

type codebookResult struct {
	Text     string   `json:"text"`
	Legend   string   `json:"legend"`
	RefsUsed []string `json:"refs_used"`
	Size     int      `json:"size"`
}

func runGoCodebookLocal(docs []string, query string) codebookResult {
	var cb compression.Codebook
	for _, doc := range docs {
		cb.AddFile("", doc)
	}
	text, refsUsed := cb.Compress(query)
	if refsUsed == nil {
		refsUsed = []string{}
	}
	legend := ""
	if len(refsUsed) >= 1 {
		legend = cb.FormatLegend(refsUsed)
	}
	return codebookResult{Text: text, Legend: legend, RefsUsed: refsUsed, Size: cb.Size()}
}

type codebookScenario struct {
	name  string
	docs  []string
	query string
}

func codebookScenarios() []codebookScenario {
	longLine := "const someVeryLongIdentifierNameThatGoesOnAndOnAndOnBeyondSixtyCharacters = 1;"
	feffLine := "const A\ufeff=\ufeff1;"
	surrogateLine := strings.Repeat("a", 56) + "\U0001F600" + "bcdefghij"
	return []codebookScenario{
		{
			name: "test.mjs fixture",
			docs: []string{
				"import { useState } from 'react';\nexport const THEME = 'dark';\n",
				"import { useState } from 'react';\nexport const THEME = 'dark';\n",
				"import { useState } from 'react';\nexport const OTHER = 'value';\n",
			},
			query: "import { useState } from 'react';\nexport const UNIQUE = 'x';",
		},
		{
			name: "legend truncation",
			docs: []string{
				longLine + "\n", longLine + "\n", longLine + "\n",
			},
			query: longLine + "\n",
		},
		{
			name: "feff normalization",
			docs: []string{
				feffLine + "\n", feffLine + "\n", feffLine + "\n",
			},
			query: "const A = 1;",
		},
		{
			name: "lone surrogate truncation",
			docs: []string{
				surrogateLine + "\n", surrogateLine + "\n", surrogateLine + "\n",
			},
			query: surrogateLine + "\n",
		},
		{
			name:  "empty codebook",
			docs:  []string{},
			query: "anything",
		},
		{
			name:  "two documents no rebuild",
			docs:  []string{"shared long line one\n", "shared long line one\n"},
			query: "shared long line one",
		},
		{
			name: "stable tie ordering",
			docs: []string{
				"shared long line one\nshared long line one\nshared long line two\n",
				"shared long line one\nshared long line two\n",
				"shared long line one\nshared long line two\n",
			},
			query: "shared long line one\nshared long line two",
		},
		{
			name: "short lines ignored",
			docs: []string{
				"short\nexactly 9\n123456789\n1234567890\n",
				"short\nexactly 9\n123456789\n1234567890\n",
				"short\nexactly 9\n123456789\n1234567890\n",
			},
			query: "short\nexactly 9\n123456789\n1234567890",
		},
		{
			name: "whitespace normalizes",
			docs: []string{
				"  shared   line   with   spaces  \n",
				"shared line with spaces\n",
				"shared\u00a0line\u00a0with\u00a0spaces\n",
			},
			query: "shared\u00a0line with spaces",
		},
		{
			name: "multi refs keep first-use order",
			docs: []string{
				"alpha shared line one\nbeta shared line two\n",
				"alpha shared line one\nbeta shared line two\n",
				"alpha shared line one\nbeta shared line two\n",
			},
			query: "beta shared line two\nalpha shared line one\nbeta shared line two",
		},
		{
			name: "cap at fifty entries",
			docs: func() []string {
				lines := make([]string, 60)
				for i := range lines {
					lines[i] = fmt.Sprintf("shared long line number %02d", i)
				}
				doc := strings.Join(lines, "\n")
				return []string{doc, doc, doc}
			}(),
			query: "shared long line number 00\nshared long line number 59",
		},
		{
			name: "seal after total line limit",
			docs: []string{
				"shared long line one\n",
				"shared long line one\n",
				"shared long line one\n",
				strings.Repeat("x\n", 50000) + "x",
				"another shared long line\n",
				"another shared long line\n",
				"another shared long line\n",
			},
			query: "shared long line one\nanother shared long line",
		},
	}
}

func TestCodebookLocalParity(t *testing.T) {
	scenarios := codebookScenarios()
	rng := rand.New(rand.NewSource(501))
	linePool := []string{
		"import { useState } from 'react';",
		"export const THEME = 'dark';",
		"export const OTHER = 'value';",
		"short",
		"0123456789",
		"shared long line one",
		"shared long line two",
		"alpha beta gamma delta epsilon",
		"中文长行内容重复出现很多次",
		"const A = 1;",
		"const A\ufeff=\ufeff1;",
		"",
	}
	for i := 0; i < 500; i++ {
		docCount := rng.Intn(6)
		docs := make([]string, docCount)
		for d := range docs {
			n := rng.Intn(7)
			lines := make([]string, n)
			for j := range lines {
				lines[j] = linePool[rng.Intn(len(linePool))]
			}
			docs[d] = strings.Join(lines, "\n")
		}
		qn := rng.Intn(5)
		qLines := make([]string, qn)
		for j := range qLines {
			qLines[j] = linePool[rng.Intn(len(linePool))]
		}
		scenarios = append(scenarios, codebookScenario{
			name:  fmt.Sprintf("random scenario %d", i),
			docs:  docs,
			query: strings.Join(qLines, "\n"),
		})
	}
	reqs := make([]map[string]any, len(scenarios))
	labels := make([]string, len(scenarios))
	wants := make([]any, len(scenarios))
	for i, sc := range scenarios {
		reqs[i] = makeReq("codebook_local", map[string]any{"lines1": sc.docs, "s1": sc.query})
		labels[i] = "codebook_local " + sc.name
		wants[i] = runGoCodebookLocal(sc.docs, sc.query)
	}
	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}

func TestCodebookGlobalParity(t *testing.T) {
	docA := "import { useState } from 'react';\nexport const THEME = 'dark';\n"
	docB := "import { useState } from 'react';\nexport const THEME = 'dark';\n"
	docC := "import { useState } from 'react';\nexport const OTHER = 'value';\n"
	query := "import { useState } from 'react';\nexport const UNIQUE = 'x';"

	reqs := []map[string]any{
		makeReq("reset_codebook", nil),
		makeReq("add_codebook_file", map[string]any{"s1": "a.ts", "s2": docA}),
		makeReq("add_codebook_file", map[string]any{"s1": "b.ts", "s2": docB}),
		makeReq("add_codebook_file", map[string]any{"s1": "c.ts", "s2": docC}),
		makeReq("get_codebook_size", nil),
		makeReq("compress_with_codebook", map[string]any{"s1": query}),
		makeReq("get_codebook_size", nil),
	}

	compression.AddCodebookFile("a.ts", docA)
	compression.AddCodebookFile("b.ts", docB)
	compression.AddCodebookFile("c.ts", docC)
	size := compression.GetCodebookSize()
	text, legend, refsUsed := compression.CompressWithCodebook(query)
	if refsUsed == nil {
		refsUsed = []string{}
	}
	expected := codebookResult{Text: text, Legend: legend, RefsUsed: refsUsed, Size: size}

	wants := []any{true, true, true, true, int64(size), expected, int64(size)}
	labels := []string{
		"global reset", "global add a", "global add b", "global add c",
		"global size after 3 files", "global compress", "global size after compress",
	}
	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}
