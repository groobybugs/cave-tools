import { mkdirSync, readFileSync, renameSync, unlinkSync, writeFileSync } from "fs";
import { join } from "path";
import { jobsDir } from "../storage/db.js";
import { isProcessAlive } from "./process.js";

interface JobIdentity {
  version: 1;
  jobId: string;
  pid: number;
  startTime: string;
}

/** Path of the process-identity sidecar recorded for a detached worker. */
export function identityPathFor(jobId: string): string {
  return join(jobsDir(), `${jobId}.identity.json`);
}

function processIdentitySupported(): boolean {
  return process.platform === "linux";
}

/**
 * Returns field 22 (starttime) of /proc/<pid>/stat, the kernel's birth
 * identity for the process, or null when unavailable/non-Linux.
 */
export function readProcessBirthIdentity(pid: number): string | null {
  if (!processIdentitySupported() || pid <= 0) return null;
  try {
    const text = readFileSync(`/proc/${pid}/stat`, "utf-8");
    // The comm field (field 2) is parenthesized and may contain spaces or ')'.
    const closeParen = text.lastIndexOf(")");
    if (closeParen < 0 || closeParen + 2 >= text.length) return null;
    const fields = text.slice(closeParen + 2).trim().split(/\s+/);
    // fields[0] is field 3 (state); field 22 is at index 22-3 = 19.
    const state = fields[0];
    if (state === "Z" || state === "X" || state === "x") return null;
    const startTime = fields[19];
    if (!startTime || !/^\d+$/.test(startTime)) return null;
    return startTime;
  } catch {
    return null;
  }
}

/** Records the detached worker's Linux birth identity; best effort. */
export function persistJobIdentity(jobId: string, pid: number): void {
  if (!processIdentitySupported() || pid <= 0) return;
  const startTime = readProcessBirthIdentity(pid);
  if (!startTime) return;
  const record: JobIdentity = { version: 1, jobId, pid, startTime };
  const path = identityPathFor(jobId);
  const tempPath = `${path}.${process.pid}.tmp`;
  try {
    mkdirSync(jobsDir(), { recursive: true, mode: 0o700 });
    writeFileSync(tempPath, `${JSON.stringify(record)}\n`, { mode: 0o600 });
    renameSync(tempPath, path);
  } catch {
    try {
      unlinkSync(tempPath);
    } catch {
      // Best effort.
    }
  }
}

function readJobIdentity(jobId: string): JobIdentity | null {
  try {
    const parsed = JSON.parse(readFileSync(identityPathFor(jobId), "utf-8")) as Partial<JobIdentity>;
    if (
      parsed.version !== 1 ||
      parsed.jobId !== jobId ||
      !Number.isInteger(parsed.pid) ||
      (parsed.pid as number) <= 0 ||
      typeof parsed.startTime !== "string" ||
      !/^\d+$/.test(parsed.startTime)
    ) {
      return null;
    }
    return parsed as JobIdentity;
  } catch {
    return null;
  }
}

export function removeJobIdentity(jobId: string): void {
  try {
    unlinkSync(identityPathFor(jobId));
  } catch {
    // Best effort.
  }
}

/**
 * Whether the recorded PID still belongs to the worker we started. On Linux an
 * absent, mismatched or unreadable identity is treated as dead so PID reuse
 * cannot keep a stale row running.
 */
export function jobProcessAlive(jobId: string, pid: number): boolean {
  if (pid <= 0) return false;
  if (!processIdentitySupported()) return isProcessAlive(pid);
  const identity = readJobIdentity(jobId);
  if (!identity || identity.pid !== pid) return false;
  const current = readProcessBirthIdentity(pid);
  return current !== null && current === identity.startTime;
}

/**
 * Validates ownership immediately before signalling. Non-Linux platforms have
 * no birth identity, so normal cancellation keeps working through the PID path.
 */
export function canSignalJobProcess(jobId: string, pid: number): boolean {
  if (pid <= 0) return false;
  if (!processIdentitySupported()) return true;
  return jobProcessAlive(jobId, pid);
}
