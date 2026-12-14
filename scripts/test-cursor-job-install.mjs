#!/usr/bin/env node
// Isolated fixture tests for Cursor CLI job hook install/uninstall. Every
// fixture uses a temporary HOME; no live Cursor config is read or written.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const INSTALLER = join(ROOT, "scripts", "install-agent-instructions.mjs");
const REMOVER = join(ROOT, "scripts", "remove-agent-instructions.mjs");
const JOB_SCRIPT = join(ROOT, "scripts", "cursor-job-notify.mjs");
const fixtures = [];

function fixtureRoot() {
  const preferred = process.platform === "linux" ? join("/tmp", "opencode") : tmpdir();
  let root;
  try {
    mkdirSync(preferred, { recursive: true, mode: 0o700 });
    root = mkdtempSync(join(preferred, "cave-cursor-install-"));
  } catch {
    root = mkdtempSync(join(tmpdir(), "cave-cursor-install-"));
  }
  fixtures.push(root);
  return root;
}

function makeHome() {
  const home = fixtureRoot();
  const bin = join(home, "bin");
  mkdirSync(bin, { recursive: true });
  for (const tool of ["rg", "fd"]) {
    const target = join(bin, tool);
    writeFileSync(target, "#!/bin/sh\nexit 0\n");
    chmodSync(target, 0o755);
  }
  mkdirSync(join(home, ".cursor"), { recursive: true });
  return { home, bin };
}

function runScript(script, home, bin, args) {
  const env = { ...process.env };
  env.HOME = home;
  env.USERPROFILE = home;
  env.PATH = bin;
  env.XDG_CONFIG_HOME = join(home, ".config");
  env.CLAUDE_CONFIG_DIR = join(home, ".claude");
  env.CAVE_TOOLS_DATA_DIR = join(home, "data");
  const res = spawnSync(process.execPath, [script, ...args], {
    cwd: home,
    env,
    encoding: "utf8",
    timeout: 30000,
  });
  if (res.error) throw res.error;
  return res;
}

function expectedCommand(home) {
  return `"${join(home, ".local", "bin", "cave-node")}" "${JOB_SCRIPT}"`;
}

function jobEntries(parsed, ref = "cursor-job-notify.mjs") {
  const found = [];
  const visit = (event, entries) => {
    if (!Array.isArray(entries)) return;
    for (const entry of entries) {
      if (!entry || typeof entry !== "object") continue;
      if (Array.isArray(entry.hooks)) {
        for (const handler of entry.hooks) {
          if (typeof handler?.command === "string" && handler.command.includes(ref)) {
            found.push({ event, handler, group: entry });
          }
        }
      } else if (typeof entry.command === "string" && entry.command.includes(ref)) {
        found.push({ event, handler: entry });
      }
    }
  };
  for (const [event, entries] of Object.entries(parsed.hooks || {})) visit(event, entries);
  return found;
}

function testFreshInstallAndIdempotence() {
  const { home, bin } = makeHome();
  const hooksPath = join(home, ".cursor", "hooks.json");
  const first = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(first.status, 0, `${first.stderr}\n${first.stdout}`);
  assert.equal(existsSync(hooksPath), true, "hooks.json created");
  const parsed = JSON.parse(readFileSync(hooksPath, "utf8"));
  assert.equal(parsed.version, 1);
  assert.equal(parsed.hooks.postToolUse.length, 1);
  assert.equal(parsed.hooks.sessionStart.length, 1);
  const post = parsed.hooks.postToolUse[0];
  assert.deepEqual(post, { command: expectedCommand(home), timeout: 5 });
  assert.equal(Object.prototype.hasOwnProperty.call(post, "matcher"), false, "no matcher on postToolUse");
  assert.deepEqual(parsed.hooks.sessionStart[0], { command: expectedCommand(home), timeout: 5 });
  assert.equal(existsSync(join(home, ".local", "bin", "cave-node")), true, "launcher created in fixture HOME");

  const before = readFileSync(hooksPath, "utf8");
  const second = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(second.status, 0, `${second.stderr}\n${second.stdout}`);
  assert.equal(readFileSync(hooksPath, "utf8"), before, "second install byte-idempotent");
  assert.match(second.stdout, /unchanged:/);
  console.log("ok - Cursor installer creates postToolUse/sessionStart hooks and is idempotent");
}

function testMergeDryRunAndUninstallPreservesUnrelated() {
  const { home, bin } = makeHome();
  const hooksPath = join(home, ".cursor", "hooks.json");
  const pyPost = { command: "/usr/bin/python3 ~/.cursor/hooks/cave-tools.py postToolUse", matcher: "^(Shell|Read)$", timeout: 5 };
  const pyStart = { command: "/usr/bin/python3 ~/.cursor/hooks/cave-tools.py sessionStart", timeout: 5 };
  const userHooks = {
    version: 1,
    description: "user metadata",
    customRoot: { keep: true },
    hooks: {
      postToolUse: [
        pyPost,
        { command: "echo user-post", timeout: 10 },
        { command: '"node" "/old/scripts/cursor-job-notify.mjs" --old', timeout: 60 },
      ],
      sessionStart: [
        pyStart,
        { command: "bash /home/user/herdr-agent-state.sh session" },
        { hooks: [{ command: '"node" "/old/scripts/cursor-job-notify.mjs"' }, { command: "echo grouped-user" }] },
      ],
      stop: [{ command: "echo stop" }],
    },
  };
  writeFileSync(hooksPath, `${JSON.stringify(userHooks, null, 2)}\n`);
  const before = readFileSync(hooksPath, "utf8");

  const dry = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--dry-run"]);
  assert.equal(dry.status, 0, `${dry.stderr}\n${dry.stdout}`);
  assert.equal(readFileSync(hooksPath, "utf8"), before, "dry-run leaves hooks.json unchanged");
  assert.equal(existsSync(`${hooksPath}.bak`), false, "dry-run creates no backup");
  const dryAgain = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--dry-run"]);
  assert.equal(dryAgain.status, 0, `${dryAgain.stderr}\n${dryAgain.stdout}`);
  assert.equal(readFileSync(hooksPath, "utf8"), before, "repeated dry-run writes nothing");

  const first = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(first.status, 0, `${first.stderr}\n${first.stdout}`);
  const parsed = JSON.parse(readFileSync(hooksPath, "utf8"));
  assert.equal(parsed.description, "user metadata");
  assert.deepEqual(parsed.customRoot, { keep: true });
  assert.deepEqual(parsed.hooks.postToolUse[0], pyPost, "existing cave-tools.py postToolUse preserved");
  assert.deepEqual(parsed.hooks.postToolUse[1], { command: "echo user-post", timeout: 10 });
  assert.deepEqual(parsed.hooks.sessionStart[0], pyStart, "existing cave-tools.py sessionStart preserved");
  assert.deepEqual(parsed.hooks.sessionStart[1], { command: "bash /home/user/herdr-agent-state.sh session" });
  assert.equal(parsed.hooks.stop[0].command, "echo stop");

  const postOwn = jobEntries(parsed).filter((entry) => entry.event === "postToolUse");
  const startOwn = jobEntries(parsed).filter((entry) => entry.event === "sessionStart");
  assert.equal(postOwn.length, 1, "exactly one postToolUse job hook");
  assert.equal(startOwn.length, 1, "exactly one sessionStart job hook");
  assert.deepEqual(postOwn[0].handler, { command: expectedCommand(home), timeout: 5 });
  assert.equal(postOwn[0].handler.matcher, undefined, "postToolUse has no matcher");
  assert.deepEqual(startOwn[0].handler, { command: expectedCommand(home), timeout: 5 });
  assert.ok(parsed.hooks.sessionStart.some((entry) => Array.isArray(entry.hooks)
    && entry.hooks.some((handler) => handler.command === "echo grouped-user")), "unrelated sessionStart group preserved");
  assert.ok(!JSON.stringify(parsed).includes("--old"), "stale job hook replaced");

  const afterFirst = readFileSync(hooksPath, "utf8");
  const second = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(second.status, 0, `${second.stderr}\n${second.stdout}`);
  assert.equal(readFileSync(hooksPath, "utf8"), afterFirst, "merge install is byte-idempotent");

  const uninstallDry = runScript(REMOVER, home, bin, ["--agent", "cursor", "--dry-run"]);
  assert.equal(uninstallDry.status, 0, `${uninstallDry.stderr}\n${uninstallDry.stdout}`);
  assert.equal(readFileSync(hooksPath, "utf8"), afterFirst, "uninstall dry-run leaves file unchanged");

  const removed = runScript(REMOVER, home, bin, ["--agent", "cursor"]);
  assert.equal(removed.status, 0, `${removed.stderr}\n${removed.stdout}`);
  const finalText = readFileSync(hooksPath, "utf8");
  const finalParsed = JSON.parse(finalText);
  assert.ok(!finalText.includes("cursor-job-notify.mjs"), "Cursor job hooks removed");
  assert.equal(finalParsed.description, "user metadata");
  assert.deepEqual(finalParsed.customRoot, { keep: true });
  assert.deepEqual(finalParsed.hooks.postToolUse, [
    pyPost,
    { command: "echo user-post", timeout: 10 },
  ]);
  assert.ok(finalParsed.hooks.sessionStart.some((entry) => entry.command === pyStart.command),
    "existing cave-tools.py sessionStart preserved after uninstall");
  assert.ok(finalParsed.hooks.sessionStart.some((entry) => Array.isArray(entry.hooks)
    && entry.hooks.some((handler) => handler.command === "echo grouped-user")), "unrelated group stays");
  assert.equal(finalParsed.hooks.stop[0].command, "echo stop");
  console.log("ok - Cursor merge, dry-run, and uninstall preserve unrelated hooks");
}

function testRemovesOurOnlyFile() {
  const { home, bin } = makeHome();
  const hooksPath = join(home, ".cursor", "hooks.json");
  const installed = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(installed.status, 0, `${installed.stderr}\n${installed.stdout}`);
  const removed = runScript(REMOVER, home, bin, ["--agent", "cursor"]);
  assert.equal(removed.status, 0, `${removed.stderr}\n${removed.stdout}`);
  assert.equal(existsSync(hooksPath), false, "our-only hooks.json removed");
  console.log("ok - Cursor uninstall removes our-only hooks.json");
}

function testMalformedJsonFailsSafe() {
  const { home, bin } = makeHome();
  const hooksPath = join(home, ".cursor", "hooks.json");
  const malformed = '{"version":1,"hooks":{"postToolUse":[not-json';
  writeFileSync(hooksPath, malformed);
  const install = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(install.status, 0, `${install.stderr}\n${install.stdout}`);
  assert.equal(readFileSync(hooksPath, "utf8"), malformed, "installer preserves malformed JSON");
  assert.equal(existsSync(`${hooksPath}.bak`), false, "failed parse creates no backup");
  const remove = runScript(REMOVER, home, bin, ["--agent", "cursor"]);
  assert.equal(remove.status, 0, `${remove.stderr}\n${remove.stdout}`);
  assert.equal(readFileSync(hooksPath, "utf8"), malformed, "remover preserves malformed JSON");
  console.log("ok - malformed Cursor hooks.json is left unchanged");
}

try {
  testFreshInstallAndIdempotence();
  testMergeDryRunAndUninstallPreservesUnrelated();
  testRemovesOurOnlyFile();
  testMalformedJsonFailsSafe();
  console.log("cursor job install tests passed");
} finally {
  for (const root of fixtures) {
    try {
      rmSync(root, { recursive: true, force: true });
    } catch {
      // Best-effort temp cleanup.
    }
  }
}
