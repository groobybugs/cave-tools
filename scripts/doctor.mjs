#!/usr/bin/env node
// Read-only static doctor for installed agent hosts. Never writes, spawns,
// connects, or prints config values. Only reads local config/guidance files.

import { readFileSync, statSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, isAbsolute, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { renderGuidance } from "./guidance-profiles.mjs";
import { collectMetrics } from "./metrics.mjs";

const HOME = homedir();
const SCOPE = "static read-only audit of local config/guidance files; no network, no config execution, no writes";
const HIDDEN_RE = /\bcave__(?:compress|configure|status)\b/g;
const FENCE_RE = /<!-- (cave-tools|cave-discipline|cave-tools-compact)-begin -->([\s\S]*?)<!-- \1-end -->/g;
const CODEX_MCP_SECTION = /^mcp_servers\s*\.\s*(?:cave-tools|"cave-tools"|'cave-tools')$/;
const FEATURES_SECTION = /^features$/;
const LABELS = { mcp: "mcp", guidance: "guidance", jobNotify: "job-notify", hiddenHelpers: "hidden-helpers" };
const ISSUE_ORDER = ["unreadable", "unsupported", "missing", "stale"];
const USAGE = `Usage: cave-tools doctor [--json] [--help]
       cave-tools doctor --performance [--days 1..30] [--json]

Read-only static audit of Claude Code, Codex, OpenCode (v1/v2), and Cursor:
MCP configuration, host-specific managed guidance, job hooks/plugin, and stale
hidden-helper recommendations in managed blocks. No network, no config
execution, no writes, no --fix. Statuses: healthy, missing, stale,
unsupported, unreadable, not-installed. Exit: 0 clean, 1 findings, 2 usage.
--performance reports measured local metrics and cave-tools.db read-only
(--days 1..30, default 7). Database numbers print n/a when unavailable.
`;

const plain = (v) => v !== null && typeof v === "object" && !Array.isArray(v);
const norm = (s) => s.replace(/\r\n/g, "\n").trim();

function rootState(p) {
  try {
    return statSync(p).isDirectory() ? "ok" : "unsupported";
  } catch (e) {
    return e?.code === "ENOENT" ? "missing" : "unreadable";
  }
}

function fileState(p) {
  try {
    return statSync(p).isFile() ? "ok" : "unreadable";
  } catch (e) {
    return e?.code === "ENOENT" ? "missing" : "unreadable";
  }
}

function readText(p) {
  const state = fileState(p);
  if (state !== "ok") return { status: state };
  try {
    return { status: "ok", text: readFileSync(p, "utf8") };
  } catch {
    return { status: "unreadable" };
  }
}

function readJson(p) {
  const r = readText(p);
  if (r.status !== "ok") return r;
  try {
    return { status: "ok", value: JSON.parse(r.text) };
  } catch {
    return { status: "unreadable" };
  }
}

const blocks = (text) => [...text.matchAll(FENCE_RE)].map((m) => ({ kind: m[1], body: m[2] }));

function stripTomlComment(line) {
  let quote = null;
  for (let i = 0; i < line.length; i += 1) {
    const ch = line[i];
    if (quote) {
      if (ch === "\\" && quote === '"') {
        i += 1;
        continue;
      }
      if (ch === quote) quote = null;
    } else if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (ch === "#") {
      return line.slice(0, i);
    }
  }
  return line;
}

function tomlSection(text, matchesHeader) {
  const lines = [];
  let found = false;
  let active = false;
  for (const rawLine of text.split(/\r?\n/)) {
    const line = stripTomlComment(rawLine).trim();
    if (!line) continue;
    const header = /^\[([^\]]+)\]$/.exec(line);
    if (header) {
      active = matchesHeader(header[1].trim());
      if (active) found = true;
      continue;
    }
    if (active) lines.push(line);
  }
  return { found, lines };
}

function tomlEntries(lines) {
  const entries = new Map();
  for (const line of lines) {
    const eq = line.indexOf("=");
    if (eq <= 0) continue;
    const key = line.slice(0, eq).trim().replace(/^["']|["']$/g, "");
    entries.set(key, line.slice(eq + 1).trim());
  }
  return entries;
}

function tomlString(raw) {
  if (raw === undefined) return null;
  const value = raw.trim();
  if (value.startsWith('"') && value.endsWith('"')) {
    try {
      return JSON.parse(value);
    } catch {
      return null;
    }
  }
  if (value.startsWith("'") && value.endsWith("'")) return value.slice(1, -1);
  return null;
}

const tomlFalse = (raw) => typeof raw === "string" && raw.trim().toLowerCase() === "false";

function checkGuidance(file, host) {
  const r = readText(file);
  if (r.status !== "ok") {
    return {
      status: r.status === "missing" ? "missing" : "unreadable",
      detail: `guidance file ${r.status}`,
    };
  }
  const found = blocks(r.text).filter((b) => b.kind === "cave-tools");
  if (!found.length) return { status: "missing", detail: "managed guidance block missing" };
  const expected = norm(renderGuidance(host));
  const matches = found.some(
    (b) => norm(`<!-- cave-tools-begin -->${b.body}<!-- cave-tools-end -->`) === expected,
  );
  return matches
    ? { status: "ok" }
    : { status: "stale", detail: `managed block does not match ${host} profile` };
}

function checkHidden(files) {
  const found = new Set();
  let unreadable = false;
  for (const file of new Set(files)) {
    const r = readText(file);
    if (r.status === "missing") continue;
    if (r.status !== "ok") {
      unreadable = true;
      continue;
    }
    for (const b of blocks(r.text)) {
      for (const m of b.body.matchAll(HIDDEN_RE)) found.add(m[0]);
    }
  }
  if (found.size) {
    const hidden = [...found].sort();
    return {
      status: "stale",
      detail: `hidden helper referenced in managed block: ${hidden.join(", ")}`,
      hidden,
    };
  }
  return unreadable
    ? { status: "unreadable", detail: "managed guidance file unreadable" }
    : { status: "ok" };
}

function nonemptyCommand(command) {
  if (typeof command === "string") return command.trim().length > 0;
  if (!Array.isArray(command) || command.length === 0) return false;
  return command.every((part) => typeof part === "string" && part.trim().length > 0);
}

function commandTokens(entry) {
  if (Array.isArray(entry.command)) return entry.command;
  if (typeof entry.command === "string") return entry.command.trim().split(/\s+/);
  return [];
}

function validCommand(entry) {
  if (!nonemptyCommand(entry.command)) return false;
  if (commandTokens(entry).some((part) => part === "mcp")) return true;
  return Array.isArray(entry.args)
    && entry.args.some((part) => typeof part === "string" && part.trim() === "mcp");
}

function mcpEntry(entry, flavor) {
  if (!plain(entry)) return { status: "unsupported", detail: "unexpected MCP entry shape" };
  if (entry.disabled === true || entry.enabled === false) {
    return { status: "missing", detail: "MCP entry disabled" };
  }
  if (!validCommand(entry)) {
    return { status: "missing", detail: "MCP command missing, empty, or does not invoke mcp" };
  }
  if (flavor === "v2" && entry.codemode !== false) {
    return { status: "missing", detail: "v2 MCP entry requires codemode:false" };
  }
  return { status: "ok" };
}

function checkJsonMcp(paths, getServers, flavor) {
  let issue = { status: "missing", detail: "MCP entry missing" };
  for (const path of new Set(paths)) {
    const r = readJson(path);
    if (r.status === "missing") continue;
    if (r.status !== "ok" || !plain(r.value)) {
      issue = { status: "unreadable", detail: "config file unreadable" };
      continue;
    }
    const servers = getServers(r.value);
    if (!plain(servers) || !Object.hasOwn(servers, "cave-tools")) continue;
    const checked = mcpEntry(servers["cave-tools"], flavor);
    if (checked.status === "ok") return checked;
    issue = checked;
  }
  return issue;
}

function codexMcpFromText(text) {
  const section = tomlSection(text, (name) => CODEX_MCP_SECTION.test(name));
  if (!section.found) return { status: "missing", detail: "mcp_servers.cave-tools section missing" };
  const entries = tomlEntries(section.lines);
  const command = tomlString(entries.get("command"));
  if (!command || !command.trim()) {
    return { status: "missing", detail: "mcp_servers.cave-tools command missing or empty" };
  }
  if (tomlFalse(entries.get("enabled"))) {
    return { status: "missing", detail: "mcp_servers.cave-tools disabled (enabled=false)" };
  }
  return { status: "ok" };
}

function checkCodexMcp(dir) {
  const r = readText(join(dir, "config.toml"));
  if (r.status !== "ok") {
    return {
      status: r.status === "missing" ? "missing" : "unreadable",
      detail: `config file ${r.status}`,
    };
  }
  return codexMcpFromText(r.text);
}

function codexHooksDisabled(text) {
  const section = tomlSection(text, (name) => FEATURES_SECTION.test(name));
  if (!section.found) return false;
  return tomlFalse(tomlEntries(section.lines).get("hooks"));
}

function hasHook(root, event, needle) {
  for (const r of [root, root?.hooks].filter(plain)) {
    for (const group of Array.isArray(r[event]) ? r[event] : []) {
      const handlers = Array.isArray(group?.hooks) ? group.hooks : [group];
      if (handlers.some((h) => typeof h?.command === "string" && h.command.includes(needle))) {
        return true;
      }
    }
  }
  return false;
}

function checkHooksFile(file, events, needle, extra) {
  const r = readJson(file);
  if (r.status !== "ok") {
    return {
      status: r.status === "missing" ? "missing" : "unreadable",
      detail: `hooks file ${r.status}`,
    };
  }
  if (!plain(r.value)) return { status: "unsupported", detail: "hooks root unsupported" };
  const missing = events.filter((event) => !hasHook(r.value, event, needle));
  if (missing.length) {
    return { status: "missing", detail: `missing job hook event(s): ${missing.join(", ")}` };
  }
  const extraProblem = extra?.();
  return extraProblem ? { status: "missing", detail: extraProblem } : { status: "ok" };
}

function loadOpencode(dir) {
  const r = readJson(join(dir, "opencode.json"));
  if (r.status === "missing") {
    const jsonc = fileState(join(dir, "opencode.jsonc"));
    if (jsonc !== "missing") {
      return jsonc === "ok"
        ? { status: "unsupported", detail: "OpenCode JSONC config unsupported" }
        : { status: "unreadable", detail: "OpenCode alternate config unreadable" };
    }
    return { status: "missing", detail: "opencode.json missing" };
  }
  if (r.status !== "ok") return { status: "unreadable", detail: "opencode.json unreadable" };
  return plain(r.value)
    ? { status: "ok", config: r.value }
    : { status: "unsupported", detail: "OpenCode config root unsupported" };
}

function opencodeMcp(loaded) {
  if (loaded.status !== "ok") {
    return { check: { status: loaded.status, detail: loaded.detail }, variant: "unknown" };
  }
  const mcp = loaded.config.mcp;
  if (mcp !== undefined && !plain(mcp)) {
    return { check: { status: "unsupported", detail: "mcp config shape unsupported" }, variant: "unknown" };
  }
  if (plain(mcp) && Object.hasOwn(mcp, "servers") && !plain(mcp.servers)) {
    return { check: { status: "unsupported", detail: "v2 mcp.servers shape unsupported" }, variant: "unknown" };
  }
  const servers = plain(mcp?.servers) ? mcp.servers : null;
  if (servers) {
    if (!Object.hasOwn(servers, "cave-tools")) {
      return { check: { status: "missing", detail: "v2 mcp.servers.cave-tools missing" }, variant: "v2" };
    }
    return { check: mcpEntry(servers["cave-tools"], "v2"), variant: "v2" };
  }
  if (plain(mcp) && Object.hasOwn(mcp, "cave-tools")) {
    return { check: mcpEntry(mcp["cave-tools"], "v1"), variant: "v1" };
  }
  return { check: { status: "missing", detail: "mcp cave-tools entry missing" }, variant: "unknown" };
}

function isPluginRef(entry) {
  if (typeof entry === "string") {
    return entry === "./plugins/cave-tools"
      || entry === "./plugins/cave-tools/plugin.js"
      || entry.endsWith("/plugins/cave-tools")
      || entry.endsWith("/plugins/cave-tools/plugin.js")
      || entry.includes("/plugins/cave-tools");
  }
  return plain(entry) && typeof entry.package === "string" && isPluginRef(entry.package);
}

function opencodePlugin(loaded, configDir, variant) {
  if (loaded.status !== "ok") {
    return { status: loaded.status, detail: loaded.detail ?? "plugin config unavailable" };
  }
  let ref = null;
  for (const key of ["plugin", "plugins"]) {
    const found = Array.isArray(loaded.config[key]) ? loaded.config[key].find(isPluginRef) : undefined;
    if (found !== undefined) {
      ref = typeof found === "string" ? found : found.package;
      break;
    }
  }
  if (!ref) return { status: "missing", detail: "plugin not registered in opencode.json" };
  let target = ref.startsWith("~/") ? join(HOME, ref.slice(2)) : ref;
  if (target.startsWith("file://")) {
    try {
      target = fileURLToPath(target);
    } catch {
      return { status: "unsupported", detail: "plugin reference unsupported" };
    }
  }
  if (target.endsWith("/plugin.js")) target = dirname(target);
  const pluginDir = isAbsolute(target) ? target : resolve(configDir, target);
  const needed = ["plugin.js", "job-notify.mjs", ...(variant === "v2" ? ["index.js"] : [])];
  const missing = needed.filter((name) => fileState(join(pluginDir, name)) === "missing");
  if (missing.length) return { status: "missing", detail: `plugin files missing: ${missing.join(", ")}` };
  return needed.some((name) => fileState(join(pluginDir, name)) === "unreadable")
    ? { status: "unreadable", detail: "plugin files unreadable" }
    : { status: "ok" };
}

function aggregate(checks) {
  const values = Object.values(checks).map((c) => c.status);
  return ISSUE_ORDER.find((status) => values.includes(status)) ?? "healthy";
}

const rootIssue = (state) => ({
  status: state,
  checks: null,
  ...(state === "unsupported" ? { detail: "config path is not a directory" } : {}),
});

function inspectClaude() {
  const id = "claude";
  const label = "Claude Code";
  const override = process.env.CLAUDE_CONFIG_DIR;
  const dir = override || join(HOME, ".claude");
  const dirState = rootState(dir);
  const cfgState = override ? "missing" : fileState(join(HOME, ".claude.json"));
  if (dirState === "missing" && cfgState === "missing") {
    return { id, label, status: "not-installed", checks: null };
  }
  if (dirState === "unreadable" || (dirState === "missing" && cfgState === "unreadable")) {
    return { id, label, status: "unreadable", checks: null };
  }
  if (dirState === "unsupported") return { id, label, ...rootIssue(dirState) };
  const mcpPaths = override
    ? [join(dir, "settings.json"), join(dir, ".claude.json")]
    : [join(dir, "settings.json"), join(HOME, ".claude.json")];
  const checks = {
    mcp: checkJsonMcp(mcpPaths, (v) => v.mcpServers, "claude"),
    guidance: checkGuidance(join(dir, "CLAUDE.md"), "claude"),
    jobNotify: {
      status: "skipped",
      detail: "not statically checked (Claude Tasks capability is runtime/Go-server only)",
    },
    hiddenHelpers: checkHidden([
      join(dir, "CLAUDE.md"),
      join(dir, "skills", "caveman", "SKILL.md"),
      join(dir, "skills", "cave-tools", "SKILL.md"),
      join(HOME, ".agents", "skills", "caveman", "SKILL.md"),
    ]),
  };
  return { id, label, status: aggregate(checks), checks };
}

function inspectRootHost(id, label, dir, build) {
  const state = rootState(dir);
  if (state === "missing") return { id, label, status: "not-installed", checks: null };
  return state === "ok" ? build() : { id, label, ...rootIssue(state) };
}

function inspectCodex() {
  const id = "codex";
  const label = "Codex CLI";
  const dir = join(HOME, ".codex");
  return inspectRootHost(id, label, dir, () => {
    const checks = {
      mcp: checkCodexMcp(dir),
      guidance: checkGuidance(join(dir, "AGENTS.md"), "codex"),
      jobNotify: checkHooksFile(
        join(dir, "hooks.json"),
        ["PostToolUse", "UserPromptSubmit"],
        "codex-job-notify.mjs",
        () => {
          const cfg = readText(join(dir, "config.toml"));
          return cfg.status === "ok" && codexHooksDisabled(cfg.text)
            ? "hooks disabled under [features] in config"
            : null;
        },
      ),
      hiddenHelpers: checkHidden([join(dir, "AGENTS.md")]),
    };
    return { id, label, status: aggregate(checks), checks };
  });
}

function inspectOpenCode() {
  const id = "opencode";
  const label = "OpenCode";
  const dir = process.env.XDG_CONFIG_HOME
    ? join(process.env.XDG_CONFIG_HOME, "opencode")
    : join(HOME, ".config", "opencode");
  const state = rootState(dir);
  if (state === "missing") {
    return { id, label, status: "not-installed", checks: null, variant: "unknown" };
  }
  if (state !== "ok") {
    return { id, label, ...rootIssue(state), variant: "unknown" };
  }
  const loaded = loadOpencode(dir);
  const { check: mcp, variant } = opencodeMcp(loaded);
  const checks = {
    mcp,
    guidance: checkGuidance(join(dir, "AGENTS.md"), "opencode"),
    jobNotify: opencodePlugin(loaded, dir, variant),
    hiddenHelpers: checkHidden([join(dir, "AGENTS.md")]),
  };
  return { id, label, status: aggregate(checks), checks, variant };
}

function inspectCursor() {
  const id = "cursor";
  const label = "Cursor";
  const dir = join(HOME, ".cursor");
  return inspectRootHost(id, label, dir, () => {
    const checks = {
      mcp: checkJsonMcp([join(dir, "mcp.json")], (v) => v.mcpServers, "cursor"),
      guidance: checkGuidance(join(dir, "rules", "cave-tools.mdc"), "cursor"),
      jobNotify: checkHooksFile(
        join(dir, "hooks.json"),
        ["postToolUse", "sessionStart"],
        "cursor-job-notify.mjs",
      ),
      hiddenHelpers: checkHidden([
        join(dir, "rules", "cave-tools.mdc"),
        join(dir, "rules", "cave-discipline.mdc"),
      ]),
    };
    return { id, label, status: aggregate(checks), checks };
  });
}

function audit() {
  const hosts = [inspectClaude(), inspectCodex(), inspectOpenCode(), inspectCursor()];
  const summary = { healthy: 0, notInstalled: 0, issues: 0 };
  for (const host of hosts) {
    if (host.status === "healthy") summary.healthy += 1;
    else if (host.status === "not-installed") summary.notInstalled += 1;
    else summary.issues += 1;
  }
  return { version: 1, readOnly: true, scope: SCOPE, ok: summary.issues === 0, summary, hosts };
}

function renderText(report) {
  const lines = ["cave-tools doctor (static read-only audit)", ""];
  for (const host of report.hosts) {
    const variant = host.variant && host.variant !== "unknown" ? ` (${host.variant})` : "";
    let line = `${host.label}${variant}: ${host.status}`;
    if (host.checks) {
      const checks = Object.entries(host.checks)
        .map(([key, check]) => `${LABELS[key] ?? key}=${check.status}`)
        .join(" ");
      line += ` [${checks}]`;
    }
    if (host.detail) line += ` (${host.detail})`;
    lines.push(line);
    if (host.checks) {
      for (const [key, check] of Object.entries(host.checks)) {
        if (check.status !== "ok" && check.detail) {
          lines.push(`  ${LABELS[key] ?? key}: ${check.status} (${check.detail})`);
        }
      }
    }
  }
  lines.push(
    "",
    `Summary: ${report.summary.healthy} healthy, ${report.summary.notInstalled} not installed, ${report.summary.issues} with findings`,
    `Scope: ${report.scope}.`,
  );
  return `${lines.join("\n")}\n`;
}

export function runDoctor(argv = process.argv.slice(2)) {
  if (argv.includes("--help") || argv.includes("-h")) {
    process.stdout.write(USAGE);
    return 0;
  }
  const bad = argv.find((arg) => arg !== "--json");
  if (bad) {
    process.stderr.write(`cave-tools doctor: unknown argument: ${bad}\n\n${USAGE}`);
    return 2;
  }
  const report = audit();
  process.stdout.write(
    argv.includes("--json") ? `${JSON.stringify(report, null, 2)}\n` : renderText(report),
  );
  return report.ok ? 0 : 1;
}

const DAY_MS = 86_400_000;

function parsePerformanceArgs(argv) {
  const opts = { days: 7, json: false, help: false };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === "--performance") continue;
    if (arg === "--json") opts.json = true;
    else if (arg === "--help" || arg === "-h") opts.help = true;
    else if (arg === "--days" || arg.startsWith("--days=")) {
      let raw;
      if (arg === "--days") {
        raw = argv[++i];
        if (raw === undefined) return { error: "--days needs a value" };
      } else {
        raw = arg.slice("--days=".length);
      }
      if (!/^[0-9]+$/.test(raw)) return { error: "--days must be an integer between 1 and 30" };
      const n = Number(raw);
      if (!Number.isInteger(n) || n < 1 || n > 30) {
        return { error: "--days must be an integer between 1 and 30" };
      }
      opts.days = n;
    } else {
      return { error: `unknown argument: ${arg}` };
    }
  }
  return opts;
}

async function collectDatabasePerformance(dbPath, cutoff) {
  const empty = {
    missingFiles: null,
    repeatedFailures: null,
    cache: { hits: null, total: null, hitRate: null },
  };
  let db;
  try {
    const { default: Database } = await import("better-sqlite3");
    db = new Database(dbPath, { readonly: true, fileMustExist: true });
  } catch {
    try {
      db?.close();
    } catch {
      // Ignore close failure.
    }
    return empty;
  }

  let missingFiles = null;
  let repeatedFailures = null;
  let cache = { hits: null, total: null, hitRate: null };
  try {
    try {
      const row = db
        .prepare(
          `SELECT COUNT(*) AS n FROM tool_errors
           WHERE created_at >= ? AND reason_code = 'not_found' AND tool IN ('cave__read', 'cave__edit')`,
        )
        .get(cutoff);
      missingFiles = Number(row.n);
    } catch {
      missingFiles = null;
    }

    try {
      const row = db
        .prepare(
          `SELECT COALESCE(SUM(cnt - 1), 0) AS extra FROM (
             SELECT COUNT(*) AS cnt FROM tool_errors
             WHERE created_at >= ? AND file_hash IS NOT NULL
             GROUP BY session_hash, tool, reason_code, file_hash
             HAVING COUNT(*) > 1
           )`,
        )
        .get(cutoff);
      repeatedFailures = Number(row.extra);
    } catch {
      repeatedFailures = null;
    }

    try {
      const row = db
        .prepare(
          `SELECT COALESCE(SUM(cache_hits), 0) AS hits,
                  COALESCE(SUM(cache_hits + cache_misses), 0) AS total
           FROM sessions WHERE updated_at >= ?`,
        )
        .get(cutoff);
      const hits = Number(row.hits);
      const total = Number(row.total);
      cache = { hits, total, hitRate: total > 0 ? hits / total : null };
    } catch {
      cache = { hits: null, total: null, hitRate: null };
    }
  } finally {
    try {
      db.close();
    } catch {
      // Ignore close failure.
    }
  }

  return { missingFiles, repeatedFailures, cache };
}

function formatMs(value) {
  return value === null || value === undefined ? "n/a" : `${Number(value.toFixed(1))}ms`;
}

function formatRatioPct(part, total) {
  return total > 0 ? `${((part / total) * 100).toFixed(1)}%` : "n/a";
}

function renderPerformanceText(report) {
  const lines = [
    `cave-tools performance (last ${report.days} days, local data)`,
    `calls: ${report.calls}, errors: ${report.errors} (${formatRatioPct(report.errors, report.calls)})`,
  ];
  for (const t of report.tools.slice(0, 5)) {
    lines.push(
      `  ${t.tool}  calls ${t.calls}  errors ${t.errors}  p50 ${formatMs(t.p50)}  p95 ${formatMs(t.p95)}`,
    );
  }
  lines.push(
    `missing files: ${report.missingFiles === null ? "n/a" : report.missingFiles}`,
    `repeated failures: ${report.repeatedFailures === null ? "n/a" : report.repeatedFailures}`,
    `invalidate calls: ${report.invalidateCalls === null ? "n/a" : report.invalidateCalls}`,
    `read cache: ${
      report.cache.hits === null
        ? "n/a"
        : report.cache.hits
    } of ${report.cache.total === null ? "n/a" : report.cache.total} hits (${
      report.cache.hitRate === null ? "n/a" : `${(report.cache.hitRate * 100).toFixed(1)}%`
    })`,
  );
  return `${lines.join("\n")}\n`;
}

export async function runPerformance(argv = process.argv.slice(2)) {
  const opts = parsePerformanceArgs(argv);
  if (opts.error) {
    process.stderr.write(`cave-tools doctor: ${opts.error}\n\n${USAGE}`);
    return 2;
  }
  if (opts.help) {
    process.stdout.write(USAGE);
    return 0;
  }

  const metrics = await collectMetrics({ days: opts.days, env: process.env });
  const tools = Object.entries(metrics.byTool)
    .filter(([tool]) => tool !== "(none)")
    .map(([tool, s]) => ({
      tool,
      calls: s.total,
      errors: s.errors,
      p50: s.p50,
      p95: s.p95,
    }))
    .sort((a, b) => b.calls - a.calls || (a.tool < b.tool ? -1 : a.tool > b.tool ? 1 : 0));
  const calls = metrics.byEvent?.call?.total ?? 0;
  const errors = metrics.byEvent?.call?.errors ?? 0;
  const invalidateCalls = metrics.byTool?.cave__invalidate?.total ?? 0;

  const dataDir = process.env.CAVE_TOOLS_DATA_DIR?.trim()
    ? process.env.CAVE_TOOLS_DATA_DIR.trim()
    : join(homedir(), ".cache", "cave-tools");
  const cutoff = Date.now() - opts.days * DAY_MS;
  const dbStats = await collectDatabasePerformance(join(dataDir, "cave-tools.db"), cutoff);

  const report = {
    days: opts.days,
    calls,
    errors,
    tools,
    missingFiles: dbStats.missingFiles,
    repeatedFailures: dbStats.repeatedFailures,
    invalidateCalls,
    cache: dbStats.cache,
  };

  process.stdout.write(
    opts.json ? `${JSON.stringify(report, null, 2)}\n` : renderPerformanceText(report),
  );
  return 0;
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const argv = process.argv.slice(2);
  if (argv.includes("--performance")) {
    process.exitCode = await runPerformance(argv);
  } else {
    process.exitCode = runDoctor(argv);
  }
}
