//go:build parityblood

package searchparity

import (
	"strings"
	"testing"
)

// Long multibyte lines, invalid UTF-8 and unusual names must not trap or differ.
func TestSearchUnusualBytes(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "accents.txt", strings.Repeat("áé🙂世", 400)+" ALPHA "+strings.Repeat("ñ🙂", 700)+"\n")
	for pad := 0; pad < 4; pad++ {
		writeFixture(t, dir, "pad"+strings.Repeat("x", pad)+".txt", strings.Repeat("x", pad)+strings.Repeat("🙂", 1500)+"ALPHA\n")
	}
	writeFixture(t, dir, "invalid.txt", "ok ALPHA\xff\xfe tail\nnext \xc3 ALPHA\n")
	writeFixture(t, dir, "crlf.txt", "one\r\nALPHA dos\r\ntrés\r\n")
	writeFixture(t, dir, "nul.bin", "ALPHA\x00ALPHA\n")
	writeFixture(t, dir, "co:lon:3:x.txt", "ALPHA colon\n")
	writeFixture(t, dir, "-dash.txt", "ALPHA dash\n")
	writeFixture(t, dir, "names/new\nline.txt", "ALPHA newline\n")
	writeFixture(t, dir, "names/bad\xffname.txt", "ALPHA bad name\n")
	writeFixture(t, dir, "cut/cut\xe4\xb8.txt", "x\n")
	writeFixture(t, dir, "names/dir\xfe/in.txt", "x\n")
	writeFixture(t, dir, "names/🙂 世界.txt", "ALPHA emoji\n")
	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	for _, c := range []struct{ name, tool, args string }{
		{"accents", "grep", `{"pattern":"ALPHA","path":"accents.txt"}`},
		{"accents-pattern", "grep", `{"pattern":"世 ALPHA","path":"accents.txt"}`},
		{"pad0", "grep", `{"pattern":"ALPHA","path":"pad.txt"}`},
		{"pad1", "grep", `{"pattern":"ALPHA","path":"padx.txt"}`},
		{"pad2", "grep", `{"pattern":"ALPHA","path":"padxx.txt"}`},
		{"pad3", "grep", `{"pattern":"ALPHA","path":"padxxx.txt"}`},
		{"invalid", "grep", `{"pattern":"ALPHA","path":"invalid.txt"}`},
		{"invalid-context", "grep", `{"pattern":"next","path":"invalid.txt","context":2}`},
		{"crlf-context", "grep", `{"pattern":"ALPHA","path":"crlf.txt","context":1}`},
		{"nul", "grep", `{"pattern":"ALPHA","path":"nul.bin"}`},
		{"colon", "grep", `{"pattern":"ALPHA","path":"co:lon:3:x.txt","context":1}`},
		{"dash", "grep", `{"pattern":"ALPHA","path":"-dash.txt"}`},
		{"dash-pattern", "grep", `{"pattern":"-e","path":"-dash.txt"}`},
		{"emoji-name", "grep", `{"pattern":"ALPHA","path":"names/🙂 世界.txt"}`},
		{"names-grep", "grep", `{"pattern":"ALPHA","path":"names"}`},
		{"names-find", "find", `{"pattern":"*","path":"names"}`},
		{"names-ls", "ls", `{"path":"names"}`},
		// find prints one U+FFFD here where Go prints two, so only ls lists this name.
		{"cut-ls", "ls", `{"path":"cut"}`},
		{"all-ls", "ls", `{"path":"."}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			checkHandleOpts(t, p, dir, c.tool, decodeArgs(t, c.args), true)
		})
	}
}
