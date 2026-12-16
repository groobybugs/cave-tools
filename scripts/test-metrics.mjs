#!/usr/bin/env node
// Tests for scripts/metrics.mjs. Synthetic temp dirs only; no real metrics
// dir, HOME, or repo files are touched. Run: node scripts/test-metrics.mjs

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import {
  formatUtcDate,
  getMetricsDir,
  parseArgs,
  parseUtcDate,
  percentile,
  validateRecord,
  windowDates,
} from "./metrics.mjs";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const METRICS = join(ROOT, "scripts", "metrics.mjs");
const SECRET = "SECRET_METRICS_SENTINEL_4815";
const DAY_MS = 86_400_000;
const todayMs = Date.now();
const today = formatUtcDate(todayMs);
const yesterday = formatUtcDate(todayMs - DAY_MS);
const temps = [];

function tempDir(label) {
  const preferred = process.platform === "linux" ? join(tmpdir(), "opencode") : tmpdir();
  mkdirSync(preferred, { recursive: true, mode: 0o700 });
  const dir = mkdtempSync(join(preferred, `cave-tools-metrics-${label}-`));
  temps.push(dir);
  return dir;
}

function writeDay(dir, date, lines) {
  const text = lines.map((l) => (typeof l === "string" ? l : JSON.stringify(l))).join("\n") + "\n";
  writeFileSync(join(dir, `${date}.jsonl`), text, "utf8");
}

function rec(overrides = {}) {
  return {
    ts: todayMs,
    version: "0.7.0",
    host: "opencode",
    runtime: "ts",
    event: "call",
    ok: true,
    ms: 10,
    ...overrides,
  };
}

function runCli(args, metricsDir) {
  const home = tempDir("home");
  const res = spawnSync(process.execPath, [METRICS, ...args], {
    cwd: ROOT,
    env: {
      ...process.env,
      HOME: home,
      CAVE_TOOLS_METRICS_DIR: metricsDir,
    },
    encoding: "utf8",
    timeout: 15000,
  });
  if (res.error) throw res.error;
  assert.ok(!`${res.stdout}${res.stderr}`.includes(SECRET), "output must not leak record content");
  return res;
}

let passed = 0;
function ok(name) {
  passed += 1;
  console.log(`ok - ${name}`);
}

function testPercentileAndDates() {
  assert.equal(percentile([], 50), null);
  assert.equal(percentile([10], 99), 10);
  assert.equal(percentile([30, 10, 20], 50), 20);
  assert.equal(percentile([10, 20, 30, 40], 50), 20); // nearest-rank
  assert.equal(percentile([10, 20, 30, 40], 95), 40);
  assert.equal(percentile([10, 20, 30, 40], 0), 10);
  assert.equal(percentile([1, 2], 101), null);

  assert.equal(parseUtcDate("2024-02-29"), "2024-02-29");
  assert.equal(parseUtcDate("2025-02-29"), null);
  assert.equal(parseUtcDate("2026-13-01"), null);
  assert.equal(parseUtcDate("2026-1-01"), null);
  assert.deepEqual(windowDates(1, todayMs), [today]);
  const week = windowDates(7, todayMs);
  assert.equal(week.length, 7);
  assert.equal(week[6], today);
  assert.equal(week[0], formatUtcDate(todayMs - 6 * DAY_MS));
  ok("percentile nearest-rank and UTC date helpers");
}

function testParseArgs() {
  assert.deepEqual(parseArgs([]), { days: 7, json: false, help: false });
  assert.deepEqual(parseArgs(["--days", "3", "--json"]), { days: 3, json: true, help: false });
  assert.deepEqual(parseArgs(["--days=30"]), { days: 30, json: false, help: false });
  assert.equal(parseArgs(["--help"]).help, true);
  for (const bad of [
    ["--days", "0"], ["--days", "31"], ["--days", "1.5"], ["--days", "abc"],
    ["--days"], ["--days="], ["--days", "-1"], ["--bogus"], ["positional"],
    ["--days", "2", "--days", "3"],
  ]) {
    assert.throws(() => parseArgs(bad), undefined, JSON.stringify(bad));
  }
  ok("parseArgs defaults and strict --days 1..30 validation");
}

function testValidateRecord() {
  const good = validateRecord(rec({ tool: "cave__bash_status", lagMs: 5 }));
  assert.deepEqual(Object.keys(good), ["ts", "version", "host", "runtime", "event", "ok", "ms", "tool", "lagMs"]);
  assert.ok(validateRecord(rec()));
  const invalid = [
    null, [], "x", 42,
    rec({ extra: SECRET }),
    rec({ host: "mars" }),
    rec({ runtime: "node" }),
    rec({ event: "explode" }),
    rec({ version: "latest" }),
    rec({ version: 7 }),
    rec({ ok: "true" }),
    rec({ ms: -1 }),
    rec({ ms: Number.NaN }),
    rec({ ms: Number.POSITIVE_INFINITY }),
    rec({ ts: -5 }),
    rec({ ts: "now" }),
    rec({ lagMs: -1 }),
    rec({ tool: "/home/someone/secret-bash" }),
    rec({ tool: "../read" }),
    rec({ tool: "read --flag" }),
    rec({ tool: `has ${SECRET} inside` }),
    rec({ tool: "" }),
    rec({ tool: 42 }),
  ];
  for (const bad of invalid) assert.equal(validateRecord(bad), null, JSON.stringify(bad)?.slice(0, 80));
  const missing = rec();
  delete missing.ms;
  assert.equal(validateRecord(missing), null);
  ok("validateRecord strict allowlists, rejects paths/content/extra keys");
}

function testEnvResolution() {
  assert.ok(getMetricsDir({ CAVE_TOOLS_METRICS_DIR: "custom-metrics" }).endsWith("custom-metrics"));
  assert.ok(getMetricsDir({ CAVE_TOOLS_METRICS_DIR: "  ", HOME: "/synthetic-home" }).endsWith(join(".cache", "cave-tools", "metrics")));
  ok("metrics dir resolution (env override, default under HOME)");
}

function syntheticDir() {
  const dir = tempDir("data");
  const rows = [
    rec({ ms: 10, tool: "read" }),
    rec({ ms: 20, tool: "cave__bash", ok: false }),
    rec({ ms: 30, tool: "bash_start" }),
    rec({ ms: 40, tool: "cave__bash_start" }),
    rec({ ms: 50, tool: "bash_status" }),
    rec({ ms: 60, tool: "cave__bash_status" }),
    rec({ ms: 70, tool: "bash_status" }),
    rec({ ms: 80, tool: "bash_status", ok: false }),
    rec({ ms: 90, tool: "bash_start", ok: false }),
    rec({ ms: 100, event: "notify", lagMs: 5 }),
    rec({ ms: 110, event: "notify", lagMs: 15, host: "codex", runtime: "go", version: "0.6.0" }),
  ];
  writeDay(dir, today, rows);
  writeDay(dir, yesterday, [rec({ ts: todayMs - DAY_MS, ms: 15, host: "claude", runtime: "hook", event: "register", tool: "read" })]);
  return dir;
}

function testCliJsonAggregation() {
  const dir = syntheticDir();
  const res = runCli(["--json"], dir);
  assert.equal(res.status, 0, res.stderr);
  const r = JSON.parse(res.stdout);
  assert.equal(r.days, 7);
  assert.equal(r.to, today);
  assert.equal(r.total, 12);
  assert.equal(r.successes, 9);
  assert.equal(r.errors, 3);
  assert.equal(r.durations.count, 12);
  assert.equal(r.durations.p50, 50);
  assert.equal(r.durations.p95, 110);
  assert.equal(r.durations.p99, 110);
  assert.equal(r.notifyLag.count, 2);
  assert.equal(r.notifyLag.p50, 5);
  assert.equal(r.notifyLag.p95, 15);
  assert.equal(r.bashStartSuccesses, 2);
  assert.equal(r.bashStatusPollSuccesses, 3);
  assert.equal(r.bashStatusPollsPerBashStart, 1.5);
  assert.equal(r.byDay[today].total, 11);
  assert.equal(r.byDay[today].durations.p50, 60);
  assert.equal(r.byDay[yesterday].total, 1);
  assert.equal(r.byVersion["0.6.0"].total, 1);
  assert.equal(r.byVersion["0.7.0"].total, 11);
  assert.equal(r.byHost.codex.total, 1);
  assert.equal(r.byHost.claude.total, 1);
  assert.equal(r.byHost.opencode.total, 10);
  assert.equal(r.byRuntime.go.total, 1);
  assert.equal(r.byRuntime.hook.total, 1);
  assert.equal(r.byRuntime.ts.total, 10);
  assert.equal(r.byTool.bash_start.total, 2);
  assert.equal(r.byTool.bash_start.successes, 1);
  assert.equal(r.byTool.bash_start.errors, 1);
  assert.equal(r.byTool["cave__bash_start"].total, 1);
  assert.equal(r.byTool["cave__bash_start"].successes, 1);
  assert.equal(r.byTool["cave__bash_status"].successes, 1);
  // Per-tool stats are call-only: yesterday's register/read record and the
  // tool-less notify records are excluded from byTool (but kept in totals).
  assert.equal(r.byTool.read.total, 1);
  assert.equal(r.byTool.read.durations.p50, 10);
  assert.equal(r.byTool["(none)"], undefined);
  // Combined version/tool: call-only, success-only latency, same totals.
  const vt = r.byVersionTool;
  assert.equal(vt["0.7.0:bash_status"].total, 3);
  assert.equal(vt["0.7.0:bash_status"].successes, 2);
  assert.equal(vt["0.7.0:bash_status"].errors, 1);
  assert.equal(vt["0.7.0:bash_status"].durations.count, 2);
  assert.equal(vt["0.7.0:bash_status"].durations.p50, 50);
  assert.equal(vt["0.7.0:bash_status"].durations.p95, 70);
  assert.equal(vt["0.7.0:bash_status"].durations.p99, 70);
  assert.equal(vt["0.7.0:bash_status"].successDurations.p50, 50);
  assert.equal(vt["0.7.0:bash_start"].total, 2);
  assert.equal(vt["0.7.0:bash_start"].durations.p50, 30); // failed 90ms call excluded
  assert.equal(vt["0.7.0:cave__bash"].total, 1);
  assert.equal(vt["0.7.0:cave__bash"].durations.count, 0);
  assert.equal(vt["0.7.0:cave__bash"].durations.p50, null);
  assert.equal(vt["0.7.0:read"].total, 1);
  assert.equal(vt["0.7.0:(none)"], undefined);
  assert.equal(Object.keys(vt).some((k) => k.startsWith("0.6.0:")), false);
  assert.equal(r.byEvent.notify.total, 2);
  assert.equal(r.byEvent.register.total, 1);
  assert.equal(r.files.read, 2);
  ok("CLI --json aggregates day/version/host/runtime/tool/event, percentiles, lag, poll ratio");
}

function testCliTextAndDays() {
  const dir = syntheticDir();
  const text = runCli([], dir);
  assert.equal(text.status, 0, text.stderr);
  for (const needle of [
    "records: total=12 successes=9 errors=3", "duration ms: count=12 p50=50", "p95=110", "notify lag ms:",
    "bash_status polls per successful bash_start: 1.5 (polls=3 starts=2)",
    "by day:", "by version:", "by host:", "by runtime:", "by tool:",
    "by version/tool (call, success-only latency):", "0.7.0:bash_status total=3", "by event:",
    today, yesterday,
  ]) assert.ok(text.stdout.includes(needle), needle);

  const oneDay = JSON.parse(runCli(["--days", "1", "--json"], dir).stdout);
  assert.equal(oneDay.total, 11); // yesterday's file is outside the window
  assert.equal(oneDay.byDay[yesterday], undefined);

  assert.equal(runCli(["--help"], dir).status, 0);
  assert.match(runCli(["--help"], dir).stdout, /Usage:/);
  const bad = runCli(["--days", "31"], dir);
  assert.equal(bad.status, 2);
  assert.equal(bad.stdout, "");
  assert.match(bad.stderr, /--days/);
  assert.equal(runCli(["--nope"], dir).status, 2);
  ok("CLI text report, --days window, help, usage exit 2");
}

function testToleratesMalformedMissingSymlink() {
  const missing = runCli(["--json"], join(tempDir("parent"), "does-not-exist"));
  assert.equal(missing.status, 0, missing.stderr);
  const empty = JSON.parse(missing.stdout);
  assert.equal(empty.total, 0);
  assert.equal(empty.bashStatusPollsPerBashStart, null);
  assert.equal(empty.durations.p50, null);
  assert.equal(Object.keys(empty.byDay).length, 7);
  assert.equal(empty.files.missing, 7);

  const dir = tempDir("messy");
  writeDay(dir, today, [
    rec({ ms: 42, tool: "read" }),
    "{not json",
    "[]",
    JSON.stringify({ ...rec(), host: "mars" }),
    JSON.stringify({ ...rec(), tool: `/home/someone/${SECRET}` }),
    JSON.stringify({ ...rec(), note: SECRET }),
    "",
    "x".repeat(9000),
    rec({ ms: 43, tool: "grep" }),
  ]);
  // Symlinked day file must be skipped, not followed or double-counted.
  symlinkSync(join(dir, `${today}.jsonl`), join(dir, `${yesterday}.jsonl`));
  const res = runCli(["--json"], dir);
  assert.equal(res.status, 0, res.stderr);
  const r = JSON.parse(res.stdout);
  assert.equal(r.total, 2);
  assert.equal(r.malformedLines, 1);
  assert.equal(r.invalidRecords, 4);
  assert.equal(r.oversizedLines, 1);
  assert.equal(r.files.skipped, 1);
  assert.equal(r.byDay[today].total, 2);
  ok("tolerates missing dir/file, malformed/invalid/oversized lines, symlink files");
}

function testCallOnlyToolStats() {
  // Regression: register/notify records carrying a tool name must not
  // count as bash starts/polls, per-tool latency, or byVersionTool rows.
  // They still count in overall totals and byEvent.
  const dir = tempDir("callonly");
  writeDay(dir, today, [
    rec({ ms: 10, tool: "bash_start" }),
    rec({ ms: 20, tool: "bash_status" }),
    rec({ ms: 999, event: "notify", tool: "bash_status", lagMs: 7 }),
    rec({ ms: 888, event: "register", tool: "bash_start" }),
    rec({ ms: 777, event: "notify", tool: "bash_start" }),
    rec({ ms: 30, tool: "read" }),
    rec({ ms: 666, event: "register", tool: "read" }),
    rec({ ms: 555, event: "notify", tool: "read", ok: false, lagMs: 9 }),
  ]);
  const res = runCli(["--json"], dir);
  assert.equal(res.status, 0, res.stderr);
  const r = JSON.parse(res.stdout);
  assert.equal(r.total, 8);
  assert.equal(r.successes, 7);
  assert.equal(r.errors, 1);
  assert.equal(r.bashStartSuccesses, 1);
  assert.equal(r.bashStatusPollSuccesses, 1);
  assert.equal(r.bashStatusPollsPerBashStart, 1);
  assert.equal(r.byTool.bash_start.total, 1);
  assert.equal(r.byTool.bash_start.durations.p50, 10);
  assert.equal(r.byTool.bash_status.total, 1);
  assert.equal(r.byTool.bash_status.durations.p50, 20);
  assert.equal(r.byTool.read.total, 1);
  assert.equal(r.byTool.read.durations.p50, 30);
  assert.equal(r.byVersionTool["0.7.0:bash_status"].total, 1);
  assert.equal(r.byVersionTool["0.7.0:bash_status"].durations.p50, 20);
  assert.equal(r.byVersionTool["0.7.0:bash_start"].total, 1);
  assert.equal(r.byVersionTool["0.7.0:read"].durations.p50, 30);
  assert.equal(r.byEvent.call.total, 3);
  assert.equal(r.byEvent.register.total, 2);
  assert.equal(r.byEvent.notify.total, 3);
  assert.equal(r.notifyLag.count, 2); // lagMs still collected from notify records
  ok("call-only per-tool latency and bash starts/polls exclude register/notify (regression)");
}

function main() {
  try {
    testPercentileAndDates();
    testParseArgs();
    testValidateRecord();
    testEnvResolution();
    testCliJsonAggregation();
    testCliTextAndDays();
    testToleratesMalformedMissingSymlink();
    testCallOnlyToolStats();
    console.log(`ok - all ${passed} metrics test groups passed`);
  } finally {
    for (const dir of temps) rmSync(dir, { recursive: true, force: true });
  }
}

main();
