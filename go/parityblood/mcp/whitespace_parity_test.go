//go:build parityblood

package server

import (
	"math/rand"
	"strings"
	"testing"
)

// JSON allows whitespace around every token; clients such as Python's json module
// put a space after each comma and colon.
func TestMCPWhitespaceBetweenTokens(t *testing.T) {
	pair := newMCPPair(t, nil)
	pair.initLegacy("2025-06-18")
	for _, raw := range []string{
		`{"jsonrpc": "2.0", "id": 1, "method": "ping"}`,
		"{ \"jsonrpc\" : \"2.0\" ,\t\"id\" : 2 , \"method\" : \"ping\" }",
		"{\n  \"jsonrpc\": \"2.0\",\r\n  \"id\": 3,\n  \"method\": \"ping\"\n}",
		`{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": {"name": "cave__bash", "arguments": {"text": "a, b", "mode": "echo", "nested": [1, {"a": 1, "b": [ ]}, { }]}}}`,
	} {
		pair.step(raw)
	}
	pair.finishClean()
}

func TestMCPRandomWhitespace(t *testing.T) {
	rng := rand.New(rand.NewSource(20261223))
	pair := newMCPPair(t, nil)
	pair.initLegacy("2025-06-18")
	for i := 0; i < 300; i++ {
		compact := `{"jsonrpc":"2.0","id":` + strings.Repeat("1", 1+i%9) + `,"method":"ping","params":{"_meta":{"a":[1,{"b":"x, y:{}"},[]],"c":{}}}}`
		pair.step(spaceTokens(rng, compact))
	}
	pair.finishClean()
}

func spaceTokens(rng *rand.Rand, compact string) string {
	spaces := []string{"", "", " ", "\t", "\r\n", "\n  "}
	var b strings.Builder
	inString := false
	for _, r := range compact {
		structural := !inString && strings.ContainsRune("{}[]:,", r)
		if structural && b.Len() > 0 {
			b.WriteString(spaces[rng.Intn(len(spaces))])
		}
		b.WriteRune(r)
		if structural && b.Len() < len(compact)*8 && r != '}' {
			b.WriteString(spaces[rng.Intn(len(spaces))])
		}
		if r == '"' {
			inString = !inString
		}
	}
	return b.String()
}
