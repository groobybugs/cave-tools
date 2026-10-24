package httpdecode

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// decoderFixture is one shared Content-Encoding case. decoded is the raw body
// after decoding (base64); error is the transport error Node reports instead.
type decoderFixture struct {
	Name     string `json:"name"`
	Encoding string `json:"encoding"`
	Body     string `json:"body"`
	Decoded  string `json:"decoded"`
	Error    string `json:"error"`
}

func loadDecoderFixtures(t *testing.T) (cases, knownGaps []decoderFixture) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "content-encoding.json"))
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	var file struct {
		Cases     []decoderFixture `json:"cases"`
		KnownGaps []decoderFixture `json:"knownGaps"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return file.Cases, file.KnownGaps
}

// decodeFixture runs one case through the package API.
func decodeFixture(t *testing.T, fixture decoderFixture) ([]byte, error) {
	t.Helper()
	body, err := base64.StdEncoding.DecodeString(fixture.Body)
	if err != nil {
		t.Fatalf("%s body: %v", fixture.Name, err)
	}
	header := http.Header{}
	if fixture.Encoding != "" {
		header.Set("Content-Encoding", fixture.Encoding)
	}
	codings, err := ContentEncodings(header)
	if err != nil {
		return nil, err
	}
	reader := io.Reader(bytes.NewReader(body))
	closeDecoder := func() {}
	if len(codings) > 0 {
		reader, closeDecoder, err = DecodedBody(reader, codings)
		if err != nil {
			return nil, err
		}
	}
	defer closeDecoder()
	decoded, err := io.ReadAll(reader)
	if err != nil && len(codings) > 0 {
		// The tool layer reports any decode failure as "terminated".
		return nil, ErrTerminated
	}
	return decoded, err
}

// TestDecodeFixtures replays the shared decoder corpus. Errors are compared by
// message because that is what the tool layer surfaces.
func TestDecodeFixtures(t *testing.T) {
	cases, _ := loadDecoderFixtures(t)
	for _, fixture := range cases {
		t.Run(fixture.Name, func(t *testing.T) {
			decoded, err := decodeFixture(t, fixture)
			if fixture.Error != "" {
				if err == nil {
					t.Fatalf("error = nil, want %q (decoded %q)", fixture.Error, decoded)
				}
				if err.Error() != fixture.Error {
					t.Fatalf("error = %q, want %q", err, fixture.Error)
				}
				return
			}
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			want, decodeErr := base64.StdEncoding.DecodeString(fixture.Decoded)
			if decodeErr != nil {
				t.Fatalf("%s decoded: %v", fixture.Name, decodeErr)
			}
			if !bytes.Equal(decoded, want) {
				t.Fatalf("decoded = %q, want %q", decoded, want)
			}
		})
	}
}

// TestDecodeKnownGaps pins the remaining transport differences: a body Go
// cannot decode fails as "terminated" where Node returns decoded bytes.
func TestDecodeKnownGaps(t *testing.T) {
	_, gaps := loadDecoderFixtures(t)
	for _, fixture := range gaps {
		t.Run(fixture.Name, func(t *testing.T) {
			decoded, err := decodeFixture(t, fixture)
			if err == nil {
				t.Fatalf("error = nil (decoded %q); gap closed? update the corpus", decoded)
			}
			if err.Error() != ErrTerminated.Error() {
				t.Fatalf("error = %q, want %q", err, ErrTerminated)
			}
		})
	}
}
