#!/usr/bin/env node
// Black-box contract for batch reads, editable grep hits, recovery messages,
// dry runs, rollback and trimmed diagnostics. Every engine must pass it.
// argv[2]: a built native binary or a dist/cli.js; default: this repo's dist.
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { chmod, mkdir, mkdtemp, readFile, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";

const target = resolve(process.argv[2] ?? fileURLToPath(new URL("../dist/cli.js", import.meta.url)));
const script = target.endsWith(".js");
const dir = await realpath(await mkdtemp(join(tmpdir(), "cave-agent-")));
const proj = join(dir, "proj");
await mkdir(proj);
const client = new Client({ name: "agent-io", version: "1" });
const transport = new StdioClientTransport({
  command: script ? process.execPath : target,
  args: script ? [target, "mcp"] : ["mcp"],
  cwd: proj,
  env: { ...process.env, HOME: dir, CLAUDE_CONFIG_DIR: dir, CAVE_TOOLS_DATA_DIR: join(dir, "data"),
    CAVE_TOOLS_MODE: "strict", CAVE_TOOLS_DAEMON: "0", CAVE_TOOLS_PROFILE: "full" },
});

const at = (name) => join(proj, name);
const sha = (value) => createHash("sha256").update(value).digest("hex");
const checksum = (lines, start, end) =>
  sha(start + ":" + end + "\n" + lines.slice(start - 1, end).join("\n")).slice(0, 8);
const tag = (line) => createHash("sha1").update(line).digest("hex").slice(0, 2);
const numbered = (lines, start, end) => lines.slice(start - 1, end)
  .map((line, i) => String(start + i).padStart(5, "0") + ":" + tag(line) + "| " + line).join("\n");

async function put(name, content) {
  await mkdir(dirname(at(name)), { recursive: true });
  await writeFile(at(name), content);
  return at(name);
}
async function raw(tool, args) {
  return client.callTool({ name: "cave__" + tool, arguments: args });
}
async function call(tool, args, failure = false) {
  const result = await raw(tool, args);
  assert.equal(Boolean(result.isError), failure, tool + ": " + result.content[0].text.slice(0, 400));
  return result.content[0].text;
}

const checks = {
  async schema() {
    const { tools } = await client.listTools();
    const schema = (name) => tools.find((tool) => tool.name === "cave__" + name).inputSchema;
    assert.equal(schema("grep").properties.edit_refs.type, "boolean");
    assert.equal(schema("edit").properties.dry_run.type, "boolean");
    assert.equal(schema("edit").properties.edits.items.properties.dry_run, undefined);
    assert.equal(schema("read").properties.file_paths.maxItems, 20);
    assert.equal(schema("read").properties.max_chars.default, 40000);
    assert.deepEqual(schema("read").properties.mode.enum, ["full", "signatures", "aggressive", "auto"]);
    assert.equal(schema("read").required, undefined);
  },

  async grepRefs() {
    const file = await put("refs/app.ts", "const timeout = 5000;\nconst other = 1;\n");
    const path = at("refs");
    const lines = ["const timeout = 5000;", "const other = 1;", ""];
    const ref = checksum(lines, 1, 1);
    assert.equal(await call("grep", { pattern: "timeout", path }), "app.ts:1: const timeout = 5000;");
    assert.equal(await call("grep", { pattern: "timeout", path, edit_refs: true }),
      "app.ts:1 [" + ref + "]: const timeout = 5000;");
    assert.equal(await call("grep", { pattern: "timeout", path, edit_refs: true, context: 1 }),
      "app.ts:1 [" + ref + "]: const timeout = 5000;\napp.ts-2- const other = 1;");
    const edit = { file_path: file, start_line: 1, end_line: 1, content: "const timeout = 9000;", expected_range_checksum: ref };
    await call("edit", edit);
    assert.equal(await readFile(file, "utf8"), "const timeout = 9000;\nconst other = 1;\n");
    assert.match(await call("edit", edit, true), /expected_range_checksum mismatch/);

    await put("refs2/crlf.txt", "\uFEFFneedle one\r\nneedle two\r\n");
    await put("refs2/lone.txt", "x\rneedle three\n");
    await put("refs2/wide.txt", "needle " + "w".repeat(2500) + "\n");
    const mixed = await call("grep", { pattern: "needle", path: at("refs2"), edit_refs: true });
    assert.ok(mixed.includes("crlf.txt:2 [" + checksum(["needle one", "needle two", ""], 2, 2) + "]: needle two"), mixed);
    assert.match(mixed, /lone\.txt:1: /);
    assert.match(mixed, /wide\.txt:1: needle w/);
  },

  async readBatch() {
    const a = await put("batch/a.txt", "alpha\n");
    const b = await put("batch/b.txt", "beta\n");
    const gone = at("batch/zzz-none.md");
    assert.equal(await call("read", { file_paths: [a, gone, "batch/b.txt", a] }),
      "=== " + a + " ===\nalpha\n\n\n=== " + gone + " === [error]\nFile not found: " + gone + "\n\n=== " + b + " ===\nbeta\n");
    const c = await put("batch/c.txt", "gamma\n");
    const d = await put("batch/d.txt", "delta\n");
    assert.equal(await call("read", { file_paths: [c, d], max_chars: 1 }),
      "=== " + c + " ===\ngamma\n\n\n[cave: 1 not read, max_chars reached: " + d + "]");
    assert.equal(await call("read", { file_path: d }), "delta\n", "a skipped file must not count as delivered");
    await call("read", { file_paths: [gone] }, true);
    const list = "file_paths must be an array of 1 to 20 non-empty strings.";
    for (const file_paths of [[], "x", [""], [1], Array(21).fill(a)]) {
      assert.equal(await call("read", { file_paths }, true), list);
    }
    assert.equal(await call("read", { file_paths: [a], file_path: a }, true), "Pass file_path or file_paths, not both.");
    assert.equal(await call("read", { file_paths: [a], max_chars: 0 }, true), "max_chars must be a number >= 1.");
    const png = Buffer.from("89504e470d0a1a0a0000", "hex");
    await writeFile(at("batch/p.png"), png);
    const media = await raw("read", { file_paths: [at("batch/p.png")] });
    assert.equal(media.content[0].text, "=== " + at("batch/p.png") + " ===\n(image attached)");
    assert.equal(media.content[1].data, png.toString("base64"));
  },

  async readAuto() {
    const body = (i) => "export function f" + i + "(a: number): number {\n  // a body line that is long enough to matter\n  return a + " + i + ";\n}\n";
    const big = await put("auto/big.ts", Array.from({ length: 100 }, (_, i) => body(i)).join(""));
    const signatures = Array.from({ length: 100 }, (_, i) => "export fn f" + i + "(a: number) → number").join("\n");
    assert.equal(await call("read", { file_path: big, mode: "auto" }),
      signatures + "\n\n[cave: signatures of 401 lines; use offset/limit or mode=full for bodies]");
    assert.match(await call("read", { file_path: big, mode: "auto", offset: 5 }), /^export function f1\(/);
    const small = await put("auto/small.ts", body(1));
    assert.equal(await call("read", { file_path: small, mode: "auto" }), body(1));
    const text = await put("auto/big.txt", "plain\n".repeat(300));
    assert.match(await call("read", { file_path: text, mode: "auto" }), /^plain\n[\s\S]*Use offset=201 and limit/);
  },

  async missingFile() {
    const far = await put("tree/lib/deep/widget.ts", "1\n");
    const near = await put("tree/other/src/Widget.ts", "2\n");
    await put("node_modules/x/widget.ts", "3\n");
    await put(".hidden/widget.ts", "4\n");
    await put("src/app.ts", "5\n");
    const missing = at("src/widget.ts");
    const hint = "\n\nDid you mean one of these?\n" + far + "\n" + near;
    assert.equal(await call("read", { file_path: missing }, true), "File not found: " + missing + hint);
    assert.equal(await call("edit", { file_path: missing, old_string: "a", new_string: "b" }, true),
      "Error: Cannot read file: " + missing + hint);
    const exact = await put("tree/zeta/src/widget.ts", "6\n");
    assert.ok((await call("read", { file_path: missing }, true)).includes("these?\n" + exact + "\n" + far));
    await rm(at("src/app.ts"));
    const app = await put("tree/app-file.ts", "7\n");
    assert.ok((await call("read", { file_path: at("no/such/dir/app-file.ts") }, true)).endsWith("\n" + app));
    // An unreadable directory is skipped, it does not end the search.
    await put("aaa-locked/x.ts", "8\n");
    await chmod(at("aaa-locked"), 0);
    try {
      assert.ok((await call("read", { file_path: at("no/such/dir/app-file.ts") }, true)).endsWith("\n" + app));
    } finally {
      await chmod(at("aaa-locked"), 0o755);
    }
  },

  async conflicts() {
    const file = await put("conflict.txt", "dup\nx\ndup\ndup dup\ndup\ndup\ndup\n");
    const text = "old_string is not unique (2+ matches). Add more context or set replace_all.\nMatches at lines 1, 3, 4, 5, 6, +1 more";
    const edit = { old_string: "dup", new_string: "one" };
    assert.equal(await call("edit", { file_path: file, ...edit }, true), "Error: " + text);
    assert.equal(await call("edit", { file_path: file, exact: true, ...edit }, true), "Error: " + text);
    assert.equal(await call("edit", { file_path: file, edits: [edit] }, true), "Error: edits[0]: " + text);

    const same = await put("same-line.txt", "x\ndup dup\n");
    assert.ok((await call("edit", { file_path: same, ...edit }, true)).endsWith("\nMatches at lines 2"));

    const crlf = await put("stale-crlf.txt", "l1\r\nl2\r\n");
    assert.ok((await call("edit", { file_path: crlf, start_line: 1, end_line: 1, content: "n", expected_hash: "deadbeef" }, true))
      .endsWith("\nwindow:\n" + numbered(["l1", "l2", ""], 1, 3) + "\nrange_checksum: 1-1:" + checksum(["l1", "l2", ""], 1, 1)));

    const lines = ["l1", "l2", "l3", "l4", "l5", "l6", ""];
    const stale = await put("stale.txt", lines.join("\n"));
    const head = "expected_hash mismatch — file changed since read. Re-run cave__read with line_numbers=true.\n" +
      "expected: deadbeef\nactual:   " + sha(lines.join("\n")).slice(0, 16) + "…";
    const range = { start_line: 4, end_line: 4, content: "new", expected_hash: "deadbeef" };
    const window = "\nwindow:\n" + numbered(lines, 2, 6) + "\nrange_checksum: 4-4:" + checksum(lines, 4, 4);
    assert.equal(await call("edit", { file_path: stale, ...range }, true), "Error: " + head + window);
    assert.equal(await call("edit", { file_path: stale, edits: [range] }, true), "Error: edits[0]: " + head + window);
    assert.equal(await call("edit", { file_path: stale, old_string: "l5", new_string: "x", expected_hash: "deadbeef" }, true),
      "Error: " + head + "\nold_string still matches once, at line 5.");
    assert.equal(await call("edit", { file_path: stale, ...range, end_line: 99 }, true), "Error: " + head);

    assert.equal(await call("write", { file_path: stale, content: "no", create_only: true }, true),
      "Error: cannot create " + stale + " (create_only: path exists or is not writable)\nexisting: 18 bytes, file_hash: " +
      sha(lines.join("\n")).slice(0, 16));
    assert.equal(await call("write", { file_path: proj, content: "no", create_only: true }, true),
      "Error: cannot create " + proj + " (create_only: path exists or is not writable)");
    assert.equal(await readFile(stale, "utf8"), lines.join("\n"));
  },

  async dryRun() {
    const one = await put("dry/one.txt", "a\nb\n");
    const two = await put("dry/two.txt", "c\n");
    const diffOne = "Dry run: " + one + "\n@@ -1,3 +1,3 @@\n a\n-b\n+B\n ";
    const diffTwo = "Dry run: " + two + "\n@@ -1,2 +1,2 @@\n-c\n+C\n ";
    const editOne = { file_path: one, old_string: "b", new_string: "B" };
    const editTwo = { file_path: two, old_string: "c", new_string: "C" };
    assert.equal(await call("edit", { ...editOne, dry_run: true }), diffOne);
    assert.equal(await call("edit", { file_path: one, start_line: 2, end_line: 2, content: "B",
      expected_hash: sha("a\nb\n"), dry_run: true }), diffOne);
    assert.equal(await call("edit", { edits: [editOne, editTwo], dry_run: true }), diffOne + "\n\n" + diffTwo);
    assert.equal(await call("edit", { ...editOne, dry_run: "yes" }, true), "Error: dry_run must be a boolean");
    assert.equal(await call("edit", { edits: [editOne], dry_run: 1 }, true), "Error: dry_run must be a boolean");
    assert.equal(await readFile(one, "utf8"), "a\nb\n");
    assert.equal(await readFile(two, "utf8"), "c\n");
  },

  async rollback() {
    if (process.platform === "win32" || process.getuid?.() === 0) return;
    const first = await put("roll/first.txt", "\uFEFFone\r\n");
    const second = await put("roll/second.txt", "two\n");
    const locked = await put("roll/locked.txt", "three\n");
    await chmod(locked, 0o444);
    const text = await call("edit", { edits: [
      { file_path: first, old_string: "one", new_string: "1" },
      { file_path: second, old_string: "two", new_string: "2" },
      { file_path: locked, old_string: "three", new_string: "3" },
    ] }, true);
    assert.ok(text.endsWith("\nFailed file (may be partially modified): " + locked +
      "\nFiles written before failure: " + first + ", " + second +
      "\nFiles not attempted: (none)\nRolled back: " + first + ", " + second), text);
    assert.equal(await readFile(first, "utf8"), "\uFEFFone\r\n");
    assert.equal(await readFile(second, "utf8"), "two\n");
    assert.equal(await call("read", { file_path: second }), "two\n");
  },

  async bashDiagnostics() {
    if (process.platform === "win32") return;
    const noise = (from, to) => "i=" + from + "; while [ $i -le " + to + " ]; do echo \"info step $i of the build\"; i=$((i+1)); done; ";
    const middle = "echo 'src/a.ts(3,5): error TS2322: bad type'; echo 'error[E0308]: mismatched types'; echo '  --> src/main.rs:4:9'; " +
      "echo 'pkg/x.go:7:2: undefined: y'; echo 'src/a.ts(3,5): error TS2322: bad type'; ";
    const command = noise(1, 80) + middle + noise(81, 200);
    const prefix = "[cave: 3 diagnostics from the trimmed output]\nsrc/a.ts(3,5): error TS2322: bad type\n" +
      "error[E0308]: mismatched types (src/main.rs:4:9)\npkg/x.go:7:2: undefined: y\n\n";
    const failed = await call("bash", { command: command + "exit 2", description: "noisy failure" }, true);
    assert.ok(failed.startsWith(prefix + "info step 1 of the build\n"), failed.slice(0, 400));
    assert.match(failed, /\[cave: full output \(\d+ lines\) at /);
    assert.ok(failed.endsWith("\n\n[exit: 2]"));
    assert.doesNotMatch(await call("bash", { command, description: "noisy success" }), /diagnostics? from the trimmed/);
    const short = await call("bash", { command: "echo 'src/a.ts(3,5): error TS2322: bad'; exit 1", description: "short failure" }, true);
    assert.equal(short.split("TS2322").length, 2, short);
  },
};

let failures = 0;
try {
  await client.connect(transport);
  for (const [name, check] of Object.entries(checks)) {
    try {
      await check();
      console.log("ok   " + name);
    } catch (error) {
      failures += 1;
      console.log("FAIL " + name + "\n" + String(error.message ?? error).slice(0, 1500));
    }
  }
} finally {
  await client.close();
  await rm(dir, { recursive: true, force: true });
}
console.log((failures ? "FAIL" : "PASS") + " agent I/O: " + target);
process.exitCode = failures ? 1 : 0;
