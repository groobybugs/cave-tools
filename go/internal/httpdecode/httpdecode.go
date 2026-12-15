// Package httpdecode reproduces Node fetch (undici) response body decoding for
// `Content-Encoding`. It is shared by the webfetch and websearch tools so their
// transport behavior cannot drift apart.
package httpdecode

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/andybalholm/brotli"
)

// MaxContentEncodings is undici's cap on stacked Content-Encoding codings.
const MaxContentEncodings = 5

var (
	// ErrFetchFailed is undici's rejection of an over-stacked encoding list.
	ErrFetchFailed = errors.New("fetch failed")
	// ErrTerminated is the TypeError undici raises when a decoder fails.
	ErrTerminated = errors.New("terminated")
)

// ContentEncodings parses the Content-Encoding header into codings in the order
// they were applied, or nil when the body must pass through unchanged.
//
// Node's fetch rejects more than five codings before it exposes the response.
// A coding it cannot decode (identity, an empty token or an unknown token)
// makes it skip decoding entirely instead of failing.
func ContentEncodings(header http.Header) ([]string, error) {
	value := strings.TrimSpace(strings.Join(header.Values("Content-Encoding"), ","))
	if value == "" {
		return nil, nil
	}
	tokens := strings.Split(value, ",")
	if len(tokens) > MaxContentEncodings {
		return nil, ErrFetchFailed
	}
	codings := make([]string, 0, len(tokens))
	for _, token := range tokens {
		switch coding := strings.ToLower(strings.TrimSpace(token)); coding {
		case "gzip", "x-gzip", "deflate", "br", "zstd":
			codings = append(codings, coding)
		default:
			return nil, nil
		}
	}
	return codings, nil
}

// tolerantReader matches Node's streaming decoders: a body cut before the
// trailer yields the decompressed prefix without an error, while checksum,
// header and Brotli format errors still fail the read as "terminated".
type tolerantReader struct {
	reader io.Reader
}

func (reader *tolerantReader) Read(buffer []byte) (int, error) {
	count, err := reader.reader.Read(buffer)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = io.EOF
	}
	return count, err
}

// tolerantBrotliReader matches Node's Brotli decoder: a truncated stream yields
// its decompressed prefix, and bytes after the end of the stream (including a
// second stream) are ignored rather than reported as an error.
type tolerantBrotliReader struct {
	reader *brotli.Reader
}

// brotliExcessiveInputMessage pins the unexported error from
// github.com/andybalholm/brotli v1.2.7 (`reader.go: errExcessiveInput`). It is
// returned when a stream ends with bytes left over in the same read.
// TestBrotliExcessiveInputMessage fails if a dependency upgrade renames it.
const brotliExcessiveInputMessage = "brotli: excessive input"

func (reader *tolerantBrotliReader) Read(buffer []byte) (int, error) {
	count, err := reader.reader.Read(buffer)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return count, io.EOF
	}
	// The sentinel is unexported, so the pinned message is the only signal.
	if err != nil && err.Error() == brotliExcessiveInputMessage {
		return count, io.EOF
	}
	return count, err
}

// DecodedBody wraps a response body with the decoders for the codings, applying
// them in reverse order because the last coding was applied last. An empty
// coding list returns the body unchanged.
func DecodedBody(body io.Reader, codings []string) (io.Reader, func(), error) {
	reader := body
	closers := make([]func(), 0, len(codings))
	closeAll := func() {
		for index := len(closers) - 1; index >= 0; index-- {
			closers[index]()
		}
	}
	for index := len(codings) - 1; index >= 0; index-- {
		decoded, closeFn, err := decodeLayer(reader, codings[index])
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		reader = decoded
		closers = append(closers, closeFn)
	}
	return reader, closeAll, nil
}

// decodeLayer wraps a body with the decoder for one Content-Encoding coding.
func decodeLayer(body io.Reader, encoding string) (io.Reader, func(), error) {
	switch encoding {
	case "gzip", "x-gzip":
		buffered := bufio.NewReader(body)
		header, _ := buffered.Peek(2)
		reader, err := gzip.NewReader(buffered)
		if err != nil {
			// Node treats an empty or incomplete gzip header as an empty body,
			// but a full header whose magic bytes are wrong fails the stream.
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				if len(header) >= 2 && !isGzipHeader(header) {
					return nil, nil, ErrTerminated
				}
				return strings.NewReader(""), func() {}, nil
			}
			return nil, nil, ErrTerminated
		}
		return &tolerantReader{reader: reader}, func() { _ = reader.Close() }, nil
	case "deflate":
		buffered := bufio.NewReader(body)
		header, _ := buffered.Peek(2)
		if isZlibHeader(header) {
			reader, err := zlib.NewReader(buffered)
			if err != nil {
				return nil, nil, ErrTerminated
			}
			tolerant := &tolerantReader{reader: reader}
			return tolerant, func() { _ = reader.Close() }, nil
		}
		// HTTP "deflate" is zlib-wrapped by the spec, but raw DEFLATE is
		// common; Node's fetch accepts both. Like gzip, a truncated stream
		// yields its decompressed prefix without an error.
		reader := flate.NewReader(buffered)
		return &tolerantReader{reader: reader}, func() { _ = reader.Close() }, nil
	case "br":
		return &tolerantBrotliReader{reader: brotli.NewReader(body)}, func() {}, nil
	case "zstd":
		// Node 24 undici decodes zstd; Go has no zstd decoder (no dependency
		// was approved). Returning the compressed bytes as text would be
		// garbage, so fail the read as "terminated" - the same error undici
		// reports for a corrupt zstd stream. An empty body stays empty, which
		// also matches undici. See known-gaps.md for the remaining difference.
		return &zstdUnsupportedReader{body: body}, func() {}, nil
	default:
		return body, func() {}, nil
	}
}

// zstdUnsupportedReader fails on the first byte of a body Go cannot decode.
// Waiting for a byte (instead of failing at construction) keeps an empty body
// empty and preserves the transport's own timeout error. The failure is sticky
// because callers may probe the reader and retry the read.
type zstdUnsupportedReader struct {
	body   io.Reader
	failed bool
}

func (reader *zstdUnsupportedReader) Read(buffer []byte) (int, error) {
	if reader.failed {
		return 0, ErrTerminated
	}
	count, err := reader.body.Read(buffer)
	if count > 0 {
		reader.failed = true
		return 0, ErrTerminated
	}
	return 0, err
}

// isGzipHeader recognizes the gzip magic bytes (RFC 1952).
func isGzipHeader(header []byte) bool {
	return len(header) >= 2 && header[0] == 0x1F && header[1] == 0x8B
}

// isZlibHeader recognizes the two-byte zlib wrapper (RFC 1950).
func isZlibHeader(header []byte) bool {
	if len(header) < 2 {
		return false
	}
	cmf, flg := header[0], header[1]
	return cmf&0x0F == 8 && (uint16(cmf)<<8|uint16(flg))%31 == 0
}
