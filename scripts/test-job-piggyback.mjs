#!/usr/bin/env node
// Tests MCP-server piggyback job notifications and bash_status progress
// keepalive (src/job-piggyback.ts, src/runtime/progress.ts, src/tools/*).
// Imports/runs the built dist server; run `pnpm build` first.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const CLI = join(ROOT, "dist", "cli.js");

const BASH_START_DESCRIPTION =
  "Start a long command (builds, tests, installs) detached when parallelizing or surviving restarts and its final output should be compressed; returns a jobId and log path immediately. Use cave__bash (timeout<=600s) when waiting sequentially without parallel work, or native background shell for servers/watchers. Continue other work when notifications are enabled; otherwise poll cave__bash_status with jobId and wait<=300 (returns on exit). Stop with cave__bash_stop; never sleep-poll.";
const BASH_STATUS_DESCRIPTION =
  "Check a cave__bash_start job: state, exit code, duration, log output. Omit jobId to list session jobs; pass the jobId returned by cave__bash_start to inspect one. Use wait (max 300; returns on exit) only if blocked or notifications are unavailable; tail_lines=0 is status only; reuse cursor for new output; never sleep-poll.";

const sleep = (ms) => new Promise((resolveSleep) => setTimeout(resolveSleep, ms));

function fixtureRoot() {
  const preferred = process.platform === "linux" ? join("/tmp", "opencode") : tmpdir();
  try {
    mkdirSync(preferred, { recursive: true, mode: 0o700 });
    return mkdtempSync(join(preferred, "cave-job-piggyback-"));
  } catch {
    return mkdtempSync(join(tmpdir(), "cave-job-piggyback-"));
  }
}

function cleanEnv(extra = {}) {
  const env = { ...process.env };
  for (const key of Object.keys(env)) {
    if (
      key.startsWith("CAVE_TOOLS_") ||
      key.startsWith("CLAUDE_CODE_") ||
      key.startsWith("CODEX_") ||
      key.startsWith("CURSOR_") ||
      key === "OPENCODE" ||
      key.startsWith("OPENCODE_") ||
      key === "CLAUDECODE"
    ) {
      delete env[key];
    }
  }
  delete env.CAVE_TOOLS_IMPL;
  delete env.CAVE_TOOLS_GO_BIN;
  return { ...env, ...extra };
}

function startMCP(cwd, env) {
  const child = spawn(process.execPath, [CLI, "mcp"], {
    cwd,
    env,
    stdio: ["pipe", "pipe", "pipe"],
  });
  const pending = new Map();
  const notifications = [];
  let buffer = "";
  let stderr = "";
  let nextId = 0;
  child.stderr.on("data", (chunk) => {
    stderr += chunk;
  });
  child.stdout.on("data", (chunk) => {
    buffer += chunk;
    let newline;
    while ((newline = buffer.indexOf("\n")) !== -1) {
      const line = buffer.slice(0, newline);
      buffer = buffer.slice(newline + 1);
      if (!line.trim()) continue;
      const message = JSON.parse(line);
      if (message.id !== undefined) {
        const waiter = pending.get(message.id);
        if (waiter) {
          pending.delete(message.id);
          clearTimeout(waiter.timer);
          waiter.resolve(message);
        }
      } else {
        notifications.push(message);
      }
    }
  });
  child.once("exit", (code, signal) => {
    for (const waiter of pending.values()) {
      clearTimeout(waiter.timer);
      waiter.reject(new Error(`server exited (${code}/${signal}): ${stderr}`));
    }
    pending.clear();
  });
  const send = (message) => child.stdin.write(`${JSON.stringify(message)}\n`);
  const request = (method, params) =>
    new Promise((resolveResponse, rejectResponse) => {
      const id = ++nextId;
      const timer = setTimeout(() => {
        pending.delete(id);
        rejectResponse(new Error(`timeout: ${method} (${stderr})`));
      }, 20000);
      pending.set(id, { resolve: resolveResponse, reject: rejectResponse, timer });
      send({ jsonrpc: "2.0", id, method, params });
    });
  return { child, send, request, notifications, stderr: () => stderr };
}

async function handshake(client) {
  const response = await client.request("initialize", {
    protocolVersion: "2025-06-18",
    capabilities: {},
    clientInfo: { name: "antibug-test", version: "0" },
  });
  assert.ok(response.result, `initialize failed: ${JSON.stringify(response)}`);
  client.send({ jsonrpc: "2.0", method: "notifications/initialized" });
}

function closeMCP(client) {
  return new Promise((resolveClose) => {
    let settled = false;
    const finish = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolveClose();
    };
    const timer = setTimeout(() => {
      client.child.kill("SIGKILL");
      finish();
    }, 5000);
    timer.unref?.();
    client.child.once("exit", finish);
    if (client.child.exitCode !== null) {
      finish();
      return;
    }
    client.child.stdin.end();
  });
}

async function withMCP(extraEnv, fn) {
  const root = fixtureRoot();
  const dataDir = join(root, "data");
  const cwd = join(root, "work");
  mkdirSync(cwd, { recursive: true, mode: 0o700 });
  const note = join(cwd, "note.txt");
  writeFileSync(note, "read-ok\n");
  const env = cleanEnv({
    HOME: root,
    CAVE_TOOLS_DATA_DIR: dataDir,
    CLAUDE_CONFIG_DIR: join(root, "claude"),
    CAVE_TOOLS_METRICS_DIR: join(root, "metrics"),
    CAVE_TOOLS_DAEMON: "0",
    CAVE_TOOLS_PROFILE: "full",
    CAVE_TOOLS_METRICS: "off",
    CAVE_TOOLS_TASKS: "0",
    ...extraEnv,
  });
  const client = startMCP(cwd, env);
  try {
    await handshake(client);
    await fn({ client, root, dataDir, cwd, note, env });
  } finally {
    await closeMCP(client);
    rmSync(root, { recursive: true, force: true });
  }
}

function metaFor(session, host, extra = {}) {
  const meta = { sessionID: session, ...extra };
  if (host === "opencode") meta["ai.opencode/sessionID"] = session;
  if (host === "codex" || host === "cursor") {
    meta["io.modelcontextprotocol/clientInfo"] = { name: host, version: "1" };
  }
  return meta;
}

async function tool(client, name, args, meta) {
  const params = { name, arguments: args };
  if (meta) params._meta = meta;
  const response = await client.request("tools/call", params);
  assert.ok(response.result, `${name} had no result: ${JSON.stringify(response)}`);
  return response.result;
}

function textBlocks(result) {
  return result.content.filter((block) => block.type === "text").map((block) => block.text);
}

function startTestJob(client, meta, command) {
  return tool(
    client,
    "cave__bash_start",
    { command, description: "TS piggyback test" },
    meta,
  ).then((result) => {
    assert.notEqual(result.isError, true, `bash_start failed: ${JSON.stringify(result)}`);
    const text = textBlocks(result).join("\n");
    const jobMatch = /^jobId: (\S+)$/m.exec(text);
    const logMatch = /^logPath: (\S+)$/m.exec(text);
    assert.ok(jobMatch, `no jobId in start result: ${text}`);
    assert.ok(logMatch, `no logPath in start result: ${text}`);
    return { jobId: jobMatch[1], logPath: logMatch[1] };
  });
}

async function waitForResult(dataDir, jobId, timeoutMs = 8000) {
  const resultPath = join(dataDir, "jobs", `${jobId}.result.json`);
  const deadline = Date.now() + timeoutMs;
  while (!existsSync(resultPath)) {
    if (Date.now() > deadline) throw new Error(`job ${jobId} did not finish`);
    await sleep(10);
  }
}

async function readNote(client, meta, note) {
  const result = await tool(client, "cave__read", { file_path: note }, meta);
  assert.notEqual(result.isError, true, `read failed: ${JSON.stringify(result)}`);
  return result;
}

// 1. Tool metadata: wait schema + descriptions updated to 300.
async function testToolMetadata() {
  await withMCP({}, async ({ client }) => {
    const list = await client.request("tools/list", {});
    assert.ok(list.result, `tools/list failed: ${JSON.stringify(list)}`);
    const byName = new Map(list.result.tools.map((item) => [item.name, item]));
    assert.equal(byName.get("cave__bash_start").description, BASH_START_DESCRIPTION);
    assert.equal(byName.get("cave__bash_status").description, BASH_STATUS_DESCRIPTION);
    assert.equal(
      byName.get("cave__bash_status").inputSchema.properties.wait.description,
      "Seconds to block until exit (clamped to 0-300)",
    );
  });
  console.log("ok - tool metadata matches wait<=300");
}

// 2. Generic host gets a redacted, bounded summary block on the next call.
async function testGenericPiggybackAndRedaction() {
  await withMCP({}, async ({ client, dataDir, note }) => {
    const meta = metaFor("s-generic", "unknown");
    const secret = "token=0123456789abcdef0123456789abcdef";
    const command = `printf '${secret}\\nkept-tail\\n'; exit 7`;
    const { jobId, logPath } = await startTestJob(client, meta, command);
    await waitForResult(dataDir, jobId);

    const result = await readNote(client, meta, note);
    const texts = textBlocks(result);
    assert.equal(texts.length, 2, `content blocks: ${JSON.stringify(texts)}`);
    assert.equal(texts[0], "read-ok\n", "content[0] must stay untouched");
    const block = texts[1];
    assert.ok(block.startsWith("[cave-job completed]\n"), `block: ${block}`);
    assert.ok(block.includes(`cave job ${jobId} exited with exit code 7`), block);
    assert.ok(block.includes("kept-tail"), block);
    assert.ok(block.includes("REDACTED"), block);
    for (const forbidden of [
      secret,
      "printf",
      logPath,
      dataDir,
      "# cave-job",
      "# command:",
    ]) {
      assert.ok(!block.includes(forbidden), `block leaked ${JSON.stringify(forbidden)}: ${block}`);
    }

    const again = await readNote(client, meta, note);
    assert.equal(textBlocks(again).length, 1, "job must not be reported twice");
  });
  console.log("ok - generic host redacted piggyback summary");
}

// 3. Default auto skips hosts with dedicated hooks; explicit override forces it.
async function testHostAutoAndOverride() {
  await withMCP({}, async ({ client, dataDir, note }) => {
    for (const host of ["opencode", "codex", "cursor"]) {
      const meta = metaFor(`s-${host}`, host);
      const { jobId } = await startTestJob(client, meta, "printf done");
      await waitForResult(dataDir, jobId);
      const result = await readNote(client, meta, note);
      assert.equal(textBlocks(result).length, 1, `auto must skip ${host}`);
    }
  });
  await withMCP({ CAVE_TOOLS_JOB_PIGGYBACK: "1" }, async ({ client, dataDir, note }) => {
    const meta = metaFor("s-codex-forced", "codex");
    const { jobId } = await startTestJob(client, meta, "printf forced");
    await waitForResult(dataDir, jobId);
    const result = await readNote(client, meta, note);
    const texts = textBlocks(result);
    assert.equal(texts.length, 2, `CAVE_TOOLS_JOB_PIGGYBACK=1 must notify codex: ${JSON.stringify(texts)}`);
    assert.ok(texts[1].includes(`cave job ${jobId} exited with exit code 0`), texts[1]);
  });
  console.log("ok - host auto exclusions + piggyback override");
}

// 4. Disable switches suppress notifications.
async function testDisabledSwitches() {
  for (const extraEnv of [
    { CAVE_TOOLS_JOB_PIGGYBACK: "0" },
    { CAVE_TOOLS_JOB_NOTIFY: "off" },
  ]) {
    await withMCP(extraEnv, async ({ client, dataDir, note }) => {
      const meta = metaFor("s-disabled", "unknown");
      const { jobId } = await startTestJob(client, meta, "printf disabled");
      await waitForResult(dataDir, jobId);
      const result = await readNote(client, meta, note);
      assert.equal(
        textBlocks(result).length,
        1,
        `disabled switch notified: ${JSON.stringify(extraEnv)}`,
      );
    });
  }
  console.log("ok - disable switches");
}

// 5. failures mode and output=off.
async function testFailuresModeAndOutputOff() {
  await withMCP({ CAVE_TOOLS_JOB_NOTIFY_MODE: "failures" }, async ({ client, dataDir, note }) => {
    const meta = metaFor("s-failures", "unknown");
    const good = await startTestJob(client, meta, "printf ok");
    await waitForResult(dataDir, good.jobId);
    const bad = await startTestJob(client, meta, "printf bad; exit 7");
    await waitForResult(dataDir, bad.jobId);
    const result = await readNote(client, meta, note);
    const texts = textBlocks(result);
    assert.equal(texts.length, 2, JSON.stringify(texts));
    assert.ok(!texts[1].includes(good.jobId), `success job notified: ${texts[1]}`);
    assert.ok(texts[1].includes(`cave job ${bad.jobId} exited with exit code 7`), texts[1]);
    assert.ok(texts[1].includes("bad"), texts[1]);
  });

  await withMCP({ CAVE_TOOLS_JOB_NOTIFY_OUTPUT: "off" }, async ({ client, dataDir, note }) => {
    const meta = metaFor("s-output-off", "unknown");
    const { jobId } = await startTestJob(client, meta, "printf hidden-tail; exit 4");
    await waitForResult(dataDir, jobId);
    const result = await readNote(client, meta, note);
    const texts = textBlocks(result);
    assert.equal(texts.length, 2, JSON.stringify(texts));
    assert.equal(
      texts[1],
      `[cave-job completed]\ncave job ${jobId} exited with exit code 4`,
    );
    assert.ok(!texts[1].includes("hidden-tail"));
  });
  console.log("ok - failures mode + output=off");
}

// 6. Explicit status/stop consume the job so it is never re-reported.
async function testExplicitStatusStopSuppress() {
  await withMCP({}, async ({ client, dataDir, note }) => {
    const meta = metaFor("s-suppress", "unknown");
    const checked = await startTestJob(client, meta, "printf checked");
    await waitForResult(dataDir, checked.jobId);
    const statusResult = await tool(client, "cave__bash_status", { jobId: checked.jobId }, meta);
    assert.equal(textBlocks(statusResult).length, 1);
    assert.ok(!textBlocks(statusResult)[0].includes("[cave-job completed]"));
    const afterStatus = await readNote(client, meta, note);
    assert.equal(textBlocks(afterStatus).length, 1, "checked job was re-reported");

    const stopped = await startTestJob(client, meta, "sleep 30");
    const stopResult = await tool(client, "cave__bash_stop", { jobId: stopped.jobId }, meta);
    assert.equal(textBlocks(stopResult).length, 1);
    assert.ok(!textBlocks(stopResult)[0].includes("[cave-job completed]"));
    const afterStop = await readNote(client, meta, note);
    assert.equal(textBlocks(afterStop).length, 1, "stopped job was reported");
  });
  console.log("ok - explicit status/stop suppress re-reporting");
}

// 7. bash_status wait clamps to 300 and emits notifications/progress.
async function testWaitClampAndProgress() {
  await withMCP({ CAVE_TOOLS_PROGRESS_INTERVAL_MS: "25" }, async ({ client, dataDir }) => {
    const meta = metaFor("s-progress", "unknown");
    const { jobId } = await startTestJob(client, meta, "sleep 0.5");
    const progressMeta = metaFor("s-progress", "unknown", { progressToken: "tok-ts" });
    const started = Date.now();
    const result = await tool(
      client,
      "cave__bash_status",
      { jobId, wait: 999 },
      progressMeta,
    );
    const elapsed = Date.now() - started;
    await sleep(50);
    assert.notEqual(result.isError, true, JSON.stringify(result));
    const texts = textBlocks(result);
    assert.equal(texts.length, 1, `explicit status must not add piggyback: ${JSON.stringify(texts)}`);
    assert.ok(texts[0].includes("exited (code 0)"), texts[0]);
    assert.ok(elapsed < 5000, `wait did not exit promptly: ${elapsed}ms`);
    const notes = client.notifications.filter(
      (message) =>
        message.method === "notifications/progress" &&
        message.params?.progressToken === "tok-ts",
    );
    assert.ok(notes.length > 0, "no notifications/progress emitted while waiting");
    for (const note of notes) {
      assert.equal(note.params.total, 300, `total must clamp to 300: ${JSON.stringify(note)}`);
      assert.ok(note.params.progress > 0 && note.params.progress <= 300, JSON.stringify(note));
      assert.equal(note.params.message, `Waiting for cave job ${jobId}`);
    }
    await waitForResult(dataDir, jobId);
  });
  console.log("ok - wait clamp 300 + notifications/progress keepalive");
}

// 8. Bounded tail caps and truncation hint.
async function testBoundedTailCaps() {
  await withMCP({}, async ({ client, dataDir, note }) => {
    const meta = metaFor("s-bounds", "unknown");
    const command = `${JSON.stringify(process.execPath)} -e 'for(let i=1;i<=30;i++) console.log("line-"+String(i).padStart(2,"0")+"-"+"x".repeat(300))'`;
    const { jobId } = await startTestJob(client, meta, command);
    await waitForResult(dataDir, jobId);
    const result = await readNote(client, meta, note);
    const texts = textBlocks(result);
    assert.equal(texts.length, 2, JSON.stringify(texts));
    const block = texts[1];
    assert.ok(
      block.includes(`... (truncated; call cave__bash_status { "jobId": "${jobId}" } for full output)`),
      block,
    );
    const tailLines = block.split("\n").slice(2); // drop marker + header line
    assert.ok(tailLines.length <= 21, `tail lines = ${tailLines.length}`);
    for (const line of tailLines) {
      assert.ok(line.length <= 240, `line exceeded 240 chars: ${line.length}`);
    }
  });
  console.log("ok - bounded tail caps + truncation hint");
}

async function main() {
  assert.ok(existsSync(CLI), "dist/cli.js missing; run pnpm build");
  await testToolMetadata();
  await testGenericPiggybackAndRedaction();
  await testHostAutoAndOverride();
  await testDisabledSwitches();
  await testFailuresModeAndOutputOff();
  await testExplicitStatusStopSuppress();
  await testWaitClampAndProgress();
  await testBoundedTailCaps();
  console.log("job piggyback tests passed");
}

main().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
