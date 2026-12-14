#!/usr/bin/env node
// Dedicated tests for merge-safe Codex job hook removal in
// scripts/remove-agent-instructions.mjs. Every fixture uses an isolated temp
// HOME; nothing reads or writes the developer's live config.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const REMOVER = join(ROOT, "scripts", "remove-agent-instructions.mjs");

function fixtureRoot() {
  const preferred = process.platform === "linux" ? join("/tmp", "opencode") : tmpdir();
  try {
    mkdirSync(preferred, { recursive: true, mode: 0o700 });
    return mkdtempSync(join(preferred, "cave-job-uninstall-"));
  } catch {
    return mkdtempSync(join(tmpdir(), "cave-job-uninstall-"));
  }
}

function runRemover(home, extraArgs = []) {
  const env = { ...process.env, HOME: home, USERPROFILE: home, CAVE_TOOLS_DATA_DIR: join(home, "data") };
  return spawnSync(process.execPath, [REMOVER, "--agent", "codex", ...extraArgs], {
    cwd: ROOT,
    env,
    encoding: "utf8",
  });
}

function writeCodexFixture(home, hooks, config) {
  const codex = join(home, ".codex");
  mkdirSync(codex, { recursive: true });
  writeFileSync(join(codex, "config.toml"), config);
  writeFileSync(join(codex, "hooks.json"), `${JSON.stringify(hooks, null, 2)}\n`);
  writeFileSync(
    join(codex, "AGENTS.md"),
    "# User rules\n\nKeep me.\n\n<!-- cave-tools-begin -->\nold cave rules\n<!-- cave-tools-end -->\n"
  );
  return codex;
}

const CONFIG = [
  "model = \"gpt-test\"",
  "",
  "[mcp_servers.cave-tools]",
  "command = \"node\"",
  "args = [\"cave-tools\", \"mcp\"]",
  "",
  "[mcp_servers.other]",
  "command = \"other\"",
  "",
  "[features]",
  "hooks = true",
  "",
].join("\n");

const MARKER = "CAVE-TOOLS ACTIVE";
const JOB = "node /tmp/user/scripts/codex-job-notify.mjs --hook";

function testPreservesUnrelatedEntries() {
  const home = fixtureRoot();
  try {
    const hooks = {
      description: "user hooks stay",
      hooks: {
        SessionStart: [
          {
            matcher: "startup|resume",
            hooks: [
              { type: "command", command: `echo '${MARKER}. rules'`, timeout: 5 },
              { type: "command", command: "echo user-startup" },
            ],
          },
          { matcher: "user", hooks: [{ type: "command", command: "echo separate-group" }] },
        ],
        PostToolUse: [
          {
            matcher: "Bash",
            hooks: [
              { type: "command", command: JOB, async: true },
              { type: "command", command: "echo user-post-use" },
            ],
          },
        ],
        UserPromptSubmit: [
          { hooks: [{ type: "command", command: `${JOB} --recover` }] },
          { hooks: [{ type: "command", command: "echo user-prompt" }] },
        ],
      },
      extraRoot: { keep: true },
    };
    const codex = writeCodexFixture(home, hooks, CONFIG);
    const res = runRemover(home);
    assert.equal(res.status, 0, `remover failed: ${res.stderr}\n${res.stdout}`);

    const parsed = JSON.parse(readFileSync(join(codex, "hooks.json"), "utf8"));
    assert.equal(parsed.description, "user hooks stay", "root metadata preserved");
    assert.deepEqual(parsed.extraRoot, { keep: true }, "unrelated root field preserved");
    assert.equal(parsed.hooks.SessionStart.length, 2, "unrelated SessionStart groups preserved");
    assert.deepEqual(parsed.hooks.SessionStart[0].hooks.map((h) => h.command), ["echo user-startup"]);
    assert.deepEqual(parsed.hooks.SessionStart[1].hooks.map((h) => h.command), ["echo separate-group"]);
    assert.deepEqual(parsed.hooks.PostToolUse[0].hooks.map((h) => h.command), ["echo user-post-use"]);
    assert.deepEqual(parsed.hooks.UserPromptSubmit, [
      { hooks: [{ type: "command", command: "echo user-prompt" }] },
    ]);
    assert.ok(!JSON.stringify(parsed).includes("codex-job-notify.mjs"), "job hook removed");
    assert.ok(!JSON.stringify(parsed).includes(MARKER), "marker hook removed");

    const cfg = readFileSync(join(codex, "config.toml"), "utf8");
    assert.ok(!cfg.includes("mcp_servers.cave-tools"), "cave mcp removed");
    assert.ok(cfg.includes("[mcp_servers.other]"), "other mcp preserved");
    assert.match(cfg, /^\s*hooks\s*=\s*true\s*$/m, "hooks stay enabled while other hooks remain");
    const agents = readFileSync(join(codex, "AGENTS.md"), "utf8");
    assert.ok(agents.includes("Keep me."), "unrelated AGENTS.md content preserved");
    assert.ok(!agents.includes("cave-tools-begin"), "cave block removed");
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
  console.log("ok - uninstall preserves unrelated Codex hook entries");
}

function testDeletesOnlyOursAndDisablesHooks() {
  const home = fixtureRoot();
  try {
    const hooks = {
      hooks: {
        SessionStart: [{ hooks: [{ type: "command", command: `echo '${MARKER}. rules'` }] }],
        PostToolUse: [{ hooks: [{ type: "command", command: JOB, async: true }] }],
        UserPromptSubmit: [{ hooks: [{ type: "command", command: `${JOB} --recover` }] }],
      },
    };
    const codex = writeCodexFixture(home, hooks, CONFIG);
    const res = runRemover(home);
    assert.equal(res.status, 0, `remover failed: ${res.stderr}\n${res.stdout}`);
    assert.equal(existsSync(join(codex, "hooks.json")), false, "our-only hooks.json deleted");
    const cfg = readFileSync(join(codex, "config.toml"), "utf8");
    assert.match(cfg, /^\s*hooks\s*=\s*false\s*$/m, "hooks flipped false when none remain");
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
  console.log("ok - uninstall deletes our-only hooks and disables Codex hooks");
}

function testRemovesJobHooksWithoutMarker() {
  const home = fixtureRoot();
  try {
    const hooks = {
      hooks: {
        PostToolUse: [
          { matcher: "^mcp__cave[-_]tools__cave__bash_start$", hooks: [{ type: "command", command: JOB, async: true }] },
          { hooks: [{ type: "command", command: "echo unrelated" }] },
        ],
      },
    };
    const codex = writeCodexFixture(home, hooks, CONFIG);
    const res = runRemover(home);
    assert.equal(res.status, 0, `remover failed: ${res.stderr}\n${res.stdout}`);
    const parsed = JSON.parse(readFileSync(join(codex, "hooks.json"), "utf8"));
    assert.deepEqual(parsed.hooks.PostToolUse, [{ hooks: [{ type: "command", command: "echo unrelated" }] }]);
    assert.ok(!JSON.stringify(parsed).includes("codex-job-notify.mjs"), "job hook removed without marker");
    const cfg = readFileSync(join(codex, "config.toml"), "utf8");
    assert.match(cfg, /^\s*hooks\s*=\s*true\s*$/m, "hooks stay enabled while unrelated hook remains");
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
  console.log("ok - uninstall removes job hooks without SessionStart marker");
}

function testDryRunKeepsFiles() {
  const home = fixtureRoot();
  try {
    const hooks = {
      hooks: {
        PostToolUse: [
          { hooks: [{ type: "command", command: JOB, async: true }] },
          { hooks: [{ type: "command", command: "echo keep" }] },
        ],
      },
    };
    const codex = writeCodexFixture(home, hooks, CONFIG);
    const before = readFileSync(join(codex, "hooks.json"), "utf8");
    const res = runRemover(home, ["--dry-run"]);
    assert.equal(res.status, 0, `dry-run failed: ${res.stderr}\n${res.stdout}`);
    assert.equal(readFileSync(join(codex, "hooks.json"), "utf8"), before, "dry-run does not write");
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
  console.log("ok - dry-run leaves Codex hook files unchanged");
}

testPreservesUnrelatedEntries();
testDeletesOnlyOursAndDisablesHooks();
testRemovesJobHooksWithoutMarker();
testDryRunKeepsFiles();
console.log("job uninstall tests passed");
