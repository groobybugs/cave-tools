#!/usr/bin/env node
// Tests for privacy-safe MCP call timing (src/call-metrics.ts).
//
// Covers the shared on-disk contract: canonical cave__ tool names, host
// detection, daily UTC JSONL files with private permissions, symlink
// refusal, 30-day retention cleanup at most once per process, the
// CAVE_TOOLS_METRICS=off switch, and end-to-end recording of actual
// tools/call responses (success, returned isError, thrown unknown tool,
// cave__bash_start/cave__bash_status, and the daemon path exactly once).
// Imports the built output (dist/), so run `pnpm build` first.
// All state lives in a fresh synthetic temp directory.
//
// Run: node scripts/test-call-metrics.mjs
import { strict as assert } from "node:assert";
import { spawn, spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const TMP_BASE = process.platform === "linux" ? join("/tmp", "opencode") : tmpdir();
mkdirSync(TMP_BASE, { recursive: true, mode: 0o700 });
const SCRATCH = mkdtempSync(join(TMP_BASE, "call-metrics-"));
const DIST = join(ROOT, "dist");
const IS_WIN = process.platform === "win32";

let pass = 0;
function ok(name) {
  pass += 1;
  console.log(`PASS ${name}`);
}

function requireFreshDist() {
  const pairs = [
    ["src/call-metrics.ts", "call-metrics.js"],
    ["src/index.ts", "index.js"],
  ];
  for (const [source, built] of pairs) {
    const sourcePath = join(ROOT, source);
    const builtPath = join(DIST, built);
    assert.ok(existsSync(builtPath), `missing ${builtPath} — run pnpm build first`);
    assert.ok(
      statSync(builtPath).mtimeMs >= statSync(sourcePath).mtimeMs,
      `stale ${builtPath} — rebuild before testing`,
    );
  }
}
requireFreshDist();

const Metrics = await import(pathToFileURL(join(DIST, "call-metrics.js")).href);
const pkg = JSON.parse(readFileSync(join(ROOT, "package.json"), "utf-8"));

const ALLOWED_KEYS = new Set(["ts", "version", "host", "runtime", "event", "ok", "ms", "tool", "lagMs"]);
function assertRecordShape(record) {
  for (const key of Object.keys(record)) {
    assert.ok(ALLOWED_KEYS.has(key), `non-allowlisted key ${key} in ${JSON.stringify(record)}`);
  }
  for (const key of ["ts", "version", "host", "runtime", "event", "ok", "ms"]) {
    assert.ok(key in record, `missing ${key} in ${JSON.stringify(record)}`);
  }
  assert.equal(typeof record.ts, "number");
  assert.equal(typeof record.ms, "number");
  assert.ok(record.ms >= 0, `negative ms in ${JSON.stringify(record)}`);
  assert.equal(typeof record.ok, "boolean");
}

function readLines(file) {
  return readFileSync(file, "utf-8")
    .split("\n")
    .filter((line) => line.trim() !== "")
    .map((line) => JSON.parse(line));
}

// 1. Canonical tool names.
{
  const cases = new Map([
    ["cave__bash", "cave__bash"],
    ["cave__bash_start", "cave__bash_start"],
    ["cave__bash_status", "cave__bash_status"],
    ["cave-tools_cave__bash_start", "cave__bash_start"],
    ["mcp__cave-tools__cave__bash_status", "cave__bash_status"],
    ["bash_start", "cave__bash_start"],
    ["  cave__read  ", "cave__read"],
    ["cave__nope_secret", undefined],
    ["CAVE__BASH", undefined],
    ["", undefined],
    [42, undefined],
    [undefined, undefined],
  ]);
  for (const [input, want] of cases) {
    assert.equal(Metrics.canonicalToolName(input), want, `canonicalToolName(${String(input)})`);
  }
  ok("unit canonical tool names");
}

// 2. Host detection from existing signals, else unknown.
{
  assert.equal(Metrics.detectMetricsHost({}, null), "unknown");
  assert.equal(Metrics.detectMetricsHost({}, { "ai.opencode/sessionID": "s1" }), "opencode");
  assert.equal(
    Metrics.detectMetricsHost({}, { "io.modelcontextprotocol/clientInfo": { name: "codex" } }),
    "codex",
  );
  assert.equal(
    Metrics.detectMetricsHost({}, { "io.modelcontextprotocol/clientInfo": { name: "cursor" } }),
    "cursor",
  );
  assert.equal(
    Metrics.detectMetricsHost({}, { clientInfo: { name: "claude-code" } }),
    "claude",
  );
  assert.equal(Metrics.detectMetricsHost({ OPENCODE_CONFIG_DIR: "/x" }, null), "opencode");
  assert.equal(Metrics.detectMetricsHost({ CODEX_HOME: "/x" }, null), "codex");
  assert.equal(Metrics.detectMetricsHost({ CURSOR_TASK_ID: "x" }, null), "cursor");
  assert.equal(Metrics.detectMetricsHost({ CLAUDE_CODE_ENTRYPOINT: "cli" }, null), "claude");
  // Per-request meta wins over process env.
  assert.equal(
    Metrics.detectMetricsHost({ CODEX_HOME: "/x" }, { "ai.opencode/sessionID": "s" }),
    "opencode",
  );
  // The initialize-time clientInfo name outranks process env.
  assert.equal(Metrics.detectMetricsHost({}, null, "cursor"), "cursor");
  assert.equal(Metrics.detectMetricsHost({ CURSOR_TASK_ID: "x" }, null, "codex"), "codex");
  ok("unit host detection");
}

// 3. Writer shape, sanitization, permissions, default dir.
{
  const now = Date.UTC(2026, 0, 2, 3, 4, 5);
  const dir = join(SCRATCH, "unit-shape");
  const env = { CAVE_TOOLS_METRICS_DIR: dir };
  assert.equal(
    Metrics.recordCallMetric({
      version: "1.2.3", host: "codex", runtime: "ts",
      tool: "mcp__cave-tools__cave__bash_status", ok: true, ms: 1.2345, env, now,
    }),
    true,
  );
  assert.equal(
    Metrics.recordMetric({
      version: "bogus", host: "evil-host", runtime: "ts", event: "notify",
      tool: "cave__nope_secret", ok: false, ms: -5, lagMs: 12.5, env, now,
    }),
    true,
  );
  const file = join(dir, "2026-01-02.jsonl");
  const records = readLines(file);
  assert.equal(records.length, 2);
  records.forEach(assertRecordShape);
  assert.deepEqual(records[0], {
    ts: now, version: "1.2.3", host: "codex", runtime: "ts", event: "call",
    ok: true, ms: 1.2345, tool: "cave__bash_status",
  });
  assert.equal(records[1].version, pkg.version);
  assert.equal(records[1].host, "unknown");
  assert.equal(records[1].event, "notify");
  assert.equal(records[1].ms, 0);
  assert.equal(records[1].lagMs, 12.5);
  assert.ok(!("tool" in records[1]), "unknown tool must be omitted");
  assert.ok(!readFileSync(file, "utf-8").includes("nope_secret"));
  if (!IS_WIN) {
    assert.equal(statSync(dir).mode & 0o777, 0o700);
    assert.equal(statSync(file).mode & 0o777, 0o600);
  }
  ok("unit writer shape + sanitization + permissions");
}

// 4. CAVE_TOOLS_METRICS=off disables recording entirely.
{
  const dir = join(SCRATCH, "unit-off");
  const env = { CAVE_TOOLS_METRICS_DIR: dir, CAVE_TOOLS_METRICS: "off" };
  assert.equal(
    Metrics.recordCallMetric({ version: pkg.version, host: "unknown", tool: "cave__bash", ok: true, ms: 1, env }),
    false,
  );
  assert.ok(!existsSync(dir), "disabled metrics must not create the dir");
  ok("unit metrics off switch");
}

// 5. Symlink refusal (final file and folder) + creation-only pruning of
//    valid-schema dated logs; existing folder mode is never chmodded.
{
  const now = Date.UTC(2026, 0, 2, 3, 4, 5);
  const dayName = (ms) => `${new Date(ms).toISOString().slice(0, 10)}.jsonl`;
  const validLine = (ts) =>
    `${JSON.stringify({
      ts, version: pkg.version, host: "unknown", runtime: "ts",
      event: "call", ok: true, ms: 1.5, tool: "cave__bash",
    })}\n`;

  if (!IS_WIN) {
    const dir = join(SCRATCH, "unit-symlink");
    mkdirSync(dir, { recursive: true, mode: 0o700 });
    const victim = join(SCRATCH, "victim.txt");
    writeFileSync(victim, "victim\n", { mode: 0o600 });
    symlinkSync(victim, join(dir, dayName(now)));
    assert.equal(
      Metrics.recordCallMetric({
        version: pkg.version, host: "unknown", tool: "cave__bash", ok: true, ms: 1,
        env: { CAVE_TOOLS_METRICS_DIR: dir }, now,
      }),
      false,
    );
    assert.equal(readFileSync(victim, "utf-8"), "victim\n");

    const realFolder = join(SCRATCH, "unit-real-folder");
    mkdirSync(realFolder, { recursive: true, mode: 0o700 });
    const folderLink = join(SCRATCH, "unit-folder-link");
    symlinkSync(realFolder, folderLink);
    assert.equal(
      Metrics.recordCallMetric({
        version: pkg.version, host: "unknown", tool: "cave__bash", ok: true, ms: 1,
        env: { CAVE_TOOLS_METRICS_DIR: folderLink }, now,
      }),
      false,
    );
    assert.deepEqual(readdirSync(realFolder), [], "folder symlink was followed");
    ok("unit symlink final file and folder refused");
  }

  const dir = join(SCRATCH, "unit-retention");
  mkdirSync(dir, { recursive: true, mode: 0o755 });
  if (!IS_WIN) chmodSync(dir, 0o755);
  const oldMs = now - 31 * 86_400_000;
  const oldName = dayName(oldMs);
  const invalidName = dayName(now - 32 * 86_400_000);
  const mismatchName = dayName(now - 33 * 86_400_000);
  const recentMs = now - 86_400_000;
  const recentName = dayName(recentMs);
  writeFileSync(join(dir, oldName), validLine(oldMs));
  writeFileSync(join(dir, invalidName), "not-json\n");
  writeFileSync(join(dir, mismatchName), validLine(now));
  writeFileSync(join(dir, recentName), validLine(recentMs));
  writeFileSync(join(dir, "keep.txt"), "keep\n");
  const env = { CAVE_TOOLS_METRICS_DIR: dir };
  const input = { version: pkg.version, host: "unknown", tool: "cave__ls", ok: true, ms: 1.25, env, now };
  assert.equal(Metrics.recordCallMetric(input), true);
  if (!IS_WIN) {
    assert.equal(statSync(dir).mode & 0o777, 0o755, "existing folder must not be chmodded");
  }
  assert.ok(!existsSync(join(dir, oldName)), "old valid-schema log must be pruned on creation");
  assert.ok(existsSync(join(dir, invalidName)), "invalid-schema dated file must be kept");
  assert.ok(existsSync(join(dir, mismatchName)), "date-mismatched log must be kept");
  assert.ok(existsSync(join(dir, recentName)), "recent log must be kept");
  assert.ok(existsSync(join(dir, "keep.txt")), "unrelated file must be kept");
  const secondOldMs = now - 40 * 86_400_000;
  const secondOld = dayName(secondOldMs);
  writeFileSync(join(dir, secondOld), validLine(secondOldMs));
  assert.equal(Metrics.recordCallMetric(input), true);
  assert.ok(existsSync(join(dir, secondOld)), "prune must run only on file creation");
  ok("unit retention prune on creation, valid schema only");
}

// 6. Dir precedence: METRICS_DIR > DATA_DIR/metrics > ~/.cache/cave-tools/metrics.
{
  assert.equal(
    Metrics.callMetricsDir({ CAVE_TOOLS_DATA_DIR: "synthetic-data" }),
    join("synthetic-data", "metrics"),
  );
  assert.equal(
    Metrics.callMetricsDir({ CAVE_TOOLS_METRICS_DIR: "synthetic-metrics", CAVE_TOOLS_DATA_DIR: "synthetic-data" }),
    "synthetic-metrics",
  );
  if (!IS_WIN) {
    const fakeHome = join(SCRATCH, "home");
    const prevHome = process.env.HOME;
    process.env.HOME = fakeHome;
    try {
      assert.equal(Metrics.callMetricsDir({}), join(fakeHome, ".cache", "cave-tools", "metrics"));
    } finally {
      if (prevHome === undefined) delete process.env.HOME;
      else process.env.HOME = prevHome;
    }
    ok("unit default metrics dir");
  }
}

// ---- MCP integration ---------------------------------------------------

function scrubbedEnv(tag, metricsDir, extra = {}) {
  const env = { ...process.env };
  for (const key of Object.keys(env)) {
    if (
      key === "OPENCODE" || key === "CLAUDECODE" ||
      key.startsWith("OPENCODE_") || key.startsWith("CODEX_") ||
      key.startsWith("CURSOR_") || key.startsWith("CLAUDE_CODE_")
    ) {
      delete env[key];
    }
  }
  delete env.CAVE_TOOLS_IMPL;
  delete env.CAVE_TOOLS_GO_BIN;
  env.CAVE_TOOLS_METRICS_DIR = metricsDir;
  env.CAVE_TOOLS_METRICS = "";
  env.CAVE_TOOLS_DATA_DIR = join(SCRATCH, `data-${tag}`);
  env.CLAUDE_CONFIG_DIR = join(SCRATCH, `claude-${tag}`);
  mkdirSync(env.CAVE_TOOLS_DATA_DIR, { recursive: true, mode: 0o700 });
  mkdirSync(env.CLAUDE_CONFIG_DIR, { recursive: true, mode: 0o700 });
  return { ...env, ...extra };
}

function startMcpServer(env) {
  const child = spawn(process.execPath, [join(DIST, "cli.js"), "mcp"], {
    cwd: ROOT,
    env,
    stdio: ["pipe", "pipe", "pipe"],
  });
  let buffer = "";
  let stderr = "";
  const pending = new Map();
  child.stderr.on("data", (chunk) => {
    stderr += chunk;
  });
  child.stdout.on("data", (chunk) => {
    buffer += chunk;
    let idx;
    while ((idx = buffer.indexOf("\n")) >= 0) {
      const line = buffer.slice(0, idx).trim();
      buffer = buffer.slice(idx + 1);
      if (!line) continue;
      let msg;
      try {
        msg = JSON.parse(line);
      } catch {
        continue;
      }
      const waiter = pending.get(msg.id);
      if (waiter) {
        pending.delete(msg.id);
        clearTimeout(waiter.timer);
        waiter.resolve(msg);
      }
    }
  });
  function request(id, method, params) {
    return new Promise((resolvePromise, rejectPromise) => {
      const timer = setTimeout(() => {
        pending.delete(id);
        rejectPromise(new Error(`timed out waiting for ${method}; stderr: ${stderr}`));
      }, 20000);
      pending.set(id, { resolve: resolvePromise, reject: rejectPromise, timer });
      child.stdin.write(`${JSON.stringify({ jsonrpc: "2.0", id, method, params })}\n`);
    });
  }
  async function close() {
    try {
      child.stdin.end();
    } catch {}
    await Promise.race([
      new Promise((res) => child.once("exit", res)),
      new Promise((res) => setTimeout(res, 3000)),
    ]);
    if (child.exitCode === null && !child.killed) child.kill("SIGKILL");
  }
  return { child, request, close, stderr: () => stderr };
}

async function initialize(client, clientName = "call-metrics-test") {
  const response = await client.request(1, "initialize", {
    protocolVersion: "2025-06-18",
    capabilities: {},
    clientInfo: { name: clientName, version: "0" },
  });
  assert.ok(response.result, `initialize failed: ${JSON.stringify(response)}`);
  client.child.stdin.write(`${JSON.stringify({ jsonrpc: "2.0", method: "notifications/initialized" })}\n`);
}

function textOf(result) {
  return (result?.content ?? [])
    .map((block) => block.text ?? "")
    .join("\n");
}

function metricsRecords(metricsDir) {
  const names = readdirSync(metricsDir).filter((name) => name.endsWith(".jsonl")).sort();
  assert.equal(names.length, 1, `expected one dated metrics file, got ${names}`);
  return readLines(join(metricsDir, names[0]));
}

// 7. End-to-end: success, isError, thrown unknown tool, bash_start/status.
{
  const metricsDir = join(SCRATCH, "mcp-metrics");
  const client = startMcpServer(scrubbedEnv("mcp", metricsDir, { CAVE_TOOLS_DAEMON: "0" }));
  try {
    await initialize(client);
    await client.request(2, "tools/list", {});

    const listed = join(SCRATCH, "listed");
    mkdirSync(listed, { recursive: true });
    let response = await client.request(3, "tools/call", {
      name: "cave__ls",
      arguments: { path: listed },
    });
    assert.ok(response.result, `cave__ls failed: ${JSON.stringify(response)}`);
    assert.notEqual(response.result.isError, true);

    response = await client.request(4, "tools/call", {
      name: "cave__ls",
      arguments: { path: "/nonexistent-cave-metrics-xyz" },
    });
    assert.equal(response.result?.isError, true, `expected isError: ${JSON.stringify(response)}`);

    response = await client.request(5, "tools/call", {
      name: "cave__nope_secret",
      arguments: {},
    });
    assert.ok(
      response.error || response.result?.isError === true,
      `unknown tool must error: ${JSON.stringify(response)}`,
    );

    response = await client.request(6, "tools/call", {
      name: "cave__bash_start",
      arguments: { command: "echo started-ok", description: "metrics job" },
    });
    assert.notEqual(response.result?.isError, true, `bash_start failed: ${JSON.stringify(response)}`);
    const jobMatch = /jobId:\s*(\S+)/.exec(textOf(response.result));
    assert.ok(jobMatch, `no jobId in bash_start result: ${textOf(response.result)}`);

    response = await client.request(7, "tools/call", {
      name: "cave__bash_status",
      arguments: { jobId: jobMatch[1], wait: 10 },
    });
    assert.notEqual(response.result?.isError, true, `bash_status failed: ${JSON.stringify(response)}`);
  } finally {
    await client.close();
  }

  const records = metricsRecords(metricsDir);
  assert.equal(records.length, 5, `expected exactly 5 call records: ${JSON.stringify(records)}`);
  const wantTools = ["cave__ls", "cave__ls", undefined, "cave__bash_start", "cave__bash_status"];
  const wantOK = [true, false, false, true, true];
  const before = Date.now() - 60000;
  const after = Date.now() + 60000;
  records.forEach((record, index) => {
    assertRecordShape(record);
    assert.equal(record.version, pkg.version, `record ${index} version`);
    assert.equal(record.runtime, "ts", `record ${index} runtime`);
    assert.equal(record.event, "call", `record ${index} event`);
    assert.equal(record.host, "unknown", `record ${index} host`);
    assert.equal(record.tool, wantTools[index], `record ${index} tool`);
    assert.equal(record.ok, wantOK[index], `record ${index} ok`);
    assert.ok(record.ts >= before && record.ts <= after, `record ${index} ts out of range`);
  });
  const raw = readFileSync(
    join(metricsDir, readdirSync(metricsDir).find((name) => name.endsWith(".jsonl"))),
    "utf-8",
  );
  assert.ok(!raw.includes("nope_secret"), "raw unknown tool name leaked into metrics");
  assert.ok(!raw.includes(SCRATCH), "absolute temp path leaked into metrics");
  assert.ok(!raw.includes("started-ok"), "tool output leaked into metrics");
  ok("mcp end-to-end records success/error/bash_start/bash_status once each");
}

// 8. Host from the initialize-time clientInfo when meta/env say nothing.
{
  const metricsDir = join(SCRATCH, "host-metrics");
  const client = startMcpServer(scrubbedEnv("host", metricsDir, { CAVE_TOOLS_DAEMON: "0" }));
  try {
    await initialize(client, "cursor");
    const target = join(SCRATCH, "host-listed");
    mkdirSync(target, { recursive: true });
    const response = await client.request(2, "tools/call", {
      name: "cave__ls",
      arguments: { path: target },
    });
    assert.ok(response.result, `cave__ls failed: ${JSON.stringify(response)}`);
    assert.notEqual(response.result.isError, true);
  } finally {
    await client.close();
  }
  const records = metricsRecords(metricsDir);
  assert.equal(records.length, 1);
  assert.equal(records[0].host, "cursor");
  assert.equal(records[0].tool, "cave__ls");
  ok("mcp host from initialize clientInfo");
}

// 9. Daemon path: the thin client records exactly once; the daemon server
//    (which dispatches directly) must not record a second time.
{
  if (!IS_WIN) {
    const metricsDir = join(SCRATCH, "daemon-metrics");
    const runDir = join(SCRATCH, "run");
    mkdirSync(runDir, { recursive: true, mode: 0o700 });
    const env = scrubbedEnv("daemon", metricsDir, {
      CAVE_TOOLS_DAEMON: "1",
      XDG_RUNTIME_DIR: runDir,
    });
    const client = startMcpServer(env);
    try {
      await initialize(client);
      const target = join(SCRATCH, "daemon-listed");
      mkdirSync(target, { recursive: true });
      const response = await client.request(2, "tools/call", {
        name: "cave__ls",
        arguments: { path: target },
      });
      assert.ok(response.result, `daemon cave__ls failed: ${JSON.stringify(response)}`);
      assert.notEqual(response.result.isError, true);
    } finally {
      await client.close();
      spawnSync(process.execPath, [join(DIST, "cli.js"), "daemon", "stop"], {
        cwd: ROOT,
        env,
        timeout: 15000,
        stdio: "ignore",
      });
    }
    const records = metricsRecords(metricsDir);
    assert.equal(records.length, 1, `daemon call recorded ${records.length} times, want 1`);
    records.forEach(assertRecordShape);
    assert.equal(records[0].tool, "cave__ls");
    assert.equal(records[0].ok, true);
    ok("mcp daemon call recorded exactly once");
  }
}

console.log(`\n${pass} tests passed`);
rmSync(SCRATCH, { recursive: true, force: true });
