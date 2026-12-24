#!/usr/bin/env node
// Tests for the generated POSIX launcher shim (argv, stdin, env, cwd, exit code
// and signal forwarding, runtime selection, missing binaries) and for the
// statusline hooks the Claude installer writes.

import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const INSTALLER = join(ROOT, "scripts", "install-agent-instructions.mjs");
const REMOVER = join(ROOT, "scripts", "remove-agent-instructions.mjs");
const GO_BIN = join(ROOT, "go", "bin", process.platform === "win32" ? "cave-tools-go.exe" : "cave-tools-go");
const POSIX = process.platform !== "win32";

function fixtureRoot() {
  const preferred = process.platform === "linux" ? "/tmp/opencode" : tmpdir();
  mkdirSync(preferred, { recursive: true, mode: 0o700 });
  return mkdtempSync(join(preferred, "cave-tools-switch-"));
}

const ROOT_FIXTURE = fixtureRoot();

// Subagent-like keys change CLI behavior (fresh reads) and make the child log
// "unknown subagent-like env keys" to stderr (src/compression/utils.ts).
const SUBAGENT_CANDIDATE = /(?:SUBAGENT|^CLAUDE_CODE_)/;
const TASK_ID_STYLE = /(?:^|_)TASK_ID$/;

function cleanEnv() {
  const env = { ...process.env };
  for (const key of ["CAVE_TOOLS_IMPL", "CAVE_TOOLS_GO_BIN", "CAVE_TOOLS_DATA_DIR", "CLAUDE_CONFIG_DIR", "CAVE_TOOLS_FORCE_FRESH"]) {
    delete env[key];
  }
  for (const key of Object.keys(env)) {
    if (SUBAGENT_CANDIDATE.test(key) || TASK_ID_STYLE.test(key)) delete env[key];
  }
  return env;
}

function writeExecutable(file, body) {
  writeFileSync(file, body, { mode: 0o755 });
  chmodSync(file, 0o755);
  return file;
}

const FAKE_GO_BODY = `#!/bin/sh
if [ -n "\${CAVE_TOOLS_SWITCH_MARKER:-}" ]; then
  : > "$CAVE_TOOLS_SWITCH_MARKER"
fi
printf 'argc=%s\\n' "$#"
i=0
for arg in "$@"; do
  printf 'arg%d=%s\\n' "$i" "$arg"
  i=$((i + 1))
done
printf 'cwd=%s\\n' "$PWD"
printf 'env=%s\\n' "\${CAVE_TOOLS_SWITCH_ENV:-}"
printf 'stderr=%s\\n' "\${CAVE_TOOLS_SWITCH_STDERR:-}" >&2
exit "\${CAVE_TOOLS_SWITCH_EXIT:-0}"
`;

function fakeGo(dir, name = "fake-go") {
  mkdirSync(dir, { recursive: true });
  return writeExecutable(join(dir, name), FAKE_GO_BODY);
}

function fakeCat(dir, name = "fake-cat") {
  mkdirSync(dir, { recursive: true });
  return writeExecutable(join(dir, name), "#!/bin/sh\ncat\n");
}

function fakeSleeper(dir, name = "fake-sleep") {
  mkdirSync(dir, { recursive: true });
  return writeExecutable(join(dir, name), "#!/bin/sh\nprintf 'ready\\n'\nexec sleep 30\n");
}

async function waitForLine(stream, timeoutMs = 10000) {
  return new Promise((resolvePromise, reject) => {
    let buffer = "";
    const timer = setTimeout(() => {
      stream.removeListener("data", onData);
      reject(new Error(`timed out waiting for stdout (${timeoutMs}ms)`));
    }, timeoutMs);
    function onData(chunk) {
      buffer += chunk.toString();
      const index = buffer.indexOf("\n");
      if (index === -1) return;
      clearTimeout(timer);
      stream.removeListener("data", onData);
      resolvePromise(buffer.slice(0, index));
    }
    stream.on("data", onData);
  });
}

function waitForClose(child, timeoutMs = 10000) {
  return new Promise((resolvePromise, reject) => {
    const timer = setTimeout(() => {
      child.kill("SIGKILL");
      reject(new Error(`timed out waiting for child close (${timeoutMs}ms)`));
    }, timeoutMs);
    child.once("close", (code, signal) => {
      clearTimeout(timer);
      resolvePromise({ code, signal });
    });
  });
}

function installFakeHome(name = "home with spaces ü") {
  installFakeHome.contexts ??= new Map();
  if (installFakeHome.contexts.has(name)) return installFakeHome.contexts.get(name);
  const home = join(ROOT_FIXTURE, name);
  const nvm = join(ROOT_FIXTURE, "fake nvm");
  const nodeDir = join(nvm, "versions", "node", `v${process.versions.node}`, "bin");
  mkdirSync(nodeDir, { recursive: true });
  if (!existsSync(join(nodeDir, "node"))) symlinkSync(process.execPath, join(nodeDir, "node"));
  mkdirSync(join(nvm, "alias"), { recursive: true });
  writeFileSync(join(nvm, "alias", "default"), `${process.versions.node}\n`);
  mkdirSync(join(home, ".claude"), { recursive: true });

  const result = spawnSync(process.execPath, [INSTALLER, "--agent", "claude", "--impl", "go"], {
    cwd: ROOT,
    env: {
      ...cleanEnv(),
      HOME: home,
      NVM_DIR: nvm,
      CLAUDE_CONFIG_DIR: join(home, ".claude"),
    },
    encoding: "utf8",
    timeout: 30000,
  });
  assert.equal(result.status, 0, result.stderr);
  const context = { home, nvm, shim: join(home, ".local", "bin", "cave-tools") };
  installFakeHome.contexts.set(name, context);
  return context;
}

function shimEnv(context, extra = {}) {
  return {
    ...cleanEnv(),
    HOME: context.home,
    NVM_DIR: context.nvm,
    CLAUDE_CONFIG_DIR: join(context.home, ".claude"),
    CAVE_TOOLS_DATA_DIR: join(ROOT_FIXTURE, "shim-data"),
    ...extra,
  };
}

function runShim(context, args, options = {}) {
  const result = spawnSync(context.shim, args, {
    cwd: options.cwd ?? ROOT,
    env: shimEnv(context, options.env),
    input: options.input,
    encoding: options.encoding === undefined ? "utf8" : options.encoding,
    timeout: options.timeout ?? 15000,
  });
  if (result.error) throw result.error;
  return result;
}

function testLauncherShim() {
  if (!POSIX) {
    console.log("SKIP POSIX launcher shim: not on POSIX");
    return;
  }
  const installerSyntax = spawnSync(process.execPath, ["--check", INSTALLER], { encoding: "utf8" });
  assert.equal(installerSyntax.status, 0, installerSyntax.stderr);
  const context = installFakeHome();
  assert.ok(existsSync(context.shim), "generated cave-tools shim exists");
  assert.equal(statSync(context.shim).mode & 0o777, 0o755, "shim is executable");
  const shim = readFileSync(context.shim, "utf8");
  const syntax = spawnSync("sh", ["-n", context.shim], { encoding: "utf8" });
  assert.equal(syntax.status, 0, syntax.stderr);
  const settings = JSON.parse(readFileSync(join(context.home, ".claude", "settings.json"), "utf8"));
  const sessionCommands = (settings.hooks?.SessionStart ?? [])
    .flatMap((group) => group.hooks ?? [])
    .map((hook) => String(hook.command ?? ""));
  assert.ok(
    sessionCommands.includes(`"${context.shim}" status --emit-statusline`),
    "statusline hook quotes the launcher path (spaces safe)",
  );

  const dir = join(ROOT_FIXTURE, "shim");
  const fake = fakeGo(join(dir, "bin with spaces ü"), "cave tools-go ü");
  const marker = join(dir, "marker");
  const cwd = join(ROOT_FIXTURE, "shim cwd with spaces ü");
  mkdirSync(cwd, { recursive: true });

  const ok = runShim(context, ["alpha beta", 'quote"x', "single'quote", "back\\slash", "ünïcode", "", "$HOME", "*"], {
    cwd,
    env: {
      CAVE_TOOLS_IMPL: "go",
      CAVE_TOOLS_GO_BIN: fake,
      CAVE_TOOLS_SWITCH_MARKER: marker,
      CAVE_TOOLS_SWITCH_ENV: "value with spaces ü",
      CAVE_TOOLS_SWITCH_STDERR: "shim stderr ü",
      CAVE_TOOLS_SWITCH_EXIT: "7",
    },
  });
  assert.equal(ok.status, 7, "shim forwards Go exit code");
  assert.equal(existsSync(marker), true);
  assert.equal(
    ok.stdout,
    [
      "argc=8",
      "arg0=alpha beta",
      'arg1=quote"x',
      "arg2=single'quote",
      "arg3=back\\slash",
      "arg4=ünïcode",
      "arg5=",
      "arg6=$HOME",
      "arg7=*",
      `cwd=${cwd}`,
      "env=value with spaces ü",
      "",
    ].join("\n"),
  );
  assert.equal(ok.stderr, "stderr=shim stderr ü\n");

  // Every command goes to the selected binary: no argument, MCP and web included.
  for (const argv of [[], ["mcp"], ["webfetch", "u"], ["tool", "websearch", "q"], ["--version"], ["__job-worker", "job", "log", "result", "/bin/sh", "echo"], ["filter", "--json"]]) {
    for (const [impl, bin] of [["go", "CAVE_TOOLS_GO_BIN"], ["blood", "CAVE_TOOLS_BLOOD_BIN"]]) {
      rmSync(marker, { force: true });
      const forwarded = runShim(context, argv, { env: { CAVE_TOOLS_IMPL: impl, [bin]: fake, CAVE_TOOLS_SWITCH_MARKER: marker } });
      assert.equal(forwarded.status, 0, `${impl} ${JSON.stringify(argv)}: ${forwarded.stderr}`);
      assert.equal(existsSync(marker), true, `${impl} ${JSON.stringify(argv)} runs the binary`);
      assert.ok(forwarded.stdout.startsWith(`argc=${argv.length}\n`), "argv forwarded");
    }
  }

  // Only the config audit runs in Node, whichever runtime is selected.
  rmSync(marker, { force: true });
  const doctor = runShim(context, ["doctor", "--help"], {
    env: { CAVE_TOOLS_IMPL: "go", CAVE_TOOLS_GO_BIN: fake, CAVE_TOOLS_SWITCH_MARKER: marker },
  });
  assert.equal(doctor.status, 0, doctor.stderr);
  assert.match(doctor.stdout, /Usage: cave-tools doctor/);
  const performance = runShim(context, ["doctor", "--performance", "--json"]);
  assert.equal(performance.status, 0, performance.stderr);
  assert.equal(JSON.parse(performance.stdout).calls, 0);
  assert.equal(existsSync(marker), false, "doctor does not start the binary");

  // The shim must execute the cwd binary that passed the check, not a PATH
  // lookup for the same slashless name.
  const bareCwd = join(ROOT_FIXTURE, "shim bare cwd ü");
  fakeGo(bareCwd, "bare go shim");
  const bareEnv = {
    CAVE_TOOLS_IMPL: "go",
    CAVE_TOOLS_GO_BIN: "bare go shim",
    PATH: dirname(process.execPath),
  };
  const shimBare = runShim(context, ["--version"], { cwd: bareCwd, env: bareEnv });
  assert.equal(shimBare.status, 0, shimBare.stderr);
  assert.match(shimBare.stdout, /^argc=1\narg0=--version\n/, "the cwd binary runs");

  const cat = fakeCat(join(dir, "cat"));
  const bytes = Buffer.from([0, 1, 2, 10, 13, 255, 65, 0]);
  const piped = runShim(context, ["filter", "--json"], {
    env: { CAVE_TOOLS_IMPL: "go", CAVE_TOOLS_GO_BIN: cat },
    input: bytes,
    encoding: null,
  });
  assert.equal(piped.status, 0);
  assert.equal(Buffer.compare(piped.stdout, bytes), 0, "shim forwards stdin bytes");

  const missing = runShim(context, ["--version"], {
    env: {
      CAVE_TOOLS_IMPL: "go",
      CAVE_TOOLS_GO_BIN: join(ROOT_FIXTURE, "missing shim ü", "go"),
    },
  });
  assert.equal(missing.status, 127);
  assert.match(missing.stderr, /missing or not executable/);
  assert.doesNotMatch(missing.stderr, /Usage: cave-tools/, "the binary's usage text is not involved");

  // Any other value selects the runtime the installer chose (Go here).
  for (const value of [undefined, "Go", "ts"]) {
    rmSync(marker, { force: true });
    const env = { CAVE_TOOLS_GO_BIN: fake, CAVE_TOOLS_SWITCH_MARKER: marker };
    if (value !== undefined) env.CAVE_TOOLS_IMPL = value;
    const chosen = runShim(context, ["--version"], { env });
    assert.equal(chosen.status, 0, chosen.stderr);
    assert.equal(existsSync(marker), true, `installer default for ${JSON.stringify(value)}`);
  }

  if (existsSync(GO_BIN)) {
    const real = runShim(context, ["--version"], { env: { CAVE_TOOLS_IMPL: "go" } });
    assert.equal(real.status, 0, real.stderr);
    assert.match(real.stdout, /^cave-tools-go \d+\.\d+\.\d+\r?\n$/, "shim selects the local Go binary");
  } else {
    console.log("SKIP shim real Go smoke: build go/bin/cave-tools-go first");
  }

  // Static launcher paths must be single-quoted too: a directory containing
  // $, backticks or a single quote must not be shell-expanded.
  const special = installFakeHome("home $dollar `tick` 'quote");
  const specialShim = readFileSync(special.shim, "utf8");
  const nodeExecLine = specialShim
    .split("\n")
    .find((line) => line.trim().startsWith("exec ") && line.includes("cave-node"));
  assert.match(nodeExecLine, /^  exec '.+' '.+' "\$@"$/, "static node and doctor paths are single-quoted");
  const specialRun = runShim(special, ["doctor", "--help"]);
  assert.equal(specialRun.status, 0, specialRun.stderr);
}

async function testShimSignal() {
  if (!POSIX) return;
  const context = installFakeHome();
  const fake = fakeSleeper(join(ROOT_FIXTURE, "shim-signals"));
  for (const signal of ["SIGTERM", "SIGINT"]) {
    const child = spawn(context.shim, ["--version"], {
      cwd: ROOT,
      env: shimEnv(context, { CAVE_TOOLS_IMPL: "go", CAVE_TOOLS_GO_BIN: fake }),
      stdio: ["ignore", "pipe", "pipe"],
    });
    await waitForLine(child.stdout);
    child.kill(signal);
    const { code, signal: closeSignal } = await waitForClose(child);
    assert.equal(code, null, `${signal}: shim execs Go without a wrapper`);
    assert.equal(closeSignal, signal);
  }
}

// runInstaller reruns the Claude installer against an existing fake home.
function runInstaller(context) {
  const result = spawnSync(process.execPath, [INSTALLER, "--agent", "claude", "--impl", "go"], {
    cwd: ROOT,
    env: {
      ...cleanEnv(),
      HOME: context.home,
      NVM_DIR: context.nvm,
      CLAUDE_CONFIG_DIR: join(context.home, ".claude"),
    },
    encoding: "utf8",
    timeout: 30000,
  });
  assert.equal(result.status, 0, result.stderr);
  return result;
}

function settingsHooks(context) {
  const settings = JSON.parse(
    readFileSync(join(context.home, ".claude", "settings.json"), "utf8"),
  );
  return settings.hooks ?? {};
}

function hookCommands(context, event) {
  return (settingsHooks(context)[event] ?? [])
    .flatMap((group) => group.hooks ?? [])
    .map((hook) => String(hook.command ?? ""));
}

// The statusline badge is refreshed in-process by the MCP server: the
// installer must not register a per-call `status --emit-statusline` hook, must
// remove one left by an older install, and must keep the SessionStart warm-up.
function testStatuslineHookMigration() {
  const context = installFakeHome();
  for (const command of hookCommands(context, "PostToolUse")) {
    assert.doesNotMatch(
      command,
      /emit-statusline/,
      "fresh install must not register a PostToolUse statusline hook",
    );
  }
  assert.ok(
    hookCommands(context, "SessionStart").some((command) => command.includes("emit-statusline")),
    "SessionStart statusline warm-up stays registered",
  );

  // Simulate an upgrade from an installer that registered the per-call hook.
  const settingsPath = join(context.home, ".claude", "settings.json");
  const settings = JSON.parse(readFileSync(settingsPath, "utf8"));
  settings.hooks.PostToolUse ??= [];
  settings.hooks.PostToolUse.push({
    matcher: "mcp__cave-tools__.*",
    hooks: [
      {
        type: "command",
        command: `"${context.shim}" status --emit-statusline`,
        timeout: 3,
        async: true,
      },
    ],
  });
  settings.hooks.PostToolUse.push({
    matcher: "Unrelated",
    hooks: [{ type: "command", command: "true" }],
  });
  writeFileSync(settingsPath, `${JSON.stringify(settings, null, 2)}\n`);

  const upgrade = runInstaller(context);
  assert.match(upgrade.stderr + upgrade.stdout, /legacy PostToolUse statusline hook/);
  const postToolUse = hookCommands(context, "PostToolUse");
  assert.ok(
    !postToolUse.some((command) => command.includes("emit-statusline")),
    "upgrade removes the legacy PostToolUse statusline hook",
  );
  assert.ok(
    postToolUse.includes("true"),
    "upgrade leaves unrelated PostToolUse hooks untouched",
  );
  assert.ok(
    hookCommands(context, "SessionStart").some((command) => command.includes("emit-statusline")),
    "upgrade keeps the SessionStart statusline hook",
  );
  console.log("ok - installer drops legacy PostToolUse statusline hook");
}

// Uninstall removes every cave-tools hook, including the SessionStart
// statusline warm-up.
function testStatuslineHookUninstall() {
  const context = installFakeHome("uninstall home ü");
  const result = spawnSync(process.execPath, [REMOVER, "--agent", "claude"], {
    cwd: ROOT,
    env: {
      ...cleanEnv(),
      HOME: context.home,
      NVM_DIR: context.nvm,
      CLAUDE_CONFIG_DIR: join(context.home, ".claude"),
    },
    encoding: "utf8",
    timeout: 30000,
  });
  assert.equal(result.status, 0, result.stderr);
  const hooks = settingsHooks(context);
  for (const [event, groups] of Object.entries(hooks)) {
    const commands = (groups ?? [])
      .flatMap((group) => group.hooks ?? [])
      .map((hook) => String(hook.command ?? ""));
    assert.ok(
      !commands.some((command) => command.includes("cave-tools")),
      `${event} keeps a cave-tools hook after uninstall: ${commands.join(" | ")}`,
    );
  }
  assert.ok(
    !existsSync(join(context.home, ".claude", "hooks", "cave-tools-statusline.sh")),
    "uninstall removes the statusline script",
  );
  console.log("ok - uninstall removes statusline hooks");
}

async function main() {
  try {
    testLauncherShim();
    testStatuslineHookMigration();
    testStatuslineHookUninstall();
    await testShimSignal();
    console.log("launcher tests passed");
  } finally {
    rmSync(ROOT_FIXTURE, { recursive: true, force: true });
  }
}

main().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
