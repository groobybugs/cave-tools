import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  unlinkSync,
  utimesSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const root = mkdtempSync(join(tmpdir(), "cave-job-ownership-"));
process.env.CAVE_TOOLS_DATA_DIR = join(root, "data");
process.env.CLAUDE_CONFIG_DIR = join(root, "claude");

const jobs = await import("../dist/runtime/jobs.js");
const storage = await import("../dist/storage/db.js");
const identity = await import("../dist/runtime/job-identity.js");

const createdRows = [];
const createdPaths = [];
const children = [];

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const isAlive = (pid) => {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
};

function spawnSleeper() {
  const child = spawn("sleep", ["30"], { detached: true, stdio: "ignore" });
  if (!child.pid) throw new Error("helper sleep did not start");
  children.push(child);
  return child;
}

function cleanupChild(child) {
  if (!child.pid) return;
  try {
    process.kill(-child.pid, "SIGKILL");
  } catch {
    try {
      process.kill(child.pid, "SIGKILL");
    } catch {
      // Already gone.
    }
  }
}

async function spawnStuck() {
  const ready = join(root, `stuck-ready-${children.length}`);
  const child = spawn("/bin/sh", ["-c", `trap '' TERM; touch '${ready}'; while :; do sleep 1; done`], {
    detached: true,
    stdio: "ignore",
  });
  if (!child.pid) throw new Error("stuck helper did not start");
  children.push(child);
  const deadline = Date.now() + 2000;
  while (!existsSync(ready)) {
    if (Date.now() >= deadline) throw new Error("stuck helper did not install SIGTERM trap");
    await sleep(10);
  }
  return child;
}

function writeIdentity(id, pid, startTime) {
  mkdirSync(storage.jobsDir(), { recursive: true, mode: 0o700 });
  writeFileSync(
    identity.identityPathFor(id),
    `${JSON.stringify({ version: 1, jobId: id, pid, startTime })}\n`,
    { mode: 0o600 },
  );
  createdPaths.push(identity.identityPathFor(id));
}

function mkSyntheticJob(id, pid, { result, resultLog } = {}) {
  mkdirSync(storage.jobsDir(), { recursive: true, mode: 0o700 });
  const logPath = join(root, `${id}.log`);
  writeFileSync(logPath, resultLog ?? "fake log\n", { mode: 0o600 });
  createdPaths.push(logPath);
  storage.insertJob({
    jobId: id,
    pid,
    sessionId: "ownership-test",
    command: "fake",
    workdir: null,
    startedAt: Date.now() - 1000,
    endedAt: null,
    exitCode: null,
    signal: null,
    state: "running",
    logPath,
  });
  createdRows.push(id);
  if (result) {
    writeFileSync(jobs.resultPathFor(id), `${JSON.stringify(result)}\n`, { mode: 0o600 });
    createdPaths.push(jobs.resultPathFor(id));
  }
  return id;
}

try {
  // Normal Linux cancellation still works and identity metadata is persisted
  // for the detached worker, then cleaned up on completion.
  if (process.platform === "linux") {
    const job = await jobs.startJob({ command: "sleep 30", sessionId: "ownership-normal" });
    createdRows.push(job.jobId);
    createdPaths.push(job.logPath);
    createdPaths.push(jobs.resultPathFor(job.jobId));
    assert.ok(existsSync(identity.identityPathFor(job.jobId)), "identity sidecar written");
    const record = JSON.parse(readFileSync(identity.identityPathFor(job.jobId), "utf-8"));
    assert.equal(record.version, 1);
    assert.equal(record.jobId, job.jobId);
    assert.equal(record.pid, job.pid);
    assert.equal(record.startTime, identity.readProcessBirthIdentity(job.pid));

    const stopped = jobs.stopJob(job.jobId, "SIGTERM");
    assert.equal(stopped?.state, "killed");
    const deadline = Date.now() + 5000;
    while (existsSync(identity.identityPathFor(job.jobId)) || isAlive(job.pid)) {
      assert.ok(Date.now() < deadline, "stopped job and identity metadata clean up");
      await sleep(20);
    }
  }

  // Delayed SIGKILL escalation rechecks the same birth identity before
  // signalling: matching kills a stuck job, mismatch skips safely.
  if (process.platform === "linux") {
    const stuck = await spawnStuck();
    const id = "j-ownership-delayed-match";
    mkSyntheticJob(id, stuck.pid);
    const startTime = identity.readProcessBirthIdentity(stuck.pid);
    assert.ok(startTime, "read helper birth identity");
    writeIdentity(id, stuck.pid, startTime);
    const stopped = jobs.stopJob(id, "SIGTERM");
    assert.equal(stopped?.state, "killed");
    assert.ok(isAlive(stuck.pid), "stuck process survives SIGTERM until escalation");
    const deadline = Date.now() + 5000;
    while (isAlive(stuck.pid)) {
      assert.ok(Date.now() < deadline, "matching identity escalates to SIGKILL");
      await sleep(20);
    }
  }

  if (process.platform === "linux") {
    const stuck = await spawnStuck();
    const id = "j-ownership-delayed-mismatch";
    mkSyntheticJob(id, stuck.pid);
    const startTime = identity.readProcessBirthIdentity(stuck.pid);
    assert.ok(startTime, "read helper birth identity");
    writeIdentity(id, stuck.pid, startTime);
    const stopped = jobs.stopJob(id, "SIGTERM");
    assert.equal(stopped?.state, "killed");
    writeFileSync(
      identity.identityPathFor(id),
      `${JSON.stringify({ version: 1, jobId: id, pid: stuck.pid, startTime: "0" })}\n`,
      { mode: 0o600 },
    );
    const until = Date.now() + 3400;
    while (Date.now() < until) await sleep(50);
    assert.ok(isAlive(stuck.pid), "delayed SIGKILL skips mismatched birth identity");
  }

  // A live unrelated PID with no identity must not keep a synthetic running
  // row alive or be signalled.
  if (process.platform === "linux") {
    const unrelated = spawnSleeper();
    const id = mkSyntheticJob("j-ownership-no-identity", unrelated.pid);
    const info = jobs.getJobInfo(id);
    assert.equal(info?.state, "lost", "missing identity fails safe");
    const stopped = jobs.stopJob(id, "SIGKILL");
    assert.equal(stopped?.state, "lost");
    assert.ok(isAlive(unrelated.pid), "unrelated process without identity was not signalled");
  }

  // A mismatched birth identity is rejected before any signal.
  if (process.platform === "linux") {
    const unrelated = spawnSleeper();
    const id = "j-ownership-mismatch";
    mkdirSync(storage.jobsDir(), { recursive: true, mode: 0o700 });
    writeFileSync(
      identity.identityPathFor(id),
      `${JSON.stringify({ version: 1, jobId: id, pid: unrelated.pid, startTime: "0" })}\n`,
      { mode: 0o600 },
    );
    createdPaths.push(identity.identityPathFor(id));
    mkSyntheticJob(id, unrelated.pid);
    const info = jobs.getJobInfo(id);
    assert.equal(info?.state, "lost", "mismatched identity fails safe");
    const stopped = jobs.stopJob(id, "SIGKILL");
    assert.equal(stopped?.state, "lost");
    assert.ok(isAlive(unrelated.pid), "unrelated process with mismatched identity was not signalled");
  }

  // A matching completion sidecar is authoritative before recovered PID
  // liveness and clears stale identity metadata.
  {
    const unrelated = spawnSleeper();
    const id = mkSyntheticJob("j-ownership-result-priority", unrelated.pid, {
      result: {
        version: 1,
        jobId: "j-ownership-result-priority",
        endedAt: 1700000000123,
        exitCode: 6,
        signal: null,
      },
    });
    mkdirSync(storage.jobsDir(), { recursive: true, mode: 0o700 });
    writeFileSync(identity.identityPathFor(id), "{}\n", { mode: 0o600 });
    createdPaths.push(identity.identityPathFor(id));
    const info = jobs.getJobInfo(id);
    assert.equal(info?.state, "exited");
    assert.equal(info?.exitCode, 6);
    assert.ok(!existsSync(identity.identityPathFor(id)), "status cleanup removes identity");
    assert.ok(isAlive(unrelated.pid), "unrelated process was not signalled");
  }

  // Pruning removes identity sidecars for ended rows and old orphans while
  // preserving metadata for running rows.
  {
    const old = new Date(Date.now() - 48 * 60 * 60 * 1000);
    const activeId = "j-ownership-prune-active";
    const endedId = "j-ownership-prune-ended";
    mkdirSync(storage.jobsDir(), { recursive: true, mode: 0o700 });
    const activeLog = join(root, `${activeId}.log`);
    const endedLog = join(root, `${endedId}.log`);
    writeFileSync(activeLog, "active\n", { mode: 0o600 });
    writeFileSync(endedLog, "done\n", { mode: 0o600 });
    createdPaths.push(activeLog, endedLog);
    for (const id of [activeId, endedId]) {
      const identityPath = identity.identityPathFor(id);
      writeFileSync(identityPath, "{}\n", { mode: 0o600 });
      utimesSync(identityPath, old, old);
      createdPaths.push(identityPath);
    }
    const endedResult = jobs.resultPathFor(endedId);
    writeFileSync(endedResult, "{}\n", { mode: 0o600 });
    utimesSync(endedResult, old, old);
    createdPaths.push(endedResult);
    const orphanIdentity = join(storage.jobsDir(), "j-ownership-orphan.identity.json");
    writeFileSync(orphanIdentity, "{}\n", { mode: 0o600 });
    utimesSync(orphanIdentity, old, old);
    createdPaths.push(orphanIdentity);

    storage.insertJob({
      jobId: activeId,
      pid: process.pid,
      sessionId: "ownership-test",
      command: "active",
      workdir: null,
      startedAt: old.getTime(),
      endedAt: null,
      exitCode: null,
      signal: null,
      state: "running",
      logPath: activeLog,
    });
    createdRows.push(activeId);
    storage.insertJob({
      jobId: endedId,
      pid: process.pid,
      sessionId: "ownership-test",
      command: "done",
      workdir: null,
      startedAt: old.getTime(),
      endedAt: old.getTime(),
      exitCode: 0,
      signal: null,
      state: "exited",
      logPath: endedLog,
    });
    createdRows.push(endedId);

    jobs.pruneJobs();
    assert.ok(!existsSync(identity.identityPathFor(endedId)), "ended identity pruned");
    assert.ok(!existsSync(orphanIdentity), "old orphan identity pruned");
    assert.ok(existsSync(identity.identityPathFor(activeId)), "running identity preserved");
  }

  console.log("job ownership tests passed");
} finally {
  for (const child of children) cleanupChild(child);
  for (const id of createdRows) {
    try {
      storage.deleteJob(id);
    } catch {
      // Best effort.
    }
  }
  for (const path of createdPaths) {
    try {
      unlinkSync(path);
    } catch {
      // Best effort.
    }
  }
  rmSync(root, { recursive: true, force: true });
}
