#!/usr/bin/env node
// Fixture tests for cave-tools doctor. Every child uses an isolated temp HOME.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  appendFileSync,
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { renderGuidance } from "./guidance-profiles.mjs";
import { TS_ROUTED_COMMANDS } from "./impl-routes.mjs";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const DOCTOR = join(ROOT, "scripts", "doctor.mjs");
const INSTALLER = join(ROOT, "scripts", "install-agent-instructions.mjs");
const CLI = join(ROOT, "dist", "cli.js");
const SECRET = "SECRET_DOCTOR_SENTINEL_9173";
const homes = [];

function tempHome() {
  const preferred = process.platform === "linux" ? join(tmpdir(), "opencode") : tmpdir();
  mkdirSync(preferred, { recursive: true, mode: 0o700 });
  const home = mkdtempSync(join(preferred, "cave-tools-doctor-"));
  homes.push(home);
  return home;
}

function write(home, rel, content) {
  const full = join(home, rel);
  mkdirSync(dirname(full), { recursive: true });
  writeFileSync(full, content, "utf8");
}

const writeJson = (home, rel, value) => write(home, rel, `${JSON.stringify(value, null, 2)}\n`);

function envFor(home, extra = {}) {
  const env = {
    ...process.env,
    HOME: home,
    USERPROFILE: home,
    XDG_CONFIG_HOME: join(home, ".config"),
    CAVE_TOOLS_DATA_DIR: join(home, "data"),
  };
  for (const key of ["CLAUDE_CONFIG_DIR", "CAVE_TOOLS_IMPL", "CAVE_TOOLS_GO_BIN"]) delete env[key];
  return { ...env, ...extra };
}

function runDoctor(args, home, extraEnv = {}) {
  const res = spawnSync(process.execPath, [DOCTOR, ...args], {
    cwd: ROOT,
    env: envFor(home, extraEnv),
    encoding: "utf8",
    timeout: 15000,
  });
  if (res.error) throw res.error;
  return res;
}

function snapshot(dir, base = dir, out = []) {
  const entries = readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name));
  for (const entry of entries) {
    const full = join(dir, entry.name);
    const rel = full.slice(base.length + 1);
    if (entry.isDirectory()) {
      out.push([rel, "dir"]);
      snapshot(full, base, out);
    } else {
      out.push([rel, readFileSync(full, "utf8")]);
    }
  }
  return out;
}

function cursorRule(host = "cursor") {
  return `---\ndescription: Cave Tools MCP rules\nglobs: "**/*"\nalwaysApply: true\n---\n\n<!-- cave-tools-managed: cursor-rules -->\n${renderGuidance(host)}`;
}

function healthyHome({ variant = "v2", secret = SECRET } = {}) {
  const home = tempHome();
  writeJson(home, ".claude/settings.json", {
    mcpServers: {
      "cave-tools": { command: "cave-tools", args: ["mcp", `--token=${secret}`], env: { API_KEY: secret } },
    },
  });
  write(home, ".claude/CLAUDE.md", renderGuidance("claude"));

  write(
    home,
    ".codex/config.toml",
    `[mcp_servers.cave-tools]\ncommand = "cave-tools"\nargs = ["mcp"]\nenv = { API_KEY = "${secret}" }\n\n[features]\nhooks = true\n`,
  );
  write(home, ".codex/AGENTS.md", renderGuidance("codex"));
  writeJson(home, ".codex/hooks.json", {
    hooks: {
      PostToolUse: [{
        matcher: "mcp__cave-tools__cave__bash_start",
        hooks: [{ type: "command", command: '"node" "/placeholder/codex-job-notify.mjs" --hook', async: true }],
      }],
      UserPromptSubmit: [{
        hooks: [{ type: "command", command: '"node" "/placeholder/codex-job-notify.mjs" --recover' }],
      }],
    },
  });

  const oc = ".config/opencode";
  const pluginRef = join(home, oc, "plugins", "cave-tools");
  if (variant === "v2") {
    writeJson(home, `${oc}/opencode.json`, {
      mcp: {
        servers: {
          "cave-tools": { type: "local", command: ["cave-tools", "mcp"], disabled: false, codemode: false },
        },
      },
      plugin: [pluginRef],
      plugins: [pluginRef],
    });
  } else {
    writeJson(home, `${oc}/opencode.json`, {
      mcp: { "cave-tools": { type: "local", command: ["cave-tools", "mcp"], enabled: true } },
      plugin: [pluginRef],
    });
  }
  write(home, `${oc}/AGENTS.md`, renderGuidance("opencode"));
  write(home, `${oc}/plugins/cave-tools/plugin.js`, "// fixture\n");
  write(home, `${oc}/plugins/cave-tools/job-notify.mjs`, "// fixture\n");
  if (variant === "v2") write(home, `${oc}/plugins/cave-tools/index.js`, "// fixture\n");

  writeJson(home, ".cursor/mcp.json", {
    mcpServers: { "cave-tools": { command: "cave-tools", args: ["mcp"], env: { API_KEY: secret } } },
  });
  writeJson(home, ".cursor/hooks.json", {
    version: 1,
    hooks: {
      postToolUse: [{ command: '"node" "/placeholder/cursor-job-notify.mjs"', timeout: 5 }],
      sessionStart: [{ hooks: [{ command: '"node" "/placeholder/cursor-job-notify.mjs"', timeout: 5 }] }],
    },
  });
  write(home, ".cursor/rules/cave-tools.mdc", cursorRule());
  return home;
}

const byId = (report) => Object.fromEntries(report.hosts.map((host) => [host.id, host]));

function expectedCheckStatus(hostId, check) {
  return hostId === "claude" && check === "jobNotify" ? "skipped" : "ok";
}

function testEmptyHome() {
  const home = tempHome();
  const res = runDoctor(["--json"], home);
  assert.equal(res.status, 0, res.stderr);
  const report = JSON.parse(res.stdout);
  assert.equal(report.version, 1);
  assert.equal(report.readOnly, true);
  assert.equal(report.ok, true);
  assert.match(report.scope, /read-only/);
  assert.equal(report.summary.notInstalled, 4);
  for (const host of report.hosts) {
    assert.equal(host.status, "not-installed", host.id);
    assert.equal(host.checks, null, host.id);
  }
  assert.equal(byId(report).opencode.variant, "unknown");
  console.log("ok - empty HOME reports all hosts not-installed");
}

function testHealthy(variant) {
  const home = healthyHome({ variant });
  // Unmanaged prose is user-owned and must not trigger hidden-helper findings.
  appendFileSync(join(home, ".claude/CLAUDE.md"), "\nUser note: cave__compress is mentioned outside a managed block.\n");
  appendFileSync(join(home, ".codex/AGENTS.md"), "\nUser note: cave__configure is outside a managed block.\n");
  const res = runDoctor(["--json"], home);
  assert.equal(res.status, 0, res.stderr || res.stdout);
  const report = JSON.parse(res.stdout);
  assert.equal(report.ok, true);
  assert.equal(report.summary.healthy, 4);
  const hosts = byId(report);
  for (const id of ["claude", "codex", "opencode", "cursor"]) {
    assert.equal(hosts[id].status, "healthy", `${variant} ${id}: ${JSON.stringify(hosts[id])}`);
    for (const check of ["mcp", "guidance", "jobNotify", "hiddenHelpers"]) {
      assert.equal(hosts[id].checks[check].status, expectedCheckStatus(id, check), `${variant} ${id} ${check}`);
    }
  }
  assert.equal(hosts.opencode.variant, variant);
  assert.equal(hosts.claude.checks.jobNotify.status, "skipped");
  assert.match(hosts.claude.checks.jobNotify.detail, /not statically checked/);
  assert.match(hosts.claude.checks.jobNotify.detail, /Claude Tasks/);
  assert.ok(!res.stdout.includes(SECRET) && !res.stderr.includes(SECRET), "JSON output must not expose config values");
  const human = runDoctor([], home);
  assert.equal(human.status, 0, human.stderr);
  assert.match(human.stdout, /Claude Code: healthy/);
  assert.match(human.stdout, /job-notify=skipped/);
  assert.match(human.stdout, new RegExp(`OpenCode \\(${variant}\\): healthy`));
  assert.match(human.stdout, /Scope: static read-only audit/);
  assert.ok(!human.stdout.includes(SECRET) && !human.stderr.includes(SECRET), "text output must not expose config values");
  console.log(`ok - healthy fixture (${variant}) audits all hosts without leaking values`);
}

function testCommandValidation() {
  const home = healthyHome();
  writeJson(home, ".claude/settings.json", { mcpServers: { "cave-tools": { args: ["mcp"] } } });
  writeJson(home, ".cursor/mcp.json", { mcpServers: { "cave-tools": { command: "", args: ["mcp"] } } });
  writeJson(home, ".config/opencode/opencode.json", {
    mcp: {
      servers: {
        "cave-tools": { type: "local", command: ["cave-tools", " "], args: ["mcp"], disabled: false, codemode: false },
      },
    },
    plugin: [join(home, ".config/opencode/plugins/cave-tools")],
  });
  const res = runDoctor(["--json"], home);
  assert.equal(res.status, 1, res.stderr || res.stdout);
  const hosts = byId(JSON.parse(res.stdout));
  for (const id of ["claude", "cursor", "opencode"]) {
    assert.equal(hosts[id].checks.mcp.status, "missing", `${id}: missing/empty command must not pass on args alone`);
    assert.match(hosts[id].checks.mcp.detail, /command/i);
  }
  assert.equal(hosts.codex.status, "healthy");
  console.log("ok - JSON args alone and empty commands rejected");
}

function testCodexTomlValidation() {
  const codexCase = (config) => {
    const home = healthyHome();
    write(home, ".codex/config.toml", config);
    const res = runDoctor(["--json"], home);
    return { res, codex: byId(JSON.parse(res.stdout)).codex };
  };

  const disabled = codexCase(
    '[mcp_servers.cave-tools]\ncommand = "cave-tools"\nargs = ["mcp"]\nenabled = false\n\n[features]\nhooks = true\n',
  );
  assert.equal(disabled.res.status, 1);
  assert.equal(disabled.codex.checks.mcp.status, "missing");
  assert.match(disabled.codex.checks.mcp.detail, /disabled/);

  const empty = codexCase('[mcp_servers.cave-tools]\ncommand = "   "\nargs = ["mcp"]\n');
  assert.equal(empty.res.status, 1);
  assert.equal(empty.codex.checks.mcp.status, "missing");
  assert.match(empty.codex.checks.mcp.detail, /command/);

  const unrelated = codexCase(
    '[mcp_servers.other]\ncommand = "cave-tools"\n\n[mcp_servers.cave-tools]\nargs = ["mcp"]\n',
  );
  assert.equal(unrelated.res.status, 1);
  assert.equal(unrelated.codex.checks.mcp.status, "missing");
  assert.match(unrelated.codex.checks.mcp.detail, /command/);

  const emptyTable = codexCase("[mcp_servers.cave-tools]\n");
  assert.equal(emptyTable.res.status, 1);
  assert.equal(emptyTable.codex.checks.mcp.status, "missing");

  const hooksDisabled = codexCase(
    '[mcp_servers.cave-tools]\ncommand = "cave-tools"\nargs = ["mcp"]\n\n[features]\nhooks = false\n',
  );
  assert.equal(hooksDisabled.res.status, 1);
  assert.equal(hooksDisabled.codex.checks.mcp.status, "ok");
  assert.equal(hooksDisabled.codex.checks.jobNotify.status, "missing");
  assert.match(hooksDisabled.codex.checks.jobNotify.detail, /disabled/);

  const unrelatedFeatures = codexCase(
    '[mcp_servers.cave-tools]\ncommand = "cave-tools"\nargs = ["mcp"]\n\n[other]\nhooks = false\n\n[features]\nhooks = true\n',
  );
  assert.equal(unrelatedFeatures.res.status, 0, unrelatedFeatures.res.stderr || unrelatedFeatures.res.stdout);
  assert.equal(unrelatedFeatures.codex.status, "healthy");
  assert.equal(unrelatedFeatures.codex.checks.jobNotify.status, "ok");
  console.log("ok - Codex MCP table and [features] hooks scoped and validated");
}

function testClaudeOverrideNoFallback() {
  const home = tempHome();
  writeJson(home, ".claude.json", { mcpServers: { "cave-tools": { command: "cave-tools", args: ["mcp"] } } });
  const overrideDir = join(home, "override-claude");
  write(home, "override-claude/CLAUDE.md", renderGuidance("claude"));
  const overrideEnv = { CLAUDE_CONFIG_DIR: overrideDir };
  const res = runDoctor(["--json"], home, overrideEnv);
  assert.equal(res.status, 1, res.stderr || res.stdout);
  const claude = byId(JSON.parse(res.stdout)).claude;
  assert.equal(claude.status, "missing");
  assert.equal(claude.checks.mcp.status, "missing");
  assert.equal(claude.checks.guidance.status, "ok");

  writeJson(home, "override-claude/.claude.json", {
    mcpServers: { "cave-tools": { command: "cave-tools", args: ["mcp"] } },
  });
  const res2 = runDoctor(["--json"], home, overrideEnv);
  assert.equal(res2.status, 0, res2.stderr || res2.stdout);
  const claude2 = byId(JSON.parse(res2.stdout)).claude;
  assert.equal(claude2.status, "healthy");
  assert.equal(claude2.checks.mcp.status, "ok");
  console.log("ok - Claude override ignores HOME/.claude.json and accepts override-local config");
}

function testMissing() {
  const home = tempHome();
  writeJson(home, ".claude/settings.json", { mcpServers: { "cave-tools": { command: "cave-tools", args: ["mcp"] } } });
  write(home, ".codex/config.toml", '[mcp_servers.cave-tools]\ncommand = "cave-tools"\nargs = ["mcp"]\n');
  write(home, ".codex/AGENTS.md", renderGuidance("codex"));
  writeJson(home, ".cursor/mcp.json", { mcpServers: { "cave-tools": { command: "cave-tools", args: ["mcp"] } } });
  write(home, ".cursor/rules/cave-tools.mdc", cursorRule());
  writeJson(home, ".cursor/hooks.json", { version: 1, hooks: { postToolUse: [{ command: "node cursor-job-notify.mjs" }] } });
  writeJson(home, ".config/opencode/opencode.json", {
    mcp: { servers: { "cave-tools": { type: "local", command: ["cave-tools", "mcp"], disabled: false, codemode: true } } },
    plugin: [join(home, ".config/opencode/plugins/cave-tools")],
  });
  write(home, ".config/opencode/AGENTS.md", renderGuidance("opencode"));
  const res = runDoctor(["--json"], home);
  assert.equal(res.status, 1, res.stderr);
  const report = JSON.parse(res.stdout);
  const hosts = byId(report);
  assert.equal(report.ok, false);
  assert.equal(hosts.claude.status, "missing");
  assert.equal(hosts.claude.checks.mcp.status, "ok");
  assert.equal(hosts.claude.checks.guidance.status, "missing");
  assert.equal(hosts.codex.status, "missing");
  assert.equal(hosts.codex.checks.mcp.status, "ok");
  assert.equal(hosts.codex.checks.jobNotify.status, "missing");
  assert.equal(hosts.cursor.status, "missing");
  assert.equal(hosts.cursor.checks.mcp.status, "ok");
  assert.equal(hosts.cursor.checks.jobNotify.status, "missing");
  assert.match(hosts.cursor.checks.jobNotify.detail, /sessionStart/);
  assert.equal(hosts.opencode.status, "missing");
  assert.equal(hosts.opencode.checks.mcp.status, "missing");
  assert.match(hosts.opencode.checks.mcp.detail, /codemode/);
  assert.equal(hosts.opencode.checks.jobNotify.status, "missing");
  console.log("ok - missing MCP, guidance, job hooks, and plugin files reported");
}

function testStaleHidden() {
  const home = healthyHome();
  write(home, ".claude/CLAUDE.md", [
    "<!-- cave-tools-begin -->",
    "# Old Cave Tools",
    "Use cave__compress for large text.",
    "<!-- cave-tools-end -->",
    "",
    "User note: cave__configure outside managed blocks.",
    "",
  ].join("\n"));
  const res = runDoctor(["--json"], home);
  assert.equal(res.status, 1, res.stderr);
  const claude = byId(JSON.parse(res.stdout)).claude;
  assert.equal(claude.status, "stale");
  assert.equal(claude.checks.guidance.status, "stale");
  assert.equal(claude.checks.hiddenHelpers.status, "stale");
  assert.deepEqual(claude.checks.hiddenHelpers.hidden, ["cave__compress"]);
  appendFileSync(join(home, ".claude/CLAUDE.md"), "<!-- cave-discipline-begin -->\n- Use cave__configure\n<!-- cave-discipline-end -->\n");
  const res2 = runDoctor(["--json"], home);
  assert.equal(res2.status, 1, res2.stderr);
  const claude2 = byId(JSON.parse(res2.stdout)).claude;
  assert.deepEqual(claude2.checks.hiddenHelpers.hidden, ["cave__compress", "cave__configure"]);
  console.log("ok - stale hidden-helper references reported only from managed blocks");
}

function testUnsupportedUnreadable() {
  const home = tempHome();
  write(home, ".claude/settings.json", "{not-json\n");
  write(home, ".claude/CLAUDE.md", renderGuidance("claude"));
  write(home, ".codex/config.toml", '[mcp_servers.cave-tools]\ncommand = "cave-tools"\nargs = ["mcp"]\n');
  write(home, ".codex/AGENTS.md", renderGuidance("codex"));
  write(home, ".codex/hooks.json", "[\n");
  write(home, ".config/opencode/opencode.jsonc", "{ /* jsonc unsupported */ }\n");
  writeJson(home, ".cursor/mcp.json", { mcpServers: { "cave-tools": "not-an-object" } });
  write(home, ".cursor/rules/cave-tools.mdc", cursorRule());
  writeJson(home, ".cursor/hooks.json", {
    version: 1,
    hooks: {
      postToolUse: [{ command: "node cursor-job-notify.mjs" }],
      sessionStart: [{ command: "node cursor-job-notify.mjs" }],
    },
  });
  const res = runDoctor(["--json"], home);
  assert.equal(res.status, 1, res.stderr);
  const hosts = byId(JSON.parse(res.stdout));
  assert.equal(hosts.claude.status, "unreadable");
  assert.equal(hosts.claude.checks.mcp.status, "unreadable");
  assert.equal(hosts.codex.status, "unreadable");
  assert.equal(hosts.codex.checks.jobNotify.status, "unreadable");
  assert.equal(hosts.opencode.status, "unsupported");
  assert.equal(hosts.opencode.checks.mcp.status, "unsupported");
  assert.equal(hosts.cursor.status, "unsupported");
  assert.equal(hosts.cursor.checks.mcp.status, "unsupported");
  console.log("ok - unreadable and unsupported configs distinguished");
}

function testInstallerRoundtrip() {
  const home = tempHome();
  mkdirSync(join(home, ".claude"), { recursive: true });
  mkdirSync(join(home, ".codex"), { recursive: true });
  mkdirSync(join(home, ".cursor"), { recursive: true });
  writeJson(home, ".config/opencode/opencode.json", { mcp: { servers: {} } });

  const bin = join(home, "bin");
  mkdirSync(bin, { recursive: true });
  for (const tool of ["rg", "fd"]) {
    const target = join(bin, tool);
    writeFileSync(target, "#!/bin/sh\nexit 0\n");
    chmodSync(target, 0o755);
  }
  const opencodeMarker = join(home, "opencode-invoked");
  const fakeOpencode = join(bin, "opencode");
  writeFileSync(fakeOpencode, `#!/bin/sh\nprintf invoked > "${opencodeMarker}"\nexit 1\n`);
  chmodSync(fakeOpencode, 0o755);

  const installEnv = envFor(home, {
    PATH: bin,
    CLAUDE_CONFIG_DIR: join(home, ".claude"),
    XDG_CONFIG_HOME: join(home, ".config"),
  });
  const install = spawnSync(process.execPath, [INSTALLER, "--agent", "claude,codex,opencode,cursor", "--with-extra-rules"], {
    cwd: home,
    env: installEnv,
    encoding: "utf8",
    timeout: 30000,
  });
  if (install.error) throw install.error;
  assert.equal(install.status, 0, install.stderr || install.stdout);
  assert.equal(existsSync(opencodeMarker), false, "installer must not invoke opencode when mcp.servers is seeded");

  const before = snapshot(home);
  const res = runDoctor(["--json"], home, { CLAUDE_CONFIG_DIR: join(home, ".claude") });
  assert.equal(res.status, 0, res.stderr || res.stdout);
  const report = JSON.parse(res.stdout);
  assert.equal(report.ok, true);
  assert.equal(report.summary.healthy, 4);
  const hosts = byId(report);
  for (const id of ["claude", "codex", "opencode", "cursor"]) {
    assert.equal(hosts[id].status, "healthy", `${id}: ${JSON.stringify(hosts[id])}`);
    for (const check of ["mcp", "guidance", "jobNotify", "hiddenHelpers"]) {
      assert.equal(hosts[id].checks[check].status, expectedCheckStatus(id, check), `${id} ${check}`);
    }
  }
  assert.equal(hosts.opencode.variant, "v2");
  assert.deepEqual(snapshot(home), before, "doctor must not modify the installed fixture");
  console.log("ok - isolated installer -> doctor roundtrip healthy for all four hosts");
}

function testHelpArgsReadOnlyAndCli() {
  const home = healthyHome();
  const before = snapshot(home);
  const help = runDoctor(["--help"], home);
  assert.equal(help.status, 0, help.stderr);
  assert.match(help.stdout, /Usage: cave-tools doctor/);
  assert.match(help.stdout, /--json/);
  assert.match(help.stdout, /no writes/i);
  assert.match(help.stdout, /no --fix/i);
  const fix = runDoctor(["--fix"], home);
  assert.equal(fix.status, 2);
  assert.match(fix.stderr, /unknown argument: --fix/);
  const bogus = runDoctor(["--bogus"], home);
  assert.equal(bogus.status, 2);
  const json = runDoctor(["--json"], home);
  assert.equal(json.status, 0, json.stderr);
  assert.equal(JSON.parse(json.stdout).readOnly, true);
  assert.deepEqual(snapshot(home), before, "doctor must not write or modify files");
  assert.ok(TS_ROUTED_COMMANDS.includes("doctor"), "doctor is TS-routed in impl-routes");

  if (existsSync(CLI)) {
    const cli = spawnSync(process.execPath, [CLI, "doctor", "--json"], {
      cwd: ROOT,
      env: envFor(home, { CAVE_TOOLS_IMPL: "go", CAVE_TOOLS_GO_BIN: join(home, "missing-go") }),
      encoding: "utf8",
      timeout: 15000,
    });
    if (cli.error) throw cli.error;
    assert.equal(cli.status, 0, cli.stderr);
    const parsed = JSON.parse(cli.stdout);
    assert.equal(parsed.summary.healthy, 4);
    assert.ok(!cli.stdout.includes(SECRET) && !cli.stderr.includes(SECRET));
    console.log("ok - built CLI doctor stays in TS under CAVE_TOOLS_IMPL=go");
  } else {
    console.log("skip - dist/cli.js not built; source script and TS_ROUTED_COMMANDS verified");
  }
  console.log("ok - --help, no --fix, usage errors, and read-only snapshot");
}

try {
  testEmptyHome();
  testHealthy("v2");
  testHealthy("v1");
  testCommandValidation();
  testCodexTomlValidation();
  testClaudeOverrideNoFallback();
  testMissing();
  testStaleHidden();
  testUnsupportedUnreadable();
  testInstallerRoundtrip();
  testHelpArgsReadOnlyAndCli();
  console.log("doctor tests passed");
} finally {
  for (const home of homes) rmSync(home, { recursive: true, force: true });
}
