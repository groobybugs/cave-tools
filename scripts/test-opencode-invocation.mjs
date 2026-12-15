#!/usr/bin/env node
// Dedicated tests for the OpenCode plugin invocation path.
//
// Covers V2 per-request native-tool filtering, strict missing-target errors,
// compact host validation errors, and V1 compatibility. Isolated from live
// user config/state; no install, build, or network access.
//
// Run: node scripts/test-opencode-invocation.mjs

import assert from "node:assert/strict";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const repo = path.resolve(here, "..");
const pluginPath = path.join(repo, "src", "plugins", "opencode", "plugin.js");
const tmpBase = path.join(tmpdir(), "opencode");
mkdirSync(tmpBase, { recursive: true, mode: 0o700 });
const scratch = mkdtempSync(path.join(tmpBase, "cave-opencode-invocation-"));

let caseId = 0;
let pass = 0;
function ok(name) {
  pass += 1;
  console.log(`PASS ${name}`);
}

function definition() {
  return { description: "test definition", input: { type: "object" } };
}

async function loadPlugin(mode, tag) {
  const root = path.join(scratch, `${caseId++}-${tag}`);
  const xdg = path.join(root, "xdg");
  const claude = path.join(root, "claude");
  mkdirSync(xdg, { recursive: true, mode: 0o700 });
  mkdirSync(claude, { recursive: true, mode: 0o700 });
  delete process.env.OPENCODE_CONFIG_DIR;
  process.env.XDG_CONFIG_HOME = xdg;
  process.env.CLAUDE_CONFIG_DIR = claude;
  process.env.CAVE_TOOLS_MODE = mode;
  const url = pathToFileURL(pluginPath).href + "?case=" + encodeURIComponent(tag + "-" + caseId);
  const mod = await import(url);
  return {
    mod,
    flagPath: path.join(xdg, "opencode", ".cave-tools-active"),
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
  const tool = {
    hook: async (name, callback) => {
      hooks.set("tool:" + name, callback);
      return { dispose() {} };
    },
  };
  if (typeof options.reload === "function") tool.reload = options.reload;
  if (typeof options.transform === "function") tool.transform = options.transform;
  return { hooks, ctx: { session, tool } };
}

async function setupV2(mode, tag) {
  const loaded = await loadPlugin(mode, tag);
  const fake = fakeCtx();
  await loaded.mod.default.setup(fake.ctx);
  return { ...loaded, hooks: fake.hooks };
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
  // 1. enforce: exact native ids are hidden only with their exact Cave match.
  {
    const { hooks } = await setupV2("enforce", "filter-exact");
    const tools = {
      edit: definition(),
      write: definition(),
      patch: definition(),
      read: definition(),
      "cave-tools_cave__edit": definition(),
      "cave-tools_cave__write": definition(),
      "cave-tools_cave__apply_patch": definition(),
      "cave-tools_cave__read": definition(),
      evil_cave__edit: definition(),
      "cave-tools_cave__edit_extra": definition(),
      "notcave-tools_cave__write": definition(),
      "cave-tools_cave__write_extra": definition(),
    };
    await hook(hooks, "session:context")({ system: [], tools });
    assert.equal("edit" in tools, false);
    assert.equal("write" in tools, false);
    assert.equal("patch" in tools, false);
    assert.equal("read" in tools, false);
    assert.equal("cave-tools_cave__edit" in tools, true);
    assert.equal("cave-tools_cave__write" in tools, true);
    assert.equal("cave-tools_cave__apply_patch" in tools, true);
    assert.equal("cave-tools_cave__read" in tools, true);
    assert.equal("evil_cave__edit" in tools, true);
    assert.equal("cave-tools_cave__edit_extra" in tools, true);
    assert.equal("notcave-tools_cave__write" in tools, true);
    assert.equal("cave-tools_cave__write_extra" in tools, true);
    ok("enforce hides exact native ids only when exact Cave replacements exist");
  }

  // 2. Partial replacements keep native fallbacks.
  {
    const { hooks } = await setupV2("enforce", "filter-partial");
    const tools = {
      edit: definition(),
      write: definition(),
      patch: definition(),
      "cave__edit": definition(),
      "cave-tools_cave__apply_patch": definition(),
    };
    await hook(hooks, "session:context")({ system: [], tools });
    assert.equal("edit" in tools, false);
    assert.equal("write" in tools, true, "write has no Cave replacement");
    assert.equal("patch" in tools, false);
    assert.equal("cave__edit" in tools, true);
    assert.equal("cave-tools_cave__apply_patch" in tools, true);
    ok("partial replacements preserve native fallbacks");
  }

  // Exact legacy MCP prefixes and patch aliases are recognized, not substrings.
  {
    const { hooks } = await setupV2("enforce", "legacy-prefix");
    const tools = { edit: definition(), patch: definition(), apply_patch: definition(), write: definition(),
      "mcp__cave-tools__cave__edit": definition(), "mcp__cave-tools__cave__apply_patch": definition() };
    await hook(hooks, "session:context")({ system: [], tools });
    assert.equal("edit" in tools, false);
    assert.equal("patch" in tools, false);
    assert.equal("apply_patch" in tools, false);
    assert.equal("write" in tools, true);
    const unavailable = { edit: definition(), "cave-tools_cave__edit": null };
    await hook(hooks, "session:context")({ system: [], tools: unavailable });
    assert.equal("edit" in unavailable, true);
    const strict = await setupV2("strict", "legacy-patch-fallback");
    await hook(strict.hooks, "tool:execute.before")({ tool: "apply_patch", input: { patchText: "*** Begin Patch\n*** End Patch" } });
    ok("qualified patch aliases filter safely and preserve patch-shaped fallback");
  }


  // 3. No replacements: leave every native tool in place.
  {
    const { hooks } = await setupV2("enforce", "filter-absent");
    const tools = {
      edit: definition(),
      write: definition(),
      patch: definition(),
      "cave-tools_cave__read": definition(),
    };
    await hook(hooks, "session:context")({ system: [], tools });
    assert.equal("edit" in tools, true);
    assert.equal("write" in tools, true);
    assert.equal("patch" in tools, true);
    ok("absent replacements keep native fallbacks");
  }

  // 4. Mode toggles: hint/off never filter; enforce/strict do.
  {
    const loaded = await setupV2("enforce", "mode-toggles");
    const context = hook(loaded.hooks, "session:context");
    const native = () => ({ edit: definition(), "cave__edit": definition() });

    let tools = native();
    await context({ system: [], tools });
    assert.equal("edit" in tools, false, "enforce filters");

    writeFileSync(loaded.flagPath, "hint");
    tools = native();
    await context({ system: [], tools });
    assert.equal("edit" in tools, true, "hint does not filter");

    writeFileSync(loaded.flagPath, "off");
    tools = native();
    await context({ system: [], tools });
    assert.equal("edit" in tools, true, "off does not filter");

    writeFileSync(loaded.flagPath, "strict");
    tools = native();
    await context({ system: [], tools });
    assert.equal("edit" in tools, false, "strict filters");
    ok("mode toggles gate filtering (hint/off unchanged)");
  }

  // 4b. Expanded natives hide beside their Cave replacements and enforce at execution.
  {
    const { hooks } = await setupV2("enforce", "native-expanded");
    const tools = {
      read: definition(), edit: definition(), write: definition(), patch: definition(),
      grep: definition(), glob: definition(), list: definition(),
      webfetch: definition(), websearch: definition(),
      "cave__read": definition(), "cave__edit": definition(), "cave__write": definition(),
      "cave__apply_patch": definition(), "cave-tools_cave__grep": definition(),
      "cave-tools_cave__find": definition(), "mcp__cave-tools__cave__webfetch": definition(),
      "cave__websearch": definition(),
    };
    await hook(hooks, "session:context")({ system: [], tools });
    for (const native of ["read", "edit", "write", "patch", "grep", "glob", "list", "webfetch", "websearch"]) {
      assert.equal(native in tools, false, `${native} hidden beside Cave replacement`);
    }
    for (const cave of ["cave-tools_cave__grep", "cave-tools_cave__find", "mcp__cave-tools__cave__webfetch", "cave__websearch"]) {
      assert.equal(cave in tools, true);
    }
    const before = hook(hooks, "tool:execute.before");
    await assert.rejects(async () => before({ tool: "grep", input: { pattern: "x" } }), /cave__grep/);
    await assert.rejects(async () => before({ tool: "glob", input: { pattern: "*" } }), /cave__find/);
    await assert.rejects(async () => before({ tool: "webfetch", input: { url: "https://example.com" } }), /cave__webfetch/);
    await assert.rejects(async () => before({ tool: "websearch", input: { query: "x" } }), /cave__websearch/);

    const noReplacements = await setupV2("enforce", "native-expanded-absent");
    await hook(noReplacements.hooks, "session:context")({
      system: [],
      tools: { grep: definition(), webfetch: definition(), websearch: definition() },
    });
    const noReplBefore = hook(noReplacements.hooks, "tool:execute.before");
    await noReplBefore({ tool: "grep", input: { pattern: "x" } });
    await noReplBefore({ tool: "webfetch", input: { url: "https://example.com" } });
    await noReplBefore({ tool: "websearch", input: { query: "x" } });
    ok("grep/glob/list/webfetch/websearch hide beside Cave replacements and enforce");
  }

  // 4c. Registry reload happens only on enforce/strict <-> off/hint transitions.
  {
    const reloads = [];
    const loaded = await loadPlugin("enforce", "registry-boundary");
    const fake = fakeCtx({ reload: async () => { reloads.push("reload"); } });
    await loaded.mod.default.setup(fake.ctx);
    const context = hook(fake.hooks, "session:context");
    const tools = () => ({ read: definition(), cave__read: definition() });

    await context({ system: [], tools: tools() });
    assert.equal(reloads.length, 1, "first enforce context applies hiding");
    await context({ system: [], tools: tools() });
    assert.equal(reloads.length, 1, "repeated enforce context does not reload");

    writeFileSync(loaded.flagPath, "hint");
    await context({ system: [], tools: tools() });
    assert.equal(reloads.length, 2, "hint restores removed natives");
    await context({ system: [], tools: tools() });
    assert.equal(reloads.length, 2, "repeated hint context does not reload");

    writeFileSync(loaded.flagPath, "off");
    await context({ system: [], tools: tools() });
    assert.equal(reloads.length, 2, "off after hint stays in same unhidden category");

    await hook(fake.hooks, "session:prompt")({ text: "/cave-tools strict" });
    assert.equal(reloads.length, 3, "mode change into strict reloads");
    await hook(fake.hooks, "session:prompt")({ text: "/cave-tools off" });
    assert.equal(reloads.length, 4, "mode change to off reloads");

    writeFileSync(loaded.flagPath, "enforce");
    const compactionEvent = {
      sessionID: "ses_compaction",
      system: [],
      tools: { read: definition(), cave__read: definition(), grep: definition(), cave__grep: definition() },
    };
    await hook(fake.hooks, "session:compaction")(compactionEvent);
    assert.equal(reloads.length, 5, "compaction triggers boundary reload");
    assert.equal("read" in compactionEvent.tools, false);
    assert.equal("grep" in compactionEvent.tools, false);
    assert.match(textOf(compactionEvent.system), /CAVE-TOOLS MODE ACTIVE/);
    ok("registry reload only crosses enforce/strict boundary and restores off/hint");
  }

  // 4d. V2 shell filtering preserves trailing blocks, running status, and cut pointers.
  {
    const oldPath = process.env.PATH;
    try {
      const bin = path.join(scratch, "bash-filter-bin");
      mkdirSync(bin, { recursive: true, mode: 0o700 });
      const filterTool = path.join(bin, "cave-tools");
      writeFileSync(
        filterTool,
        "#!/bin/sh\n/bin/cat >/dev/null\nprintf '%s' '{\"stdout\":\"compressed\\n\",\"stderr\":\"\"}'\n",
        { mode: 0o700 },
      );
      chmodSync(filterTool, 0o755);
      process.env.PATH = bin;
      const { hooks } = await setupV2("enforce", "bash-filter");
      const after = hook(hooks, "tool:execute.after");
      const body = "x".repeat(3000);
      const pointer = "[part of 1-10 of 20 cut (3.2KB); full output saved to /tmp/full.log]";
      const shellEvent = {
        status: "completed",
        tool: "shell",
        sessionID: "ses_bash",
        input: { command: "make" },
        result: {
          output: { output: body + "\n\n" + pointer, exitCode: 1 },
          content: [
            { type: "text", text: body + "\n\n" + pointer },
            { type: "text", text: "Exit code: 1" },
          ],
          metadata: { status: "completed", exitCode: 1 },
        },
      };
      await after(shellEvent);
      assert.equal(shellEvent.result.content.length, 2, "trailing notice block kept");
      assert.match(shellEvent.result.content[0].text, /^compressed\b/);
      assert.ok(shellEvent.result.content[0].text.endsWith(pointer), "cut pointer kept in content");
      assert.deepEqual(shellEvent.result.content[1], { type: "text", text: "Exit code: 1" });
      assert.match(shellEvent.result.output.output, /compressed/);
      assert.ok(shellEvent.result.output.output.endsWith(pointer), "cut pointer kept in output");
      assert.equal(shellEvent.result.output.exitCode, 1);

      const simplePointer = "[1024 cut; full output saved to /tmp/full2.log]";
      const simpleEvent = {
        status: "completed",
        tool: "shell",
        sessionID: "ses_bash",
        input: { command: "make" },
        result: {
          output: { output: body + "\n" + simplePointer },
          content: [{ type: "text", text: body + "\n" + simplePointer }],
          metadata: { status: "completed" },
        },
      };
      await after(simpleEvent);
      assert.ok(simpleEvent.result.output.output.endsWith(simplePointer));
      assert.ok(simpleEvent.result.content[0].text.endsWith(simplePointer));

      const runningBody = "y".repeat(3000);
      const runningEvent = {
        status: "completed",
        tool: "shell",
        sessionID: "ses_bash_running",
        input: { command: "make" },
        result: {
          output: { output: runningBody, shellID: "sh_1" },
          content: [
            { type: "text", text: runningBody },
            { type: "text", text: "Background shell is still running." },
          ],
          metadata: { status: "running", shellID: "sh_1" },
        },
      };
      const snapshot = structuredClone(runningEvent.result);
      await after(runningEvent);
      assert.deepEqual(runningEvent.result, snapshot, "running shell result untouched");
    } finally {
      process.env.PATH = oldPath;
    }
    ok("V2 shell filter preserves trailing blocks, running status, and cut pointers");
  }

  // 4e. Strict read-registry matches resolved relative paths and refreshes by size/mtime.
  {
    const loaded = await setupV2("strict", "read-registry-cache");
    const regPath = path.join(process.env.CLAUDE_CONFIG_DIR, "cave-tools", "read-registry.txt");
    mkdirSync(path.dirname(regPath), { recursive: true, mode: 0o700 });
    const absA = path.join(scratch, "registry-a.txt");
    const absB = path.join(scratch, "registry-b.txt");
    writeFileSync(regPath, absA + "\n");
    const before = hook(loaded.hooks, "tool:execute.before");
    const relA = path.relative(process.cwd(), absA);
    await before({ tool: "edit", input: { path: relA, oldString: "a", newString: "b" } });
    writeFileSync(regPath, absA + "\n" + absB + "\n");
    const relB = path.relative(process.cwd(), absB);
    await before({ tool: "edit", input: { path: relB, oldString: "a", newString: "b" } });
    const unread = path.join(scratch, "registry-c.txt");
    await assert.rejects(
      async () => before({ tool: "edit", input: { path: path.relative(process.cwd(), unread), oldString: "a", newString: "b" } }),
      /cave__read/,
    );
    ok("strict read-registry resolves relative paths and invalidates cache on size change");
  }

  // 4f. Code Mode validation errors, object system parts, and awaited setup cleanup.
  {
    const { hooks } = await setupV2("enforce", "compact-codemode");
    const after = hook(hooks, "tool:execute.after");
    const signature = "(input: {\n- path: string\n}) => Promise<string>";
    const message = 'Invalid arguments for tool "edit":\n- path: Missing key\n\nExpected input: ' +
      signature +
      '\n\nArguments provided:\n' + JSON.stringify({ path: "x", content: "z".repeat(2000) }) +
      '\n\nUpdate the arguments and call the tool again.';
    const error = new Error(message);
    await after({ status: "error", tool: "edit", error });
    assert.match(error.message, /Expected input:/);
    assert.match(error.message, /- path: string/);
    assert.match(error.message, /path: Missing key/);
    assert.doesNotMatch(error.message, /Arguments provided/);

    const direct = new Error(message);
    await after({ status: "error", tool: "edit", codemode: true, error: direct });
    assert.equal(direct.message, message, "Code Mode validation errors skip compaction");

    const contextEvent = { system: [] };
    await hook(hooks, "session:context")(contextEvent);
    assert.equal(contextEvent.system.length, 1);
    assert.equal(typeof contextEvent.system[0], "object");
    assert.equal(contextEvent.system[0].type, "text");
    assert.match(contextEvent.system[0].text, /CAVE-TOOLS MODE ACTIVE/);

    const loaded = await loadPlugin("enforce", "cleanup-awaits");
    const fake = fakeCtx({
      transform: async (callback) => ({ async dispose() { await Promise.resolve(); } }),
    });
    const originalHook = fake.ctx.session.hook;
    let disposed = false;
    fake.ctx.session.hook = async (name, callback) => {
      const reg = await originalHook(name, callback);
      return {
        async dispose() {
          await Promise.resolve();
          disposed = true;
        },
      };
    };
    const cleanup = await loaded.mod.default.setup(fake.ctx);
    assert.equal(typeof cleanup, "function");
    await cleanup();
    assert.equal(disposed, true, "async dispose awaited");
    ok("expected-input errors preserved, Code Mode skipped, system parts object, cleanup awaited");
  }

  // 4g. OPENCODE_CONFIG_DIR takes precedence for the plugin flag path.
  {
    const saved = {
      xdg: process.env.XDG_CONFIG_HOME,
      claude: process.env.CLAUDE_CONFIG_DIR,
      opencode: process.env.OPENCODE_CONFIG_DIR,
      mode: process.env.CAVE_TOOLS_MODE,
    };
    try {
      const root = path.join(scratch, "config-dir-precedence");
      const xdg = path.join(root, "xdg");
      const claude = path.join(root, "claude");
      const custom = path.join(root, "custom-opencode");
      mkdirSync(xdg, { recursive: true, mode: 0o700 });
      mkdirSync(claude, { recursive: true, mode: 0o700 });
      mkdirSync(custom, { recursive: true, mode: 0o700 });
      process.env.XDG_CONFIG_HOME = xdg;
      process.env.CLAUDE_CONFIG_DIR = claude;
      process.env.OPENCODE_CONFIG_DIR = custom;
      process.env.CAVE_TOOLS_MODE = "enforce";
      const mod = await import(pathToFileURL(pluginPath).href + "?case=configdir-" + caseId++);
      const fake = fakeCtx();
      await mod.default.setup(fake.ctx);
      assert.equal(existsSync(path.join(custom, ".cave-tools-active")), true);
      assert.equal(existsSync(path.join(xdg, "opencode", ".cave-tools-active")), false);
    } finally {
      if (saved.xdg === undefined) delete process.env.XDG_CONFIG_HOME; else process.env.XDG_CONFIG_HOME = saved.xdg;
      if (saved.claude === undefined) delete process.env.CLAUDE_CONFIG_DIR; else process.env.CLAUDE_CONFIG_DIR = saved.claude;
      if (saved.opencode === undefined) delete process.env.OPENCODE_CONFIG_DIR; else process.env.OPENCODE_CONFIG_DIR = saved.opencode;
      if (saved.mode === undefined) delete process.env.CAVE_TOOLS_MODE; else process.env.CAVE_TOOLS_MODE = saved.mode;
    }
    ok("OPENCODE_CONFIG_DIR takes precedence for plugin config state");
  }

  // 5. Distinct requests do not leak deletions into later tool lists.
  {
    const { hooks } = await setupV2("enforce", "distinct-requests");
    const context = hook(hooks, "session:context");
    const first = { edit: definition(), "cave__edit": definition() };
    await context({ system: [], tools: first });
    assert.equal("edit" in first, false);

    const second = { edit: definition() };
    await context({ system: [], tools: second });
    assert.equal("edit" in second, true, "second request keeps native fallback");

    const third = { edit: definition(), evil_cave__edit: definition() };
    await context({ system: [], tools: third });
    assert.equal("edit" in third, true, "similarly named tool is not a replacement");
    ok("request-local filtering does not mutate shared or later tool lists");
  }

  // 6. Prompt guidance names the explicit string-edit contract.
  {
    const { hooks } = await setupV2("enforce", "prompt");
    const event = { system: [], tools: {} };
    await hook(hooks, "session:context")(event);
    const prompt = textOf(event.system);
    assert.match(prompt, /file_path/);
    assert.match(prompt, /old_string/);
    assert.match(prompt, /new_string/);
    assert.match(prompt, /never infer target/i);
    assert.match(prompt, /Native shell is the default/);
    assert.match(prompt, /RTK pre-rewrite or guaranteed failure compression/);
    assert.doesNotMatch(prompt, /cave__bash also fine/);
    ok("prompt shows explicit file_path + old_string/new_string");
  }

  // 7. Strict missing-target errors are actionable and value-free.
  {
    const { hooks } = await setupV2("strict", "strict-missing-target");
    const before = hook(hooks, "tool:execute.before");

    let editError = null;
    try {
      await before({
        tool: "edit",
        input: { oldString: "SECRET_OLD_VALUE", newString: "SECRET_NEW_VALUE" },
      });
    } catch (error) {
      editError = error;
    }
    assert.ok(editError instanceof Error);
    assert.match(editError.message, /edit target missing/i);
    assert.match(editError.message, /file_path/);
    assert.match(editError.message, /cave__edit/);
    assert.doesNotMatch(editError.message, /SECRET_OLD_VALUE|SECRET_NEW_VALUE/);

    let writeError = null;
    try {
      await before({ tool: "write", input: { content: "SECRET_CONTENT_VALUE" } });
    } catch (error) {
      writeError = error;
    }
    assert.ok(writeError instanceof Error);
    assert.match(writeError.message, /write target missing/i);
    assert.match(writeError.message, /cave__write/);
    assert.doesNotMatch(writeError.message, /SECRET_CONTENT_VALUE/);

    // Actual native patch uses patchText, not a top-level path. Strict mode
    // must not expand the edit guard into a misleading patch error.
    await before({ tool: "patch", input: { patchText: "*** Begin Patch\n*** End Patch" } });

    // Enforce must not blindly block a native edit that still carries a target.
    const enforced = await setupV2("enforce", "enforce-native-edit");
    await hook(enforced.hooks, "tool:execute.before")({
      tool: "edit",
      input: { path: "/tmp/target.txt", oldString: "a", newString: "b" },
    });
    ok("strict missing-target errors are actionable, value-free, and patch-safe");
  }

  // Explicit off must disable guards and feedback, not fall back to enforce.
  {
    const { hooks } = await setupV2("enforce", "explicit-off");
    await hook(hooks, "session:prompt")({ text: "/cave-tools off" });
    await hook(hooks, "tool:execute.before")({ tool: "read", input: { path: "/unused" } });
    await hook(hooks, "tool:execute.before")({ tool: "edit", input: {} });
    const event = { system: [], tools: { edit: definition(), read: definition(), cave__edit: definition(), cave__read: definition() } };
    await hook(hooks, "session:context")(event);
    assert.equal("edit" in event.tools, true);
    assert.equal(event.system.length, 0);
    const error = new Error('Invalid arguments for tool "edit":\n- path: Missing key\n\nArguments provided:\n{}\n\nUpdate the arguments and call the tool again.');
    const original = error.message;
    await hook(hooks, "tool:execute.after")({ tool: "edit", status: "error", error });
    assert.equal(error.message, original, "off preserves native feedback");
    await hook(hooks, "session:prompt")({ text: "/cave-tools enforce" });
    await hook(hooks, "session:context")(event);
    assert.equal("edit" in event.tools, false);
    await assert.rejects(async () => hook(hooks, "tool:execute.before")({ tool: "read", input: {} }), /Use cave__read/);
    ok("explicit off and reactivation preserve complete mode semantics");
  }


  // 8. Compact only recognized host input-validation errors.
  {
    const { hooks } = await setupV2("enforce", "compact-errors");
    const after = hook(hooks, "tool:execute.after");
    class ToolError extends Error {
      constructor(message) {
        super(message);
        this.name = "Tool.Error";
        this.type = "tool";
      }
    }
    const sentinel = "sk-ant-SENTINEL-0123456789abcdef";
    const huge = "x".repeat(100000);
    const payload = JSON.stringify({
      path: "/tmp/" + sentinel,
      oldString: huge,
      newString: "y",
    });
    const originalMessage =
      'Invalid arguments for tool "edit":\n- path: Missing key\n\nArguments provided:\n' +
      payload +
      "\n\nUpdate the arguments and call the tool again.";
    const original = new ToolError(originalMessage);
    const input = { path: "/tmp/" + sentinel, oldString: huge };
    const event = { status: "error", tool: "edit", error: original, input };
    await after(event);

    assert.equal(event.error, original, "error identity preserved");
    assert.equal(event.error.constructor, ToolError, "error class preserved");
    assert.equal(event.error.name, "Tool.Error");
    assert.equal(event.error.type, "tool");
    assert.equal(event.status, "error", "event status preserved");
    assert.equal(event.input, input, "input object untouched");
    assert.ok(event.error.message.startsWith('Invalid arguments for tool "edit":'));
    assert.match(event.error.message, /path: Missing key/);
    assert.match(event.error.message, /cave__edit/);
    assert.match(event.error.message, /file_path/);
    assert.doesNotMatch(event.error.message, /Arguments provided/);
    assert.doesNotMatch(event.error.message, new RegExp(sentinel));
    assert.doesNotMatch(event.error.message, /x{100}/);
    assert.ok(event.error.message.length < 600, "compact error stays bounded");

    const genericMessage =
      'Invalid arguments for tool "edit":\n- oldString: Expected string, received ' +
      sentinel +
      "\n\nArguments provided:\n" +
      JSON.stringify({ oldString: sentinel }) +
      "\n\nUpdate the arguments and call the tool again.";
    const generic = new ToolError(genericMessage);
    await after({ status: "error", tool: "edit", error: generic });
    assert.match(generic.message, /oldString: Expected string/);
    assert.doesNotMatch(generic.message, new RegExp(sentinel));

    const writeMessage =
      'Invalid arguments for tool "write":\n- path: Missing key\n\nArguments provided:\n' +
      JSON.stringify({ path: sentinel }) +
      "\n\nUpdate the arguments and call the tool again.";
    const writeError = new ToolError(writeMessage);
    await after({ status: "error", tool: "write", error: writeError });
    assert.match(writeError.message, /cave__write/);
    assert.match(writeError.message, /file_path/);
    assert.doesNotMatch(writeError.message, new RegExp(sentinel));

    const denied = new Error("permission denied: " + sentinel);
    const deniedMessage = denied.message;
    await after({ status: "error", tool: "edit", error: denied });
    assert.equal(denied.message, deniedMessage, "non-schema failure passes through");

    const completedError = new ToolError(originalMessage);
    await after({ status: "completed", tool: "edit", error: completedError });
    assert.equal(completedError.message, originalMessage, "completed events untouched");
    ok("compact validation errors preserve identity/status and never echo payloads");
  }

  // Unknown argument keys can themselves contain secrets; syntax is not an allowlist.
  {
    const { hooks } = await setupV2("enforce", "secret-field-names");
    const after = hook(hooks, "tool:execute.after");
    const secret = "PRIVATE_FIELD_NAME_938462";
    const body = `- ${secret}: Expected string, received ${secret}\n` +
      `- edits[1].${secret}: Unrecognized key\n` +
      `- edits[2].old_string: Expected string, received required ${secret}`;
    const original = new Error('Invalid arguments for tool "edit":\n' + body +
      '\n\nArguments provided:\n' + "x".repeat(5000) +
      '\n\nUpdate the arguments and call the tool again.');
    await after({ status: "error", tool: "edit", error: original });
    assert.doesNotMatch(original.message, new RegExp(secret));
    assert.match(original.message, /argument: Expected string/);
    assert.match(original.message, /edits\[2\]\.old_string: Expected string/);
    assert.doesNotMatch(original.message, /old_string: Missing key/);
    const frozen = Object.freeze(new Error('Invalid arguments for tool "edit":\n- path: Missing key\n\nArguments provided:\n{}\n\nUpdate the arguments and call the tool again.'));
    const frozenMessage = frozen.message;
    await after({ status: "error", tool: "edit", error: frozen });
    assert.equal(frozen.message, frozenMessage, "read-only errors retain their original feedback");
    assert.ok(Object.isFrozen(frozen), "read-only foreign errors are never rewrapped");
    ok("compact errors allowlist field names and anchor safe reasons");
  }


  // Hide native read only when its replacement is offered. Image passthrough stays for visible read.
  {
    const readDefinition = () => ({
      description: "Read a file from the local filesystem",
      input: { type: "object", properties: { path: { type: "string", minLength: 1 } } },
    });
    const { hooks } = await setupV2("enforce", "read-hide");
    const original = readDefinition();
    const snapshot = structuredClone(original);
    const tools = {
      read: original,
      "mcp__cave-tools__cave__read": definition(),
      grep: definition(),
      "cave-tools_cave__grep": definition(),
    };
    const event = { system: [], tools };
    await hook(hooks, "session:context")(event);
    assert.equal("read" in tools, false);
    assert.equal("grep" in tools, false);
    assert.equal("mcp__cave-tools__cave__read" in tools, true);
    assert.deepEqual(original, snapshot, "hiding read does not mutate the shared definition");
    assert.match(textOf(event.system), /cave__read, not read/);
    const before = hook(hooks, "tool:execute.before");
    const early = await setupV2("enforce", "read-before-replacement");
    await hook(early.hooks, "session:context")({ system: [], tools: { read: definition(), edit: definition() } });
    await hook(early.hooks, "tool:execute.before")({ tool: "read", input: { path: "/tmp/notes.txt" } });
    await before({ tool: "read", input: { path: "/tmp/diagram.PNG" } });
    await before({ tool: "read", input: { file_path: "/tmp/spec.pdf" } });
    await before({ tool: "read", input: { path: "/tmp/icon.svg" } });
    await assert.rejects(async () => before({ tool: "read", input: { path: "/tmp/notes.txt" } }), /cave__read/);
    await assert.rejects(async () => before({ tool: "read", input: { path: "/tmp/diagram.png.txt" } }), /cave__read/);

    const absent = readDefinition();
    const absentTools = { read: absent, "cave-tools_cave__read": null };
    await hook(hooks, "session:context")({ system: [], tools: absentTools });
    assert.equal(absentTools.read, absent);
    assert.equal(absentTools.read.description, "Read a file from the local filesystem");

    const hint = await setupV2("hint", "read-hide-hint");
    const hintRead = readDefinition();
    const hintTools = { read: hintRead, cave__read: definition() };
    await hook(hint.hooks, "session:context")({ system: [], tools: hintTools });
    assert.equal(hintTools.read, hintRead);
    await hook(hint.hooks, "tool:execute.before")({ tool: "read", input: { path: "/tmp/notes.txt" } });
    ok("native read hides only beside cave__read; visible read still passes images");
  }

  // Registry removal, not only the per-request tool map. Execution uses the registry.
  {
    const removed = [];
    const editor = {
      list: () => [
        { id: "read" }, { id: "edit" }, { id: "write" }, { id: "grep" },
        { id: "cave-tools_cave__read" }, { id: "cave__edit" },
      ],
      remove: (name) => removed.push(name),
    };
    const loaded = await loadPlugin("enforce", "registry-hide");
    const fake = fakeCtx();
    fake.ctx.tool.transform = async (callback) => {
      callback(editor);
      return { dispose() {} };
    };
    await loaded.mod.default.setup(fake.ctx);
    assert.deepEqual(removed.slice().sort(), ["edit", "read"]);
    const hintRemoved = [];
    const hint = await loadPlugin("hint", "registry-hint");
    const hintFake = fakeCtx();
    hintFake.ctx.tool.transform = async (callback) => {
      callback({ list: editor.list, remove: (name) => hintRemoved.push(name) });
      return { dispose() {} };
    };
    await hint.mod.default.setup(hintFake.ctx);
    assert.deepEqual(hintRemoved, []);
    ok("registry transform removes natives only when their Cave replacement is listed");
  }

  // 9. V1 compatibility remains; filtering is V2-only.
  {
    const strict = await loadPlugin("strict", "v1-strict");
    const strictHooks = await strict.mod.CaveToolsPlugin({});
    assert.equal(typeof strictHooks["tool.execute.before"], "function");
    assert.equal(strictHooks["session.context"], undefined);
    let missing = null;
    try {
      await strictHooks["tool.execute.before"](
        { tool: "edit" },
        { args: { oldString: "SECRET_V1_OLD", newString: "SECRET_V1_NEW" } },
      );
    } catch (error) {
      missing = error;
    }
    assert.ok(missing instanceof Error);
    assert.match(missing.message, /edit target missing/i);
    assert.match(missing.message, /cave__edit/);
    assert.doesNotMatch(missing.message, /SECRET_V1_OLD|SECRET_V1_NEW/);

    const enforce = await loadPlugin("enforce", "v1-enforce");
    const enforceHooks = await enforce.mod.CaveToolsPlugin({});
    let readError = null;
    try {
      await enforceHooks["tool.execute.before"](
        { tool: "read" },
        { args: { file_path: "/tmp/target.txt" } },
      );
    } catch (error) {
      readError = error;
    }
    assert.ok(readError instanceof Error, "V1 enforce still blocks read");
    await enforceHooks["tool.execute.before"](
      { tool: "edit" },
      { args: { path: "/tmp/target.txt", oldString: "a", newString: "b" } },
    );
    await enforceHooks["tool.execute.before"](
      { tool: "cave-tools_cave__read" },
      { args: { file_path: "/tmp/target.txt" } },
    );
    ok("V1 compatibility remains; no V1 filtering claim");
  }

  console.log(`\n${pass} OpenCode invocation tests passed`);
} finally {
  try {
    rmSync(scratch, { recursive: true, force: true });
  } catch (error) {
    console.error(`cleanup failed: ${error.message}`);
  }
}
