import type { Tool } from "@modelcontextprotocol/sdk/types.js";
import type { ToolResult } from "../types.js";
import { applyBudget } from "../compression/utils.js";
import { archiveHandle } from "../compression/archive.js";
import { redactSecrets } from "../compression/redact.js";

const MAX_RESPONSE_BYTES = 5 * 1024 * 1024; // 5MB
const MAX_REDIRECTS = 10;
const REDIRECT_STATUSES = new Set([301, 302, 303, 307, 308]);
const DEFAULT_TIMEOUT_SECONDS = 30;
const MAX_TIMEOUT_SECONDS = 120;

// User-Agent mirrors opencode 2.0 (openCodeUserAgent): an honest bot string
// rather than a browser impersonation.
const OPENCODE_UA =
  "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; OpenCode-User/1.0; +https://opencode.ai";

interface WebFetchInput {
  url: string;
  format: "text" | "markdown" | "html";
  timeout: number;
  redact_secrets: boolean;
}

function acceptFor(format: WebFetchInput["format"]): string {
  switch (format) {
    case "markdown":
      return "text/markdown;q=1.0, text/x-markdown;q=0.9, text/plain;q=0.8, text/html;q=0.7, */*;q=0.1";
    case "text":
      return "text/plain;q=1.0, text/markdown;q=0.9, text/html;q=0.8, */*;q=0.1";
    case "html":
      return "text/html;q=1.0, application/xhtml+xml;q=0.9, text/plain;q=0.8, text/markdown;q=0.7, */*;q=0.1";
  }
}

function parseInput(args: Record<string, unknown>): WebFetchInput {
  const url = String(args.url || "").trim();
  const format = args.format === "text" || args.format === "html" ? args.format : "markdown";
  const rawTimeout = Number(args.timeout);
  const timeout = Number.isFinite(rawTimeout) && rawTimeout > 0
    ? Math.min(Math.trunc(rawTimeout), MAX_TIMEOUT_SECONDS)
    : DEFAULT_TIMEOUT_SECONDS;
  return { url, format, timeout, redact_secrets: args.redact_secrets !== false };
}

function isCloudflareChallenge(response: Response): boolean {
  return (
    response.status === 403 &&
    response.headers.get("cf-mitigated") === "challenge"
  );
}

class CloudflareChallengeError extends Error {
  constructor() {
    super("Cloudflare bot challenge");
    this.name = "CloudflareChallengeError";
  }
}

interface FetchResult {
  buffer: ArrayBuffer;
  contentType: string;
}

async function cancelResponseBody(response: Response): Promise<void> {
  try {
    await response.body?.cancel();
  } catch {
    // Ignore bodies that are already consumed or locked.
  }
}

function sameOrigin(a: string, b: string): boolean {
  try {
    return new URL(a).origin === new URL(b).origin;
  } catch {
    return false;
  }
}

async function fetchBounded(
  url: string,
  headers: Record<string, string>,
  timeoutSeconds: number,
): Promise<FetchResult> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutSeconds * 1000);
  try {
    let currentUrl = url;
    let currentHeaders = headers;
    let redirects = 0;
    while (true) {
      const response = await fetch(currentUrl, {
        method: "GET",
        headers: currentHeaders,
        signal: controller.signal,
        redirect: "manual",
      });

      // Cloudflare bot challenge: caller retries with honest UA.
      if (isCloudflareChallenge(response)) {
        await cancelResponseBody(response);
        throw new CloudflareChallengeError();
      }

      const location = response.headers.get("location");
      if (REDIRECT_STATUSES.has(response.status) && location) {
        await cancelResponseBody(response);
        if (redirects >= MAX_REDIRECTS) {
          throw new Error(`Too many redirects (more than ${MAX_REDIRECTS})`);
        }
        let next: URL;
        try {
          next = new URL(location, currentUrl);
        } catch {
          throw new Error(`Failed to parse URL from ${location}`);
        }
        if (next.protocol !== "http:" && next.protocol !== "https:") {
          throw new Error("URL must start with http:// or https://");
        }
        if (next.username || next.password) {
          throw new Error("URL must not include credentials");
        }
        next.hash = "";
        if (!sameOrigin(currentUrl, next.href)) {
          currentHeaders = { ...currentHeaders };
          delete currentHeaders.Authorization;
          delete currentHeaders.authorization;
        }
        currentUrl = next.href;
        redirects++;
        continue;
      }

      if (!response.ok) throw new Error(`Request failed with status ${response.status}`);

      const declared = response.headers.get("content-length");
      const parsed = declared ? Number.parseInt(declared, 10) : undefined;
      if (parsed !== undefined && Number.isSafeInteger(parsed) && parsed > MAX_RESPONSE_BYTES) {
        throw new Error("Response too large (exceeds 5MB limit)");
      }
      const buffer = await readBoundedBody(response);
      return {
        buffer,
        contentType: response.headers.get("content-type") || "",
      };
    }
  } catch (error) {
    if (error instanceof CloudflareChallengeError) throw error;
    if (error instanceof Error && error.name === "AbortError") {
      throw new Error(`Request timed out after ${timeoutSeconds}s`);
    }
    throw error;
  } finally {
    clearTimeout(timer);
  }
}

function capUtf8Bytes(text: string, maxBytes: number): string {
  const bytes = Buffer.from(text, "utf-8");
  if (bytes.length <= maxBytes) return text;
  let end = maxBytes;
  while (end > 0 && end < bytes.length && (bytes[end]! & 0xc0) === 0x80) end--;
  return bytes.subarray(0, end).toString("utf-8");
}

async function readBoundedBody(response: Response): Promise<ArrayBuffer> {
  if (!response.body) {
    const buffer = await response.arrayBuffer();
    if (buffer.byteLength > MAX_RESPONSE_BYTES) {
      throw new Error("Response too large (exceeds 5MB limit)");
    }
    return buffer;
  }
  const reader = response.body.getReader();
  const chunks: Uint8Array[] = [];
  let size = 0;
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    if (!value) continue;
    size += value.byteLength;
    if (size > MAX_RESPONSE_BYTES) {
      await reader.cancel();
      throw new Error("Response too large (exceeds 5MB limit)");
    }
    chunks.push(value);
  }
  const out = new Uint8Array(size);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return out.buffer;
}

function isTextualMime(mime: string): boolean {
  return (
    !mime ||
    mime.startsWith("text/") ||
    mime === "application/json" ||
    mime.endsWith("+json") ||
    mime === "application/xml" ||
    mime.endsWith("+xml") ||
    mime === "application/javascript" ||
    mime === "application/x-javascript"
  );
}

// ── Self-contained HTML converters (no external deps) ──────────────────────

// Container skip-tags: have open+close pairs and suppress their inner content.
// Tracked via skipDepth so nested <noscript><style>…</style></noscript> works.
const CONTAINER_SKIP_TAGS = new Set(["script", "style", "noscript", "iframe", "object"]);

// Void elements: never have closing tags, never carry inner content. Dropping
// them must NOT touch skipDepth or everything after <meta charset> would vanish.
// br/hr are void too but stay out of this set: the markdown converter renders
// them explicitly, and this set is checked before the tag handlers run.
const VOID_TAGS = new Set([
  "meta", "link", "base", "img", "input", "area", "source", "track", "col", "wbr", "embed",
]);

const BLOCK_TAGS = new Set(["p", "div", "section", "article", "header", "footer", "main", "aside", "li", "tr", "blockquote"]);
const HEADING_TAGS: Record<string, string> = { h1: "#", h2: "##", h3: "###", h4: "####", h5: "#####", h6: "######" };

interface TagToken {
  tag: string;
  attrs: Record<string, string>;
  closing: boolean;
  self: boolean;
}

function parseAttrs(span: string): Record<string, string> {
  const attrs: Record<string, string> = {};
  const re = /([a-zA-Z_:][a-zA-Z0-9_:.-]*)\s*(?:=\s*"([^"]*)"|\s*=\s*'([^']*)'|\s*=\s*([^\s>]+))?/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(span)) !== null) {
    attrs[m[1].toLowerCase()] = m[2] ?? m[3] ?? m[4] ?? "";
  }
  return attrs;
}

function tokenizeHtml(html: string): Array<{ type: "text"; text: string } | { type: "tag"; token: TagToken }> {
  const tokens: Array<{ type: "text"; text: string } | { type: "tag"; token: TagToken }> = [];
  let i = 0;
  while (i < html.length) {
    const lt = html.indexOf("<", i);
    if (lt === -1) {
      tokens.push({ type: "text", text: html.slice(i) });
      break;
    }
    if (lt > i) tokens.push({ type: "text", text: html.slice(i, lt) });
    const gt = html.indexOf(">", lt);
    if (gt === -1) {
      tokens.push({ type: "text", text: html.slice(lt) });
      break;
    }
    const inner = html.slice(lt + 1, gt);
    const closing = inner.startsWith("/");
    const body = closing ? inner.slice(1) : inner;
    const self = body.endsWith("/");
    const tagBody = self ? body.slice(0, -1) : body;
    const space = tagBody.search(/\s/);
    const tag = (space === -1 ? tagBody : tagBody.slice(0, space)).toLowerCase();
    const attrs = space === -1 ? {} : parseAttrs(tagBody.slice(space + 1));
    tokens.push({ type: "tag", token: { tag, attrs, closing, self } });
    i = gt + 1;
  }
  return tokens;
}

function decodeEntities(text: string): string {
  return text
    .replace(/&nbsp;/gi, " ")
    .replace(/&amp;/gi, "&")
    .replace(/&lt;/gi, "<")
    .replace(/&gt;/gi, ">")
    .replace(/&quot;/gi, '"')
    .replace(/&#39;/gi, "'")
    .replace(/&apos;/gi, "'")
    .replace(/&#(\d+);/g, (_, d) => {
      const n = Number(d);
      return n <= 0x10ffff ? String.fromCodePoint(n) : "";
    })
    .replace(/&#x([0-9a-f]+);/gi, (_, h) => {
      const n = parseInt(h, 16);
      return n <= 0x10ffff ? String.fromCodePoint(n) : "";
    });
}

// Plain-text extraction: drop skip tags entirely, emit text from the rest.
function extractTextFromHtml(html: string): string {
  const tokens = tokenizeHtml(html);
  let out = "";
  let skipDepth = 0;
  for (const tok of tokens) {
    if (tok.type === "tag") {
      const { tag, closing } = tok.token;
      if (VOID_TAGS.has(tag)) continue;
      if (CONTAINER_SKIP_TAGS.has(tag)) {
        if (!closing) skipDepth++;
        else if (skipDepth > 0) skipDepth--;
      } else if (!closing && BLOCK_TAGS.has(tag) && out && !out.endsWith("\n")) {
        out += "\n";
      }
      continue;
    }
    if (skipDepth === 0) out += decodeEntities(tok.text);
  }
  return out.replace(/\n{3,}/g, "\n\n").trim();
}

// Lightweight HTML → markdown. Handles headings, links, lists, emphasis, code,
// blockquotes, hr. Unknown tags fall back to their inner text.
function convertHtmlToMarkdown(html: string): string {
  const tokens = tokenizeHtml(html);
  const out: string[] = [];
  let skipDepth = 0;
  let preDepth = 0;
  const listStack: Array<{ ordered: boolean; index: number }> = [];
  const linkHrefStack: string[] = [];

  const pushText = (text: string) => {
    if (skipDepth > 0) return;
    const decoded = decodeEntities(text);
    if (decoded) out.push(decoded);
  };

  for (const tok of tokens) {
    if (tok.type === "text") {
      pushText(tok.text);
      continue;
    }
    const { tag, attrs, closing, self } = tok.token;
    if (VOID_TAGS.has(tag)) continue;
    if (CONTAINER_SKIP_TAGS.has(tag)) {
      if (!closing && !self) skipDepth++;
      else if (closing && skipDepth > 0) skipDepth--;
      continue;
    }
    if (skipDepth > 0) continue;

    if (Object.hasOwn(HEADING_TAGS, tag) && !closing) {
      out.push(`\n\n${HEADING_TAGS[tag]} `);
    } else if (tag === "br" && !closing) {
      out.push("\n");
    } else if (tag === "a" && !closing && attrs.href) {
      linkHrefStack.push(attrs.href);
      out.push("[");
    } else if (tag === "a" && closing) {
      const href = linkHrefStack.pop() ?? "";
      out.push(`](${href})`);
    } else if ((tag === "strong" || tag === "b") && !closing) {
      out.push("**");
    } else if ((tag === "strong" || tag === "b") && closing) {
      out.push("**");
    } else if ((tag === "em" || tag === "i") && !closing) {
      out.push("*");
    } else if ((tag === "em" || tag === "i") && closing) {
      out.push("*");
    } else if ((tag === "code" || tag === "kbd" || tag === "samp") && !closing) {
      if (preDepth === 0) out.push("`");
    } else if ((tag === "code" || tag === "kbd" || tag === "samp") && closing) {
      if (preDepth === 0) out.push("`");
    } else if (tag === "pre" && !closing) {
      preDepth++;
      out.push("\n```\n");
    } else if (tag === "pre" && closing) {
      if (preDepth > 0) preDepth--;
      out.push("\n```\n");
    } else if (tag === "blockquote" && !closing) {
      out.push("\n> ");
    } else if (tag === "hr" && !closing) {
      out.push("\n\n---\n\n");
    } else if (tag === "ul" && !closing) {
      listStack.push({ ordered: false, index: 0 });
      out.push("\n");
    } else if (tag === "ul" && closing) {
      listStack.pop();
      out.push("\n");
    } else if (tag === "ol" && !closing) {
      listStack.push({ ordered: true, index: 0 });
      out.push("\n");
    } else if (tag === "ol" && closing) {
      listStack.pop();
      out.push("\n");
    } else if (tag === "li" && !closing) {
      const frame = listStack[listStack.length - 1];
      if (frame) {
        frame.index += 1;
        const marker = frame.ordered ? `${frame.index}. ` : "- ";
        out.push(`\n${"  ".repeat(listStack.length - 1)}${marker}`);
      } else {
        out.push("\n- ");
      }
    } else if (BLOCK_TAGS.has(tag) || tag === "body" || tag === "html") {
      if (!closing && !self && out.length && out[out.length - 1] !== "\n") out.push("\n");
      if ((closing || self) && out.length && out[out.length - 1] !== "\n") out.push("\n");
    }
  }

  let text = out.join("");
  // Collapse stray whitespace from inline concatenation while preserving
  // fenced code blocks and explicit newlines.
  text = text
    .replace(/[ \t]+\n/g, "\n")
    .replace(/\n{3,}/g, "\n\n")
    .replace(/[ \t]{2,}/g, " ")
    .trim();
  return text;
}

export const webfetchTool: Tool & {
  handler: (args: Record<string, unknown>) => Promise<ToolResult>;
} = {
  name: "cave__webfetch",
  annotations: { readOnlyHint: true, openWorldHint: true },
  description:
    "Use instead of WebFetch. Returns markdown/text/html; non-text content rejected, non-2xx is an error. Follows redirects; any http(s) URL incl. localhost.",
  inputSchema: {
    type: "object",
    properties: {
      url: { type: "string" },
      format: {
        type: "string",
        enum: ["text", "markdown", "html"],
        description: "Default markdown",
      },
      timeout: { type: "number", description: `Seconds, max ${MAX_TIMEOUT_SECONDS}` },
      redact_secrets: { type: "boolean", description: "false skips redaction" },
    },
    required: ["url"],
  },
  handler: async (args) => {
    const input = parseInput(args);
    if (!input.url) {
      return { content: [{ type: "text", text: "Error: url is required" }], isError: true };
    }
    if (!/^https?:\/\//i.test(input.url)) {
      return {
        content: [{ type: "text", text: "URL must start with http:// or https://" }],
        isError: true,
      };
    }
    try {
      const parsed = new URL(input.url);
      if (parsed.username || parsed.password) {
        return {
          content: [{ type: "text", text: "URL must not include credentials" }],
          isError: true,
        };
      }
    } catch {
      // Let fetchBounded surface the URL parse error.
    }
    const url = input.url;

    const headers: Record<string, string> = {
      "User-Agent": OPENCODE_UA,
      Accept: acceptFor(input.format),
      "Accept-Language": "en-US,en;q=0.9",
    };

    try {
      let result: FetchResult;
      try {
        result = await fetchBounded(url, headers, input.timeout);
      } catch (error) {
        // Retry with honest UA only on Cloudflare bot challenge.
        if (error instanceof CloudflareChallengeError) {
          result = await fetchBounded(url, { ...headers, "User-Agent": "opencode" }, input.timeout);
        } else {
          throw error;
        }
      }

      const mime = result.contentType.split(";")[0]?.trim().toLowerCase() || "";

      // Upstream opencode 2.0 rejects images instead of attaching them, except SVG
      // which is textual XML and follows the +xml text path below.
      if (mime.startsWith("image/") && mime !== "image/svg+xml") {
        throw new Error(`Unsupported fetched image content type: ${mime}`);
      }
      if (!isTextualMime(mime)) {
        throw new Error(`Unsupported fetched file content type: ${mime}`);
      }

      const content = new TextDecoder().decode(result.buffer);
      let output: string;
      if (input.format === "html") {
        output = content;
      } else if (input.format === "text") {
        output = result.contentType.includes("text/html") ? extractTextFromHtml(content) : content;
      } else {
        output = result.contentType.includes("text/html") ? convertHtmlToMarkdown(content) : content;
      }

      output = capUtf8Bytes(output, MAX_RESPONSE_BYTES);
      if (input.redact_secrets) output = redactSecrets(output);
      output = capUtf8Bytes(output, MAX_RESPONSE_BYTES);
      const full = output;
      output = applyBudget(output, "web");
      const handle = await archiveHandle(full, output, `webfetch:${url}`);
      return { content: [{ type: "text", text: `${output}${handle}` }] };
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      return {
        content: [{ type: "text", text: `Unable to fetch ${input.url}: ${message}` }],
        isError: true,
      };
    }
  },
};
