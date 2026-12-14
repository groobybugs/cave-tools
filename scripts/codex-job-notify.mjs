#!/usr/bin/env node
// Codex hook adapter for durable cave-tools background job notifications.
//
// PostToolUse (async): register a freshly started cave__bash_start job, then
// drain with a bounded wait under the 600s hook timeout. Non-registrations do
// not wait. UserPromptSubmit (sync) drains completed jobs as recovery.
// Both emit hookSpecificOutput.additionalContext and stay fail-open.

import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { registerJob, drainJobs } from '../src/plugins/opencode/job-notify.mjs';

const HOST = 'codex';
// Bounded below the 600s async PostToolUse hook timeout installed in hooks.json.
export const POST_DRAIN_WAIT_MS = 540000;

const EXACT_MCP_BASH_START = 'mcp__cave-tools__cave__bash_start';

export function canonicalBashStartTool(toolName) {
  const raw = typeof toolName === 'string' ? toolName.trim() : '';
  if (!raw) return '';
  if (raw === EXACT_MCP_BASH_START) return raw;
  if (raw === 'cave__bash_start' || raw === 'cave-tools_cave__bash_start') return raw;
  if (raw === 'mcp__cave_tools__cave__bash_start') return EXACT_MCP_BASH_START;
  if (raw === 'mcp__cave-tools__cave__bash-start' || raw === 'mcp__cave_tools__cave__bash-start') {
    return EXACT_MCP_BASH_START;
  }
  if (raw === 'cave__bash-start') return 'cave__bash_start';
  if (raw === 'cave_tools_cave__bash_start') return 'cave-tools_cave__bash_start';
  return '';
}

function notificationsDisabled() {
  const raw = process.env.CAVE_TOOLS_JOB_NOTIFY;
  return typeof raw === 'string' && raw.trim().toLowerCase() === 'off';
}

function readStdin() {
  return new Promise((resolve) => {
    let data = '';
    process.stdin.setEncoding('utf8');
    process.stdin.on('data', (chunk) => {
      data += chunk;
      if (data.length > 2 * 1024 * 1024) data = data.slice(0, 2 * 1024 * 1024);
    });
    process.stdin.on('end', () => resolve(data));
    process.stdin.on('error', () => resolve(data));
  });
}

function normalizeEventName(value) {
  const norm = String(value || '').replace(/[_-]/g, '').toLowerCase();
  if (norm === 'posttooluse') return 'PostToolUse';
  if (norm === 'userpromptsubmit') return 'UserPromptSubmit';
  return '';
}

function forcedEvent(args) {
  if (args.includes('--recover') || args.includes('--user-prompt-submit')) {
    return 'UserPromptSubmit';
  }
  if (args.includes('--hook') || args.includes('--post-tool-use')) return 'PostToolUse';
  return '';
}

function detectEvent(payload, args) {
  const raw = payload.hook_event_name || payload.hookEventName || payload.event || payload.event_name;
  const named = normalizeEventName(raw);
  if (named) return named;
  const forced = forcedEvent(args);
  if (forced) return forced;
  if (payload.tool_name || payload.toolName || payload.tool_response !== undefined
    || payload.toolResponse !== undefined) {
    return 'PostToolUse';
  }
  if (typeof payload.prompt === 'string') return 'UserPromptSubmit';
  return '';
}

function getSessionId(payload) {
  const value = payload.session_id ?? payload.sessionId ?? payload.sessionID
    ?? payload.thread_id ?? payload.threadId;
  return typeof value === 'string' ? value : '';
}

function getToolName(payload) {
  const value = payload.tool_name ?? payload.toolName ?? payload.tool ?? payload.name;
  return typeof value === 'string' ? value : '';
}

function getToolOutput(payload) {
  for (const key of ['tool_response', 'toolResponse', 'tool_output', 'toolOutput', 'result', 'output']) {
    if (Object.prototype.hasOwnProperty.call(payload, key)) return payload[key];
  }
  return null;
}

export function formatHookOutput(eventName, summaries) {
  if (!Array.isArray(summaries)) return '';
  const text = summaries
    .filter((summary) => typeof summary === 'string' && summary.trim())
    .join('\n\n');
  if (!text) return '';
  return JSON.stringify({
    hookSpecificOutput: {
      hookEventName: eventName,
      additionalContext: text,
    },
  });
}

export async function main() {
  if (notificationsDisabled()) return '';
  const raw = await readStdin();
  if (!raw.trim()) return '';
  let payload;
  try {
    payload = JSON.parse(raw);
  } catch {
    return '';
  }
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) return '';

  const sessionId = getSessionId(payload);
  if (!sessionId) return '';
  const event = detectEvent(payload, process.argv.slice(2));

  if (event === 'PostToolUse') {
    const toolName = canonicalBashStartTool(getToolName(payload));
    if (!toolName) return '';
    const output = getToolOutput(payload);
    let registered = false;
    if (output != null) {
      try {
        registered = (await registerJob(HOST, sessionId, toolName, output)) === true;
      } catch {
        // Hook failures must never break the host tool call.
      }
    }
    let summaries;
    try {
      summaries = await drainJobs(HOST, sessionId, {
        waitMs: registered ? POST_DRAIN_WAIT_MS : 0,
      });
    } catch {
      return '';
    }
    return formatHookOutput('PostToolUse', summaries);
  }

  if (event === 'UserPromptSubmit') {
    let summaries;
    try {
      summaries = await drainJobs(HOST, sessionId, { waitMs: 0 });
    } catch {
      return '';
    }
    return formatHookOutput('UserPromptSubmit', summaries);
  }

  return '';
}

const invokedPath = process.argv[1] ? pathToFileURL(path.resolve(process.argv[1])).href : '';
if (invokedPath === import.meta.url) {
  main().then((output) => {
    if (output) process.stdout.write(`${output}\n`);
  }).catch(() => {
    // Fail open: hooks stay silent and exit 0.
  });
}
