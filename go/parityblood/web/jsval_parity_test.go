//go:build parityblood

package webparity

import "testing"

// TestWebfetchTimeoutJSNumberParity drives Number(args.timeout) through
// cave__webfetch for the numeric literals whose JS/Go conversion used to differ:
// overflow ("1e999" must be Infinity, not NaN), underflow, radix text above u64
// and signed radix text.
func TestWebfetchTimeoutJSNumberParity(t *testing.T) {
	server := newFetchServer(t)
	url := server.URL + "/text"
	values := []any{
		"1e999", "-1e999", "+1e999", "1e-999", "-1e-999",
		"0x10", "0xffffffffffffffff", "0x10000000000000000", "0x10000000000000001", "0x+10",
		"0o10", "0o2000000000000000000000", "0o+10",
		"0b10", "0b10000000000000000000000000000000000000000000000000000000000000000", "0b+10",
		" \uFEFF5\uFEFF ", "\u00855", "5\u0085", "Infinity", "-Infinity", "2e-324", "5e-324",
		"1_000", "1,000", "abc", "", " ",
	}
	for _, value := range values {
		args := map[string]any{"timeout": value}
		wantText, wantError := webfetchGo(t, url, args)
		gotText, gotError := probeToolResult(t, "webfetch_handler", map[string]any{
			"args": map[string]any{"url": url, "redact_secrets": false, "timeout": value},
			"env":  map[string]string{},
		})
		if gotError != wantError {
			t.Fatalf("timeout=%v isError = %v, want %v: %q", value, gotError, wantError, gotText)
		}
		if gotText != wantText {
			t.Fatalf("timeout=%v text = %q, want %q", value, gotText, wantText)
		}
	}

	// WebFetchInput.timeout from webfetch.parseInput (Go: numberFromString ->
	// reject NaN/Inf/<=0, min(Trunc(n), 120)), pinned for the same literals.
	timeouts := []struct {
		value string
		want  int
	}{
		{"1e999", 30}, {"-1e999", 30}, {"+1e999", 30},
		{"0xffffffffffffffff", 120}, {"0x10000000000000000", 30}, {"0x10000000000000001", 30}, {"0x+10", 30},
		{"0o2000000000000000000000", 30}, {"0o10", 8},
		{"0b10000000000000000000000000000000000000000000000000000000000000000", 30},
		{"0x10", 16}, {" \uFEFF5\uFEFF ", 5}, {"\u00855", 30},
		{"Infinity", 30}, {"-Infinity", 30}, {"1e-999", 30}, {"2e-324", 30},
		{"5e-324", 0}, {"abc", 30}, {"", 30}, {" ", 30},
	}
	for _, tc := range timeouts {
		got := probeValue[map[string]any](t, "parse_input", map[string]any{
			"url": "http://example.com", "timeout": tc.value,
		})
		gotTimeout := int(got["timeout"].(float64))
		if gotTimeout != tc.want {
			t.Fatalf("parse_input timeout=%q got %d want %d (%v)", tc.value, gotTimeout, tc.want, got)
		}
	}
}
