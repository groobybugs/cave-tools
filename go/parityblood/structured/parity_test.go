//go:build parityblood

package structuredparity

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

type compressCase struct {
	label string
	text  string
	hint  string
	env   map[string]string
}

func assertCompressBatch(t *testing.T, cases []compressCase) {
	t.Helper()
	if len(cases) == 0 {
		return
	}
	reqs := make([]probeRequest, len(cases))
	for i, c := range cases {
		reqs[i] = compressRequest(c.text, c.hint, c.env)
	}
	replies := runProbeLines(t, reqs)
	for i, c := range cases {
		want, wantHit := refCompress(c.text, c.hint, c.env)
		got, gotHit := probeCompressReply(t, replies[i])
		if gotHit != wantHit || got != want {
			t.Fatalf("%s: mismatch\ninput=%q hint=%q env=%v\nGo: hit=%v len=%d %q\nBlood: hit=%v len=%d %q",
				c.label, clip(c.text), c.hint, c.env, wantHit, len(want), clipLong(want), gotHit, len(got), clipLong(got))
		}
	}
}

func structuredJSONFixture() string {
	bigValue := strings.Repeat("x", 250)
	manyItems := make([]any, 0, 10)
	for i := 0; i < 10; i++ {
		manyItems = append(manyItems, map[string]any{"idx": i, "value": bigValue})
	}
	type nested struct {
		Metadata map[string]any `json:"metadata"`
		Spec     map[string]any `json:"spec"`
		Status   map[string]any `json:"status"`
		Items    []any          `json:"items"`
		Extra1   string         `json:"extra1"`
		Extra2   string         `json:"extra2"`
		Extra3   string         `json:"extra3"`
		Extra4   string         `json:"extra4"`
		Extra5   string         `json:"extra5"`
		Idx      int            `json:"idx"`
	}
	rows := make([]nested, 0, 60)
	for i := 0; i < 60; i++ {
		rows = append(rows, nested{
			Metadata: map[string]any{"name": "demo", "version": 1},
			Spec:     map[string]any{"replicas": 3, "image": "demo:1.0"},
			Status:   map[string]any{"ready": true, "conditions": []any{"ok", "ok", "ok"}},
			Items:    manyItems,
			Extra1:   "filler1",
			Extra2:   "filler2",
			Extra3:   "filler3",
			Extra4:   "filler4",
			Extra5:   "filler5",
			Idx:      i,
		})
	}
	wrapped, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		panic(err)
	}
	return string(wrapped)
}

func xmlNamespaceFixture() string {
	lines := []string{`<?xml version="1.0" encoding="UTF-8"?>`, `<root xmlns="http://example.com/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">`}
	for i := 0; i < 60; i++ {
		lines = append(lines, fmt.Sprintf("  <item>n%d</item>", i))
	}
	lines = append(lines, "</root>")
	return strings.Join(lines, "\n")
}

func xmlRSSFixture() string {
	rss := []string{`<?xml version="1.0"?>`, `<rss version="2.0">`, `  <channel>`, `    <title>Feed</title>`}
	for i := 1; i <= 30; i++ {
		rss = append(rss, fmt.Sprintf(`    <item id="a%d" status="ok">`, i))
		rss = append(rss, fmt.Sprintf("      <title>Story %d</title>", i))
		if i == 15 {
			rss = append(rss, `      <desc>connection timeout while fetching upstream.</desc>`)
		} else {
			rss = append(rss, fmt.Sprintf("      <desc>Routine summary text for item %d.</desc>", i))
		}
		rss = append(rss, `    </item>`)
	}
	rss = append(rss, `  </channel>`, `</rss>`)
	return strings.Join(rss, "\n")
}

func jsonErrorArrayFixture() string {
	results := []any{
		map[string]any{"name": "t1", "status": "passed"},
		map[string]any{"name": "t2", "status": "passed"},
		map[string]any{"name": "t3", "status": "passed"},
		map[string]any{"name": "t4", "status": "failed", "message": "assertion error: timeout"},
		map[string]any{"name": "t5", "status": "passed"},
	}
	noise := make([]string, 0, 60)
	for i := 0; i < 60; i++ {
		noise = append(noise, fmt.Sprintf("padding %d", i))
	}
	payload, err := json.MarshalIndent(map[string]any{"results": results, "noise": noise}, "", "  ")
	if err != nil {
		panic(err)
	}
	return string(payload)
}

func TestExistingGoCases(t *testing.T) {
	on := map[string]string{"CAVE_TOOLS_STRUCTURED_COMPRESSION": "on"}
	smallJSON, err := json.MarshalIndent(map[string]any{"a": 1, "b": 2, "c": []any{1, 2, 3}}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	wrapped := structuredJSONFixture()
	rss := xmlRSSFixture()
	rssCompressed := func() string {
		// second-pass idempotence check against a payload compressed by Go
		out, ok := refCompress(rss, "", on)
		if !ok {
			t.Fatal("reference failed to compress rss")
		}
		return out
	}()
	cases := []compressCase{
		{label: "json-semantic", text: wrapped, hint: "my-command", env: on},
		{label: "json-kubectl-hint", text: wrapped, hint: "kubectl get pods", env: on},
		{label: "json-small", text: string(smallJSON), hint: "echo", env: on},
		{label: "non-structured", text: strings.Repeat("not even close to JSON or XML\n", 60), hint: "ls", env: on},
		{label: "xml-namespaces", text: xmlNamespaceFixture(), hint: "", env: on},
		{label: "xml-rss", text: rss, hint: "", env: on},
		{label: "xml-rss-second-pass", text: rssCompressed, hint: "", env: on},
		{label: "json-error-array", text: jsonErrorArrayFixture(), hint: "", env: on},
	}
	assertCompressBatch(t, cases)
}

func TestBackgroundEnvParity(t *testing.T) {
	// Runs before any override is set in this process. The probe binary starts
	// without CAVE_TOOLS_STRUCTURED_COMPRESSION; each case passes it through the
	// process environment, matching Go's context.Background() lookup.
	for _, val := range []string{"", "off", "on", "OFF", "off "} {
		t.Setenv("CAVE_TOOLS_STRUCTURED_COMPRESSION", val)
		want := compression.IsStructuredCompressionEnabled(context.Background())
		reply := runProbeLinesEnv(t, []probeRequest{{Fn: "is_enabled", Args: map[string]any{"background": true}}}, []string{"CAVE_TOOLS_STRUCTURED_COMPRESSION=" + val})[0]
		got := probeBoolReply(t, reply)
		if got != want {
			t.Fatalf("background env %q: Go=%v Blood=%v", val, want, got)
		}
	}
}

func TestEdgeCases(t *testing.T) {
	on := map[string]string{"CAVE_TOOLS_STRUCTURED_COMPRESSION": "on"}
	off := map[string]string{"CAVE_TOOLS_STRUCTURED_COMPRESSION": "off"}
	upperOff := map[string]string{"CAVE_TOOLS_STRUCTURED_COMPRESSION": "OFF"}
	empty := map[string]string{}
	long200 := strings.Repeat("a", 200)
	long201 := strings.Repeat("b", 201)
	surrogateLong := strings.Repeat("\U0001F600", 101)                          // 202 UTF-16 units
	surrogateMid := strings.Repeat("\U0001F600", 99) + "x" + "\U0001F600" + "y" // prefix 200 cuts a pair

	// Build varied JSON inputs that clear the 50-line gate.
	var jsonLines strings.Builder
	jsonLines.WriteString("[\n")
	for i := 0; i < 55; i++ {
		if i > 0 {
			jsonLines.WriteString(",\n")
		}
		jsonLines.WriteString(fmt.Sprintf(`  {"z":%d,"a":"v%d","m":true,"long":"%s"}`, i, i, strings.Repeat("c", 220)))
	}
	jsonLines.WriteString("\n]\n")

	keyOrder := `[
  {"z": 1, "a": 2, "m": 3, "b": 4, "c": 5, "d": 6, "e": 7, "f": 8, "g": 9, "h": 10},
  {"z": 1, "a": 2, "m": 3, "b": 4, "c": 5, "d": 6, "e": 7, "f": 8, "g": 9, "h": 10}
]
` + strings.Repeat("// padding line\n", 48)
	// keyOrder isn't JSON (comments make it text); keep as a text edge case.

	dupKeys := `[
  {"b": 1, "a": 2, "b": 3, "a": 4, "...": 5, "x": 6, "y": 7, "z": 8, "q": 9, "r": 10},
  {"b": 1, "a": 2, "b": 3, "a": 4, "...": 5, "x": 6, "y": 7, "z": 8, "q": 9, "r": 10}
]` + strings.Repeat("\n", 50)

	numbers := `[` + strings.Repeat(`0,`, 55) + `1]`

	escapes := `[
  "line\nbreak\ttab\"quote\\slash\u00e9\ud83d\ude00\ud800lone",
  "` + strings.Repeat("u", 230) + `"]
` + strings.Repeat(" ", 3) + strings.Repeat("\n", 50)

	deep := "[\n"
	inner := strings.Repeat(`{"a":`, 10) + `1` + strings.Repeat(`}`, 10)
	for i := 0; i < 55; i++ {
		if i > 0 {
			deep += ",\n"
		}
		deep += "  " + inner
	}
	deep += "\n]\n"

	hintPayload := structuredJSONFixture()
	// XML edge cases.
	xmlAttrs := `<?xml version="1.0"?>
<root>
  <item id="a1" status="ok"><v>1</v></item>
  <item id="a2" status="ok"><v>2</v></item>
  <item id="a3" status="ok"><v>3</v></item>
  <item id="a4" status="ok"><v>4</v></item>
  <item id="a5" status="bad"><v>5</v></item>
  <item id="a6" status="ok"><v>6</v></item>
</root>`
	xmlAttrsTail := xmlAttrs + "\n" + strings.Repeat("<tail/>\n", 6)
	var xmlManyLines strings.Builder
	xmlManyLines.WriteString("<root>\n")
	for i := 0; i < 60; i++ {
		xmlManyLines.WriteString(fmt.Sprintf("  <row n=\"%d\">%d</row>\n", i, i))
	}
	xmlManyLines.WriteString("</root>")

	xmlMixed := `<?xml version="1.0"?>
<!DOCTYPE note SYSTEM "Note.dtd">
<!-- top comment -->
<root xmlns:foo="urn:x" xmlns="urn:y">
  <foo:child attr="v">
    <![CDATA[some <tag> text]]>
  </foo:child>
  <self attr="1"/>
  <inline><a>x</a></inline>
  <group>
    <item id="x1" status="ok"><sub>1</sub></item>
    <item id="x2" status="ok"><sub>2</sub></item>
    <item id="x3" status="ok"><sub>3</sub></item>
    <item id="x4" status="ok"><sub>4</sub></item>
    <item id="x5" status="ok"><sub>5</sub></item>
  </group>
</root>
` + strings.Repeat("<!-- pad -->\n", 44)

	xmlBadSplit := "<root>\n  <item\n  >value</item>\n" + strings.Repeat("<x/>\n", 60)
	xmlUnclosed := "<root>\n" + strings.Repeat("<item>v</item>\n", 60)
	xmlErrorAttr := `<root>
  <item error="boom">x</item>
  <item id="1">a</item>
  <item id="2">b</item>
  <item id="3">c</item>
  <item id="4">d</item>
  <item id="5">e</item>
</root>
` + strings.Repeat("<tail/>\n", 60)

	htmlDoc := "<!DOCTYPE html>\n<html>\n<body>\n" + strings.Repeat("  <p>hello</p>\n", 60) + "</body>\n</html>"
	truncatedJSON := "{\n" + strings.Repeat("  \"a\": 1,\n", 60) + "  \"z\":"
	truncatedEndingBracket := "[\n" + strings.Repeat("  {\"a\": 1},\n", 60) + "  2]"

	// Exactly three same-name siblings must not collapse (XML_RUN_MIN is 4);
	// the 50 <pad/> siblings supply the line-count/ratio gate.
	var xmlThreeRunB strings.Builder
	xmlThreeRunB.WriteString("<?xml version=\"1.0\"?>\n<root>\n  <group>\n")
	for i := 1; i <= 3; i++ {
		xmlThreeRunB.WriteString(fmt.Sprintf("    <item id=\"a%d\">%d</item>\n", i, i))
	}
	xmlThreeRunB.WriteString("  </group>\n")
	for i := 0; i < 50; i++ {
		xmlThreeRunB.WriteString("  <pad/>\n")
	}
	xmlThreeRunB.WriteString("</root>")

	xmlTextSmall := "<?xml version=\"1.0\"?>\n<a></a>"
	jsonText50 := strings.Repeat("{\"a\":1}\n", 50)
	jsonText51 := strings.Repeat("{\"a\":1}\n", 51)

	cases := []compressCase{
		{label: "json-long-string-201", text: jsonLines.String(), hint: "", env: on},
		{label: "json-key-order-not-json", text: keyOrder, hint: "", env: on},
		{label: "json-duplicate-keys", text: dupKeys, hint: "", env: on},
		{label: "json-numbers", text: numbers, hint: "", env: on},
		{label: "json-escapes", text: escapes, hint: "", env: on},
		{label: "json-deep", text: deep, hint: "", env: on},
		{label: "json-hint-docker-inspect", text: hintPayload, hint: "docker inspect abc", env: on},
		{label: "json-hint-docker-ps", text: hintPayload, hint: "docker ps", env: on},
		{label: "json-hint-npm-ls", text: hintPayload, hint: "npm ls --depth=0", env: on},
		{label: "json-hint-package-json", text: hintPayload, hint: "cat package.json", env: on},
		{label: "json-hint-tsconfig", text: hintPayload, hint: "cat tsconfig.json", env: on},
		{label: "json-hint-aws", text: hintPayload, hint: "AWS ec2 describe", env: on},
		{label: "json-hint-turkish-I", text: hintPayload, hint: "DOCKER \u0130NSPECT", env: on},
		{label: "json-hint-kelvin", text: hintPayload, hint: "\u212Aubectl", env: on},
		{label: "env-off-bypass", text: structuredJSONFixture(), hint: "kubectl", env: off},
		{label: "env-upper-off-is-on", text: structuredJSONFixture(), hint: "kubectl", env: upperOff},
		{label: "env-empty-is-on", text: structuredJSONFixture(), hint: "kubectl", env: empty},
		{label: "xml-attrs", text: xmlAttrs, hint: "", env: on},
		{label: "xml-attrs-tail", text: xmlAttrsTail, hint: "", env: on},
		{label: "xml-many-lines", text: xmlManyLines.String(), hint: "", env: on},
		{label: "xml-mixed", text: xmlMixed, hint: "", env: on},
		{label: "xml-bad-split", text: xmlBadSplit, hint: "", env: on},
		{label: "xml-unclosed", text: xmlUnclosed, hint: "", env: on},
		{label: "xml-error-attr", text: xmlErrorAttr, hint: "", env: on},
		{label: "xml-three-sibling-run", text: xmlThreeRunB.String(), hint: "", env: on},
		{label: "html-doctype", text: htmlDoc, hint: "", env: on},
		{label: "json-truncated-text", text: truncatedJSON, hint: "", env: on},
		{label: "json-truncated-bracket", text: truncatedEndingBracket, hint: "", env: on},
		{label: "xml-small", text: xmlTextSmall, hint: "", env: on},
		{label: "json-50-lines", text: jsonText50, hint: "", env: on},
		{label: "json-51-lines", text: jsonText51, hint: "", env: on},
	}
	// Additional number/string edge payloads: build JSON arrays with 60 elements
	// so compression kicks in and the retained number spelling is compared.
	numSpellings := []string{"0", "-0", "1e21", "1e-7", "1e-6", "123456789012345678901234567890", "1e400", "-1e400", "0.1", "1.2345678901234567", "5e-324", "1.7976931348623157e308"}
	for idx, spelling := range numSpellings {
		var b strings.Builder
		b.WriteString("[\n")
		for i := 0; i < 60; i++ {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString("  " + spelling)
		}
		b.WriteString("\n]")
		cases = append(cases, compressCase{label: fmt.Sprintf("json-number-%d-%s", idx, spelling), text: b.String(), hint: "", env: on})
	}
	// Unicode length boundaries.
	for idx, s := range []string{long200, long201, surrogateLong, surrogateMid} {
		var b strings.Builder
		b.WriteString("[\n")
		for i := 0; i < 60; i++ {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(fmt.Sprintf("  {\"i\":%d,\"s\":\"%s\"}", i, s))
		}
		b.WriteString("\n]")
		cases = append(cases, compressCase{label: fmt.Sprintf("json-utf16-%d", idx), text: b.String(), hint: "", env: on})
	}
	assertCompressBatch(t, cases)
}
