//go:build parityblood

package searchparity

import "testing"

// TestFindInvalidUTF8NamesParity pins the Go-style UTF-8 replacement in
// cave__find: Go keeps raw filename bytes and encoding/json replaces every
// invalid byte with U+FFFD (so a truncated 4-byte sequence becomes three
// replacements). Blood used to go through std.text.from_utf8_lossy and print
// one replacement per maximal ill-formed subpart.
func TestFindInvalidUTF8NamesParity(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "cut\xe4\xb8.txt", "x\n")
	writeFixture(t, dir, "trunc4\xf0\x9f\x98.txt", "x\n")
	writeFixture(t, dir, "over\xc0.txt", "x\n")
	writeFixture(t, dir, "cont\x80.txt", "x\n")
	writeFixture(t, dir, "surrogate\xed\xa0\x80.txt", "x\n")
	writeFixture(t, dir, "valid-\u00e9.txt", "x\n")

	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	checkHandleOpts(t, p, dir, "find", decodeArgs(t, `{"pattern":"*","path":"."}`), true)
	checkHandleOpts(t, p, dir, "find", decodeArgs(t, `{"pattern":"cut*","path":"."}`), true)
}
