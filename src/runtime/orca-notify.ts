import { spawnSync } from "child_process";
import { closeSync, lstatSync, openSync, readSync } from "fs";
import { homedir } from "os";
import { basename, join } from "path";
import { redactSecrets } from "../compression/redact.js";

const ORCA_NOTIFY_TIMEOUT_MS = 5000;
const ORCA_TAIL_MAX_BYTES = 16384;
const ORCA_TAIL_MAX_LINES = 20;
const ORCA_TAIL_MAX_CHARS = 1500;
const ORCA_LINE_MAX_CHARS = 240;
const ORCA_TERMINAL_MAX_LENGTH = 128;
const ORCA_REDACTED_PATH_MARKER = "[REDACTED:path]";
const ORCA_TERMINAL_HANDLE_PATTERN = /^[A-Za-z0-9_.:-]+$/;

function envValue(name: string): string {
  return process.env[name] ?? "";
}

function orcaNotifyEnabled(): boolean {
  const flag = envValue("CAVE_TOOLS_ORCA_NOTIFY").trim().toLowerCase();
  return flag === "1" || flag === "true" || flag === "on" || flag === "yes";
}

function jobSucceeded(exitCode: number | null, signal: string | null): boolean {
  return exitCode === 0 && (signal === null || signal === "");
}

function outputMode(): "all" | "failures" | "off" {
  const raw = envValue("CAVE_TOOLS_JOB_NOTIFY_OUTPUT").trim().toLowerCase();
  if (raw === "off" || raw === "failures") return raw;
  return "all";
}

function validTerminalHandle(handle: string): boolean {
  return (
    handle.length > 0 &&
    handle.length <= ORCA_TERMINAL_MAX_LENGTH &&
    !handle.startsWith("-") &&
    ORCA_TERMINAL_HANDLE_PATTERN.test(handle)
  );
}

function allowlistedOrcaCommand(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  let base = basename(trimmed).toLowerCase();
  if (base.endsWith(".exe")) base = base.slice(0, -4);
  if (base.endsWith(".cmd")) base = base.slice(0, -4);
  return base === "orca-ide" || base === "orca-dev" || base === "orca" ? trimmed : "";
}

function truncationHint(jobId: string): string {
  return `... (truncated; call cave__bash_status { "jobId": "${jobId}" } for full output)`;
}

function stripJobLogHeader(lines: string[]): string[] {
  if (lines.length === 0 || !lines[0].startsWith("# cave-job ")) return lines;
  for (let i = 1; i < lines.length; i++) {
    if (lines[i].startsWith("# started: ")) {
      let next = i + 1;
      if (next < lines.length && lines[next].trim() === "") next++;
      return lines.slice(next);
    }
  }
  let next = 1;
  while (next < lines.length) {
    const line = lines[next];
    if (line.startsWith("# command: ") || line.startsWith("# started: ")) {
      next++;
      continue;
    }
    break;
  }
  return lines.slice(next);
}

function caveToolsDataDir(): string {
  const override = envValue("CAVE_TOOLS_DATA_DIR").trim();
  if (override) return override;
  try {
    return join(homedir(), ".cache", "cave-tools");
  } catch {
    return "";
  }
}

function scrubPaths(text: string, logPath: string): string {
  const replacements = new Set<string>();
  const trimmedLog = logPath.trim();
  if (trimmedLog) replacements.add(trimmedLog);
  const dataDir = caveToolsDataDir().trim();
  if (dataDir) replacements.add(dataDir);
  const ordered = [...replacements].sort((a, b) => b.length - a.length);
  let result = text;
  for (const path of ordered) {
    result = result.split(path).join(ORCA_REDACTED_PATH_MARKER);
  }
  return result;
}

function truncateChars(text: string, maxChars: number): { value: string; cut: boolean } {
  const chars = Array.from(text);
  if (chars.length <= maxChars) return { value: text, cut: false };
  return { value: chars.slice(0, maxChars).join(""), cut: true };
}

function charCount(text: string): number {
  return Array.from(text).length;
}

function readTail(logPath: string): { text: string; truncated: boolean } | null {
  let info;
  try {
    info = lstatSync(logPath);
  } catch {
    return null;
  }
  if (info.isSymbolicLink() || !info.isFile() || info.size <= 0) return null;

  const size = info.size;
  const length = Math.min(size, ORCA_TAIL_MAX_BYTES);
  const start = size - length;
  let truncated = size > ORCA_TAIL_MAX_BYTES;
  let fd: number | undefined;
  try {
    fd = openSync(logPath, "r");
    const buffer = Buffer.alloc(length);
    const read = readSync(fd, buffer, 0, length, start);
    if (read <= 0) return null;
    let text = buffer.subarray(0, read).toString("utf8");
    text = redactSecrets(text);
    text = text.replaceAll("\r\n", "\n");
    text = scrubPaths(text, logPath);

    const lines = stripJobLogHeader(text.split("\n"));
    while (lines.length > 0 && lines[lines.length - 1].trim() === "") lines.pop();
    if (lines.length === 0) return null;
    if (lines.length > ORCA_TAIL_MAX_LINES) {
      lines.splice(0, lines.length - ORCA_TAIL_MAX_LINES);
      truncated = true;
    }
    for (let i = 0; i < lines.length; i++) {
      const result = truncateChars(lines[i], ORCA_LINE_MAX_CHARS);
      if (result.cut) {
        lines[i] = result.value;
        truncated = true;
      }
    }
    while (lines.length > 1 && charCount(lines.join("\n")) > ORCA_TAIL_MAX_CHARS) {
      lines.shift();
      truncated = true;
    }
    let joined = lines.join("\n");
    const finalTrim = truncateChars(joined, ORCA_TAIL_MAX_CHARS);
    if (finalTrim.cut) {
      joined = finalTrim.value;
      truncated = true;
    }
    return { text: joined, truncated };
  } catch {
    return null;
  } finally {
    if (fd !== undefined) {
      try {
        closeSync(fd);
      } catch {
        // Best effort close.
      }
    }
  }
}

function buildBody(
  jobId: string,
  logPath: string,
  exitCode: number | null,
  signal: string | null,
): string {
  let header = `cave job ${jobId} exited with exit code ${exitCode === null ? "null" : String(exitCode)}`;
  if (signal !== null && signal !== "") header += ` (signal ${signal})`;
  const mode = outputMode();
  if (mode === "off" || (mode === "failures" && jobSucceeded(exitCode, signal))) return header;
  const tail = readTail(logPath);
  if (!tail || !tail.text) return header;
  let body = `${header}\n${tail.text}`;
  if (tail.truncated) body += `\n${truncationHint(jobId)}`;
  return body;
}

/**
 * Best-effort, fail-open Orca idle-wake completion notice. Never throws and
 * never changes the worker's exit code.
 */
export function notifyOrcaJobDone(
  jobId: string,
  logPath: string,
  exitCode: number | null,
  signal: string | null,
): void {
  try {
    if (!orcaNotifyEnabled()) return;
    if (envValue("CAVE_TOOLS_JOB_NOTIFY").trim().toLowerCase() === "off") return;
    const handle = envValue("ORCA_TERMINAL_HANDLE").trim();
    if (!validTerminalHandle(handle)) return;
    const orcaCmd = allowlistedOrcaCommand(envValue("ORCA_CLI_COMMAND"));
    if (!orcaCmd) return;
    if (
      envValue("CAVE_TOOLS_JOB_NOTIFY_MODE").trim().toLowerCase() === "failures" &&
      jobSucceeded(exitCode, signal)
    ) {
      return;
    }
    const body = buildBody(jobId, logPath, exitCode, signal);
    spawnSync(
      orcaCmd,
      ["orchestration", "send", "--to", handle, "--subject", "cave job done", "--body", body],
      { stdio: "ignore", timeout: ORCA_NOTIFY_TIMEOUT_MS, windowsHide: true },
    );
  } catch {
    // Fail open: notification errors must never affect the durable job worker.
  }
}
