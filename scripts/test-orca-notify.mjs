#!/usr/bin/env node
// Tests for the opt-in Orca idle-wake completion bridge (TS worker side).

import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const NOTIFY_MODULE = pathToFileURL(path.join(ROOT, "dist", "runtime", "orca-notify.js")).href;
const JOB_WORKER = path.join(ROOT, "dist", "runtime", "job-worker.js");

const { notifyOrcaJobDone } = await import(NOTIFY_MODULE);

const ENV_KEYS = [
  "CAVE_TOOLS_ORCA_NOTIFY",
  "CAVE_TOOLS_JOB_NOTIFY",
  "CAVE_TOOLS_JOB_NOTIFY_MODE",
  "CAVE_TOOLS_JOB_NOTIFY_OUTPUT",
  "ORCA_TERMINAL_HANDLE",
  "ORCA_CLI_COMMAND",
  "ORCA_TEST_CAPTURE",
  "ORCA_TEST_EXIT",
  "CAVE_TOOLS_DATA_DIR",
];

const tempRoot = mkdtempSync(path.join(tmpdir(), "orca-notify-test-"));
let passed = 0;

function test(name, fn) {
  try {
    fn();
    passed++;
    console.log(`ok - ${name}`);
  } catch (error) {
    console.error(`not ok - ${name}`);
    throw error;
  }
}

function withEnv(overrides, fn) {
  const saved = new Map();
  for (const key of ENV_KEYS) saved.set(key, process.env[key]);
  for (const key of ENV_KEYS) delete process.env[key];
  for (const [key, value] of Object.entries(overrides)) {
    if (value !== undefined) process.env[key] = value;
  }
  try {
    return fn();
  } finally {
    for (const key of ENV_KEYS) {
      const value = saved.get(key);
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
  }
}

function makeCaseDir(label) {
  return mkdtempSync(path.join(tempRoot, `${label}-`));
}

function writeFakeOrca(dir, name) {
  if (process.platform === "win32") throw new Error("fake orca script requires POSIX");
  const file = path.join(dir, name);
  writeFileSync(
    file,
    "#!/bin/sh\n" +
      'if [ -n "$ORCA_TEST_CAPTURE" ]; then\n' +
      '  printf \'%s\\0\' "$@" > "$ORCA_TEST_CAPTURE"\n' +
      "fi\n" +
      'exit "${ORCA_TEST_EXIT:-0}"\n',
    { mode: 0o755 },
  );
  chmodSync(file, 0o755);
  return file;
}

function writeLog(file, content) {
  writeFileSync(file, content, { mode: 0o600 });
  return file;
}

function readCapture(capture) {
  if (!existsSync(capture)) return null;
  const buffer = readFileSync(capture);
  if (buffer.length === 0) return [];
  const parts = [];
  let start = 0;
  for (let i = 0; i < buffer.length; i++) {
    if (buffer[i] === 0) {
      parts.push(buffer.subarray(start, i).toString("utf8"));
      start = i + 1;
    }
  }
  if (start < buffer.length) parts.push(buffer.subarray(start).toString("utf8"));
  return parts;
}

function expectArgs(capture, handle, body) {
  assert.deepEqual(readCapture(capture), [
    "orchestration",
    "send",
    "--to",
    handle,
    "--subject",
    "cave job done",
    "--body",
    body,
  ]);
}

function clearCapture(capture) {
  rmSync(capture, { force: true });
}

function charCount(value) {
  return Array.from(value).length;
}

try {
  test("disabled by default", () => {
    const dir = makeCaseDir("disabled");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const log = writeLog(path.join(dir, "job.log"), "job output\n");
    withEnv(
      {
        ORCA_TEST_CAPTURE: capture,
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: "term_test",
        CAVE_TOOLS_DATA_DIR: path.join(dir, "data"),
      },
      () => {
        notifyOrcaJobDone("job-disabled", log, 7, null);
        assert.equal(readCapture(capture), null);
        process.env.CAVE_TOOLS_ORCA_NOTIFY = "0";
        notifyOrcaJobDone("job-disabled", log, 7, null);
        assert.equal(readCapture(capture), null);
      },
    );
  });

  test("enabled delivers redacted tail with exact args", () => {
    const dir = makeCaseDir("enabled");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const dataDir = path.join(dir, "data");
    const handle = "term_abc-123:foo.bar";
    const logPath = path.join(dir, "job.log");
    const content =
      "hello line\r\n" +
      "Authorization: Bearer supersecret123456\r\n" +
      `leak ${logPath} and ${dataDir}\n\n`;
    writeLog(logPath, content);
    withEnv(
      {
        CAVE_TOOLS_ORCA_NOTIFY: "  TrUe ",
        ORCA_TEST_CAPTURE: capture,
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: `  ${handle}  `,
        CAVE_TOOLS_DATA_DIR: dataDir,
      },
      () => {
        notifyOrcaJobDone("job-1", logPath, 7, null);
      },
    );
    expectArgs(
      capture,
      handle,
      "cave job job-1 exited with exit code 7\n" +
        "hello line\n" +
        "Authorization: Bearer [REDACTED:Bearer token]\n" +
        "leak [REDACTED:path] and [REDACTED:path]",
    );
  });

  test("CAVE_TOOLS_JOB_NOTIFY=off suppresses", () => {
    const dir = makeCaseDir("notify-off");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const log = writeLog(path.join(dir, "job.log"), "output\n");
    withEnv(
      {
        CAVE_TOOLS_ORCA_NOTIFY: "1",
        CAVE_TOOLS_JOB_NOTIFY: "  OfF ",
        ORCA_TEST_CAPTURE: capture,
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: "term_test",
        CAVE_TOOLS_DATA_DIR: path.join(dir, "data"),
      },
      () => {
        notifyOrcaJobDone("job-off", log, 2, null);
        assert.equal(readCapture(capture), null);
      },
    );
  });

  test("failures mode skips exit 0 and sends exit 7", () => {
    const dir = makeCaseDir("failures-mode");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const log = writeLog(path.join(dir, "job.log"), "failure line\n");
    withEnv(
      {
        CAVE_TOOLS_ORCA_NOTIFY: "1",
        CAVE_TOOLS_JOB_NOTIFY_MODE: " Failures ",
        ORCA_TEST_CAPTURE: capture,
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: "term_fail",
        CAVE_TOOLS_DATA_DIR: path.join(dir, "data"),
      },
      () => {
        notifyOrcaJobDone("job-zero", log, 0, null);
        assert.equal(readCapture(capture), null);
        notifyOrcaJobDone("job-seven", log, 7, null);
        expectArgs(capture, "term_fail", "cave job job-seven exited with exit code 7\nfailure line");
      },
    );
  });

  test("output mode off sends header only", () => {
    const dir = makeCaseDir("output-off");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const log = writeLog(path.join(dir, "job.log"), "line one\nline two\n");
    withEnv(
      {
        CAVE_TOOLS_ORCA_NOTIFY: "1",
        CAVE_TOOLS_JOB_NOTIFY_OUTPUT: " OFF ",
        ORCA_TEST_CAPTURE: capture,
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: "term_out",
        CAVE_TOOLS_DATA_DIR: path.join(dir, "data"),
      },
      () => {
        notifyOrcaJobDone("job-out", log, 3, null);
        expectArgs(capture, "term_out", "cave job job-out exited with exit code 3");
      },
    );
  });

  test("output mode failures omits output on success", () => {
    const dir = makeCaseDir("output-failures");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const log = writeLog(path.join(dir, "job.log"), "success output\n");
    withEnv(
      {
        CAVE_TOOLS_ORCA_NOTIFY: "1",
        CAVE_TOOLS_JOB_NOTIFY_OUTPUT: "failures",
        ORCA_TEST_CAPTURE: capture,
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: "term_out",
        CAVE_TOOLS_DATA_DIR: path.join(dir, "data"),
      },
      () => {
        notifyOrcaJobDone("job-ok", log, 0, null);
        expectArgs(capture, "term_out", "cave job job-ok exited with exit code 0");
        notifyOrcaJobDone("job-bad", log, 5, null);
        expectArgs(capture, "term_out", "cave job job-bad exited with exit code 5\nsuccess output");
      },
    );
  });

  test("log safety refuses symlink, missing, empty and non-regular logs", () => {
    const dir = makeCaseDir("log-safety");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const realLog = writeLog(path.join(dir, "real.log"), "secret-from-target\n");
    const symlinkLog = path.join(dir, "link.log");
    symlinkSync(realLog, symlinkLog);
    const missingLog = path.join(dir, "missing.log");
    const emptyLog = writeLog(path.join(dir, "empty.log"), "");
    const dirLog = path.join(dir, "logdir");
    mkdirSync(dirLog, { mode: 0o700 });
    const cases = [
      ["symlink", symlinkLog],
      ["missing", missingLog],
      ["empty", emptyLog],
      ["directory", dirLog],
    ];
    withEnv(
      {
        CAVE_TOOLS_ORCA_NOTIFY: "1",
        ORCA_TEST_CAPTURE: capture,
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: "term_safe",
        CAVE_TOOLS_DATA_DIR: path.join(dir, "data"),
      },
      () => {
        for (const [name, logPath] of cases) {
          clearCapture(capture);
          notifyOrcaJobDone("job-safe", logPath, 2, null);
          expectArgs(capture, "term_safe", "cave job job-safe exited with exit code 2");
          assert.ok(!readCapture(capture)[7].includes("secret-from-target"), name);
        }
      },
    );
  });

  test("security guards reject non-allowlisted commands and invalid handles", () => {
    const dir = makeCaseDir("guards");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const log = writeLog(path.join(dir, "job.log"), "output\n");
    withEnv(
      {
        CAVE_TOOLS_ORCA_NOTIFY: "1",
        ORCA_TEST_CAPTURE: capture,
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: "term_good",
        CAVE_TOOLS_DATA_DIR: path.join(dir, "data"),
      },
      () => {
        for (const name of ["sh", "curl"]) {
          process.env.ORCA_CLI_COMMAND = writeFakeOrca(dir, name);
          clearCapture(capture);
          notifyOrcaJobDone("job-sec", log, 1, null);
          assert.equal(readCapture(capture), null, `command ${name}`);
        }
        process.env.ORCA_CLI_COMMAND = fake;
        const invalidHandles = [
          "--bad",
          "-leading",
          "has space",
          "line\nbreak",
          "",
          "bad$handle",
          "a".repeat(129),
        ];
        for (const handle of invalidHandles) {
          process.env.ORCA_TERMINAL_HANDLE = handle;
          clearCapture(capture);
          notifyOrcaJobDone("job-sec", log, 1, null);
          assert.equal(readCapture(capture), null, `handle ${JSON.stringify(handle)}`);
        }
        process.env.ORCA_TERMINAL_HANDLE = "term_good";
        process.env.ORCA_CLI_COMMAND = writeFakeOrca(dir, "ORCA-IDE.EXE");
        clearCapture(capture);
        notifyOrcaJobDone("job-sec", log, 1, null);
        expectArgs(capture, "term_good", "cave job job-sec exited with exit code 1\noutput");
      },
    );
  });

  test("fails open when binary exits non-zero", () => {
    const dir = makeCaseDir("failopen");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const log = writeLog(path.join(dir, "job.log"), "output\n");
    withEnv(
      {
        CAVE_TOOLS_ORCA_NOTIFY: "1",
        ORCA_TEST_CAPTURE: capture,
        ORCA_TEST_EXIT: "9",
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: "term_failopen",
        CAVE_TOOLS_DATA_DIR: path.join(dir, "data"),
      },
      () => {
        assert.doesNotThrow(() => notifyOrcaJobDone("job-failopen", log, 4, null));
      },
    );
    expectArgs(capture, "term_failopen", "cave job job-failopen exited with exit code 4\noutput");
  });

  test("tail limits and truncation hint", () => {
    const dir = makeCaseDir("limits");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const lines = [];
    for (let i = 1; i <= 25; i++) {
      lines.push(`line-${String(i).padStart(2, "0")}-${"a".repeat(300)}`);
    }
    const log = writeLog(path.join(dir, "job.log"), `${lines.join("\n")}\n`);
    withEnv(
      {
        CAVE_TOOLS_ORCA_NOTIFY: "1",
        ORCA_TEST_CAPTURE: capture,
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: "term_limits",
        CAVE_TOOLS_DATA_DIR: path.join(dir, "data"),
      },
      () => {
        notifyOrcaJobDone("job-limits", log, 0, null);
      },
    );
    const hint =
      '... (truncated; call cave__bash_status { "jobId": "job-limits" } for full output)';
    const body = readCapture(capture)[7];
    assert.ok(body.endsWith(`\n${hint}`), body);
    const parts = body.slice(0, -(`\n${hint}`.length)).split("\n");
    assert.ok(parts.length > 1);
    assert.equal(parts[0], "cave job job-limits exited with exit code 0");
    const tailLines = parts.slice(1);
    assert.ok(tailLines.length <= 20);
    for (const line of tailLines) assert.ok(charCount(line) <= 240, `line length ${charCount(line)}`);
    const tail = tailLines.join("\n");
    assert.ok(charCount(tail) <= 1500, `tail length ${charCount(tail)}`);
    assert.ok(tail.includes("line-25-"));
    assert.ok(!tail.includes("line-01-"));

    clearCapture(capture);
    const bigLog = writeLog(path.join(dir, "big.log"), `${"z".repeat(20000)}\n`);
    withEnv(
      {
        CAVE_TOOLS_ORCA_NOTIFY: "1",
        ORCA_TEST_CAPTURE: capture,
        ORCA_CLI_COMMAND: fake,
        ORCA_TERMINAL_HANDLE: "term_limits",
        CAVE_TOOLS_DATA_DIR: path.join(dir, "data"),
      },
      () => {
        notifyOrcaJobDone("job-big", bigLog, 0, null);
      },
    );
    const bigBody = readCapture(capture)[7];
    assert.ok(bigBody.includes("... (truncated; call cave__bash_status"));
  });

  test("job-worker end-to-end preserves real exit code", () => {
    const dir = makeCaseDir("e2e");
    const capture = path.join(dir, "capture.bin");
    const fake = writeFakeOrca(dir, "orca-ide");
    const dataDir = path.join(dir, "data");
    const logPath = path.join(dir, "e2e.log");
    const resultPath = path.join(dir, "e2e.result.json");
    const command = `printf 'e2e line\\nAuthorization: Bearer supersecret123456\\n'; exit 7`;
    writeLog(
      logPath,
      `# cave-job jobe2e\n# command: ${command}\n# started: 2026-01-01T00:00:00.000Z\n\n`,
    );
    const env = { ...process.env };
    for (const key of ENV_KEYS) delete env[key];
    Object.assign(env, {
      CAVE_TOOLS_ORCA_NOTIFY: "1",
      ORCA_TEST_CAPTURE: capture,
      ORCA_TEST_EXIT: "9",
      ORCA_CLI_COMMAND: fake,
      ORCA_TERMINAL_HANDLE: "term_e2e",
      CAVE_TOOLS_DATA_DIR: dataDir,
    });
    const res = spawnSync(
      process.execPath,
      [JOB_WORKER, "jobe2e", logPath, resultPath, "/bin/sh", command],
      { env, encoding: "utf8", timeout: 15000 },
    );
    if (res.error) throw res.error;
    assert.equal(res.status, 7, `worker stderr=${res.stderr}`);
    const result = JSON.parse(readFileSync(resultPath, "utf8"));
    assert.equal(result.exitCode, 7);
    assert.equal(result.signal, null);
    expectArgs(
      capture,
      "term_e2e",
      "cave job jobe2e exited with exit code 7\n" +
        "e2e line\n" +
        "Authorization: Bearer [REDACTED:Bearer token]\n" +
        "\n" +
        "[cave-job exit=7]",
    );
    const body = readCapture(capture)[7];
    for (const forbidden of ["supersecret123456", "printf 'e2e", "# command:", logPath, dataDir]) {
      assert.ok(!body.includes(forbidden), `body leaked ${JSON.stringify(forbidden)}: ${body}`);
    }
  });
} finally {
  rmSync(tempRoot, { recursive: true, force: true });
}

console.log(`orca notify tests passed: ${passed}`);
