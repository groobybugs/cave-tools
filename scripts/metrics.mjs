#!/usr/bin/env node
// Local cave-tools metrics report (read-only, node >= 20). Recording and
// writing metrics files are handled by the runtimes, not this script.
//
// Shared on-disk contract (immutable schema, written by runtimes):
//   dir      $CAVE_TOOLS_METRICS_DIR or ~/.cache/cave-tools/metrics
//   files    YYYY-MM-DD.jsonl, one JSON record per line, UTC dates
//   disable  CAVE_TOOLS_METRICS=off stops recording (runtime writers only)
//   record   { ts, version, host, runtime, event, ok, ms, tool?, lagMs? }
//     ts      epoch milliseconds (number)
//     version semver-ish string (true package version when known)
//     host    codex | opencode | cursor | claude | unknown
//     runtime ts | go | blood | hook
//     event   call | register | drain | notify
//     ok      boolean
//     ms      wall duration, nonnegative number
//     tool    optional safe identifier (no paths, args, or free content)
//     lagMs   optional nonnegative number; for notify events, completion
//             to summary produced (not confirmed delivery), when known
//
// CLI report: node scripts/metrics.mjs [--days 1..30] [--json]
//   Defaults to 7 UTC days (today plus the previous 6). Files are selected
//   by their YYYY-MM-DD.jsonl filename in that window; records are bucketed by
//   the UTC date of their own ts. Missing files/lines and malformed or
//   invalid records are tolerated and counted, never fatal. Logs are
//   streamed line-by-line with bounded buffers, bounded distinct keys,
//   and bounded percentile samples (exact up to the sample cap per bucket,
//   reservoir-sampled beyond it). Symlinked files are skipped, not followed.
//   Per-tool counts/latency and bash_start/bash_status counts consider only
//   event=call records; register/notify records still count in the overall
//   and by-event/day/version/host/runtime totals.

import { createReadStream, lstatSync } from "node:fs";
import { homedir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

export const HOSTS = Object.freeze(["codex", "opencode", "cursor", "claude", "unknown"]);
export const RUNTIMES = Object.freeze(["ts", "go", "blood", "hook"]);
export const EVENTS = Object.freeze(["call", "register", "drain", "notify"]);
export const KNOWN_TOOLS = Object.freeze([
  "read", "bash", "bash_start", "bash_status", "bash_stop", "grep", "find", "ls",
  "edit", "write", "apply_patch", "websearch", "webfetch", "invalidate",
  "compress", "status", "configure",
]);

const HOST_SET = new Set(HOSTS);
const RUNTIME_SET = new Set(RUNTIMES);
const EVENT_SET = new Set(EVENTS);
const RECORD_KEYS = new Set(["ts", "version", "host", "runtime", "event", "ok", "ms", "tool", "lagMs"]);
const VERSION_RE = /^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/;
const TOOL_RE = /^(?:cave__)?[a-z][a-z0-9_-]{0,61}$/;
const MAX_TS = Date.UTC(9999, 11, 31, 23, 59, 59, 999);
const MAX_DURATION_MS = 315_576_000_000; // 10 years; sanity bound for untrusted values
const DAY_MS = 86_400_000;

export const MAX_LINE_LENGTH = 8192;
export const MAX_LINES_PER_FILE = 1_000_000;
export const MAX_DISTINCT_KEYS = 256;
export const MAX_SAMPLES_PER_BUCKET = 8192;
const OTHER_KEY = "__other__";
const NO_TOOL_KEY = "(none)";

export const USAGE = `Usage: node scripts/metrics.mjs [--days 1..30] [--json]

Report local cave-tools metrics for the last 7 UTC days (today included).
  --days N   number of UTC days to read (1..30, default 7)
  --json     machine-readable JSON report
  --help     show this help

Reads daily JSONL files (YYYY-MM-DD.jsonl) from $CAVE_TOOLS_METRICS_DIR
or ~/.cache/cave-tools/metrics. Set CAVE_TOOLS_METRICS=off to stop
recording in the runtimes that write them (see README.md). The report
includes counts by day, version, host, runtime, tool, event, and combined
version/tool (call-only, success-only latency); successes/errors;
p50/p95/p99 durations and notify lag (summary produced, not confirmed
delivery); and successful bash_status polls per successful bash_start
from event=call records only. Malformed or missing data is tolerated
and counted.
`;

// ---------- dir resolution ----------

/** Metrics dir: env override if non-empty, else ~/.cache/cave-tools/metrics. */
export function getMetricsDir(env = process.env) {
  const configured = typeof env?.CAVE_TOOLS_METRICS_DIR === "string"
    ? env.CAVE_TOOLS_METRICS_DIR.trim()
    : "";
  if (configured) return resolve(configured);
  const dataDir = env?.CAVE_TOOLS_DATA_DIR?.trim();
  if (dataDir) return resolve(dataDir, "metrics");
  const home = typeof env?.HOME === "string" && env.HOME.trim() ? env.HOME : homedir();
  return join(home, ".cache", "cave-tools", "metrics");
}
// ---------- UTC date helpers ----------

const pad = (n, w) => String(n).padStart(w, "0");

export function formatUtcDate(ms) {
  const d = new Date(ms);
  return `${pad(d.getUTCFullYear(), 4)}-${pad(d.getUTCMonth() + 1, 2)}-${pad(d.getUTCDate(), 2)}`;
}
export const utcDateString = formatUtcDate;

/** Strict YYYY-MM-DD with a real calendar date, else null. */
export function parseUtcDate(value) {
  if (typeof value !== "string") return null;
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value);
  if (!m) return null;
  const [y, mo, d] = [Number(m[1]), Number(m[2]), Number(m[3])];
  const date = new Date(Date.UTC(y, mo - 1, d));
  if (date.getUTCFullYear() !== y || date.getUTCMonth() !== mo - 1 || date.getUTCDate() !== d) return null;
  return value;
}

/** Ascending UTC date strings for the `days`-day window ending at `nowMs`. */
export function windowDates(days, nowMs = Date.now()) {
  const end = formatUtcDate(nowMs);
  const todayMs = Date.parse(`${end}T00:00:00Z`);
  const out = [];
  for (let i = days - 1; i >= 0; i--) out.push(formatUtcDate(todayMs - i * DAY_MS));
  return out;
}

// ---------- record validation (untrusted input) ----------

function isBoundedDuration(v) {
  return typeof v === "number" && Number.isFinite(v) && v >= 0 && v <= MAX_DURATION_MS;
}

function isSafeTool(v) {
  if (typeof v !== "string" || v.length > 64) return false;
  // Known cave tools (KNOWN_TOOLS, bare or cave__-prefixed) match this
  // shape; requiring the bare-identifier shape for every value rejects
  // paths, spaces, underscores-only names, and free-form content while
  // still accepting other runtimes' safe tool identifiers.
  return TOOL_RE.test(v);
}

/**
 * Validate an untrusted record against the immutable schema.
 * Returns a canonical-ordered copy, or null when invalid. Unknown keys,
 * out-of-allowlist enum values, unsafe tool strings, and negative or
 * non-finite numbers are all rejected.
 */
export function validateRecord(value) {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  for (const key of Object.keys(value)) if (!RECORD_KEYS.has(key)) return null;
  const { ts, version, host, runtime, event, ok, ms, tool, lagMs } = value;
  if (typeof ts !== "number" || !Number.isFinite(ts) || ts < 0 || ts > MAX_TS) return null;
  if (typeof version !== "string" || version.length > 32 || !VERSION_RE.test(version)) return null;
  if (!HOST_SET.has(host) || !RUNTIME_SET.has(runtime) || !EVENT_SET.has(event)) return null;
  if (typeof ok !== "boolean") return null;
  if (!isBoundedDuration(ms)) return null;
  if (tool !== undefined && !isSafeTool(tool)) return null;
  if (lagMs !== undefined && !isBoundedDuration(lagMs)) return null;
  const out = { ts, version, host, runtime, event, ok, ms };
  if (tool !== undefined) out.tool = tool;
  if (lagMs !== undefined) out.lagMs = lagMs;
  return out;
}
export const sanitizeRecord = validateRecord;
export const isValidRecord = (value) => validateRecord(value) !== null;

// ---------- statistics (bounded memory) ----------

/** Nearest-rank percentile; null for empty input. */
export function percentile(values, p) {
  if (!Array.isArray(values) || values.length === 0) return null;
  if (typeof p !== "number" || !Number.isFinite(p) || p < 0 || p > 100) return null;
  const sorted = [...values].sort((a, b) => a - b);
  const rank = Math.max(1, Math.ceil((p / 100) * sorted.length));
  return sorted[Math.min(rank, sorted.length) - 1];
}

function bareToolName(tool) {
  return typeof tool === "string" ? tool.replace(/^cave__/, "") : "";
}

class Stats {
  constructor() {
    this.total = 0;
    this.successes = 0;
    this.errors = 0;
    this.sumMs = 0;
    this.minMs = null;
    this.maxMs = null;
    this.durationSamples = [];
    this.successSumMs = 0;
    this.successMinMs = null;
    this.successMaxMs = null;
    this.successDurationSamples = [];
    this.lagCount = 0;
    this.lagSumMs = 0;
    this.lagMinMs = null;
    this.lagMaxMs = null;
    this.lagSamples = [];
    this.bashStartSuccesses = 0;
    this.bashStatusPollSuccesses = 0;
  }

  // Percentile samples: exact while count <= cap, then reservoir sampling
  // keeps memory bounded regardless of input size.
  #sample(samples, seenIndex, value) {
    if (samples.length < MAX_SAMPLES_PER_BUCKET) samples.push(value);
    else {
      const j = Math.floor(Math.random() * (seenIndex + 1));
      if (j < MAX_SAMPLES_PER_BUCKET) samples[j] = value;
    }
  }

  add(record) {
    this.total += 1;
    if (record.ok) this.successes += 1;
    else this.errors += 1;
    this.sumMs += record.ms;
    this.minMs = this.minMs === null ? record.ms : Math.min(this.minMs, record.ms);
    this.maxMs = this.maxMs === null ? record.ms : Math.max(this.maxMs, record.ms);
    this.#sample(this.durationSamples, this.total - 1, record.ms);
    if (record.ok) {
      this.#sample(this.successDurationSamples, this.successes - 1, record.ms);
      this.successSumMs += record.ms;
      this.successMinMs = this.successMinMs === null ? record.ms : Math.min(this.successMinMs, record.ms);
      this.successMaxMs = this.successMaxMs === null ? record.ms : Math.max(this.successMaxMs, record.ms);
    }
    if (record.lagMs !== undefined) {
      this.#sample(this.lagSamples, this.lagCount, record.lagMs);
      this.lagCount += 1;
      this.lagSumMs += record.lagMs;
      this.lagMinMs = this.lagMinMs === null ? record.lagMs : Math.min(this.lagMinMs, record.lagMs);
      this.lagMaxMs = this.lagMaxMs === null ? record.lagMs : Math.max(this.lagMaxMs, record.lagMs);
    }
    // Starts/polls count only actual tool calls. register/notify/drain
    // records that happen to carry a tool name are not tool calls.
    if (record.ok && record.event === "call") {
      const bare = bareToolName(record.tool);
      if (bare === "bash_start") this.bashStartSuccesses += 1;
      else if (bare === "bash_status") this.bashStatusPollSuccesses += 1;
    }
  }

  durationSummary() {
    return {
      count: this.total,
      p50: percentile(this.durationSamples, 50),
      p95: percentile(this.durationSamples, 95),
      p99: percentile(this.durationSamples, 99),
      avgMs: this.total ? this.sumMs / this.total : null,
      minMs: this.minMs,
      maxMs: this.maxMs,
    };
  }

  // Latency over successful records only (used by byVersionTool).
  successDurationSummary() {
    return {
      count: this.successes,
      p50: percentile(this.successDurationSamples, 50),
      p95: percentile(this.successDurationSamples, 95),
      p99: percentile(this.successDurationSamples, 99),
      avgMs: this.successes ? this.successSumMs / this.successes : null,
      minMs: this.successMinMs,
      maxMs: this.successMaxMs,
    };
  }

  lagSummary() {
    return {
      count: this.lagCount,
      p50: percentile(this.lagSamples, 50),
      p95: percentile(this.lagSamples, 95),
      p99: percentile(this.lagSamples, 99),
      avgMs: this.lagCount ? this.lagSumMs / this.lagCount : null,
      minMs: this.lagMinMs,
      maxMs: this.lagMaxMs,
    };
  }

  get pollsPerStart() {
    return this.bashStartSuccesses > 0 ? this.bashStatusPollSuccesses / this.bashStartSuccesses : null;
  }

  toJSON({ successOnlyDurations = false } = {}) {
    const durations = successOnlyDurations ? this.successDurationSummary() : this.durationSummary();
    const out = {
      total: this.total,
      successes: this.successes,
      errors: this.errors,
      durations,
      p50: durations.p50,
      p95: durations.p95,
      p99: durations.p99,
      notifyLag: this.lagSummary(),
      bashStartSuccesses: this.bashStartSuccesses,
      bashStatusPollSuccesses: this.bashStatusPollSuccesses,
      bashStatusPollsPerBashStart: this.pollsPerStart,
    };
    if (successOnlyDurations) out.successDurations = durations;
    return out;
  }
}

function bucketFor(map, key) {
  let stats = map.get(key);
  if (stats) return stats;
  if (map.size >= MAX_DISTINCT_KEYS && key !== OTHER_KEY) {
    stats = map.get(OTHER_KEY);
    if (stats) return stats;
    key = OTHER_KEY;
  }
  stats = new Stats();
  map.set(key, stats);
  return stats;
}

function sortedBucketEntries(map) {
  return [...map.entries()].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
}

// ---------- reader (streaming, tolerant) ----------

async function readJsonlFile(filePath, onValidRecord, counters) {
  const stream = createReadStream(filePath, { highWaterMark: 64 * 1024, encoding: "utf8" });
  let buffer = "";
  let discarding = false; // current line already counted oversized; drop to newline
  let rawLines = 0;

  const handleLine = (line) => {
    rawLines += 1;
    if (rawLines > MAX_LINES_PER_FILE) {
      counters.truncatedFiles += 1;
      return false;
    }
    if (line.trim() === "") {
      counters.blankLines += 1;
      return true;
    }
    counters.lines += 1;
    let parsed;
    try {
      parsed = JSON.parse(line);
    } catch {
      counters.malformedLines += 1;
      return true;
    }
    const record = validateRecord(parsed);
    if (!record) {
      counters.invalidRecords += 1;
      return true;
    }
    onValidRecord(record);
    return true;
  };

  try {
    for await (const chunk of stream) {
      buffer += chunk;
      let idx;
      while ((idx = buffer.indexOf("\n")) >= 0) {
        let line = buffer.slice(0, idx);
        buffer = buffer.slice(idx + 1);
        if (line.endsWith("\r")) line = line.slice(0, -1);
        if (discarding) {
          discarding = false;
          continue;
        }
        if (line.length > MAX_LINE_LENGTH) {
          counters.oversizedLines += 1;
          continue;
        }
        if (!handleLine(line)) {
          stream.destroy();
          return;
        }
      }
      if (buffer.length > MAX_LINE_LENGTH) {
        if (!discarding) counters.oversizedLines += 1;
        buffer = "";
        discarding = true;
      }
    }
    if (!discarding && buffer.length > 0) {
      const line = buffer.endsWith("\r") ? buffer.slice(0, -1) : buffer;
      if (line.length > MAX_LINE_LENGTH) counters.oversizedLines += 1;
      else handleLine(line);
    }
  } catch {
    counters.readErrors += 1;
  } finally {
    stream.destroy();
  }
}

/**
 * Collect the report object for a day window. `dir` defaults to the env
 * metrics dir. Throws only for a programmer-invalid `days` argument;
 * missing/malformed data is counted in the result instead.
 */
export async function collectMetrics(options = {}) {
  const { days = 7, now = Date.now(), env = process.env } = options;
  if (!Number.isInteger(days) || days < 1 || days > 30) {
    throw new RangeError("--days must be an integer between 1 and 30");
  }
  const dir = options.dir ? resolve(options.dir) : getMetricsDir(env);
  const dates = windowDates(days, now);

  const counters = {
    lines: 0,
    blankLines: 0,
    malformedLines: 0,
    invalidRecords: 0,
    oversizedLines: 0,
    truncatedFiles: 0,
    readErrors: 0,
  };
  const files = { requested: dates.length, read: 0, missing: 0, skipped: 0 };

  const global = new Stats();
  const byDay = new Map(dates.map((d) => [d, new Stats()]));
  const byVersion = new Map();
  const byHost = new Map();
  const byRuntime = new Map();
  const byTool = new Map();
  const byVersionTool = new Map();
  const byEvent = new Map();

  const onRecord = (record) => {
    global.add(record);
    bucketFor(byDay, formatUtcDate(record.ts)).add(record);
    bucketFor(byVersion, record.version).add(record);
    bucketFor(byHost, record.host).add(record);
    bucketFor(byRuntime, record.runtime).add(record);
    // Per-tool stats are call-only: register/notify/drain records are not
    // tool calls, even when they carry a tool name. They still count in
    // the totals above and in byEvent. byVersionTool is the combined
    // version:tool view of the same call-only records (success-only
    // latency, applied in toObject below).
    if (record.event === "call") {
      const toolKey = record.tool ?? NO_TOOL_KEY;
      bucketFor(byTool, toolKey).add(record);
      bucketFor(byVersionTool, `${record.version}:${toolKey}`).add(record);
    }
    bucketFor(byEvent, record.event).add(record);
  };

  for (const date of dates) {
    const filePath = join(dir, `${date}.jsonl`);
    let st;
    try {
      st = lstatSync(filePath);
    } catch {
      files.missing += 1;
      continue;
    }
    if (st.isSymbolicLink() || !st.isFile()) {
      files.skipped += 1;
      continue;
    }
    files.read += 1;
    await readJsonlFile(filePath, onRecord, counters);
  }

  const toObject = (map, opts) => Object.fromEntries(sortedBucketEntries(map).map(([k, v]) => [k, v.toJSON(opts)]));
  const skippedLines = counters.malformedLines + counters.invalidRecords + counters.oversizedLines;
  const durations = global.durationSummary();
  return {
    days,
    from: dates[0],
    to: dates[dates.length - 1],
    total: global.total,
    successes: global.successes,
    errors: global.errors,
    durations,
    p50: durations.p50,
    p95: durations.p95,
    p99: durations.p99,
    notifyLag: global.lagSummary(),
    bashStartSuccesses: global.bashStartSuccesses,
    bashStatusPollSuccesses: global.bashStatusPollSuccesses,
    bashStatusPollsPerBashStart: global.pollsPerStart,
    skippedLines,
    malformedLines: counters.malformedLines,
    invalidRecords: counters.invalidRecords,
    oversizedLines: counters.oversizedLines,
    blankLines: counters.blankLines,
    truncatedFiles: counters.truncatedFiles,
    readErrors: counters.readErrors,
    linesRead: counters.lines,
    files,
    byDay: toObject(byDay),
    byVersion: toObject(byVersion),
    byHost: toObject(byHost),
    byRuntime: toObject(byRuntime),
    byTool: toObject(byTool),
    byVersionTool: toObject(byVersionTool, { successOnlyDurations: true }),
    byEvent: toObject(byEvent),
  };
}
export const summarizeMetrics = collectMetrics;
export const collectReport = collectMetrics;

// ---------- text report ----------

function fmtNum(v) {
  if (v === null || v === undefined) return "-";
  if (Number.isInteger(v)) return String(v);
  return String(Math.round(v * 1000) / 1000);
}

function statLine(label, s) {
  return `  ${label} total=${s.total} successes=${s.successes} errors=${s.errors}`
    + ` p50=${fmtNum(s.durations.p50)} p95=${fmtNum(s.durations.p95)} p99=${fmtNum(s.durations.p99)}`
    + ` lag_p50=${fmtNum(s.notifyLag.p50)} lag_p95=${fmtNum(s.notifyLag.p95)} lag_p99=${fmtNum(s.notifyLag.p99)}`;
}

export function renderTextReport(report) {
  const lines = [];
  lines.push(`cave-tools metrics: ${report.from}..${report.to} (${report.days} UTC days)`);
  lines.push(`records: total=${report.total} successes=${report.successes} errors=${report.errors}`);
  lines.push(
    `skipped lines: ${report.skippedLines} (malformed=${report.malformedLines}`
    + ` invalid=${report.invalidRecords} oversized=${report.oversizedLines} blank=${report.blankLines})`,
  );
  lines.push(
    `files: read=${report.files.read} missing=${report.files.missing} skipped=${report.files.skipped}`
    + ` truncated=${report.truncatedFiles} readErrors=${report.readErrors}`,
  );
  const d = report.durations;
  lines.push(
    `duration ms: count=${d.count} p50=${fmtNum(d.p50)} p95=${fmtNum(d.p95)} p99=${fmtNum(d.p99)}`
    + ` avg=${fmtNum(d.avgMs)} min=${fmtNum(d.minMs)} max=${fmtNum(d.maxMs)}`,
  );
  const lag = report.notifyLag;
  lines.push(
    lag.count
      ? `notify lag ms: count=${lag.count} p50=${fmtNum(lag.p50)} p95=${fmtNum(lag.p95)} p99=${fmtNum(lag.p99)} avg=${fmtNum(lag.avgMs)} min=${fmtNum(lag.minMs)} max=${fmtNum(lag.maxMs)}`
      : "notify lag ms: n/a (no lagMs recorded)",
  );
  lines.push(
    report.bashStatusPollsPerBashStart === null
      ? `bash_status polls per successful bash_start: n/a (polls=${report.bashStatusPollSuccesses} starts=${report.bashStartSuccesses})`
      : `bash_status polls per successful bash_start: ${fmtNum(report.bashStatusPollsPerBashStart)} (polls=${report.bashStatusPollSuccesses} starts=${report.bashStartSuccesses})`,
  );
  const sections = [
    ["by day:", report.byDay],
    ["by version:", report.byVersion],
    ["by host:", report.byHost],
    ["by runtime:", report.byRuntime],
    ["by tool:", report.byTool],
    ["by version/tool (call, success-only latency):", report.byVersionTool],
    ["by event:", report.byEvent],
  ];
  for (const [title, bucket] of sections) {
    lines.push(title);
    const entries = Object.entries(bucket);
    if (!entries.length) lines.push("  (none)");
    else for (const [key, stats] of entries) lines.push(statLine(key, stats));
  }
  return `${lines.join("\n")}\n`;
}
export const renderReport = renderTextReport;

// ---------- CLI ----------

export function parseArgs(argv = []) {
  const opts = { days: 7, json: false, help: false };
  let seenDays = false;
  const setDays = (raw) => {
    if (seenDays) throw new Error("--days may only be given once");
    seenDays = true;
    if (!/^[0-9]+$/.test(raw ?? "")) throw new Error("--days must be an integer between 1 and 30");
    const n = Number(raw);
    if (!Number.isInteger(n) || n < 1 || n > 30) throw new Error("--days must be an integer between 1 and 30");
    opts.days = n;
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "--help" || arg === "-h") opts.help = true;
    else if (arg === "--json") opts.json = true;
    else if (arg === "--days") {
      const value = argv[++i];
      if (value === undefined) throw new Error("--days needs a value");
      setDays(value);
    } else if (arg.startsWith("--days=")) setDays(arg.slice("--days=".length));
    else throw new Error("unknown argument (expected --days, --json, or --help)");
  }
  return opts;
}

export async function main(
  argv = process.argv.slice(2),
  { stdout = process.stdout, stderr = process.stderr, env = process.env, now = Date.now() } = {},
) {
  let opts;
  try {
    opts = parseArgs(argv);
  } catch (err) {
    stderr.write(`metrics: ${err.message}\n${USAGE}`);
    return 2;
  }
  if (opts.help) {
    stdout.write(USAGE);
    return 0;
  }
  try {
    const report = await collectMetrics({ days: opts.days, now, env });
    stdout.write(opts.json ? `${JSON.stringify(report, null, 2)}\n` : renderTextReport(report));
    return 0;
  } catch {
    stderr.write("metrics: failed to read local metrics\n");
    return 1;
  }
}

const isMain = (() => {
  try {
    return Boolean(process.argv[1]) && import.meta.url === pathToFileURL(resolve(process.argv[1])).href;
  } catch {
    return false;
  }
})();

if (isMain) {
  process.exitCode = await main();
}
