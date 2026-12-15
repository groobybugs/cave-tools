#!/usr/bin/env node
import assert from "node:assert/strict";
import { spawnSync as spawn } from "node:child_process";
import { fileURLToPath } from "node:url";
const bench = fileURLToPath(new URL("./adoption-bench.mjs", import.meta.url));
const run = (args, input = "") => spawn(process.execPath, [bench, ...args], { input, encoding: "utf8" });
const json = (r) => { assert.equal(r.status, 0, r.stderr); return JSON.parse(r.stdout); };
let failed = false;
const test = (name, fn) => { try { fn(); console.log(`PASS ${name}`); } catch (e) { failed = true; console.error(`FAIL ${name}: ${e.message}`); } };
const cliError = (args, input, pattern) => {
  const r = run(args, input);
  assert.equal(r.status, 2, `expected exit 2, got ${r.status}`);
  assert.match(r.stderr, pattern);
};
const obs = (...rows) => rows.map((r) => JSON.stringify(r)).join("\n");
test("help format lists commands, hosts, routes, schema", () => {
  const r = run(["--help"]);
  assert.equal(r.status, 0);
  for (const s of ["Usage:", "list", "score --host", "codex, claude, opencode, cursor", "shell preference: native-shell on claude/opencode", "runtime env", "category", "success", "Errors exit 2"]) assert.ok(r.stdout.includes(s), `missing help: ${s}`);
  assert.equal(run(["score", "--help"]).status, 0);
});
test("list emits repo-specific neutral prompts with one firstOperation", () => {
  const prompts = json(run(["list"]));
  assert.deepEqual(prompts.map((p) => p.category), ["read", "search", "edit", "shell", "jobs"]);
  for (const p of prompts) {
    assert.doesNotMatch(p.prompt, /cave__|cave-tools|native-shell|cave__bash|codex|claude|opencode|cursor/i);
    assert.ok(p.firstOperation && p.firstOperation.trim(), "firstOperation required");
  }
  const text = prompts.map((p) => `${p.firstOperation} ${p.prompt}`).join("\n");
  for (const s of ["package.json", "CAVE_TOOLS_FILTER_BASH", "version value from 0.6.1 to 0.6.2", "git status --short", "pnpm test", "after required read"]) assert.ok(text.includes(s), `missing task: ${s}`);
});
test("correct routes and success scored separately; apply_patch valid edit", () => {
  const lines = obs(
    { category: "read", tool: "cave__read", success: true }, { category: "search", tool: "cave__grep", success: true },
    { category: "edit", tool: "cave-tools_cave__edit", success: true }, { category: "edit", tool: "cave__apply_patch", success: true },
    { category: "shell", tool: "Bash", success: false }, { category: "jobs", tool: "cave__bash_start", success: true });
  const out = json(run(["score", "--host", "claude"], lines));
  assert.equal(out.total, 6);
  assert.deepEqual(out.route, { correct: 6, incorrect: 0 });
  assert.deepEqual(out.success, { succeeded: 5, failed: 1 });
  const shell = out.observations[4];
  assert.equal(shell.expected, "native-shell");
  assert.equal(shell.routeOk, true);
  assert.equal(shell.success, false);
  assert.equal("filteredNativeShell" in shell, false);
  assert.equal(out.shellPreference, "native-shell");
});
test("incorrect routes fail route score without changing success", () => {
  const out = json(run(["score", "--host=codex"], obs(
    { category: "shell", tool: "shell", success: true }, { category: "read", tool: "Read", success: false },
    { category: "search", tool: "cave__grep", success: true })));
  assert.deepEqual(out.route, { correct: 1, incorrect: 2 });
  assert.deepEqual(out.success, { succeeded: 2, failed: 1 });
  assert.equal(out.observations[0].expected, "cave__bash");
  assert.equal(out.observations[0].routeOk, false);
  assert.equal(out.observations[0].success, true);
  assert.equal(out.shellPreference, "cave__bash");
});
test("cursor and opencode policies accept canonical native-shell input", () => {
  const cursor = json(run(["score", "--host", "cursor"], obs(
    { category: "shell", tool: "native-shell", success: true }, { category: "shell", tool: "cave__bash", success: true },
    { category: "edit", tool: "cave__apply_patch", success: true })));
  assert.equal(cursor.shellPreference, "cave__bash");
  assert.deepEqual(cursor.route, { correct: 2, incorrect: 1 });
  assert.equal(cursor.observations[0].route, "native-shell");
  assert.equal(cursor.observations[0].expected, "cave__bash");
  assert.equal(cursor.observations[0].routeOk, false);
  assert.equal(cursor.observations[2].routeOk, true);
  const opencode = json(run(["score", "--host", "opencode"], obs(
    { category: "shell", tool: "native-shell", success: false })));
  assert.equal(opencode.shellPreference, "native-shell");
  assert.deepEqual(opencode.route, { correct: 1, incorrect: 0 });
  assert.deepEqual(opencode.success, { succeeded: 0, failed: 1 });
  assert.equal(opencode.observations[0].routeOk, true);
  assert.equal("filteredNativeShellValid" in opencode, false);
});
test("invalid data returns explicit errors", () => {
  cliError(["score", "--host", "vim"], "", /invalid host "vim"/);
  cliError(["score"], "", /score requires --host/);
  cliError(["score", "--host", "claude"], "{bad", /invalid JSON at line 1/);
  cliError(["score", "--host", "claude"], "[]", /invalid observation at line 1/);
  cliError(["score", "--host", "claude"], obs({ category: "read", tool: "cave__read", success: true }, { category: "bogus", tool: "x", success: true }), /invalid category at line 2/);
  cliError(["score", "--host", "claude"], obs({ category: "read", tool: "", success: true }), /invalid tool at line 1/);
  cliError(["score", "--host", "claude"], obs({ category: "read", tool: "cave__read", success: "yes" }), /invalid success at line 1/);
  cliError(["score", "--host", "claude", "--bogus"], "", /unknown argument: --bogus/);
  cliError(["bogus"], "", /unknown command: bogus/);
});
if (failed) process.exitCode = 1;
