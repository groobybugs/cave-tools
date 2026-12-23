//go:build parityblood

package codecsparity

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"math/rand"
	"net/http"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/groobybugs/cave-tools/go/internal/httpdecode"
)

func goDecode(values []string, body []byte) ([]byte, error) {
	header := http.Header{}
	for _, value := range values {
		header.Add("Content-Encoding", value)
	}
	codings, err := httpdecode.ContentEncodings(header)
	if err != nil {
		return nil, err
	}
	reader := io.Reader(bytes.NewReader(body))
	closeDecoder := func() {}
	if len(codings) > 0 {
		reader, closeDecoder, err = httpdecode.DecodedBody(reader, codings)
		if err != nil {
			return nil, err
		}
	}
	defer closeDecoder()
	decoded, err := io.ReadAll(reader)
	if err != nil && len(codings) > 0 {
		return nil, httpdecode.ErrTerminated
	}
	if err != nil {
		return nil, err
	}
	return decoded, nil
}

func goContentEncodings(values []string) (hasValue bool, codings []string, errText string) {
	header := http.Header{}
	for _, value := range values {
		header.Add("Content-Encoding", value)
	}
	result, err := httpdecode.ContentEncodings(header)
	if err != nil {
		return false, nil, err.Error()
	}
	if result == nil {
		return false, nil, ""
	}
	return true, result, ""
}

func gzipCompress(data []byte, name, comment string, extra []byte) []byte {
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	if name != "" || comment != "" || len(extra) > 0 {
		writer.Name = name
		writer.Comment = comment
		writer.Extra = extra
	}
	if _, err := writer.Write(data); err != nil {
		panic(err)
	}
	if err := writer.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

func zlibCompress(data []byte) []byte {
	var out bytes.Buffer
	writer := zlib.NewWriter(&out)
	if _, err := writer.Write(data); err != nil {
		panic(err)
	}
	if err := writer.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

func rawDeflate(data []byte) []byte {
	var out bytes.Buffer
	writer, err := flate.NewWriter(&out, flate.DefaultCompression)
	if err != nil {
		panic(err)
	}
	if _, err := writer.Write(data); err != nil {
		panic(err)
	}
	if err := writer.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

func brotliCompress(data []byte) []byte {
	return brotliCompressLevel(data, brotli.DefaultCompression)
}

func brotliCompressLevel(data []byte, level int) []byte {
	var out bytes.Buffer
	writer := brotli.NewWriterLevel(&out, level)
	if _, err := writer.Write(data); err != nil {
		panic(err)
	}
	if err := writer.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

type decodeCase struct {
	name   string
	values []string
	body   []byte
}

func probeDecodeCases(t *testing.T, cases []decodeCase) {
	t.Helper()
	requests := make([]probeRequest, len(cases))
	for i, c := range cases {
		values := c.values
		if values == nil {
			values = []string{}
		}
		requests[i] = probeRequest{
			Fn: "decode_http",
			Args: map[string]any{
				"values":   values,
				"body_hex": hex.EncodeToString(c.body),
			},
		}
	}
	responses := runProbe(t, nil, requests)
	for i, c := range cases {
		goOut, goErr := goDecode(c.values, c.body)
		response := responses[i]
		if goErr != nil {
			if response.OK {
				t.Errorf("%s: blood ok; go error %q", c.name, goErr.Error())
				continue
			}
			if response.Error != goErr.Error() {
				t.Errorf("%s: blood error %q, go error %q", c.name, response.Error, goErr.Error())
			}
			continue
		}
		if !response.OK {
			t.Errorf("%s: blood error %q, go decoded %x (values=%q body=%x)", c.name, response.Error, goOut, c.values, c.body)
			continue
		}
		var bloodHex string
		if err := json.Unmarshal(response.Value, &bloodHex); err != nil {
			t.Fatalf("%s: probe value: %v", c.name, err)
		}
		if bloodHex != hex.EncodeToString(goOut) {
			t.Errorf("%s: blood decoded %s, go decoded %x (values=%q body=%x)", c.name, bloodHex, goOut, c.values, c.body)
		}
	}
}

func TestContentEncodingsFixtures(t *testing.T) {
	fixtures := loadDecoderFixtures(t)
	type encodingCase struct {
		name   string
		values []string
	}
	cases := []encodingCase{}
	for _, fixture := range fixtures {
		values := []string{}
		if fixture.Encoding != "" {
			values = append(values, fixture.Encoding)
		}
		cases = append(cases, encodingCase{fixture.Name, values})
	}
	cases = append(cases, []encodingCase{
		{"no header", []string{}},
		{"empty header", []string{""}},
		{"gzip", []string{"gzip"}},
		{"x-gzip", []string{"x-gzip"}},
		{"deflate", []string{"deflate"}},
		{"br", []string{"br"}},
		{"zstd", []string{"zstd"}},
		{"GZip", []string{"GZip"}},
		{"padding", []string{"  GZip ,  DEFLATE "}},
		{"two header values", []string{"gzip", "deflate"}},
		{"two values with whitespace", []string{" gzip ", "\tDEFLATE\n"}},
		{"unicode whitespace", []string{"\u00a0gzip\u2003"}},
		{"identity", []string{"identity"}},
		{"unknown foo", []string{"foo"}},
		{"known then unknown", []string{"gzip, identity"}},
		{"empty token first", []string{",gzip"}},
		{"empty token last", []string{"gzip,"}},
		{"two values empty token", []string{"gzip", ""}},
		{"six tokens rejected", []string{"gzip,gzip,gzip,gzip,gzip,gzip"}},
		{"six header values rejected", []string{"gzip", "gzip", "gzip", "gzip", "gzip", "gzip"}},
		{"five tokens", []string{"gzip, br, deflate, x-gzip, zstd"}},
		{"six mixed tokens", []string{"gzip, br, deflate, x-gzip, zstd, gzip"}},
		{"empty middle token", []string{"GZIP, ,BR"}},
		{"nul token", []string{"gzip\u0000"}},
		{"many commas rejected before validation", []string{"a,b,c,d,e,f"}},
		{"surrounded by newlines", []string{"\n\n gzip \r\n"}},
	}...)
	requests := make([]probeRequest, len(cases))
	for i, c := range cases {
		requests[i] = probeRequest{Fn: "content_encodings", Args: map[string]any{"values": c.values}}
	}
	responses := runProbe(t, nil, requests)
	for i, c := range cases {
		hasValue, codings, errText := goContentEncodings(c.values)
		response := responses[i]
		if errText != "" {
			if response.OK {
				t.Errorf("%s: blood ok; go error %q", c.name, errText)
				continue
			}
			if response.Error != errText {
				t.Errorf("%s: blood error %q, go error %q", c.name, response.Error, errText)
			}
			continue
		}
		if !response.OK {
			t.Errorf("%s: blood error %q, go ok", c.name, response.Error)
			continue
		}
		isNull := string(response.Value) == "null"
		if !hasValue {
			if !isNull {
				t.Errorf("%s: blood value %s, want null", c.name, response.Value)
			}
			continue
		}
		if isNull {
			t.Errorf("%s: blood null, want %v", c.name, codings)
			continue
		}
		var bloodCodings []string
		if err := json.Unmarshal(response.Value, &bloodCodings); err != nil {
			t.Fatalf("%s: probe value: %v", c.name, err)
		}
		if !equalStrings(bloodCodings, codings) {
			t.Errorf("%s: blood %v, go %v", c.name, bloodCodings, codings)
		}
	}
}

func TestContentEncodingsRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(0xC0DEC5))
	known := []string{"gzip", "x-gzip", "deflate", "br", "zstd", "GZip", "BR", "Deflate"}
	unknown := []string{"identity", "foo", "gzip2", "", "x", "compress", "gzip ", " identity"}
	spaces := []string{"", " ", "  ", "\t", "\n", "\r\n", "\u00a0", "\u2003", "\u0085"}
	cases := make([]struct {
		values []string
	}, 3000)
	requests := make([]probeRequest, 3000)
	for i := range cases {
		valueCount := rng.Intn(4)
		values := make([]string, 0, valueCount)
		for v := 0; v < valueCount; v++ {
			tokenCount := rng.Intn(5)
			tokens := make([]string, 0, tokenCount)
			for k := 0; k < tokenCount; k++ {
				var token string
				if rng.Intn(5) == 0 {
					token = unknown[rng.Intn(len(unknown))]
				} else {
					token = known[rng.Intn(len(known))]
				}
				token = spaces[rng.Intn(len(spaces))] + token + spaces[rng.Intn(len(spaces))]
				tokens = append(tokens, token)
			}
			values = append(values, strings.Join(tokens, ","))
		}
		cases[i].values = values
		requests[i] = probeRequest{Fn: "content_encodings", Args: map[string]any{"values": values}}
	}
	responses := runProbe(t, nil, requests)
	for i := range cases {
		hasValue, codings, errText := goContentEncodings(cases[i].values)
		response := responses[i]
		if errText != "" {
			if response.OK || response.Error != errText {
				t.Fatalf("case %d values=%q: blood=%+v, go error=%q", i, cases[i].values, response, errText)
			}
			continue
		}
		if !response.OK {
			t.Fatalf("case %d values=%q: blood error %q, go ok", i, cases[i].values, response.Error)
		}
		isNull := string(response.Value) == "null"
		if !hasValue {
			if !isNull {
				t.Fatalf("case %d values=%q: blood %s, want null", i, cases[i].values, response.Value)
			}
			continue
		}
		var bloodCodings []string
		if err := json.Unmarshal(response.Value, &bloodCodings); err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if !equalStrings(bloodCodings, codings) {
			t.Fatalf("case %d values=%q: blood %v, go %v", i, cases[i].values, bloodCodings, codings)
		}
	}
}

func buildDecodeCases(t *testing.T) []decodeCase {
	t.Helper()
	cases := []decodeCase{}
	for _, fixture := range loadDecoderFixtures(t) {
		body, err := base64.StdEncoding.DecodeString(fixture.Body)
		if err != nil {
			t.Fatalf("fixture %s body: %v", fixture.Name, err)
		}
		values := []string{}
		if fixture.Encoding != "" {
			values = []string{fixture.Encoding}
		}
		cases = append(cases, decodeCase{fixture.Name, values, body})
	}
	hello := []byte("hello world")
	gz := gzipCompress(hello, "", "", nil)
	zl := zlibCompress(hello)
	raw := rawDeflate(hello)
	gzNamed := gzipCompress(hello, "name.txt", "comment", []byte{1, 2, 3, 4})
	gzEmpty := gzipCompress(nil, "", "", nil)
	makeHeaderCRC := func(valid bool) []byte {
		hdr := append([]byte{}, gz[:10]...)
		hdr[3] |= 2
		sum := crc32.ChecksumIEEE(hdr)
		if !valid {
			sum ^= 0xffff
		}
		out := append(hdr, byte(sum), byte(sum>>8))
		return append(out, gz[10:]...)
	}
	makeFlagsAndCRC := func(flags byte, valid bool) []byte {
		hdr := append([]byte{}, gz[:10]...)
		hdr[3] = flags
		sum := crc32.ChecksumIEEE(hdr)
		if !valid {
			sum ^= 0xffff
		}
		out := append(hdr, byte(sum), byte(sum>>8))
		return append(out, gz[10:]...)
	}
	gzReservedFlags := append([]byte{}, gz...)
	gzReservedFlags[3] |= 0xE0
	gzTextFlag := append([]byte{}, gz...)
	gzTextFlag[3] |= 1
	br := brotliCompress(hello)
	brRepeat := brotliCompress(bytes.Repeat([]byte("The quick brown fox jumps over the lazy dog. "), 20))
	brJSON := brotliCompress([]byte(`{"names":["café.txt","中村","😀.png"],"digits":[1,2,10]}`))
	appendBytes := func(base []byte, extra ...byte) []byte {
		out := append([]byte{}, base...)
		return append(out, extra...)
	}
	trunc := func(base []byte, n int) []byte {
		if n > len(base) {
			n = len(base)
		}
		return append([]byte{}, base[:n]...)
	}
	cases = append(cases, []decodeCase{
		{"gzip full", []string{"gzip"}, gz},
		{"gzip named header full", []string{"gzip"}, gzNamed},
		{"gzip valid header crc", []string{"gzip"}, makeHeaderCRC(true)},
		{"gzip invalid header crc", []string{"gzip"}, makeHeaderCRC(false)},
		{"gzip reserved flags", []string{"gzip"}, gzReservedFlags},
		{"gzip text flag", []string{"gzip"}, gzTextFlag},
		{"gzip reserved plus valid hcrc", []string{"gzip"}, makeFlagsAndCRC(0x21, true)},
		{"gzip reserved plus invalid hcrc", []string{"gzip"}, makeFlagsAndCRC(0x21, false)},
		{"gzip empty", []string{"gzip"}, []byte{}},
		{"gzip one magic", []string{"gzip"}, []byte{0x1f}},
		{"gzip one junk", []string{"gzip"}, []byte{'x'}},
		{"gzip two magic", []string{"gzip"}, []byte{0x1f, 0x8b}},
		{"gzip two junk", []string{"gzip"}, []byte("xx")},
		{"gzip nine magic", []string{"gzip"}, gz[:9]},
		{"gzip nine junk", []string{"gzip"}, []byte("xxxxxxxxx")},
		{"gzip ten magic badmethod", []string{"gzip"}, []byte{0x1f, 0x8b, 0x09, 0, 0, 0, 0, 0, 0, 0}},
		{"gzip ten junk", []string{"gzip"}, []byte("xxxxxxxxxx")},
		{"gzip trunc10", []string{"gzip"}, trunc(gz, 10)},
		{"gzip trunc11", []string{"gzip"}, trunc(gz, 11)},
		{"gzip trunc12", []string{"gzip"}, trunc(gz, 12)},
		{"gzip trunc15", []string{"gzip"}, trunc(gz, 15)},
		{"gzip trunc20", []string{"gzip"}, trunc(gz, 20)},
		{"gzip no trailer", []string{"gzip"}, gz[:len(gz)-8]},
		{"gzip partial trailer", []string{"gzip"}, gz[:len(gz)-4]},
		{"gzip bad crc", []string{"gzip"}, append(append(append([]byte{}, gz[:len(gz)-8]...), 0, 0, 0, 0), gz[len(gz)-4:]...)},
		{"gzip bad size", []string{"gzip"}, append(append([]byte{}, gz[:len(gz)-4]...), 0, 0, 0, 0)},
		{"gzip trail1", []string{"gzip"}, appendBytes(gz, 'x')},
		{"gzip trail9", []string{"gzip"}, appendBytes(gz, []byte("xxxxxxxxx")...)},
		{"gzip trail10junk", []string{"gzip"}, appendBytes(gz, []byte("xxxxxxxxxx")...)},
		{"gzip trail10magicbadmethod", []string{"gzip"}, appendBytes(gz, []byte{0x1f, 0x8b, 0x09, 0, 0, 0, 0, 0, 0, 0}...)},
		{"gzip trailmagic2", []string{"gzip"}, appendBytes(gz, 0x1f, 0x8b)},
		{"gzip trailzeros9", []string{"gzip"}, appendBytes(gz, make([]byte, 9)...)},
		{"gzip trailzeros10", []string{"gzip"}, appendBytes(gz, make([]byte, 10)...)},
		{"gzip trailzeros20", []string{"gzip"}, appendBytes(gz, make([]byte, 20)...)},
		{"gzip trailzeros20 then member", []string{"gzip"}, appendBytes(appendBytes(gz, make([]byte, 20)...), gz...)},
		{"gzip trailvalidhdr9", []string{"gzip"}, appendBytes(gz, gz[:9]...)},
		{"gzip trailvalidhdr10", []string{"gzip"}, appendBytes(gz, gz[:10]...)},
		{"gzip concat", []string{"gzip"}, appendBytes(gz, gz...)},
		{"gzip concat trunc", []string{"gzip"}, appendBytes(gz, trunc(gz, 15)...)},
		{"gzip concat badcrc", []string{"gzip"}, appendBytes(gz, append(append(append([]byte{}, gz[:len(gz)-8]...), 0, 0, 0, 0), gz[len(gz)-4:]...)...)},
		{"gzip named trailzeros10", []string{"gzip"}, appendBytes(gzNamed, make([]byte, 10)...)},
		{"gzip named trailjunk10", []string{"gzip"}, appendBytes(gzNamed, []byte("xxxxxxxxxx")...)},
		{"gzip empty gzip", []string{"gzip"}, gzEmpty},
		{"deflate zlib full", []string{"deflate"}, zl},
		{"deflate zlib trunc2", []string{"deflate"}, zl[:2]},
		{"deflate zlib trunc4", []string{"deflate"}, zl[:4]},
		{"deflate zlib partial trailer", []string{"deflate"}, zl[:len(zl)-2]},
		{"deflate zlib no trailer", []string{"deflate"}, zl[:len(zl)-4]},
		{"deflate zlib bad adler", []string{"deflate"}, append(append([]byte{}, zl[:len(zl)-4]...), 0, 0, 0, 0)},
		{"deflate zlib bad header", []string{"deflate"}, append([]byte{0x78, 0x9d}, zl[2:]...)},
		{"deflate zlib trail", []string{"deflate"}, append(zl, []byte("junk")...)},
		{"deflate zlib two trail", []string{"deflate"}, append(zl, []byte("xx")...)},
		{"deflate zlib corrupt", []string{"deflate"}, append([]byte{0x78, 0x9c}, []byte("not deflate at all")...)},
		{"deflate raw empty", []string{"deflate"}, []byte{}},
		{"deflate raw full", []string{"deflate"}, raw},
		{"deflate raw trunc3", []string{"deflate"}, trunc(raw, 3)},
		{"deflate raw trunc5", []string{"deflate"}, trunc(raw, 5)},
		{"deflate raw junk", []string{"deflate"}, append(raw, []byte("junk")...)},
		{"deflate raw corrupt", []string{"deflate"}, []byte("not deflate at all")},
		{"br full", []string{"br"}, br},
		{"br nine payload full", []string{"br"}, brRepeat},
		{"br json full", []string{"br"}, brJSON},
		{"br empty", []string{"br"}, []byte{}},
		{"br corrupt", []string{"br"}, []byte("not brotli at all")},
		{"br trailing junk", []string{"br"}, appendBytes(br, []byte("junk")...)},
		{"br trailing zeros", []string{"br"}, appendBytes(br, make([]byte, 10)...)},
		{"br concatenated", []string{"br"}, appendBytes(br, br...)},
		{"zstd empty", []string{"zstd"}, []byte{}},
		{"zstd nonempty", []string{"zstd"}, []byte{0x28, 0xb5, 0x2f, 0xfd}},
		{"identity body", []string{"identity"}, []byte{0, 1, 2, 255}},
		{"unknown body", []string{"foo"}, gz},
		{"mixed case stacked", []string{" GZip ,  DEFLATE "}, zlibCompress(gz)},
		{"empty codings", []string{}, hello},
		{"binary body passthrough", []string{}, []byte{0, 0xff, 0x7f, 0x80}},
		{"stack gzip deflate", []string{"gzip, deflate"}, zlibCompress(gz)},
		{"stack deflate gzip", []string{"deflate, gzip"}, gzipCompress(zl, "", "", nil)},
		{"stack gzip br", []string{"gzip, br"}, brotliCompress(gz)},
		{"stack br gzip", []string{"br, gzip"}, gzipCompress(br, "", "", nil)},
		{"stack br deflate gzip", []string{"br, deflate, gzip"}, brotliCompress(zlibCompress(gz))},
		{"stack gzip zstd", []string{"gzip, zstd"}, gzipCompress([]byte{0x28, 0xb5, 0x2f, 0xfd}, "", "", nil)},
		{"stack zstd gzip", []string{"zstd, gzip"}, gz},
	}...)
	return cases
}

func TestDecodedBodyFixtures(t *testing.T) {
	probeDecodeCases(t, buildDecodeCases(t))
}

func TestCodecTruncationPrefixes(t *testing.T) {
	payloads := [][]byte{
		[]byte("hello br"),
		[]byte("The quick brown fox jumps over the lazy dog. "),
		[]byte(`{"names":["café.txt","中村","😀.png"],"digits":[1,2,10]}`),
		bytes.Repeat([]byte("abc123"), 80),
		bytes.Repeat([]byte("The quick brown fox jumps over the lazy dog. "), 50),
	}
	cases := []decodeCase{}
	addCuts := func(label string, encoding string, data []byte) {
		step := 1
		if len(data) > 160 {
			step = len(data) / 80
		}
		for cut := 0; cut <= len(data); cut += step {
			cases = append(cases, decodeCase{fmt.Sprintf("%s cut %d/%d", label, cut, len(data)), []string{encoding}, append([]byte{}, data[:cut]...)})
		}
	}
	for i, payload := range payloads {
		addCuts(fmt.Sprintf("gzip %d", i), "gzip", gzipCompress(payload, "", "", nil))
		addCuts(fmt.Sprintf("zlib %d", i), "deflate", zlibCompress(payload))
		addCuts(fmt.Sprintf("raw %d", i), "deflate", rawDeflate(payload))
		addCuts(fmt.Sprintf("br %d", i), "br", brotliCompress(payload))
	}
	probeDecodeCases(t, cases)
}

func TestDecodedBodyRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5EED))
	texts := [][]byte{
		[]byte("hello br"),
		[]byte("The quick brown fox jumps over the lazy dog"),
		[]byte(`{"a":[1,2,3],"b":"café 中文 😀"}`),
		bytes.Repeat([]byte("x"), 500),
		[]byte(""),
	}
	valid := map[string][][]byte{
		"gzip":    {},
		"deflate": {},
		"br":      {},
	}
	for _, text := range texts {
		valid["gzip"] = append(valid["gzip"], gzipCompress(text, "", "", nil))
		valid["deflate"] = append(valid["deflate"], zlibCompress(text))
		valid["br"] = append(valid["br"], brotliCompress(text))
	}
	kinds := []string{"gzip", "deflate", "br"}
	encodings := []string{"gzip", "x-gzip", "deflate", "br", "zstd", "identity", "foo", "GZIP", " gzip "}
	randomEncodings := []string{"gzip", "x-gzip", "deflate", "zstd", "identity", "foo", "GZIP", " gzip "}
	cases := make([]decodeCase, 2500)
	for i := range cases {
		op := rng.Intn(100)
		if op < 30 {
			enc := randomEncodings[rng.Intn(len(randomEncodings))]
			body := make([]byte, rng.Intn(160))
			for j := range body {
				body[j] = byte(rng.Intn(256))
			}
			cases[i] = decodeCase{fmt.Sprintf("random %d", i), []string{enc}, body}
			continue
		}
		kind := kinds[rng.Intn(len(kinds))]
		base := valid[kind][rng.Intn(len(valid[kind]))]
		body := append([]byte{}, base...)
		mut := rng.Intn(100)
		switch {
		case mut < 35:
			body = append([]byte{}, base[:rng.Intn(len(base)+1)]...)
		case mut < 55:
			for n := rng.Intn(15) + 1; n > 0; n-- {
				body = append(body, byte(rng.Intn(256)))
			}
		case mut < 75 && len(body) > 0:
			if kind == "br" {
				body = append([]byte{}, base[:rng.Intn(len(base)+1)]...)
			} else {
				for n := rng.Intn(3) + 1; n > 0; n-- {
					idx := rng.Intn(len(body))
					body[idx] ^= 1 << uint(rng.Intn(8))
				}
			}
		case mut < 90:
			for n := rng.Intn(15) + 1; n > 0; n-- {
				body = append(body, 0)
			}
		default:
			otherKind := kinds[rng.Intn(len(kinds))]
			other := valid[otherKind][rng.Intn(len(valid[otherKind]))]
			body = append(body, other[:rng.Intn(len(other)+1)]...)
		}
		enc := kind
		if rng.Intn(5) == 0 {
			enc = encodings[rng.Intn(len(encodings))]
		}
		cases[i] = decodeCase{fmt.Sprintf("random %d", i), []string{enc}, body}
	}
	probeDecodeCases(t, cases)
}

func TestFiveMegabyteInputs(t *testing.T) {
	// 5 MiB of deterministic incompressible data: each compressed body is
	// itself about 5 MB and decodes to 5 MB.
	size := 5 * 1024 * 1024
	payload := make([]byte, size)
	state := uint64(0x123456789abcdef0)
	for i := range payload {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		payload[i] = byte(state >> 32)
	}
	gz := gzipCompress(payload, "", "", nil)
	zl := zlibCompress(payload)
	raw := rawDeflate(payload)
	br := brotliCompressLevel(payload, 1)
	for name, compressed := range map[string][]byte{"gzip": gz, "deflate": zl, "raw": raw, "br": br} {
		if len(compressed) < 4*1024*1024 {
			t.Fatalf("%s compressed body is only %d bytes", name, len(compressed))
		}
	}
	cases := []decodeCase{
		{"5mb gzip", []string{"gzip"}, gz},
		{"5mb zlib", []string{"deflate"}, zl},
		{"5mb raw", []string{"deflate"}, raw},
		{"5mb br", []string{"br"}, br},
	}
	probeDecodeCases(t, cases)
}

func TestDecodedBodyDirectCodings(t *testing.T) {
	gz := gzipCompress([]byte("direct body"), "", "", nil)
	cases := []struct {
		name    string
		codings []string
		body    []byte
	}{
		{"empty codings", []string{}, []byte("plain")},
		{"unknown coding", []string{"identity"}, []byte("plain")},
		{"unknown after gzip", []string{"gzip", "unknown"}, gz},
		{"unknown before gzip", []string{"unknown", "gzip"}, gz},
		{"gzip twice empty", []string{"gzip"}, gzipCompress([]byte("direct body"), "", "", nil)},
	}
	requests := make([]probeRequest, len(cases))
	for i, c := range cases {
		requests[i] = probeRequest{
			Fn: "decoded_body",
			Args: map[string]any{
				"body_hex": hex.EncodeToString(c.body),
				"codings":  c.codings,
			},
		}
	}
	responses := runProbe(t, nil, requests)
	for i, c := range cases {
		reader := io.Reader(bytes.NewReader(c.body))
		closeFn := func() {}
		decoded, err := func() ([]byte, error) {
			if len(c.codings) > 0 {
				var decodeErr error
				reader, closeFn, decodeErr = httpdecode.DecodedBody(reader, c.codings)
				if decodeErr != nil {
					return nil, decodeErr
				}
			}
			defer closeFn()
			return io.ReadAll(reader)
		}()
		response := responses[i]
		if err != nil {
			if response.OK || response.Error != err.Error() {
				t.Errorf("%s: blood=%+v, go error=%q", c.name, response, err.Error())
			}
			continue
		}
		var bloodHex string
		if !response.OK {
			t.Errorf("%s: blood error %q, go decoded %x", c.name, response.Error, decoded)
			continue
		}
		if err := json.Unmarshal(response.Value, &bloodHex); err != nil {
			t.Fatalf("%s: probe value: %v", c.name, err)
		}
		if bloodHex != hex.EncodeToString(decoded) {
			t.Errorf("%s: blood %s, go %x", c.name, bloodHex, decoded)
		}
	}
}
