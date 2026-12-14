#!/usr/bin/env node
// Focused regression suite for src/plugins/opencode/job-notify.mjs.
// Uses only temporary fixtures; never reads or writes a live cache.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  utimesSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const MODULE_PATH = resolve(ROOT, "src/plugins/opencode/job-notify.mjs");
const MODULE_URL = pathToFileURL(MODULE_PATH).href;
const { registerJob, drainJobs } = await import(MODULE_URL);

const STALE_MS = 24 * 60 * 60 * 1000;
const originalEnv = {
  dataDir: process.env.CAVE_TOOLS_DATA_DIR,
  notify: process.env.CAVE_TOOLS_JOB_NOTIFY,
  mode: process.env.CAVE_TOOLS_JOB_NOTIFY_MODE,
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
  mkdirSync(jobsDir, { recursive: true, mode: 0o700 });
  delete process.env.CAVE_TOOLS_JOB_NOTIFY;
  delete process.env.CAVE_TOOLS_JOB_NOTIFY_MODE;
  process.env.CAVE_TOOLS_DATA_DIR = dataDir;
  return {
    base,
    dataDir,
    jobsDir,
    pendingDir,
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

test("success, failure, and signal summaries are compact and never leak logs or commands", async () => {
  const f = fixture();
  const session = "summary-session";
  const specs = [
    { jobId: "jok00001", exitCode: 0, signal: null, secret: "SECRET_OK_CMD" },
    { jobId: "jfail001", exitCode: 7, signal: null, secret: "SECRET_FAIL_CMD" },
    { jobId: "jsig0001", exitCode: null, signal: "SIGTERM", secret: "SECRET_SIG_CMD" },
  ];
  for (const spec of specs) {
    const logPath = f.writeLog(spec.jobId, `SECRET_LOG_${spec.jobId}`);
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
  if (originalEnv.dataDir === undefined) delete process.env.CAVE_TOOLS_DATA_DIR;
  else process.env.CAVE_TOOLS_DATA_DIR = originalEnv.dataDir;
  if (originalEnv.notify === undefined) delete process.env.CAVE_TOOLS_JOB_NOTIFY;
  else process.env.CAVE_TOOLS_JOB_NOTIFY = originalEnv.notify;
  if (originalEnv.mode === undefined) delete process.env.CAVE_TOOLS_JOB_NOTIFY_MODE;
  else process.env.CAVE_TOOLS_JOB_NOTIFY_MODE = originalEnv.mode;
  try {
    rmSync(ROOT_TMP, { recursive: true, force: true });
  } catch (error) {
    failed += 1;
    console.error(`cleanup failed: ${error && error.message ? error.message : error}`);
  }
}

console.log(`${passed} passed, ${failed} failed`);
if (failed > 0) process.exit(1);
