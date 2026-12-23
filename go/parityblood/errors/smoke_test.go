//go:build parityblood

package errorsparity

import "testing"

func TestSmoke(t *testing.T) {
	r := runProbe(t, "classify_soft_reason_code", map[string]any{"tool": "cave__ls", "text": "Path not found"})
	if mustStr(t, r) != "not_found" {
		t.Fatalf("bad result %s", r.Result)
	}
	if goOrcaRedactSecrets("Authorization: Bearer supersecret123456") != "Authorization: Bearer [REDACTED:Bearer token]" {
		t.Fatal("linkname redact mismatch")
	}
	old := goAutoFlushDisabledForTests
	goAutoFlushDisabledForTests = true
	if !goAutoFlushDisabledForTests {
		t.Fatal("linkname var failed")
	}
	goAutoFlushDisabledForTests = old
}
