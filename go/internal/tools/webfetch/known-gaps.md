# Web transport: Content-Encoding parity

Both `cave__webfetch` and `cave__websearch` call Node's `fetch` in TypeScript.
Node/undici decodes response bodies per `Content-Encoding`, and the Go port now
matches it for every coding it can decode.

Request negotiation is unchanged: both tools send `Accept-Encoding: gzip,
deflate`, exactly like Node fetch and the existing request-header tests. A
server may still force any `Content-Encoding`; the response is decoded
regardless of what the request advertised.

## Behaviour matched (verified with `node v24.19.0`)

- **Brotli** (`br`) uses `github.com/andybalholm/brotli v1.2.7` (the one new Go
  module approved for W5).
- **Stacked codings** are decoded in reverse order (the last applied coding is
  undone first), case-insensitively, with surrounding whitespace trimmed.
  `gzip`, `x-gzip`, `deflate` (zlib or raw framing), `br`, and any combination
  of them are supported.
- **Undecodable tokens**: if any token is `identity`, empty, unknown (for
  example `foo`) or otherwise unsupported, Node skips decoding the whole body.
  Go does the same, including `gzip, identity`, `gzip,`, `,gzip` and
  `gzip, , deflate`. A semicolon parameter such as `gzip;q=1` is an unknown
  token, not gzip.
- **Five-coding cap**: more than five comma-separated tokens fails the fetch
  with `fetch failed` before status, Content-Length or Cloudflare checks, and
  before any decoding. Go rejects the same responses.
- **Corrupt bodies** fail as `terminated` (`gzip`, `deflate`, `br`, including a
  corrupt inner layer).
- **Truncated streams** return the decompressed prefix without an error, as
  Node's streaming decoders do. Empty `gzip`, `deflate` and `br` bodies return
  an empty body.

Fixtures captured from the TypeScript handlers live in
`go/internal/tools/{webfetch,websearch}/testdata/content-encoding.json` and are
replayed by `TestContentEncodingFixtures` and the parity-tagged
`TestParityContentEncodingFixtures` / `TestParityBrotli` tests.

## Remaining gap: Zstandard (`Content-Encoding: zstd`)

Node 24's undici decodes `zstd` (plain and stacked with the codings above). Go
has no zstd decoder in the standard library and a zstd dependency was not
approved, so a `zstd` response body passes through undecoded. This is visible
only for a forced `zstd` header (it is not advertised), and it is pinned by
`TestParityZstdKnownGap` plus `TestContentEncodingZstdKnownGap`. No zstd parity
is claimed.

## Resolution

Former items resolved in W5: Brotli is decoded, and stacked
`Content-Encoding` headers are decoded instead of being passed through. The old
`TestParityBrotliKnownGap` difference assertion is now `TestParityBrotli`, which
requires TS and Go to agree.
