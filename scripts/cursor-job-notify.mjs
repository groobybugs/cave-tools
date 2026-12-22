#!/usr/bin/env node
// Cursor CLI hook adapter for durable cave-tools background job notifications.
//
// postToolUse registers a freshly started cave__bash_start job and drains
// completed jobs without waiting. beforeSubmitPrompt drains completed jobs so
// they arrive with the next prompt. sessionStart drains completed jobs as
// recovery. All emit Cursor's { additional_context } JSON only when needed.

import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { registerJob, drainJobs } from '../src/plugins/opencode/job-notify.mjs';

const HOST = 'cursor';
const CANONICAL_BASH_START = 'cave__bash_start';
const MAX_INPUT_BYTES = 2 * 1024 * 1024;

// Exact tool-name aliases only. Suffix/prefix lookalikes are rejected.
const BASH_START_ALIASES = new Set([
  'MCP:cave__bash_start',
  'MCP:cave-tools_cave__bash_start',
  'MCP:mcp__cave-tools__cave__bash_start',
  'MCP:cave__bash-start',
  'MCP:cave_tools_cave__bash_start',
  'cave__bash_start',
  'cave-tools_cave__bash_start',
  'mcp__cave-tools__cave__bash_start',
  'mcp__cave_tools__cave__bash_start',
  'cave__bash-start',
  'mcp__cave-tools__cave__bash-start',
  'mcp__cave_tools__cave__bash-start',
]);

export function canonicalBashStartTool(toolName) {
  if (typeof toolName !== 'string') return '';
  return BASH_START_ALIASES.has(toolName) ? CANONICAL_BASH_START : '';
}

function notificationsDisabled() {
  const raw = process.env.CAVE_TOOLS_JOB_NOTIFY;
  return typeof raw === 'string' && raw.trim().toLowerCase() === 'off';
}

function readStdin() {
  return new Promise((resolve) => {
    let data = '';
    let size = 0;
    let oversized = false;
    process.stdin.setEncoding('utf8');
    process.stdin.on('data', (chunk) => {
      if (oversized) return;
      size += chunk.length;
      if (size > MAX_INPUT_BYTES) {
        oversized = true;
        data = '';
        return;
      }
      data += chunk;
    });
    process.stdin.on('end', () => resolve(oversized ? null : data));
    process.stdin.on('error', () => resolve(oversized ? null : data));
  });
}

function normalizeEventName(value) {
  const norm = String(value || '').replace(/[_-]/g, '').toLowerCase();
  if (norm === 'posttooluse') return 'postToolUse';
  if (norm === 'beforesubmitprompt') return 'beforeSubmitPrompt';
  if (norm === 'sessionstart') return 'sessionStart';
  return '';
}

function getSessionId(payload) {
  for (const key of ['conversation_id', 'session_id']) {
    const value = payload[key];
    if (typeof value === 'string' && value.trim().length > 0) return value;
  }
  return '';
}

function getToolName(payload) {
  const value = payload.tool_name ?? payload.toolName;
  return typeof value === 'string' ? value : '';
}

function getToolOutput(payload) {
  if (Object.prototype.hasOwnProperty.call(payload, 'tool_output')) return payload.tool_output;
  if (Object.prototype.hasOwnProperty.call(payload, 'toolOutput')) return payload.toolOutput;
  return null;
}

function parseToolOutput(output) {
  if (output == null) return null;
  let parsed = output;
  if (typeof output === 'string') {
    try {
      parsed = JSON.parse(output);
    } catch {
      return null;
    }
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null;
  return parsed;
}

export function formatAdditionalContext(summaries) {
  if (!Array.isArray(summaries)) return '';
  const text = summaries
    .filter((summary) => typeof summary === 'string' && summary.trim())
    .join('\n\n');
  if (!text) return '';
  return JSON.stringify({ additional_context: text });
}

export async function main() {
  if (notificationsDisabled()) return '';
  const raw = await readStdin();
  if (typeof raw !== 'string' || !raw.trim()) return '';
  let payload;
  try {
    payload = JSON.parse(raw);
  } catch {
    return '';
  }
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) return '';

  const event = normalizeEventName(payload.hook_event_name ?? payload.hookEventName);
  if (!event) return '';
  const sessionId = getSessionId(payload);
  if (!sessionId) return '';

  if (event === 'postToolUse') {
    const toolName = canonicalBashStartTool(getToolName(payload));
    if (toolName) {
      const parsed = parseToolOutput(getToolOutput(payload));
      if (parsed !== null) {
        try {
          await registerJob(HOST, sessionId, toolName, parsed);
        } catch {
          // Hook failures must never break the host tool call.
        }
      }
    }
    let summaries;
    try {
      summaries = await drainJobs(HOST, sessionId, { waitMs: 0 });
    } catch {
      return '';
    }
    return formatAdditionalContext(summaries);
  }

  if (event === 'beforeSubmitPrompt' || event === 'sessionStart') {
    let summaries;
    try {
      summaries = await drainJobs(HOST, sessionId, { waitMs: 0 });
    } catch {
      return '';
    }
    return formatAdditionalContext(summaries);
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
