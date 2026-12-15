#!/usr/bin/env node
// Isolated tests for OpenCode background-job notifications in the native plugin.
//
// Uses temp fixtures for the plugin copy and shared job-notify contract so no
// live user config, jobs, or installation are touched.

import assert from "node:assert/strict";
import {
  chmodSync,
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { renderGuidance } from "./guidance-profiles.mjs";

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
  delete process.env.OPENCODE_CONFIG_DIR;
  process.env.XDG_CONFIG_HOME = xdg;
  process.env.CLAUDE_CONFIG_DIR = claude;
  process.env.CAVE_TOOLS_MODE = mode;
  return {
    pluginPath: path.join(pluginDir, "plugin.js"),
    notifyPath: path.join(pluginDir, "job-notify.mjs"),
  };
}

function fakeCtx(options = {}) {
  const hooks = new Map();
  const session = {
    hook: async (name, callback) => {
      if (options.rejectHook === name) throw new Error("unknown hook: " + name);
      hooks.set("session:" + name, callback);
      return { dispose() {} };
    },
  };
  if (typeof options.synthetic === "function") session.synthetic = options.synthetic;
  return {
    hooks,
    ctx: {
      session,
      tool: {
        hook: async (name, callback) => {
          hooks.set("tool:" + name, callback);
          return { dispose() {} };
        },
      },
    },
  };
}

async function setupV2(tag, mode, options = {}) {
  const fixture = makeFixture(tag, mode);
  const mod = await import(pathToFileURL(fixture.pluginPath).href);
  const notify = await import(pathToFileURL(fixture.notifyPath).href);
  const fake = fakeCtx(options);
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

function standardHiddenHelpers() {
  const source = readFileSync(path.join(repo, "src", "profile.ts"), "utf8");
  const match = /STANDARD_HIDDEN\s*=\s*new Set\(\[([^\]]*)\]\)/.exec(source);
  assert.ok(match, "standard profile hidden tool list is present");
  const names = [...match[1].matchAll(/["']([^"']+)["']/g)].map((item) => item[1]);
  assert.ok(names.length > 0, "standard profile lists hidden helpers");
  return names;
}

function assertOpencodeGuidance(text, hiddenHelpers, { mode = "hint", normalHealthy = true } = {}) {
  assert.match(text, /CAVE-TOOLS MODE ACTIVE \(/);
  assert.match(text, /Native shell is the default \(filtered\)/);
  assert.match(text, /cave__bash for RTK pre-rewrite or guaranteed failure compression/);
  assert.match(text, /MCP down: cave-tools bash -- '<cmd>'/);
  assert.match(text, /no double-wrap rtk/);
  assert.match(text, /plugin injects summaries next context \(wait 0\)/);
  assert.match(text, /CAVE_TOOLS_JOB_NOTIFY=off\|failures/);
  assert.match(text, /cave__bash_start long runs/);
  assert.match(text, /cave__bash_status wait<=60s if blocked\/unnotified/);
  assert.match(text, /cave__bash_stop/);
  assert.match(text, /no sleep-poll/);
  assert.match(text, /\[cave: full output … at <path>\]: cave__read\/grep path; do not re-run/);
  assert.match(text, /Unfiltered: cave-tools raw <cmd>/);
  assert.match(text, /CLI: cave-tools status\. Read before edits/);
  assert.match(text, /cave__edit explicit file_path\/old_string\/new_string \(never infer target\)/);
  assert.match(text, /cave__read line_numbers=true \+ expected_hash\/expected_range_checksum/);
  assert.match(text, /delete\/insert_before/);
  assert.match(text, /cave__invalidate after external edits/);
  for (const hidden of hiddenHelpers) {
    assert.doesNotMatch(text, new RegExp(`\\b${hidden}\\b`), `guidance must not advertise hidden helper ${hidden}`);
  }
  if (mode === "hint") {
    assert.doesNotMatch(text, / (?:ENFORCE|STRICT): /);
  }
  if (mode === "enforce") {
    assert.match(text, /ENFORCE: text reads use cave__read, not read\. grep\/glob\/list blocked\./);
  }
  if (mode === "strict") {
    assert.match(text, /STRICT: built-in edit\/write need prior cave__read; range\/move need hash or range_checksum\. Text reads use cave__read\./);
  }
  if (normalHealthy) {
    const bytes = Buffer.byteLength(text, "utf8");
    assert.ok(bytes <= 900, `healthy ${mode} guidance is ${bytes} bytes`);
  }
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
    assert.deepEqual(origin.system, [{ type: "text", text: "job j_origin finished: exit 0" }]);
    assert.equal(notify.testState.drained.at(-1).sessionId, "ses_origin");
    assert.deepEqual(notify.testState.drained.at(-1).options, { waitMs: 0 });

    const repeated = { session: { id: "ses_origin" }, system: [], tools: {} };
    await context(repeated);
    assert.deepEqual(repeated.system, []);
    assert.equal(notify.testState.drained.at(-1).sessionId, "ses_origin");
    assert.deepEqual(notify.testState.drained.at(-1).options, { waitMs: 0 });
    ok("V2 context delivers only origin-session summaries once and never waits");
  }

  // 2b. V2 experimental.idle drains completed jobs and wakes via session.synthetic.
  {
    const syntheticCalls = [];
    const { hooks, notify } = await setupV2("v2-idle", "off", {
      synthetic: async (payload) => { syntheticCalls.push(payload); },
    });
    notify.testState.summaries.set("opencode:ses_idle", ["job j_idle finished: exit 0"]);
    const idle = hook(hooks, "session:experimental.idle");
    await idle({ sessionID: "ses_idle", background: [] });
    assert.equal(notify.testState.drained.at(-1).host, "opencode");
    assert.equal(notify.testState.drained.at(-1).sessionId, "ses_idle");
    assert.deepEqual(notify.testState.drained.at(-1).options, { waitMs: 0 });
    assert.deepEqual(syntheticCalls, [
      { sessionID: "ses_idle", text: "job j_idle finished: exit 0" },
    ]);
    await idle({ sessionID: "ses_idle", background: [] });
    assert.equal(syntheticCalls.length, 1, "empty drain does not wake the session");
    ok("V2 experimental.idle wakes session through session.synthetic");
  }

  // 2c. Unsupported synthetic or experimental.idle falls back cleanly.
  {
    const { hooks, notify } = await setupV2("v2-idle-no-synthetic", "off");
    notify.testState.summaries.set("opencode:ses_nosyn", ["job j_nosyn finished: exit 0"]);
    await hook(hooks, "session:experimental.idle")({ sessionID: "ses_nosyn", background: [] });
    assert.equal(notify.testState.drained.length, 0, "idle leaves summaries for context when synthetic is unsupported");
    const contextEvent = { sessionID: "ses_nosyn", system: [], tools: {} };
    await hook(hooks, "session:context")(contextEvent);
    assert.deepEqual(contextEvent.system, [{ type: "text", text: "job j_nosyn finished: exit 0" }]);

    const fixture = makeFixture("v2-idle-reject", "off");
    const mod = await import(pathToFileURL(fixture.pluginPath).href);
    const notifyReject = await import(pathToFileURL(fixture.notifyPath).href);
    const fake = fakeCtx({ rejectHook: "experimental.idle" });
    const cleanup = await mod.default.setup(fake.ctx);
    assert.equal(fake.hooks.has("session:experimental.idle"), false);
    notifyReject.testState.summaries.set("opencode:ses_reject", ["job j_reject finished: exit 0"]);
    const rejectEvent = { sessionID: "ses_reject", system: [], tools: {} };
    await hook(fake.hooks, "session:context")(rejectEvent);
    assert.deepEqual(rejectEvent.system, [{ type: "text", text: "job j_reject finished: exit 0" }]);
    await cleanup();
    ok("experimental.idle falls back cleanly when synthetic or hook registration is unsupported");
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

  // 6. Installer guidance profile and injected context share opencode routing.
  {
    const hiddenHelpers = standardHiddenHelpers();
    const opencodeProfile = renderGuidance("opencode");
    assert.match(opencodeProfile, /native shell is the default \(filtered\)/);
    assert.match(opencodeProfile, /cave__bash` for RTK\/guaranteed failure compression/);
    assert.match(opencodeProfile, /MCP down: `cave-tools bash -- '<cmd>'`/);
    assert.match(opencodeProfile, /plugin injects summaries next context \(wait 0\)/);
    assert.match(opencodeProfile, /CAVE_TOOLS_JOB_NOTIFY=off\|failures/);
    assert.match(opencodeProfile, /cave__bash_start/);
    assert.match(opencodeProfile, /cave__bash_status/);
    assert.match(opencodeProfile, /cave__bash_stop/);
    assert.match(opencodeProfile, /no sleep-poll/);
    assert.match(opencodeProfile, /CLI: `cave-tools status`/);
    assert.match(opencodeProfile, /standard visible tools only; never assume unlisted helpers/);
    assert.doesNotMatch(opencodeProfile, /this host does not compress native shell output/);
    for (const hidden of hiddenHelpers) {
      assert.doesNotMatch(opencodeProfile, new RegExp(`\\b${hidden}\\b`));
    }
    assert.match(renderGuidance("codex"), /native output unfiltered/);
    assert.doesNotMatch(renderGuidance("codex"), /native shell is the default \(filtered\)/);
    assert.match(renderGuidance("generic"), /this host does not compress native shell output/);
    ok("renderGuidance('opencode') host routing matches plugin shell/jobs/CLI policy");
  }

  // 7. V2 hint and enforce inject the profile contract within 900 healthy bytes.
  {
    const hiddenHelpers = standardHiddenHelpers();
    for (const mode of ["hint", "enforce"]) {
      const { hooks } = await setupV2("guidance-v2-" + mode, mode);
      const context = { sessionID: "ses_guide_v2_" + mode, system: [], tools: {} };
      await hook(hooks, "session:context")(context);
      assertOpencodeGuidance(textOf(context.system), hiddenHelpers, { mode });
    }
    ok("V2 hint/enforce injected context matches opencode routing and 900-byte budget");
  }

  // 8. V1 hint and enforce inject the same guidance contract.
  {
    const hiddenHelpers = standardHiddenHelpers();
    for (const mode of ["hint", "enforce"]) {
      const fixture = makeFixture("guidance-v1-" + mode, mode);
      const mod = await import(pathToFileURL(fixture.pluginPath).href);
      const v1 = await mod.CaveToolsPlugin({});
      const output = { system: [] };
      await v1["experimental.chat.system.transform"](
        { sessionID: "ses_guide_v1_" + mode },
        output,
      );
      assertOpencodeGuidance(textOf(output.system), hiddenHelpers, { mode });
    }
    ok("V1 hint/enforce injected context matches opencode routing and 900-byte budget");
  }

  // 9. Strict adds its edit/read behavior without dropping the base guidance.
  {
    const hiddenHelpers = standardHiddenHelpers();
    const { hooks } = await setupV2("guidance-strict", "strict");
    const context = { sessionID: "ses_guide_strict", system: [], tools: {} };
    await hook(hooks, "session:context")(context);
    assertOpencodeGuidance(textOf(context.system), hiddenHelpers, {
      mode: "strict",
      normalHealthy: false,
    });
    ok("strict injected context adds strict edit/read behavior guidance");
  }

  // 10. Dynamic fallback adds bounded health guidance; a later success clears it.
  {
    const hiddenHelpers = standardHiddenHelpers();
    const oldPath = process.env.PATH;
    try {
      const { hooks } = await setupV2("guidance-fallback", "hint");
      const after = hook(hooks, "tool:execute.after");
      const context = hook(hooks, "session:context");
      const shellEvent = () => ({
        status: "completed",
        tool: "shell",
        sessionID: "ses_guide_fallback",
        input: { command: "make" },
        result: { content: "x".repeat(3000) },
      });

      process.env.PATH = path.join(scratch, "no-such-bin");
      await after(shellEvent());
      const fallbackEvent = { sessionID: "ses_guide_fallback", system: [], tools: {} };
      await context(fallbackEvent);
      const fallbackText = textOf(fallbackEvent.system);
      assertOpencodeGuidance(fallbackText, hiddenHelpers, {
        mode: "hint",
        normalHealthy: false,
      });
      assert.match(
        fallbackText,
        /Native filter health: 0\/1 compressed, 0 no-op, 1 fallback; latest attempt kept original output\. Use cave__bash for large\/failing commands\./,
      );

      const bin = path.join(scratch, "filter-bin");
      mkdirSync(bin, { recursive: true, mode: 0o700 });
      const filterTool = path.join(bin, "cave-tools");
      writeFileSync(
        filterTool,
        "#!/bin/sh\n/bin/cat >/dev/null\nprintf '%s' '{\"stdout\":\"compressed\\n\",\"stderr\":\"\"}'\n",
        { mode: 0o700 },
      );
      chmodSync(filterTool, 0o755);
      process.env.PATH = bin;
      await after(shellEvent());
      const recoveryEvent = { sessionID: "ses_guide_fallback", system: [], tools: {} };
      await context(recoveryEvent);
      const recoveryText = textOf(recoveryEvent.system);
      assert.doesNotMatch(recoveryText, /Native filter health/);
      assertOpencodeGuidance(recoveryText, hiddenHelpers, { mode: "hint" });
    } finally {
      process.env.PATH = oldPath;
    }
    ok("dynamic native-filter fallback adds health hint and recovery clears it");
  }

  console.log(`\n${pass} OpenCode job notification tests passed`);
} finally {
  try {
    rmSync(scratch, { recursive: true, force: true });
  } catch (error) {
    console.error(`cleanup failed: ${error.message}`);
  }
}
