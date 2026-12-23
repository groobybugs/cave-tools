//go:build parityblood

package readparity

import (
	"path/filepath"
	"testing"
)

// TestReadOffsetLimitJSNumberParity drives Number(args.offset) and
// Number(args.limit) through cave__read for overflow, underflow, radix and
// whitespace edge text.
func TestReadOffsetLimitJSNumberParity(t *testing.T) {
	root := fixtureRoot(t)
	file := filepath.Join(root, "jsval.txt")
	mustWriteText(t, file, "one\ntwo\nthree\n")
	values := []any{
		"1e999", "-1e999", "+1e999", "1e-999", "-1e-999",
		"0x10", "0xffffffffffffffff", "0x10000000000000000", "0x+10",
		"0o10", "0o2000000000000000000000", "0o+10",
		"0b10", "0b10000000000000000000000000000000000000000000000000000000000000000", "0b+10",
		" \uFEFF2\uFEFF ", "\u00852", "2\u0085", "Infinity", "-Infinity", "5e-324", "2e-324",
		"1_000", "1,000", "abc", "", " ",
	}
	for _, value := range values {
		args := map[string]any{"file_path": file, "offset": value, "limit": value, "force": true}
		checkHandle(t, nil, args)
		args2 := map[string]any{"file_path": file, "offset": 1, "limit": value, "force": true}
		checkHandle(t, nil, args2)
	}
}
