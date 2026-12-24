// Durable background-job completion notifications shared by Codex and OpenCode.
// The helper is dependency-free Node ESM and is intentionally fail-closed: no
// malformed input or filesystem error may break the host tool hook.
import {
  chmodSync,
  closeSync,
  constants,
  existsSync,
  fchmodSync,
  lstatSync,
  mkdirSync,
  openSync,
  readFileSync,
  readSync,
  readdirSync,
  renameSync,
  statSync,
  unlinkSync,
  watch,
  writeFileSync,
  writeSync,
} from "node:fs";
import { createHash, randomBytes } from "node:crypto";
import { homedir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { performance } from "node:perf_hooks";
import { fileURLToPath } from "node:url";

const VALID_HOSTS = new Set(["codex", "opencode", "cursor"]);
// Exact tool names only. Substring/suffix lookalikes are rejected.
const BASH_START_TOOLS = new Set([
  "cave__bash_start",
  "cave-tools_cave__bash_start",
  "mcp__cave-tools__cave__bash_start",
]);
const JOB_ID_PATTERN = /^j[A-Za-z0-9_-]{1,63}$/;
const SIGNAL_PATTERN = /^[A-Za-z0-9_.+-]{1,64}$/;
const PENDING_VERSION = 1;
const STALE_MS = 24 * 60 * 60 * 1000;
const LOCK_STALE_MS = 10 * 1000;
const LOCK_WAIT_MS = 3000;
const LOCK_RETRY_MIN_MS = 10;
const LOCK_RETRY_MAX_MS = 100;
const WATCH_FALLBACK_MS = 1000;
const NO_WATCH_FALLBACK_MS = 250;
const MAX_WAIT_MS = 540 * 1000;
const MAX_SIDECAR_BYTES = 64 * 1024;
const LOG_TAIL_BYTES = 16384;
const LOG_TAIL_MAX_LINES = 20;
const LOG_TAIL_MAX_CHARS = 1500;
const LOG_TAIL_MAX_LINE_CHARS = 240;
const WATCH_SESSION_FALLBACK_MS = 1000;
const WATCH_SESSION_NO_WATCH_MS = 500;
const WATCH_SESSION_MAX_MS = 30 * 60 * 1000;
const REDACT_PATTERNS = [
  { label: "Bearer token", regex: /(bearer\s+)([a-zA-Z0-9\-_.]{8,})/gi },
  {
    label: "Authorization header",
    regex: /(authorization:\s*(?:basic|bearer|token)\s+)([^\s\r\n\[]+)/gi,
  },
  { label: "AWS key", regex: /(AKIA[0-9A-Z]{16})/g },
  {
    label: "API key param",
    regex:
      /((?:api[_-]?key|apikey|access[_-]?key|secret[_-]?key|token|password|passwd|pwd|secret)\s*[=:]\s*)([^\s\r\n,;&"'\[]+)/gi,
  },
  {
    label: "Private key block",
    regex:
      /(-----BEGIN\s+(?:RSA\s+)?PRIVATE\s+KEY-----)([\s\S]*?)(-----END\s+(?:RSA\s+)?PRIVATE\s+KEY-----)/g,
  },
  { label: "GitHub token", regex: /(gh[pousr]_[a-zA-Z0-9]{20,})/g },
  { label: "GitLab PAT", regex: /(glpat-[A-Za-z0-9_\-]{20,})/g },
  { label: "OpenAI key", regex: /(sk-[A-Za-z0-9]{20,})/g },
  { label: "Anthropic key", regex: /(sk-ant-[A-Za-z0-9_\-]{20,})/g },
  { label: "npm token", regex: /(npm_[A-Za-z0-9]{10,})/g },
  {
    label: "JWT",
    regex: /(eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]*)/g,
  },
  {
    label: "Database URL",
    regex: /((?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|rediss?):\/\/[^\s]*:)([^\s]+)(@)/g,
  },
  {
    label: "Generic long secret",
    regex:
      /((?:key|token|secret|password|credential|auth)\s*[=:]\s*['"]?)([a-zA-Z0-9+/=\-_]{32,})(['"]?)/gi,
  },
];
const IS_WIN = process.platform === "win32";
const OWNED_RECORD_PATTERN = /^[0-9a-f]{64}\.json$/;
const OWNED_LOCK_PATTERN = /^[0-9a-f]{64}\.json\.lock$/;
const OWNED_TEMP_PATTERN = /^\.[0-9a-f]{64}\.json\.\d+\.[0-9a-f]{8}\.tmp$/;
const METRICS_HOSTS = new Set(["codex", "opencode", "cursor", "claude", "unknown"]);
const METRICS_EVENTS = new Set(["call", "register", "drain", "notify"]);
const METRICS_RUNTIMES = new Set(["ts", "go", "blood", "hook"]);
const METRICS_KEYS = new Set([
  "ts",
  "version",
  "host",
  "runtime",
  "event",
  "ok",
  "ms",
  "tool",
  "lagMs",
]);
const METRICS_RUNTIME = "hook";
const METRICS_FALLBACK_VERSION = "0.10.0";
const METRICS_PACKAGE_NAME = "@groobybugs/cave-tools";
const METRICS_RETENTION_MS = 30 * 24 * 60 * 60 * 1000;
const METRICS_FILE_PATTERN = /^\d{4}-\d{2}-\d{2}\.jsonl$/;
const METRICS_VERSION_PATTERN = /^\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?$/;
let metricsVersionCache;

function caveToolsDataDir() {
  const raw = process.env.CAVE_TOOLS_DATA_DIR;
  const override = typeof raw === "string" ? raw.trim() : "";
  return override || join(homedir(), ".cache", "cave-tools");
}

function jobsDir() {
  return join(caveToolsDataDir(), "jobs");
}

function pendingDir() {
  return join(caveToolsDataDir(), "job-notify");
}

function tightenMode(target, mode) {
  if (IS_WIN) return;
  try {
    const current = statSync(target).mode & 0o777;
    if ((current & ~mode) !== 0) chmodSync(target, mode);
  } catch {
    // Best effort only.
  }
}

function ensurePrivateDir(dir) {
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  tightenMode(dir, 0o700);
}

function notificationsDisabled() {
  const raw = process.env.CAVE_TOOLS_JOB_NOTIFY;
  return typeof raw === "string" && raw.trim().toLowerCase() === "off";
}

function failuresOnly() {
  const raw = process.env.CAVE_TOOLS_JOB_NOTIFY_MODE;
  return typeof raw === "string" && raw.trim().toLowerCase() === "failures";
}

function metricsDisabled() {
  const raw = process.env.CAVE_TOOLS_METRICS;
  return typeof raw === "string" && raw.trim().toLowerCase() === "off";
}

function metricsDir() {
  const raw = process.env.CAVE_TOOLS_METRICS_DIR;
  const override = typeof raw === "string" ? raw.trim() : "";
  // Default follows the data dir (homedir/.cache/cave-tools unless overridden),
  // so data-dir-isolated test harnesses also isolate metrics logs.
  return override || join(caveToolsDataDir(), "metrics");
}

function ensureMetricsDir(dir) {
  try {
    let stat;
    try {
      stat = lstatSync(dir);
    } catch (error) {
      if (!error || error.code !== "ENOENT") return false;
      try {
        mkdirSync(dir, { recursive: true, mode: 0o700 });
      } catch (mkdirError) {
        if (!mkdirError || mkdirError.code !== "EEXIST") return false;
      }
      stat = lstatSync(dir);
    }
    // Never chmod an existing dir and never follow a symlinked metrics dir.
    return stat.isDirectory() && !stat.isSymbolicLink();
  } catch {
    return false;
  }
}

function metricHost(host) {
  return typeof host === "string" && METRICS_HOSTS.has(host) ? host : "unknown";
}

function resolveMetricsVersion() {
  if (metricsVersionCache !== undefined) return metricsVersionCache;
  let version = METRICS_FALLBACK_VERSION;
  try {
    let dir = dirname(fileURLToPath(import.meta.url));
    for (let depth = 0; depth < 5; depth += 1) {
      try {
        const parsed = JSON.parse(readFileSync(join(dir, "package.json"), "utf8"));
        if (
          parsed &&
          parsed.name === METRICS_PACKAGE_NAME &&
          typeof parsed.version === "string" &&
          METRICS_VERSION_PATTERN.test(parsed.version)
        ) {
          version = parsed.version;
          break;
        }
      } catch {
        // Try the parent directory, then the immutable fallback.
      }
      const parent = dirname(dir);
      if (parent === dir) break;
      dir = parent;
    }
  } catch {
    // Standalone installs without the root package use the fallback.
  }
  metricsVersionCache = version;
  return version;
}

function metricsDateString(ts) {
  return new Date(ts).toISOString().slice(0, 10);
}

function isValidMetricsDate(date) {
  const year = Number(date.slice(0, 4));
  const month = Number(date.slice(5, 7));
  const day = Number(date.slice(8, 10));
  if (month < 1 || month > 12 || day < 1 || day > 31) return false;
  const parsed = new Date(Date.UTC(year, month - 1, day));
  return (
    parsed.getUTCFullYear() === year &&
    parsed.getUTCMonth() === month - 1 &&
    parsed.getUTCDate() === day
  );
}

function isOwnMetricLog(target, date) {
  let fd;
  try {
    fd = openSync(target, constants.O_RDONLY | (constants.O_NOFOLLOW || 0));
    const buffer = Buffer.alloc(4096);
    const bytes = readSync(fd, buffer, 0, buffer.length, 0);
    if (bytes <= 0) return false;
    const line = buffer.subarray(0, bytes).toString("utf8").split("\n")[0];
    const parsed = JSON.parse(line);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return false;
    for (const key of Object.keys(parsed)) {
      if (!METRICS_KEYS.has(key)) return false;
    }
    if (
      typeof parsed.ts !== "number" ||
      !Number.isFinite(parsed.ts) ||
      parsed.ts <= 0 ||
      metricsDateString(parsed.ts) !== date
    ) {
      return false;
    }
    if (
      typeof parsed.version !== "string" ||
      !METRICS_VERSION_PATTERN.test(parsed.version) ||
      !METRICS_HOSTS.has(parsed.host) ||
      !METRICS_RUNTIMES.has(parsed.runtime) ||
      !METRICS_EVENTS.has(parsed.event) ||
      typeof parsed.ok !== "boolean" ||
      typeof parsed.ms !== "number" ||
      !Number.isFinite(parsed.ms) ||
      parsed.ms < 0
    ) {
      return false;
    }
    if (
      "tool" in parsed &&
      (typeof parsed.tool !== "string" ||
        parsed.tool.length === 0 ||
        parsed.tool.length > 128)
    ) {
      return false;
    }
    if (
      "lagMs" in parsed &&
      (typeof parsed.lagMs !== "number" ||
        !Number.isFinite(parsed.lagMs) ||
        parsed.lagMs < 0)
    ) {
      return false;
    }
    return true;
  } catch {
    return false;
  } finally {
    if (fd !== undefined) {
      try {
        closeSync(fd);
      } catch {
        // Best effort close.
      }
    }
  }
}

function cleanupOldMetricLogs(dir, nowTs) {
  const cutoff = metricsDateString(nowTs - METRICS_RETENTION_MS);
  try {
    for (const name of readdirSync(dir)) {
      if (!METRICS_FILE_PATTERN.test(name)) continue;
      const date = name.slice(0, 10);
      if (date >= cutoff || !isValidMetricsDate(date)) continue;
      const target = join(dir, name);
      try {
        const stat = lstatSync(target);
        if (!stat.isFile() || stat.isSymbolicLink()) continue;
        if (!isOwnMetricLog(target, date)) continue;
        unlinkSync(target);
      } catch {
        // Best effort retention cleanup.
      }
    }
  } catch {
    // Missing or unreadable metrics dir is not an error for the host.
  }
}

function recordMetric(input) {
  try {
    if (metricsDisabled()) return;
    if (!input || !METRICS_EVENTS.has(input.event)) return;
    const ts = Date.now();
    const ms =
      typeof input.ms === "number" && Number.isFinite(input.ms) && input.ms >= 0
        ? input.ms
        : 0;
    const record = {
      ts,
      version: resolveMetricsVersion(),
      host: metricHost(input.host),
      runtime: METRICS_RUNTIME,
      event: input.event,
      ok: input.ok === true,
      ms,
    };
    if (
      input.event === "register" &&
      typeof input.tool === "string" &&
      BASH_START_TOOLS.has(input.tool)
    ) {
      record.tool = "cave__bash_start";
    }
    if (
      input.event === "notify" &&
      typeof input.lagMs === "number" &&
      Number.isFinite(input.lagMs) &&
      input.lagMs >= 0
    ) {
      record.lagMs = input.lagMs;
    }
    const dir = metricsDir();
    if (!ensureMetricsDir(dir)) return;
    const filePath = join(dir, `${metricsDateString(ts)}.jsonl`);
    let existed = false;
    try {
      const stat = lstatSync(filePath);
      existed = true;
      if (!stat.isFile() || stat.isSymbolicLink()) return;
    } catch (error) {
      if (!error || error.code !== "ENOENT") return;
    }
    const flags =
      constants.O_WRONLY |
      constants.O_CREAT |
      constants.O_APPEND |
      (constants.O_NOFOLLOW || 0);
    const fd = openSync(filePath, flags, 0o600);
    try {
      if (!IS_WIN) {
        try {
          fchmodSync(fd, 0o600);
        } catch {
          // Best effort permission tightening.
        }
      }
      writeSync(fd, `${JSON.stringify(record)}\n`);
    } finally {
      try {
        closeSync(fd);
      } catch {
        // Best effort close.
      }
    }
    if (!existed) cleanupOldMetricLogs(dir, ts);
  } catch {
    // Metrics are fail-open and must never break the host hook.
  }
}

function validHost(host) {
  return typeof host === "string" && VALID_HOSTS.has(host);
}

function validSession(sessionId) {
  return (
    typeof sessionId === "string" &&
    sessionId.length > 0 &&
    sessionId.length <= 2048 &&
    sessionId.trim().length > 0
  );
}

function validTool(toolName) {
  return typeof toolName === "string" && BASH_START_TOOLS.has(toolName);
}

function strictJobId(jobId) {
  return typeof jobId === "string" && JOB_ID_PATTERN.test(jobId);
}

function scopeHash(host, sessionId) {
  return createHash("sha256")
    .update(host)
    .update("\0")
    .update(sessionId)
    .digest("hex");
}

function recordPathFor(dir, host, sessionId) {
  return join(dir, `${scopeHash(host, sessionId)}.json`);
}

function collectText(value, out, depth = 0) {
  if (value == null || depth > 4) return;
  if (typeof value === "string") {
    if (!out.includes(value)) out.push(value);
    return;
  }
  if (typeof value !== "object") return;
  if (value.isError === true) return;

  const push = (text) => {
    if (typeof text === "string" && !out.includes(text)) out.push(text);
  };

  if (Array.isArray(value)) {
    for (const item of value) {
      if (typeof item === "string") push(item);
      else if (item && typeof item === "object" && typeof item.text === "string") {
        push(item.text);
      }
    }
    return;
  }

  if (Array.isArray(value.content)) {
    for (const block of value.content) {
      if (typeof block === "string") {
        push(block);
      } else if (block && typeof block === "object") {
        if (block.type !== undefined && block.type !== "text") continue;
        if (typeof block.text === "string") push(block.text);
      }
    }
  } else if (typeof value.content === "string") {
    push(value.content);
  }

  if (value.result && typeof value.result === "object") {
    collectText(value.result, out, depth + 1);
  }
  if (typeof value.output === "string") push(value.output);
  else if (value.output && typeof value.output === "object") {
    collectText(value.output, out, depth + 1);
  }
  if (typeof value.text === "string") push(value.text);
}

function extractText(output) {
  if (typeof output === "string") return output;
  if (!output || typeof output !== "object") return "";
  if (output.isError === true) return "";
  const parts = [];
  collectText(output, parts);
  return parts.join("\n");
}

function parseJobStart(output) {
  const text = extractText(output);
  if (!text) return null;

  const jobIds = [];
  const logPaths = [];
  for (const rawLine of text.split(/\r?\n/)) {
    const line = rawLine.trim();
    let match = /^jobId:\s*(\S+)$/.exec(line);
    if (match) {
      jobIds.push(match[1]);
      continue;
    }
    match = /^logPath:\s*(.+)$/.exec(line);
    if (match) {
      logPaths.push(match[1].trim());
    }
  }

  if (jobIds.length !== 1 || logPaths.length !== 1) return null;
  const jobId = jobIds[0];
  const logPath = logPaths[0];
  if (!strictJobId(jobId) || !logPath || logPath.includes("\0")) return null;

  const trustedJobsDir = jobsDir();
  const expectedLogPath = join(trustedJobsDir, `${jobId}.log`);
  if (resolve(expectedLogPath) !== resolve(logPath)) return null;
  if (resolve(dirname(logPath)) !== resolve(trustedJobsDir)) return null;
  if (basename(logPath) !== `${jobId}.log`) return null;

  return { jobId, logPath: expectedLogPath };
}

function sleep(ms) {
  return new Promise((done) => setTimeout(done, ms));
}

function readPendingRecord(recordPath) {
  let stat;
  try {
    stat = lstatSync(recordPath);
  } catch {
    return null;
  }
  if (!stat.isFile() || stat.size > 1024 * 1024) return null;

  let parsed;
  try {
    parsed = JSON.parse(readFileSync(recordPath, "utf8"));
  } catch {
    return null;
  }
  if (
    !parsed ||
    typeof parsed !== "object" ||
    Array.isArray(parsed) ||
    parsed.version !== PENDING_VERSION ||
    !Array.isArray(parsed.pending)
  ) {
    return null;
  }

  const entries = [];
  const seen = new Set();
  for (const item of parsed.pending) {
    if (!item || typeof item !== "object" || Array.isArray(item)) continue;
    const jobId = item.jobId;
    if (!strictJobId(jobId) || seen.has(jobId)) continue;
    const registeredAt =
      typeof item.registeredAt === "number" && Number.isFinite(item.registeredAt)
        ? item.registeredAt
        : stat.mtimeMs;
    seen.add(jobId);
    entries.push({ jobId, registeredAt });
  }
  return { entries, mtimeMs: stat.mtimeMs };
}

function writePendingRecord(recordPath, entries) {
  if (entries.length === 0) {
    try {
      unlinkSync(recordPath);
    } catch (error) {
      if (!error || error.code !== "ENOENT") throw error;
    }
    return;
  }

  const dir = dirname(recordPath);
  ensurePrivateDir(dir);
  const tempPath = join(
    dir,
    `.${basename(recordPath)}.${process.pid}.${randomBytes(4).toString("hex")}.tmp`,
  );
  const body = JSON.stringify({
    version: PENDING_VERSION,
    pending: entries.map((entry) => ({
      jobId: entry.jobId,
      registeredAt: entry.registeredAt,
    })),
  });
  try {
    writeFileSync(tempPath, body, { mode: 0o600, flag: "wx" });
    tightenMode(tempPath, 0o600);
    renameSync(tempPath, recordPath);
    tightenMode(recordPath, 0o600);
  } catch (error) {
    try {
      unlinkSync(tempPath);
    } catch {
      // Best effort cleanup.
    }
    throw error;
  }
}

function lockIsStale(lockPath) {
  try {
    const stat = statSync(lockPath);
    if (Date.now() - stat.mtimeMs > LOCK_STALE_MS) return true;
  } catch {
    return true;
  }
  try {
    const parsed = JSON.parse(readFileSync(lockPath, "utf8"));
    if (
      parsed &&
      Number.isInteger(parsed.pid) &&
      parsed.pid > 0 &&
      parsed.pid !== process.pid
    ) {
      try {
        process.kill(parsed.pid, 0);
      } catch (error) {
        if (error && error.code === "ESRCH") return true;
      }
    }
  } catch {
    // Unreadable lock still obeys the mtime stale bound.
  }
  return false;
}

async function acquireLock(lockPath, timeoutMs = LOCK_WAIT_MS) {
  const waitBudget =
    typeof timeoutMs === "number" && Number.isFinite(timeoutMs) && timeoutMs > 0
      ? timeoutMs
      : 0;
  const deadline = Date.now() + waitBudget;
  let delay = LOCK_RETRY_MIN_MS;
  for (;;) {
    try {
      const fd = openSync(lockPath, "wx", 0o600);
      try {
        writeSync(fd, JSON.stringify({ pid: process.pid, at: Date.now() }));
      } catch {
        // Lock ownership still comes from the exclusive create.
      }
      try {
        closeSync(fd);
      } catch {
        // Best effort.
      }
      tightenMode(lockPath, 0o600);
      return true;
    } catch (error) {
      if (error && error.code === "ENOENT") {
        try {
          ensurePrivateDir(dirname(lockPath));
        } catch {
          return false;
        }
        continue;
      }
      if (!error || error.code !== "EEXIST") return false;
      if (lockIsStale(lockPath)) {
        try {
          unlinkSync(lockPath);
        } catch {
          // Another process may have released or replaced it.
        }
        continue;
      }
      if (Date.now() >= deadline) return false;
      const remaining = deadline - Date.now();
      await sleep(Math.min(delay, remaining));
      delay = Math.min(delay * 2, LOCK_RETRY_MAX_MS);
    }
  }
}

function releaseLock(lockPath) {
  try {
    unlinkSync(lockPath);
  } catch {
    // Best effort.
  }
}

function cleanupStaleFiles(dir, now = Date.now()) {
  try {
    for (const name of readdirSync(dir)) {
      const isRecord = OWNED_RECORD_PATTERN.test(name);
      const isLock = OWNED_LOCK_PATTERN.test(name);
      const isTemp = OWNED_TEMP_PATTERN.test(name);
      if (!isRecord && !isLock && !isTemp) continue;
      const target = join(dir, name);
      let stat;
      try {
        stat = lstatSync(target);
      } catch {
        continue;
      }
      if (!stat.isFile()) continue;
      const staleAfter = isLock ? LOCK_STALE_MS : STALE_MS;
      if (now - stat.mtimeMs <= staleAfter) continue;
      if (isRecord) {
        try {
          const lockStat = statSync(`${target}.lock`);
          if (now - lockStat.mtimeMs <= LOCK_STALE_MS) continue;
        } catch {
          // No live lock protecting the stale record.
        }
      }
      try {
        unlinkSync(target);
      } catch {
        // Best effort.
      }
    }
  } catch {
    // Missing or unreadable directory is not an error for the host.
  }
}

function validResult(value, jobId) {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  if (value.version !== 1 || value.jobId !== jobId) return false;
  if (typeof value.endedAt !== "number" || !Number.isFinite(value.endedAt)) {
    return false;
  }
  const codeOk =
    value.exitCode === null ||
    (typeof value.exitCode === "number" &&
      Number.isFinite(value.exitCode) &&
      Number.isInteger(value.exitCode));
  if (!codeOk) return false;
  const signalOk =
    value.signal === null ||
    (typeof value.signal === "string" && SIGNAL_PATTERN.test(value.signal));
  return signalOk;
}

function readResultSidecar(jobId) {
  const resultPath = join(jobsDir(), `${jobId}.result.json`);
  let stat;
  try {
    stat = lstatSync(resultPath);
  } catch (error) {
    if (error && error.code === "ENOENT") return { state: "pending" };
    return { state: "invalid" };
  }
  if (!stat.isFile() || stat.size > MAX_SIDECAR_BYTES) return { state: "invalid" };

  let parsed;
  try {
    parsed = JSON.parse(readFileSync(resultPath, "utf8"));
  } catch {
    return { state: "invalid" };
  }
  if (!validResult(parsed, jobId)) return { state: "invalid" };
  return { state: "completed", result: parsed };
}

function resultFailed(result) {
  return result.signal !== null || result.exitCode !== 0;
}

function outputMode() {
  const raw = process.env.CAVE_TOOLS_JOB_NOTIFY_OUTPUT;
  const value = typeof raw === "string" ? raw.trim().toLowerCase() : "";
  if (value === "off" || value === "0" || value === "false") return "off";
  if (value === "failures") return "failures";
  return "all";
}

function redactLogSecrets(input) {
  let result = input;
  for (const pattern of REDACT_PATTERNS) {
    result = result.replace(pattern.regex, (...args) => {
      const offset = args.findIndex((arg, index) => index > 0 && typeof arg === "number");
      const groups = args.slice(1, offset);
      if (groups.length < 2) return `[REDACTED:${pattern.label}]`;
      const prefix = typeof groups[0] === "string" ? groups[0] : "";
      const after = typeof groups[2] === "string" ? groups[2] : "";
      return `${prefix}[REDACTED:${pattern.label}]${after}`;
    });
  }
  return result;
}

function readBoundedLogTail(jobId) {
  const empty = { text: "", truncated: false };
  try {
    if (!strictJobId(jobId)) return empty;
    const logPath = join(jobsDir(), `${jobId}.log`);
    let stat;
    try {
      stat = lstatSync(logPath);
    } catch {
      return empty;
    }
    if (stat.isSymbolicLink() || !stat.isFile() || stat.size === 0) return empty;

    const byteTruncated = stat.size > LOG_TAIL_BYTES;
    const start = Math.max(0, stat.size - LOG_TAIL_BYTES);
    const length = Math.min(LOG_TAIL_BYTES, stat.size - start);
    const buffer = Buffer.alloc(length);
    let fd;
    try {
      fd = openSync(logPath, constants.O_RDONLY | (constants.O_NOFOLLOW || 0));
      let offset = 0;
      while (offset < length) {
        const read = readSync(fd, buffer, offset, length - offset, start + offset);
        if (read <= 0) break;
        offset += read;
      }
      if (offset === 0) return empty;
    } catch {
      return empty;
    } finally {
      if (fd !== undefined) {
        try {
          closeSync(fd);
        } catch {
          // Best effort close.
        }
      }
    }

    const redacted = redactLogSecrets(buffer.toString("utf8"));
    const normalized = redacted.replace(/\r\n/g, "\n");
    const rawLines = normalized.split("\n");
    while (rawLines.length > 0 && rawLines[rawLines.length - 1].trim() === "") {
      rawLines.pop();
    }
    if (rawLines.length === 0) {
      return { text: "", truncated: byteTruncated };
    }

    let truncated = byteTruncated;
    let lines = rawLines.map((line) => {
      if (line.length <= LOG_TAIL_MAX_LINE_CHARS) return line;
      truncated = true;
      return `${line.slice(0, LOG_TAIL_MAX_LINE_CHARS - 1)}…`;
    });
    if (lines.length > LOG_TAIL_MAX_LINES) {
      lines = lines.slice(-LOG_TAIL_MAX_LINES);
      truncated = true;
    }

    const kept = [];
    let chars = 0;
    for (let i = lines.length - 1; i >= 0; i -= 1) {
      const addition = kept.length === 0 ? lines[i].length : lines[i].length + 1;
      if (chars + addition > LOG_TAIL_MAX_CHARS) {
        truncated = true;
        break;
      }
      kept.push(lines[i]);
      chars += addition;
    }
    kept.reverse();
    return { text: kept.join("\n"), truncated };
  } catch {
    return empty;
  }
}

function formatSummary(jobId, result) {
  const code = result.exitCode === null ? "null" : String(result.exitCode);
  const signal = result.signal ? ` (signal ${result.signal})` : "";
  const header = `cave job ${jobId} exited with exit code ${code}${signal}`;
  const mode = outputMode();
  if (mode === "off") return header;
  if (mode === "failures" && !resultFailed(result)) return header;
  const tail = readBoundedLogTail(jobId);
  let summary = header;
  if (tail.text) summary += `\n${tail.text}`;
  if (tail.truncated) {
    summary += `\n... (truncated; call cave__bash_status { "jobId": "${jobId}" } for full output)`;
  }
  return summary;
}

async function drainOnce(recordPath, lockTimeoutMs = 0, host = "unknown") {
  const startedAt = performance.now();
  const lockPath = `${recordPath}.lock`;
  const acquired = await acquireLock(lockPath, lockTimeoutMs);
  if (!acquired) return { summaries: [], pendingCount: 1, ok: false };

  try {
    const loaded = readPendingRecord(recordPath);
    if (loaded === null) {
      try {
        if (existsSync(recordPath)) unlinkSync(recordPath);
      } catch {
        // Best effort for corrupt/abandoned records.
      }
      return { summaries: [], pendingCount: 0, ok: false };
    }
    if (loaded.entries.length === 0) {
      try {
        unlinkSync(recordPath);
      } catch {
        // Best effort for an empty record.
      }
      return { summaries: [], pendingCount: 0, ok: true };
    }

    const now = Date.now();
    const cutoff = now - STALE_MS;
    const fileStale = loaded.mtimeMs < cutoff;
    const remaining = [];
    const summaries = [];
    const notifyEndedAts = [];
    let sawInvalidSidecar = false;
    let changed = false;

    for (const entry of loaded.entries) {
      if (fileStale || entry.registeredAt < cutoff) {
        changed = true;
        continue;
      }
      const sidecar = readResultSidecar(entry.jobId);
      if (sidecar.state === "pending") {
        remaining.push(entry);
        continue;
      }
      changed = true;
      if (sidecar.state === "invalid") {
        // Poisoned or malformed sidecars are dropped without notifying.
        sawInvalidSidecar = true;
        continue;
      }
      if (!failuresOnly() || resultFailed(sidecar.result)) {
        summaries.push(formatSummary(entry.jobId, sidecar.result));
        notifyEndedAts.push(sidecar.result.endedAt);
      }
    }

    if (changed) writePendingRecord(recordPath, remaining);
    if (notifyEndedAts.length > 0) {
      const producedAt = Date.now();
      const elapsedMs = performance.now() - startedAt;
      for (const endedAt of notifyEndedAts) {
        const lagMs =
          typeof endedAt === "number" &&
          Number.isFinite(endedAt) &&
          endedAt <= producedAt
            ? producedAt - endedAt
            : undefined;
        recordMetric({
          host: metricHost(host),
          event: "notify",
          ok: true,
          ms: elapsedMs,
          lagMs,
        });
      }
    }
    return {
      summaries,
      pendingCount: remaining.length,
      ok: !sawInvalidSidecar,
    };
  } finally {
    releaseLock(lockPath);
  }
}

function parseWaitMs(options) {
  if (!options || typeof options !== "object" || Array.isArray(options)) return 0;
  const raw = options.waitMs;
  if (typeof raw !== "number" || !Number.isFinite(raw) || raw <= 0) return 0;
  return Math.min(Math.floor(raw), MAX_WAIT_MS);
}

async function registerJobInner(host, sessionId, toolName, output) {
  try {
    if (notificationsDisabled()) return false;
    if (!validHost(host) || !validSession(sessionId) || !validTool(toolName)) {
      return false;
    }
    if (output == null) return false;
    const parsed = parseJobStart(output);
    if (!parsed) return false;

    const dir = pendingDir();
    ensurePrivateDir(dir);
    cleanupStaleFiles(dir);
    const recordPath = recordPathFor(dir, host, sessionId);
    const lockPath = `${recordPath}.lock`;
    const acquired = await acquireLock(lockPath);
    if (!acquired) return false;

    try {
      const existing = readPendingRecord(recordPath);
      const now = Date.now();
      const cutoff = now - STALE_MS;
      const entries = [];
      if (existing) {
        const fileStale = existing.mtimeMs < cutoff;
        for (const entry of existing.entries) {
          if (fileStale || entry.registeredAt < cutoff) continue;
          if (entry.jobId === parsed.jobId) continue;
          entries.push(entry);
        }
      }
      entries.push({ jobId: parsed.jobId, registeredAt: now });
      writePendingRecord(recordPath, entries);
      return true;
    } finally {
      releaseLock(lockPath);
    }
  } catch {
    return false;
  }
}

export async function registerJob(host, sessionId, toolName, output) {
  const startedAt = performance.now();
  const recordRegister = validTool(toolName) && !notificationsDisabled();
  let ok = false;
  try {
    ok = (await registerJobInner(host, sessionId, toolName, output)) === true;
  } catch {
    ok = false;
  }
  if (recordRegister) {
    recordMetric({
      host: metricHost(host),
      event: "register",
      ok,
      ms: performance.now() - startedAt,
      tool: "cave__bash_start",
    });
  }
  return ok;
}

async function drainJobsInner(host, sessionId, options = {}, state) {
  const noteDrainResult = (result) => {
    if (result && result.ok === false) state.ok = false;
  };
  try {
    if (!validHost(host) || !validSession(sessionId)) {
      state.ok = false;
      return [];
    }
    if (notificationsDisabled()) return [];
    const waitMs = parseWaitMs(options);
    const dir = pendingDir();
    if (!existsSync(dir)) return [];

    const recordPath = recordPathFor(dir, host, sessionId);
    let recordStat;
    try {
      recordStat = lstatSync(recordPath);
    } catch (error) {
      if (!error || error.code !== "ENOENT") state.ok = false;
      return [];
    }
    if (!recordStat.isFile()) {
      state.ok = false;
      return [];
    }

    const first = await drainOnce(
      recordPath,
      waitMs > 0 ? Math.min(waitMs, LOCK_WAIT_MS) : 0,
      host,
    );
    if (first.summaries.length > 0 || first.pendingCount === 0 || waitMs <= 0) {
      noteDrainResult(first);
      return first.summaries;
    }

    const deadline = Date.now() + waitMs;
    let watcher = null;
    let watcherActive = false;
    let pendingWake = null;
    let woke = false;
    const wake = () => {
      woke = true;
      if (pendingWake) {
        const finish = pendingWake;
        pendingWake = null;
        finish();
      }
    };

    try {
      const watchDir = jobsDir();
      if (existsSync(watchDir)) {
        watcher = watch(watchDir, { persistent: false }, (_event, filename) => {
          if (!filename || String(filename).endsWith(".result.json")) wake();
        });
        watcherActive = true;
        if (typeof watcher.on === "function") {
          watcher.on("error", () => {
            watcherActive = false;
            try {
              watcher.close();
            } catch {
              // Fallback polling continues.
            }
          });
        }
      }
    } catch {
      watcher = null;
    }

    try {
      while (Date.now() < deadline) {
        if (!woke) {
          const remaining = deadline - Date.now();
          if (remaining <= 0) break;
          const fallbackMs = watcherActive
            ? WATCH_FALLBACK_MS
            : NO_WATCH_FALLBACK_MS;
          const slice = Math.min(fallbackMs, remaining);
          await new Promise((done) => {
            let settled = false;
            const finish = () => {
              if (settled) return;
              settled = true;
              clearTimeout(timer);
              if (pendingWake === finish) pendingWake = null;
              done();
            };
            const timer = setTimeout(finish, slice);
            pendingWake = finish;
          });
        }
        woke = false;
        if (Date.now() >= deadline) break;

        const lockTimeout = Math.min(
          LOCK_WAIT_MS,
          Math.max(0, deadline - Date.now()),
        );
        const drained = await drainOnce(recordPath, lockTimeout, host);
        if (drained.summaries.length > 0) {
          noteDrainResult(drained);
          return drained.summaries;
        }
        if (drained.pendingCount === 0) {
          noteDrainResult(drained);
          return [];
        }
      }
      const final = await drainOnce(recordPath, 0, host);
      noteDrainResult(final);
      return final.summaries;
    } finally {
      if (watcher) {
        try {
          watcher.close();
        } catch {
          // Already closed.
        }
      }
    }
  } catch {
    state.ok = false;
    return [];
  }
}

export async function drainJobs(host, sessionId, options = {}) {
  const startedAt = performance.now();
  const state = { ok: true };
  let summaries = [];
  try {
    summaries = await drainJobsInner(host, sessionId, options, state);
  } catch {
    summaries = [];
    state.ok = false;
  }
  if (!Array.isArray(summaries)) summaries = [];
  recordMetric({
    host: metricHost(host),
    event: "drain",
    ok: state.ok === true,
    ms: performance.now() - startedAt,
  });
  return summaries;
}

export function hasPendingJobs(host, sessionId) {
  try {
    if (notificationsDisabled()) return false;
    if (!validHost(host) || !validSession(sessionId)) return false;
    const recordPath = recordPathFor(pendingDir(), host, sessionId);
    let stat;
    try {
      stat = lstatSync(recordPath);
    } catch {
      return false;
    }
    if (stat.isSymbolicLink() || !stat.isFile()) return false;
    const cutoff = Date.now() - STALE_MS;
    if (stat.mtimeMs < cutoff) return false;
    const loaded = readPendingRecord(recordPath);
    if (!loaded || loaded.mtimeMs < cutoff) return false;
    return loaded.entries.some((entry) => entry.registeredAt >= cutoff);
  } catch {
    return false;
  }
}

function pendingCompletedSignature(host, sessionId) {
  try {
    const recordPath = recordPathFor(pendingDir(), host, sessionId);
    const loaded = readPendingRecord(recordPath);
    if (!loaded) return "";
    const cutoff = Date.now() - STALE_MS;
    const completed = [];
    for (const entry of loaded.entries) {
      if (entry.registeredAt < cutoff) continue;
      if (readResultSidecar(entry.jobId).state === "completed") {
        completed.push(entry.jobId);
      }
    }
    return completed.join(",");
  } catch {
    return "";
  }
}

export function watchSessionJobs(host, sessionId, onReady, options = {}) {
  const noop = { stop() {} };
  try {
    if (notificationsDisabled()) return noop;
    if (!validHost(host) || !validSession(sessionId)) return noop;
    if (typeof onReady !== "function") return noop;

    const opts =
      options && typeof options === "object" && !Array.isArray(options) ? options : {};
    const fallbackOverride =
      typeof opts.fallbackMs === "number" && Number.isFinite(opts.fallbackMs) && opts.fallbackMs > 0
        ? Math.max(1, Math.floor(opts.fallbackMs))
        : 0;
    const maxDurationMs =
      typeof opts.maxDurationMs === "number" &&
      Number.isFinite(opts.maxDurationMs) &&
      opts.maxDurationMs > 0
        ? opts.maxDurationMs
        : WATCH_SESSION_MAX_MS;

    let stopped = false;
    let watcher = null;
    let watcherActive = false;
    let fallbackTimer = null;
    let maxTimer = null;
    let running = false;
    let rerun = false;
    let lastSignature = "";

    function stop() {
      if (stopped) return;
      stopped = true;
      if (fallbackTimer) {
        clearInterval(fallbackTimer);
        fallbackTimer = null;
      }
      if (maxTimer) {
        clearTimeout(maxTimer);
        maxTimer = null;
      }
      if (watcher) {
        try {
          watcher.close();
        } catch {
          // Already closed.
        }
        watcher = null;
      }
      watcherActive = false;
    }

    function requestReady() {
      if (stopped) return;
      if (running) {
        rerun = true;
        return;
      }
      running = true;
      void (async () => {
        try {
          do {
            rerun = false;
            if (stopped) break;
            if (!hasPendingJobs(host, sessionId)) {
              stop();
              break;
            }
            try {
              await onReady();
            } catch {
              // Watcher callbacks stay fail-closed for the host.
            }
            if (stopped) break;
            if (!hasPendingJobs(host, sessionId)) {
              stop();
              break;
            }
          } while (rerun);
        } finally {
          running = false;
        }
      })();
    }

    function checkCompleted() {
      if (stopped) return;
      if (!hasPendingJobs(host, sessionId)) {
        stop();
        return;
      }
      const signature = pendingCompletedSignature(host, sessionId);
      if (signature && signature !== lastSignature) {
        lastSignature = signature;
        requestReady();
      }
    }

    function startFallback(ms) {
      if (stopped) return;
      if (fallbackTimer) clearInterval(fallbackTimer);
      fallbackTimer = setInterval(checkCompleted, ms);
      if (typeof fallbackTimer.unref === "function") fallbackTimer.unref();
    }

    try {
      const watchDir = jobsDir();
      if (existsSync(watchDir)) {
        watcher = watch(watchDir, { persistent: false }, (_event, filename) => {
          if (stopped) return;
          if (filename && !String(filename).endsWith(".result.json")) return;
          checkCompleted();
        });
        watcherActive = true;
        if (typeof watcher.on === "function") {
          watcher.on("error", () => {
            watcherActive = false;
            try {
              watcher.close();
            } catch {
              // Fallback polling continues.
            }
            watcher = null;
            if (!stopped && fallbackOverride === 0) {
              startFallback(WATCH_SESSION_NO_WATCH_MS);
            }
          });
        }
      }
    } catch {
      watcher = null;
      watcherActive = false;
    }

    const fallbackMs =
      fallbackOverride ||
      (watcherActive ? WATCH_SESSION_FALLBACK_MS : WATCH_SESSION_NO_WATCH_MS);
    startFallback(fallbackMs);
    maxTimer = setTimeout(stop, maxDurationMs);
    if (typeof maxTimer.unref === "function") maxTimer.unref();

    checkCompleted();

    return { stop };
  } catch {
    return noop;
  }
}
