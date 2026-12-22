import { closeSync, fstatSync, lstatSync, openSync, readSync } from "fs";
import { canonicalToolName } from "./call-metrics.js";
import { redactSecrets } from "./compression/redact.js";
import { getJobInfo } from "./runtime/jobs.js";
import { caveToolsDataDir, type JobRecord } from "./storage/db.js";

const TAIL_BYTES = 16384;
const TAIL_MAX_LINES = 20;
const TAIL_MAX_CHARS = 1500;
const TAIL_MAX_LINE_CHARS = 240;

const pendingBySession = new Map<string, string[]>();

export interface JobPiggybackOptions {
  sessionId: string;
  toolName: string;
  args?: Record<string, unknown>;
  host: string;
  env?: NodeJS.ProcessEnv;
}

function envValue(env: NodeJS.ProcessEnv, key: string): string {
  return String(env[key] ?? "").trim().toLowerCase();
}

export function jobPiggybackEnabled(host: string, env: NodeJS.ProcessEnv = process.env): boolean {
  const notify = envValue(env, "CAVE_TOOLS_JOB_NOTIFY");
  if (notify === "off" || notify === "0" || notify === "false") return false;
  const raw = envValue(env, "CAVE_TOOLS_JOB_PIGGYBACK");
  if (raw === "0" || raw === "false" || raw === "off") return false;
  if (raw === "1" || raw === "true" || raw === "on" || raw === "all") return true;
  return host !== "opencode" && host !== "codex" && host !== "cursor";
}

function failuresOnly(env: NodeJS.ProcessEnv): boolean {
  return envValue(env, "CAVE_TOOLS_JOB_NOTIFY_MODE") === "failures";
}

function jobFailed(job: JobRecord): boolean {
  if (job.state === "lost") return true;
  if (job.state === "exited") return job.signal != null || job.exitCode !== 0;
  return false;
}

function outputMode(env: NodeJS.ProcessEnv): "all" | "off" | "failures" {
  const value = envValue(env, "CAVE_TOOLS_JOB_NOTIFY_OUTPUT");
  if (value === "off" || value === "0" || value === "false") return "off";
  if (value === "failures") return "failures";
  return "all";
}

function registerPending(sessionId: string, jobId: string): void {
  if (!sessionId || !jobId) return;
  const ids = pendingBySession.get(sessionId) ?? [];
  if (!ids.includes(jobId)) {
    ids.push(jobId);
    pendingBySession.set(sessionId, ids);
  }
}

function removePending(sessionId: string, jobId: string): void {
  const ids = pendingBySession.get(sessionId);
  if (!ids || ids.length === 0) return;
  const remaining = ids.filter((id) => id !== jobId);
  if (remaining.length === 0) pendingBySession.delete(sessionId);
  else pendingBySession.set(sessionId, remaining);
}

function replaceAllLiteral(text: string, needle: string, replacement: string): string {
  if (!needle) return text;
  return text.split(needle).join(replacement);
}

function isJobHeaderLine(line: string): boolean {
  return (
    line.startsWith("# cave-job ") ||
    line.startsWith("# command: ") ||
    line.startsWith("# started: ")
  );
}

function boundedJobTail(job: JobRecord): string {
  if (!job.logPath) return "";
  let stat;
  try {
    stat = lstatSync(job.logPath);
  } catch {
    return "";
  }
  if (stat.isSymbolicLink() || !stat.isFile() || stat.size <= 0) return "";

  let fd: number;
  try {
    fd = openSync(job.logPath, "r");
  } catch {
    return "";
  }
  let buffer: Buffer;
  let bytesRead = 0;
  let start = 0;
  try {
    const opened = fstatSync(fd);
    if (!opened.isFile() || opened.size <= 0) return "";
    const size = opened.size;
    start = Math.max(0, size - TAIL_BYTES);
    const length = Math.min(TAIL_BYTES, size - start);
    buffer = Buffer.alloc(length);
    bytesRead = readSync(fd, buffer, 0, length, start);
  } catch {
    return "";
  } finally {
    closeSync(fd);
  }
  if (bytesRead <= 0) return "";

  let text = buffer.subarray(0, bytesRead).toString("utf-8");
  if (start > 0) {
    const newline = text.indexOf("\n");
    if (newline === -1) return "";
    text = text.slice(newline + 1);
  }
  text = text.replace(/\r\n/g, "\n");

  const command = job.command.replace(/\r\n/g, "\n");
  if (command) text = replaceAllLiteral(text, command, "[command omitted]");
  if (job.logPath) text = replaceAllLiteral(text, job.logPath, "[log path omitted]");
  const dataDir = caveToolsDataDir();
  if (dataDir) text = replaceAllLiteral(text, dataDir, "[data dir omitted]");

  let lines = text.split("\n");
  if (lines.length > 0 && isJobHeaderLine(lines[0])) {
    let index = 0;
    while (index < lines.length && isJobHeaderLine(lines[index])) index++;
    if (index < lines.length && lines[index] === "") index++;
    lines = lines.slice(index);
  }
  text = redactSecrets(lines.join("\n"));
  lines = text.split("\n");
  while (lines.length > 0 && lines[lines.length - 1].trim() === "") lines.pop();
  if (lines.length === 0) return "";

  let truncated = false;
  if (lines.length > TAIL_MAX_LINES) {
    lines = lines.slice(-TAIL_MAX_LINES);
    truncated = true;
  }
  for (let i = 0; i < lines.length; i++) {
    if (lines[i].length > TAIL_MAX_LINE_CHARS) {
      lines[i] = `${lines[i].slice(0, TAIL_MAX_LINE_CHARS - 3)}...`;
      truncated = true;
    }
  }
  let body = lines.join("\n");
  if (body.length > TAIL_MAX_CHARS) {
    const startIndex = body.length - TAIL_MAX_CHARS;
    const cutAtLineStart = startIndex === 0 || body[startIndex - 1] === "\n";
    body = body.slice(startIndex);
    if (!cutAtLineStart) {
      const newline = body.indexOf("\n");
      if (newline !== -1) body = body.slice(newline + 1);
    }
    truncated = true;
  }
  if (!body) return "";
  if (truncated) {
    body += `\n... (truncated; call cave__bash_status { "jobId": "${job.jobId}" } for full output)`;
  }
  return body;
}

function formatJobSummary(job: JobRecord, env: NodeJS.ProcessEnv): string {
  let header: string;
  if (job.state === "exited") {
    const code = job.exitCode === null ? "null" : String(job.exitCode);
    const signal = job.signal ? ` (signal ${job.signal})` : "";
    header = `cave job ${job.jobId} exited with exit code ${code}${signal}`;
  } else if (job.state === "lost") {
    header = `cave job ${job.jobId} lost`;
  } else {
    return "";
  }

  const mode = outputMode(env);
  const includeTail =
    mode === "all" || (mode === "failures" && jobFailed(job));
  if (!includeTail) return header;
  const tail = boundedJobTail(job);
  return tail ? `${header}\n${tail}` : header;
}

function drainPending(sessionId: string, env: NodeJS.ProcessEnv): string[] {
  const ids = pendingBySession.get(sessionId);
  if (!ids || ids.length === 0) return [];
  const remaining: string[] = [];
  const summaries: string[] = [];
  const failures = failuresOnly(env);
  for (const id of ids) {
    let job: JobRecord | null;
    try {
      job = getJobInfo(id);
    } catch {
      remaining.push(id);
      continue;
    }
    if (!job) continue;
    if (job.state === "running") {
      remaining.push(id);
      continue;
    }
    if (job.state === "killed") continue;
    if (job.state === "exited") {
      if (failures && !jobFailed(job)) continue;
      summaries.push(formatJobSummary(job, env));
    } else if (job.state === "lost") {
      summaries.push(formatJobSummary(job, env));
    }
  }
  if (remaining.length === 0) pendingBySession.delete(sessionId);
  else pendingBySession.set(sessionId, remaining);
  return summaries;
}

function jobIdFromResult(result: { content?: unknown[] }): string {
  const content = result.content;
  if (!Array.isArray(content)) return "";
  for (const rawBlock of content) {
    if (!rawBlock || typeof rawBlock !== "object") continue;
    const block = rawBlock as { type?: unknown; text?: unknown };
    if (block.type !== "text" || typeof block.text !== "string") continue;
    for (const line of block.text.split("\n")) {
      if (line.startsWith("jobId: ")) {
        const id = line.slice("jobId: ".length).trim();
        if (id) return id;
      }
    }
  }
  return "";
}

/**
 * Updates per-session pending jobs and, when finished jobs are ready, appends
 * one extra text block to a normal tool result. Existing content is untouched.
 */
export function applyJobPiggyback<T extends object>(result: T, opts: JobPiggybackOptions): T {
  const env = opts.env ?? process.env;
  if (!jobPiggybackEnabled(opts.host, env)) return result;
  const toolName = canonicalToolName(opts.toolName);
  if (!toolName) return result;
  if (!result) return result;
  const candidate = result as { content?: unknown[]; isError?: boolean };
  if (!Array.isArray(candidate.content)) return result;
  const sessionId = opts.sessionId;

  if (
    (toolName === "cave__bash_status" || toolName === "cave__bash_stop") &&
    opts.args !== undefined &&
    opts.args.jobId !== undefined
  ) {
    removePending(sessionId, String(opts.args.jobId));
    return result;
  }

  const summaries = drainPending(sessionId, env);
  if (toolName === "cave__bash_start" && candidate.isError !== true) {
    const jobId = jobIdFromResult(candidate);
    if (jobId) registerPending(sessionId, jobId);
  }
  if (summaries.length === 0) return result;
  return {
    ...result,
    content: [
      ...candidate.content,
      { type: "text", text: `[cave-job completed]\n${summaries.join("\n\n")}` },
    ],
  } as T;
}
