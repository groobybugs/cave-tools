#!/usr/bin/env node
// The installer registers the selected native MCP server (Blood by default when
// built, otherwise Go) and falls back to the launcher when there is none. Runs a copy of the installer
// against a temporary HOME; no live agent config is read or written.

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { chmodSync, cpSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const fixture = realpathSync(mkdtempSync(join(tmpdir(), "cave-installer-go-")));
const repo = join(fixture, "repo");
const goBin = join(repo, "go", "bin", "cave-tools-go");
const bloodBin = join(repo, "blood", "bin", "cave-tools-blood");
const AGENTS = "claude,codex,gemini,antigravity-cli,antigravity-shared,kiro,cursor,opencode,grok,zcode,hermes";

function writeExecutable(path) {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, `#!/bin/sh\necho "${basename(path)} $*"\nexit 0\n`);
  chmodSync(path, 0o755);
}

function makeHome(name) {
  const home = join(fixture, name);
  for (const dir of [".claude", ".codex", ".gemini/antigravity-cli", ".gemini/config", ".kiro/settings", ".cursor", ".config/opencode", ".grok", ".zcode/cli", ".hermes"]) {
    mkdirSync(join(home, dir), { recursive: true });
  }
  for (const tool of ["rg", "fd"]) writeExecutable(join(home, "bin", tool));
  return home;
}

function install(home, args = [], status = 0) {
  const env = {
    HOME: home,
    USERPROFILE: home,
    PATH: `${join(home, "bin")}:/usr/bin:/bin`,
    CAVE_TOOLS_DATA_DIR: join(home, "data"),
  };
  const result = spawnSync(process.execPath, [join(repo, "scripts", "install-agent-instructions.mjs"), "--agent", AGENTS, ...args], {
    cwd: home, env, encoding: "utf8", timeout: 60000,
  });
  assert.equal(result.status, status, `${result.stderr}\n${result.stdout}`);
  return result;
}

function registeredCommands(home) {
  const text = (path) => readFileSync(join(home, path), "utf8");
  const json = (path) => JSON.parse(text(path));
  const opencode = json(".config/opencode/opencode.json").mcp;
  const commands = {
    opencode: (opencode.servers?.["cave-tools"] ?? opencode["cave-tools"]).command[0],
    codex: /\[mcp_servers\.cave-tools\]\ncommand = "([^"]+)"/.exec(text(".codex/config.toml"))[1],
    grok: /\[mcp_servers\.cave-tools\]\ncommand = "([^"]+)"/.exec(text(".grok/config.toml"))[1],
    hermes: / {2}cave-tools:\n {4}command: (.+)/.exec(text(".hermes/config.yaml"))[1],
    zcode: json(".zcode/cli/config.json").mcp.servers["cave-tools"].command,
  };
  for (const path of [".claude.json", ".claude/settings.json", ".cursor/mcp.json", ".gemini/settings.json", ".gemini/antigravity-cli/mcp_config.json", ".gemini/config/mcp_config.json", ".kiro/settings/mcp.json", ".agents/mcp.json"]) {
    commands[path] = json(path).mcpServers["cave-tools"].command;
  }
  return commands;
}

function assertAll(home, expected, label) {
  for (const [agent, command] of Object.entries(registeredCommands(home))) {
    assert.equal(command, expected, `${label}: ${agent}`);
  }
}

if (process.platform === "win32") {
  console.log("SKIP installer Go MCP: POSIX launcher only");
  process.exit(0);
}

try {
  for (const entry of ["scripts", "claude", "rules", "src/plugins", "dist", "package.json"]) {
    cpSync(join(ROOT, entry), join(repo, entry), {
      recursive: true,
      filter: (source) => !source.includes("install-snapshots"),
    });
  }

  const home = makeHome("home");
  const launcher = join(home, ".local", "bin", "cave-tools");
  const zcodePath = join(home, ".zcode", "cli", "config.json");
  writeFileSync(zcodePath, JSON.stringify({
    theme: "dark",
    mcp: { servers: { other: { command: "other" }, "cave-tools": { command: launcher, args: ["mcp"], env: { KEEP: "1" } } } },
  }));

  install(home);
  assertAll(home, launcher, "no Go binary");
  console.log("ok - without a Go binary every agent uses the launcher");

  writeExecutable(goBin);
  const before = readFileSync(zcodePath, "utf8");
  install(home, ["--dry-run"]);
  assert.equal(readFileSync(zcodePath, "utf8"), before, "dry-run leaves ZCode config untouched");
  install(home);
  assertAll(home, goBin, "launcher entries move to Go");
  const zcode = JSON.parse(readFileSync(zcodePath, "utf8"));
  assert.equal(zcode.theme, "dark");
  assert.deepEqual(zcode.mcp.servers.other, { command: "other" });
  assert.deepEqual(zcode.mcp.servers["cave-tools"].env, { KEEP: "1" }, "ZCode entry keeps its other fields");
  install(home);
  assertAll(home, goBin, "reinstall keeps Go");
  console.log("ok - with a Go binary every agent uses it, also after reinstall");

  const codexPath = join(home, ".codex", "config.toml");
  writeFileSync(codexPath, readFileSync(codexPath, "utf8").replace(goBin, "/custom/cave-tools"));
  install(home);
  assert.equal(registeredCommands(home).codex, "/custom/cave-tools", "a custom Codex command is preserved");
  console.log("ok - custom Codex command survives reinstall");

  chmodSync(goBin, 0o644);
  const fresh = makeHome("fresh");
  writeFileSync(join(fresh, ".zcode", "cli", "config.json"), "{}\n");
  install(fresh);
  assert.equal(JSON.parse(readFileSync(join(fresh, ".cursor", "mcp.json"), "utf8")).mcpServers["cave-tools"].command, join(fresh, ".local", "bin", "cave-tools"));
  assert.equal(readFileSync(join(fresh, ".zcode", "cli", "config.json"), "utf8"), "{}\n", "ZCode config without cave-tools is left alone");
  console.log("ok - a non-executable Go binary falls back to the launcher");

  // Blood: default when it works, and --impl moves every agent both ways.
  chmodSync(goBin, 0o755);
  const both = makeHome("home $both 'q'");
  const bothLauncher = join(both, ".local", "bin", "cave-tools");
  writeFileSync(join(both, ".zcode", "cli", "config.json"), JSON.stringify({ mcp: { servers: { "cave-tools": { command: "x" } } } }));
  const shim = (args, extra = {}) => spawnSync(bothLauncher, args, {
    cwd: both, encoding: "utf8", env: { HOME: both, PATH: "/usr/bin:/bin", NVM_DIR: join(both, "none"), CAVE_TOOLS_DATA_DIR: join(both, "data"), ...extra },
  });
  assert.match(install(both, ["--impl", "blood"], 1).stderr, /build-blood\.sh/);
  assert.match(install(both, ["--impl", "rust"], 2).stderr, /blood, go or ts/);
  assert.throws(() => readFileSync(bothLauncher), "a refused --impl writes nothing");
  writeExecutable(bloodBin);
  install(both);
  assertAll(both, bloodBin, "Blood is the default");
  const snapshot = () => JSON.stringify([registeredCommands(both), readFileSync(bothLauncher, "utf8"), readFileSync(join(both, ".codex", "config.toml"), "utf8")]);
  const first = snapshot();
  install(both);
  assert.equal(snapshot(), first, "a second identical install changes nothing");
  assert.equal(spawnSync("sh", ["-n", bothLauncher]).status, 0);
  for (const argv of [["mcp"], ["webfetch", "u"], ["tool", "websearch", "a b"], ["status"], []]) {
    assert.equal(shim(argv).stdout.trimEnd(), `cave-tools-blood ${argv.join(" ")}`.trimEnd());
  }
  assert.doesNotMatch(shim(["doctor", "--help"]).stdout, /^cave-tools-blood/, "doctor stays in TypeScript");
  assert.equal(shim(["status"], { CAVE_TOOLS_IMPL: "go" }).stdout, "cave-tools-go status\n", "the environment wins");
  assert.equal(shim(["status"], { CAVE_TOOLS_IMPL: "other" }).stdout, "cave-tools-blood status\n");
  const lost = shim(["status"], { CAVE_TOOLS_BLOOD_BIN: "missing bin" });
  assert.equal(lost.status, 127);
  assert.match(lost.stderr, /--impl go/);
  writeFileSync(join(both, "exit 7"), "#!/bin/sh\nexit 7\n", { mode: 0o755 });
  assert.equal(shim(["status"], { CAVE_TOOLS_BLOOD_BIN: "exit 7" }).status, 7, "relative override and exit status");
  console.log("ok - Blood is the default and the launcher uses it");

  install(both, ["--impl", "go"]);
  assertAll(both, goBin, "back to Go");
  assert.equal(shim(["status"]).stdout, "cave-tools-go status\n");
  install(both, ["--impl=blood"]);
  assertAll(both, bloodBin, "Go to Blood");
  install(both, ["--impl", "ts"]);
  assertAll(both, bothLauncher, "back to TypeScript");
  chmodSync(bloodBin, 0o644);
  install(both);
  assertAll(both, goBin, "a broken Blood binary falls back to Go");
  console.log("ok - --impl switches every agent in both directions");
} finally {
  rmSync(fixture, { recursive: true, force: true });
}
