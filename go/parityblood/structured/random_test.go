//go:build parityblood

package structuredparity

import (
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

const randomSeed int64 = 0x5eed57c0

var jsonKeyPool = []string{
	"a", "b", "c", "name", "version", "status", "error", "errors", "message",
	"stack", "warning", "detail", "metadata", "spec", "items", "state", "Id",
	"Arn", "Status", "fields", "value", "count", "ok", "...", "",
}

var jsonNumberPool = []string{
	"0", "-0", "1", "-1", "42", "3.14", "0.1", "1e21", "1e20", "1e-6", "1e-7",
	"1.5e300", "1e400", "-1e400", "5e-324", "9007199254740993",
	"123456789012345678901234567890", "0.000001", "-0.000001",
}

func genRandomStringLiteral(r *rand.Rand) string {
	var b strings.Builder
	b.WriteByte('"')
	n := r.Intn(14)
	for i := 0; i < n; i++ {
		switch r.Intn(18) {
		case 0:
			b.WriteString("a")
		case 1:
			b.WriteString("Z")
		case 2:
			b.WriteString("9")
		case 3:
			b.WriteString(`\"`)
		case 4:
			b.WriteString(`\\`)
		case 5:
			b.WriteString(`\n`)
		case 6:
			b.WriteString(`\t`)
		case 7:
			b.WriteString(`\u00e9`)
		case 8:
			b.WriteString(`\ud83d\ude00`)
		case 9:
			b.WriteString(`\ud800`)
		case 10:
			b.WriteString(`\u0001`)
		case 11:
			b.WriteString("é")
		case 12:
			b.WriteString("😀")
		case 13:
			b.WriteString("<>&")
		case 14:
			b.WriteString("error")
		case 15:
			b.WriteString(" ")
		case 16:
			b.WriteString(`\/`)
		default:
			b.WriteString("x")
		}
	}
	b.WriteByte('"')
	return b.String()
}

func genRandomKeyLiteral(r *rand.Rand) string {
	if r.Intn(3) == 0 {
		return genRandomStringLiteral(r)
	}
	pool := jsonKeyPool[r.Intn(len(jsonKeyPool))]
	key, _ := jsonMarshalString(pool)
	return key
}

func jsonMarshalString(s string) (string, error) {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range s {
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, c)
			} else {
				b.WriteRune(c)
			}
		}
	}
	b.WriteByte('"')
	return b.String(), nil
}

func genRandomJSON(r *rand.Rand, depth int, b *strings.Builder, pretty bool, indent int) {
	writeIndent := func(d int) {
		if pretty {
			b.WriteByte('\n')
			b.WriteString(strings.Repeat("  ", d))
		}
	}
	choice := r.Intn(10)
	if depth >= 4 {
		choice = r.Intn(5)
	}
	switch {
	case choice == 0:
		b.WriteString("null")
	case choice == 1:
		if r.Intn(2) == 0 {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case choice == 2 || choice == 3 || choice == 4:
		if r.Intn(5) == 0 {
			// deliberately long-ish string
			s, _ := jsonMarshalString(strings.Repeat("q", 180+r.Intn(60)))
			b.WriteString(s)
		} else if r.Intn(5) == 0 {
			b.WriteString(`"` + strings.Repeat("y", 205) + `"`)
		} else {
			b.WriteString(genRandomStringLiteral(r))
		}
	case choice <= 6:
		b.WriteString(jsonNumberPool[r.Intn(len(jsonNumberPool))])
	case choice == 7 || choice == 8:
		n := r.Intn(8)
		b.WriteByte('[')
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			if pretty {
				writeIndent(indent + 1)
			}
			genRandomJSON(r, depth+1, b, pretty, indent+1)
		}
		if pretty && n > 0 {
			writeIndent(indent)
		}
		b.WriteByte(']')
	default:
		n := r.Intn(12)
		b.WriteByte('{')
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			if pretty {
				writeIndent(indent + 1)
			}
			b.WriteString(genRandomKeyLiteral(r))
			b.WriteByte(':')
			if pretty {
				b.WriteByte(' ')
			}
			genRandomJSON(r, depth+1, b, pretty, indent+1)
		}
		if pretty && n > 0 {
			writeIndent(indent)
		}
		b.WriteByte('}')
	}
}

func genRandomJSONInput(r *rand.Rand) string {
	var b strings.Builder
	pretty := r.Intn(4) != 0
	// Top-level array of random values to often clear the 50-line gate.
	n := 1 + r.Intn(8)
	b.WriteByte('[')
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		if pretty {
			b.WriteByte('\n')
			b.WriteString("  ")
		}
		genRandomJSON(r, 1, &b, pretty, 1)
	}
	if pretty {
		b.WriteByte('\n')
	}
	b.WriteByte(']')
	text := b.String()
	if r.Intn(2) == 0 {
		// add trailing whitespace/newlines (valid JSON, affects original line count)
		w := r.Intn(3)
		if w == 0 {
			text += strings.Repeat("\n", 45+r.Intn(20))
		} else if w == 1 {
			text += "   \n\n"
		}
	}
	// Occasionally corrupt JSON in varied ways.
	if r.Intn(20) == 0 && len(text) > 4 {
		pos := r.Intn(len(text))
		switch r.Intn(3) {
		case 0:
			text = text[:pos] + text[pos+1:]
		case 1:
			text = text[:pos] + "," + text[pos:]
		default:
			text = text[:pos] + "x" + text[pos:]
		}
	}
	return text
}

func genRandomXMLInput(r *rand.Rand) string {
	var b strings.Builder
	ns := ""
	if r.Intn(4) == 0 {
		ns = ` xmlns="urn:test" xmlns:x="urn:x"`
	}
	b.WriteString("<?xml version=\"1.0\"?>\n")
	if r.Intn(4) == 0 {
		b.WriteString("<!-- generated -->\n")
	}
	b.WriteString("<root" + ns + ">\n")
	n := 1 + r.Intn(90)
	tag := "item"
	if r.Intn(3) == 0 {
		tag = "row"
	}
	for i := 0; i < n; i++ {
		if r.Intn(10) == 0 {
			b.WriteString("  <!-- comment -->\n")
		}
		attr := ""
		if r.Intn(3) != 0 {
			if r.Intn(3) == 0 {
				attr = fmt.Sprintf(` id="a%d" status="bad"`, i)
			} else {
				attr = fmt.Sprintf(` id="a%d" status="ok"`, i)
			}
		}
		if r.Intn(8) == 0 {
			b.WriteString(fmt.Sprintf(`  <%s%s/>`, tag, attr))
			if r.Intn(3) == 0 {
				b.WriteString("\n")
			}
			continue
		}
		b.WriteString(fmt.Sprintf(`  <%s%s>`, tag, attr))
		if r.Intn(2) == 0 {
			b.WriteString("\n")
			if r.Intn(5) == 0 {
				b.WriteString("    <desc>connection timeout or failure happened</desc>\n")
			} else {
				b.WriteString(fmt.Sprintf("    <title>Story %d</title>\n", i))
			}
			b.WriteString(fmt.Sprintf("  </%s>\n", tag))
		} else {
			b.WriteString(fmt.Sprintf("inline %d</%s>\n", i, tag))
		}
	}
	if r.Intn(2) == 0 {
		b.WriteString("  <empty/>\n")
	}
	b.WriteString("</root>")
	if r.Intn(5) == 0 {
		b.WriteString("\n")
	}
	return b.String()
}

func genRandomPlainInput(r *rand.Rand) string {
	var b strings.Builder
	switch r.Intn(4) {
	case 0:
		for i := 0; i < 50+r.Intn(30); i++ {
			b.WriteString(fmt.Sprintf("plain line %d\n", i))
		}
	case 1:
		b.WriteString("<?xml version=\"1.0\"?>\n")
		b.WriteString(strings.Repeat("no close tag here\n", 50))
	case 2:
		b.WriteString("{\n")
		b.WriteString(strings.Repeat("\"a\": 1,\n", 55))
		b.WriteString("\"z\": ")
	default:
		b.WriteString("<!DOCTYPE html>\n<html>\n")
		b.WriteString(strings.Repeat("<p>hi</p>\n", 55))
		b.WriteString("</html>")
	}
	return b.String()
}

func genRandomHint(r *rand.Rand) string {
	hints := []string{"", "ls", "docker inspect x", "docker ps", "npm ls", "cat package.json",
		"cat tsconfig.json", "kubectl get pods", "aws s3 ls", "DOCKER INSPECT", "KUBECTL", ""}
	if r.Intn(5) == 0 {
		s := strings.Builder{}
		n := r.Intn(10)
		for i := 0; i < n; i++ {
			s.WriteByte(byte('a' + r.Intn(26)))
		}
		return s.String()
	}
	return hints[r.Intn(len(hints))]
}

func TestRandomSeededCompressParity(t *testing.T) {
	r := rand.New(rand.NewSource(randomSeed))
	t.Logf("seed=%d", randomSeed)
	const total = 2400
	const batch = 200
	for start := 0; start < total; start += batch {
		end := start + batch
		if end > total {
			end = total
		}
		cases := make([]compressCase, 0, end-start)
		for i := start; i < end; i++ {
			var text string
			switch i % 5 {
			case 0, 1, 2:
				text = genRandomJSONInput(r)
			case 3:
				text = genRandomXMLInput(r)
			default:
				if r.Intn(2) == 0 {
					text = genRandomXMLInput(r)
				} else {
					text = genRandomPlainInput(r)
				}
			}
			env := map[string]string{}
			if r.Intn(10) == 0 {
				env["CAVE_TOOLS_STRUCTURED_COMPRESSION"] = "off"
			} else {
				env["CAVE_TOOLS_STRUCTURED_COMPRESSION"] = []string{"on", "ON", "", "off "}[r.Intn(4)]
			}
			cases = append(cases, compressCase{
				label: fmt.Sprintf("random-%d", i),
				text:  text,
				hint:  genRandomHint(r),
				env:   env,
			})
		}
		assertCompressBatch(t, cases)
	}
}

func TestRandomSeededEnabledParity(t *testing.T) {
	r := rand.New(rand.NewSource(randomSeed + 17))
	const total = 1200
	const batch = 200
	values := []string{"off", "on", "OFF", "", "off ", " off", "true", "0"}
	for start := 0; start < total; start += batch {
		end := start + batch
		if end > total {
			end = total
		}
		reqs := make([]probeRequest, 0, end-start)
		envs := make([]map[string]string, 0, end-start)
		for i := start; i < end; i++ {
			env := map[string]string{}
			if r.Intn(4) != 0 {
				env["CAVE_TOOLS_STRUCTURED_COMPRESSION"] = values[r.Intn(len(values))]
			}
			if r.Intn(3) == 0 {
				env["OTHER"] = strconv.Itoa(r.Intn(100))
			}
			envs = append(envs, env)
			args := map[string]any{"env": env}
			reqs = append(reqs, probeRequest{Fn: "is_enabled", Args: args})
		}
		replies := runProbeLines(t, reqs)
		for i := start; i < end; i++ {
			want := refEnabled(envs[i-start])
			got := probeBoolReply(t, replies[i-start])
			if got != want {
				t.Fatalf("random enabled %d env=%v: Go=%v Blood=%v", i, envs[i-start], want, got)
			}
		}
	}
}
