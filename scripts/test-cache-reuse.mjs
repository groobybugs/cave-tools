#!/usr/bin/env node
// Controlled fixture for dedup under adaptive force-full (shouldForceFull).
//
// Bug under test: when shouldForceFull(file) is true (high bounce rate for the
// extension, or a recent edit), cave__read delivered the full text on EVERY
// repeat and never reached the unchanged-stub check below it. An exact,
// unchanged, plain-full repeat therefore re-sent the whole body forever.
//
// Fixed contract asserted here:
//   - exact plain-full repeats stub ONLY when that exact delivery
//     (mode/offset/limit/numbered key, this session) was already delivered
//     since the last recorded edit for the file;
//   - recent-edit FIRST read after an edit is still fresh full text;
//   - explicit force=true, numbered views, distinct ranges (first delivery),
//     other sessions, and subagent context never stub via this path;
//   - changed content never stubs;
//   - separate diagnostic counters (coldFirst / forcedBypassed /
//     repeatedMiss / hit) are exposed via the in-memory cache stats API,
//     alongside (not instead of) the legacy hits/misses counts.
//
// Requires a fresh build (`pnpm build`) because it imports dist/.
// All fixtures live in a synthetic temp dir; CAVE_TOOLS_DATA_DIR and
// CLAUDE_CONFIG_DIR point there too, so no live state is touched.
// Usage: node scripts/test-cache-reuse.mjs   (KEEP=1 keeps temp fixtures)

import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const DIST_READ = join(ROOT, "dist", "tools", "read.js");
const DIST_UTILS = join(ROOT, "dist", "compression", "utils.js");
if (!existsSync(DIST_READ) || !existsSync(DIST_UTILS)) {
  console.error("test-cache-reuse: dist/ missing — run `pnpm build` first");
  process.exit(2);
}

// Isolated state BEFORE importing dist (SQLite/registry paths resolve lazily
// from here). Prefer /tmp/opencode like scripts/run-tests.mjs.
const fixtureRoot = (() => {
  const preferred = process.platform === "linux" ? join("/tmp", "opencode") : tmpdir();
  try {
    mkdirSync(preferred, { recursive: true, mode: 0o700 });
    return mkdtempSync(join(preferred, "cave-tools-cache-reuse-"));
  } catch {
    return mkdtempSync(join(tmpdir(), "cave-tools-cache-reuse-"));
  }
})();
process.env.CAVE_TOOLS_DATA_DIR = join(fixtureRoot, "data");
process.env.CLAUDE_CONFIG_DIR = join(fixtureRoot, "claude");
process.env.CAVE_TOOLS_DAEMON = "0";
delete process.env.CAVE_TOOLS_IMPL;
delete process.env.CAVE_TOOLS_GO_BIN;
delete process.env.CAVE_TOOLS_FORCE_FRESH;
for (const key of Object.keys(process.env)) {
  if (/(?:^|_)TASK_ID$/.test(key) || key === "CLAUDE_CODE_SUBAGENT" || key === "ANTHROPIC_SUBAGENT" || key === "CURSOR_TASK_ID" || key === "CLINE_TASK_ID") {
    delete process.env[key];
  }
}

const { readTool } = await import(pathToFileURL(DIST_READ).href);
const utils = await import(pathToFileURL(DIST_UTILS).href);
const {
  resetCache,
  resetStats,
  resetSubagentContextCache,
  recordRead,
  recordEdit,
  shouldForceFull,
  getCacheStats,
} = utils;

let passed = 0;
function check(condition, message) {
  assert.ok(condition, message);
  passed++;
  console.log(`ok ${passed} - ${message}`);
}

async function reset() {
  resetCache();
  await resetStats();
  resetSubagentContextCache?.();
}

async function read(args) {
  const result = await readTool.handler(args);
  assert.equal(result.isError, undefined, `read failed: ${JSON.stringify(args)} -> ${result.content?.[0]?.text}`);
  return String(result.content[0].text);
}

const isStub = (text) => text.startsWith("<file unchanged since read #");

// Drive the extension bounce rate to >= 0.3 (2 bounces / 4 reads = 0.5) so
// shouldForceFull() is true for every .txt file, without touching fixtures.
function forceBounce(dir) {
  const a = join(dir, "dummy-a.txt");
  const b = join(dir, "dummy-b.txt");
  recordRead(a, true, 50);
  recordRead(a, false, 500);
  recordRead(b, true, 30);
  recordRead(b, false, 400);
}

function diagnostics() {
  if (typeof utils.getDedupDiagnostics === "function") return utils.getDedupDiagnostics();
  return getCacheStats().diagnostics;
}

const dir = join(fixtureRoot, "fixtures");
mkdirSync(dir, { recursive: true, mode: 0o700 });

try {
  // A. Main regression: bounce-forced exact plain-full repeats must stub.
  {
    await reset();
    const file = join(dir, "a.txt");
    const body = "alpha body\nline two\nline three\n";
    writeFileSync(file, body, "utf-8");
    forceBounce(dir);
    check(shouldForceFull(file), "A precondition: shouldForceFull true (bounce rate)");
    const first = await read({ file_path: file });
    check(first === body, "A1 first bounce-forced read delivers full body");
    const second = await read({ file_path: file });
    check(isStub(second), "A2 exact unchanged repeat under force-full stubs (was: full body every time)");
    const third = await read({ file_path: file });
    check(isStub(third), "A3 second exact repeat under force-full still stubs");
    const forced = await read({ file_path: file, force: true });
    check(forced === body, "A4 explicit force=true still delivers full body");
  }

  // B. Recent edit: FIRST read after the edit is fresh; only repeats of that
  //    fresh delivery (since the edit) may stub.
  {
    await reset();
    const file = join(dir, "b.txt");
    const body = "recent edit body\n";
    writeFileSync(file, body, "utf-8");
    const first = await read({ file_path: file });
    check(first === body, "B1 first read delivers full body");
    recordEdit(file); // seq only; deliberately no invalidate, content unchanged
    check(shouldForceFull(file), "B precondition: recent edit forces full");
    const afterEdit = await read({ file_path: file });
    check(afterEdit === body && !isStub(afterEdit), "B2 first read after edit is fresh full, not stub");
    const repeat = await read({ file_path: file });
    check(isStub(repeat), "B3 repeat of the post-edit delivery stubs");
  }

  // C. Distinct ranges first-deliver; numbered views never stub via this path.
  {
    await reset();
    const file = join(dir, "c.txt");
    const lines = Array.from({ length: 10 }, (_, i) => `line ${i + 1}`);
    writeFileSync(file, `${lines.join("\n")}\n`, "utf-8");
    forceBounce(dir);
    const first = await read({ file_path: file });
    check(first === `${lines.join("\n")}\n`, "C1 default full read");
    const range = await read({ file_path: file, offset: 3, limit: 2 });
    check(!isStub(range) && range.includes("line 3") && range.includes("line 4") && !range.includes("line 5"),
      "C2 distinct range first delivery is that range, not a stub");
    const rangeRepeat = await read({ file_path: file, offset: 3, limit: 2 });
    check(isStub(rangeRepeat), "C3 exact repeat of that delivered range stubs");
    const numbered = await read({ file_path: file, line_numbers: true });
    check(!isStub(numbered) && numbered.includes("cave_edit_meta"), "C4 numbered view delivers numbered full");
    forceBounce(dir); // restore bounce rate >= 0.3 so the numbered repeat is decided under force-full
    const numberedRepeat = await read({ file_path: file, line_numbers: true });
    // Forced-block numbered bodies carry line tags but (pre-existing) no
    // cave_edit_meta footer; the invariant is numbered full, never a stub.
    check(!isStub(numberedRepeat) && numberedRepeat.includes("line 1"),
      "C5 numbered repeat under force-full still delivers numbered full (plain-only optimization)");
  }

  // D. Session isolation: another session gets fresh content under force-full.
  {
    await reset();
    const file = join(dir, "d.txt");
    const body = "shared body\n";
    writeFileSync(file, body, "utf-8");
    forceBounce(dir);
    const a1 = await read({ file_path: file, __sessionId: "cache-reuse-a" });
    check(a1 === body, "D1 session A first read full");
    const a2 = await read({ file_path: file, __sessionId: "cache-reuse-a" });
    check(isStub(a2), "D2 session A repeat stubs");
    const b1 = await read({ file_path: file, __sessionId: "cache-reuse-b" });
    check(b1 === body && !isStub(b1), "D3 session B first read full (no cross-session stub)");
    const b2 = await read({ file_path: file, __sessionId: "cache-reuse-b" });
    check(isStub(b2), "D4 session B repeat stubs");
  }

  // E. Changed content never stubs.
  {
    await reset();
    const file = join(dir, "e.txt");
    writeFileSync(file, "before change\nline two\n", "utf-8");
    forceBounce(dir);
    const first = await read({ file_path: file });
    check(first.includes("before change"), "E1 first read full");
    const repeat = await read({ file_path: file });
    check(isStub(repeat), "E2 unchanged repeat stubs");
    writeFileSync(file, "CHANGED-MARKER brand new\n", "utf-8");
    const changed = await read({ file_path: file });
    check(!isStub(changed) && changed.includes("CHANGED-MARKER"),
      "E3 changed content is delivered (full or diff), never stubbed");
  }

  // F. Subagent context never stubs via this path.
  {
    await reset();
    const file = join(dir, "f.txt");
    const body = "subagent body\n";
    writeFileSync(file, body, "utf-8");
    forceBounce(dir);
    process.env.CAVE_TOOLS_FORCE_FRESH = "1";
    resetSubagentContextCache?.();
    try {
      const first = await read({ file_path: file });
      check(first === body, "F1 subagent first read full");
      const second = await read({ file_path: file });
      check(second === body && !isStub(second), "F2 subagent repeat still full (no stub)");
    } finally {
      delete process.env.CAVE_TOOLS_FORCE_FRESH;
      resetSubagentContextCache?.();
    }
  }

  // G. Diagnostics: separate counters, legacy counts untouched by the new API.
  {
    await reset();
    const file = join(dir, "g.txt");
    const body = "diagnostics body\n";
    writeFileSync(file, body, "utf-8");
    forceBounce(dir);
    const first = await read({ file_path: file }); // coldFirst + forcedBypassed
    check(first === body, "G1 cold first read under force-full");
    recordEdit(file);
    const afterEdit = await read({ file_path: file }); // repeatedMiss + forcedBypassed (first fresh)
    check(afterEdit === body, "G2 post-edit first read fresh");
    const repeat = await read({ file_path: file }); // hit
    check(isStub(repeat), "G3 post-edit repeat stubs");

    const diag = diagnostics();
    check(diag !== undefined && diag !== null, "G4 diagnostics exposed via cache stats API");
    assert.deepEqual(
      {
        coldFirst: diag.coldFirst,
        forcedBypassed: diag.forcedBypassed,
        repeatedMiss: diag.repeatedMiss,
        hit: diag.hit,
      },
      { coldFirst: 1, forcedBypassed: 2, repeatedMiss: 1, hit: 1 },
      "G5 diagnostic counters classify cold/forced/repeated-miss/hit exactly",
    );
    passed++;
    console.log(`ok ${passed} - G5 diagnostic counters classify cold/forced/repeated-miss/hit exactly`);
    const legacy = getCacheStats();
    check(legacy.hits === 1 && legacy.misses === 2 && legacy.total === 3,
      `G6 legacy counts unchanged semantics (hits=${legacy.hits} misses=${legacy.misses} total=${legacy.total})`);
    check(legacy.diagnostics !== undefined, "G7 getCacheStats() also carries diagnostics (TS in-memory API)");
  }

  console.log(`\ntest-cache-reuse: all ${passed} checks passed`);
} catch (error) {
  console.error(`\ntest-cache-reuse: FAIL: ${error?.message ?? error}`);
  process.exitCode = 1;
} finally {
  if (process.env.KEEP === "1") {
    console.error(`test-cache-reuse: keeping fixtures at ${fixtureRoot}`);
  } else {
    try {
      rmSync(fixtureRoot, { recursive: true, force: true });
    } catch {
      // best-effort cleanup
    }
  }
}
