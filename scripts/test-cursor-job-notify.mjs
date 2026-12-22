#!/usr/bin/env node
// Isolated fixture tests for the Cursor CLI background-job notification hook.
// Copies the real script and helper into temp fixtures and uses temp data dirs.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const SOURCE_SCRIPT = path.join(ROOT, "scripts", "cursor-job-notify.mjs");
const SOURCE_HELPER = path.join(ROOT, "src", "plugins", "opencode", "job-notify.mjs");

const fixtures = [];
function makeFixture() {
  const preferred = process.platform === "linux" ? path.join("/tmp", "opencode") : tmpdir();
  let root;
  try {
    mkdirSync(preferred, { recursive: true, mode: 0o700 });
    root = mkdtempSync(path.join(preferred, "cursor-job-hook-"));
  } catch {
    root = mkdtempSync(path.join(tmpdir(), "cursor-job-hook-"));
  }
  fixtures.push(root);
  const script = path.join(root, "scripts", "cursor-job-notify.mjs");
  const helper = path.join(root, "src", "plugins", "opencode", "job-notify.mjs");
  mkdirSync(path.dirname(script), { recursive: true });
  mkdirSync(path.dirname(helper), { recursive: true });
  copyFileSync(SOURCE_SCRIPT, script);
  copyFileSync(SOURCE_HELPER, helper);
  const dataDir = path.join(root, "data");
  const jobsDir = path.join(dataDir, "jobs");
  const pendingDir = path.join(dataDir, "job-notify");
  return {
    root,
    script,
    dataDir,
    jobsDir,
    pendingDir,
    logPath(jobId) {
      return path.join(jobsDir, `${jobId}.log`);
    },
    resultPath(jobId) {
      return path.join(jobsDir, `${jobId}.result.json`);
    },
    writeLog(jobId, text = "log body") {
      mkdirSync(jobsDir, { recursive: true, mode: 0o700 });
      writeFileSync(this.logPath(jobId), text, { mode: 0o600 });
      return this.logPath(jobId);
    },
    writeResult(jobId, exitCode = 0, signal = null) {
      mkdirSync(jobsDir, { recursive: true, mode: 0o700 });
      const body = {
        version: 1,
        jobId,
        endedAt: 1700000000000,
        exitCode,
        signal,
      };
      writeFileSync(this.resultPath(jobId), `${JSON.stringify(body)}\n`, { mode: 0o600 });
      return this.resultPath(jobId);
    },
  };
}

function runHook(ctx, payload, options = {}) {
  const env = {
    ...process.env,
    HOME: ctx.root,
    USERPROFILE: ctx.root,
    CAVE_TOOLS_DATA_DIR: ctx.dataDir,
  };
  delete env.CAVE_TOOLS_JOB_NOTIFY;
  delete env.CAVE_TOOLS_JOB_NOTIFY_MODE;
  Object.assign(env, options.env || {});
  const input = typeof payload === "string" ? payload : JSON.stringify(payload);
  const res = spawnSync(process.execPath, [ctx.script], {
    cwd: ctx.root,
    env,
    input,
    encoding: "utf8",
    timeout: 15000,
  });
  if (res.error) throw res.error;
  return res;
}

function parseOutput(stdout) {
  const trimmed = stdout.trim();
  if (!trimmed) return null;
  return JSON.parse(trimmed);
}

function pendingJsonFiles(ctx) {
  if (!existsSync(ctx.pendingDir)) return [];
  return readdirSync(ctx.pendingDir).filter((name) => /^[0-9a-f]{64}\.json$/.test(name));
}

function readPending(ctx) {
  return pendingJsonFiles(ctx).map((name) =>
    JSON.parse(readFileSync(path.join(ctx.pendingDir, name), "utf8")));
}

function mcpText(jobId, logPath) {
  return [
    "Background job started: echo hello",
    `jobId: ${jobId}`,
    "pid: 4242",
    `logPath: ${logPath}`,
    "",
    `Poll with cave__bash_status { "jobId": "${jobId}" }`,
  ].join("\n");
}

function outputObject(jobId, logPath, isError = false) {
  return {
    content: [{ type: "text", text: mcpText(jobId, logPath) }],
    isError,
  };
}

function outputString(jobId, logPath, isError = false) {
  return JSON.stringify(outputObject(jobId, logPath, isError));
}

function postToolUse(conversationId, toolName, toolOutput, extra = {}) {
  return {
    hook_event_name: "postToolUse",
    conversation_id: conversationId,
    tool_name: toolName,
    tool_output: toolOutput,
    ...extra,
  };
}

function testStringOutputDrainsOnAnyToolDedupsAndKeepsLogsPrivate() {
  const ctx = makeFixture();
  const jobId = "j_success1";
  const secret = "SUPER_SECRET_RAW_LOG_TOKEN_12345";
  const logPath = ctx.writeLog(jobId, `token=${secret}\nfull raw output\n`);

  const payload = postToolUse(
    "conv_success",
    "MCP:cave__bash_start",
    outputString(jobId, logPath),
    { session_id: "ses_ignored" },
  );
  const first = runHook(ctx, payload);
  assert.equal(first.status, 0, first.stderr);
  assert.equal(first.stdout, "", "pending job emits no context");
  assert.equal(pendingJsonFiles(ctx).length, 1);
  assert.equal(readPending(ctx)[0].pending.length, 1);

  const duplicate = runHook(ctx, payload);
  assert.equal(duplicate.status, 0, duplicate.stderr);
  assert.equal(duplicate.stdout, "");
  assert.equal(readPending(ctx)[0].pending.length, 1, "duplicate jobId registration deduped");
  ctx.writeResult(jobId, 0);

  // Any postToolUse tool drains, not only cave__bash_start.
  const drained = runHook(ctx, postToolUse(
    "conv_success",
    "MCP:cave__read",
    JSON.stringify({ content: [{ type: "text", text: "unrelated output" }] }),
  ));
  assert.equal(drained.status, 0, drained.stderr);
  assert.deepEqual(parseOutput(drained.stdout), {
    additional_context: `cave job ${jobId} exited with exit code 0\ntoken=[REDACTED:API key param]\nfull raw output`,
  });
  assert.ok(!drained.stdout.includes(secret), "raw secrets in job log must be redacted");
  assert.ok(!drained.stdout.includes(logPath), "log path must never be emitted");
  assert.equal(pendingJsonFiles(ctx).length, 0);

  const again = runHook(ctx, {
    hook_event_name: "sessionStart",
    conversation_id: "conv_success",
  });
  assert.equal(again.status, 0, again.stderr);
  assert.equal(again.stdout, "", "drained completion is not delivered twice");
  console.log("ok - postToolUse string output registers, drains on any tool, dedups, no raw logs");
}

function testObjectOutputSessionStartFallbackAndWrongSession() {
  const ctx = makeFixture();
  const jobId = "j_obj1";
  const logPath = ctx.writeLog(jobId, "raw secret object case");
  const registered = runHook(ctx, {
    hook_event_name: "postToolUse",
    session_id: "ses_fallback",
    generation_id: "gen_must_not_scope",
    tool_name: "MCP:cave__bash_start",
    tool_output: outputObject(jobId, logPath),
  });
  assert.equal(registered.status, 0, registered.stderr);
  assert.equal(registered.stdout, "");
  assert.equal(pendingJsonFiles(ctx).length, 1);
  ctx.writeResult(jobId, 0);

  const wrong = runHook(ctx, {
    hook_event_name: "sessionStart",
    conversation_id: "conv_wrong",
  });
  assert.equal(wrong.status, 0, wrong.stderr);
  assert.equal(wrong.stdout, "", "wrong conversation must not receive job");
  assert.equal(pendingJsonFiles(ctx).length, 1, "wrong session leaves pending job intact");

  const fallback = runHook(ctx, {
    hook_event_name: "sessionStart",
    session_id: "ses_fallback",
    generation_id: "gen_different",
  });
  assert.equal(fallback.status, 0, fallback.stderr);
  assert.deepEqual(parseOutput(fallback.stdout), {
    additional_context: `cave job ${jobId} exited with exit code 0\nraw secret object case`,
  });

  // generation_id alone is never a session identity.
  const genOnlyId = "j_genonly";
  const genOnlyLog = ctx.writeLog(genOnlyId, "raw");
  const genOnly = runHook(ctx, {
    hook_event_name: "postToolUse",
    generation_id: "gen_only",
    tool_name: "MCP:cave__bash_start",
    tool_output: outputString(genOnlyId, genOnlyLog),
  });
  assert.equal(genOnly.status, 0, genOnly.stderr);
  assert.equal(genOnly.stdout, "");
  assert.equal(pendingJsonFiles(ctx).length, 0, "generation_id must not register jobs");
  console.log("ok - object tool_output, session_id fallback, wrong-session isolation, no generation_id");
}

function testConversationIdPrecedenceAndNonzero() {
  const ctx = makeFixture();
  const jobId = "j_nonzero";
  const logPath = ctx.writeLog(jobId, "nonzero raw log");
  const start = runHook(ctx, {
    hook_event_name: "postToolUse",
    conversation_id: "conv_primary",
    session_id: "ses_secondary",
    tool_name: "MCP:cave__bash_start",
    tool_output: outputString(jobId, logPath),
  });
  assert.equal(start.status, 0, start.stderr);
  assert.equal(start.stdout, "");
  ctx.writeResult(jobId, 7);
  const wrong = runHook(ctx, {
    hook_event_name: "postToolUse",
    conversation_id: "ses_secondary",
    tool_name: "MCP:cave__bash_status",
  });
  assert.equal(wrong.status, 0, wrong.stderr);
  assert.equal(wrong.stdout, "", "session_id is only a fallback when conversation_id exists");
  const drained = runHook(ctx, {
    hook_event_name: "postToolUse",
    conversation_id: "conv_primary",
    tool_name: "MCP:cave__bash_status",
  });
  assert.equal(drained.status, 0, drained.stderr);
  assert.deepEqual(parseOutput(drained.stdout), {
    additional_context: `cave job ${jobId} exited with exit code 7\nnonzero raw log`,
  });
  console.log("ok - conversation_id precedence and nonzero exit notification");
}

function testFailuresOnlyAndDisabledSwitches() {
  // failures mode notifies only failed jobs.
  {
    const ctx = makeFixture();
    const okId = "j_modeok";
    const badId = "j_modebad";
    const okLog = ctx.writeLog(okId, "raw ok");
    const badLog = ctx.writeLog(badId, "raw bad");
    for (const [id, log] of [[okId, okLog], [badId, badLog]]) {
      const res = runHook(ctx, postToolUse(
        "conv_mode",
        "MCP:cave__bash_start",
        outputString(id, log),
      ));
      assert.equal(res.status, 0, res.stderr);
    }
    ctx.writeResult(okId, 0);
    ctx.writeResult(badId, 3);
    const drained = runHook(ctx, {
      hook_event_name: "sessionStart",
      conversation_id: "conv_mode",
    }, { env: { CAVE_TOOLS_JOB_NOTIFY_MODE: "failures" } });
    assert.equal(drained.status, 0, drained.stderr);
    assert.deepEqual(parseOutput(drained.stdout), {
      additional_context: `cave job ${badId} exited with exit code 3\nraw bad`,
    });
    assert.equal(pendingJsonFiles(ctx).length, 0);
  }

  // off disables registration and draining, leaving pending records untouched.
  {
    const ctx = makeFixture();
    const blockedId = "j_off";
    const blockedLog = ctx.writeLog(blockedId, "raw off");
    const offStart = runHook(ctx, postToolUse(
      "conv_off",
      "MCP:cave__bash_start",
      outputString(blockedId, blockedLog),
    ), { env: { CAVE_TOOLS_JOB_NOTIFY: "off" } });
    assert.equal(offStart.status, 0, offStart.stderr);
    assert.equal(offStart.stdout, "");
    assert.equal(pendingJsonFiles(ctx).length, 0, "off prevents registration");

    const jobId = "j_off2";
    const logPath = ctx.writeLog(jobId, "raw off2");
    const onStart = runHook(ctx, postToolUse(
      "conv_off2",
      "MCP:cave__bash_start",
      outputString(jobId, logPath),
    ));
    assert.equal(onStart.status, 0, onStart.stderr);
    ctx.writeResult(jobId, 0);
    const offDrain = runHook(ctx, {
      hook_event_name: "sessionStart",
      conversation_id: "conv_off2",
    }, { env: { CAVE_TOOLS_JOB_NOTIFY: "off" } });
    assert.equal(offDrain.status, 0, offDrain.stderr);
    assert.equal(offDrain.stdout, "");
    assert.equal(pendingJsonFiles(ctx).length, 1, "off leaves pending job for later");
    const onDrain = runHook(ctx, {
      hook_event_name: "sessionStart",
      conversation_id: "conv_off2",
    });
    assert.equal(onDrain.status, 0, onDrain.stderr);
    assert.deepEqual(parseOutput(onDrain.stdout), {
      additional_context: `cave job ${jobId} exited with exit code 0\nraw off2`,
    });

    const headerOnlyId = "j_output_off";
    const headerOnlyLog = ctx.writeLog(headerOnlyId, "hidden output line");
    const headerStart = runHook(ctx, postToolUse(
      "conv_output_off",
      "MCP:cave__bash_start",
      outputString(headerOnlyId, headerOnlyLog),
    ));
    assert.equal(headerStart.status, 0, headerStart.stderr);
    ctx.writeResult(headerOnlyId, 0);
    const headerDrain = runHook(ctx, {
      hook_event_name: "sessionStart",
      conversation_id: "conv_output_off",
    }, { env: { CAVE_TOOLS_JOB_NOTIFY_OUTPUT: "off" } });
    assert.equal(headerDrain.status, 0, headerDrain.stderr);
    assert.deepEqual(parseOutput(headerDrain.stdout), {
      additional_context: `cave job ${headerOnlyId} exited with exit code 0`,
    });
  }
  console.log("ok - failures mode and CAVE_TOOLS_JOB_NOTIFY=off switches");
}

function testExactAliasesRejectBroadSuffixLookalikes() {
  const ctx = makeFixture();
  const allowed = [
    "MCP:cave__bash_start",
    "MCP:cave-tools_cave__bash_start",
    "MCP:mcp__cave-tools__cave__bash_start",
    "MCP:cave__bash-start",
    "MCP:cave_tools_cave__bash_start",
    "cave__bash_start",
    "cave-tools_cave__bash_start",
    "mcp__cave-tools__cave__bash_start",
    "mcp__cave_tools__cave__bash_start",
    "cave__bash-start",
    "mcp__cave-tools__cave__bash-start",
    "mcp__cave_tools__cave__bash-start",
  ];
  allowed.forEach((alias, index) => {
    const jobId = `jalias${index}`;
    const logPath = ctx.writeLog(jobId, "raw");
    const res = runHook(ctx, postToolUse(`conv_alias_${index}`, alias, outputString(jobId, logPath)));
    assert.equal(res.status, 0, res.stderr);
    assert.equal(res.stdout, "");
  });
  assert.equal(pendingJsonFiles(ctx).length, allowed.length, "exact aliases register");

  const rejected = [
    "MCP:cave__bash_start_extra",
    "MCP:cave__bash_start2",
    "MCP:cave__bash_status",
    "MCP:prefixcave__bash_start",
    "MCP:other:cave__bash_start",
    "XMCP:cave__bash_start",
    "prefixMCP:cave__bash_start",
    "MCP:cave__bash_start ",
    "cave__bash_start_extra",
    "mcp__cave-tools__cave__bash_start_extra",
    "mcp__other__cave__bash_start",
    "mcp__cave-tools__cave__bash-start-extra",
    "",
  ];
  rejected.forEach((alias, index) => {
    const jobId = `jreject${index}`;
    const logPath = ctx.writeLog(jobId, "raw");
    const res = runHook(ctx, postToolUse(`conv_reject_${index}`, alias, outputString(jobId, logPath)));
    assert.equal(res.status, 0, res.stderr);
    assert.equal(res.stdout, "");
  });
  assert.equal(pendingJsonFiles(ctx).length, allowed.length, "lookalikes never register");
  console.log("ok - exact tool aliases accepted and suffix/prefix lookalikes rejected");
}

function testBeforeSubmitPromptDrainsSameSessionAndStaysSilent() {
  const ctx = makeFixture();
  const jobId = "j_before_prompt";
  const logPath = ctx.writeLog(jobId, "raw before submit prompt log");
  const registered = runHook(ctx, postToolUse(
    "conv_before_prompt",
    "MCP:cave__bash_start",
    outputString(jobId, logPath),
  ));
  assert.equal(registered.status, 0, registered.stderr);
  assert.equal(registered.stdout, "");
  ctx.writeResult(jobId, 0);

  const wrong = runHook(ctx, {
    hook_event_name: "beforeSubmitPrompt",
    conversation_id: "conv_other",
  });
  assert.equal(wrong.status, 0, wrong.stderr);
  assert.equal(wrong.stdout, "", "wrong conversation must not receive job");
  assert.equal(pendingJsonFiles(ctx).length, 1, "wrong session leaves pending job intact");

  const drained = runHook(ctx, {
    hook_event_name: "beforeSubmitPrompt",
    conversation_id: "conv_before_prompt",
  });
  assert.equal(drained.status, 0, drained.stderr);
  assert.deepEqual(parseOutput(drained.stdout), {
    additional_context: `cave job ${jobId} exited with exit code 0\nraw before submit prompt log`,
  });
  assert.ok(!drained.stdout.includes(logPath), "log path not emitted");
  assert.equal(pendingJsonFiles(ctx).length, 0);

  const empty = runHook(ctx, {
    hook_event_name: "beforeSubmitPrompt",
    conversation_id: "conv_before_prompt",
  });
  assert.equal(empty.status, 0, empty.stderr);
  assert.equal(empty.stdout, "", "silent when no jobs completed");

  const sessionJobId = "j_before_prompt_session";
  const sessionLog = ctx.writeLog(sessionJobId, "raw session fallback log");
  const sessionStart = runHook(ctx, {
    hook_event_name: "postToolUse",
    session_id: "ses_before_prompt",
    tool_name: "MCP:cave__bash_start",
    tool_output: outputString(sessionJobId, sessionLog),
  });
  assert.equal(sessionStart.status, 0, sessionStart.stderr);
  ctx.writeResult(sessionJobId, 2);
  const sessionDrained = runHook(ctx, {
    hook_event_name: "beforeSubmitPrompt",
    session_id: "ses_before_prompt",
  });
  assert.equal(sessionDrained.status, 0, sessionDrained.stderr);
  assert.deepEqual(parseOutput(sessionDrained.stdout), {
    additional_context: `cave job ${sessionJobId} exited with exit code 2\nraw session fallback log`,
  });
  assert.equal(pendingJsonFiles(ctx).length, 0);
  console.log("ok - beforeSubmitPrompt drains completed jobs for conversation_id/session_id and stays silent when empty");
}

function testMalformedInputsFailOpen() {
  const ctx = makeFixture();
  const jobId = "j_malformed";
  const logPath = ctx.writeLog(jobId, "raw");
  const start = outputString(jobId, logPath);
  const malformedInputs = [
    "{not json",
    "",
    "null",
    "[]",
    { hook_event_name: "beforeSubmitPrompt", conversation_id: "conv_bad", tool_name: "MCP:cave__bash_start", tool_output: start },
    { hook_event_name: "postToolUse", conversation_id: "conv_bad", tool_name: "MCP:cave__bash_start" },
    { hook_event_name: "postToolUse", conversation_id: "conv_bad", tool_name: "MCP:cave__bash_start", tool_output: "{bad json" },
    { hook_event_name: "postToolUse", conversation_id: "conv_bad", tool_name: "MCP:cave__bash_start", tool_output: outputString(jobId, logPath, true) },
    { hook_event_name: "postToolUse", conversation_id: "conv_bad", tool_name: "MCP:cave__bash_start", tool_output: outputObject(jobId, path.join(ctx.root, "evil.log")) },
    { hook_event_name: "postToolUse", tool_name: "MCP:cave__bash_start", tool_output: start },
  ];
  for (const payload of malformedInputs) {
    const res = runHook(ctx, payload);
    assert.equal(res.status, 0, res.stderr);
    assert.equal(res.stdout, "");
  }
  assert.equal(pendingJsonFiles(ctx).length, 0, "malformed/error payloads never register");
  console.log("ok - malformed stdin and malformed/error tool_output fail open silently");
}

function testHugeUnrelatedInputStaysFastAndSilent() {
  const ctx = makeFixture();
  const huge = JSON.stringify({
    hook_event_name: "postToolUse",
    conversation_id: "conv_huge",
    tool_name: "MCP:cave__read",
    tool_output: JSON.stringify({ content: [{ type: "text", text: "x".repeat(3 * 1024 * 1024) }] }),
  });
  const res = runHook(ctx, huge);
  assert.equal(res.status, 0, res.stderr);
  assert.equal(res.stdout, "");
  assert.equal(pendingJsonFiles(ctx).length, 0);

  // Moderate unrelated output still drains pending jobs without parsing it as a start.
  const jobId = "j_unrelated";
  const logPath = ctx.writeLog(jobId, "raw unrelated secret");
  const started = runHook(ctx, postToolUse(
    "conv_unrelated",
    "MCP:cave__bash_start",
    outputString(jobId, logPath),
  ));
  assert.equal(started.status, 0, started.stderr);
  ctx.writeResult(jobId, 0);
  const drained = runHook(ctx, postToolUse(
    "conv_unrelated",
    "MCP:cave__read",
    JSON.stringify({ content: [{ type: "text", text: "y".repeat(100 * 1024) }] }),
  ));
  assert.equal(drained.status, 0, drained.stderr);
  assert.deepEqual(parseOutput(drained.stdout), {
    additional_context: `cave job ${jobId} exited with exit code 0\nraw unrelated secret`,
  });
  console.log("ok - huge unrelated input skips parsing and unrelated tools still drain safely");
}

try {
  testStringOutputDrainsOnAnyToolDedupsAndKeepsLogsPrivate();
  testObjectOutputSessionStartFallbackAndWrongSession();
  testConversationIdPrecedenceAndNonzero();
  testBeforeSubmitPromptDrainsSameSessionAndStaysSilent();
  testFailuresOnlyAndDisabledSwitches();
  testExactAliasesRejectBroadSuffixLookalikes();
  testMalformedInputsFailOpen();
  testHugeUnrelatedInputStaysFastAndSilent();
  console.log("cursor job notify tests passed");
} finally {
  for (const root of fixtures) {
    try {
      rmSync(root, { recursive: true, force: true });
    } catch {
      // Best-effort temp cleanup.
    }
  }
}
