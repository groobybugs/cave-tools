package httpdecode

import (
	"bytes"
	"encoding/base64"
	"io"
	"testing"

	"github.com/andybalholm/brotli"
)

// TestBrotliExcessiveInputMessage pins the unexported brotli error message that
// tolerantBrotliReader matches by string. If andybalholm/brotli renames
// errExcessiveInput, this test fails instead of silently losing tolerance for
// trailing bytes after a Brotli stream.
func TestBrotliExcessiveInputMessage(t *testing.T) {
	cases, _ := loadDecoderFixtures(t)
	var fixture *decoderFixture
	for index := range cases {
		if cases[index].Name == "br trailing junk" {
			fixture = &cases[index]
			break
		}
	}
	if fixture == nil {
		t.Fatal("fixture row \"br trailing junk\" missing from the shared corpus")
	}
	body, err := base64.StdEncoding.DecodeString(fixture.Body)
	if err != nil {
		t.Fatalf("body: %v", err)
	}
	if _, err := io.ReadAll(brotli.NewReader(bytes.NewReader(body))); err == nil {
		t.Fatalf("brotli accepted trailing junk; expected %q", brotliExcessiveInputMessage)
	} else if err.Error() != brotliExcessiveInputMessage {
		t.Fatalf("andybalholm/brotli changed errExcessiveInput to %q; update tolerantBrotliReader and this pin", err)
	}
}
