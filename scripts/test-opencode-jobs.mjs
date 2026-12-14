#!/usr/bin/env node
// Isolated tests for OpenCode background-job notifications in the native plugin.
//
// Uses temp fixtures for the plugin copy and shared job-notify contract so no
// live user config, jobs, or installation are touched.

import assert from "node:assert/strict";
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const repo = path.resolve(here, "..");
const sourcePlugin = path.join(repo, "src", "plugins", "opencode", "plugin.js");
const sourceConfig = path.join(repo, "claude", "hooks", "cave-tools-config.js");
const tmpBase = path.join(tmpdir(), "opencode");
mkdirSync(tmpBase, { recursive: true, mode: 0o700 });
const scratch = mkdtempSync(path.join(tmpBase, "cave-opencode-jobs-"));

let caseId = 0;
let pass = 0;
function ok(name) {
  pass += 1;
  console.log(`PASS ${name}`);
}

const notifyStub = `
export const testState = {
  registered: [],
  drained: [],
  summaries: new Map(),
  throwRegister: false,
  throwDrain: false,
};

export async function registerJob(host, sessionId, toolName, output) {
  if (testState.throwRegister) throw new Error("register failed");
  testState.registered.push({ host, sessionId, toolName, output });
  return true;
}

export async function drainJobs(host, sessionId, options = {}) {
  if (testState.throwDrain) throw new Error("drain failed");
  testState.drained.push({ host, sessionId, options });
  const key = host + ":" + sessionId;
  const summaries = testState.summaries.get(key) || [];
  testState.summaries.set(key, []);
  return summaries;
}
`;

function makeFixture(tag, mode = "off") {
  const root = path.join(scratch, `${caseId++}-${tag}`);
  const pluginDir = path.join(root, "plugin");
  const xdg = path.join(root, "xdg");
  const claude = path.join(root, "claude");
  mkdirSync(pluginDir, { recursive: true, mode: 0o700 });
  mkdirSync(xdg, { recursive: true, mode: 0o700 });
  mkdirSync(claude, { recursive: true, mode: 0o700 });
  copyFileSync(sourcePlugin, path.join(pluginDir, "plugin.js"));
  copyFileSync(sourceConfig, path.join(pluginDir, "cave-tools-config.cjs"));
  writeFileSync(path.join(pluginDir, "job-notify.mjs"), notifyStub, { mode: 0o600 });
  process.env.XDG_CONFIG_HOME = xdg;
  process.env.CLAUDE_CONFIG_DIR = claude;
  process.env.CAVE_TOOLS_MODE = mode;
  return {
    pluginPath: path.join(pluginDir, "plugin.js"),
    notifyPath: path.join(pluginDir, "job-notify.mjs"),
  };
}

function fakeCtx() {
  const hooks = new Map();
  return {
    hooks,
    ctx: {
      session: {
        hook: async (name, callback) => {
          hooks.set("session:" + name, callback);
          return { dispose() {} };
        },
      },
      tool: {
        hook: async (name, callback) => {
          hooks.set("tool:" + name, callback);
          return { dispose() {} };
        },
      },
    },
  };
}

async function setupV2(tag, mode) {
  const fixture = makeFixture(tag, mode);
  const mod = await import(pathToFileURL(fixture.pluginPath).href);
  const notify = await import(pathToFileURL(fixture.notifyPath).href);
  const fake = fakeCtx();
  await mod.default.setup(fake.ctx);
  return { mod, notify, hooks: fake.hooks };
}

function hook(hooks, name) {
  const callback = hooks.get(name);
  assert.equal(typeof callback, "function", `missing hook ${name}`);
  return callback;
}

function textOf(system) {
  return system.map((part) => (typeof part === "string" ? part : part.text || "")).join("\n");
}

try {
  // 1. V2 execute.after registers cave__bash_start output without waiting.
  {
    const { hooks, notify } = await setupV2("v2-register");
    const after = hook(hooks, "tool:execute.after");
    const mcpOutput = {
      content: [{ type: "text", text: "Background job started: build\njobId: j_v2_1\npid: 7" }],
      isError: false,
    };
    await after({
      status: "completed",
      tool: "cave__bash_start",
      sessionID: "ses_v2",
      input: { command: "echo hi" },
      result: mcpOutput,
    });
    await after({
      status: "completed",
      tool: "cave-tools_cave__bash_start",
      sessionId: "ses_v2_b",
      input: {},
      result: { content: [{ type: "text", text: "jobId: j_v2_2" }] },
    });
    await after({
      status: "completed",
      tool: "mcp__cave-tools__cave__bash_start",
      sessionID: "ses_v2_c",
      input: {},
      result: { output: "jobId: j_v2_3" },
    });
    await after({ status: "completed", tool: "cave__bash", sessionID: "ses_v2", result: {} });
    await after({ status: "error", tool: "cave__bash_start", sessionID: "ses_v2", error: new Error("no") });

    assert.equal(notify.testState.registered.length, 3);
    assert.deepEqual(notify.testState.registered[0], {
      host: "opencode",
      sessionId: "ses_v2",
      toolName: "cave__bash_start",
      output: mcpOutput,
    });
    assert.equal(notify.testState.registered[1].sessionId, "ses_v2_b");
    assert.equal(notify.testState.registered[1].toolName, "cave-tools_cave__bash_start");
    assert.deepEqual(notify.testState.registered[1].output, {
      content: [{ type: "text", text: "jobId: j_v2_2" }],
    });
    assert.equal(notify.testState.registered[2].sessionId, "ses_v2_c");
    assert.equal(notify.testState.registered[2].output, "jobId: j_v2_3");
    ok("V2 execute.after registers cave__bash_start results per session");
  }

  // 2. V2 context drains waitMs:0 summaries only for the originating session.
  {
    const { hooks, notify } = await setupV2("v2-drain", "off");
    notify.testState.summaries.set("opencode:ses_origin", [
      "job j_origin finished: exit 0",
    ]);
    const context = hook(hooks, "session:context");

    const other = { sessionID: "ses_other", system: [], tools: {} };
    await context(other);
    assert.deepEqual(other.system, []);
    assert.equal(notify.testState.drained.at(-1).host, "opencode");
    assert.equal(notify.testState.drained.at(-1).sessionId, "ses_other");
    assert.deepEqual(notify.testState.drained.at(-1).options, { waitMs: 0 });

    const origin = { sessionID: "ses_origin", system: [], tools: {} };
    await context(origin);
    assert.deepEqual(origin.system, ["job j_origin finished: exit 0"]);
    assert.equal(notify.testState.drained.at(-1).sessionId, "ses_origin");
    assert.deepEqual(notify.testState.drained.at(-1).options, { waitMs: 0 });

    const repeated = { session: { id: "ses_origin" }, system: [], tools: {} };
    await context(repeated);
    assert.deepEqual(repeated.system, []);
    assert.equal(notify.testState.drained.at(-1).sessionId, "ses_origin");
    assert.deepEqual(notify.testState.drained.at(-1).options, { waitMs: 0 });
    ok("V2 context delivers only origin-session summaries once and never waits");
  }

  // 3. V1 tool.execute.after registers and system.transform drains per session.
  {
    const fixture = makeFixture("v1", "off");
    const mod = await import(pathToFileURL(fixture.pluginPath).href);
    const notify = await import(pathToFileURL(fixture.notifyPath).href);
    const v1 = await mod.CaveToolsPlugin({});
    await v1["tool.execute.after"](
      {
        tool: "cave__bash_start",
        sessionID: "ses_v1",
        callID: "call_1",
        args: { command: "echo hi", description: "demo" },
      },
      {
        title: "bash_start",
        output: "Background job started: demo\njobId: j_v1",
        metadata: {},
      },
    );
    assert.equal(notify.testState.registered.length, 1);
    assert.deepEqual(notify.testState.registered[0], {
      host: "opencode",
      sessionId: "ses_v1",
      toolName: "cave__bash_start",
      output: "Background job started: demo\njobId: j_v1",
    });

    notify.testState.summaries.set("opencode:ses_v1", ["job j_v1 finished: exit 0"]);
    const other = { system: [] };
    await v1["experimental.chat.system.transform"]({ sessionID: "ses_other" }, other);
    assert.equal(textOf(other.system), "");

    const origin = { system: [] };
    await v1["experimental.chat.system.transform"]({ sessionID: "ses_v1" }, origin);
    assert.equal(textOf(origin.system), "job j_v1 finished: exit 0");
    assert.equal(notify.testState.drained.at(-1).sessionId, "ses_v1");
    assert.deepEqual(notify.testState.drained.at(-1).options, { waitMs: 0 });
    ok("V1 execute.after registers and next system.transform delivers summary");
  }

  // 4. Registration and drain failures stay invisible to the model turn.
  {
    const { hooks, notify } = await setupV2("failures", "hint");
    notify.testState.throwRegister = true;
    notify.testState.throwDrain = true;
    const after = hook(hooks, "tool:execute.after");
    await after({
      status: "completed",
      tool: "cave__bash_start",
      sessionID: "ses_fail",
      result: { content: [{ type: "text", text: "jobId: j_fail" }] },
    });
    const context = { sessionID: "ses_fail", system: [], tools: {} };
    await hook(hooks, "session:context")(context);
    assert.match(textOf(context.system), /CAVE-TOOLS MODE ACTIVE/);
    ok("register/drain failures do not break tool hooks or context");
  }

  // 5. Real shared job-notify module integration with the standalone plugin.
  {
    const root = path.join(scratch, "real-module");
    const xdg = path.join(root, "xdg");
    const claude = path.join(root, "claude");
    const dataDir = path.join(root, "data");
    const jobsDir = path.join(dataDir, "jobs");
    mkdirSync(xdg, { recursive: true, mode: 0o700 });
    mkdirSync(claude, { recursive: true, mode: 0o700 });
    mkdirSync(jobsDir, { recursive: true, mode: 0o700 });
    process.env.XDG_CONFIG_HOME = xdg;
    process.env.CLAUDE_CONFIG_DIR = claude;
    process.env.CAVE_TOOLS_DATA_DIR = dataDir;
    process.env.CAVE_TOOLS_MODE = "off";
    delete process.env.CAVE_TOOLS_JOB_NOTIFY;
    delete process.env.CAVE_TOOLS_JOB_NOTIFY_MODE;

    const jobId = "jreal1";
    const logPath = path.join(jobsDir, `${jobId}.log`);
    writeFileSync(logPath, "# cave-job jreal1\n");
    writeFileSync(
      path.join(jobsDir, `${jobId}.result.json`),
      JSON.stringify({ version: 1, jobId, endedAt: Date.now(), exitCode: 0, signal: null }),
    );

    const mod = await import(pathToFileURL(sourcePlugin).href + "?real=" + caseId++);
    const fake = fakeCtx();
    await mod.default.setup(fake.ctx);
    await hook(fake.hooks, "tool:execute.after")({
      status: "completed",
      tool: "cave__bash_start",
      sessionID: "ses_real",
      result: {
        content: [{
          type: "text",
          text: `Background job started: real\njobId: ${jobId}\npid: 7\nlogPath: ${logPath}`,
        }],
      },
    });
    const event = { sessionID: "ses_real", system: [], tools: {} };
    await hook(fake.hooks, "session:context")(event);
    assert.match(textOf(event.system), new RegExp(`cave job ${jobId} exited with exit code 0`));
    ok("real job-notify module registers and drains through the standalone plugin");
  }

  console.log(`\n${pass} OpenCode job notification tests passed`);
} finally {
  try {
    rmSync(scratch, { recursive: true, force: true });
  } catch (error) {
    console.error(`cleanup failed: ${error.message}`);
  }
}
