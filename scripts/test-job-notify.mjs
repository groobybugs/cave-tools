#!/usr/bin/env node
// Focused regression suite for src/plugins/opencode/job-notify.mjs.
// Uses only temporary fixtures; never reads or writes a live cache.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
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
  utimesSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const MODULE_PATH = resolve(ROOT, "src/plugins/opencode/job-notify.mjs");
const MODULE_URL = pathToFileURL(MODULE_PATH).href;
const { registerJob, drainJobs, hasPendingJobs, watchSessionJobs } = await import(MODULE_URL);

const STALE_MS = 24 * 60 * 60 * 1000;
const originalEnv = {
  dataDir: process.env.CAVE_TOOLS_DATA_DIR,
  notify: process.env.CAVE_TOOLS_JOB_NOTIFY,
  mode: process.env.CAVE_TOOLS_JOB_NOTIFY_MODE,
  output: process.env.CAVE_TOOLS_JOB_NOTIFY_OUTPUT,
  metrics: process.env.CAVE_TOOLS_METRICS,
  metricsDir: process.env.CAVE_TOOLS_METRICS_DIR,
};

function createRoot() {
  const preferred = process.platform === "linux" ? join("/tmp", "opencode") : tmpdir();
  try {
    mkdirSync(preferred, { recursive: true, mode: 0o700 });
    return mkdtempSync(join(preferred, "cave-job-notify-test-"));
  } catch {
    mkdirSync(tmpdir(), { recursive: true, mode: 0o700 });
    return mkdtempSync(join(tmpdir(), "cave-job-notify-test-"));
  }
}

const ROOT_TMP = createRoot();
let fixtureCounter = 0;

function fixture() {
  fixtureCounter += 1;
  const base = join(ROOT_TMP, `case-${fixtureCounter}`);
  const dataDir = join(base, "data");
  const jobsDir = join(dataDir, "jobs");
  const pendingDir = join(dataDir, "job-notify");
  const metricsDir = join(base, "metrics");
  mkdirSync(jobsDir, { recursive: true, mode: 0o700 });
  delete process.env.CAVE_TOOLS_JOB_NOTIFY;
  delete process.env.CAVE_TOOLS_JOB_NOTIFY_MODE;
  delete process.env.CAVE_TOOLS_JOB_NOTIFY_OUTPUT;
  delete process.env.CAVE_TOOLS_METRICS;
  process.env.CAVE_TOOLS_DATA_DIR = dataDir;
  process.env.CAVE_TOOLS_METRICS_DIR = metricsDir;
  return {
    base,
    dataDir,
    jobsDir,
    pendingDir,
    metricsDir,
    metricsFile(date = new Date().toISOString().slice(0, 10)) {
      return join(metricsDir, `${date}.jsonl`);
    },
    readMetrics() {
      if (!existsSync(metricsDir)) return [];
      const out = [];
      for (const name of readdirSync(metricsDir).sort()) {
        if (!name.endsWith(".jsonl")) continue;
        const text = readFileSync(join(metricsDir, name), "utf8");
        for (const line of text.split("\n")) {
          if (line.length > 0) out.push(JSON.parse(line));
        }
      }
      return out;
    },
    readMetricsText() {
      if (!existsSync(metricsDir)) return "";
      return readdirSync(metricsDir)
        .sort()
        .filter((name) => name.endsWith(".jsonl"))
        .map((name) => readFileSync(join(metricsDir, name), "utf8"))
        .join("");
    },
    logPath(jobId) {
      return join(jobsDir, `${jobId}.log`);
    },
    resultPath(jobId) {
      return join(jobsDir, `${jobId}.result.json`);
    },
    writeLog(jobId, text) {
      writeFileSync(this.logPath(jobId), text, { mode: 0o600 });
      return this.logPath(jobId);
    },
    writeResult(jobId, overrides = {}) {
      const body = {
        version: 1,
        jobId,
        endedAt: 1700000000000,
        exitCode: 0,
        signal: null,
        ...overrides,
      };
      writeFileSync(this.resultPath(jobId), `${JSON.stringify(body)}\n`, { mode: 0o600 });
      return this.resultPath(jobId);
    },
  };
}

function startText(jobId, logPath, command = "echo SUPERSECRET_COMMAND") {
  return [
    `Background job started: ${command}`,
    `jobId: ${jobId}`,
    "pid: 4242",
    `logPath: ${logPath}`,
    "",
    `Poll with cave__bash_status { "jobId": "${jobId}", "wait": 60 } — wait returns on exit.`,
  ].join("\n");
}

function mcpOutput(text) {
  return { content: [{ type: "text", text }] };
}

function startOutput(jobId, logPath, command) {
  return mcpOutput(startText(jobId, logPath, command));
}

function pendingFiles(dir) {
  if (!existsSync(dir)) return [];
  return readdirSync(dir).sort();
}

function recordName(host, sessionId) {
  const hash = createHash("sha256")
    .update(host)
    .update("\0")
    .update(sessionId)
    .digest("hex");
  return `${hash}.json`;
}

function runChild(script, env) {
  return new Promise((done, fail) => {
    const child = spawn(process.execPath, ["--input-type=module", "-e", script], {
      cwd: ROOT,
      env: { ...process.env, ...env },
      stdio: ["ignore", "pipe", "pipe"],
    });
    let stdout = "";
    let stderr = "";
    child.stdout.setEncoding("utf8");
    child.stderr.setEncoding("utf8");
    child.stdout.on("data", (chunk) => (stdout += chunk));
    child.stderr.on("data", (chunk) => (stderr += chunk));
    child.on("error", fail);
    child.on("close", (code) => done({ code, stdout, stderr }));
  });
}

async function waitFor(predicate, timeoutMs = 2000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (await predicate()) return true;
    await new Promise((done) => setTimeout(done, 10));
  }
  return (await predicate()) === true;
}

async function completeJob(f, session, jobId, options = {}) {
  const logPath = f.writeLog(jobId, options.log ?? `output for ${jobId}`);
  assert.equal(
    await registerJob(
      "opencode",
      session,
      "cave__bash_start",
      startOutput(jobId, logPath, options.command),
    ),
    true,
  );
  f.writeResult(jobId, options.result || {});
  const summaries = await drainJobs("opencode", session, { waitMs: 0 });
  assert.equal(summaries.length, 1);
  return summaries[0];
}

const tests = [];
function test(name, fn) {
  tests.push({ name, fn });
}

test("valid register uses MCP or plain text and private hashed pending record", async () => {
  const f = fixture();
  const jobId = "jabc123";
  const sessionId = "session/private:alpha";
  const logPath = f.writeLog(jobId, "log body");

  assert.equal(
    await registerJob("opencode", sessionId, "cave__bash_start", startOutput(jobId, logPath)),
    true,
  );
  assert.deepEqual(await drainJobs("opencode", sessionId), []);

  const files = pendingFiles(f.pendingDir).filter((name) => name.endsWith(".json"));
  assert.equal(files.length, 1);
  assert.match(files[0], /^[0-9a-f]{64}\.json$/);
  assert.equal(files[0].includes("session"), false);
  assert.equal(files[0].includes("private"), false);
  if (process.platform !== "win32") {
    assert.equal(statSync(f.pendingDir).mode & 0o077, 0);
    assert.equal(statSync(join(f.pendingDir, files[0])).mode & 0o077, 0);
  }
  const recordText = readFileSync(join(f.pendingDir, files[0]), "utf8");
  assert.equal(recordText.includes("session/private:alpha"), false);
  assert.equal(recordText.includes(jobId), true);

  const job2 = "jplain01";
  const log2 = f.writeLog(job2, "log2");
  assert.equal(
    await registerJob("codex", "session-plain", "cave__bash_start", startText(job2, log2)),
    true,
  );
  const job3 = "jresult1";
  const log3 = f.writeLog(job3, "log3");
  assert.equal(
    await registerJob(
      "opencode",
      "session-result",
      "mcp__cave-tools__cave__bash_start",
      { result: mcpOutput(startText(job3, log3)) },
    ),
    true,
  );
});

test("exact tool matching accepts aliases and rejects lookalikes", async () => {
  const f = fixture();
  const allowed = [
    "cave__bash_start",
    "cave-tools_cave__bash_start",
    "mcp__cave-tools__cave__bash_start",
  ];
  for (let i = 0; i < allowed.length; i += 1) {
    const jobId = `jalias${i}`;
    const logPath = f.writeLog(jobId, "x");
    assert.equal(
      await registerJob("opencode", "alias-session", allowed[i], startOutput(jobId, logPath)),
      true,
    );
  }
  const rejected = [
    "cave__bash_start_extra",
    "prefix_cave__bash_start",
    "cave__bash_start ",
    "cave__bash_status",
    "mcp__evil__cave__bash_start",
    "bash_start",
    "",
    null,
  ];
  const badId = "jreject1";
  const badLog = f.writeLog(badId, "x");
  for (const toolName of rejected) {
    assert.equal(
      await registerJob("opencode", "alias-session", toolName, startOutput(badId, badLog)),
      false,
      `tool should reject: ${String(toolName)}`,
    );
  }
  const syntheticId = "j_v2_1";
  const syntheticLog = f.writeLog(syntheticId, "x");
  assert.equal(
    await registerJob("opencode", "alias-session", "cave__bash_start", startOutput(syntheticId, syntheticLog)),
    true,
  );
});

test("malformed inputs, mismatched pairs, and traversal are rejected", async () => {
  const f = fixture();
  const jobId = "jgood001";
  const logPath = f.writeLog(jobId, "x");
  const good = startText(jobId, logPath);

  for (const host of ["claude", "OpenCode", "", null, undefined]) {
    assert.equal(await registerJob(host, "s", "cave__bash_start", mcpOutput(good)), false);
  }
  for (const session of ["", "   ", null, undefined, 5, "x".repeat(2049)]) {
    assert.equal(await registerJob("opencode", session, "cave__bash_start", mcpOutput(good)), false);
  }
  for (const output of [
    null,
    undefined,
    {},
    42,
    { content: [] },
    { content: "x" },
    [],
    { isError: true, content: [{ type: "text", text: good }] },
  ]) {
    assert.equal(await registerJob("opencode", "s", "cave__bash_start", output), false);
  }

  const cases = [
    `jobId: ${jobId}`,
    `logPath: ${logPath}`,
    `jobId: ../evil\nlogPath: ${join(f.jobsDir, "evil.log")}`,
    `jobId: j123/../../evil\nlogPath: ${join(f.jobsDir, "j123/../../evil.log")}`,
    `jobId: ${jobId}\nlogPath: ${join(f.base, "outside.log")}`,
    `jobId: ${jobId}\nlogPath: ${join(f.jobsDir, "other.log")}`,
    `jobId: ${jobId}\nlogPath: ${join(f.jobsDir, "jgood002.log")}`,
    `jobId: ${jobId}\njobId: ${jobId}\nlogPath: ${logPath}`,
    `jobId: ${jobId}\nlogPath: ${logPath}\nlogPath: ${logPath}`,
    `jobId: ${jobId}\nlogPath: ${logPath}\njobId: jgood002\nlogPath: ${join(f.jobsDir, "jgood002.log")}`,
    `jobId: ${jobId} extra\nlogPath: ${logPath}`,
    `jobId: JGOOD001\nlogPath: ${join(f.jobsDir, "JGOOD001.log")}`,
  ];
  for (const text of cases) {
    assert.equal(
      await registerJob("opencode", "malformed", "cave__bash_start", mcpOutput(text)),
      false,
      `should reject: ${JSON.stringify(text)}`,
    );
  }
  assert.equal(
    await registerJob("opencode", "malformed", "cave__bash_start", mcpOutput(good)),
    true,
  );
  assert.equal(pendingFiles(f.pendingDir).filter((name) => name.endsWith(".json")).length, 1);
});

test("success, failure, and signal summaries never leak commands, dataDir, or log paths", async () => {
  const f = fixture();
  const session = "summary-session";
  const specs = [
    { jobId: "jok00001", exitCode: 0, signal: null, secret: "SECRET_OK_CMD" },
    { jobId: "jfail001", exitCode: 7, signal: null, secret: "SECRET_FAIL_CMD" },
    { jobId: "jsig0001", exitCode: null, signal: "SIGTERM", secret: "SECRET_SIG_CMD" },
  ];
  for (const spec of specs) {
    const logPath = f.writeLog(spec.jobId, `output line for ${spec.jobId}`);
    assert.equal(
      await registerJob(
        "opencode",
        session,
        "cave__bash_start",
        startOutput(spec.jobId, logPath, spec.secret),
      ),
      true,
    );
  }
  assert.deepEqual(await drainJobs("opencode", session), []);

  for (const spec of specs) {
    f.writeResult(spec.jobId, { exitCode: spec.exitCode, signal: spec.signal });
  }
  const summaries = await drainJobs("opencode", session, { waitMs: 0 });
  assert.equal(summaries.length, 3);
  const byJob = new Map();
  for (const summary of summaries) {
    assert.equal(typeof summary, "string");
    assert.match(summary, /j(ok00001|fail001|sig0001)/);
    assert.match(summary, /exit/i);
    assert.equal(summary.includes("SECRET_"), false);
    assert.equal(summary.includes(f.dataDir), false);
    assert.equal(summary.includes(f.logPath(specs.find((s) => summary.includes(s.jobId)).jobId)), false);
    assert.equal(summary.includes("Background job started"), false);
    const match = /^cave job (j[a-z0-9]+) /.exec(summary);
    byJob.set(match[1], summary);
  }
  assert.match(byJob.get("jok00001"), /0/);
  assert.match(byJob.get("jfail001"), /7/);
  assert.match(byJob.get("jsig0001"), /SIGTERM/);
  assert.match(byJob.get("jsig0001"), /null/);
  assert.deepEqual(await drainJobs("opencode", session), []);
});

test("log tail is included by default, normalized, and secrets are redacted", async () => {
  const f = fixture();
  const session = "tail-session";
  const jobId = "jtail001";
  const log = [
    "plain output line",
    "Authorization: Bearer abcdefgh12345678",
    "authorization: Basic dXNlcjpwYXNzd29yZA==",
    "aws AKIA1234567890ABCDEF",
    "api_key=apisecretvalue123",
    "-----BEGIN RSA PRIVATE KEY-----",
    "MIIEowIBAAKCAQEAprivatekeybody",
    "-----END RSA PRIVATE KEY-----",
    "github ghp_abcdefghijklmnopqrstuvwxyz",
    "gitlab glpat-abcdefghijklmnopqrst",
    "openai sk-abcdefghijklmnopqrstuvwx",
    "anthropic sk-ant-abcdefghijklmnopqrstuv",
    "npm npm_abcdefghij",
    "jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.sig1234567890",
    "postgres://user:supersecret@db.local:5432/app",
    "credential=abcdefghijklmnopqrstuvwxyz012345",
    "final line keeps ordinary text",
  ].join("\r\n") + "\r\n\r\n";
  const summary = await completeJob(f, session, jobId, {
    log,
    command: "echo RAW_SECRET_COMMAND",
    result: { exitCode: 0 },
  });
  assert.ok(summary.startsWith(`cave job ${jobId} exited with exit code 0\n`));
  assert.ok(summary.includes("plain output line"));
  assert.ok(summary.endsWith("final line keeps ordinary text"));
  assert.equal(summary.includes("\r"), false);
  for (const label of [
    "Bearer token",
    "Authorization header",
    "AWS key",
    "API key param",
    "Private key block",
    "GitHub token",
    "GitLab PAT",
    "OpenAI key",
    "Anthropic key",
    "npm token",
    "JWT",
    "Database URL",
    "Generic long secret",
  ]) {
    assert.ok(summary.includes(`[REDACTED:${label}]`), `missing redaction label ${label}`);
  }
  for (const secret of [
    "abcdefgh12345678",
    "dXNlcjpwYXNzd29yZA==",
    "AKIA1234567890ABCDEF",
    "apisecretvalue123",
    "MIIEowIBAAKCAQEAprivatekeybody",
    "ghp_abcdefghijklmnopqrstuvwxyz",
    "glpat-abcdefghijklmnopqrst",
    "sk-abcdefghijklmnopqrstuvwx",
    "sk-ant-abcdefghijklmnopqrstuv",
    "npm_abcdefghij",
    "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.sig1234567890",
    "supersecret",
    "abcdefghijklmnopqrstuvwxyz012345",
  ]) {
    assert.equal(summary.includes(secret), false, `secret leaked: ${secret}`);
  }
  assert.equal(summary.includes("RAW_SECRET_COMMAND"), false);
  assert.equal(summary.includes(f.dataDir), false);
  assert.equal(summary.includes(f.logPath(jobId)), false);
  assert.equal(summary.includes("... (truncated;"), false);
});

test("log tail is bounded by bytes, lines, chars, and line length", async () => {
  const f = fixture();

  const bytesId = "jtrunc01";
  const bytesSummary = await completeJob(f, "trunc-bytes", bytesId, {
    log: `OLD_START\n${"x".repeat(17000)}\nNEW_END\n`,
  });
  assert.equal(bytesSummary.includes("OLD_START"), false);
  assert.ok(bytesSummary.includes("NEW_END"));
  assert.ok(
    bytesSummary.endsWith(
      `\n... (truncated; call cave__bash_status { "jobId": "${bytesId}" } for full output)`,
    ),
  );
  assert.ok(bytesSummary.length < 2000);

  const linesId = "jlines01";
  const manyLines = Array.from(
    { length: 30 },
    (_, index) => `line-${String(index).padStart(2, "0")}`,
  ).join("\n");
  const linesSummary = await completeJob(f, "trunc-lines", linesId, { log: manyLines });
  assert.ok(linesSummary.includes("line-10"));
  assert.ok(linesSummary.includes("line-29"));
  assert.equal(linesSummary.includes("line-09"), false);
  assert.ok(linesSummary.includes("... (truncated; call cave__bash_status"));

  const charsId = "jchars01";
  const wideLines = Array.from(
    { length: 20 },
    (_, index) => `row-${String(index).padStart(2, "0")}-${"y".repeat(190)}`,
  ).join("\n");
  const charsSummary = await completeJob(f, "trunc-chars", charsId, { log: wideLines });
  assert.ok(charsSummary.includes("row-19-"));
  assert.equal(charsSummary.includes("row-00-"), false);
  assert.ok(charsSummary.includes("... (truncated; call cave__bash_status"));
  assert.ok(charsSummary.length < 1800);

  const lineId = "jlongl01";
  const lineSummary = await completeJob(f, "trunc-line", lineId, {
    log: `${"z".repeat(300)}\nshort tail`,
  });
  assert.equal(lineSummary.includes("z".repeat(241)), false);
  assert.ok(lineSummary.includes("short tail"));
  assert.ok(lineSummary.includes("... (truncated; call cave__bash_status"));
});

test("symlink log files are ignored fail-closed", async () => {
  const f = fixture();
  const session = "symlink-session";
  const jobId = "jsym0001";
  const target = join(f.base, "outside-secret.log");
  writeFileSync(target, "TOP_SECRET_OUTSIDE_TARGET\n", { mode: 0o600 });
  symlinkSync(target, f.logPath(jobId));
  assert.equal(
    await registerJob(
      "opencode",
      session,
      "cave__bash_start",
      startOutput(jobId, f.logPath(jobId)),
    ),
    true,
  );
  f.writeResult(jobId, { exitCode: 2 });
  const summaries = await drainJobs("opencode", session, { waitMs: 0 });
  assert.deepEqual(summaries, [
    `cave job ${jobId} exited with exit code 2`,
  ]);
  assert.equal(summaries[0].includes("TOP_SECRET_OUTSIDE_TARGET"), false);
});

test("CAVE_TOOLS_JOB_NOTIFY_OUTPUT controls tail inclusion", async () => {
  for (const value of ["off", "0", "false"]) {
    const f = fixture();
    process.env.CAVE_TOOLS_JOB_NOTIFY_OUTPUT = value;
    const jobId = "joff0001";
    const summary = await completeJob(f, `off-${value}`, jobId, {
      log: `hidden log ${"q".repeat(20000)}`,
      result: { exitCode: 4 },
    });
    assert.equal(summary, `cave job ${jobId} exited with exit code 4`);
  }

  {
    const f = fixture();
    process.env.CAVE_TOOLS_JOB_NOTIFY_OUTPUT = "failures";
    const okSummary = await completeJob(f, "failures-session", "jfsok001", {
      log: "HIDDEN_ON_SUCCESS",
      result: { exitCode: 0 },
    });
    assert.equal(okSummary, "cave job jfsok001 exited with exit code 0");
    const failSummary = await completeJob(f, "failures-session", "jfsfail1", {
      log: "VISIBLE_ON_FAILURE",
      result: { exitCode: 5 },
    });
    assert.ok(failSummary.includes("VISIBLE_ON_FAILURE"));
    const signalSummary = await completeJob(f, "failures-session", "jfssig01", {
      log: "VISIBLE_ON_SIGNAL",
      result: { exitCode: null, signal: "SIGKILL" },
    });
    assert.ok(signalSummary.includes("VISIBLE_ON_SIGNAL"));
  }

  for (const value of ["all", "1", "true"]) {
    const f = fixture();
    process.env.CAVE_TOOLS_JOB_NOTIFY_OUTPUT = value;
    const summary = await completeJob(f, `all-${value}`, "jall0001", {
      log: "VISIBLE_IN_ALL_MODE",
      result: { exitCode: 0 },
    });
    assert.ok(summary.includes("VISIBLE_IN_ALL_MODE"));
  }
});

test("hasPendingJobs and watchSessionJobs fire on later results and stop cleanly", async () => {
  const f = fixture();
  const session = "watch-session";
  const jobId = "jwatch01";
  assert.equal(hasPendingJobs("opencode", session), false);
  const logPath = f.writeLog(jobId, "watch log");
  assert.equal(
    await registerJob("opencode", session, "cave__bash_start", startOutput(jobId, logPath)),
    true,
  );
  assert.equal(hasPendingJobs("opencode", session), true);
  assert.equal(hasPendingJobs("codex", session), false);
  assert.equal(hasPendingJobs("opencode", "other-session"), false);
  assert.equal(hasPendingJobs("bad-host", session), false);

  let calls = 0;
  const delivered = [];
  const watcher = watchSessionJobs(
    "opencode",
    session,
    async () => {
      calls += 1;
      delivered.push(...(await drainJobs("opencode", session, { waitMs: 0 })));
    },
    { fallbackMs: 20, maxDurationMs: 5000 },
  );
  await new Promise((done) => setTimeout(done, 40));
  assert.equal(calls, 0);
  f.writeResult(jobId, { exitCode: 0 });
  assert.equal(
    await waitFor(() => calls > 0 && !hasPendingJobs("opencode", session), 2000),
    true,
  );
  assert.equal(calls, 1);
  assert.equal(delivered.length, 1);
  assert.match(delivered[0], new RegExp(`^cave job ${jobId} exited with exit code 0`));
  watcher.stop();
  watcher.stop();

  {
    const f2 = fixture();
    const job2 = "jwatch02";
    const log2 = f2.writeLog(job2, "watch log 2");
    assert.equal(
      await registerJob("opencode", "stopped", "cave__bash_start", startOutput(job2, log2)),
      true,
    );
    let stoppedCalls = 0;
    const stoppedWatcher = watchSessionJobs(
      "opencode",
      "stopped",
      async () => { stoppedCalls += 1; },
      { fallbackMs: 10 },
    );
    stoppedWatcher.stop();
    f2.writeResult(job2, { exitCode: 0 });
    await new Promise((done) => setTimeout(done, 80));
    assert.equal(stoppedCalls, 0);
    assert.equal(hasPendingJobs("opencode", "stopped"), true);
  }

  {
    const f3 = fixture();
    const job3 = "jwatch03";
    const log3 = f3.writeLog(job3, "watch log 3");
    assert.equal(
      await registerJob("opencode", "expires", "cave__bash_start", startOutput(job3, log3)),
      true,
    );
    let expiredCalls = 0;
    const expiredWatcher = watchSessionJobs(
      "opencode",
      "expires",
      async () => { expiredCalls += 1; },
      { fallbackMs: 10, maxDurationMs: 50 },
    );
    await new Promise((done) => setTimeout(done, 100));
    f3.writeResult(job3, { exitCode: 0 });
    await new Promise((done) => setTimeout(done, 80));
    assert.equal(expiredCalls, 0);
    expiredWatcher.stop();
  }
});

test("watchSessionJobs serializes onReady and rechecks after an in-flight wake", async () => {
  const f = fixture();
  const session = "serial-session";
  for (const jobId of ["jserial1", "jserial2"]) {
    const logPath = f.writeLog(jobId, `log ${jobId}`);
    assert.equal(
      await registerJob("opencode", session, "cave__bash_start", startOutput(jobId, logPath)),
      true,
    );
  }
  let calls = 0;
  let active = 0;
  let maxActive = 0;
  let release;
  const gate = new Promise((done) => { release = done; });
  const watcher = watchSessionJobs(
    "opencode",
    session,
    async () => {
      calls += 1;
      active += 1;
      maxActive = Math.max(maxActive, active);
      try {
        if (calls === 1) {
          await drainJobs("opencode", session, { waitMs: 0 });
          await gate;
        } else {
          await drainJobs("opencode", session, { waitMs: 0 });
        }
      } finally {
        active -= 1;
      }
    },
    { fallbackMs: 10, maxDurationMs: 5000 },
  );
  f.writeResult("jserial1", { exitCode: 0 });
  assert.equal(await waitFor(() => calls === 1, 1000), true);
  f.writeResult("jserial2", { exitCode: 0 });
  await new Promise((done) => setTimeout(done, 60));
  assert.equal(calls, 1, "onReady must not overlap while the first call is in flight");
  release();
  assert.equal(
    await waitFor(() => calls === 2 && !hasPendingJobs("opencode", session), 2000),
    true,
  );
  assert.equal(maxActive, 1);
  watcher.stop();
});

test("malformed sidecars, corrupt records, and unavailable data dirs never throw", async () => {
  const f = fixture();
  assert.equal(
    await registerJob(
      "opencode",
      "malformed-sidecar",
      "cave__bash_start",
      startOutput("jmal0001", f.logPath("jmal0001")),
    ),
    true,
  );
  writeFileSync(f.resultPath("jmal0001"), "{not json", { mode: 0o600 });
  assert.deepEqual(await drainJobs("opencode", "malformed-sidecar"), []);
  assert.deepEqual(await drainJobs("opencode", "malformed-sidecar"), []);
  assert.equal(
    pendingFiles(f.pendingDir).filter((name) => name.endsWith(".json")).length,
    0,
  );

  assert.equal(
    await registerJob(
      "opencode",
      "malformed-sidecar",
      "cave__bash_start",
      startOutput("jmal0002", f.logPath("jmal0002")),
    ),
    true,
  );
  f.writeResult("jmal0002", { jobId: "jdifferent" });
  assert.deepEqual(await drainJobs("opencode", "malformed-sidecar"), []);
  assert.equal(
    await registerJob(
      "opencode",
      "malformed-sidecar",
      "cave__bash_start",
      startOutput("jmal0003", f.logPath("jmal0003")),
    ),
    true,
  );
  f.writeResult("jmal0003", { signal: "SIGTERM\nINJECT" });
  assert.deepEqual(await drainJobs("opencode", "malformed-sidecar"), []);

  assert.equal(
    await registerJob(
      "opencode",
      "corrupt-record",
      "cave__bash_start",
      startOutput("jcorrupt", f.logPath("jcorrupt")),
    ),
    true,
  );
  const recordName = pendingFiles(f.pendingDir).find((name) => name.endsWith(".json"));
  writeFileSync(join(f.pendingDir, recordName), "{broken", { mode: 0o600 });
  assert.deepEqual(await drainJobs("opencode", "corrupt-record"), []);
  assert.equal(existsSync(join(f.pendingDir, recordName)), false);

  const blocked = join(f.base, "not-a-directory");
  writeFileSync(blocked, "file");
  process.env.CAVE_TOOLS_DATA_DIR = blocked;
  assert.equal(
    await registerJob(
      "opencode",
      "blocked",
      "cave__bash_start",
      startOutput("jblocked", join(blocked, "jobs", "jblocked.log")),
    ),
    false,
  );
  assert.deepEqual(await drainJobs("opencode", "blocked", { waitMs: 50 }), []);
  process.env.CAVE_TOOLS_DATA_DIR = f.dataDir;
});

test("session and host isolation with hashed private records", async () => {
  const f = fixture();
  const cases = [
    { host: "opencode", session: "session/A", jobId: "jiso0001" },
    { host: "opencode", session: "session/B", jobId: "jiso0002" },
    { host: "codex", session: "session/A", jobId: "jiso0003" },
  ];
  for (const item of cases) {
    assert.equal(
      await registerJob(
        item.host,
        item.session,
        "cave__bash_start",
        startOutput(item.jobId, f.logPath(item.jobId)),
      ),
      true,
    );
  }
  const names = pendingFiles(f.pendingDir).filter((name) => name.endsWith(".json"));
  assert.equal(names.length, 3);
  for (const name of names) {
    assert.match(name, /^[0-9a-f]{64}\.json$/);
    assert.equal(name.includes("session"), false);
  }
  for (const item of cases) f.writeResult(item.jobId);

  const openA = await drainJobs("opencode", "session/A");
  assert.equal(openA.length, 1);
  assert.match(openA[0], /jiso0001/);
  const codex = await drainJobs("codex", "session/A");
  assert.equal(codex.length, 1);
  assert.match(codex[0], /jiso0003/);
  const bSummary = await drainJobs("opencode", "session/B");
  assert.equal(bSummary.length, 1);
  assert.match(bSummary[0], /jiso0002/);
  assert.deepEqual(await drainJobs("codex", "session/B"), []);
});

test("session and host isolation drains each scope exactly once", async () => {
  const f = fixture();
  const cases = [
    { host: "opencode", session: "session/A", jobId: "jiscop01" },
    { host: "opencode", session: "session/B", jobId: "jiscop02" },
    { host: "codex", session: "session/A", jobId: "jiscop03" },
  ];
  for (const item of cases) {
    assert.equal(
      await registerJob(
        item.host,
        item.session,
        "cave__bash_start",
        startOutput(item.jobId, f.logPath(item.jobId)),
      ),
      true,
    );
    f.writeResult(item.jobId);
  }
  const openA = await drainJobs("opencode", "session/A");
  const openB = await drainJobs("opencode", "session/B");
  const codex = await drainJobs("codex", "session/A");
  assert.equal(openA.length, 1);
  assert.match(openA[0], /jiscop01/);
  assert.equal(openB.length, 1);
  assert.match(openB[0], /jiscop02/);
  assert.equal(codex.length, 1);
  assert.match(codex[0], /jiscop03/);
  assert.deepEqual(await drainJobs("opencode", "session/A"), []);
  assert.deepEqual(await drainJobs("opencode", "session/B"), []);
  assert.deepEqual(await drainJobs("codex", "session/A"), []);
});

test("disable switch and failures-only filter", async () => {
  const f = fixture();
  const jobId = "jdis0001";
  assert.equal(
    await registerJob(
      "opencode",
      "disable-session",
      "cave__bash_start",
      startOutput(jobId, f.logPath(jobId)),
    ),
    true,
  );
  f.writeResult(jobId, { exitCode: 0 });
  process.env.CAVE_TOOLS_JOB_NOTIFY = "off";
  assert.deepEqual(await drainJobs("opencode", "disable-session"), []);
  assert.equal(
    await registerJob(
      "opencode",
      "disable-session",
      "cave__bash_start",
      startOutput("jdis0002", f.logPath("jdis0002")),
    ),
    false,
  );
  process.env.CAVE_TOOLS_JOB_NOTIFY = " OFF ";
  assert.deepEqual(await drainJobs("opencode", "disable-session"), []);
  delete process.env.CAVE_TOOLS_JOB_NOTIFY;
  const enabled = await drainJobs("opencode", "disable-session");
  assert.equal(enabled.length, 1);
  assert.match(enabled[0], /jdis0001/);

  const filter = fixture();
  process.env.CAVE_TOOLS_JOB_NOTIFY_MODE = "failures";
  for (const job of [
    { jobId: "jfilt001", code: 0 },
    { jobId: "jfilt002", code: 3 },
  ]) {
    assert.equal(
      await registerJob(
        "opencode",
        "filter-session",
        "cave__bash_start",
        startOutput(job.jobId, filter.logPath(job.jobId)),
      ),
      true,
    );
    filter.writeResult(job.jobId, { exitCode: job.code });
  }
  const onlyFailures = await drainJobs("opencode", "filter-session");
  assert.equal(onlyFailures.length, 1);
  assert.match(onlyFailures[0], /jfilt002/);
  assert.match(onlyFailures[0], /3/);
  delete process.env.CAVE_TOOLS_JOB_NOTIFY_MODE;
  assert.deepEqual(await drainJobs("opencode", "filter-session"), []);
});

test("concurrent in-process drains dedup completed jobs atomically", async () => {
  const f = fixture();
  const session = "race-session";
  const jobIds = ["jrace001", "jrace002", "jrace003"];
  for (const jobId of jobIds) {
    assert.equal(
      await registerJob(
        "opencode",
        session,
        "cave__bash_start",
        startOutput(jobId, f.logPath(jobId)),
      ),
      true,
    );
    f.writeResult(jobId, { exitCode: 0 });
  }
  const batches = await Promise.all(
    Array.from({ length: 12 }, () => drainJobs("opencode", session, { waitMs: 0 })),
  );
  const summaries = batches.flat();
  assert.equal(summaries.length, jobIds.length);
  const seen = new Set(summaries.map((line) => /^cave job (j[a-z0-9]+) /.exec(line)[1]));
  assert.deepEqual([...seen].sort(), jobIds);
  assert.deepEqual(await drainJobs("opencode", session), []);
});

test("restart persistence and cross-process concurrent drain dedup", async () => {
  const f = fixture();
  const session = "restart-session";
  const jobId = "jrestart1";
  const text = startText(jobId, f.logPath(jobId));
  const registerScript = `
    import { registerJob } from ${JSON.stringify(MODULE_URL)};
    const ok = await registerJob("codex", ${JSON.stringify(session)}, "cave__bash_start", { content: [{ type: "text", text: ${JSON.stringify(text)} }] });
    process.stdout.write(JSON.stringify({ ok }));
  `;
  const registered = await runChild(registerScript, {
    CAVE_TOOLS_DATA_DIR: f.dataDir,
    CAVE_TOOLS_JOB_NOTIFY: "",
    CAVE_TOOLS_JOB_NOTIFY_MODE: "",
  });
  assert.equal(registered.code, 0, registered.stderr);
  assert.equal(JSON.parse(registered.stdout).ok, true);
  f.writeResult(jobId, { exitCode: 0 });
  const summaries = await drainJobs("codex", session);
  assert.equal(summaries.length, 1);
  assert.match(summaries[0], /jrestart1/);

  const raceSession = "child-race";
  for (const id of ["jchild01", "jchild02"]) {
    assert.equal(
      await registerJob(
        "opencode",
        raceSession,
        "cave__bash_start",
        startOutput(id, f.logPath(id)),
      ),
      true,
    );
    f.writeResult(id, { exitCode: 2 });
  }
  const drainScript = `
    import { drainJobs } from ${JSON.stringify(MODULE_URL)};
    const out = await drainJobs("opencode", ${JSON.stringify(raceSession)}, { waitMs: 500 });
    process.stdout.write(JSON.stringify(out));
  `;
  const children = await Promise.all(
    Array.from({ length: 4 }, () =>
      runChild(drainScript, {
        CAVE_TOOLS_DATA_DIR: f.dataDir,
        CAVE_TOOLS_JOB_NOTIFY: "",
        CAVE_TOOLS_JOB_NOTIFY_MODE: "",
      }),
    ),
  );
  const combined = [];
  for (const child of children) {
    assert.equal(child.code, 0, child.stderr);
    combined.push(...JSON.parse(child.stdout));
  }
  assert.equal(combined.length, 2);
  const seen = new Set(combined.map((line) => /^cave job (j[a-z0-9]+) /.exec(line)[1]));
  assert.deepEqual([...seen].sort(), ["jchild01", "jchild02"]);
  assert.deepEqual(await drainJobs("opencode", raceSession), []);
});

test("bounded wait times out and wakes promptly on fs.watch or fallback", async () => {
  const f = fixture();
  const session = "wait-session";
  const jobId = "jwait001";
  assert.equal(
    await registerJob(
      "opencode",
      session,
      "cave__bash_start",
      startOutput(jobId, f.logPath(jobId)),
    ),
    true,
  );
  const start = Date.now();
  assert.deepEqual(await drainJobs("opencode", session, { waitMs: 120 }), []);
  const elapsed = Date.now() - start;
  assert.ok(elapsed >= 70, `timeout returned too early: ${elapsed}ms`);
  assert.ok(elapsed < 1500, `timeout was not bounded: ${elapsed}ms`);

  const trigger = new Promise((done) => setTimeout(done, 40));
  await trigger;
  f.writeResult(jobId, { exitCode: 0 });
  const wakeStart = Date.now();
  const woke = await drainJobs("opencode", session, { waitMs: 1000 });
  const wakeElapsed = Date.now() - wakeStart;
  assert.equal(woke.length, 1);
  assert.match(woke[0], /jwait001/);
  assert.ok(wakeElapsed < 900, `wait did not wake promptly: ${wakeElapsed}ms`);

  const f2 = fixture();
  assert.equal(
    await registerJob(
      "opencode",
      "wait-session",
      "cave__bash_start",
      startOutput("jwait002", f2.logPath("jwait002")),
    ),
    true,
  );
  const invalidStart = Date.now();
  assert.deepEqual(await drainJobs("opencode", "wait-session", { waitMs: NaN }), []);
  assert.deepEqual(await drainJobs("opencode", "wait-session", { waitMs: -5 }), []);
  assert.ok(Date.now() - invalidStart < 200);
  await new Promise((done) => setTimeout(done, 25));
  f2.writeResult("jwait002", { exitCode: 0 });
  assert.equal((await drainJobs("opencode", "wait-session")).length, 1);
});

test("stale pending records and stale locks are cleaned up", async () => {
  const f = fixture();
  const session = "stale-session";
  const jobId = "jstale01";
  assert.equal(
    await registerJob(
      "opencode",
      session,
      "cave__bash_start",
      startOutput(jobId, f.logPath(jobId)),
    ),
    true,
  );
  f.writeResult(jobId, { exitCode: 0 });
  const old = new Date(Date.now() - STALE_MS - 5000);
  for (const name of pendingFiles(f.pendingDir)) {
    const path = join(f.pendingDir, name);
    utimesSync(path, old, old);
  }
  assert.deepEqual(await drainJobs("opencode", session), []);
  assert.equal(
    pendingFiles(f.pendingDir).filter((name) => name.endsWith(".json")).length,
    0,
  );

  const job2 = "jstale02";
  assert.equal(
    await registerJob(
      "opencode",
      session,
      "cave__bash_start",
      startOutput(job2, f.logPath(job2)),
    ),
    true,
  );
  const recordName = pendingFiles(f.pendingDir).find((name) => name.endsWith(".json"));
  const lockPath = join(f.pendingDir, `${recordName}.lock`);
  writeFileSync(lockPath, JSON.stringify({ pid: 999999999, at: 0 }), { mode: 0o600 });
  const oldLock = new Date(Date.now() - 60 * 1000);
  utimesSync(lockPath, oldLock, oldLock);
  f.writeResult(job2, { exitCode: 0 });
  const cleaned = await drainJobs("opencode", session);
  assert.equal(cleaned.length, 1);
  assert.match(cleaned[0], /jstale02/);

  const otherSession = "other-stale";
  assert.equal(
    await registerJob(
      "opencode",
      otherSession,
      "cave__bash_start",
      startOutput("jother01", f.logPath("jother01")),
    ),
    true,
  );
  const otherRecord = pendingFiles(f.pendingDir).find((name) => name.endsWith(".json"));
  assert.ok(otherRecord);
  const veryOld = new Date(Date.now() - STALE_MS - 5000);
  utimesSync(join(f.pendingDir, otherRecord), veryOld, veryOld);
  assert.equal(
    await registerJob(
      "opencode",
      "fresh-session",
      "cave__bash_start",
      startOutput("jfresh01", f.logPath("jfresh01")),
    ),
    true,
  );
  assert.equal(existsSync(join(f.pendingDir, otherRecord)), false);
});

test("all data-dir paths are trusted from CAVE_TOOLS_DATA_DIR with trim", async () => {
  const f = fixture();
  const jobId = "jtrim001";
  const logPath = f.writeLog(jobId, "x");
  process.env.CAVE_TOOLS_DATA_DIR = `  ${f.dataDir}  `;
  assert.equal(
    await registerJob(
      "opencode",
      "trim-session",
      "cave__bash_start",
      startOutput(jobId, logPath),
    ),
    true,
  );
  assert.equal(
    await registerJob(
      "opencode",
      "trim-session",
      "cave__bash_start",
      startOutput("jtrim002", join(f.dataDir, "outside", "jtrim002.log")),
    ),
    false,
  );
  assert.equal(existsSync(join(f.pendingDir, `${jobId}.log`)), false);
  f.writeResult(jobId, { exitCode: 0 });
  const summaries = await drainJobs("opencode", "trim-session");
  assert.equal(summaries.length, 1);
  assert.match(summaries[0], /jtrim001/);
});

test("context drains with no pending record stay fast and never lock", async () => {
  const f = fixture();
  const missingStart = Date.now();
  assert.deepEqual(await drainJobs("opencode", "no-record-session"), []);
  assert.ok(Date.now() - missingStart < 100);
  assert.equal(existsSync(f.pendingDir), false);

  mkdirSync(f.pendingDir, { recursive: true, mode: 0o700 });
  const session = "locked-no-record";
  const lockPath = join(f.pendingDir, `${recordName("opencode", session)}.lock`);
  writeFileSync(lockPath, JSON.stringify({ pid: process.pid, at: Date.now() }), {
    mode: 0o600,
  });
  const lockedStart = Date.now();
  assert.deepEqual(await drainJobs("opencode", session, { waitMs: 0 }), []);
  assert.ok(Date.now() - lockedStart < 150);
  assert.equal(existsSync(lockPath), true);
  rmSync(lockPath, { force: true });

  const jobId = "jlocked1";
  const logPath = f.writeLog(jobId, "x");
  assert.equal(
    await registerJob("opencode", "locked-record", "cave__bash_start", startOutput(jobId, logPath)),
    true,
  );
  f.writeResult(jobId, { exitCode: 0 });
  const recordPath = join(f.pendingDir, recordName("opencode", "locked-record"));
  const heldLock = `${recordPath}.lock`;
  writeFileSync(heldLock, JSON.stringify({ pid: process.pid, at: Date.now() }), {
    mode: 0o600,
  });
  const heldStart = Date.now();
  assert.deepEqual(await drainJobs("opencode", "locked-record", { waitMs: 0 }), []);
  assert.ok(Date.now() - heldStart < 150);
  assert.equal(existsSync(heldLock), true);
  assert.equal(existsSync(recordPath), true);
  rmSync(heldLock, { force: true });
  const summaries = await drainJobs("opencode", "locked-record", { waitMs: 0 });
  assert.equal(summaries.length, 1);
  assert.match(summaries[0], /jlocked1/);
});

test("lock retries use their own bounded delay", async () => {
  const f = fixture();
  mkdirSync(f.pendingDir, { recursive: true, mode: 0o700 });
  const lockPath = join(
    f.pendingDir,
    `${recordName("opencode", "retry-session")}.lock`,
  );
  writeFileSync(lockPath, JSON.stringify({ pid: process.pid, at: Date.now() }), {
    mode: 0o600,
  });
  const timer = setTimeout(() => {
    try {
      rmSync(lockPath, { force: true });
    } catch {
      // Best effort in fixture.
    }
  }, 35);
  const start = Date.now();
  const ok = await registerJob(
    "opencode",
    "retry-session",
    "cave__bash_start",
    startOutput("jretry01", f.logPath("jretry01")),
  );
  clearTimeout(timer);
  const elapsed = Date.now() - start;
  assert.equal(ok, true);
  assert.ok(elapsed >= 20, `lock did not retry: ${elapsed}ms`);
  assert.ok(elapsed < 1000, `lock retry was not bounded: ${elapsed}ms`);
});

test("stale cleanup runs only on registration and only for owned hashed names", async () => {
  const f = fixture();
  mkdirSync(f.pendingDir, { recursive: true, mode: 0o700 });
  const old = new Date(Date.now() - STALE_MS - 5000);
  const oldLock = new Date(Date.now() - 60 * 1000);
  const staleRecord = join(f.pendingDir, `${"0".repeat(64)}.json`);
  writeFileSync(staleRecord, "{}", { mode: 0o600 });
  utimesSync(staleRecord, old, old);
  const staleLock = join(f.pendingDir, `${"1".repeat(64)}.json.lock`);
  writeFileSync(staleLock, "{}", { mode: 0o600 });
  utimesSync(staleLock, oldLock, oldLock);
  const staleTemp = join(
    f.pendingDir,
    `.${"2".repeat(64)}.json.123.abcdef12.tmp`,
  );
  writeFileSync(staleTemp, "x", { mode: 0o600 });
  utimesSync(staleTemp, old, old);

  const foreignPaths = [
    join(f.pendingDir, "user-notes.json"),
    join(f.pendingDir, "notes.lock"),
    join(f.pendingDir, "scratch.tmp"),
    join(f.pendingDir, `${"a".repeat(63)}.json`),
    join(f.pendingDir, `${"b".repeat(65)}.json`),
  ];
  for (const path of foreignPaths) {
    writeFileSync(path, "keep", { mode: 0o600 });
    utimesSync(path, old, old);
  }
  const otherRecordPath = join(f.pendingDir, recordName("opencode", "other-stale"));
  writeFileSync(
    otherRecordPath,
    JSON.stringify({ version: 1, pending: [{ jobId: "jother02", registeredAt: 1 }] }),
    { mode: 0o600 },
  );
  utimesSync(otherRecordPath, old, old);

  const drainStart = Date.now();
  assert.deepEqual(await drainJobs("opencode", "fresh-no-record"), []);
  assert.ok(Date.now() - drainStart < 150);
  assert.equal(existsSync(staleRecord), true);
  assert.equal(existsSync(staleLock), true);
  assert.equal(existsSync(staleTemp), true);
  assert.equal(existsSync(otherRecordPath), true);
  for (const path of foreignPaths) assert.equal(existsSync(path), true);

  assert.equal(
    await registerJob(
      "opencode",
      "fresh-register",
      "cave__bash_start",
      startOutput("jfresh02", f.logPath("jfresh02")),
    ),
    true,
  );
  assert.equal(existsSync(staleRecord), false);
  assert.equal(existsSync(staleLock), false);
  assert.equal(existsSync(staleTemp), false);
  assert.equal(existsSync(otherRecordPath), false);
  for (const path of foreignPaths) {
    assert.equal(existsSync(path), true, `foreign file removed: ${path}`);
  }
});

function assertMetricShape(record, expectedKeys) {
  assert.deepEqual(Object.keys(record), expectedKeys);
  assert.equal(typeof record.ts, "number");
  assert.ok(Number.isFinite(record.ts) && record.ts > 0);
  assert.equal(typeof record.version, "string");
  assert.ok(["codex", "opencode", "cursor", "claude", "unknown"].includes(record.host));
  assert.equal(record.runtime, "hook");
  assert.ok(["call", "register", "drain", "notify"].includes(record.event));
  assert.equal(typeof record.ok, "boolean");
  assert.ok(
    typeof record.ms === "number" && Number.isFinite(record.ms) && record.ms >= 0,
  );
}

test("metrics register drain and notify use shared schema without leaking content", async () => {
  const f = fixture();
  const session = "SECRET_METRICS_SESSION";
  const jobId = "jmetrics1";
  const endedAt = Date.now() - 1500;
  assert.equal(
    await registerJob(
      "opencode",
      session,
      "cave__bash_start",
      startOutput(jobId, f.writeLog(jobId, "SECRET_METRICS_LOG"), "SECRET_METRICS_CMD"),
    ),
    true,
  );
  f.writeResult(jobId, { exitCode: 0, endedAt });
  const summaries = await drainJobs("opencode", session);
  assert.equal(summaries.length, 1);
  assert.deepEqual(await drainJobs("opencode", session), []);

  const records = f.readMetrics();
  assert.deepEqual(
    records.map((record) => record.event),
    ["register", "notify", "drain", "drain"],
  );
  const [register, notify, drain, emptyDrain] = records;
  const trueVersion = JSON.parse(readFileSync(join(ROOT, "package.json"), "utf8")).version;
  for (const record of records) {
    assert.equal(record.version, trueVersion);
    assert.equal(record.host, "opencode");
    assert.equal(record.ok, true);
  }
  assertMetricShape(register, ["ts", "version", "host", "runtime", "event", "ok", "ms", "tool"]);
  assert.equal(register.tool, "cave__bash_start");
  assertMetricShape(notify, ["ts", "version", "host", "runtime", "event", "ok", "ms", "lagMs"]);
  assert.ok(notify.lagMs >= 1500, `lagMs too small: ${notify.lagMs}`);
  assert.ok(notify.lagMs < 15000, `lagMs implausible: ${notify.lagMs}`);
  assertMetricShape(drain, ["ts", "version", "host", "runtime", "event", "ok", "ms"]);
  assertMetricShape(emptyDrain, ["ts", "version", "host", "runtime", "event", "ok", "ms"]);

  const text = f.readMetricsText();
  for (const secret of [
    "SECRET_METRICS_SESSION",
    "SECRET_METRICS_CMD",
    "SECRET_METRICS_LOG",
    jobId,
    f.dataDir,
    f.metricsDir,
  ]) {
    assert.equal(text.includes(secret), false, `metrics leaked: ${secret}`);
  }
  if (process.platform !== "win32") {
    assert.equal(statSync(f.metricsDir).mode & 0o077, 0);
    for (const name of readdirSync(f.metricsDir)) {
      assert.equal(statSync(join(f.metricsDir, name)).mode & 0o077, 0);
    }
  }
});

test("metrics drain records empty and error outcomes and register records failures", async () => {
  const f = fixture();

  assert.deepEqual(await drainJobs("opencode", "never-registered"), []);
  let records = f.readMetrics();
  assert.equal(records.length, 1);
  assertMetricShape(records[0], ["ts", "version", "host", "runtime", "event", "ok", "ms"]);
  assert.equal(records[0].event, "drain");
  assert.equal(records[0].ok, true);

  assert.deepEqual(await drainJobs("bogus-host", "s"), []);
  assert.deepEqual(await drainJobs("opencode", ""), []);
  records = f.readMetrics();
  assert.equal(records[1].host, "unknown");
  assert.equal(records[1].ok, false);
  assert.equal(records[2].host, "opencode");
  assert.equal(records[2].ok, false);

  const goodJob = "jmetbad1";
  const goodLog = f.writeLog(goodJob, "x");
  assert.equal(
    await registerJob("opencode", "s", "cave__bash_start", mcpOutput("garbage")),
    false,
  );
  assert.equal(
    await registerJob(
      "opencode",
      "s",
      "cave__bash_start_extra",
      startOutput(goodJob, goodLog),
    ),
    false,
  );
  assert.equal(
    await registerJob("claude", "s", "cave__bash_start", startOutput(goodJob, goodLog)),
    false,
  );
  records = f.readMetrics();
  // The cave__bash_start_extra lookalike is a non-start call: no register metric.
  const failures = records.slice(3);
  assert.equal(failures.length, 2);
  assertMetricShape(failures[0], ["ts", "version", "host", "runtime", "event", "ok", "ms", "tool"]);
  assert.equal(failures[0].event, "register");
  assert.equal(failures[0].ok, false);
  assert.equal(failures[0].tool, "cave__bash_start");
  assertMetricShape(failures[1], ["ts", "version", "host", "runtime", "event", "ok", "ms", "tool"]);
  assert.equal(failures[1].host, "claude");
  assert.equal(failures[1].ok, false);

  const beforeDisabled = f.readMetrics().length;
  process.env.CAVE_TOOLS_JOB_NOTIFY = "off";
  assert.equal(
    await registerJob(
      "opencode",
      "s",
      "cave__bash_start",
      startOutput(goodJob, goodLog),
    ),
    false,
  );
  delete process.env.CAVE_TOOLS_JOB_NOTIFY;
  assert.equal(f.readMetrics().length, beforeDisabled);

  const aliasJob = "jmetalias";
  assert.equal(
    await registerJob(
      "codex",
      "alias-session",
      "cave-tools_cave__bash_start",
      startOutput(aliasJob, f.writeLog(aliasJob, "x")),
    ),
    true,
  );
  records = f.readMetrics();
  assert.equal(records.at(-1).tool, "cave__bash_start");
  assert.equal(records.at(-1).host, "codex");

  const corruptJob = "jmetcorr1";
  assert.equal(
    await registerJob(
      "opencode",
      "corrupt-session",
      "cave__bash_start",
      startOutput(corruptJob, f.writeLog(corruptJob, "x")),
    ),
    true,
  );
  const recordFile = pendingFiles(f.pendingDir).find((name) => name.endsWith(".json"));
  writeFileSync(join(f.pendingDir, recordFile), "{broken", { mode: 0o600 });
  const beforeCorrupt = f.readMetrics().length;
  assert.deepEqual(await drainJobs("opencode", "corrupt-session"), []);
  records = f.readMetrics();
  assert.equal(records.length, beforeCorrupt + 1);
  assert.equal(records.at(-1).event, "drain");
  assert.equal(records.at(-1).ok, false);

  const poisonJob = "jmetpois1";
  assert.equal(
    await registerJob(
      "opencode",
      "poison-session",
      "cave__bash_start",
      startOutput(poisonJob, f.writeLog(poisonJob, "x")),
    ),
    true,
  );
  writeFileSync(f.resultPath(poisonJob), "{not json", { mode: 0o600 });
  const beforePoison = f.readMetrics().length;
  assert.deepEqual(await drainJobs("opencode", "poison-session"), []);
  records = f.readMetrics();
  assert.equal(records.length, beforePoison + 1);
  assert.equal(records.at(-1).event, "drain");
  assert.equal(records.at(-1).ok, false);
  assert.equal(records.filter((record) => record.event === "notify").length, 0);
});

test("metrics off disables recording and notify lag omitted when completion unknown", async () => {
  const f = fixture();
  process.env.CAVE_TOOLS_METRICS = " OFF ";
  const jobId = "jmetoff1";
  assert.equal(
    await registerJob(
      "opencode",
      "off-session",
      "cave__bash_start",
      startOutput(jobId, f.writeLog(jobId, "x")),
    ),
    true,
  );
  f.writeResult(jobId, { exitCode: 0, endedAt: Date.now() - 10 });
  assert.equal((await drainJobs("opencode", "off-session")).length, 1);
  assert.equal(existsSync(f.metricsDir), false);

  delete process.env.CAVE_TOOLS_METRICS;
  const futureJob = "jmetlag1";
  assert.equal(
    await registerJob(
      "opencode",
      "lag-session",
      "cave__bash_start",
      startOutput(futureJob, f.writeLog(futureJob, "x")),
    ),
    true,
  );
  f.writeResult(futureJob, { exitCode: 0, endedAt: Date.now() + 60000 });
  assert.equal((await drainJobs("opencode", "lag-session")).length, 1);
  const notify = f.readMetrics().find((record) => record.event === "notify");
  assert.ok(notify);
  assertMetricShape(notify, ["ts", "version", "host", "runtime", "event", "ok", "ms"]);
  assert.equal("lagMs" in notify, false);
});

test("metrics notify only when a summary is produced in failures-only mode", async () => {
  const f = fixture();
  process.env.CAVE_TOOLS_JOB_NOTIFY_MODE = "failures";
  assert.equal(
    await registerJob(
      "opencode",
      "filter-metrics",
      "cave__bash_start",
      startOutput("jmetok01", f.writeLog("jmetok01", "x")),
    ),
    true,
  );
  assert.equal(
    await registerJob(
      "opencode",
      "filter-metrics",
      "cave__bash_start",
      startOutput("jmetfail", f.writeLog("jmetfail", "x")),
    ),
    true,
  );
  f.writeResult("jmetok01", { exitCode: 0, endedAt: Date.now() - 5 });
  f.writeResult("jmetfail", { exitCode: 2, endedAt: Date.now() - 5 });
  const summaries = await drainJobs("opencode", "filter-metrics");
  assert.equal(summaries.length, 1);
  const records = f.readMetrics();
  assert.equal(records.filter((record) => record.event === "notify").length, 1);
  assert.equal(records.at(-1).event, "drain");
  assert.equal(records.at(-1).ok, true);
  delete process.env.CAVE_TOOLS_JOB_NOTIFY_MODE;
});

test("metrics cleanup on first creation removes only old dated logs and refuses symlinked daily file", async () => {
  const f = fixture();
  mkdirSync(f.metricsDir, { recursive: true, mode: 0o700 });
  const today = new Date();
  const dateDaysAgo = (days) =>
    new Date(
      Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), today.getUTCDate() - days),
    )
      .toISOString()
      .slice(0, 10);
  const metricLine = (date) =>
    `${JSON.stringify({
      ts: Date.parse(`${date}T00:00:00.000Z`) + 1000,
      version: "0.7.0",
      host: "opencode",
      runtime: "hook",
      event: "drain",
      ok: true,
      ms: 0,
    })}\n`;
  const old31 = join(f.metricsDir, `${dateDaysAgo(31)}.jsonl`);
  const exact30 = join(f.metricsDir, `${dateDaysAgo(30)}.jsonl`);
  const recent29 = join(f.metricsDir, `${dateDaysAgo(29)}.jsonl`);
  const invalidDate = join(f.metricsDir, "2026-99-99.jsonl");
  const unrelated = join(f.metricsDir, "notes.txt");
  const arbitraryJunk = join(f.metricsDir, `${dateDaysAgo(35)}.jsonl`);
  const arbitraryMismatched = join(f.metricsDir, `${dateDaysAgo(36)}.jsonl`);
  for (const [path, date] of [
    [old31, dateDaysAgo(31)],
    [exact30, dateDaysAgo(30)],
    [recent29, dateDaysAgo(29)],
  ]) {
    writeFileSync(path, metricLine(date), { mode: 0o600 });
  }
  writeFileSync(invalidDate, "keep\n", { mode: 0o600 });
  writeFileSync(unrelated, "keep\n", { mode: 0o600 });
  writeFileSync(arbitraryJunk, "user-data\n", { mode: 0o600 });
  writeFileSync(arbitraryMismatched, metricLine(dateDaysAgo(0)), { mode: 0o600 });
  let symlinkedOld = null;
  let symlinkTarget = null;
  if (process.platform !== "win32") {
    symlinkTarget = join(f.base, "outside-old.jsonl");
    writeFileSync(symlinkTarget, "target-content\n", { mode: 0o600 });
    symlinkedOld = join(f.metricsDir, `${dateDaysAgo(40)}.jsonl`);
    symlinkSync(symlinkTarget, symlinkedOld);
  }

  assert.equal(
    await registerJob(
      "opencode",
      "retention-session",
      "cave__bash_start",
      startOutput("jmetret1", f.writeLog("jmetret1", "x")),
    ),
    true,
  );
  assert.equal(existsSync(old31), false);
  assert.equal(existsSync(exact30), true);
  assert.equal(existsSync(recent29), true);
  assert.equal(existsSync(invalidDate), true);
  assert.equal(existsSync(unrelated), true);
  assert.equal(existsSync(arbitraryJunk), true);
  assert.equal(existsSync(arbitraryMismatched), true);
  if (symlinkedOld) {
    assert.equal(lstatSync(symlinkedOld).isSymbolicLink(), true);
    assert.equal(readFileSync(symlinkTarget, "utf8"), "target-content\n");
  }

  const old32 = join(f.metricsDir, `${dateDaysAgo(32)}.jsonl`);
  writeFileSync(old32, metricLine(dateDaysAgo(32)), { mode: 0o600 });
  assert.equal(
    await registerJob(
      "opencode",
      "retention-session",
      "cave__bash_start",
      startOutput("jmetret2", f.writeLog("jmetret2", "x")),
    ),
    true,
  );
  assert.equal(existsSync(old32), true, "cleanup must run only on first creation");

  if (process.platform !== "win32") {
    const f2 = fixture();
    mkdirSync(f2.metricsDir, { recursive: true, mode: 0o700 });
    const target = join(f2.base, "daily-target.jsonl");
    writeFileSync(target, "ORIGINAL\n", { mode: 0o600 });
    const dailyLink = f2.metricsFile();
    symlinkSync(target, dailyLink);
    assert.equal(
      await registerJob(
        "opencode",
        "symlink-session",
        "cave__bash_start",
        startOutput("jmetsym1", f2.writeLog("jmetsym1", "x")),
      ),
      true,
    );
    assert.equal(readFileSync(target, "utf8"), "ORIGINAL\n");
    assert.equal(lstatSync(dailyLink).isSymbolicLink(), true);
  }
});

test("metrics dir override is never chmodded or followed and default follows data dir", async () => {
  const f = fixture();
  mkdirSync(f.metricsDir, { recursive: true, mode: 0o755 });
  if (process.platform !== "win32") chmodSync(f.metricsDir, 0o755);
  assert.equal(
    await registerJob(
      "opencode",
      "dir-session",
      "cave__bash_start",
      startOutput("jmetdir1", f.writeLog("jmetdir1", "x")),
    ),
    true,
  );
  assert.ok(f.readMetrics().length >= 1);
  if (process.platform !== "win32") {
    assert.equal(statSync(f.metricsDir).mode & 0o777, 0o755);
  }

  if (process.platform !== "win32") {
    const f2 = fixture();
    const realDir = join(f2.base, "real-metrics");
    mkdirSync(realDir, { recursive: true, mode: 0o700 });
    const linkDir = join(f2.base, "metrics-link");
    symlinkSync(realDir, linkDir);
    process.env.CAVE_TOOLS_METRICS_DIR = linkDir;
    assert.equal(
      await registerJob(
        "opencode",
        "link-session",
        "cave__bash_start",
        startOutput("jmetdir2", f2.writeLog("jmetdir2", "x")),
      ),
      true,
    );
    assert.deepEqual(readdirSync(realDir), []);
    assert.equal(lstatSync(linkDir).isSymbolicLink(), true);
    process.env.CAVE_TOOLS_METRICS_DIR = f2.metricsDir;
  }

  const f3 = fixture();
  delete process.env.CAVE_TOOLS_METRICS_DIR;
  assert.equal(
    await registerJob(
      "opencode",
      "default-session",
      "cave__bash_start",
      startOutput("jmetdir3", f3.writeLog("jmetdir3", "x")),
    ),
    true,
  );
  f3.writeResult("jmetdir3", { exitCode: 0, endedAt: Date.now() - 1 });
  assert.equal((await drainJobs("opencode", "default-session")).length, 1);
  const defaultMetricsDir = join(f3.dataDir, "metrics");
  assert.equal(existsSync(f3.metricsDir), false);
  const defaultFiles = readdirSync(defaultMetricsDir);
  assert.equal(defaultFiles.length, 1);
  assert.match(defaultFiles[0], /^\d{4}-\d{2}-\d{2}\.jsonl$/);
  const defaultRecords = readFileSync(join(defaultMetricsDir, defaultFiles[0]), "utf8")
    .split("\n")
    .filter(Boolean)
    .map((line) => JSON.parse(line));
  assert.deepEqual(
    defaultRecords.map((record) => record.event),
    ["register", "notify", "drain"],
  );
  process.env.CAVE_TOOLS_METRICS_DIR = f3.metricsDir;
});

let passed = 0;
let failed = 0;
try {
  for (const entry of tests) {
    try {
      await entry.fn();
      passed += 1;
      console.log(`PASS ${entry.name}`);
    } catch (error) {
      failed += 1;
      console.error(`FAIL ${entry.name}`);
      console.error(error && error.stack ? error.stack : String(error));
    }
  }
} finally {
  delete process.env.CAVE_TOOLS_JOB_NOTIFY;
  delete process.env.CAVE_TOOLS_JOB_NOTIFY_MODE;
  delete process.env.CAVE_TOOLS_JOB_NOTIFY_OUTPUT;
  if (originalEnv.dataDir === undefined) delete process.env.CAVE_TOOLS_DATA_DIR;
  else process.env.CAVE_TOOLS_DATA_DIR = originalEnv.dataDir;
  if (originalEnv.notify === undefined) delete process.env.CAVE_TOOLS_JOB_NOTIFY;
  else process.env.CAVE_TOOLS_JOB_NOTIFY = originalEnv.notify;
  if (originalEnv.mode === undefined) delete process.env.CAVE_TOOLS_JOB_NOTIFY_MODE;
  else process.env.CAVE_TOOLS_JOB_NOTIFY_MODE = originalEnv.mode;
  if (originalEnv.output === undefined) delete process.env.CAVE_TOOLS_JOB_NOTIFY_OUTPUT;
  else process.env.CAVE_TOOLS_JOB_NOTIFY_OUTPUT = originalEnv.output;
  if (originalEnv.metrics === undefined) delete process.env.CAVE_TOOLS_METRICS;
  else process.env.CAVE_TOOLS_METRICS = originalEnv.metrics;
  if (originalEnv.metricsDir === undefined) delete process.env.CAVE_TOOLS_METRICS_DIR;
  else process.env.CAVE_TOOLS_METRICS_DIR = originalEnv.metricsDir;
  try {
    rmSync(ROOT_TMP, { recursive: true, force: true });
  } catch (error) {
    failed += 1;
    console.error(`cleanup failed: ${error && error.message ? error.message : error}`);
  }
}

console.log(`${passed} passed, ${failed} failed`);
if (failed > 0) process.exit(1);
