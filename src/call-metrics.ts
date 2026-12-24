import {
  closeSync,
  constants,
  fstatSync,
  lstatSync,
  mkdirSync,
  openSync,
  readSync,
  readdirSync,
  unlinkSync,
  writeSync,
} from "fs";
import { homedir } from "os";
import { join } from "path";

// Local, privacy-safe MCP call timing.
//
// One JSON object per line is appended to a daily UTC file. Only fixed
// allowlisted fields are ever written: no arguments, identifiers, paths or
// content. Recording is best-effort and must never affect a tool response.

export const FALLBACK_METRIC_VERSION = "0.9.0";

export type MetricsHost = "codex" | "opencode" | "cursor" | "claude" | "unknown";
export type MetricsRuntime = "ts" | "go" | "blood" | "hook";
export type MetricsEvent = "call" | "register" | "drain" | "notify";

export interface RecordMetricInput {
  version?: unknown;
  host?: unknown;
  runtime?: unknown;
  event?: unknown;
  ok?: unknown;
  ms?: unknown;
  tool?: unknown;
  lagMs?: unknown;
  env?: Record<string, string | undefined>;
  now?: unknown;
}

interface MetricRecord {
  ts: number;
  version: string;
  host: MetricsHost;
  runtime: MetricsRuntime;
  event: MetricsEvent;
  ok: boolean;
  ms: number;
  tool?: string;
  lagMs?: number;
}

const HOSTS = new Set<string>(["codex", "opencode", "cursor", "claude", "unknown"]);
const RUNTIMES = new Set<string>(["ts", "go", "blood", "hook"]);
const EVENTS = new Set<string>(["call", "register", "drain", "notify"]);

// The fixed dispatch allowlist (mirrors src/dispatch.ts TOOL_NAMES). Raw
// caller-supplied names are never persisted: anything that does not
// canonicalize to one of these is omitted from the record entirely.
export const METRIC_TOOL_NAMES = [
  "cave__read",
  "cave__bash",
  "cave__bash_start",
  "cave__bash_status",
  "cave__bash_stop",
  "cave__grep",
  "cave__find",
  "cave__ls",
  "cave__write",
  "cave__invalidate",
  "cave__edit",
  "cave__apply_patch",
  "cave__websearch",
  "cave__webfetch",
  "cave__compress",
  "cave__status",
  "cave__configure",
] as const;

const TOOL_SET = new Set<string>(METRIC_TOOL_NAMES);
const TOOL_SUFFIXES = new Set<string>(METRIC_TOOL_NAMES.map((name) => name.slice("cave__".length)));

const VERSION_PATTERN = /^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/;
const DATED_LOG_PATTERN = /^(\d{4})-(\d{2})-(\d{2})\.jsonl$/;
const DAY_MS = 86_400_000;
const RETENTION_DAYS = 30;

export function canonicalToolName(tool: unknown): string | undefined {
  if (typeof tool !== "string") return undefined;
  const name = tool.trim();
  if (!name) return undefined;
  if (TOOL_SET.has(name)) return name;
  // Host-prefixed spellings used by real clients, e.g.
  // "cave-tools_cave__bash_start" and "mcp__cave-tools__cave__bash_status":
  // the canonical name is the cave__ suffix at the end.
  const caveIndex = name.lastIndexOf("cave__");
  if (caveIndex >= 0) {
    const candidate = name.slice(caveIndex);
    if (TOOL_SET.has(candidate)) return candidate;
  }
  // Bare suffixes ("bash_start") canonicalize to the cave__ form.
  if (TOOL_SUFFIXES.has(name)) return `cave__${name}`;
  return undefined;
}

function envHas(env: Record<string, string | undefined>, key: string): boolean {
  const value = env[key];
  return typeof value === "string" && value.trim() !== "";
}

function envHasAny(env: Record<string, string | undefined>, keys: readonly string[]): boolean {
  return keys.some((key) => envHas(env, key));
}

// Specific host env keys already used elsewhere in this codebase. Probed by
// name only: no full-environment scan on the tool-call path.
const OPENCODE_ENV_KEYS = ["OPENCODE", "OPENCODE_CONFIG_DIR", "OPENCODE_DB", "OPENCODE_DB_PATH"] as const;
const CODEX_ENV_KEYS = ["CODEX_HOME", "CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_CI"] as const;
const CURSOR_ENV_KEYS = ["CURSOR_TASK_ID", "CURSOR_AGENT", "CURSOR_SESSION_ID", "CURSOR_TRACE_ID"] as const;
const CLAUDE_ENV_KEYS = ["CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_SUBAGENT"] as const;

function clientInfoName(meta: Record<string, unknown>): string {
  const info = meta["io.modelcontextprotocol/clientInfo"] ?? meta["clientInfo"];
  if (typeof info === "string") return info;
  if (info && typeof info === "object") {
    const name = (info as Record<string, unknown>)["name"];
    if (typeof name === "string") return name;
  }
  return "";
}

function hostFromClientName(name: string): MetricsHost | undefined {
  const lower = name.toLowerCase();
  if (lower.includes("opencode")) return "opencode";
  if (lower.includes("codex")) return "codex";
  if (lower.includes("cursor")) return "cursor";
  if (lower.includes("claude")) return "claude";
  return undefined;
}

export function detectMetricsHost(
  env: Record<string, string | undefined> = process.env,
  meta?: Record<string, unknown> | null,
  initializedClientName?: string,
): MetricsHost {
  // Existing MCP-layer signals first: this codebase already keys opencode
  // off the namespaced session-id _meta entry in src/index.ts, and modern
  // clients carry clientInfo in per-request _meta.
  if (meta && typeof meta === "object") {
    if (meta["ai.opencode/sessionID"] != null) return "opencode";
    const fromMeta = hostFromClientName(clientInfoName(meta));
    if (fromMeta) return fromMeta;
  }
  // The clientInfo captured by the SDK at initialize time is the session's
  // own identity; it outranks process env (which a shared daemon inherits
  // from whoever spawned it).
  if (initializedClientName) {
    const fromClient = hostFromClientName(initializedClientName);
    if (fromClient) return fromClient;
  }
  // Environment signals already used elsewhere in this codebase
  // (OPENCODE_* config/db keys, CODEX_*/CURSOR_* host keys, CLAUDE_CODE_*).
  if (envHasAny(env, OPENCODE_ENV_KEYS)) return "opencode";
  if (envHasAny(env, CODEX_ENV_KEYS)) return "codex";
  if (envHasAny(env, CURSOR_ENV_KEYS)) return "cursor";
  if (envHasAny(env, CLAUDE_ENV_KEYS)) return "claude";
  return "unknown";
}

export function callMetricsDir(env: Record<string, string | undefined> = process.env): string {
  const raw = env.CAVE_TOOLS_METRICS_DIR;
  if (typeof raw === "string" && raw !== "") return raw;
  const dataDir = env.CAVE_TOOLS_DATA_DIR;
  if (typeof dataDir === "string" && dataDir !== "") return join(dataDir, "metrics");
  return join(homedir(), ".cache", "cave-tools", "metrics");
}

export function metricsDisabled(env: Record<string, string | undefined> = process.env): boolean {
  const value = env.CAVE_TOOLS_METRICS;
  return typeof value === "string" && value.trim().toLowerCase() === "off";
}

function sanitizeVersion(version: unknown): string {
  return typeof version === "string" && VERSION_PATTERN.test(version)
    ? version
    : FALLBACK_METRIC_VERSION;
}

function sanitizeDuration(value: unknown): number {
  // Fractional milliseconds are preserved: sub-ms calls must not collapse
  // to a synthetic 0.
  return typeof value === "number" && Number.isFinite(value) ? Math.max(0, value) : 0;
}

const RECORD_KEYS = new Set(["ts", "version", "host", "runtime", "event", "ok", "ms", "tool", "lagMs"]);

// A dated log is only ever pruned when its first line is a record matching
// this schema exactly (allowlisted keys/values, sane types) and its ts
// falls on the UTC date in its file name. Anything else is left alone, so
// no unrelated file can be lost to retention.
function isValidMetricLine(line: string, dateStr: string): boolean {
  let value: unknown;
  try {
    value = JSON.parse(line);
  } catch {
    return false;
  }
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const record = value as Record<string, unknown>;
  for (const key of Object.keys(record)) {
    if (!RECORD_KEYS.has(key)) return false;
  }
  for (const key of ["ts", "version", "host", "runtime", "event", "ok", "ms"]) {
    if (!(key in record)) return false;
  }
  if (typeof record.ts !== "number" || !Number.isInteger(record.ts)) return false;
  if (typeof record.version !== "string" || !VERSION_PATTERN.test(record.version)) return false;
  if (typeof record.host !== "string" || !HOSTS.has(record.host)) return false;
  if (typeof record.runtime !== "string" || !RUNTIMES.has(record.runtime)) return false;
  if (typeof record.event !== "string" || !EVENTS.has(record.event)) return false;
  if (typeof record.ok !== "boolean") return false;
  if (typeof record.ms !== "number" || !Number.isFinite(record.ms) || record.ms < 0) return false;
  if ("tool" in record && (typeof record.tool !== "string" || !TOOL_SET.has(record.tool))) return false;
  if ("lagMs" in record && (typeof record.lagMs !== "number" || !Number.isFinite(record.lagMs) || record.lagMs < 0)) return false;
  const tsDate = new Date(record.ts);
  if (Number.isNaN(tsDate.getTime())) return false;
  return tsDate.toISOString().slice(0, 10) === dateStr;
}

function firstLineIsValidMetric(dir: string, name: string, dateStr: string): boolean {
  let fd: number | undefined;
  try {
    fd = openSync(join(dir, name), constants.O_RDONLY | (constants.O_NOFOLLOW ?? 0));
    if (!fstatSync(fd).isFile()) return false;
    const buffer = Buffer.alloc(8192);
    const bytes = readSync(fd, buffer, 0, buffer.length, 0);
    if (bytes === 0) return false;
    const text = buffer.subarray(0, bytes).toString("utf-8");
    const newline = text.indexOf("\n");
    return isValidMetricLine(newline >= 0 ? text.slice(0, newline) : text, dateStr);
  } catch {
    return false;
  } finally {
    if (fd !== undefined) {
      try {
        closeSync(fd);
      } catch {}
    }
  }
}

// Pruning runs only when this write creates today's log file (see
// recordMetric), and only ever removes dated logs older than the retention
// window whose first line validates against the schema for their file date.
function pruneOldLogs(dir: string, now: Date): void {
  try {
    const todayMs = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate());
    const cutoffMs = todayMs - RETENTION_DAYS * DAY_MS;
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      if (!entry.isFile()) continue;
      const name = entry.name;
      const match = DATED_LOG_PATTERN.exec(name);
      if (!match) continue;
      const year = Number(match[1]);
      const month = Number(match[2]);
      const day = Number(match[3]);
      const dateMs = Date.UTC(year, month - 1, day);
      const parsed = new Date(dateMs);
      if (
        parsed.getUTCFullYear() !== year ||
        parsed.getUTCMonth() !== month - 1 ||
        parsed.getUTCDate() !== day
      ) {
        continue;
      }
      if (dateMs >= cutoffMs) continue;
      if (!firstLineIsValidMetric(dir, name, name.slice(0, 10))) continue;
      try {
        unlinkSync(join(dir, name));
      } catch {
        // best effort
      }
    }
  } catch {
    // best effort
  }
}

export function recordMetric(input: RecordMetricInput = {}): boolean {
  try {
    const env = input.env ?? process.env;
    if (metricsDisabled(env)) return false;

    const nowMs =
      typeof input.now === "number" && Number.isFinite(input.now) ? input.now : Date.now();
    const now = new Date(nowMs);
    if (Number.isNaN(now.getTime())) return false;

    const tool = canonicalToolName(input.tool);
    const record: MetricRecord = {
      ts: nowMs,
      version: sanitizeVersion(input.version),
      host: HOSTS.has(input.host as string) ? (input.host as MetricsHost) : "unknown",
      runtime: RUNTIMES.has(input.runtime as string) ? (input.runtime as MetricsRuntime) : "ts",
      event: EVENTS.has(input.event as string) ? (input.event as MetricsEvent) : "call",
      ok: input.ok === true,
      ms: sanitizeDuration(input.ms),
    };
    if (tool) record.tool = tool;
    if (typeof input.lagMs === "number" && Number.isFinite(input.lagMs)) {
      record.lagMs = sanitizeDuration(input.lagMs);
    }

    const dir = callMetricsDir(env);
    // An existing metrics folder is used exactly as found: never chmodded,
    // and never followed when it is a symlink. Only a folder we create gets
    // the private 0700 mode from mkdir itself.
    let dirInfo;
    try {
      dirInfo = lstatSync(dir);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT") return false;
      mkdirSync(dir, { recursive: true, mode: 0o700 });
      dirInfo = lstatSync(dir);
    }
    if (dirInfo.isSymbolicLink() || !dirInfo.isDirectory()) return false;

    const file = join(dir, `${now.toISOString().slice(0, 10)}.jsonl`);
    // Never append through a symlink (or onto a non-regular file): refuse
    // the write instead. O_NOFOLLOW closes the remaining race on POSIX.
    try {
      const info = lstatSync(file);
      if (info.isSymbolicLink() || !info.isFile()) return false;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT") return false;
    }
    const noFollow = constants.O_NOFOLLOW ?? 0;
    let fd: number;
    let created = false;
    try {
      fd = openSync(file, constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL | constants.O_APPEND | noFollow, 0o600);
      created = true;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "EEXIST") return false;
      fd = openSync(file, constants.O_WRONLY | constants.O_APPEND | noFollow);
    }
    try {
      if (!fstatSync(fd).isFile()) return false;
      // Prune only on creation of today's log file.
      if (created) pruneOldLogs(dir, now);
      writeSync(fd, `${JSON.stringify(record)}\n`);
    } finally {
      closeSync(fd);
    }
    return true;
  } catch {
    return false;
  }
}

export function recordCallMetric(input: RecordMetricInput = {}): boolean {
  return recordMetric({ ...input, runtime: input.runtime ?? "ts", event: "call" });
}
