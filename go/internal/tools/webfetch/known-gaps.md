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
- **Corrupt zstd** fails as `terminated`, exactly like undici (see the
  Zstandard section below).

Fixtures captured from the TypeScript handlers live in
`go/internal/tools/{webfetch,websearch}/testdata/content-encoding.json`. They
are reproducible: `scripts/gen-content-encoding-fixtures.mjs` regenerates both
files from the `dist/` handlers. A tool-independent corpus for the shared
decoder lives in `go/internal/httpdecode/testdata/content-encoding.json` and is
replayed by the package tests plus the parity-tagged differential test, which
runs the same bodies through live undici `fetch`.

## Remaining gap: valid Zstandard bodies (`Content-Encoding: zstd`)

Node 24's undici decodes `zstd` (plain and stacked with the codings above). Go
has no zstd decoder in the standard library and a zstd dependency was not
approved.

Go therefore recognizes `zstd` as a coding that it cannot decode and fails the
body read as `terminated` instead of returning compressed bytes as text. That
makes the *error* cases byte-for-byte identical to TypeScript:

- a corrupt zstd stream (both report `terminated`);
- an empty zstd body (both return an empty body);
- a `zstd` stack whose other layers already fail (e.g. `gzip, zstd` with a
  non-zstd body) still reports the same `terminated` error.

The **only** remaining difference is a non-empty body that undici can actually
decode: for a valid zstd frame (including a truncated frame that yields a
prefix), TS returns the decoded text while Go reports
`Unable to fetch <url>: terminated` (webfetch) or
`Unable to search the web for <query>: terminated` (websearch). Failing loudly
was chosen over returning compressed bytes as garbage. This is visible only for
a forced `zstd` header (it is not advertised), and it is pinned by
`TestParityZstdKnownGap` plus `TestContentEncodingZstdKnownGap` (both tools) and
`TestDecodeKnownGaps` in `internal/httpdecode`.

## Recorded pre-existing difference: Content-Length mismatch

A response that declares a `Content-Length` above the tool cap while also using
`Content-Encoding` is rejected before the body is read. Node 24 keeps the
declared length on encoded responses, but undici's transport fails first, so TS
reports `terminated`; Go reports `Response too large (exceeds 5MB limit)`
(webfetch) or `websearch response exceeded 262144 bytes`. This behaviour is
unchanged from `groobybugs/go-w5-int` and is recorded here rather than fixed.

## Resolution

Former items resolved in W5: Brotli is decoded, and stacked
`Content-Encoding` headers are decoded instead of being passed through. The old
`TestParityBrotliKnownGap` difference assertion is now `TestParityBrotli`, which
requires TS and Go to agree.
