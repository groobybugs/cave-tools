#!/usr/bin/env node
// Exercise the actual stdio endpoint, not just handlers. Pass any built native
// binary as argv[2], or omit it for the built TypeScript reference.
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdtemp, readFile, rename, rm, symlink, utimes, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";

const dir = await mkdtemp(join(tmpdir(), "cave-smart-"));
const benchmark = process.argv.includes("--bench");
const binary = process.argv.slice(2).find(arg => arg !== "--bench");
const transport = new StdioClientTransport({
  command: binary ? resolve(binary) : process.execPath,
  args: binary ? ["mcp"] : [fileURLToPath(new URL("../dist/cli.js", import.meta.url)), "mcp"],
  env: { ...process.env, HOME: dir, CLAUDE_CONFIG_DIR: dir, CAVE_TOOLS_DATA_DIR: join(dir, "data"),
    CAVE_TOOLS_MODE: "strict", CAVE_TOOLS_DAEMON: "0", CAVE_TOOLS_PROFILE: "full" },
});
const client = new Client({ name: "smart-io", version: "1" });
const path = join(dir, "nested", "config.txt");
const digest = (s) => createHash("sha256").update(s).digest("hex");
async function call(tool, args, failure = false) {
  const result = await client.callTool({ name: "cave__" + tool, arguments: { file_path: path, ...args } });
  const text = result.content[0].text;
  assert.equal(Boolean(result.isError), failure, tool + ": " + text.slice(0, 240));
  return text;
}
async function bench() {
  // No edit flags needed: also works with an old binary for A/B runs.
  const file_path = join(dir, "warm.txt");
  const content = ("a".repeat(159) + "\n").repeat(100);
  await writeFile(file_path, content);
  assert.equal(await call("read", { file_path }), content);
  const samples = [];
  for (let i = 0; i < 550; i++) {
    const start = performance.now();
    const reply = await call("read", { file_path });
    const us = (performance.now() - start) * 1000;
    assert.match(reply, /unchanged since read/);
    if (i >= 50) samples.push(us);
  }
  samples.sort((a, b) => a - b);
  console.log(JSON.stringify({ binary: binary ?? "TypeScript", bytes: content.length, calls: samples.length,
    p50_us: Math.round(samples[249]), p95_us: Math.round(samples[474]) }));
}

async function check() {
  const { tools } = await client.listTools();
  const props = (name) => tools.find(t => t.name === "cave__" + name).inputSchema.properties;
  assert.equal(props("write").create_only.type, "boolean");
  assert.equal(props("edit").exact.type, "boolean");
  assert.equal(props("edit").edits.items.properties.exact.type, "boolean");

  const initial = "\uFEFFtimeout: 6000\r\nalpha alpha\r\n";
  await call("write", { create_only: true, content: initial });
  await call("write", { create_only: true, truncate: true }, true);
  await call("write", { create_only: "yes", content: "unsafe" }, true);
  if (process.platform !== "win32") {
    const link = join(dir, "dangling");
    const target = join(dir, "missing");
    await symlink(target, link);
    await call("write", { file_path: link, create_only: true, content: "unsafe" }, true);
    await assert.rejects(readFile(target), { code: "ENOENT" });
  }

  const edit = { exact: true, old_string: "timeout: 5000", new_string: "timeout: 7000" };
  const conflict = await call("edit", edit, true);
  assert.match(conflict, /timeout: 6000/);
  assert.ok(conflict.includes("file_hash: " + digest(initial)));
  await call("edit", { ...edit, old_string: "alpha" }, true);
  await call("edit", { ...edit, old_string: "6000", exact: null }, true);
  await call("edit", { edits: [{ ...edit, old_string: "6000", exact: "yes" }] }, true);
  const wrongEol = { ...edit, old_string: "timeout: 6000\n" };
  await call("edit", { edits: [wrongEol] }, true);
  await call("edit", { exact: true, edits: [{ ...wrongEol, exact: false }] }, true);
  await call("edit", { start_line: 1, end_line: 1, content: "no proof" }, true);
  assert.equal(await readFile(path, "utf8"), initial);
  const retry = { ...edit, old_string: "timeout: 6000", expected_hash: digest(initial) };
  await call("edit", retry);
  await call("edit", retry, true);
  assert.equal(await readFile(path, "utf8"), initial.replace("6000", "7000"));
  await call("edit", { exact: true, edits: [
    { old_string: "alpha", new_string: "beta", replace_all: true },
    { old_string: "7000", new_string: "8000" },
  ] });
  assert.equal(await readFile(path, "utf8"), "\uFEFFtimeout: 8000\r\nbeta beta\r\n");

  const fixed = new Date(1700000000000);
  const replace = async (file, value) => {
    await writeFile(file, value);
    await utimes(file, fixed, fixed);
  };
  await replace(path, "version A\n");
  assert.match(await call("read", {}), /version A/);
  assert.match(await call("read", {}), /unchanged since read/);
  await replace(path, "version B\n");
  assert.match(await call("read", {}), /version B/);
  await replace(path + ".next", "version C\n");
  await rename(path + ".next", path);
  assert.match(await call("read", {}), /version C/);
  assert.match(await call("read", { force: true }), /version C/);
  const numbered = await call("read", { line_numbers: true });
  const proof = numbered.match(/file_hash: ([a-f0-9]{16})/);
  assert.ok(proof && numbered.includes("range_checksum:"), "numbered edit proofs must survive force-full");
  await call("edit", { start_line: 1, end_line: 1, content: "version D", expected_hash: proof[1] });
  assert.match(await call("read", {}), /version D/);
  console.log("PASS smart I/O:", binary ?? "TypeScript");
}
try {
  await client.connect(transport);
  await (benchmark ? bench() : check());
} finally {
  await client.close();
  await transport.close();
  await rm(dir, { recursive: true, force: true });
}
