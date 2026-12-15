//go:build parity

package httpdecode

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os/exec"
	"testing"
)

// decoderDifferentialRunner serves every fixture case from a local node server
// and reads each body through undici, so the corpus is checked against the real
// reference implementation rather than only replayed.
const decoderDifferentialRunner = `
import http from 'node:http'

let input = ''
process.stdin.setEncoding('utf8')
process.stdin.on('data', chunk => { input += chunk })
process.stdin.on('end', async () => {
  const rows = JSON.parse(input)
  const server = http.createServer((request, response) => {
    const row = rows[Number(request.url.slice(1))]
    response.writeHead(200, { 'content-type': 'application/octet-stream', 'content-encoding': row.encoding })
    response.end(Buffer.from(row.body, 'base64'))
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  const base = 'http://127.0.0.1:' + server.address().port
  const out = []
  for (let index = 0; index < rows.length; index++) {
    try {
      const response = await fetch(base + '/' + index)
      const buffer = Buffer.from(await response.arrayBuffer())
      out.push({ decoded: buffer.toString('base64') })
    } catch (error) {
      out.push({ error: error.message })
    }
  }
  server.close()
  process.stdout.write(JSON.stringify(out))
})
`

type nodeDecodeResult struct {
	Decoded string `json:"decoded"`
	Error   string `json:"error"`
}

// runNodeDecoder executes the differential runner once for all fixtures.
func runNodeDecoder(t *testing.T, fixtures []decoderFixture) []nodeDecodeResult {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found; decoder differential needs the reference runtime")
	}
	encoded, err := json.Marshal(fixtures)
	if err != nil {
		t.Fatalf("fixtures: %v", err)
	}
	command := exec.Command("node", "--input-type=module", "-e", decoderDifferentialRunner)
	command.Stdin = bytes.NewReader(encoded)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("node: %v\n%s", err, stderr.String())
	}
	var results []nodeDecodeResult
	if err := json.Unmarshal(stdout.Bytes(), &results); err != nil {
		t.Fatalf("node output: %v\n%s", err, stdout.String())
	}
	if len(results) != len(fixtures) {
		t.Fatalf("node returned %d results for %d fixtures", len(results), len(fixtures))
	}
	return results
}

// TestDecoderDifferential compares the shared decoder corpus with live undici.
func TestDecoderDifferential(t *testing.T) {
	cases, gaps := loadDecoderFixtures(t)
	fixtures := append(append([]decoderFixture{}, cases...), gaps...)
	results := runNodeDecoder(t, fixtures)
	for index, fixture := range cases {
		t.Run(fixture.Name, func(t *testing.T) {
			if got := results[index].Error; got != fixture.Error {
				t.Fatalf("node error = %q, want %q", got, fixture.Error)
			}
			if got := results[index].Decoded; got != fixture.Decoded {
				t.Fatalf("node decoded = %q, want %q", got, fixture.Decoded)
			}
			decoded, err := decodeFixture(t, fixture)
			if fixture.Error != "" {
				if err == nil || err.Error() != fixture.Error {
					t.Fatalf("go error = %v, want %q", err, fixture.Error)
				}
				return
			}
			want, decodeErr := base64.StdEncoding.DecodeString(fixture.Decoded)
			if decodeErr != nil {
				t.Fatalf("%s decoded: %v", fixture.Name, decodeErr)
			}
			if err != nil || !bytes.Equal(decoded, want) {
				t.Fatalf("go = %q, %v; want %q", decoded, err, want)
			}
		})
	}
	for offset, fixture := range gaps {
		index := len(cases) + offset
		t.Run("gap "+fixture.Name, func(t *testing.T) {
			if results[index].Error != "" || results[index].Decoded != fixture.Decoded {
				t.Fatalf("node = %q, %v; want decoded %q", results[index].Decoded, results[index].Error, fixture.Decoded)
			}
			decoded, err := decodeFixture(t, fixture)
			if err == nil || err.Error() != ErrTerminated.Error() {
				t.Fatalf("go = %q, %v; want %q", decoded, err, ErrTerminated)
			}
		})
	}
}
