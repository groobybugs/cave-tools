// Regenerates the Content-Encoding fixture corpora consumed by the Go port:
//
//   go/internal/tools/webfetch/testdata/content-encoding.json
//   go/internal/tools/websearch/testdata/content-encoding.json
//
// Every row is produced by sending the body through a local HTTP server and
// running the real TypeScript handler from dist/ (so `pnpm build` first). The
// handler's URL is a fixed http://fixture.invalid/<index> and global fetch is
// rewritten to the local server, which keeps error messages stable.
//
// Usage: node scripts/gen-content-encoding-fixtures.mjs
import http from "node:http";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import zlib from "node:zlib";
import { fileURLToPath, pathToFileURL } from "node:url";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const realFetch = globalThis.fetch;

const compressors = {
  gzip: (data) => zlib.gzipSync(data),
  deflate: (data) => zlib.deflateSync(data),
  deflateRaw: (data) => zlib.deflateRawSync(data),
  br: (data) => zlib.brotliCompressSync(data),
  zstd: (data) => zlib.zstdCompressSync(data),
};

const chain = (payload, codings) =>
  codings.reduce((data, coding) => compressors[coding](data), payload);

const payloads = {
  webfetch: Buffer.from("hello br"),
  websearch: Buffer.from(
    '{"result":{"content":[{"type":"text","text":"hello br"}]}}',
  ),
};

// Prefix lengths that undici's streaming decoders accept without an error.
const truncations = {
  webfetch: { gzip: 12, br: 4, zlib: 8, raw: 5 },
  websearch: { gzip: 12, br: 4, zlib: 30, raw: 27 },
};

function casesFor(tool) {
  const payload = payloads[tool];
  const trunc = truncations[tool];
  const gzip = chain(payload, ["gzip"]);
  const br = chain(payload, ["br"]);
  const zlibDeflate = chain(payload, ["deflate"]);
  const rawDeflate = chain(payload, ["deflateRaw"]);
  return [
    { name: "gzip", encoding: "gzip", body: gzip },
    { name: "x-gzip", encoding: "x-gzip", body: gzip },
    { name: "deflate zlib", encoding: "deflate", body: zlibDeflate },
    { name: "deflate raw", encoding: "deflate", body: rawDeflate },
    { name: "br", encoding: "br", body: br },
    { name: "gzip deflate", encoding: "gzip, deflate", body: chain(payload, ["gzip", "deflate"]) },
    { name: "deflate gzip", encoding: "deflate, gzip", body: chain(payload, ["deflate", "gzip"]) },
    { name: "br gzip", encoding: "br, gzip", body: chain(payload, ["br", "gzip"]) },
    { name: "gzip br", encoding: "gzip, br", body: chain(payload, ["gzip", "br"]) },
    { name: "gzip br deflate", encoding: "gzip, br, deflate", body: chain(payload, ["gzip", "br", "deflate"]) },
    { name: "five gzip", encoding: "gzip, gzip, gzip, gzip, gzip", body: chain(payload, ["gzip", "gzip", "gzip", "gzip", "gzip"]) },
    { name: "mixed case whitespace", encoding: "  GZip ,  DEFLATE ", body: chain(payload, ["gzip", "deflate"]) },
    { name: "identity passthrough", encoding: "identity", body: payload },
    { name: "unknown foo passthrough", encoding: "foo", body: gzip },
    { name: "gzip identity passthrough", encoding: "gzip, identity", body: gzip },
    { name: "empty token passthrough", encoding: "gzip, , deflate", body: chain(payload, ["gzip", "deflate"]) },
    { name: "trailing comma passthrough", encoding: "gzip,", body: gzip },
    { name: "leading comma passthrough", encoding: ",gzip", body: gzip },
    { name: "double comma passthrough", encoding: "gzip,,deflate", body: chain(payload, ["gzip", "deflate"]) },
    { name: "six stacked rejected", encoding: "gzip, gzip, gzip, gzip, gzip, gzip", body: chain(payload, ["gzip", "gzip", "gzip", "gzip", "gzip", "gzip"]) },
    { name: "corrupt gzip", encoding: "gzip", body: Buffer.from("not gzip at all") },
    { name: "corrupt deflate", encoding: "deflate", body: Buffer.from("not deflate at all") },
    { name: "corrupt br", encoding: "br", body: Buffer.from("not brotli at all") },
    { name: "stacked inner corrupt", encoding: "gzip, deflate", body: zlib.deflateSync(Buffer.from("garbage")) },
    { name: "empty gzip", encoding: "gzip", body: Buffer.alloc(0) },
    { name: "empty deflate", encoding: "deflate", body: Buffer.alloc(0) },
    { name: "empty br", encoding: "br", body: Buffer.alloc(0) },
    { name: "truncated gzip", encoding: "gzip", body: gzip.subarray(0, trunc.gzip) },
    { name: "truncated br", encoding: "br", body: br.subarray(0, trunc.br) },
    { name: "truncated deflate zlib", encoding: "deflate", body: zlibDeflate.subarray(0, trunc.zlib) },
    { name: "truncated deflate raw", encoding: "deflate", body: rawDeflate.subarray(0, trunc.raw) },
    { name: "br trailing junk", encoding: "br", body: Buffer.concat([br, Buffer.from("junk")]) },
    { name: "br concatenated", encoding: "br", body: Buffer.concat([br, br]) },
    { name: "gzip concatenated", encoding: "gzip", body: Buffer.concat([gzip, gzip]) },
    { name: "deflate trailing junk", encoding: "deflate", body: Buffer.concat([zlibDeflate, Buffer.from("junk")]) },
    // Coverage added after the W5 review: nested identical codings, case,
    // q-parameters, blank headers, the cap with unknown tokens, corrupt zstd
    // (now matched byte-for-byte) and a 204 with an encoding header.
    { name: "br br", encoding: "br, br", body: chain(payload, ["br", "br"]) },
    { name: "uppercase BR", encoding: "BR", body: br },
    { name: "gzip;q=1", encoding: "gzip;q=1", body: gzip },
    { name: "whitespace-only header", encoding: "   ", body: gzip },
    { name: "five with unknown", encoding: "gzip, gzip, gzip, gzip, foo", body: gzip },
    { name: "six unknown", encoding: "foo, foo, foo, foo, foo, foo", body: payload },
    { name: "corrupt zstd", encoding: "zstd", body: Buffer.from("not zstd at all") },
    { name: "204 with encoding", encoding: "gzip", body: Buffer.alloc(0), status: 204 },
  ];
}

function knownGapsFor(tool) {
  const payload = payloads[tool];
  return [
    { name: "zstd", encoding: "zstd", body: chain(payload, ["zstd"]) },
    { name: "zstd gzip", encoding: "zstd, gzip", body: chain(payload, ["zstd", "gzip"]) },
    { name: "gzip zstd", encoding: "gzip, zstd", body: chain(payload, ["gzip", "zstd"]) },
  ];
}

async function generate(tool) {
  const rows = [...casesFor(tool), ...knownGapsFor(tool)];
  let current = 0;
  const server = http.createServer((_request, response) => {
    const row = rows[current];
    response.writeHead(row.status ?? 200, {
      "content-type": "text/plain",
      "content-encoding": row.encoding,
    });
    response.end(row.body);
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const base = new URL(`http://127.0.0.1:${server.address().port}`);
  globalThis.fetch = (url, init) => {
    const target = new URL(String(url));
    target.protocol = base.protocol;
    target.host = base.host;
    return realFetch(target, init);
  };

  const modulePath = path.join(repoRoot, "dist", "tools", `${tool}.js`);
  const module = await import(pathToFileURL(modulePath).href);
  const handler = module[`${tool}Tool`].handler;

  const results = [];
  for (let index = 0; index < rows.length; index++) {
    current = index;
    const args =
      tool === "webfetch"
        ? { url: `http://fixture.invalid/${index}`, format: "text" }
        : { query: "abc", provider: "exa", timeout: 5 };
    const result = await handler(args);
    const entry = {
      name: rows[index].name,
      encoding: rows[index].encoding,
    };
    if (rows[index].status) entry.status = rows[index].status;
    entry.body = rows[index].body.toString("base64");
    entry.text = result.content[0].text;
    entry.isError = result.isError === true;
    results.push(entry);
  }
  server.close();
  globalThis.fetch = realFetch;

  const caseCount = casesFor(tool).length;
  return {
    generatedBy: `node ${process.version} zlib + dist handlers`,
    cases: results.slice(0, caseCount),
    knownGaps: results.slice(caseCount),
  };
}

process.env.CAVE_TOOLS_DATA_DIR = fs.mkdtempSync(
  path.join(os.tmpdir(), "cave-tools-fixtures-"),
);

for (const tool of ["webfetch", "websearch"]) {
  const file = path.join(
    repoRoot,
    "go",
    "internal",
    "tools",
    tool,
    "testdata",
    "content-encoding.json",
  );
  const fixture = await generate(tool);
  fs.writeFileSync(file, `${JSON.stringify(fixture, null, 2)}\n`);
  console.log(`wrote ${path.relative(repoRoot, file)}`);
}
