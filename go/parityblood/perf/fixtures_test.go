//go:build parityblood

package perfparity

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// fillToSize repeats unit until size bytes and trims to a valid UTF-8 boundary.
func fillToSize(unit string, size int) string {
	if size <= 0 {
		return ""
	}
	if len(unit) == 0 {
		return strings.Repeat("x", size)
	}
	n := size/len(unit) + 1
	s := strings.Repeat(unit, n)[:size]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	if len(s) < size {
		s += strings.Repeat("x", size-len(s))
	}
	return s
}

func realisticPayload(size int) string {
	units := []string{
		"2026-12-23T12:34:56Z INFO [café] request id=42 path=/api/v1/items status=200 bytes=1234 dur=12ms note=\"naïve 🚀\"\n",
		"export function handleCafé(id: string, count: number): Promise<void> { // vérifie 🚀\n",
		"{\"id\":42,\"name\":\"Café 😀\",\"tags\":[\"naïve\",\"日本語\"],\"ok\":true}\n",
		"\x1b[32mINFO\x1b[0m décodage terminé pour l'utilisateur 😀\n",
		"2026-12-23T12:34:56Z WARN upstream slow; retry scheduled (naïve)\n",
		"Authorization: Bearer abcdefghijklmnop1234567890\n",
		"",
		"Prose with accents: éàüñç and emoji 🚀😀 — done.\n",
	}
	var b strings.Builder
	i := 0
	for b.Len() < size+256 {
		b.WriteString(units[i%len(units)])
		if i%17 == 9 {
			b.WriteString("api_key=abcdefghijklmnopqrstuvwxyz0123456789\n")
		}
		i++
	}
	return fillToSize(b.String(), size)
}

func realisticSource(size int, ext string) string {
	var units []string
	if ext == ".rs" {
		units = []string{
			"// commentaire en français avec accents éàü 😀\n",
			"/// Doc comment: la fonction principale 🚀\n",
			"pub async fn load_utilisateur(id: u64, name: &str) -> Result<Vec<u8>, Error> {\n",
			"    let url = \"https://example.com//café/😀\"; // trailing comment\n",
			"    let text = \"/* not a comment */ // also string\";\n",
			"    println!(\"naïve 日本語 😀\");\n",
			"    return Ok(vec![]);\n",
			"}\n",
			"\n",
			"pub struct Café { name: String }\n",
			"pub enum Couleur { Rouge, Bleu }\n",
			"pub trait Forme { fn aire(&self) -> f64; }\n",
			"impl Forme for Café { fn aire(&self) -> f64 { 1.0 } }\n",
			"pub const LIMITE: u64 = 42;\n",
			"    // indented comment\n",
		}
	} else {
		units = []string{
			"// commentaire en français avec accents éàü 😀\n",
			"/// Doc comment: la fonction principale 🚀\n",
			"export async function handleCafé(id: string, count: number): Promise<void> {\n",
			"  const url = \"https://example.com//café/😀\"; // trailing comment\n",
			"  const text = '/* not a comment */ // also string';\n",
			"  console.log(\"naïve 日本語 😀\");\n",
			"  return;\n",
			"}\n",
			"\n",
			"export class Café { private name: string; }\n",
			"export interface Forme { aire(): number; }\n",
			"export type Identifiant = string;\n",
			"export enum Couleur { Rouge, Bleu }\n",
			"export const LIMITE: number = 42;\n",
			"const arrow = async (a: number, b: string): Promise<string> => a.toString() + b;\n",
			"    // indented comment café 😀\n",
		}
	}
	var b strings.Builder
	i := 0
	for b.Len() < size+256 {
		b.WriteString(units[i%len(units)])
		i++
	}
	return fillToSize(b.String(), size)
}

func realisticJSON(size int) string {
	var b strings.Builder
	b.WriteString("{\n  \"records\": [\n")
	i := 0
	for b.Len() < size {
		if i > 0 {
			b.WriteString(",\n")
		}
		b.WriteString(fmt.Sprintf("    {\"id\": %d, \"name\": \"Café %d\", \"city\": \"Montréal\", \"note\": \"naïve 😀 日本語\", \"active\": %v, \"score\": %.1f}", i, i, i%2 == 0, float64(i%100)+0.5))
		i++
	}
	b.WriteString("\n  ]\n}\n")
	s := b.String()
	if len(s) > size {
		// Do not cut invalid JSON; build a smaller exact-ish JSON instead by
		// trimming whole records is not trivial. Callers use sizes >= 1KB so the
		// overshoot stays small; pad with spaces before the closing brace if the
		// last record overshot.
		s = s[:0]
		b.Reset()
		b.WriteString("{\n  \"records\": [\n")
		i = 0
		for {
			rec := fmt.Sprintf("    {\"id\": %d, \"name\": \"Café %d\", \"city\": \"Montréal\", \"note\": \"naïve 😀 日本語\", \"active\": %v, \"score\": %.1f}", i, i, i%2 == 0, float64(i%100)+0.5)
			extra := len(rec)
			if i > 0 {
				extra += 2
			}
			if b.Len()+extra+len("\n  ]\n}\n") > size {
				break
			}
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(rec)
			i++
		}
		// Add insignificant spaces before the closing structure to reach size.
		need := size - b.Len() - len("\n  ]\n}\n")
		if need > 0 {
			b.WriteString(strings.Repeat(" ", need))
		}
		b.WriteString("\n  ]\n}\n")
		return b.String()
	}
	// Pad with insignificant whitespace inside the JSON to reach size.
	if pad := size - len(s); pad > 0 {
		idx := strings.LastIndex(s, "\n  ]\n}\n")
		s = s[:idx] + strings.Repeat(" ", pad) + s[idx:]
	}
	return s
}

type largeFileFixture struct {
	content string
	lines   []string
}

func makeLargeFile(size int) largeFileFixture {
	var b strings.Builder
	lines := []string{}
	i := 0
	for b.Len() < size {
		line := fmt.Sprintf("%06d alpha beta gamma delta epsilon zeta eta theta iota kappa lambda café 😀 line=%d", i, i)
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(line)
		lines = append(lines, line)
		i++
	}
	content := b.String()
	if len(content) > size {
		content = content[:size]
		for len(content) > 0 && !utf8.ValidString(content) {
			content = content[:len(content)-1]
		}
	}
	// Recompute lines from the final content so patch/edit selections exist.
	lines = strings.Split(content, "\n")
	return largeFileFixture{content: content, lines: lines}
}

func buildPatch(path string, f largeFileFixture, hunks int) string {
	var b strings.Builder
	b.WriteString("*** Begin Patch\n*** Update File: ")
	b.WriteString(path)
	b.WriteString("\n")
	n := len(f.lines)
	for h := 0; h < hunks; h++ {
		idx := (n * (h + 1)) / (hunks + 1)
		if idx <= 0 {
			idx = 1
		}
		if idx >= n {
			idx = n - 1
		}
		oldLine := f.lines[idx]
		newLine := fmt.Sprintf("PATCHED_%02d %s", h, strings.TrimSpace(oldLine))
		b.WriteString("@@\n-")
		b.WriteString(oldLine)
		b.WriteString("\n+")
		b.WriteString(newLine)
		b.WriteString("\n")
	}
	b.WriteString("*** End Patch")
	return b.String()
}
