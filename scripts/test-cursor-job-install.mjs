#!/usr/bin/env node
// Isolated fixture tests for Cursor CLI job hook install/uninstall. Every
// fixture uses a temporary HOME; no live Cursor config is read or written.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import {
  CURSOR_DISCIPLINE_LEGACY_FRONTMATTER,
  CURSOR_DISCIPLINE_MARKER,
  CURSOR_RULES_MARKER,
  buildManagedCursorRule,
} from "./cursor-rule.mjs";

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

function makeHome(label) {
  const root = fixtureRoot();
  const home = label ? join(root, label) : root;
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
  assert.equal(parsed.hooks.beforeSubmitPrompt.length, 1);
  assert.equal(parsed.hooks.sessionStart.length, 1);
  const post = parsed.hooks.postToolUse[0];
  assert.deepEqual(post, { command: expectedCommand(home), timeout: 5 });
  assert.equal(Object.prototype.hasOwnProperty.call(post, "matcher"), false, "no matcher on postToolUse");
  const beforeSubmit = parsed.hooks.beforeSubmitPrompt[0];
  assert.deepEqual(beforeSubmit, { command: expectedCommand(home), timeout: 5 });
  assert.equal(Object.prototype.hasOwnProperty.call(beforeSubmit, "matcher"), false, "no matcher on beforeSubmitPrompt");
  assert.deepEqual(parsed.hooks.sessionStart[0], { command: expectedCommand(home), timeout: 5 });
  assert.equal(existsSync(join(home, ".local", "bin", "cave-node")), true, "launcher created in fixture HOME");

  const before = readFileSync(hooksPath, "utf8");
  const second = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(second.status, 0, `${second.stderr}\n${second.stdout}`);
  assert.equal(readFileSync(hooksPath, "utf8"), before, "second install byte-idempotent");
  assert.match(second.stdout, /unchanged:/);
  console.log("ok - Cursor installer creates postToolUse/beforeSubmitPrompt/sessionStart hooks and is idempotent");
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
      beforeSubmitPrompt: [
        { command: "echo user-before-prompt", timeout: 10 },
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

  assert.deepEqual(parsed.hooks.beforeSubmitPrompt[0], { command: "echo user-before-prompt", timeout: 10 }, "existing user beforeSubmitPrompt preserved");
  const postOwn = jobEntries(parsed).filter((entry) => entry.event === "postToolUse");
  const promptOwn = jobEntries(parsed).filter((entry) => entry.event === "beforeSubmitPrompt");
  const startOwn = jobEntries(parsed).filter((entry) => entry.event === "sessionStart");
  assert.equal(postOwn.length, 1, "exactly one postToolUse job hook");
  assert.equal(promptOwn.length, 1, "exactly one beforeSubmitPrompt job hook");
  assert.equal(startOwn.length, 1, "exactly one sessionStart job hook");
  assert.deepEqual(postOwn[0].handler, { command: expectedCommand(home), timeout: 5 });
  assert.equal(postOwn[0].handler.matcher, undefined, "postToolUse has no matcher");
  assert.deepEqual(promptOwn[0].handler, { command: expectedCommand(home), timeout: 5 });
  assert.equal(promptOwn[0].handler.matcher, undefined, "beforeSubmitPrompt has no matcher");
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
  assert.deepEqual(finalParsed.hooks.beforeSubmitPrompt, [
    { command: "echo user-before-prompt", timeout: 10 },
  ], "existing user beforeSubmitPrompt preserved after uninstall");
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

function legacyDisciplineContent() {
  const body = readFileSync(join(ROOT, "rules", "cave-discipline.md"), "utf8").trimEnd() + "\n";
  return `${CURSOR_DISCIPLINE_LEGACY_FRONTMATTER}<!-- cave-discipline-begin -->\n${body}<!-- cave-discipline-end -->\n`;
}

function testCursorRulesFreshInstallAndDisciplineOptional() {
  const { home, bin } = makeHome();
  const rulesDir = join(home, ".cursor", "rules");
  const rulesPath = join(rulesDir, "cave-tools.mdc");
  const discPath = join(rulesDir, "cave-discipline.mdc");
  const first = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(first.status, 0, `${first.stderr}\n${first.stdout}`);
  assert.equal(existsSync(rulesPath), true, "cave-tools.mdc always installed");
  const content = readFileSync(rulesPath, "utf8");
  assert.equal(content.startsWith("---\n"), true, "frontmatter starts file");
  const frontmatter = content.slice(4, content.indexOf("\n---\n", 4));
  assert.match(frontmatter, /^alwaysApply: true$/m, "valid alwaysApply frontmatter");
  assert.match(content, /<!-- cave-tools-managed: cursor-rules -->/);
  assert.match(content, /postToolUse\/sessionStart/, "Cursor receives its own notification guidance");
  assert.match(content, /<!-- cave-tools-digest: sha256:[0-9a-f]{64} -->/);
  assert.match(content, /<!-- cave-tools-begin -->\n# Cave Tools MCP/);
  assert.match(content, /<!-- cave-tools-end -->/);
  assert.equal(existsSync(discPath), false, "discipline not installed without flag");

  const second = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(second.status, 0, `${second.stderr}\n${second.stdout}`);
  assert.equal(readFileSync(rulesPath, "utf8"), content, "rules install byte-idempotent");
  assert.match(second.stdout, /unchanged:.*cave-tools\.mdc/);

  const extra = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
  assert.equal(extra.status, 0, `${extra.stderr}\n${extra.stdout}`);
  assert.equal(readFileSync(rulesPath, "utf8"), content, "extra rules leave cave-tools.mdc unchanged");
  assert.equal(existsSync(discPath), true, "discipline installed with flag");
  const disc = readFileSync(discPath, "utf8");
  assert.match(disc, /^alwaysApply: true$/m);
  assert.match(disc, /<!-- cave-tools-managed: cursor-discipline -->/);
  assert.match(disc, /<!-- cave-tools-digest: sha256:[0-9a-f]{64} -->/);
  assert.match(disc, /<!-- cave-discipline-begin -->/);
  console.log("ok - Cursor rules fresh install, frontmatter, idempotence, optional discipline");
}

function testCursorRulesUpgradeOwnedAndDryRun() {
  const { home, bin } = makeHome();
  const rulesDir = join(home, ".cursor", "rules");
  const rulesPath = join(rulesDir, "cave-tools.mdc");
  mkdirSync(rulesDir, { recursive: true });
  const marker = CURSOR_RULES_MARKER;
  const frontmatter = "---\ndescription: Old cave rules\nglobs: \"**/*\"\nalwaysApply: true\n---\n\n";
  const oldBlock = "<!-- cave-tools-begin -->\n# Old Cave Tools\n<!-- cave-tools-end -->\n";
  const oldContent = buildManagedCursorRule(frontmatter, marker, oldBlock);
  writeFileSync(rulesPath, oldContent);

  const dry = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--dry-run"]);
  assert.equal(dry.status, 0, `${dry.stderr}\n${dry.stdout}`);
  assert.equal(readFileSync(rulesPath, "utf8"), oldContent, "upgrade dry-run leaves rule unchanged");
  assert.equal(existsSync(`${rulesPath}.bak`), false, "dry-run creates no backup");
  assert.match(dry.stdout, /dry-run: would update.*cave-tools\.mdc/);

  const upgraded = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(upgraded.status, 0, `${upgraded.stderr}\n${upgraded.stdout}`);
  const next = readFileSync(rulesPath, "utf8");
  assert.equal(next.includes("# Old Cave Tools"), false, "old owned rule replaced");
  assert.match(next, /<!-- cave-tools-begin -->\n# Cave Tools MCP/);
  assert.equal(readFileSync(`${rulesPath}.bak`, "utf8"), oldContent, "upgrade backs up old rule");
  assert.match(upgraded.stdout, /updated:.*cave-tools\.mdc/);
  console.log("ok - Cursor rules upgrade replaces owned unmodified file and honors dry-run");
}

function testCursorRulesUninstallIdempotentAndDiscipline() {
  const { home, bin } = makeHome();
  const rulesDir = join(home, ".cursor", "rules");
  const rulesPath = join(rulesDir, "cave-tools.mdc");
  const discPath = join(rulesDir, "cave-discipline.mdc");
  const installed = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
  assert.equal(installed.status, 0, `${installed.stderr}\n${installed.stdout}`);
  const rulesBefore = readFileSync(rulesPath, "utf8");
  const discBefore = readFileSync(discPath, "utf8");

  const dry = runScript(REMOVER, home, bin, ["--agent", "cursor", "--dry-run"]);
  assert.equal(dry.status, 0, `${dry.stderr}\n${dry.stdout}`);
  assert.equal(readFileSync(rulesPath, "utf8"), rulesBefore, "uninstall dry-run keeps cave-tools.mdc");
  assert.equal(readFileSync(discPath, "utf8"), discBefore, "uninstall dry-run keeps discipline");
  assert.equal(existsSync(`${rulesPath}.bak`), false, "uninstall dry-run creates no backup");

  const first = runScript(REMOVER, home, bin, ["--agent", "cursor"]);
  assert.equal(first.status, 0, `${first.stderr}\n${first.stdout}`);
  assert.equal(existsSync(rulesPath), false, "owned unmodified cave-tools.mdc removed");
  assert.equal(readFileSync(discPath, "utf8"), discBefore, "discipline kept without extra flag");
  const second = runScript(REMOVER, home, bin, ["--agent", "cursor"]);
  assert.equal(second.status, 0, `${second.stderr}\n${second.stdout}`);
  assert.equal(existsSync(rulesPath), false, "second uninstall idempotent");
  assert.equal(readFileSync(discPath, "utf8"), discBefore, "discipline still kept");

  const withExtra = runScript(REMOVER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
  assert.equal(withExtra.status, 0, `${withExtra.stderr}\n${withExtra.stdout}`);
  assert.equal(existsSync(discPath), false, "discipline removed with extra flag");
  const third = runScript(REMOVER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
  assert.equal(third.status, 0, `${third.stderr}\n${third.stdout}`);
  console.log("ok - Cursor rules uninstall is owned, dry-run safe, idempotent, discipline preserved by default");
}

function testCursorDisciplineLegacyExactOnly() {
  const legacy = legacyDisciplineContent();
  {
    const { home, bin } = makeHome();
    const rulesDir = join(home, ".cursor", "rules");
    const discPath = join(rulesDir, "cave-discipline.mdc");
    mkdirSync(rulesDir, { recursive: true });
    writeFileSync(discPath, legacy);
    const dry = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--with-extra-rules", "--dry-run"]);
    assert.equal(dry.status, 0, `${dry.stderr}\n${dry.stdout}`);
    assert.equal(readFileSync(discPath, "utf8"), legacy, "legacy discipline dry-run leaves file unchanged");
    assert.equal(existsSync(`${discPath}.bak`), false, "legacy dry-run creates no backup");
    assert.match(dry.stdout, /dry-run: would update.*cave-discipline\.mdc/);
    const upgraded = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
    assert.equal(upgraded.status, 0, `${upgraded.stderr}\n${upgraded.stdout}`);
    const next = readFileSync(discPath, "utf8");
    assert.equal(next.includes(CURSOR_DISCIPLINE_MARKER), true, "legacy discipline upgraded to managed file");
    assert.match(next, /<!-- cave-tools-digest: sha256:[0-9a-f]{64} -->/);
    assert.equal(readFileSync(`${discPath}.bak`, "utf8"), legacy, "legacy upgrade backs up old file");
  }
  {
    const { home, bin } = makeHome();
    const rulesDir = join(home, ".cursor", "rules");
    const discPath = join(rulesDir, "cave-discipline.mdc");
    mkdirSync(rulesDir, { recursive: true });
    writeFileSync(discPath, legacy);
    const dry = runScript(REMOVER, home, bin, ["--agent", "cursor", "--with-extra-rules", "--dry-run"]);
    assert.equal(dry.status, 0, `${dry.stderr}\n${dry.stdout}`);
    assert.equal(readFileSync(discPath, "utf8"), legacy, "legacy removal dry-run leaves file unchanged");
    assert.equal(existsSync(`${discPath}.bak`), false, "legacy removal dry-run creates no backup");
    const removed = runScript(REMOVER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
    assert.equal(removed.status, 0, `${removed.stderr}\n${removed.stdout}`);
    assert.equal(existsSync(discPath), false, "exact legacy discipline removed");
    assert.equal(readFileSync(`${discPath}.bak`, "utf8"), legacy, "legacy removal backs up old file");
  }
  {
    const { home, bin } = makeHome();
    const rulesDir = join(home, ".cursor", "rules");
    const discPath = join(rulesDir, "cave-discipline.mdc");
    mkdirSync(rulesDir, { recursive: true });
    const modified = `${legacy}\nuser edit\n`;
    writeFileSync(discPath, modified);
    const installed = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
    assert.equal(installed.status, 0, `${installed.stderr}\n${installed.stdout}`);
    assert.equal(readFileSync(discPath, "utf8"), modified, "modified legacy discipline preserved on install");
    const removed = runScript(REMOVER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
    assert.equal(removed.status, 0, `${removed.stderr}\n${removed.stdout}`);
    assert.equal(readFileSync(discPath, "utf8"), modified, "modified legacy discipline preserved on removal");
  }
  console.log("ok - Cursor legacy discipline upgrades/removes only exact shipped output, preserves modified");
}

function testCursorRulesPreserveUserAndSymlink() {
  {
    const { home, bin } = makeHome();
    const rulesDir = join(home, ".cursor", "rules");
    const rulesPath = join(rulesDir, "cave-tools.mdc");
    mkdirSync(rulesDir, { recursive: true });
    mkdirSync(rulesPath);
    const installed = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
    assert.equal(installed.status, 0, `${installed.stderr}\n${installed.stdout}`);
    assert.equal(lstatSync(rulesPath).isDirectory(), true, "directory rule path not read or overwritten");
    const removed = runScript(REMOVER, home, bin, ["--agent", "cursor"]);
    assert.equal(removed.status, 0, `${removed.stderr}\n${removed.stdout}`);
    assert.equal(lstatSync(rulesPath).isDirectory(), true, "directory rule path not removed");
  }
  {
    const { home, bin } = makeHome();
    const rulesDir = join(home, ".cursor", "rules");
    const rulesPath = join(rulesDir, "cave-tools.mdc");
    mkdirSync(rulesDir, { recursive: true });
    writeFileSync(rulesPath, "# User custom rules\n");
    const installed = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
    assert.equal(installed.status, 0, `${installed.stderr}\n${installed.stdout}`);
    assert.equal(readFileSync(rulesPath, "utf8"), "# User custom rules\n", "unrelated file preserved on install");
    assert.equal(existsSync(`${rulesPath}.bak`), false, "unrelated file not backed up/overwritten");
    const removed = runScript(REMOVER, home, bin, ["--agent", "cursor"]);
    assert.equal(removed.status, 0, `${removed.stderr}\n${removed.stdout}`);
    assert.equal(readFileSync(rulesPath, "utf8"), "# User custom rules\n", "unrelated file preserved on uninstall");
  }
  {
    const { home, bin } = makeHome();
    const rulesDir = join(home, ".cursor", "rules");
    const rulesPath = join(rulesDir, "cave-tools.mdc");
    const discPath = join(rulesDir, "cave-discipline.mdc");
    const installed = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
    assert.equal(installed.status, 0, `${installed.stderr}\n${installed.stdout}`);
    writeFileSync(rulesPath, `${readFileSync(rulesPath, "utf8")}\nuser edit\n`);
    writeFileSync(discPath, `${readFileSync(discPath, "utf8")}\nuser discipline edit\n`);
    const rulesEdited = readFileSync(rulesPath, "utf8");
    const discEdited = readFileSync(discPath, "utf8");
    const reinstall = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
    assert.equal(reinstall.status, 0, `${reinstall.stderr}\n${reinstall.stdout}`);
    assert.equal(readFileSync(rulesPath, "utf8"), rulesEdited, "modified rule preserved on install");
    assert.equal(readFileSync(discPath, "utf8"), discEdited, "modified discipline preserved on install");
    const removed = runScript(REMOVER, home, bin, ["--agent", "cursor", "--with-extra-rules"]);
    assert.equal(removed.status, 0, `${removed.stderr}\n${removed.stdout}`);
    assert.equal(readFileSync(rulesPath, "utf8"), rulesEdited, "modified rule preserved on uninstall");
    assert.equal(readFileSync(discPath, "utf8"), discEdited, "modified discipline preserved on uninstall");
  }
  {
    const { home, bin } = makeHome();
    const rulesDir = join(home, ".cursor", "rules");
    const target = join(home, "target.txt");
    const rulesPath = join(rulesDir, "cave-tools.mdc");
    mkdirSync(rulesDir, { recursive: true });
    writeFileSync(target, "target untouched\n");
    symlinkSync(target, rulesPath);
    const installed = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
    assert.equal(installed.status, 0, `${installed.stderr}\n${installed.stdout}`);
    assert.equal(lstatSync(rulesPath).isSymbolicLink(), true, "symlink rule not overwritten");
    assert.equal(readFileSync(target, "utf8"), "target untouched\n", "symlink target untouched on install");
    const removed = runScript(REMOVER, home, bin, ["--agent", "cursor"]);
    assert.equal(removed.status, 0, `${removed.stderr}\n${removed.stdout}`);
    assert.equal(lstatSync(rulesPath).isSymbolicLink(), true, "symlink rule not removed");
    assert.equal(readFileSync(target, "utf8"), "target untouched\n", "symlink target untouched on uninstall");
  }
  console.log("ok - Cursor rules preserve unrelated, user-modified, and symlink paths");
}

function writeNodeFixture(filePath, major, version, marker) {
  mkdirSync(dirname(filePath), { recursive: true });
  const mark = marker ? `printf 'x\\n' > ${JSON.stringify(marker)}\n` : "";
  writeFileSync(filePath, `#!/bin/sh
${mark}if [ "$1" = "-p" ]; then
  echo ${major}
else
  echo ${version}
fi
`);
  chmodSync(filePath, 0o755);
}

function testCaveNodeLauncherResolution() {
  if (process.platform === "win32") {
    console.log("ok - cave-node launcher test skipped on win32");
    return;
  }
  const { home, bin } = makeHome("home with space");
  const launcher = join(home, ".local", "bin", "cave-node");
  const oldBin = join(home, "old node bin");
  writeNodeFixture(join(oldBin, "node"), 10, "v10.0.0");

  const dry = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--dry-run"]);
  assert.equal(dry.status, 0, `${dry.stderr}\n${dry.stdout}`);
  assert.equal(existsSync(launcher), false, "dry-run does not create cave-node");
  assert.match(dry.stdout, /dry-run: would create launcher .*cave-node/);
  const dryAgain = runScript(INSTALLER, home, bin, ["--agent", "cursor", "--dry-run"]);
  assert.equal(dryAgain.status, 0, `${dryAgain.stderr}\n${dryAgain.stdout}`);
  assert.equal(existsSync(launcher), false, "repeated dry-run does not create cave-node");

  const first = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(first.status, 0, `${first.stderr}\n${first.stdout}`);
  const installed = readFileSync(launcher, "utf8");
  const quotedExec = `'${process.execPath.replace(/'/g, `'\\''`)}'`;
  assert.ok(installed.startsWith("#!/bin/sh\n"), "cave-node is a POSIX sh shim");
  assert.ok(installed.includes(`INSTALL_NODE=${quotedExec}`), "captured execPath is shell-quoted");
  assert.equal(spawnSync("/bin/sh", ["-n", launcher], { encoding: "utf8" }).status, 0, "shim parses under /bin/sh");
  const second = runScript(INSTALLER, home, bin, ["--agent", "cursor"]);
  assert.equal(second.status, 0, `${second.stderr}\n${second.stdout}`);
  assert.equal(readFileSync(launcher, "utf8"), installed, "launcher install is byte-idempotent");

  const env = { HOME: home, PATH: `${oldBin}:${join(home, ".local", "bin")}:/usr/bin:/bin` };
  const run = spawnSync(launcher, ["-v"], { cwd: home, env, encoding: "utf8", timeout: 30000 });
  assert.equal(run.status, 0, `${run.stderr}\n${run.stdout}`);
  assert.equal(run.stdout.trim(), process.version, "ignores old PATH node and uses installed node");
  const major = Number(run.stdout.trim().replace(/^v/, "").split(".")[0]);
  assert.ok(Number.isFinite(major) && major >= 20, `cave-node requires node >=20, got ${run.stdout.trim()}`);

  // Prune the captured install node: absolute PATH fallback must skip relative,
  // working-directory, and self-referential nodes.
  const broken = join(home, ".local", "bin", "broken launcher");
  writeFileSync(broken, installed.replace(/^INSTALL_NODE=.*$/m, "INSTALL_NODE='/nonexistent/node'"));
  chmodSync(broken, 0o755);
  const validBin = join(home, "valid node bin");
  writeNodeFixture(join(validBin, "node"), 20, "v20.9.0");
  const relativeMarker = join(home, "relative.marker");
  writeNodeFixture(join(home, "relative node bin", "node"), 20, "v20.111.0", relativeMarker);
  const cwdMarker = join(home, "cwd.marker");
  writeNodeFixture(join(home, "node"), 20, "v20.333.0", cwdMarker);
  const selfDir = join(home, "self bin");
  mkdirSync(selfDir, { recursive: true });
  symlinkSync(broken, join(selfDir, "node"));
  const fallbackEnv = {
    HOME: home,
    PWD: home,
    PATH: `relative node bin:${home}:${selfDir}:${validBin}:/usr/bin:/bin`,
  };
  const fallback = spawnSync(broken, ["-v"], { cwd: home, env: fallbackEnv, encoding: "utf8", timeout: 30000 });
  assert.equal(fallback.status, 0, `${fallback.stderr}\n${fallback.stdout}`);
  assert.equal(fallback.stdout.trim(), "v20.9.0", "absolute PATH fallback selected; unsafe entries skipped");
  assert.equal(existsSync(relativeMarker), false, "relative PATH node rejected");
  assert.equal(existsSync(cwdMarker), false, "working-dir PATH node rejected");
  console.log("ok - cave-node resolves installed/PATH node, skips old/relative/cwd/self, dry-run and idempotent");
}

try {
  testFreshInstallAndIdempotence();
  testMergeDryRunAndUninstallPreservesUnrelated();
  testRemovesOurOnlyFile();
  testMalformedJsonFailsSafe();
  testCursorRulesFreshInstallAndDisciplineOptional();
  testCursorRulesUpgradeOwnedAndDryRun();
  testCursorRulesUninstallIdempotentAndDiscipline();
  testCursorDisciplineLegacyExactOnly();
  testCursorRulesPreserveUserAndSymlink();
  testCaveNodeLauncherResolution();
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
