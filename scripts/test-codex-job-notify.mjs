#!/usr/bin/env node
// Isolated fixture tests for Codex background-job notification hooks and merge-safe
// installer behavior. Uses temp homes and a stubbed shared helper; no live configs.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const SOURCE_SCRIPT = path.join(ROOT, "scripts", "codex-job-notify.mjs");
const INSTALLER = path.join(ROOT, "scripts", "install-agent-instructions.mjs");
const REMOVER = path.join(ROOT, "scripts", "remove-agent-instructions.mjs");
const SOURCE_OPENCODE_HELPER = path.join(ROOT, "src", "plugins", "opencode", "job-notify.mjs");

const fixtures = [];
function makeFixture(prefix) {
  const preferred = process.platform === "linux" ? path.join("/tmp", "opencode") : tmpdir();
  let root;
  try {
    mkdirSync(preferred, { recursive: true, mode: 0o700 });
    root = mkdtempSync(path.join(preferred, `${prefix}-`));
  } catch {
    root = mkdtempSync(path.join(tmpdir(), `${prefix}-`));
  }
  fixtures.push(root);
  return root;
}

function writeStubHelper(fixture) {
  const dir = path.join(fixture, "src", "plugins", "opencode");
  mkdirSync(dir, { recursive: true });
  const stub = `import { appendFileSync } from "node:fs";
function log(entry) {
  if (process.env.STUB_LOG) appendFileSync(process.env.STUB_LOG, JSON.stringify(entry) + "\\n");
}
export async function registerJob(host, sessionId, toolName, output) {
  log({ fn: "registerJob", args: [host, sessionId, toolName, output] });
  if (process.env.STUB_THROW_REGISTER === "1") throw new Error("register failure");
  if (process.env.STUB_REGISTER_FALSE === "1") return false;
  return true;
}
export async function drainJobs(host, sessionId, options) {
  log({ fn: "drainJobs", args: [host, sessionId, options] });
  if (process.env.STUB_THROW_DRAIN === "1") throw new Error("drain failure");
  if (!process.env.STUB_SUMMARIES) return [];
  try {
    const parsed = JSON.parse(process.env.STUB_SUMMARIES);
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
}
`;
  writeFileSync(path.join(dir, "job-notify.mjs"), stub);
}

function makeScriptFixture() {
  const fixture = makeFixture("codex-job-hook");
  const scriptsDir = path.join(fixture, "scripts");
  mkdirSync(scriptsDir, { recursive: true });
  const script = path.join(scriptsDir, "codex-job-notify.mjs");
  copyFileSync(SOURCE_SCRIPT, script);
  writeStubHelper(fixture);
  return { fixture, script, logPath: path.join(fixture, "calls.jsonl") };
}

function runHook(ctx, payload, options = {}) {
  if (existsSync(ctx.logPath)) rmSync(ctx.logPath, { force: true });
  const env = { ...process.env, HOME: ctx.fixture, USERPROFILE: ctx.fixture };
  delete env.CAVE_TOOLS_JOB_NOTIFY;
  delete env.CAVE_TOOLS_JOB_NOTIFY_MODE;
  delete env.STUB_SUMMARIES;
  delete env.STUB_THROW_REGISTER;
  delete env.STUB_THROW_DRAIN;
  delete env.STUB_REGISTER_FALSE;
  Object.assign(env, { STUB_LOG: ctx.logPath }, options.env || {});
  const args = Array.isArray(options.args) ? options.args : [];
  const res = spawnSync(process.execPath, [ctx.script, ...args], {
    cwd: ctx.fixture,
    env,
    input: typeof payload === "string" ? payload : JSON.stringify(payload),
    encoding: "utf8",
    timeout: 15000,
  });
  if (res.error) throw res.error;
  const calls = existsSync(ctx.logPath)
    ? readFileSync(ctx.logPath, "utf8").trim().split("\n").filter(Boolean).map((line) => JSON.parse(line))
    : [];
  return { res, calls, stdout: res.stdout, stderr: res.stderr };
}

function parseHookOutput(stdout) {
  const trimmed = stdout.trim();
  if (!trimmed) return null;
  return JSON.parse(trimmed);
}

function testPostToolUseRegisterAndDrain() {
  const ctx = makeScriptFixture();
  const rawOutput = { content: [{ type: "text", text: "jobId: j_test1\nlogPath: /tmp/j_test1.log" }] };
  const summaries = ["cave job j_test1 exited with exit code 0", "second summary"];
  const { res, calls } = runHook(ctx, {
    hook_event_name: "PostToolUse",
    session_id: "ses_post",
    tool_name: "mcp__cave-tools__cave__bash_start",
    tool_response: rawOutput,
  }, { args: ["--hook"], env: { STUB_SUMMARIES: JSON.stringify(summaries) } });
  assert.equal(res.status, 0, res.stderr);
  assert.equal(calls.length, 2, "register then drain exactly once");
  assert.equal(calls[0].fn, "registerJob");
  assert.deepEqual(calls[0].args.slice(0, 3), ["codex", "ses_post", "mcp__cave-tools__cave__bash_start"]);
  assert.deepEqual(calls[0].args[3], rawOutput, "raw MCP response passed through");
  assert.equal(calls[1].fn, "drainJobs");
  assert.deepEqual(calls[1].args.slice(0, 2), ["codex", "ses_post"]);
  assert.equal(calls[1].args[2].waitMs, 540000, "PostToolUse drain gets 540s bounded wait");
  assert.ok(calls[1].args[2].waitMs < 600 * 1000, "wait stays below 600s hook timeout");
  const out = parseHookOutput(res.stdout);
  assert.deepEqual(out, {
    hookSpecificOutput: {
      hookEventName: "PostToolUse",
      additionalContext: summaries.join("\n\n"),
    },
  });
  console.log("ok - PostToolUse registers raw start output then drains with bounded wait");
}

function testHyphenUnderscoreAndExactMatching() {
  // Underscore server variant normalizes to the helper's exact accepted spelling.
  {
    const ctx = makeScriptFixture();
    const { res, calls } = runHook(ctx, {
      session_id: "ses_us",
      tool_name: "mcp__cave_tools__cave__bash_start",
      tool_response: "jobId: j_under\nlogPath: /tmp/j_under.log",
    }, { env: { STUB_SUMMARIES: "[]" } });
    assert.equal(res.status, 0, res.stderr);
    assert.equal(res.stdout, "", "empty summaries emit no stdout");
    assert.equal(calls.length, 2);
    assert.equal(calls[0].fn, "registerJob");
    assert.equal(calls[0].args[2], "mcp__cave-tools__cave__bash_start");
    assert.equal(calls[1].fn, "drainJobs");
  }

  // Bare cave__bash_start (helper-supported) still works.
  {
    const ctx = makeScriptFixture();
    const { res, calls } = runHook(ctx, {
      hook_event_name: "PostToolUse",
      session_id: "ses_bare",
      tool_name: "cave__bash_start",
      tool_response: "jobId: j_bare\nlogPath: /tmp/j_bare.log",
    });
    assert.equal(res.status, 0, res.stderr);
    assert.equal(calls[0].fn, "registerJob");
    assert.equal(calls[0].args[2], "cave__bash_start");
  }

  // Lookalikes and other tools are rejected without touching the helper.
  for (const toolName of [
    "mcp__cave-tools__cave__bash_status",
    "mcp__cave-tools__cave__read",
    "mcp__other__cave__bash_start",
    "mcp__cave-tools__cave__bash_start_extra",
    "mcp__cave-tools__cave__bash_start2",
  ]) {
    const ctx = makeScriptFixture();
    const { res, calls } = runHook(ctx, {
      hook_event_name: "PostToolUse",
      session_id: "ses_reject",
      tool_name: toolName,
      tool_response: "jobId: j_reject\nlogPath: /tmp/j_reject.log",
    }, { env: { STUB_SUMMARIES: JSON.stringify(["should not output"]) } });
    assert.equal(res.status, 0, res.stderr);
    assert.equal(calls.length, 0, `${toolName} must not call helper`);
    assert.equal(res.stdout, "", `${toolName} must emit no context`);
  }
  console.log("ok - exact cave bash_start matcher accepts hyphen/underscore only");
}

function testNonRegistrationDoesNotWait() {
  // registerJob returning false must drain immediately, not wait 540s.
  {
    const ctx = makeScriptFixture();
    const { res, calls } = runHook(ctx, {
      hook_event_name: "PostToolUse",
      session_id: "ses_nonreg",
      tool_name: "mcp__cave-tools__cave__bash_start",
      tool_response: "not a job start response",
    }, {
      env: {
        STUB_REGISTER_FALSE: "1",
        STUB_SUMMARIES: JSON.stringify(["recovered now"]),
      },
    });
    assert.equal(res.status, 0, res.stderr);
    assert.equal(calls.length, 2);
    assert.equal(calls[0].fn, "registerJob");
    assert.equal(calls[1].fn, "drainJobs");
    assert.deepEqual(calls[1].args[2], { waitMs: 0 }, "non-registration never waits");
    assert.equal(parseHookOutput(res.stdout).hookSpecificOutput.additionalContext, "recovered now");
  }

  // Missing tool response is also a non-registration: no register call, no wait.
  {
    const ctx = makeScriptFixture();
    const { res, calls } = runHook(ctx, {
      hook_event_name: "PostToolUse",
      session_id: "ses_no_output",
      tool_name: "mcp__cave-tools__cave__bash_start",
    }, { env: { STUB_SUMMARIES: "[]" } });
    assert.equal(res.status, 0, res.stderr);
    assert.equal(calls.length, 1);
    assert.equal(calls[0].fn, "drainJobs");
    assert.deepEqual(calls[0].args[2], { waitMs: 0 }, "missing output never waits");
  }
  console.log("ok - PostToolUse does not wait when registration fails or is absent");
}

function testUserPromptRecovery() {
  const ctx = makeScriptFixture();
  const summaries = ["cave job j_recover exited with exit code 1"];
  const { res, calls } = runHook(ctx, {
    hook_event_name: "UserPromptSubmit",
    session_id: "ses_prompt",
    prompt: "next turn",
  }, { args: ["--recover"], env: { STUB_SUMMARIES: JSON.stringify(summaries) } });
  assert.equal(res.status, 0, res.stderr);
  assert.equal(calls.length, 1, "recovery drains only");
  assert.equal(calls[0].fn, "drainJobs");
  assert.deepEqual(calls[0].args.slice(0, 2), ["codex", "ses_prompt"]);
  assert.deepEqual(calls[0].args[2], { waitMs: 0 }, "sync recovery does not wait");
  const out = parseHookOutput(res.stdout);
  assert.deepEqual(out, {
    hookSpecificOutput: {
      hookEventName: "UserPromptSubmit",
      additionalContext: summaries[0],
    },
  });
  console.log("ok - UserPromptSubmit performs immediate drain recovery");
}

function testDisableAndFailOpen() {
  // Notifications off: no helper calls, no output.
  {
    const ctx = makeScriptFixture();
    const { res, calls } = runHook(ctx, {
      hook_event_name: "PostToolUse",
      session_id: "ses_off",
      tool_name: "mcp__cave-tools__cave__bash_start",
      tool_response: "jobId: j_off\nlogPath: /tmp/j_off.log",
    }, {
      env: {
        CAVE_TOOLS_JOB_NOTIFY: "off",
        STUB_SUMMARIES: JSON.stringify(["hidden"]),
      },
    });
    assert.equal(res.status, 0, res.stderr);
    assert.equal(calls.length, 0);
    assert.equal(res.stdout, "");
  }

  // Register failure is fail-open, does not wait, and drain still emits summaries.
  {
    const ctx = makeScriptFixture();
    const { res, calls } = runHook(ctx, {
      hook_event_name: "PostToolUse",
      session_id: "ses_throw_reg",
      tool_name: "mcp__cave-tools__cave__bash_start",
      tool_response: "jobId: j_reg\nlogPath: /tmp/j_reg.log",
    }, {
      env: {
        STUB_THROW_REGISTER: "1",
        STUB_SUMMARIES: JSON.stringify(["still delivered"]),
      },
    });
    assert.equal(res.status, 0, res.stderr);
    assert.equal(calls.length, 2);
    assert.deepEqual(calls[1].args[2], { waitMs: 0 }, "failed registration does not wait");
    assert.equal(parseHookOutput(res.stdout).hookSpecificOutput.additionalContext, "still delivered");
  }

  // Drain failure and malformed stdin stay silent with exit 0.
  {
    const ctx = makeScriptFixture();
    const thrown = runHook(ctx, {
      hook_event_name: "UserPromptSubmit",
      session_id: "ses_throw_drain",
      prompt: "x",
    }, { env: { STUB_THROW_DRAIN: "1" } });
    assert.equal(thrown.res.status, 0, thrown.res.stderr);
    assert.equal(thrown.res.stdout, "");

    const malformed = runHook(ctx, "{not json", { args: ["--hook"] });
    assert.equal(malformed.res.status, 0, malformed.res.stderr);
    assert.equal(malformed.res.stdout, "");

    const noSession = runHook(ctx, {
      hook_event_name: "UserPromptSubmit",
      prompt: "x",
    });
    assert.equal(noSession.res.status, 0, noSession.res.stderr);
    assert.equal(noSession.calls.length, 0);
    assert.equal(noSession.res.stdout, "");
  }
  console.log("ok - off switch and helper/input failures are fail-open");
}

function makeInstallerHome() {
  const home = makeFixture("codex-job-install");
  const bin = path.join(home, "bin");
  mkdirSync(bin, { recursive: true });
  for (const tool of ["rg", "fd"]) {
    const target = path.join(bin, tool);
    writeFileSync(target, "#!/bin/sh\nexit 0\n");
    chmodSync(target, 0o755);
  }
  return { home, bin };
}

function runInstaller(home, bin, args, cwd = home) {
  const env = { ...process.env };
  env.HOME = home;
  env.USERPROFILE = home;
  env.PATH = bin;
  env.XDG_CONFIG_HOME = path.join(home, ".config");
  env.CLAUDE_CONFIG_DIR = path.join(home, ".claude");
  env.CAVE_TOOLS_DATA_DIR = path.join(home, "data");
  const res = spawnSync(process.execPath, [INSTALLER, ...args], {
    cwd,
    env,
    encoding: "utf8",
    timeout: 30000,
  });
  if (res.error) throw res.error;
  return res;
}

function runRemover(home, bin, args, cwd = home) {
  const env = { ...process.env };
  env.HOME = home;
  env.USERPROFILE = home;
  env.PATH = bin;
  env.XDG_CONFIG_HOME = path.join(home, ".config");
  env.CLAUDE_CONFIG_DIR = path.join(home, ".claude");
  env.CAVE_TOOLS_DATA_DIR = path.join(home, "data");
  const res = spawnSync(process.execPath, [REMOVER, ...args], {
    cwd,
    env,
    encoding: "utf8",
    timeout: 30000,
  });
  if (res.error) throw res.error;
  return res;
}

function findJobHandlers(parsed, scriptRef) {
  const found = [];
  for (const [event, groups] of Object.entries(parsed.hooks || {})) {
    if (!Array.isArray(groups)) continue;
    for (const group of groups) {
      if (!group || !Array.isArray(group.hooks)) continue;
      for (const handler of group.hooks) {
        if (typeof handler?.command === "string" && handler.command.includes(scriptRef)) {
          found.push({ event, group, handler });
        }
      }
    }
  }
  return found;
}

function testCodexInstallerIdempotentAndMergeSafe() {
  const { home, bin } = makeInstallerHome();
  const codexDir = path.join(home, ".codex");
  mkdirSync(codexDir, { recursive: true });
  writeFileSync(path.join(codexDir, "config.toml"), 'model = "test-model"\n');
  const userHooks = {
    description: "keep this metadata",
    customRoot: { keep: true },
    hooks: {
      SessionStart: [{
        matcher: "startup|resume",
        hooks: [{ type: "command", command: "echo user-startup" }],
      }],
      PostToolUse: [{
        matcher: "Bash",
        hooks: [
          { type: "command", command: "echo user-post-use" },
          { type: "command", command: "node /old/codex-job-notify.mjs --hook", async: true },
        ],
      }],
      UserPromptSubmit: [
        { hooks: [{ type: "command", command: "echo user-prompt" }] },
        { hooks: [{ type: "command", command: "node /old/codex-job-notify.mjs --recover" }] },
      ],
      Stop: [{ hooks: [{ type: "command", command: "echo user-stop" }] }],
    },
  };
  const hooksPath = path.join(codexDir, "hooks.json");
  writeFileSync(hooksPath, `${JSON.stringify(userHooks, null, 2)}\n`);

  const first = runInstaller(home, bin, ["--agent", "codex"]);
  assert.equal(first.status, 0, `${first.stderr}\n${first.stdout}`);
  const parsed = JSON.parse(readFileSync(hooksPath, "utf8"));
  assert.equal(parsed.description, "keep this metadata", "root metadata preserved");
  assert.deepEqual(parsed.customRoot, { keep: true }, "unrelated root field preserved");

  assert.equal(parsed.hooks.SessionStart.length, 2, "SessionStart keeps user hook and adds marker");
  assert.deepEqual(
    parsed.hooks.SessionStart[0],
    userHooks.hooks.SessionStart[0],
    "user SessionStart group unchanged",
  );
  assert.match(
    parsed.hooks.SessionStart[1].hooks[0].command,
    /CAVE-TOOLS ACTIVE/,
    "SessionStart marker added",
  );

  assert.equal(parsed.hooks.Stop.length, 1, "unrelated event preserved");
  assert.equal(parsed.hooks.Stop[0].hooks[0].command, "echo user-stop");

  const postUser = parsed.hooks.PostToolUse.find((g) => g.hooks.some((h) => h.command === "echo user-post-use"));
  assert.ok(postUser, "unrelated PostToolUse handler preserved");
  assert.equal(postUser.hooks.length, 1, "same-group unrelated handler kept while stale ours removed");

  const postOwn = findJobHandlers(parsed, "codex-job-notify.mjs").filter((x) => x.event === "PostToolUse");
  assert.equal(postOwn.length, 1, "exactly one PostToolUse job hook");
  assert.equal(postOwn[0].group.matcher, "^mcp__cave[-_]tools__cave__bash_start$");
  const matcher = new RegExp(postOwn[0].group.matcher);
  assert.equal(matcher.test("mcp__cave-tools__cave__bash_start"), true);
  assert.equal(matcher.test("mcp__cave_tools__cave__bash_start"), true);
  assert.equal(matcher.test("mcp__cave-tools__cave__bash_status"), false);
  assert.equal(matcher.test("mcp__other__cave__bash_start"), false);
  assert.equal(postOwn[0].handler.type, "command");
  assert.match(postOwn[0].handler.command, /codex-job-notify\.mjs" --hook$/);
  assert.equal(postOwn[0].handler.async, true, "PostToolUse is async");
  assert.equal(postOwn[0].handler.timeout, 600, "PostToolUse hook timeout is 600s");
  assert.ok(
    540000 < postOwn[0].handler.timeout * 1000,
    "540s bounded wait stays under 600s hook timeout",
  );

  const promptUser = parsed.hooks.UserPromptSubmit.find((g) => g.hooks.some((h) => h.command === "echo user-prompt"));
  assert.ok(promptUser, "unrelated UserPromptSubmit handler preserved");
  assert.equal(promptUser.hooks.length, 1, "stale UserPromptSubmit job hook removed");
  const promptOwn = findJobHandlers(parsed, "codex-job-notify.mjs").filter((x) => x.event === "UserPromptSubmit");
  assert.equal(promptOwn.length, 1, "exactly one UserPromptSubmit job hook");
  assert.match(promptOwn[0].handler.command, /codex-job-notify\.mjs" --recover$/);
  assert.notEqual(promptOwn[0].handler.async, true, "UserPromptSubmit is synchronous");
  assert.equal(promptOwn[0].handler.timeout, 5);

  const countRefs = (text) => (text.match(/codex-job-notify\.mjs/g) || []).length;
  const afterFirst = readFileSync(hooksPath, "utf8");
  assert.equal(countRefs(afterFirst), 2, "only our two job hook commands exist");

  const second = runInstaller(home, bin, ["--agent", "codex"]);
  assert.equal(second.status, 0, `${second.stderr}\n${second.stdout}`);
  const afterSecond = readFileSync(hooksPath, "utf8");
  assert.equal(afterSecond, afterFirst, "second install is byte-idempotent");
  assert.match(second.stdout, /unchanged:/, "second install reports unchanged hooks");

  // Uninstaller (owned elsewhere) must remove exactly our hooks and keep others.
  const uninstalled = runRemover(home, bin, ["--agent", "codex"]);
  assert.equal(uninstalled.status, 0, `${uninstalled.stderr}\n${uninstalled.stdout}`);
  const finalHooksText = readFileSync(hooksPath, "utf8");
  const finalHooks = JSON.parse(finalHooksText);
  assert.ok(!finalHooksText.includes("codex-job-notify.mjs"), "job hooks uninstalled");
  assert.ok(!finalHooksText.includes("CAVE-TOOLS ACTIVE"), "marker hook uninstalled");
  assert.equal(finalHooks.description, "keep this metadata");
  assert.equal(finalHooks.hooks.SessionStart[0].hooks[0].command, "echo user-startup");
  assert.equal(finalHooks.hooks.PostToolUse[0].hooks[0].command, "echo user-post-use");
  assert.equal(finalHooks.hooks.UserPromptSubmit[0].hooks[0].command, "echo user-prompt");
  assert.equal(finalHooks.hooks.Stop[0].hooks[0].command, "echo user-stop");
  assert.match(readFileSync(path.join(codexDir, "config.toml"), "utf8"), /^\s*hooks\s*=\s*true\s*$/m);
  console.log("ok - Codex installer merges/idempotently replaces hooks and preserves others");
}

function testOpencodeInstallsHelperAlongsidePlugin() {
  const { home, bin } = makeInstallerHome();
  const configDir = path.join(home, ".config", "opencode");
  mkdirSync(configDir, { recursive: true });
  const res = runInstaller(home, bin, ["--agent", "opencode"], home);
  assert.equal(res.status, 0, `${res.stderr}\n${res.stdout}`);
  const pluginDir = path.join(configDir, "plugins", "cave-tools");
  const installedPlugin = path.join(pluginDir, "plugin.js");
  const installedHelper = path.join(pluginDir, "job-notify.mjs");
  assert.equal(existsSync(installedPlugin), true, "plugin.js installed");
  assert.equal(existsSync(installedHelper), true, "job-notify.mjs installed alongside plugin.js");
  assert.equal(
    readFileSync(installedHelper, "utf8"),
    readFileSync(SOURCE_OPENCODE_HELPER, "utf8"),
    "installed helper matches source",
  );
  console.log("ok - OpenCode installer copies job-notify.mjs alongside plugin.js");
}

try {
  testPostToolUseRegisterAndDrain();
  testHyphenUnderscoreAndExactMatching();
  testNonRegistrationDoesNotWait();
  testUserPromptRecovery();
  testDisableAndFailOpen();
  testCodexInstallerIdempotentAndMergeSafe();
  testOpencodeInstallsHelperAlongsidePlugin();
  console.log("codex job notify tests passed");
} finally {
  for (const root of fixtures) {
    try {
      rmSync(root, { recursive: true, force: true });
    } catch {
      // Best-effort temp cleanup.
    }
  }
}
