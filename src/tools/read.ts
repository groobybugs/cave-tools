import type { ToolResult } from "../types.js";
import { readFile, stat, readdir, open, realpath } from "fs/promises";
import { createReadStream } from "fs";
import { createHash } from "crypto";
import { isUtf8 } from "buffer";
import { extname, dirname, basename, join } from "path";
import type { Tool } from "@modelcontextprotocol/sdk/types.js";
import {
  isFileUnchanged,
  updateFileCache,
  applyBudget,
  recordRead,
  shouldForceFull,
  hasDeliveredSinceLastEdit,
  hasCacheEntry,
  recordDedupDiagnostic,
  readStubFor,
  hashContent,
  fitsBudget,
  isSubagentContext,
} from "../compression/utils.js";
import { getSnapshot, rememberSnapshot, MAX_SNAPSHOT_FILE_BYTES } from "../compression/snapshots.js";
import { unifiedDiff } from "../compression/diff.js";
import { formatNumberedLine, rangeChecksum, toLfLines } from "./line-range.js";

import { formatSignatures } from "../compression/signatures.js";
import { aggressiveCompress } from "../compression/aggressive.js";
import { addCodebookFile, compressWithCodebook } from "../compression/codebook.js";
import { containsPath } from "../runtime/path.js";
import { getCwd } from "../runtime/context.js";
import { suggestPaths } from "../runtime/suggest-paths.js";

const IMAGE_MIME: Record<string, string> = {
  ".png": "image/png",
  ".jpg": "image/jpeg",
  ".jpeg": "image/jpeg",
  ".gif": "image/gif",
  ".webp": "image/webp",
  ".bmp": "image/bmp",
  ".svg": "image/svg+xml",
};

// Hard cap to avoid blowing up the MCP transport with multi-MB base64 payloads.
// Matches opencode 2.0 MAX_MEDIA_INGEST_BYTES (20 MB).
const MAX_IMAGE_BYTES = 20 * 1024 * 1024;
// Same cap reused for PDFs returned as embedded resources.
const MAX_PDF_BYTES = 20 * 1024 * 1024;

// Per-line and per-read byte caps, ported from opencode. These defend the
// budget/codebook compression against pathological inputs (minified lines,
// generated blobs) so a single 2 MB line can't blow the token budget.
const MAX_LINE_LENGTH = 2000;
const MAX_BYTES = 50 * 1024;
// Re-read of a changed file returns a unified diff only when it is smaller
// than this fraction of the full content.
const DIFF_MAX_RATIO = 0.4;
const DIFF_HEADER = "[cave: changed since last read in this session — unified diff; no prior copy? re-read with force=true]";

function startsWith(bytes: Uint8Array, prefix: number[]): boolean {
  return prefix.every((value, index) => bytes[index] === value);
}

function detectImageMagic(bytes: Uint8Array): string | undefined {
  if (startsWith(bytes, [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])) return "image/png";
  if (startsWith(bytes, [0xff, 0xd8, 0xff])) return "image/jpeg";
  if (startsWith(bytes, [0x47, 0x49, 0x46, 0x38])) return "image/gif";
  if (startsWith(bytes, [0x52, 0x49, 0x46, 0x46]) && startsWith(bytes.subarray(8), [0x57, 0x45, 0x42, 0x50])) return "image/webp";
  return undefined;
}

async function readHeader(filePath: string, maxBytes: number): Promise<Buffer> {
  let handle;
  try {
    handle = await open(filePath, "r");
    const buffer = Buffer.alloc(maxBytes);
    const { bytesRead } = await handle.read(buffer, 0, maxBytes, 0);
    return buffer.subarray(0, bytesRead);
  } catch {
    return Buffer.alloc(0);
  } finally {
    await handle?.close();
  }
}

async function sniffImageMime(filePath: string, ext: string): Promise<string | undefined> {
  if (ext === ".svg") return IMAGE_MIME[ext];
  const extensionMime = IMAGE_MIME[ext];
  return detectImageMagic(await readHeader(filePath, 16)) ?? extensionMime;
}

async function readUtf8StrictSnapshot(
  filePath: string,
): Promise<{ content: string; contentHash: string }> {
  const bytes = await readFile(filePath);
  let content: string;
  try {
    content = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    throw new Error(`File is not valid UTF-8: ${filePath}`);
  }
  // Hash the original bytes (BOM included) so the numbered-read footer agrees
  // with cave__edit's expected_hash, which hashes loaded file bytes.
  return { content, contentHash: hashContent(bytes) };
}

// Extensions that are always binary; reject before attempting a utf-8 decode.
const BINARY_EXTENSIONS = new Set([
  ".zip", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar",
  ".exe", ".dll", ".so", ".dylib", ".bin", ".dat", ".obj", ".o", ".a", ".lib",
  ".class", ".jar", ".war", ".wasm", ".pyc", ".pyo",
  ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".odt", ".ods", ".odp",
  ".woff", ".woff2", ".ttf", ".otf", ".eot",
  ".mp3", ".mp4", ".avi", ".mov", ".mkv", ".wav", ".flac", ".ogg",
  ".ico", ".tiff", ".tif", ".heic", ".psd",
]);

// Detect binary content from a single 4 KB header read. Known binary
// extensions short-circuit; otherwise a NUL byte or a high ratio of
// non-printable bytes marks the file binary.
function isBinaryHeader(bytes: Uint8Array, ext: string): boolean {
  if (BINARY_EXTENSIONS.has(ext)) return true;
  if (bytes.length === 0) return false;

  let nonPrintable = 0;
  for (let i = 0; i < bytes.length; i++) {
    const byte = bytes[i]!;
    if (byte === 0) return true; // NUL byte => binary
    // Printable: tab(9) newline(10) cr(13) and >= 32. Count the rest.
    if (byte < 9 || (byte > 13 && byte < 32)) nonPrintable++;
  }
  return nonPrintable / bytes.length > 0.3;
}

function isIncompleteUtf8Tail(tail: Buffer): boolean {
  const len = tail.length;
  if (len === 0 || len > 3) return false;
  const b0 = tail[0]!;
  if (b0 >= 0xc2 && b0 <= 0xdf) return len === 1;
  if (b0 >= 0xe0 && b0 <= 0xef) {
    if (len > 2) return false;
    if (len === 2) {
      const b1 = tail[1]!;
      if (b1 < 0x80 || b1 > 0xbf) return false;
      if (b0 === 0xe0 && b1 < 0xa0) return false;
      if (b0 === 0xed && b1 > 0x9f) return false;
    }
    return true;
  }
  if (b0 >= 0xf0 && b0 <= 0xf4) {
    if (len > 3) return false;
    if (len >= 2) {
      const b1 = tail[1]!;
      if (b1 < 0x80 || b1 > 0xbf) return false;
      if (b0 === 0xf0 && b1 < 0x90) return false;
      if (b0 === 0xf4 && b1 > 0x8f) return false;
    }
    if (len === 3) {
      const b2 = tail[2]!;
      if (b2 < 0x80 || b2 > 0xbf) return false;
    }
    return true;
  }
  return false;
}

// Bounded non-media read: streams the file, validates strict UTF-8, hashes
// the raw bytes, and decodes only the selected lines (clipped/capped) instead
// of decoding and splitting the entire file. Used for large files where a
// snapshot cannot be stored.
async function readBoundedSlice(
  filePath: string,
  offset: number,
  limit: number,
): Promise<{ contentHash: string; sel: SelectResult }> {
  const hash = createHash("sha256");
  const lineDecoder = new TextDecoder("utf-8", { ignoreBOM: true });
  const start = Math.max(0, offset - 1);
  const endExclusive = start + limit;
  const raw: string[] = [];
  let bytes = 0;
  let truncatedByBytes = false;
  let byteCap = false;
  let totalLines = 0;
  let lineIndex = 0;
  let selectionFinished = false;
  let hasMoreLines = false;
  // Enough bytes to hold the first 2,000 UTF-16 units (max 3 UTF-8 bytes
  // each) so an oversized selected line never accumulates in memory.
  const maxCaptureBytes = 8192;
  let lineParts: Buffer[] = [];
  let lineBytes = 0;
  let lineOverflow = false;

  const lineSelected = (idx: number): boolean =>
    idx >= start && idx < endExclusive && !byteCap;

  const appendLineBytes = (idx: number, part: Buffer): void => {
    if (!lineSelected(idx) || part.length === 0) return;
    if (lineBytes >= maxCaptureBytes) {
      lineOverflow = true;
      return;
    }
    const remaining = maxCaptureBytes - lineBytes;
    if (part.length <= remaining) {
      lineParts.push(part);
      lineBytes += part.length;
    } else {
      lineParts.push(part.subarray(0, remaining));
      lineBytes += remaining;
      lineOverflow = true;
    }
  };

  const finishLine = (idx: number): void => {
    totalLines++;
    if (lineSelected(idx)) {
      let lineBuf = lineBytes > 0 ? Buffer.concat(lineParts, lineBytes) : Buffer.alloc(0);
      if (
        idx === 0 &&
        lineBuf.length >= 3 &&
        lineBuf[0] === 0xef &&
        lineBuf[1] === 0xbb &&
        lineBuf[2] === 0xbf
      ) {
        lineBuf = lineBuf.subarray(3);
      }
      let line = lineDecoder.decode(lineBuf);
      if (lineOverflow || line.length > MAX_LINE_LENGTH) {
        line = line.slice(0, MAX_LINE_LENGTH) + "...";
      }
      const size = Buffer.byteLength(line, "utf-8") + (raw.length > 0 ? 1 : 0);
      if (bytes + size > MAX_BYTES) {
        truncatedByBytes = true;
        byteCap = true;
      } else {
        bytes += size;
        raw.push(line);
      }
    }
    lineParts = [];
    lineBytes = 0;
    lineOverflow = false;
  };

  const processBytes = (data: Buffer): void => {
    if (selectionFinished) return;
    let pos = 0;
    while (pos < data.length) {
      const nl = data.indexOf(0x0a, pos);
      if (nl === -1) {
        appendLineBytes(lineIndex, data.subarray(pos));
        break;
      }
      appendLineBytes(lineIndex, data.subarray(pos, nl));
      finishLine(lineIndex);
      lineIndex++;
      pos = nl + 1;
      if (lineIndex >= endExclusive) {
        selectionFinished = true;
        hasMoreLines = true;
        return;
      }
      if (byteCap) {
        selectionFinished = true;
        return;
      }
    }
  };

  try {
    const stream = createReadStream(filePath, { highWaterMark: 2 * 1024 * 1024 });
    let pending: Buffer = Buffer.alloc(0);
    for await (const chunk of stream) {
      const buffer = chunk as Buffer;
      hash.update(buffer);
      const data =
        pending.length > 0
          ? Buffer.concat([pending, buffer], pending.length + buffer.length)
          : buffer;
      if (isUtf8(data)) {
        pending = Buffer.alloc(0);
        processBytes(data);
        continue;
      }
      let carried: Buffer | null = null;
      const maxTail = Math.min(3, data.length);
      for (let take = 1; take <= maxTail; take++) {
        const tail = data.subarray(data.length - take);
        if (isIncompleteUtf8Tail(tail) && isUtf8(data.subarray(0, data.length - take))) {
          carried = Buffer.from(tail);
          break;
        }
      }
      if (!carried) throw new Error(`File is not valid UTF-8: ${filePath}`);
      pending = carried;
      processBytes(data.subarray(0, data.length - carried.length));
    }
    if (pending.length > 0) throw new Error(`File is not valid UTF-8: ${filePath}`);
    if (!selectionFinished) finishLine(lineIndex);
  } catch (error) {
    if (error instanceof Error && error.message.startsWith("File is not valid UTF-8:")) throw error;
    throw error;
  }

  const startValue = start <= 0x7fffffff ? Math.trunc(start) : 0;
  const lastReadLine = startValue + raw.length;
  if (raw.length === 0 && offset !== 1) {
    return {
      contentHash: hash.digest("hex"),
      sel: { body: "", lastReadLine, truncated: false, truncatedByBytes },
    };
  }
  const body = raw.join("\n");
  return {
    contentHash: hash.digest("hex"),
    sel: {
      body,
      lastReadLine,
      truncated:
        hasMoreLines || lastReadLine < totalLines || truncatedByBytes,
      truncatedByBytes,
    },
  };
}

async function formatReadError(error: unknown, filePath: string): Promise<string> {
  const code = (error as NodeJS.ErrnoException)?.code;
  const message = error instanceof Error ? error.message : String(error);
  if (code === "ENOENT") {
    return `File not found: ${filePath}${await suggestPaths(filePath, getCwd())}`;
  }
  return `Error reading file: ${message}`;
}

interface SelectResult {
  body: string;
  lastReadLine: number;
  truncated: boolean;
  truncatedByBytes: boolean;
}

// Slice lines with offset/limit, capping long lines and total bytes. Optionally
// prefixes opencode-style line numbers (`00001| ...`).
function selectLines(
  lines: string[],
  offset: number,
  limit: number,
  lineNumbers: boolean,
): SelectResult {
  const start = Math.max(0, offset - 1);
  const end = Math.min(lines.length, start + limit);
  const raw: string[] = [];
  let bytes = 0;
  let truncatedByBytes = false;

  for (let i = start; i < end; i++) {
    let line = lines[i];
    if (line.length > MAX_LINE_LENGTH) {
      line = line.slice(0, MAX_LINE_LENGTH) + "...";
    }
    const size = Buffer.byteLength(line, "utf-8") + (raw.length > 0 ? 1 : 0);
    if (bytes + size > MAX_BYTES) {
      truncatedByBytes = true;
      break;
    }
    bytes += size;
    raw.push(line);
  }

  const lastReadLine = start + raw.length;
  if (raw.length === 0 && offset !== 1) {
    return { body: "", lastReadLine, truncated: false, truncatedByBytes };
  }
  const body = lineNumbers
    ? raw
        .map((l, idx) => formatNumberedLine(start + idx + 1, l, true))
        .join("\n")
    : raw.join("\n");

  return {
    body,
    lastReadLine,
    truncated: lastReadLine < lines.length || truncatedByBytes,
    truncatedByBytes,
  };
}

// Snapshot content for later re-read diffs, but only when this read handed the
// session the entire file verbatim.
function rememberIfFull(
  sessionId: string,
  filePath: string,
  hash: string,
  content: string,
  sel: SelectResult,
  offset: number,
  lineNumbers: boolean,
): void {
  if (offset !== 1 || lineNumbers || sel.truncated || sel.body !== content) return;
  rememberSnapshot(sessionId, filePath, hash, content);
}

function truncationHint(sel: SelectResult): string {
  if (!sel.truncated) return "";
  const next = sel.lastReadLine + 1;
  return sel.truncatedByBytes
    ? `\n\n(Output truncated at ${MAX_BYTES} bytes. Use offset=${next} and limit, or force=true to re-read.)`
    : `\n\n(File has more lines. Use offset=${next} and limit, or force=true to re-read.)`;
}

async function handleBatchRead(args: Record<string, unknown>): Promise<ToolResult> {
  const fail = (text: string): ToolResult => ({
    content: [{ type: "text", text }],
    isError: true,
  });
  if (
    (args.file_path !== undefined && args.file_path !== null) ||
    (args.path !== undefined && args.path !== null)
  ) {
    return fail("Pass file_path or file_paths, not both.");
  }
  const filePaths = args.file_paths;
  if (
    !Array.isArray(filePaths) ||
    filePaths.length === 0 ||
    filePaths.length > 20 ||
    filePaths.some((p) => typeof p !== "string" || p.trim() === "")
  ) {
    return fail("file_paths must be an array of 1 to 20 non-empty strings.");
  }
  let maxChars = 40000;
  if (args.max_chars !== undefined && args.max_chars !== null) {
    if (
      typeof args.max_chars !== "number" ||
      !Number.isFinite(args.max_chars) ||
      args.max_chars < 1
    ) {
      return fail("max_chars must be a number >= 1.");
    }
    maxChars = args.max_chars;
  }

  const paths: string[] = [];
  for (const p of filePaths as string[]) {
    if (!paths.includes(p)) paths.push(p);
  }

  const sections: string[] = [];
  const media: ToolResult["content"] = [];
  const skipped: string[] = [];
  let total = 0;
  let readCount = 0;
  let failedCount = 0;

  for (const p of paths) {
    if (total >= maxChars) {
      skipped.push(p);
      continue;
    }
    const singleArgs: Record<string, unknown> = { ...args, file_path: p };
    delete singleArgs.file_paths;
    delete singleArgs.max_chars;
    const result = await readTool.handler(singleArgs);
    readCount++;
    if (result.isError) failedCount++;
    const parts: string[] = [];
    for (const block of result.content) {
      if (block.type === "text") parts.push(block.text);
      else if (block.type === "image") {
        parts.push("(image attached)");
        media.push(block);
      } else if (block.type === "resource") {
        parts.push("(resource attached)");
        media.push(block);
      } else {
        media.push(block);
      }
    }
    const text = parts.join("\n");
    const section = result.isError
      ? `=== ${p} === [error]\n${text}`
      : `=== ${p} ===\n${text}`;
    sections.push(section);
    total += section.length;
  }

  if (skipped.length > 0) {
    sections.push(`[cave: ${skipped.length} not read, max_chars reached: ${skipped.join(", ")}]`);
  }

  return {
    content: [{ type: "text", text: sections.join("\n\n") }, ...media],
    ...(readCount > 0 && failedCount === readCount ? { isError: true } : {}),
  };
}

export const readTool: Tool & {
  handler: (args: Record<string, unknown>) => Promise<ToolResult>;
} = {
  name: "cave__read",
  annotations: { readOnlyHint: true },
  description:
    "Read files instead of cat or shell slices. Use offset/limit for pages, line_numbers=true before range edits, force=true to refresh an unchanged stub. Images return as image blocks, PDFs as resources; other binary files are rejected.",
  inputSchema: {
    type: "object",
    properties: {
      file_path: {
        type: "string",
        description: "File to read; prefer an absolute path.",
      },
      offset: {
        type: "number",
        description: "1-indexed start line",
        default: 1,
      },
      limit: {
        type: "number",
        description: "Maximum lines per page in full mode.",
        default: 200,
      },
      mode: {
        type: "string",
        enum: ["full", "signatures", "aggressive", "auto"],
        description: "signatures: TS/JS/Rust signatures only; aggressive: drop comments/blank lines. Both ignore offset/limit. auto: full if the file fits one page, else signatures when supported.",
        default: "full",
      },
      line_numbers: {
        type: "boolean",
        description:
          "Tag lines and append a file_hash/range_checksum footer for cave__edit range mode. Disables codebook compression.",
        default: false,
      },
      force: {
        type: "boolean",
        description: "Bypass dedup cache",
        default: false,
      },
      file_paths: {
        type: "array",
        items: { type: "string" },
        minItems: 1,
        maxItems: 20,
        description: "Read several files in one call instead of file_path; other options apply to each.",
      },
      max_chars: {
        type: "number",
        description: "file_paths only: start no more files after this many characters.",
        default: 40000,
      },
    },
  },
  handler: async (args) => {
    if (args.file_paths !== undefined && args.file_paths !== null) {
      return handleBatchRead(args);
    }
    const filePath = args.file_path ?? args.path;
    if (typeof filePath !== "string" || filePath.trim() === "") {
      return {
        content: [{ type: "text", text: "file_path must be a non-empty string. Retry cave__read with file_path, not path." }],
        isError: true,
      };
    }
    const offset = Number(args.offset) || 1;
    const limit = Number(args.limit) || 200;
    const requestedMode = String(args.mode || "full");
    let mode = requestedMode;
    const lineNumbers = args.line_numbers === true;
    const force = args.force === true;
    const textDeliveryKey = `text:${requestedMode}:offset=${offset}:limit=${limit}:numbered=${lineNumbers}`;
    // Session id injected by index.ts from MCP _meta.sessionID (opencode patch).
    // Falls back to "default" for clients that don't send _meta — preserving
    // prior single-session dedup behavior.
    const sessionId = String(args.__sessionId ?? "default");

    const ext = extname(filePath).toLowerCase();
    const mediaDeliveryKey = `media:${ext || "unknown"}`;
    let fileStat;
    try {
      fileStat = await stat(filePath);
      if (fileStat.isDirectory()) {
        const entries = await readdir(filePath);
        const rows: Array<{ name: string; type: "directory" | "file" }> = [];
        for (const entry of entries) {
          const fullPath = join(filePath, entry);
          try {
            const target = await realpath(fullPath);
            if (!containsPath(filePath, target)) continue;
            const info = await stat(fullPath);
            if (info.isDirectory()) rows.push({ name: `${entry}/`, type: "directory" });
            else if (info.isFile()) rows.push({ name: entry, type: "file" });
          } catch {
            // Skip entries that disappeared or cannot be statted.
          }
        }
        rows.sort((a, b) => (a.type === b.type ? a.name.localeCompare(b.name) : a.type === "directory" ? -1 : 1));
        const selected = rows.slice(offset - 1, offset - 1 + limit).map((entry) => entry.name);
        if (selected.length === 0 && offset !== 1) {
          return { content: [{ type: "text", text: `Offset ${offset} is out of range` }], isError: true };
        }
        let text = selected.length ? selected.join("\n") : "(empty directory)";
        if (offset - 1 + selected.length < rows.length) text += `\n\n(Directory has more entries. Use 'offset'=${offset + selected.length})`;
        return { content: [{ type: "text", text: applyBudget(text, "read") }] };
      }
    } catch {
      // Let the normal file read path surface the detailed missing-path error.
    }

    const isImageExt = Object.hasOwn(IMAGE_MIME, ext);
    const forceFull = shouldForceFull(filePath);
    const allowStub = !force && (!forceFull || (mode === "full" && !lineNumbers &&
      hasDeliveredSinceLastEdit(filePath, sessionId, textDeliveryKey)));
    if (fileStat && allowStub && await isFileUnchanged(filePath, sessionId, textDeliveryKey, fileStat, true)) {
      if (forceFull) recordDedupDiagnostic("hit");
      const stub = readStubFor(filePath, sessionId);
      recordRead(filePath, false, stub.length);
      return { content: [{ type: "text", text: stub }] };
    }

    let imageMime: string | undefined;
    let isPdf = ext === ".pdf";
    let headerBytes: Buffer | undefined;

    if (isImageExt) {
      imageMime = await sniffImageMime(filePath, ext);
    } else if (ext === "") {
      headerBytes = await readHeader(filePath, 4096);
      imageMime = detectImageMagic(headerBytes);
      if (!imageMime && startsWith(headerBytes, [0x25, 0x50, 0x44, 0x46, 0x2d])) isPdf = true;
    }

    if (imageMime) {
      try {
        if (!force && (await isFileUnchanged(filePath, sessionId, mediaDeliveryKey))) {
          return {
            content: [
              { type: "text", text: readStubFor(filePath, sessionId) },
            ],
          };
        }

        const imageStat = fileStat ?? (await stat(filePath));
        if (imageStat.size > MAX_IMAGE_BYTES) {
          return {
            content: [
              {
                type: "text",
                text: `Image too large (${imageStat.size} bytes, max ${MAX_IMAGE_BYTES}). Resize or crop before reading.`,
              },
            ],
            isError: true,
          };
        }

        // SVG: send as text (it's just XML), keeps the image route for raster only.
        if (ext === ".svg") {
          const { content: svg, contentHash: svgHash } = await readUtf8StrictSnapshot(filePath);
          await updateFileCache(filePath, sessionId, {
            deliveryKey: mediaDeliveryKey,
            content: svg,
            hash: svgHash,
            observed: imageStat,
            emittedChars: svg.length,
          });
          return {
            content: [{ type: "text", text: svg }],
          };
        }

        const buf = await readFile(filePath);
        const data = buf.toString("base64");
        await updateFileCache(filePath, sessionId, {
          deliveryKey: mediaDeliveryKey,
          content: buf,
          hash: hashContent(buf),
          observed: imageStat,
          emittedChars: data.length,
        });

        return {
          content: [
            {
              type: "image",
              data,
              mimeType: imageMime,
            },
          ],
        };
      } catch (error) {
        return {
          content: [
            {
              type: "text",
              text: `Error reading image: ${error instanceof Error ? error.message : String(error)}`,
            },
          ],
          isError: true,
        };
      }
    }

    if (isPdf) {
      try {
        if (!force && (await isFileUnchanged(filePath, sessionId, mediaDeliveryKey))) {
          return {
            content: [
              { type: "text", text: readStubFor(filePath, sessionId) },
            ],
          };
        }

        const fileStat = await stat(filePath);
        if (fileStat.size > MAX_PDF_BYTES) {
          return {
            content: [
              {
                type: "text",
                text: `PDF too large (${fileStat.size} bytes, max ${MAX_PDF_BYTES}).`,
              },
            ],
            isError: true,
          };
        }

        const buf = await readFile(filePath);
        const blob = buf.toString("base64");
        await updateFileCache(filePath, sessionId, {
          deliveryKey: mediaDeliveryKey,
          content: buf,
          hash: hashContent(buf),
          observed: fileStat,
          emittedChars: blob.length,
        });
        return {
          content: [
            {
              type: "resource",
              resource: {
                uri: `file://${filePath}`,
                mimeType: "application/pdf",
                blob,
              },
            },
          ],
        };
      } catch (error) {
        return {
          content: [
            {
              type: "text",
              text: `Error reading PDF: ${error instanceof Error ? error.message : String(error)}`,
            },
          ],
          isError: true,
        };
      }
    }

    // Guard every text path against binary content. Combine the header sniff
    // (already done for extensionless files) and binary check into one open.
    if (headerBytes === undefined && !BINARY_EXTENSIONS.has(ext)) {
      headerBytes = await readHeader(filePath, 4096);
    }
    if (isBinaryHeader(headerBytes ?? Buffer.alloc(0), ext)) {
      return {
        content: [
          { type: "text", text: `Cannot read binary file: ${filePath}` },
        ],
        isError: true,
      };
    }

    let autoSignaturesLines: number | undefined;
    if (mode === "auto") {
      mode = "full";
      if (offset === 1 && !lineNumbers) {
        try {
          const { content } = await readUtf8StrictSnapshot(filePath);
          const lines = content.split("\n");
          if (lines.length > limit) {
            const sigs = formatSignatures(content, ext);
            if (sigs && sigs.length < content.length / 2) {
              mode = "signatures";
              autoSignaturesLines = lines.length;
            }
          }
        } catch {
          mode = "full";
        }
      }
    }

    // Plain full re-read of a file whose last full content this session
    // received is snapshotted: answer with a diff when it changed. Checked
    // before the recently-edited bypass on purpose — a diff is lossless, and
    // re-reading right after an edit is where it saves the most.
    let snapshot: Awaited<ReturnType<typeof readUtf8StrictSnapshot>> | undefined;
    let hadPrevSnapshot = false;
    if (mode === "full" && offset === 1 && !lineNumbers && !force && !isSubagentContext()) {
      const prev = getSnapshot(sessionId, filePath);
      if (prev) {
        hadPrevSnapshot = true;
        try {
          snapshot = await readUtf8StrictSnapshot(filePath);
          const { content, contentHash } = snapshot;
          if (contentHash !== prev.hash) {
            const sel = selectLines(content.split("\n"), 1, limit, false);
            const diff = !sel.truncated && sel.body === content
              ? unifiedDiff(prev.content, content)
              : null;
            if (diff && diff.length < DIFF_MAX_RATIO * content.length) {
              const text = `${DIFF_HEADER}\n${diff}`;
              rememberSnapshot(sessionId, filePath, contentHash, content);
              await updateFileCache(filePath, sessionId, {
                deliveryKey: textDeliveryKey,
                content,
                hash: contentHash,
                observed: fileStat,
                emittedChars: text.length,
              });
              recordRead(filePath, false, text.length);
              return { content: [{ type: "text", text }] };
            }
          }
        } catch {
          // Fall through; the normal path reports read errors.
        }
      }
    }

    if (allowStub && await isFileUnchanged(filePath, sessionId, textDeliveryKey, fileStat, false, snapshot?.contentHash)) {
      if (forceFull) recordDedupDiagnostic("hit");
      const stub = readStubFor(filePath, sessionId);
      recordRead(filePath, false, stub.length);
      return { content: [{ type: "text", text: stub }] };
    }

    if (
      !forceFull &&
      mode === "full" &&
      !lineNumbers &&
      !force &&
      !isSubagentContext() &&
      !hadPrevSnapshot &&
      Number.isInteger(offset) &&
      Number.isInteger(limit) &&
      limit > 0 &&
      offset >= 1 &&
      fileStat !== undefined &&
      fileStat.size > MAX_SNAPSHOT_FILE_BYTES + 4
    ) {
      try {
        const { contentHash, sel } = await readBoundedSlice(filePath, offset, limit);
        if (!sel.body && offset !== 1) {
          return { content: [{ type: "text", text: `Offset ${offset} is out of range` }], isError: true };
        }
        if (fitsBudget(sel.body, "read", MAX_BYTES)) {
          const outText = sel.body + truncationHint(sel);
          await updateFileCache(filePath, sessionId, {
            deliveryKey: textDeliveryKey,
            hash: contentHash,
            observed: fileStat,
            emittedChars: outText.length,
          });
          recordRead(filePath, false, outText.length);
          return { content: [{ type: "text", text: outText }] };
        }
      } catch (error) {
        return {
          content: [
            { type: "text", text: await formatReadError(error, filePath) },
          ],
          isError: true,
        };
      }
    }

    try {
      const { content, contentHash } = snapshot ?? await readUtf8StrictSnapshot(filePath);

      if (!forceFull && mode === "aggressive") {
        const compressedContent = aggressiveCompress(content, ext);
        const output =
          compressedContent.length < content.length ? compressedContent : content;
        const compressed = applyBudget(output, "read");
        const wasCompressed = compressed.length < output.length;
        await updateFileCache(filePath, sessionId, {
          deliveryKey: textDeliveryKey,
          content,
          hash: contentHash,
          observed: fileStat,
          emittedChars: compressed.length,
        });
        recordRead(filePath, wasCompressed, compressed.length);
        return {
          content: [{ type: "text", text: compressed }],
        };
      }

      if (!forceFull && mode === "signatures") {
        const sigs = formatSignatures(content, ext);
        const output = sigs || "(no signatures extracted for this file type)";
        const compressed = applyBudget(output, "read");
        const wasCompressed = compressed.length < output.length;
        const text =
          autoSignaturesLines !== undefined
            ? `${compressed}\n\n[cave: signatures of ${autoSignaturesLines} lines; use offset/limit or mode=full for bodies]`
            : compressed;
        await updateFileCache(filePath, sessionId, {
          deliveryKey: textDeliveryKey,
          content,
          hash: contentHash,
          observed: fileStat,
          emittedChars: text.length,
        });
        recordRead(filePath, wasCompressed, text.length);
        return {
          content: [{ type: "text", text }],
        };
      }

      const lines = content.split("\n");
      const sel = selectLines(lines, offset, limit, lineNumbers);
      if (!sel.body && offset !== 1) {
        return { content: [{ type: "text", text: `Offset ${offset} is out of range` }], isError: true };
      }
      // Keep numbered proofs even when an edit or bounce bypasses compression.
      if (forceFull) {
        if (!force && mode === "full" && !lineNumbers && !isSubagentContext()) {
          recordDedupDiagnostic(hasCacheEntry(filePath, sessionId) ? "repeatedMiss" : "coldFirst");
        }
        recordDedupDiagnostic("forcedBypassed");
      }
      const skipPipeline = forceFull || fitsBudget(sel.body, "read", MAX_BYTES);

      let outText: string;
      if (lineNumbers) {
        // Numbered lines defeat cross-file codebook matching; skip it.
        outText = sel.body;
        // Footer for line-range cave__edit: file_hash + range_checksum + line tags above.
        const hash = contentHash;
        const totalLines = lines.length;
        const first = Math.max(1, offset);
        const last = sel.lastReadLine;
        const windowCs =
          last >= first ? rangeChecksum(toLfLines(content), first, last) : "";
        outText +=
          `\n--- cave_edit_meta ---\n` +
          `path: ${filePath}\n` +
          `lines: ${first}-${last} of ${totalLines}\n` +
          (hash ? `file_hash: ${hash.slice(0, 16)}\n` : "") +
          (windowCs ? `range_checksum: ${first}-${last}:${windowCs}\n` : "") +
          `// cave__edit: start_line/end_line/content + expected_hash and/or expected_range_checksum\n`;
      } else if (skipPipeline) {
        outText = sel.body;
      } else {
        addCodebookFile(filePath, content);
        const { text: codebookText, legend } = compressWithCodebook(sel.body);
        outText = legend ? `${codebookText}\n\n${legend}` : codebookText;
      }
      outText += truncationHint(sel);

      if (skipPipeline) {
        rememberIfFull(sessionId, filePath, contentHash, content, sel, offset, lineNumbers);
        await updateFileCache(filePath, sessionId, {
          deliveryKey: textDeliveryKey,
          content,
          hash: contentHash,
          observed: fileStat,
          emittedChars: outText.length,
        });
        recordRead(filePath, false, outText.length);
        return { content: [{ type: "text", text: outText }] };
      }

      const compressed = applyBudget(outText, "read");
      const wasCompressed = compressed.length < sel.body.length;
      await updateFileCache(filePath, sessionId, {
        deliveryKey: textDeliveryKey,
        content,
        hash: contentHash,
        observed: fileStat,
        emittedChars: compressed.length,
      });
      recordRead(filePath, wasCompressed, compressed.length);

      return {
        content: [
          {
            type: "text",
            text: compressed,
          },
        ],
      };
    } catch (error) {
      return {
        content: [
          { type: "text", text: await formatReadError(error, filePath) },
        ],
        isError: true,
      };
    }
  },
};
