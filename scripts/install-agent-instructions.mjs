#!/usr/bin/env node

import { execFileSync } from 'node:child_process';
import { renderGuidance } from './guidance-profiles.mjs';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import readline from 'node:readline/promises';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { BLOOD_TS_ROUTED_COMMANDS, TS_ROUTED_COMMANDS, TS_ROUTED_TOOLS } from './impl-routes.mjs';
import {
  CURSOR_DISCIPLINE_MARKER,
  CURSOR_RULES_MARKER,
  buildManagedCursorRule,
  isLegacyCursorDisciplineRule,
  isOwnedUnmodifiedCursorRule,
} from './cursor-rule.mjs';

const HOME = os.homedir();
const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const CAVE_TOOLS_CLI = path.join(REPO_ROOT, 'dist', 'cli.js');
const GLOBAL_RULES_BACKUP_DIR = path.join(REPO_ROOT, 'scripts', 'global-rules-backup');
const CLAUDE_BUNDLE_DIR = path.join(REPO_ROOT, 'claude');

const MARKER_BEGIN = '<!-- cave-tools-begin -->';
const MARKER_END = '<!-- cave-tools-end -->';
const DISCIPLINE_MARKER_BEGIN = '<!-- cave-discipline-begin -->';
const DISCIPLINE_MARKER_END = '<!-- cave-discipline-end -->';
const RTK_V2_HOOK = 'handleToolHook(e?.tool, e?.input';
const RTK_CODEMODE_GUARD = 'e?.codemode === true /* cave-tools */ ? undefined : ';
const DRY_RUN = process.argv.includes('--dry-run');
const VERBOSE = process.argv.includes('--verbose');
const WITH_EXTRA_RULES = process.argv.includes('--with-extra-rules');
const touchedPaths = new Map();

// Standard-profile guidance is single-sourced in guidance-profiles.mjs.
const CAVE_TOOLS_BLOCK = renderGuidance('generic');
const CODEX_CAVE_TOOLS_BLOCK = renderGuidance('codex');
const CLAUDE_CAVE_TOOLS_BLOCK = renderGuidance('claude');
const OPENCODE_CAVE_TOOLS_BLOCK = renderGuidance('opencode');
const CURSOR_CAVE_TOOLS_BLOCK = renderGuidance("cursor");

const OPENCODE_PLUGIN_REL = './plugins/cave-tools';
const OPENCODE_PLUGIN_SRC = path.join(REPO_ROOT, 'src', 'plugins', 'opencode');
const HERMES_PLUGIN_SRC = path.join(REPO_ROOT, 'src', 'plugins', 'hermes');

function opencodePluginAbs(configDir) {
  return path.join(configDir, 'plugins', 'cave-tools');
}

function isCaveToolsPluginRef(entry) {
  if (typeof entry === 'string') {
    return entry === OPENCODE_PLUGIN_REL
      || entry === OPENCODE_PLUGIN_REL + '/plugin.js'
      || entry.endsWith('/plugins/cave-tools')
      || entry.endsWith('/plugins/cave-tools/plugin.js')
      || entry.includes('/plugins/cave-tools');
  }
  if (entry && typeof entry === 'object') {
    return isCaveToolsPluginRef(entry.package || '');
  }
  return false;
}

function ensureOpencodePluginEntry(config, pluginAbs) {
  // `plugins` is V2's canonical key. Migrate cave-tools out of legacy `plugin`
  // instead of writing the same absolute path into both keys.
  const current = Array.isArray(config.plugins) ? config.plugins : [];
  const next = current.filter((item) => !isCaveToolsPluginRef(item));
  next.push(pluginAbs);
  config.plugins = next;
  if (Array.isArray(config.plugin)) {
    const legacy = config.plugin.filter((item) => !isCaveToolsPluginRef(item));
    if (legacy.length > 0) config.plugin = legacy;
    else delete config.plugin;
  }
}

// V2 if the installed CLI reports major >= 2, or the config already uses the
// native V2 mcp.servers shape.
function isOpencodeV2(config) {
  const servers = config && config.mcp && config.mcp.servers;
  if (servers && typeof servers === 'object' && !Array.isArray(servers)) return true;
  try {
    const out = execFileSync('opencode', ['--version'], {
      encoding: 'utf8',
      timeout: 10000,
      stdio: ['ignore', 'pipe', 'ignore'],
    });
    const match = out.match(/(\d+)\.\d+/);
    return Boolean(match) && Number(match[1]) >= 2;
  } catch {
    return false;
  }
}

function linkOpencodePluginForOrca(pluginDir) {
  const dest = path.join(HOME, '.config', 'orca', 'opencode-hooks', 'shared', 'plugins', 'cave-tools');
  const parent = path.dirname(dest);
  if (!fs.existsSync(parent)) return;
  if (DRY_RUN) {
    log('dry-run: would link ' + dest + ' -> ' + pluginDir);
    return;
  }
  try {
    const st = fs.lstatSync(dest);
    if (st.isSymbolicLink()) {
      let cur = fs.readlinkSync(dest);
      if (!path.isAbsolute(cur)) cur = path.resolve(parent, cur);
      if (path.resolve(cur) === path.resolve(pluginDir)) {
        log('unchanged: ' + dest);
        return;
      }
      fs.unlinkSync(dest);
    } else {
      log('skip (exists, not symlink): ' + dest);
      return;
    }
  } catch (error) {
    if (error.code !== 'ENOENT') throw error;
  }
  fs.symlinkSync(pluginDir, dest);
  trackPath(dest, 'write');
  log('linked: ' + dest + ' -> ' + pluginDir);
}

const OPENCODE_CONFIG_SRC = path.join(REPO_ROOT, 'claude', 'hooks', 'cave-tools-config.js');
const OPENCODE_SKILL_SRC = path.join(REPO_ROOT, 'claude', 'skills', 'cave-tools');

// Short pointer block used in Claude installs where the /cave-tools skill +
// SessionStart hook are the source of truth — avoids token-wasting duplication.
const CAVE_TOOLS_POINTER_BLOCK = [
  MARKER_BEGIN,
  '# Cave Tools MCP',
  '',
  'See the `/cave-tools` skill for token-saving tool rules (cave__read, cave__bash, cave__grep, cave__apply_patch, cave__websearch, cave__webfetch, etc.).',
  'The SessionStart hook auto-injects the full ruleset every session.',
  MARKER_END,
  '',
].join('\n');

const ZCODE_CAVE_TOOLS_SKILL = [
  '---',
  'name: cave-tools',
  'description: Token-saving file/shell/web tool layer. Use when file, shell, search, edit, or web operations are needed.',
  '---',
  '',
  MARKER_BEGIN,
  '# Cave Tools MCP',
  '',
  'Prefer Cave Tools MCP tools over built-in file/shell/search tools when they are available. They are optimized drop-in replacements that return the same results for fewer tokens.',
  '',
  '## Rules',
  '',
  '- Use `cave__read` instead of built-in read tools for file reads.',
  '- Use `cave__grep`, `cave__find`, and `cave__ls` instead of shell search/listing commands.',
  '- Shell: this host does not compress native shell output. Use `cave__bash` (RTK rewrite, structured extraction, line budgets, max 10min); if MCP is down, run `cave-tools bash -- \'<cmd>\'` in the native shell.',
  '- Long jobs: `cave__bash_start` when the final output should be compressed (returns a jobId; stop `cave__bash_stop`; native background only for servers/watchers that must stream). With notifications enabled, continue other work; poll `cave__bash_status` (`wait` up to 60s) only if blocked or notifications are unavailable. Never `sleep`-poll.',
  '- `[cave: full output … at <path>]` means output was trimmed: `cave__read` offset/limit or `cave__grep` that path; do not re-run. Unfiltered: `cave-tools raw <cmd>`.',
  '- Do not double-wrap: never run `rtk <cmd>` inside `cave__bash`; pass the raw command.',
  '- Use `cave__edit` / `cave__write` for single-file changes and `cave__apply_patch` for multi-file add/update/delete/move changes.',
  '- Use `cave__websearch` for current web information when a local web search tool is needed.',
  '- Use `cave__webfetch` to fetch a specific URL and return markdown/text/html (or a base64 image block).',
  '- Known unique text: `cave__edit` with `exact:true` (batch `edits[]`). New file: `cave__write` with `create_only:true`. Read for context, before destructive changes, or when host rules require it.',
  '- Reads check external changes automatically. Use `force:true` for full text or `cave__invalidate` only for cache recovery.',
  '- Hidden helpers in the standard profile are CLI-only: `cave-tools status` or `cave-tools tool <name>` (or `CAVE_TOOLS_PROFILE=full`).',
  '',
  '## Fallbacks',
  '',
  'Use built-in tools only when Cave Tools is unavailable or when a task needs streaming monitors, interactive stdin, or host-specific behavior Cave Tools cannot provide.',
  MARKER_END,
  '',
].join('\n');

// Opt-in discipline block (--with-extra-rules). Broader than the cave-tools
// block: bundles RTK-fallback, codebase-memory-mcp, MCP-init-wait, and
// subagent propagation rules. Distinct markers so it coexists with the
// cave-tools block without collision. Off by default — personal extras.
//
// Rules body lives in rules/cave-discipline.md (single source of truth, like
// caveman's src/rules/caveman-activate.md). The installer reads it at runtime
// and wraps it with the marker fence. Edit the .md, not this constant.
const DISCIPLINE_RULES_PATH = path.join(REPO_ROOT, 'rules', 'cave-discipline.md');
// Kiro steering is file-per-concern with YAML frontmatter (inclusion: always).
// Generic CAVE_TOOLS_BLOCK is Claude/opencode-shaped — wrong for Kiro tool names.
const KIRO_CAVE_TOOLS_PATH = path.join(REPO_ROOT, 'rules', 'cave-tools-kiro.md');
const HERMES_CAVE_TOOLS_PATH = path.join(REPO_ROOT, 'rules', 'cave-tools-hermes.md');
const KIRO_COMPRESSION_PATH = path.join(REPO_ROOT, 'rules', 'cave-tools-kiro-compression.md');
const KIRO_EDIT_SAFETY_PATH = path.join(REPO_ROOT, 'rules', 'cave-tools-kiro-edit-safety.md');
const KIRO_REDIRECT_HOOK_SRC = path.join(REPO_ROOT, 'scripts', 'kiro', 'cave-tools-redirect.sh');

function readDisciplineBlock() {
  const body = fs.readFileSync(DISCIPLINE_RULES_PATH, 'utf8').trimEnd() + '\n';
  return `${DISCIPLINE_MARKER_BEGIN}\n${body}${DISCIPLINE_MARKER_END}\n`;
}

function readKiroSteeringFile(bodyPath, beginMarker, endMarker) {
  const body = fs.readFileSync(bodyPath, 'utf8').trimEnd();
  return [
    '---',
    'inclusion: always',
    '---',
    '',
    beginMarker,
    body,
    endMarker,
    '',
  ].join('\n');
}

function log(message) {
  process.stdout.write(`${message}\n`);
}

function pad(value, width) {
  const text = String(value);
  return text.length >= width ? text : text + ' '.repeat(width - text.length);
}

function section(title) {
  log('');
  log(`== ${title} ==`);
}

function trackPath(filePath, action) {
  if (!VERBOSE) return;
  const actions = touchedPaths.get(filePath) || new Set();
  actions.add(action);
  touchedPaths.set(filePath, actions);
}

function printTouchedPaths() {
  if (!VERBOSE) return;
  section(DRY_RUN ? 'Planned file changes' : 'Modified files');
  if (touchedPaths.size === 0) {
    log('  (none)');
    return;
  }
  log(`${pad('Action', 14)} Path`);
  log(`${'-'.repeat(14)} ${'-'.repeat(60)}`);
  for (const [filePath, actions] of touchedPaths) {
    log(`${pad([...actions].join(','), 14)} ${filePath}`);
  }
}

function ensureDir(dir) {
  if (DRY_RUN) return;
  fs.mkdirSync(dir, { recursive: true });
}

function backupOnce(filePath) {
  if (DRY_RUN) return;
  if (!fs.existsSync(filePath)) return;
  const bakPath = `${filePath}.bak`;
  if (!fs.existsSync(bakPath)) fs.copyFileSync(filePath, bakPath);
}

function backupGlobalRule(filePath, backupName) {
  if (!fs.existsSync(filePath)) return;
  ensureDir(GLOBAL_RULES_BACKUP_DIR);
  const dest = path.join(GLOBAL_RULES_BACKUP_DIR, backupName);
  if (fs.existsSync(dest)) return;
  if (DRY_RUN) {
    trackPath(dest, 'backup');
    log(`dry-run: would back up ${filePath} → ${dest}`);
    return;
  }
  fs.copyFileSync(filePath, dest);
  trackPath(dest, 'backup');
  log(`backed up: ${dest}`);
}

function readJson(filePath) {
  if (!fs.existsSync(filePath)) return {};
  const raw = fs.readFileSync(filePath, 'utf8');
  if (raw.trim() === '') return {};
  try {
    return JSON.parse(raw);
  } catch (error) {
    throw new Error(`${filePath} is not valid JSON: ${error.message}`);
  }
}

function writeJson(filePath, value) {
  ensureDir(path.dirname(filePath));
  backupOnce(filePath);
  if (DRY_RUN) {
    trackPath(filePath, 'write');
    log(`dry-run: would write ${filePath}`);
    return;
  }
  fs.writeFileSync(filePath, `${JSON.stringify(value, null, 2)}\n`, { mode: 0o644 });
  trackPath(filePath, 'write');
}

function writeText(filePath, value) {
  ensureDir(path.dirname(filePath));
  const exists = fs.existsSync(filePath);
  const current = exists ? fs.readFileSync(filePath, 'utf8') : '';
  if (current === value) {
    log(`unchanged: ${filePath}`);
    return;
  }
  backupOnce(filePath);
  if (DRY_RUN) {
    trackPath(filePath, exists ? 'update' : 'create');
    log(`dry-run: would ${exists ? 'update' : 'create'} ${filePath}`);
    return;
  }
  fs.writeFileSync(filePath, value, { mode: 0o644 });
  trackPath(filePath, exists ? 'update' : 'create');
  log(`${exists ? 'updated' : 'created'}: ${filePath}`);
}

function removeFencedBlock(content) {
  return removeFencedBlockGeneric(content, MARKER_BEGIN, MARKER_END);
}

// Generic marker-fence stripper. Used by the discipline-block path so the
// two marker pairs (cave-tools / cave-discipline) don't collide.
function removeFencedBlockGeneric(content, beginMarker, endMarker) {
  let next = content;
  while (true) {
    const begin = next.indexOf(beginMarker);
    const end = next.indexOf(endMarker);
    if (begin === -1 || end === -1 || end <= begin) return next;
    next = next.slice(0, begin).trimEnd() + '\n\n' + next.slice(end + endMarker.length).trimStart();
  }
}

function hasCaveToolsGuidance(content) {
  // Strip the discipline block too before checking — the discipline rules
  // reference `cave__read`/`cave__bash` and would false-positive this check,
  // causing the cave-tools block to be dedupe-stripped (issue: blocks collide).
  const withoutDiscipline = removeFencedBlockGeneric(content, DISCIPLINE_MARKER_BEGIN, DISCIPLINE_MARKER_END);
  return /#\s*Cave Tools MCP/i.test(withoutDiscipline) && /`cave__read`/.test(withoutDiscipline) && /`cave__bash`/.test(withoutDiscipline);
}

function upsertFencedBlock(filePath, block, options = {}) {
  ensureDir(path.dirname(filePath));
  const exists = fs.existsSync(filePath);
  const current = exists ? fs.readFileSync(filePath, 'utf8') : '';
  const withoutManagedBlock = removeFencedBlock(current);

  if (options.skipIfExistingGuidance && hasCaveToolsGuidance(withoutManagedBlock)) {
    const next = withoutManagedBlock.trimEnd() + '\n';
    if (next !== current) {
      backupOnce(filePath);
      if (DRY_RUN) {
        trackPath(filePath, 'dedupe');
        log(`dry-run: would dedupe ${filePath}`);
        return;
      }
      fs.writeFileSync(filePath, next, { mode: 0o644 });
      trackPath(filePath, 'dedupe');
      log(`deduped: ${filePath}`);
    } else {
      log(`unchanged: ${filePath}`);
    }
    return;
  }

  const source = withoutManagedBlock;
  const sep = source.trimEnd() ? '\n\n' : '';
  const next = `${source.trimEnd()}${sep}${block}`;

  if (next === current) {
    log(`unchanged: ${filePath}`);
    return;
  }

  backupOnce(filePath);
  if (DRY_RUN) {
    trackPath(filePath, exists ? 'update' : 'create');
    log(`dry-run: would ${exists ? 'update' : 'create'} ${filePath}`);
    return;
  }
  fs.writeFileSync(filePath, next, { mode: 0o644 });
  trackPath(filePath, exists ? 'update' : 'create');
  log(`${exists ? 'updated' : 'created'}: ${filePath}`);
}

// Upsert the discipline block (--with-extra-rules) into a rules file. Uses
// the generic fenced-block stripper so it never touches the cave-tools block.
function upsertDisciplineBlock(filePath) {
  if (!WITH_EXTRA_RULES) return;
  ensureDir(path.dirname(filePath));
  const block = readDisciplineBlock();
  const exists = fs.existsSync(filePath);
  const current = exists ? fs.readFileSync(filePath, 'utf8') : '';
  const withoutDiscipline = removeFencedBlockGeneric(current, DISCIPLINE_MARKER_BEGIN, DISCIPLINE_MARKER_END);
  const sep = withoutDiscipline.trimEnd() ? '\n\n' : '';
  const next = `${withoutDiscipline.trimEnd()}${sep}${block}`;
  if (next === current) {
    log(`unchanged: ${filePath}`);
    return;
  }
  backupOnce(filePath);
  if (DRY_RUN) {
    trackPath(filePath, exists ? 'update' : 'create');
    log(`dry-run: would ${exists ? 'update' : 'create'} ${filePath} (discipline)`);
    return;
  }
  fs.writeFileSync(filePath, next, { mode: 0o644 });
  trackPath(filePath, exists ? 'update' : 'create');
  log(`${exists ? 'updated' : 'created'}: ${filePath} (discipline)`);
}

function installClaudeMcp() {
  const claudeDir = process.env.CLAUDE_CONFIG_DIR || path.join(HOME, '.claude');
  const settingsPath = path.join(claudeDir, 'settings.json');
  backupGlobalRule(path.join(claudeDir, 'CLAUDE.md'), 'CLAUDE.md');
  backupGlobalRule(path.join(claudeDir, 'skills', 'caveman', 'SKILL.md'), 'claude-caveman-SKILL.md');

  const settings = readJson(settingsPath);

  if (!settings.mcpServers || typeof settings.mcpServers !== 'object' || Array.isArray(settings.mcpServers)) {
    settings.mcpServers = {};
  }

  settings.mcpServers['cave-tools'] = resolveCaveToolsMcpCommand();

  writeJson(settingsPath, settings);
  log(`${DRY_RUN ? 'dry-run: would configure' : 'configured'}: ${settingsPath} mcpServers.cave-tools`);

  // Claude CLAUDE.md gets rendered guidance; caveman skill keeps the short
  // pointer to claude/skills/cave-tools/SKILL.md to avoid duplication.
  upsertFencedBlock(path.join(claudeDir, 'CLAUDE.md'), CLAUDE_CAVE_TOOLS_BLOCK);
  upsertFencedBlock(path.join(claudeDir, 'skills', 'caveman', 'SKILL.md'), CAVE_TOOLS_POINTER_BLOCK);
  upsertDisciplineBlock(path.join(claudeDir, 'CLAUDE.md'));
}

// Codex CLI install: MCP server in config.toml + rules block in AGENTS.md +
// hooks.json SessionStart echo (mirrors caveman's .codex/hooks.json pattern).
// Codex reads AGENTS.md each session; the hook is auto-activation parity with
// Claude Code's SessionStart. Idempotent via marker checks.
const CODEX_HOOK_MARKER = 'CAVE-TOOLS ACTIVE';
const CAVE_READ_ONLY_TOOLS = [
  'cave__read',
  'cave__grep',
  'cave__find',
  'cave__ls',
  'cave__status',
  'cave__compress',
  'cave__invalidate',
  'cave__bash_status',
  'cave__webfetch',
  'cave__websearch',
];
const CODEX_JOB_HOOK_REF = 'codex-job-notify.mjs';
const CODEX_JOB_TOOL_MATCHER = '^mcp__cave[-_]tools__cave__bash_start$';
const CODEX_JOB_POST_TIMEOUT_SEC = 600;
const CODEX_JOB_PROMPT_TIMEOUT_SEC = 5;

function buildCodexHooks(nodeBin) {
  const jobScript = path.join(REPO_ROOT, 'scripts', CODEX_JOB_HOOK_REF);
  return {
    SessionStart: [{
      matcher: 'startup|resume',
      hooks: [{
        type: 'command',
        command: `echo '${CODEX_HOOK_MARKER}. Prefer cave__read/cave__bash/cave__grep/cave__find/cave__ls/cave__write/cave__edit/cave__apply_patch/cave__websearch/cave__webfetch over built-ins. Do not double-wrap rtk inside cave__bash.'`,
        timeout: 5,
        statusMessage: 'Loading cave-tools rules...',
      }],
    }],
    PostToolUse: [{
      matcher: CODEX_JOB_TOOL_MATCHER,
      hooks: [{
        type: 'command',
        command: `"${nodeBin}" "${jobScript}" --hook`,
        timeout: CODEX_JOB_POST_TIMEOUT_SEC,
        async: true,
        statusMessage: 'Registering cave-tools background job...',
      }],
    }],
    UserPromptSubmit: [{
      hooks: [{
        type: 'command',
        command: `"${nodeBin}" "${jobScript}" --recover`,
        timeout: CODEX_JOB_PROMPT_TIMEOUT_SEC,
      }],
    }],
  };
}

function stripCodexJobHooks(parsed) {
  let removed = 0;
  const isOwn = (handler) => typeof handler?.command === 'string'
    && handler.command.includes(CODEX_JOB_HOOK_REF);
  for (const root of [parsed?.hooks, parsed]) {
    if (!root || typeof root !== 'object' || Array.isArray(root)) continue;
    for (const event of Object.keys(root)) {
      if (!Array.isArray(root[event])) continue;
      let changed = false;
      const nextGroups = [];
      for (const group of root[event]) {
        if (!group || !Array.isArray(group.hooks)) {
          nextGroups.push(group);
          continue;
        }
        const hooks = group.hooks.filter((handler) => {
          if (!isOwn(handler)) return true;
          removed += 1;
          return false;
        });
        if (hooks.length === group.hooks.length) {
          nextGroups.push(group);
        } else {
          changed = true;
          if (hooks.length > 0) nextGroups.push({ ...group, hooks });
        }
      }
      if (!changed) continue;
      if (nextGroups.length === 0) delete root[event];
      else root[event] = nextGroups;
    }
  }
  if (parsed && parsed.hooks && typeof parsed.hooks === 'object' && !Array.isArray(parsed.hooks)
    && Object.keys(parsed.hooks).length === 0) {
    delete parsed.hooks;
  }
  return removed;
}

function codexConfigDir() {
  return path.join(HOME, '.codex');
}

function upsertTomlSection(content, header, bodyLines) {
  // Surgical TOML section upsert. Not a full parser — finds `[header]` and
  // replaces its body until the next section header (or EOF), else appends.
  const headerRe = new RegExp(`^\\[\\s*${header.replace(/[.*+?^${}()|[\\]\\\\]/g, '\\\\$&')}\\s*\\]\\s*$`, 'm');
  const sectionStart = content.search(headerRe);
  if (sectionStart === -1) {
    // Append new section.
    const block = `\n[${header}]\n${bodyLines.join('\n')}\n`;
    const next = content.endsWith('\n') || content === '' ? content + block : content + '\n' + block;
    return next;
  }
  // Find the line index where the header starts.
  const lineStart = content.lastIndexOf('\n', sectionStart) + 1;
  // Find the next section header after this one (a line starting with '[').
  const after = content.slice(sectionStart);
  const nextSectionMatch = after.slice(after.indexOf('\n') + 1).match(/\n\[[^\]]+\]/);
  const nextSectionRel = nextSectionMatch ? nextSectionMatch.index + 1 : -1;
  const sectionEnd = nextSectionRel === -1 ? content.length : sectionStart + after.indexOf('\n') + 1 + nextSectionRel;
  const before = content.slice(0, lineStart);
  const afterSection = content.slice(sectionEnd);
  const block = `[${header}]\n${bodyLines.join('\n')}\n`;
  return `${before}${block}${before.endsWith('\n') || before === '' ? '' : '\n'}${afterSection}`;
}

function installCodex() {
  const codexDir = codexConfigDir();
  const configPath = path.join(codexDir, 'config.toml');
  const agentsMd = path.join(codexDir, 'AGENTS.md');
  const hooksPath = path.join(codexDir, 'hooks.json');

  if (!fs.existsSync(codexDir)) {
    log(`skip (not installed): Codex CLI → ${codexDir}`);
    return;
  }

  // 1. MCP server in config.toml — upsert [mcp_servers.cave-tools] section.
  const currentConfig = fs.existsSync(configPath) ? fs.readFileSync(configPath, 'utf8') : '';
  const configExists = fs.existsSync(configPath);
  const codexCommand = resolveCaveToolsMcpCommand().command;
  const managedLine = [CAVE_TOOLS_LAUNCHER, GO_BIN_DEFAULT, BLOOD_BIN_DEFAULT]
    .filter((command) => command !== codexCommand)
    .map((command) => `command = ${tomlString(command)}`)
    .find((line) => currentConfig.includes(line));
  if (managedLine) {
    // Move only our own registrations; custom commands are preserved.
    backupOnce(configPath);
    trackPath(configPath, 'update');
    if (!DRY_RUN) {
      fs.writeFileSync(configPath, currentConfig.replace(managedLine, () => `command = ${tomlString(codexCommand)}`), { mode: 0o644 });
    }
    log(`${DRY_RUN ? 'dry-run: would update' : 'updated'}: ${configPath} [mcp_servers.cave-tools] command`);
  } else if (/\[\s*mcp_servers\.cave-tools\s*\]/.test(currentConfig)) {
    log(`unchanged: ${configPath} [mcp_servers.cave-tools] already present`);
  } else {
    const codexMcp = resolveCaveToolsMcpCommand();
    const mcpBody = [
      `command = ${tomlString(codexMcp.command)}`,
      `args = ${tomlArray(codexMcp.args)}`,
    ];
    const nextConfig = upsertTomlSection(currentConfig, 'mcp_servers.cave-tools', mcpBody);
    backupOnce(configPath);
    if (DRY_RUN) {
      trackPath(configPath, 'update');
      log(`dry-run: would upsert [mcp_servers.cave-tools] into ${configPath}`);
    } else {
      fs.writeFileSync(configPath, nextConfig, { mode: 0o644 });
      trackPath(configPath, 'update');
      log(`updated: ${configPath} [mcp_servers.cave-tools]`);
    }
  }

  // 1b. Per-tool approval. Codex's default MCP mode (`auto`) asks before any
  //     tool without a readOnlyHint, and subagents / `codex exec` run with an
  //     approval policy of `never`, so every cave call fails there with
  //     "MCP tool call requires approval" and the agent falls back to shell.
  //     The server now sets readOnlyHint on those tools, which `auto` honours;
  //     this explicit config also covers older cave-tools builds.
  //     Approve only the read-only tools: the MCP server runs outside Codex's
  //     sandbox, so cave__bash / cave__edit / cave__write keep prompting.
  let approvalConfig = fs.existsSync(configPath) ? fs.readFileSync(configPath, 'utf8') : '';
  const approvalBefore = approvalConfig;
  for (const tool of CAVE_READ_ONLY_TOOLS) {
    // Add only when missing so a hand-tuned per-tool entry survives reinstall.
    const header = `mcp_servers.cave-tools.tools.${tool}`;
    if (!approvalConfig.includes(`[${header}]`)) {
      approvalConfig = upsertTomlSection(approvalConfig, header, ['approval_mode = "approve"']);
    }
  }
  if (approvalConfig === approvalBefore) {
    log(`unchanged: ${configPath} cave-tools read-only approvals`);
  } else {
    backupOnce(configPath);
    if (DRY_RUN) {
      trackPath(configPath, 'update');
      log(`dry-run: would approve read-only cave-tools tools in ${configPath}`);
    } else {
      fs.writeFileSync(configPath, approvalConfig, { mode: 0o644 });
      trackPath(configPath, 'update');
      log(`updated: ${configPath} approved read-only cave-tools tools`);
    }
  }

  // 2. Rules block in AGENTS.md.
  upsertFencedBlock(agentsMd, CODEX_CAVE_TOOLS_BLOCK, { skipIfExistingGuidance: true });
  upsertDisciplineBlock(agentsMd);

  // 3. Hooks enable + SessionStart echo. Idempotent via marker check.
  //    Flip [features] hooks = false → true.
  if (fs.existsSync(configPath)) {
    const cfg = fs.readFileSync(configPath, 'utf8');
    if (/\[\s*features\s*\]/.test(cfg) && /^\s*hooks\s*=\s*false\s*$/m.test(cfg)) {
      const nextCfg = cfg.replace(/^(\s*)hooks\s*=\s*false\s*$/m, '$1hooks = true');
      backupOnce(configPath);
      if (DRY_RUN) {
        trackPath(configPath, 'update');
        log(`dry-run: would flip hooks = false → true in ${configPath}`);
      } else {
        fs.writeFileSync(configPath, nextCfg, { mode: 0o644 });
        trackPath(configPath, 'update');
        log(`updated: ${configPath} [features] hooks = true`);
      }
    } else if (!/\[\s*features\s*\]/.test(cfg)) {
      // No [features] section — append one.
      const nextCfg = cfg + (cfg.endsWith('\n') ? '' : '\n') + '\n[features]\nhooks = true\n';
      backupOnce(configPath);
      if (DRY_RUN) {
        trackPath(configPath, 'update');
        log(`dry-run: would append [features] hooks = true to ${configPath}`);
      } else {
        fs.writeFileSync(configPath, nextCfg, { mode: 0o644 });
        trackPath(configPath, 'update');
        log(`updated: ${configPath} appended [features] hooks = true`);
      }
    } else {
      log(`unchanged: ${configPath} hooks already enabled (or feature section present)`);
    }
  }

  //    Write hooks.json with SessionStart echo + background job hooks.
  //    Codex's hooks.json schema requires events nested under a "hooks" wrapper:
  //    { "hooks": { "SessionStart": [...] } }. Merge idempotently: replace only
  //    stale cave-tools job-notify handlers and preserve unrelated hooks/events.
  const nodeBin = nodeLauncher();
  const desiredHooks = buildCodexHooks(nodeBin);
  const hooksBody = JSON.stringify({ hooks: desiredHooks }, null, 2) + '\n';

  if (fs.existsSync(hooksPath)) {
    const existing = fs.readFileSync(hooksPath, 'utf8');
    try {
      const parsed = JSON.parse(existing);
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        throw new Error('hooks.json root must be an object');
      }
      if (!parsed.hooks || typeof parsed.hooks !== 'object' || Array.isArray(parsed.hooks)) {
        parsed.hooks = {};
      }
      const removedStale = stripCodexJobHooks(parsed);
      if (!parsed.hooks || typeof parsed.hooks !== 'object' || Array.isArray(parsed.hooks)) {
        parsed.hooks = {};
      }
      const ensureEvent = (event) => {
        if (!Array.isArray(parsed.hooks[event])) parsed.hooks[event] = [];
      };
      ensureEvent('SessionStart');
      const hasSession = parsed.hooks.SessionStart.some((group) =>
        Array.isArray(group?.hooks) && group.hooks.some((handler) =>
          typeof handler?.command === 'string' && handler.command.includes(CODEX_HOOK_MARKER)));
      if (!hasSession) parsed.hooks.SessionStart.push(desiredHooks.SessionStart[0]);

      ensureEvent('PostToolUse');
      parsed.hooks.PostToolUse.push(desiredHooks.PostToolUse[0]);
      ensureEvent('UserPromptSubmit');
      parsed.hooks.UserPromptSubmit.push(desiredHooks.UserPromptSubmit[0]);

      const merged = JSON.stringify(parsed, null, 2) + '\n';
      if (merged === existing) {
        log(`unchanged: ${hooksPath} already has cave-tools SessionStart and job hooks`);
      } else {
        backupOnce(hooksPath);
        if (DRY_RUN) {
          trackPath(hooksPath, 'update');
          log(`dry-run: would merge cave-tools hooks into ${hooksPath}`);
        } else {
          fs.writeFileSync(hooksPath, merged, { mode: 0o644 });
          trackPath(hooksPath, 'update');
          const stale = removedStale > 0 ? ` (replaced ${removedStale} stale job hook(s))` : '';
          log(`updated: ${hooksPath} merged cave-tools hooks${stale}`);
        }
      }
    } catch (_) {
      backupOnce(hooksPath);
      if (DRY_RUN) {
        trackPath(hooksPath, 'update');
        log(`dry-run: would overwrite ${hooksPath} (existing parse failed)`);
      } else {
        fs.writeFileSync(hooksPath, hooksBody, { mode: 0o644 });
        trackPath(hooksPath, 'update');
        log(`updated: ${hooksPath} (overwrote unparseable existing)`);
      }
    }
  } else {
    if (DRY_RUN) {
      trackPath(hooksPath, 'create');
      log(`dry-run: would create ${hooksPath}`);
    } else {
      ensureDir(path.dirname(hooksPath));
      fs.writeFileSync(hooksPath, hooksBody, { mode: 0o644 });
      trackPath(hooksPath, 'create');
      log(`created: ${hooksPath}`);
    }
  }
}

function opencodeConfigDir() {
  // opencode uses ~/.config/opencode on every platform (incl. Windows via
  // os.homedir()), NOT %APPDATA% — same as caveman install.
  const explicit = process.env.OPENCODE_CONFIG_DIR;
  if (explicit && explicit.trim()) return explicit.trim();
  if (process.env.XDG_CONFIG_HOME) return path.join(process.env.XDG_CONFIG_HOME, 'opencode');
  return path.join(HOME, '.config', 'opencode');
}

function copyDirRecursive(src, dest) {
  ensureDir(dest);
  if (DRY_RUN) return;
  for (const entry of fs.readdirSync(src, { withFileTypes: true })) {
    const s = path.join(src, entry.name);
    const d = path.join(dest, entry.name);
    if (entry.isDirectory()) copyDirRecursive(s, d);
    else if (entry.isFile()) fs.copyFileSync(s, d);
  }
}

function copyFileIfNeeded(src, dest, label) {
  if (!fs.existsSync(src)) {
    log(`skip (missing source): ${src}`);
    return;
  }
  if (DRY_RUN) {
    trackPath(dest, 'write');
    log(`dry-run: would install ${label || dest}`);
    return;
  }
  ensureDir(path.dirname(dest));
  backupOnce(dest);
  fs.copyFileSync(src, dest);
  trackPath(dest, 'write');
  log(`installed: ${dest}`);
}

function zcodeConfigDir() {
  return path.join(HOME, '.zcode');
}

function grokConfigDir() {
  return process.env.GROK_HOME && process.env.GROK_HOME.trim()
    ? process.env.GROK_HOME.trim()
    : path.join(HOME, '.grok');
}

function genericAgentsMcpPath() {
  return path.join(HOME, '.agents', 'mcp.json');
}

function findExecutable(name) {
  const pathEnv = process.env.PATH || '';
  const exts = process.platform === 'win32'
    ? (process.env.PATHEXT || '.EXE;.CMD;.BAT;.COM').split(';')
    : [''];
  for (const dir of pathEnv.split(path.delimiter)) {
    if (!dir) continue;
    for (const ext of exts) {
      const candidate = path.join(dir, process.platform === 'win32' && ext ? `${name}${ext.toLowerCase()}` : name);
      try {
        fs.accessSync(candidate, fs.constants.X_OK);
        return candidate;
      } catch (_) {
        // Try next PATH entry.
      }
    }
  }
  return null;
}

// Launcher shims. Agents inherit whatever PATH their launcher had, so a bare
// `node` can resolve to an ancient toolchain node (an SDK bundle, a system
// package) that starts the MCP server but never answers `initialize`. Pinning
// `process.execPath` instead hardcodes whichever node ran the installer, which
// dies the moment that version is pruned. Write two POSIX shims and point every
// registration at those, so node resolution happens at spawn time.
const LAUNCHER_DIR = path.join(HOME, '.local', 'bin');
const CAVE_NODE_LAUNCHER = path.join(LAUNCHER_DIR, 'cave-node');
const CAVE_TOOLS_LAUNCHER = path.join(LAUNCHER_DIR, 'cave-tools');
const LAUNCHER_MARKER = '# cave-tools launcher shim';
const GO_BIN_DEFAULT = path.join(REPO_ROOT, 'go', 'bin', 'cave-tools-go');
const BLOOD_BIN_DEFAULT = path.join(REPO_ROOT, 'blood', 'bin', 'cave-tools-blood');

function runsVersion(binary) {
  if (process.platform === 'win32' || !isExecutableFile(binary)) return false;
  try {
    execFileSync(binary, ['--version'], { stdio: 'ignore', timeout: 5000 });
    return true;
  } catch (_) {
    return false;
  }
}

// Runtime for the launcher and every MCP entry: --impl blood|go|ts. Without
// the flag a working Blood binary wins; otherwise "auto" keeps the launcher on
// TypeScript and the MCP server on Go when that binary exists.
function selectImpl(argv) {
  let requested = null;
  for (let i = 0; i < argv.length; i += 1) {
    if (argv[i] === '--impl') requested = argv[++i] ?? '';
    else if (argv[i].startsWith('--impl=')) requested = argv[i].slice('--impl='.length);
  }
  if (requested === null) return runsVersion(BLOOD_BIN_DEFAULT) ? 'blood' : 'auto';
  if (!['blood', 'go', 'ts'].includes(requested)) {
    console.error(`error: --impl must be blood, go or ts (got "${requested}")`);
    process.exit(2);
  }
  const binary = { blood: BLOOD_BIN_DEFAULT, go: GO_BIN_DEFAULT }[requested];
  if (binary && !runsVersion(binary)) {
    const build = requested === 'blood' ? 'scripts/build-blood.sh' : 'cd go && go build -o bin/cave-tools-go ./cmd/cave-tools-go';
    console.error(`error: --impl ${requested} needs a working ${binary}. Build it with: ${build}`);
    process.exit(1);
  }
  return requested;
}
const INSTALL_IMPL = selectImpl(process.argv.slice(2));
const LAUNCHER_IMPL = INSTALL_IMPL === 'auto' ? 'ts' : INSTALL_IMPL;

// Quote a value for POSIX sh single-quoted context, so paths with spaces,
// quotes or other shell metacharacters are never reinterpreted.
function posixShellQuote(value) {
  return `'${String(value).replace(/'/g, `'\\''`)}'`;
}

// `case` patterns for the TS-routed arguments. The canonical lists live in
// ./impl-routes.mjs (shared with src/impl-switch.ts); reject anything that
// would change shell pattern semantics instead of emitting it. Tools are
// matched both directly (`webfetch`) and after the `tool` dispatcher token
// (`tool webfetch`), mirroring routesToTypeScript.
for (const command of [...TS_ROUTED_COMMANDS, ...TS_ROUTED_TOOLS, ...BLOOD_TS_ROUTED_COMMANDS]) {
  if (!/^[A-Za-z0-9_-]+$/.test(command)) {
    throw new Error(`unsafe TS-routed command for the launcher shim: ${command}`);
  }
}
const TS_ROUTED_PATTERN = TS_ROUTED_COMMANDS.join('|');
const TS_ROUTED_TOOL_PATTERN = TS_ROUTED_TOOLS.join('|');

const CAVE_NODE_SHIM = `#!/bin/sh
${LAUNCHER_MARKER} — resolve a node >=20 regardless of PATH order or nvm churn.
NVM_DIR="\${NVM_DIR:-$HOME/.nvm}"
INSTALL_NODE=${posixShellQuote(process.execPath)}
SELF=${posixShellQuote(CAVE_NODE_LAUNCHER)}
DEFAULT=$(cat "$NVM_DIR/alias/default" 2>/dev/null)
case "$DEFAULT" in
  v*) ;;
  ?*) DEFAULT="v$DEFAULT" ;;
esac

try_node() {
  cave_cand="$1"
  shift
  [ -d "$cave_cand" ] && cave_cand="$cave_cand/bin/node"
  case "$cave_cand" in
    "$SELF"|"$0") return 1 ;;
  esac
  if [ "$cave_cand" -ef "$SELF" ] 2>/dev/null || [ "$cave_cand" -ef "$0" ] 2>/dev/null; then
    return 1
  fi
  [ -x "$cave_cand" ] || return 1
  cave_major=$("$cave_cand" -p 'process.versions.node.split(".")[0]' 2>/dev/null) || return 1
  case "$cave_major" in
    ''|*[!0-9]*) return 1 ;;
  esac
  [ "$cave_major" -ge 20 ] 2>/dev/null || return 1
  exec "$cave_cand" "$@"
}

try_node "$NVM_DIR/versions/node/$DEFAULT/bin/node" "$@"

nvm_versions=$(ls -d "$NVM_DIR"/versions/node/v* 2>/dev/null | sort -V -r)
if [ -n "$nvm_versions" ]; then
  OLD_IFS=$IFS
  set -f
  IFS='
'
  for cave_cand in $nvm_versions; do
    IFS=$OLD_IFS
    try_node "$cave_cand" "$@"
    IFS='
'
  done
  IFS=$OLD_IFS
  set +f
fi

try_node "$INSTALL_NODE" "$@"

OLD_IFS=$IFS
set -f
IFS=:
for cave_dir in \${PATH:-}; do
  IFS=$OLD_IFS
  case "$cave_dir" in
    /*) ;;
    *) continue ;;
  esac
  [ "$cave_dir" -ef . ] 2>/dev/null && continue
  try_node "$cave_dir/node" "$@"
done
IFS=$OLD_IFS
set +f

try_node /usr/bin/node "$@"
try_node /usr/local/bin/node "$@"

echo "cave-node: no node >=20 found" >&2
exit 1
`;

const CAVE_TOOLS_SHIM = `#!/bin/sh
${LAUNCHER_MARKER} — single entry point for every agent and hook.
# CAVE_TOOLS_IMPL=blood|go|ts selects the runtime; any other value uses the one
# chosen by the installer (./install.sh --impl blood|go|ts).
case "\${CAVE_TOOLS_IMPL:-}" in
  blood|go|ts) ;;
  *) CAVE_TOOLS_IMPL=${LAUNCHER_IMPL} ;;
esac
# Blood serves everything except the TS-routed commands.
if [ "\$CAVE_TOOLS_IMPL" = "blood" ]; then
  case "\${1:-}" in
    ${BLOOD_TS_ROUTED_COMMANDS.join('|')}) ;;
    *)
      cave_blood_bin="\${CAVE_TOOLS_BLOOD_BIN:-}"
      [ -n "$cave_blood_bin" ] || cave_blood_bin=${posixShellQuote(BLOOD_BIN_DEFAULT)}
      case "$cave_blood_bin" in
        /*) ;;
        *) cave_blood_bin="\${PWD:-.}/$cave_blood_bin" ;;
      esac
      if [ -f "$cave_blood_bin" ] && [ -x "$cave_blood_bin" ]; then
        exec "$cave_blood_bin" "$@"
      fi
      printf '%s\\n' "cave-tools: the Blood binary $cave_blood_bin is missing or not executable; build it with scripts/build-blood.sh or go back with ./install.sh --impl go" >&2
      exit 127
      ;;
  esac
fi
# Go implementation: select it before starting Node. A missing or
# non-executable Go binary fails here instead of silently running TypeScript.
# The stdio MCP server (bare or "mcp") and the Node-fetch-backed web tools stay
# in TypeScript even under Go, including the explicit
# "tool webfetch|websearch" dispatcher form; everything else may exec Go.
cave_tools_use_go=1
if [ "$#" -eq 0 ]; then
  cave_tools_use_go=0
else
  case "$1" in
    ${TS_ROUTED_PATTERN}) cave_tools_use_go=0 ;;
    tool)
      case "\${2:-}" in
        ${TS_ROUTED_TOOL_PATTERN}) cave_tools_use_go=0 ;;
      esac
      ;;
  esac
fi
if [ "$cave_tools_use_go" = "1" ] && [ "\${CAVE_TOOLS_IMPL:-}" = "go" ]; then
  if [ -n "\${CAVE_TOOLS_GO_BIN:-}" ]; then
    cave_go_bin="$CAVE_TOOLS_GO_BIN"
  else
    cave_go_bin=${posixShellQuote(GO_BIN_DEFAULT)}
  fi
  # A bare relative name validates against the caller cwd above, but a
  # slashless exec would search PATH instead. Prefix the cwd so the binary
  # that passed the check is exactly the one executed.
  case "$cave_go_bin" in
    /*) ;;
    *) cave_go_bin="\${PWD:-.}/$cave_go_bin" ;;
  esac
  if [ -f "$cave_go_bin" ] && [ -x "$cave_go_bin" ]; then
    exec "$cave_go_bin" "$@"
  fi
  printf '%s\\n' "cave-tools: CAVE_TOOLS_IMPL=go but $cave_go_bin is missing or not executable" >&2
  exit 127
fi
exec ${posixShellQuote(CAVE_NODE_LAUNCHER)} ${posixShellQuote(CAVE_TOOLS_CLI)} "$@"
`;

let launchersReady = null;

function ensureLaunchers() {
  if (launchersReady !== null) return launchersReady;
  if (process.platform === 'win32') {
    // Windows keeps using the package-manager launcher (a .cmd that runs
    // Node); dist/cli.js still honors CAVE_TOOLS_IMPL before any command
    // work. Generating a pre-Node .cmd shim here would need cmd.exe spawn
    // semantics plus removal wiring, which this switch does not attempt.
    launchersReady = false;
    return false;
  }
  ensureDir(LAUNCHER_DIR);
  for (const [target, body] of [[CAVE_NODE_LAUNCHER, CAVE_NODE_SHIM], [CAVE_TOOLS_LAUNCHER, CAVE_TOOLS_SHIM]]) {
    const current = fs.existsSync(target) ? fs.readFileSync(target, 'utf8') : null;
    if (current === body) continue;
    if (current !== null && !current.includes(LAUNCHER_MARKER)) {
      log(`skipped: ${target} exists and was not written by cave-tools — leaving it alone`);
      continue;
    }
    const action = current === null ? 'create' : 'update';
    if (DRY_RUN) {
      trackPath(target, action);
      log(`dry-run: would ${action} launcher ${target}`);
      continue;
    }
    fs.writeFileSync(target, body, { mode: 0o755 });
    fs.chmodSync(target, 0o755);
    trackPath(target, action);
    log(`${action === 'create' ? 'created' : 'updated'}: ${target}`);
  }
  launchersReady = true;
  return true;
}

// Interpreter for hook scripts (`<node> <script.js>`).
function nodeLauncher() {
  return ensureLaunchers() ? CAVE_NODE_LAUNCHER : process.execPath;
}

function isExecutableFile(filePath) {
  try {
    fs.accessSync(filePath, fs.constants.X_OK);
    return fs.statSync(filePath).isFile();
  } catch (_) {
    return false;
  }
}

// Binary for `cave-tools <subcommand>` hook commands.
function caveToolsBin() {
  if (ensureLaunchers()) return CAVE_TOOLS_LAUNCHER;
  return findExecutable('cave-tools') || 'cave-tools';
}

// MCP server registration. The selected native binary is used directly. The
// launcher keeps `mcp` on TypeScript under Go, so it is only the fallback (for
// example the published package, which ships no native binary).
function resolveCaveToolsMcpCommand() {
  if (INSTALL_IMPL === 'blood') return { command: BLOOD_BIN_DEFAULT, args: ['mcp'] };
  if (INSTALL_IMPL !== 'ts' && isExecutableFile(GO_BIN_DEFAULT)) return { command: GO_BIN_DEFAULT, args: ['mcp'] };
  if (ensureLaunchers()) return { command: CAVE_TOOLS_LAUNCHER, args: ['mcp'] };
  const onPath = findExecutable('cave-tools');
  if (onPath) return { command: onPath, args: ['mcp'] };
  if (fs.existsSync(CAVE_TOOLS_CLI)) return { command: process.execPath, args: [CAVE_TOOLS_CLI, 'mcp'] };
  throw new Error('cannot configure MCP: no launcher, `cave-tools` is not on PATH, and dist/cli.js does not exist. Run `pnpm run build` or install cave-tools first.');
}

function tomlString(value) {
  return JSON.stringify(value);
}

function tomlArray(values) {
  return `[${values.map(tomlString).join(', ')}]`;
}

function installOpencodeMcp() {
  // Native opencode install (mirrors caveman):
  //   1. MCP server registration
  //   2. Plugin (session flag + per-turn reinforce + tool.execute.before)
  //   3. Skill + slash command
  //   4. AGENTS.md always-on ruleset
  //   5. Inject into agent defs (subagents may not inherit AGENTS.md)
  const configDir = opencodeConfigDir();
  const configPath = path.join(configDir, 'opencode.json');
  const pluginDir = path.join(configDir, 'plugins', 'cave-tools');
  const commandsDir = path.join(configDir, 'command');
  // opencode discovers commands from both `command/` and `commands/` across
  // versions — write the common `command/` path (global config) and also
  // `commands/` when present so either layout picks it up.
  const commandsDirAlt = path.join(configDir, 'commands');
  const skillsDir = path.join(configDir, 'skills', 'cave-tools');
  const agentsMd = path.join(configDir, 'AGENTS.md');

  backupGlobalRule(agentsMd, 'opencode-AGENTS.md');

  // 1–2. MCP + plugin entry in opencode.json
  const config = readJson(configPath);
  if (!config.$schema) config.$schema = 'https://opencode.ai/config.json';
  if (!config.mcp || typeof config.mcp !== 'object' || Array.isArray(config.mcp)) {
    config.mcp = {};
  }
  const opencodeMcp = resolveCaveToolsMcpCommand();
  const mcpCommand = [opencodeMcp.command, ...opencodeMcp.args];
  if (isOpencodeV2(config)) {
    // V2 defaults MCP servers to Code Mode: tools hide behind the `execute`
    // JS dispatcher instead of the native tool list, so agents never see
    // cave__* next to read/grep/glob. codemode is a V2-only field, and V2
    // ignores it inside a V1-shaped entry — write the native mcp.servers shape.
    delete config.mcp['cave-tools'];
    if (!config.mcp.servers || typeof config.mcp.servers !== 'object' || Array.isArray(config.mcp.servers)) {
      config.mcp.servers = {};
    }
    config.mcp.servers['cave-tools'] = {
      type: 'local',
      command: mcpCommand,
      disabled: false,
      codemode: false,
    };
  } else {
    config.mcp['cave-tools'] = {
      type: 'local',
      command: mcpCommand,
      enabled: true,
    };
  }
  const pluginAbs = opencodePluginAbs(configDir);
  ensureOpencodePluginEntry(config, pluginAbs);
  writeJson(configPath, config);
  log(`${DRY_RUN ? 'dry-run: would configure' : 'configured'}: ${configPath} mcp.cave-tools + plugin ${pluginAbs}`);

  // 3. Plugin payload
  ensureDir(pluginDir);
  copyFileIfNeeded(
    path.join(OPENCODE_PLUGIN_SRC, 'plugin.js'),
    path.join(pluginDir, 'plugin.js'),
    'opencode plugin.js',
  );
  copyFileIfNeeded(
    path.join(OPENCODE_PLUGIN_SRC, 'job-notify.mjs'),
    path.join(pluginDir, 'job-notify.mjs'),
    'opencode job-notify.mjs',
  );
  // OpenCode 2 loads a plugin directory only through <dir>/server or <dir>/index.
  copyFileIfNeeded(
    path.join(OPENCODE_PLUGIN_SRC, 'index.js'),
    path.join(pluginDir, 'index.js'),
    'opencode plugin index.js',
  );
  copyFileIfNeeded(
    path.join(OPENCODE_PLUGIN_SRC, 'package.json'),
    path.join(pluginDir, 'package.json'),
    'opencode plugin package.json',
  );
  // Renamed .cjs because plugin dir is "type": "module".
  copyFileIfNeeded(
    OPENCODE_CONFIG_SRC,
    path.join(pluginDir, 'cave-tools-config.cjs'),
    'opencode cave-tools-config.cjs',
  );
  linkOpencodePluginForOrca(pluginDir);

  // RTK's plugin also rewrites commands run by Code Mode scripts, which parse
  // the output. Guard its V2 hook; re-run this installer after an RTK update.
  const rtkPlugin = path.join(configDir, 'plugins', 'rtk.ts');
  if (fs.existsSync(rtkPlugin)) {
    const source = fs.readFileSync(rtkPlugin, 'utf8');
    if (source.includes(RTK_CODEMODE_GUARD)) log(`unchanged: ${rtkPlugin} Code Mode guard`);
    else if (source.includes(RTK_V2_HOOK)) writeText(rtkPlugin, source.replace(RTK_V2_HOOK, () => RTK_CODEMODE_GUARD + RTK_V2_HOOK));
    else log(`skip: ${rtkPlugin} has an unknown shape, Code Mode guard not added`);
  }

  // 4. Slash command
  copyFileIfNeeded(
    path.join(OPENCODE_PLUGIN_SRC, 'commands', 'cave-tools.md'),
    path.join(commandsDir, 'cave-tools.md'),
    'opencode command/cave-tools.md',
  );
  if (fs.existsSync(commandsDirAlt) || DRY_RUN) {
    copyFileIfNeeded(
      path.join(OPENCODE_PLUGIN_SRC, 'commands', 'cave-tools.md'),
      path.join(commandsDirAlt, 'cave-tools.md'),
      'opencode commands/cave-tools.md',
    );
  }

  // 5. Skill (opencode auto-discovers ~/.config/opencode/skills/*/SKILL.md)
  if (fs.existsSync(OPENCODE_SKILL_SRC)) {
    if (DRY_RUN) {
      trackPath(path.join(skillsDir, 'SKILL.md'), 'write');
      log(`dry-run: would install skill ${skillsDir}/`);
    } else {
      copyDirRecursive(OPENCODE_SKILL_SRC, skillsDir);
      trackPath(path.join(skillsDir, 'SKILL.md'), 'write');
      log(`installed: ${skillsDir}/`);
    }
  } else {
    log(`skip (missing source): ${OPENCODE_SKILL_SRC}`);
  }

  // 6. AGENTS.md always-on ruleset (plugin handles dynamic reinforce/block)
  upsertFencedBlock(agentsMd, OPENCODE_CAVE_TOOLS_BLOCK, { skipIfExistingGuidance: true });

  // Subagent defs may not inherit AGENTS.md — inject ruleset into each agent md.
  injectOpencodeAgentDefs([
    path.join(configDir, 'agent'),
    path.join(configDir, 'agents'),
    path.join(process.cwd(), '.opencode', 'agent'),
    path.join(process.cwd(), '.opencode', 'agents'),
  ]);
  upsertDisciplineBlock(agentsMd);
}

function installZcodeMcp() {
  const zcodeDir = zcodeConfigDir();
  const genericMcpPath = genericAgentsMcpPath();
  backupGlobalRule(path.join(zcodeDir, 'AGENTS.md'), 'zcode-AGENTS.md');
  backupGlobalRule(path.join(zcodeDir, 'skills', 'cave-tools', 'SKILL.md'), 'zcode-cave-tools-SKILL.md');

  const mcpConfig = readJson(genericMcpPath);
  if (!mcpConfig.mcpServers || typeof mcpConfig.mcpServers !== 'object' || Array.isArray(mcpConfig.mcpServers)) {
    mcpConfig.mcpServers = {};
  }

  mcpConfig.mcpServers['cave-tools'] = resolveCaveToolsMcpCommand();

  writeJson(genericMcpPath, mcpConfig);
  log(`${DRY_RUN ? 'dry-run: would configure' : 'configured'}: ${genericMcpPath} mcpServers.cave-tools (ZCode import source)`);

  // ZCode reads its own copy of an imported server; refresh it when present.
  const zcodeConfigPath = path.join(zcodeDir, 'cli', 'config.json');
  const zcodeConfig = readJson(zcodeConfigPath);
  const imported = zcodeConfig.mcp?.servers?.['cave-tools'];
  if (imported && typeof imported === 'object') {
    Object.assign(imported, resolveCaveToolsMcpCommand());
    writeJson(zcodeConfigPath, zcodeConfig);
    log(`${DRY_RUN ? 'dry-run: would configure' : 'configured'}: ${zcodeConfigPath} mcp.servers.cave-tools`);
  }

  upsertFencedBlock(path.join(zcodeDir, 'AGENTS.md'), CAVE_TOOLS_BLOCK, { skipIfExistingGuidance: true });
  upsertDisciplineBlock(path.join(zcodeDir, 'AGENTS.md'));
  writeText(path.join(zcodeDir, 'skills', 'cave-tools', 'SKILL.md'), ZCODE_CAVE_TOOLS_SKILL);
  if (!imported) log('note: in ZCode, open Settings → MCP Servers → Import → Generic .agents, then import cave-tools');
}

function installGrok() {
  const grokDir = grokConfigDir();
  const configPath = path.join(grokDir, 'config.toml');
  const hooksDir = path.join(grokDir, 'hooks');
  const skillsDir = path.join(grokDir, 'skills', 'cave-tools');
  const agentsMd = path.join(grokDir, 'AGENTS.md');

  if (!fs.existsSync(grokDir)) {
    log(`skip (not installed): Grok Build CLI → ${grokDir}`);
    return;
  }

  backupGlobalRule(agentsMd, 'grok-AGENTS.md');
  backupGlobalRule(path.join(skillsDir, 'SKILL.md'), 'grok-cave-tools-SKILL.md');

  const mcp = resolveCaveToolsMcpCommand();
  const configExists = fs.existsSync(configPath);
  const currentConfig = fs.existsSync(configPath) ? fs.readFileSync(configPath, 'utf8') : '';
  const mcpBody = [
    `command = ${tomlString(mcp.command)}`,
    `args = ${tomlArray(mcp.args)}`,
    'enabled = true',
    'startup_timeout_sec = 30',
  ];
  const nextConfig = upsertTomlSection(currentConfig, 'mcp_servers.cave-tools', mcpBody);
  if (nextConfig === currentConfig) {
    log(`unchanged: ${configPath} [mcp_servers.cave-tools]`);
  } else {
    backupOnce(configPath);
    if (DRY_RUN) {
      trackPath(configPath, configExists ? 'update' : 'create');
      log(`dry-run: would upsert [mcp_servers.cave-tools] into ${configPath}`);
    } else {
      ensureDir(path.dirname(configPath));
      fs.writeFileSync(configPath, nextConfig, { mode: 0o644 });
      trackPath(configPath, configExists ? 'update' : 'create');
      log(`updated: ${configPath} [mcp_servers.cave-tools]`);
    }
  }

  // Grok ignores SessionStart stdout, so put always-on guidance in AGENTS.md
  // and install the skill in Grok's native skill path.
  upsertFencedBlock(agentsMd, CAVE_TOOLS_BLOCK, { skipIfExistingGuidance: true });
  upsertDisciplineBlock(agentsMd);
  copyFile(path.join(CLAUDE_BUNDLE_DIR, 'skills/cave-tools/SKILL.md'), path.join(skillsDir, 'SKILL.md'), 0o644);
  rewriteSkillHookPath(path.join(skillsDir, 'SKILL.md'), hooksDir);

  // Copy only hooks that are safe in Grok's model: activate writes the shared
  // mode flag as a side effect, redirect enforces built-in tool replacement.
  const activatePath = path.join(hooksDir, 'cave-tools-activate.js');
  const redirectPath = path.join(hooksDir, 'cave-tools-redirect.sh');
  copyFile(path.join(CLAUDE_BUNDLE_DIR, 'hooks/cave-tools-config.js'), path.join(hooksDir, 'cave-tools-config.js'), 0o644);
  copyFile(path.join(CLAUDE_BUNDLE_DIR, 'hooks/cave-tools-activate.js'), activatePath, 0o755);
  copyFile(path.join(CLAUDE_BUNDLE_DIR, 'hooks/cave-tools-redirect.sh'), redirectPath, 0o755);

  const hooksPath = path.join(hooksDir, 'cave-tools.json');
  const hooksBody = {
    description: 'cave-tools Grok integration: writes mode flag and redirects built-in tools to cave__* MCP tools.',
    hooks: {
      SessionStart: [{
        hooks: [{
          type: 'command',
          command: `${tomlString(nodeLauncher())} ${tomlString(activatePath)}`,
          timeout: 5,
        }],
      }],
      PreToolUse: [{
        matcher: 'Read|Grep|Glob|Edit|Write|WebFetch|WebSearch|Bash|read_file|grep|list_dir|search_replace|web_fetch|web_search|run_terminal_cmd',
        hooks: [{
          type: 'command',
          command: `bash ${tomlString(redirectPath)}`,
          timeout: 3,
        }],
      }],
    },
  };
  writeJson(hooksPath, hooksBody);
  log(`${DRY_RUN ? 'dry-run: would configure' : 'configured'}: ${hooksPath} hooks for Grok`);
}

function injectOpencodeAgentDefs(agentDirs, block = OPENCODE_CAVE_TOOLS_BLOCK) {
  for (const dir of agentDirs) {
    let entries;
    try {
      entries = fs.readdirSync(dir);
    } catch (e) {
      continue; // dir doesn't exist — nothing to patch
    }
    for (const entry of entries) {
      if (!entry.endsWith('.md')) continue;
      upsertFencedBlock(path.join(dir, entry), block, { skipIfExistingGuidance: true });
    }
  }
}

function claudeMcpJsonPath() {
  const dir = process.env.CLAUDE_CONFIG_DIR;
  if (dir && dir.trim()) return path.join(dir.trim(), '.claude.json');
  return path.join(HOME, '.claude.json');
}

function installMcpServersTarget(label, configPath, detectPath) {
  if (!fs.existsSync(configPath) && detectPath && !fs.existsSync(detectPath)) {
    log(`skip (not installed): ${label} → ${detectPath}`);
    return;
  }

  const config = readJson(configPath);
  if (!config.mcpServers || typeof config.mcpServers !== 'object' || Array.isArray(config.mcpServers)) {
    config.mcpServers = {};
  }

  config.mcpServers['cave-tools'] = resolveCaveToolsMcpCommand();

  writeJson(configPath, config);
  log(`${DRY_RUN ? 'dry-run: would configure' : 'configured'}: ${configPath} mcpServers.cave-tools (${label})`);
}

function targetDefinitions() {
  return [
    { key: 'claude', label: 'Claude Code', configPath: claudeMcpJsonPath(), detectPath: process.env.CLAUDE_CONFIG_DIR || path.join(HOME, '.claude'), special: 'claude' },
    { key: 'codex', label: 'Codex CLI', configPath: path.join(HOME, '.codex', 'config.toml'), detectPath: path.join(HOME, '.codex'), special: 'codex' },
    { key: 'gemini', label: 'Gemini CLI', configPath: path.join(HOME, '.gemini', 'settings.json'), detectPath: path.join(HOME, '.gemini'), shape: 'mcpServers' },
    { key: 'antigravity', label: 'Antigravity IDE', configPath: path.join(HOME, '.gemini', 'antigravity', 'mcp_config.json'), detectPath: path.join(HOME, '.gemini', 'antigravity'), shape: 'mcpServers' },
    { key: 'antigravity-cli', label: 'Antigravity CLI', configPath: path.join(HOME, '.gemini', 'antigravity-cli', 'mcp_config.json'), detectPath: path.join(HOME, '.gemini', 'antigravity-cli'), shape: 'mcpServers' },
    { key: 'antigravity-ide', label: 'Antigravity IDE (alt)', configPath: path.join(HOME, '.gemini', 'antigravity-ide', 'mcp_config.json'), detectPath: path.join(HOME, '.gemini', 'antigravity-ide'), shape: 'mcpServers' },
    { key: 'antigravity-shared', label: 'Antigravity shared', configPath: path.join(HOME, '.gemini', 'config', 'mcp_config.json'), detectPath: path.join(HOME, '.gemini', 'config'), shape: 'mcpServers' },
    { key: 'antigravity-backup', label: 'Antigravity backup', configPath: path.join(HOME, '.gemini', 'antigravity-backup', 'mcp_config.json'), detectPath: path.join(HOME, '.gemini', 'antigravity-backup'), shape: 'mcpServers' },
    { key: 'kiro', label: 'Kiro CLI', configPath: path.join(HOME, '.kiro', 'settings', 'mcp.json'), detectPath: path.join(HOME, '.kiro'), shape: 'mcpServers' },
    { key: 'cursor', label: 'Cursor', configPath: path.join(HOME, '.cursor', 'mcp.json'), detectPath: path.join(HOME, '.cursor'), shape: 'mcpServers' },
    { key: 'opencode', label: 'OpenCode', configPath: path.join(opencodeConfigDir(), 'opencode.json'), detectPath: opencodeConfigDir(), special: 'opencode' },
    { key: 'grok', label: 'Grok Build CLI', configPath: path.join(grokConfigDir(), 'config.toml'), detectPath: grokConfigDir(), special: 'grok' },
    { key: 'zcode', label: 'ZCode', configPath: path.join(zcodeConfigDir(), 'AGENTS.md'), detectPath: zcodeConfigDir(), special: 'zcode' },
    { key: 'hermes', label: 'Hermes Agent', configPath: path.join(HOME, '.hermes', 'config.yaml'), detectPath: path.join(HOME, '.hermes'), special: 'hermes' },
  ];
}

function isDetected(target) {
  return fs.existsSync(target.configPath) || fs.existsSync(target.detectPath);
}

function printTargets(targets) {
  section('Targets');
  log(`${pad('Key', 20)} ${pad('Status', 9)} Config path`);
  log(`${'-'.repeat(20)} ${'-'.repeat(9)} ${'-'.repeat(60)}`);
  for (const target of targets) {
    const status = isDetected(target) ? 'detected' : 'missing';
    log(`${pad(target.key, 20)} ${pad(status, 9)} ${target.configPath}`);
  }
}

function printSelectedTargets(targets) {
  if (!VERBOSE) return;
  section('Selected targets');
  log(`${pad('Key', 20)} Config path`);
  log(`${'-'.repeat(20)} ${'-'.repeat(60)}`);
  for (const target of targets) log(`${pad(target.key, 20)} ${target.configPath}`);
}

function parseRequestedKeys(raw, targets) {
  const byKey = new Map(targets.map((target, index) => [String(index + 1), target.key]));
  for (const target of targets) byKey.set(target.key, target.key);
  const keys = raw
    .split(',')
    .map((part) => part.trim())
    .filter(Boolean)
    .flatMap((part) => (part === 'all' ? targets.filter(isDetected).map((target) => target.key) : [part]));

  const resolved = [];
  for (const key of keys) {
    const resolvedKey = byKey.get(key);
    if (!resolvedKey) throw new Error(`unknown target: ${key}`);
    if (!resolved.includes(resolvedKey)) resolved.push(resolvedKey);
  }
  return resolved;
}

async function selectTargets(targets) {
  const args = process.argv.slice(2);
  const requested = [];
  let all = false;

  for (let i = 0; i < args.length; i += 1) {
    const arg = args[i];
    if (arg === '--') continue;
    if (arg === '--help' || arg === '-h') {
      log('Usage: pnpm run install:agents -- [--all|--agent <name>|--impl <blood|go|ts>|--with-extra-rules|--list|--dry-run|--verbose]');
      log('Targets: ' + targets.map((target) => target.key).join(', '));
      log('Flags:');
      log('  --impl <name>       Runtime for the launcher and MCP entries: blood, go or ts.');
      log('                      Default: blood when blood/bin/cave-tools-blood works.');
      log('  --with-extra-rules  Also write the cave-discipline block (cave-tools + RTK-proxy +');
      log('                      codebase-memory-mcp + mcp-init-wait + subagent rules). Off by default.');
      process.exit(0);
    }
    if (arg === '--dry-run') continue;
    if (arg === '--verbose') continue;
    if (arg === '--with-extra-rules') continue;
    if (arg.startsWith('--impl=')) continue;
    if (arg === '--impl') {
      i += 1;
      continue;
    }
    if (arg === '--list') {
      printTargets(targets);
      process.exit(0);
    }
    if (arg === '--all') {
      all = true;
      continue;
    }
    if (arg === '--agent') {
      requested.push(...parseRequestedKeys(args[++i] || '', targets));
      continue;
    }
    if (arg.startsWith('--agent=')) {
      requested.push(...parseRequestedKeys(arg.slice('--agent='.length), targets));
      continue;
    }
    throw new Error(`unknown argument: ${arg}`);
  }

  if (all) return targets.filter(isDetected);
  if (requested.length > 0) return targets.filter((target) => requested.includes(target.key));
  if (!process.stdin.isTTY) return targets.filter(isDetected);

  const detected = targets.filter(isDetected);
  section('Detected targets');
  detected.forEach((target, index) => log(`  ${index + 1}. ${target.key} (${target.label})`));
  const rl = readline.createInterface({ input: process.stdin, output: process.stdout });
  const answer = (await rl.question('Install targets (all, comma numbers/names, cancel) [all]: ')).trim() || 'all';
  rl.close();
  if (answer === 'cancel' || answer === 'none') return [];
  const keys = parseRequestedKeys(answer, detected);
  return targets.filter((target) => keys.includes(target.key));
}

async function ensureSearchBins() {
  const binsJs = path.join(REPO_ROOT, 'dist', 'runtime', 'bins.js');
  if (!fs.existsSync(binsJs)) {
    log('skip bins: dist/runtime/bins.js missing — run pnpm build');
    return;
  }
  section('Search CLIs');
  const { ensureBins } = await import(pathToFileURL(binsJs).href);
  await ensureBins({ log });
}

function installSelectedTargets(targets) {
  const keys = new Set(targets.map((target) => target.key));
  if (keys.has('claude')) {
    const claudeTarget = targets.find((target) => target.key === 'claude');
    installMcpServersTarget(claudeTarget.label, claudeTarget.configPath, claudeTarget.detectPath);
    installClaudeMcp();
    installSharedCavemanSkill();
    installCaveToolsClaudeHooks();
  }
  if (keys.has('codex')) installCodex();
  if (keys.has('opencode')) installOpencodeMcp();
  if (keys.has('grok')) installGrok();
  if (keys.has('zcode')) installZcodeMcp();
  if (keys.has('hermes')) installHermes();

  for (const target of targets) {
    if (target.shape === 'mcpServers') installMcpServersTarget(target.label, target.configPath, target.detectPath);
  }

  if ([...keys].some((key) => key === 'gemini' || key.startsWith('antigravity'))) {
    installGeminiAndAntigravityRules();
  }
  if (keys.has('kiro')) installKiroRules();
  if (keys.has('cursor')) {
    installCursorHooks();
    installCursorRules();
  }
}

function installGeminiAndAntigravityRules() {
  const geminiDir = path.join(HOME, '.gemini');
  if (!fs.existsSync(geminiDir)) {
    log(`skip (not installed): Gemini/Antigravity rules → ${geminiDir}`);
    return;
  }

  upsertFencedBlock(path.join(geminiDir, 'GEMINI.md'), CAVE_TOOLS_BLOCK, { skipIfExistingGuidance: true });
  upsertFencedBlock(path.join(geminiDir, 'AGENTS.md'), CAVE_TOOLS_BLOCK, { skipIfExistingGuidance: true });
  upsertDisciplineBlock(path.join(geminiDir, 'AGENTS.md'));

  installGeminiRedirectHook(geminiDir);
  installAntigravityRedirectHook(geminiDir);
  installAntigravityCliPermissions(geminiDir);

  // Antigravity variants have their own rules locations alongside the shared
  // gemini config. With --with-extra-rules, write the discipline block to the
  // cli/AGENTS.md and the ide/agents/ dir so both variants pick it up.
  if (WITH_EXTRA_RULES) {
    const agCliAgents = path.join(geminiDir, 'antigravity-cli', 'AGENTS.md');
    if (fs.existsSync(path.dirname(agCliAgents))) upsertDisciplineBlock(agCliAgents);
    const agIdeAgentsDir = path.join(geminiDir, 'antigravity-ide', 'agents');
    if (fs.existsSync(agIdeAgentsDir)) upsertDisciplineBlock(path.join(agIdeAgentsDir, 'cave-discipline.md'));
  }
}

// Antigravity 2.0 (IDE and CLI) runs PreToolUse hooks from the shared
// customization dir ~/.gemini/config/hooks.json: a map of named groups, with
// the call on stdin as toolCall {name, args} and a flat {"decision":"deny"}
// read from stdout. The shared redirect script handles that envelope. Our
// group is keyed "cave-tools", so reinstall overwrites only it.
const ANTIGRAVITY_HOOK_GROUP = 'cave-tools';
const ANTIGRAVITY_REDIRECT_MATCHER = [
  'view_file', 'grep_search', 'find_by_name', 'list_dir', 'search_web', 'read_url_content',
  'run_command', 'write_to_file', 'replace_file_content', 'multi_replace_file_content',
].join('|');

function installAntigravityRedirectHook(geminiDir) {
  const configDir = path.join(geminiDir, 'config');
  if (!fs.existsSync(configDir)) {
    log(`skip (not installed): Antigravity hooks → ${configDir}`);
    return;
  }
  const redirectPath = path.join(configDir, 'hooks', 'cave-tools-redirect.sh');
  copyFile(path.join(CLAUDE_BUNDLE_DIR, 'hooks/cave-tools-redirect.sh'), redirectPath, 0o755);

  const hooksPath = path.join(configDir, 'hooks.json');
  const hooks = readJson(hooksPath);
  hooks[ANTIGRAVITY_HOOK_GROUP] = {
    PreToolUse: [{
      matcher: ANTIGRAVITY_REDIRECT_MATCHER,
      hooks: [{ type: 'command', command: redirectPath, timeout: 5 }],
    }],
  };
  writeJson(hooksPath, hooks);
  log(`${DRY_RUN ? 'dry-run: would configure' : 'configured'}: ${hooksPath} ${ANTIGRAVITY_HOOK_GROUP} PreToolUse redirect`);
}

// Antigravity CLI defaults every MCP tool to Ask. Allow the read-only cave
// tools so a subagent that cannot answer a prompt still reaches them; the
// CLI syncs permissions to the IDE. Mutating tools keep asking.
function installAntigravityCliPermissions(geminiDir) {
  const cliDir = path.join(geminiDir, 'antigravity-cli');
  if (!fs.existsSync(cliDir)) {
    log(`skip (not installed): Antigravity CLI permissions → ${cliDir}`);
    return;
  }
  const settingsPath = path.join(cliDir, 'settings.json');
  const settings = readJson(settingsPath);
  if (!settings.permissions || typeof settings.permissions !== 'object' || Array.isArray(settings.permissions)) {
    settings.permissions = {};
  }
  const allow = Array.isArray(settings.permissions.allow) ? settings.permissions.allow : [];
  const missing = CAVE_READ_ONLY_TOOLS
    .map((tool) => `mcp(cave-tools/${tool})`)
    .filter((rule) => !allow.includes(rule));
  if (missing.length === 0) {
    log(`unchanged: ${settingsPath} cave-tools read-only permissions`);
    return;
  }
  settings.permissions.allow = [...allow, ...missing];
  writeJson(settingsPath, settings);
  log(`${DRY_RUN ? 'dry-run: would configure' : 'configured'}: ${settingsPath} allow ${missing.length} read-only cave-tools tools`);
}

// Gemini's BeforeTool can block, and it reads the same flat
// {"decision":"deny"} shape Grok does, so the shared redirect script serves it
// with no new emitter.
function installGeminiRedirectHook(geminiDir) {
  const hooksDir = path.join(geminiDir, 'hooks');
  const redirectPath = path.join(hooksDir, 'cave-tools-redirect.sh');
  copyFile(path.join(CLAUDE_BUNDLE_DIR, 'hooks/cave-tools-redirect.sh'), redirectPath, 0o755);

  const settingsPath = path.join(geminiDir, 'settings.json');
  const settings = readJson(settingsPath);
  if (!settings.hooks || typeof settings.hooks !== 'object' || Array.isArray(settings.hooks)) {
    settings.hooks = {};
  }
  if (!Array.isArray(settings.hooks.BeforeTool)) settings.hooks.BeforeTool = [];

  const already = settings.hooks.BeforeTool.some((group) =>
    Array.isArray(group?.hooks)
    && group.hooks.some((h) => String(h?.command ?? '').includes('cave-tools-redirect')));
  if (already) {
    log(`unchanged: ${settingsPath} hooks.BeforeTool cave-tools redirect`);
    return;
  }

  // Prepend so the block decision lands before the rtk rewrite and any
  // observer hooks that would otherwise report a call we are about to deny.
  settings.hooks.BeforeTool.unshift({
    matcher: 'read_file|read_many_files|grep_search|search_file_content|glob|list_directory|google_search|web_fetch',
    hooks: [{ type: 'command', command: redirectPath }],
  });
  writeJson(settingsPath, settings);
  log(`${DRY_RUN ? 'dry-run: would configure' : 'configured'}: ${settingsPath} hooks.BeforeTool cave-tools redirect`);
}

// Hermes keeps MCP servers and plugin activation in one YAML file. There is no
// YAML dependency in this repo, so both edits are line-oriented and idempotent
// — the same approach upsertTomlSection takes for Grok and Codex.
function upsertHermesYaml(text, mcp) {
  let out = text.endsWith('\n') || text === '' ? text : `${text}\n`;
  // Move only our own registrations; custom commands are preserved.
  for (const command of [CAVE_TOOLS_LAUNCHER, GO_BIN_DEFAULT, BLOOD_BIN_DEFAULT]) {
    out = out.replace(`    command: ${command}\n`, () => `    command: ${mcp.command}\n`);
  }

  if (!/^plugins:/m.test(out)) {
    out += 'plugins:\n  enabled:\n  - cave-tools\n';
  } else if (!/^\s+-\s*cave-tools\s*$/m.test(out)) {
    // Append to the existing enabled list, after its last "- item" line.
    out = out.replace(/(^plugins:\n(?:.*\n)*?\s+enabled:\n(?:\s+-\s*\S.*\n)*)/m,
      (block) => `${block}  - cave-tools\n`);
  }

  if (!/^mcp_servers:/m.test(out)) {
    out += [
      'mcp_servers:',
      '  cave-tools:',
      `    command: ${mcp.command}`,
      '    args:',
      ...mcp.args.map((a) => `    - ${a}`),
      '',
    ].join('\n');
  } else if (!/^\s+cave-tools:/m.test(out.slice(out.indexOf('mcp_servers:')))) {
    out = out.replace(/^mcp_servers:\n/m, [
      'mcp_servers:',
      '  cave-tools:',
      `    command: ${mcp.command}`,
      '    args:',
      ...mcp.args.map((a) => `    - ${a}`),
      '',
    ].join('\n'));
  }

  return out;
}

function installHermes() {
  const hermesDir = path.join(HOME, '.hermes');
  if (!fs.existsSync(hermesDir)) {
    log(`skip (not installed): Hermes Agent → ${hermesDir}`);
    return;
  }

  const configPath = path.join(hermesDir, 'config.yaml');
  const pluginDir = path.join(hermesDir, 'plugins', 'cave-tools');
  const soulMd = path.join(hermesDir, 'SOUL.md');

  backupGlobalRule(soulMd, 'hermes-SOUL.md');

  copyFile(path.join(HERMES_PLUGIN_SRC, '__init__.py'), path.join(pluginDir, '__init__.py'), 0o644);
  copyFile(path.join(HERMES_PLUGIN_SRC, 'plugin.yaml'), path.join(pluginDir, 'plugin.yaml'), 0o644);

  const exists = fs.existsSync(configPath);
  const current = exists ? fs.readFileSync(configPath, 'utf8') : '';
  const next = upsertHermesYaml(current, resolveCaveToolsMcpCommand());
  if (next === current) {
    log(`unchanged: ${configPath} mcp_servers.cave-tools + plugins.enabled`);
  } else if (DRY_RUN) {
    trackPath(configPath, exists ? 'update' : 'create');
    log(`dry-run: would update ${configPath} mcp_servers.cave-tools + plugins.enabled`);
  } else {
    backupOnce(configPath);
    ensureDir(path.dirname(configPath));
    fs.writeFileSync(configPath, next, { mode: 0o644 });
    trackPath(configPath, exists ? 'update' : 'create');
    log(`updated: ${configPath} mcp_servers.cave-tools + plugins.enabled`);
  }

  // SOUL.md is the user-level system prompt Hermes auto-injects; AGENTS.md is
  // resolved per-project from the cwd, so global guidance belongs here. Hermes
  // tool names differ from Claude's, so use the Hermes rules file rather than
  // the generic block — same split Kiro uses.
  if (!fs.existsSync(HERMES_CAVE_TOOLS_PATH)) {
    log(`skip (missing): ${HERMES_CAVE_TOOLS_PATH}`);
  } else {
    const body = fs.readFileSync(HERMES_CAVE_TOOLS_PATH, 'utf8').trim();
    upsertFencedBlock(soulMd, `${MARKER_BEGIN}\n${body}\n${MARKER_END}\n`, { skipIfExistingGuidance: true });
  }
}

function installKiroRules() {
  const kiroDir = path.join(HOME, '.kiro');
  if (!fs.existsSync(kiroDir)) {
    log(`skip (not installed): Kiro rules → ${kiroDir}`);
    return;
  }
  const steering = path.join(kiroDir, 'steering');
  ensureDir(steering);

  // Full-file writes with inclusion: always frontmatter. Kiro tool names in
  // rules/cave-tools-kiro.md (fs_read/execute_bash → cave__*). Not the generic
  // Claude block ("When caveman mode loads…").
  if (!fs.existsSync(KIRO_CAVE_TOOLS_PATH)) {
    log(`skip (missing): ${KIRO_CAVE_TOOLS_PATH}`);
  } else {
    writeText(
      path.join(steering, 'cave-tools.md'),
      readKiroSteeringFile(KIRO_CAVE_TOOLS_PATH, MARKER_BEGIN, MARKER_END),
    );
  }

  if (fs.existsSync(KIRO_COMPRESSION_PATH)) {
    writeText(path.join(steering, '07-compression-tools.md'), fs.readFileSync(KIRO_COMPRESSION_PATH, 'utf8'));
  }
  if (fs.existsSync(KIRO_EDIT_SAFETY_PATH)) {
    writeText(path.join(steering, '08-edit-safety.md'), fs.readFileSync(KIRO_EDIT_SAFETY_PATH, 'utf8'));
  }

  const hookDest = path.join(kiroDir, 'hooks', 'cave-tools-redirect.sh');
  copyFile(KIRO_REDIRECT_HOOK_SRC, hookDest, 0o755);

  // kiro convention: one steering file per concern. Discipline gets its own.
  if (WITH_EXTRA_RULES && fs.existsSync(DISCIPLINE_RULES_PATH)) {
    writeText(
      path.join(steering, 'cave-discipline.md'),
      readKiroSteeringFile(DISCIPLINE_RULES_PATH, DISCIPLINE_MARKER_BEGIN, DISCIPLINE_MARKER_END),
    );
  }
}

const CURSOR_JOB_HOOK_REF = 'cursor-job-notify.mjs';
const CURSOR_JOB_HOOK_TIMEOUT_SEC = 5;
const CURSOR_JOB_HOOK_EVENTS = ['postToolUse', 'beforeSubmitPrompt', 'sessionStart'];

function buildCursorJobHook(nodeBin) {
  const jobScript = path.join(REPO_ROOT, 'scripts', CURSOR_JOB_HOOK_REF);
  return {
    command: `"${nodeBin}" "${jobScript}"`,
    timeout: CURSOR_JOB_HOOK_TIMEOUT_SEC,
  };
}

function isOwnCursorJobHook(handler) {
  return typeof handler?.command === 'string' && handler.command.includes(CURSOR_JOB_HOOK_REF);
}

function stripCursorJobHooks(parsed) {
  let removed = 0;
  const roots = [parsed?.hooks, parsed].filter((root) =>
    root && typeof root === 'object' && !Array.isArray(root));
  for (const root of roots) {
    for (const event of Object.keys(root)) {
      if (!Array.isArray(root[event])) continue;
      let changed = false;
      const nextEntries = [];
      for (const entry of root[event]) {
        if (entry && typeof entry === 'object' && Array.isArray(entry.hooks)) {
          const hooks = entry.hooks.filter((handler) => {
            if (!isOwnCursorJobHook(handler)) return true;
            removed += 1;
            return false;
          });
          if (hooks.length === entry.hooks.length) nextEntries.push(entry);
          else {
            changed = true;
            if (hooks.length > 0) nextEntries.push({ ...entry, hooks });
          }
        } else if (isOwnCursorJobHook(entry)) {
          removed += 1;
          changed = true;
        } else {
          nextEntries.push(entry);
        }
      }
      if (!changed) continue;
      if (nextEntries.length === 0) delete root[event];
      else root[event] = nextEntries;
    }
  }
  return removed;
}

function installCursorHooks() {
  const cursorDir = path.join(HOME, '.cursor');
  const hooksPath = path.join(cursorDir, 'hooks.json');
  if (!fs.existsSync(cursorDir)) {
    log(`skip (not installed): Cursor CLI → ${cursorDir}`);
    return;
  }

  const nodeBin = nodeLauncher();
  const handler = buildCursorJobHook(nodeBin);
  const existing = fs.existsSync(hooksPath) ? fs.readFileSync(hooksPath, 'utf8') : null;
  let parsed;
  if (existing === null || existing.trim() === '') {
    parsed = { version: 1, hooks: {} };
  } else {
    try {
      parsed = JSON.parse(existing);
    } catch (error) {
      log(`skip (invalid JSON): ${hooksPath} — leaving existing file unchanged`);
      return;
    }
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      log(`skip (invalid structure): ${hooksPath} — leaving existing file unchanged`);
      return;
    }
  }
  if (parsed.version === undefined) parsed.version = 1;
  if (parsed.hooks === undefined) parsed.hooks = {};
  if (!parsed.hooks || typeof parsed.hooks !== 'object' || Array.isArray(parsed.hooks)) {
    log(`skip (invalid hooks structure): ${hooksPath} — leaving existing file unchanged`);
    return;
  }
  for (const event of CURSOR_JOB_HOOK_EVENTS) {
    if (parsed.hooks[event] !== undefined && !Array.isArray(parsed.hooks[event])) {
      log(`skip (invalid ${event} structure): ${hooksPath} — leaving existing file unchanged`);
      return;
    }
  }

  const removedStale = stripCursorJobHooks(parsed);
  if (!parsed.hooks || typeof parsed.hooks !== 'object' || Array.isArray(parsed.hooks)) {
    parsed.hooks = {};
  }
  for (const event of CURSOR_JOB_HOOK_EVENTS) {
    if (!Array.isArray(parsed.hooks[event])) parsed.hooks[event] = [];
    const list = parsed.hooks[event];
    const grouped = list.some((entry) => entry && typeof entry === 'object' && Array.isArray(entry.hooks));
    list.push(grouped ? { hooks: [{ ...handler }] } : { ...handler });
  }

  const next = JSON.stringify(parsed, null, 2) + '\n';
  if (existing === next) {
    log(`unchanged: ${hooksPath} already has cave-tools job hooks`);
    return;
  }
  backupOnce(hooksPath);
  const action = existing === null ? 'create' : 'update';
  if (DRY_RUN) {
    trackPath(hooksPath, action);
    log(`dry-run: would ${action} ${hooksPath}`);
    return;
  }
  ensureDir(cursorDir);
  fs.writeFileSync(hooksPath, next, { mode: 0o644 });
  trackPath(hooksPath, action);
  const stale = removedStale > 0 ? ` (replaced ${removedStale} stale job hook(s))` : '';
  log(`${action === 'create' ? 'created' : 'updated'}: ${hooksPath}${stale}`);
}

// Cursor rules live in ~/.cursor/rules/*.mdc with YAML frontmatter. The
// cave-tools block is always installed (alwaysApply: true); discipline is
// additional and only installed with --with-extra-rules. Managed files carry
// an ownership marker + content digest so user-edited or unrelated files are
// preserved. Symlinks are never followed or removed.
function installCursorRules() {
  const cursorDir = path.join(HOME, '.cursor');
  const cursorRulesDir = path.join(cursorDir, 'rules');
  const lstat = (filePath) => {
    try { return fs.lstatSync(filePath); } catch { return null; }
  };
  const cursorDirStat = lstat(cursorDir);
  if (!cursorDirStat || !cursorDirStat.isDirectory()) {
    log(`skip (not a regular Cursor directory): ${cursorDir} — leaving existing path unchanged`);
    return;
  }
  const rulesDirStat = lstat(cursorRulesDir);
  if (rulesDirStat && !rulesDirStat.isDirectory()) {
    log(`skip (symlink or non-directory): ${cursorRulesDir} — leaving existing path unchanged`);
    return;
  }
  const upsertRule = (filePath, marker, next, acceptLegacy) => {
    const stat = lstat(filePath);
    if (stat && !stat.isFile()) {
      log(`skip (not a regular file): ${filePath} — leaving existing path unchanged`);
      return;
    }
    if (stat) {
      const current = fs.readFileSync(filePath, 'utf8');
      if (current === next) {
        log(`unchanged: ${filePath}`);
        return;
      }
      if (!isOwnedUnmodifiedCursorRule(current, marker) && !(acceptLegacy && acceptLegacy(current))) {
        log(`skip (not an unmodified cave-tools rule): ${filePath} — leaving existing file unchanged`);
        return;
      }
      backupOnce(filePath);
      if (DRY_RUN) {
        trackPath(filePath, 'update');
        log(`dry-run: would update ${filePath}`);
        return;
      }
      ensureDir(path.dirname(filePath));
      fs.writeFileSync(filePath, next, { mode: 0o644 });
      trackPath(filePath, 'update');
      log(`updated: ${filePath}`);
      return;
    }
    if (DRY_RUN) {
      trackPath(filePath, 'create');
      log(`dry-run: would create ${filePath}`);
      return;
    }
    ensureDir(path.dirname(filePath));
    fs.writeFileSync(filePath, next, { mode: 0o644 });
    trackPath(filePath, 'create');
    log(`created: ${filePath}`);
  };

  const rulesFrontmatter = '---\ndescription: Cave Tools MCP rules — optimized file/shell/web tools.\nglobs: "**/*"\nalwaysApply: true\n---\n\n';
  upsertRule(
    path.join(cursorRulesDir, 'cave-tools.mdc'),
    CURSOR_RULES_MARKER,
    buildManagedCursorRule(rulesFrontmatter, CURSOR_RULES_MARKER, CURSOR_CAVE_TOOLS_BLOCK),
  );

  if (WITH_EXTRA_RULES) {
    const discFrontmatter = '---\ndescription: Cave discipline rules — cave-tools MCP, RTK, codebase-memory-mcp, MCP init, subagent propagation.\nglobs: "**/*"\nalwaysApply: true\n---\n\n';
    const body = fs.readFileSync(DISCIPLINE_RULES_PATH, 'utf8').trimEnd() + '\n';
    const block = `${DISCIPLINE_MARKER_BEGIN}\n${body}${DISCIPLINE_MARKER_END}\n`;
    upsertRule(
      path.join(cursorRulesDir, 'cave-discipline.mdc'),
      CURSOR_DISCIPLINE_MARKER,
      buildManagedCursorRule(discFrontmatter, CURSOR_DISCIPLINE_MARKER, block),
      (current) => isLegacyCursorDisciplineRule(current, DISCIPLINE_MARKER_BEGIN, DISCIPLINE_MARKER_END, body),
    );
  }
}

function installSharedCavemanSkill() {
  backupGlobalRule(path.join(HOME, '.agents', 'skills', 'caveman', 'SKILL.md'), 'agents-caveman-SKILL.md');
  upsertFencedBlock(path.join(HOME, '.agents', 'skills', 'caveman', 'SKILL.md'), CAVE_TOOLS_POINTER_BLOCK);
}

// Copy a file with mode 0755 for scripts. Backs up the destination on first
// overwrite. Silently skips if source is missing — lets the install script
// run cleanly even if the claude/ bundle is partially absent.
function copyFile(src, dest, mode = 0o644) {
  if (!fs.existsSync(src)) {
    log(`skip (missing): ${src}`);
    return;
  }
  ensureDir(path.dirname(dest));
  if (fs.existsSync(dest)) backupOnce(dest);
  if (DRY_RUN) {
    trackPath(dest, 'copy');
    log(`dry-run: would copy ${src} → ${dest}`);
    return;
  }
  fs.copyFileSync(src, dest);
  try { fs.chmodSync(dest, mode); } catch (e) { /* best-effort on Windows */ }
  trackPath(dest, 'copy');
  log(`copied: ${dest}`);
}

// Stable identity for a hook handler so `node path` and `/usr/bin/node path`
// (or args-form vs inline command) collapse to one entry. Cave-tools scripts
// key on basename; statusline emit keys on a fixed token; everything else uses
// the full command+args string.
function hookHandlerIdentity(handler) {
  if (!handler || typeof handler !== 'object') return '';
  const cmd = String(handler.command || '');
  const argsJoined = Array.isArray(handler.args) ? handler.args.map(String).join(' ') : '';
  const full = `${cmd} ${argsJoined}`.trim();
  const script = full.match(/cave-tools-[\w.-]+\.(?:js|sh|ps1)/i);
  if (script) return `cave-tools:${script[0].toLowerCase()}`;
  if (/cave-tools(?:\s+|").*status/.test(full) && /emit-statusline/.test(full)) {
    return 'cave-tools:status-emit-statusline';
  }
  if (full.includes('statusline-wrapper.sh')) return 'cave-tools:statusline-wrapper';
  return full;
}

// Ensure a hook handler exists in settings.hooks[event][...].hooks[].
// Match by hookHandlerIdentity so node-path variants of the same script are
// not duplicated on repeated installs (or after older installers used a
// different process.execPath / bare `node`).
function upsertHookHandler(settings, event, matcher, handler) {
  if (!settings.hooks || typeof settings.hooks !== 'object' || Array.isArray(settings.hooks)) {
    settings.hooks = {};
  }
  if (!Array.isArray(settings.hooks[event])) settings.hooks[event] = [];

  const matchKey = matcher || null;
  const handlerKey = hookHandlerIdentity(handler);

  // Prefer updating an existing same-identity handler anywhere under this event
  // (even if matcher grouping differs), then skip insert.
  for (const group of settings.hooks[event]) {
    if (!Array.isArray(group.hooks)) continue;
    for (let i = 0; i < group.hooks.length; i++) {
      if (hookHandlerIdentity(group.hooks[i]) !== handlerKey) continue;
      // Refresh command/timeout to the preferred form from this install.
      group.hooks[i] = { ...group.hooks[i], ...handler };
      return false;
    }
  }

  for (const group of settings.hooks[event]) {
    const groupMatcher = group.matcher || null;
    if (groupMatcher !== matchKey) continue;
    if (!Array.isArray(group.hooks)) group.hooks = [];
    group.hooks.push(handler);
    return true;
  }

  const group = { hooks: [handler] };
  if (matchKey) group.matcher = matchKey;
  settings.hooks[event].push(group);
  return true;
}

// Drop duplicate cave-tools handlers left by older installs (same script,
// different node binary path). Keeps the first occurrence; non-cave-tools
// hooks are untouched.
function dedupeCaveToolsHooks(settings) {
  if (!settings.hooks || typeof settings.hooks !== 'object') return 0;
  let removed = 0;
  for (const event of Object.keys(settings.hooks)) {
    const groups = settings.hooks[event];
    if (!Array.isArray(groups)) continue;
    const seen = new Set();
    for (const group of groups) {
      if (!Array.isArray(group.hooks)) continue;
      const next = [];
      for (const h of group.hooks) {
        const id = hookHandlerIdentity(h);
        if (id.startsWith('cave-tools:')) {
          if (seen.has(id)) {
            removed++;
            continue;
          }
          seen.add(id);
        }
        next.push(h);
      }
      group.hooks = next;
    }
    settings.hooks[event] = groups.filter((g) => Array.isArray(g.hooks) && g.hooks.length > 0);
  }
  return removed;
}

// Drop `status --emit-statusline` handlers from PostToolUse only. Older
// installers registered one to refresh the badge after every cave MCP call;
// the MCP server now does that in-process, so that hook was one process per
// call. Returns the number of handlers removed.
function removePostToolUseStatuslineHook(settings) {
  const groups = settings.hooks?.PostToolUse;
  if (!Array.isArray(groups)) return 0;
  let removed = 0;
  for (const group of groups) {
    if (!Array.isArray(group.hooks)) continue;
    group.hooks = group.hooks.filter((handler) => {
      if (hookHandlerIdentity(handler) !== 'cave-tools:status-emit-statusline') return true;
      removed++;
      return false;
    });
  }
  settings.hooks.PostToolUse = groups.filter(
    (group) => !Array.isArray(group.hooks) || group.hooks.length > 0,
  );
  return removed;
}

// The shipped SKILL.md registers its fallback PreToolUse hook via
// ${CLAUDE_PLUGIN_ROOT}, which only resolves for plugin installs. Point it at
// the hook directory this install populated instead.
function rewriteSkillHookPath(skillPath, hooksDir) {
  if (DRY_RUN || !fs.existsSync(skillPath)) return;
  const original = fs.readFileSync(skillPath, 'utf8');
  const rewritten = original.split('${CLAUDE_PLUGIN_ROOT}/hooks/').join(`${hooksDir}/`);
  if (rewritten === original) return;
  fs.writeFileSync(skillPath, rewritten);
  log(`patched: ${skillPath} skill hook path → ${hooksDir}`);
}

// Built-ins cave-tools replaces. Letters plus `|` only, so Claude Code keeps
// this on the exact-match path rather than evaluating it as a regex.
const REDIRECT_MATCHER = 'Read|Grep|Glob|Edit|Write|WebFetch|WebSearch|Bash';

// User-level Claude install: copy hook scripts into ~/.claude and upsert
// settings.json. Marketplace/plugin installs skip this path — they load
// claude/hooks/hooks.json via claude/.claude-plugin/plugin.json
// (`"hooks": "./hooks/hooks.json"`), whose event map MUST stay wrapped in a
// top-level `hooks` key or the plugin registers nothing. Keep both in sync.
// Claude Code does support an `args` array (exec form), but this path uses a
// single `command` string so every Node hook runs through the `cave-node`
// launcher shim, which resolves a node >= 20 rather than whatever is on PATH.
function installCaveToolsClaudeHooks() {
  const claudeDir = process.env.CLAUDE_CONFIG_DIR || path.join(HOME, '.claude');
  const hooksDir = path.join(claudeDir, 'hooks');
  const skillsDir = path.join(claudeDir, 'skills', 'cave-tools');
  const commandsDir = path.join(claudeDir, 'commands');
  const settingsPath = path.join(claudeDir, 'settings.json');

  ensureDir(hooksDir);
  ensureDir(skillsDir);
  ensureDir(commandsDir);

  // 1. Copy hook scripts + skill + slash command.
  const files = [
    ['hooks/cave-tools-config.js', path.join(hooksDir, 'cave-tools-config.js'), 0o644],
    ['hooks/cave-tools-activate.js', path.join(hooksDir, 'cave-tools-activate.js'), 0o755],
    ['hooks/cave-tools-subagent.js', path.join(hooksDir, 'cave-tools-subagent.js'), 0o755],
    ['hooks/cave-tools-mode-tracker.js', path.join(hooksDir, 'cave-tools-mode-tracker.js'), 0o755],
    ['hooks/cave-tools-recover.js', path.join(hooksDir, 'cave-tools-recover.js'), 0o755],
    ['hooks/cave-tools-statusline.sh', path.join(hooksDir, 'cave-tools-statusline.sh'), 0o755],
    ['hooks/cave-tools-statusline.ps1', path.join(hooksDir, 'cave-tools-statusline.ps1'), 0o644],
    ['hooks/statusline-wrapper.sh', path.join(hooksDir, 'statusline-wrapper.sh'), 0o755],
    ['hooks/cave-tools-redirect.sh', path.join(hooksDir, 'cave-tools-redirect.sh'), 0o755],
    ['hooks/cave-tools-bash-filter.js', path.join(hooksDir, 'cave-tools-bash-filter.js'), 0o755],
    ['hooks/cave-tools-bash-wrap.js', path.join(hooksDir, 'cave-tools-bash-wrap.js'), 0o755],
    ['hooks/cave-tools-rtk.sh', path.join(hooksDir, 'cave-tools-rtk.sh'), 0o755],
    ['skills/cave-tools/SKILL.md', path.join(skillsDir, 'SKILL.md'), 0o644],
    ['commands/cave-tools.md', path.join(commandsDir, 'cave-tools.md'), 0o644],
  ];
  for (const [rel, dest, mode] of files) {
    copyFile(path.join(CLAUDE_BUNDLE_DIR, rel), dest, mode);
  }

  rewriteSkillHookPath(path.join(skillsDir, 'SKILL.md'), hooksDir);

  // 2. Patch settings.json — add lifecycle hooks. Each upsertHookHandler call
  //    is idempotent: re-running the installer won't duplicate entries.
  const settings = readJson(settingsPath);

  const nodeBin = nodeLauncher();
  const activatePath = path.join(hooksDir, 'cave-tools-activate.js');
  const subagentPath = path.join(hooksDir, 'cave-tools-subagent.js');
  const trackerPath = path.join(hooksDir, 'cave-tools-mode-tracker.js');
  const redirectPath = path.join(hooksDir, 'cave-tools-redirect.sh');
  const recoverPath = path.join(hooksDir, 'cave-tools-recover.js');

  upsertHookHandler(settings, 'SessionStart', null, {
    type: 'command',
    command: `"${nodeBin}" "${activatePath}"`,
    timeout: 5,
    statusMessage: 'Loading cave-tools rules...',
  });
  // SessionStart does not fire for subagents; SubagentStart does. Inject the
  // same ruleset into every spawned subagent (built-in + custom).
  upsertHookHandler(settings, 'SubagentStart', null, {
    type: 'command',
    command: `"${nodeBin}" "${subagentPath}"`,
    timeout: 5,
  });
  upsertHookHandler(settings, 'SessionStart', null, {
    type: 'command',
    command: `"${caveToolsBin()}" status --emit-statusline`,
    timeout: 3,
    async: true,
  });
  upsertHookHandler(settings, 'UserPromptSubmit', null, {
    type: 'command',
    command: `"${nodeBin}" "${trackerPath}"`,
    timeout: 5,
  });

  // Replace any pre-existing Read|Grep|Glob redirect group with the new
  // mode-aware path. Match by matcher string AND by command containing
  // 'cave-tools-redirect.sh' so we don't trample unrelated PreToolUse hooks.
  // While we're here, widen the matcher to REDIRECT_MATCHER so the strict tier
  // also intercepts Edit|Write|Bash and every mode intercepts the web tools —
  // the script is mode-aware and exits 0 in lower modes, so widening is safe.
  let widenedExisting = false;
  if (Array.isArray(settings.hooks?.PreToolUse)) {
    for (const group of settings.hooks.PreToolUse) {
      if (!Array.isArray(group.hooks)) continue;
      const hasRedirect = group.hooks.some(
        (h) => typeof h.command === 'string' && h.command.includes('cave-tools-redirect.sh'),
      );
      if (!hasRedirect) continue;
      for (const h of group.hooks) {
        if (typeof h.command === 'string' && h.command.includes('cave-tools-redirect.sh')) {
          h.command = redirectPath;
        }
      }
      if (group.matcher !== REDIRECT_MATCHER) {
        group.matcher = REDIRECT_MATCHER;
        log(`patched: PreToolUse matcher widened → ${REDIRECT_MATCHER}`);
      } else {
        log(`unchanged: PreToolUse redirect already wired`);
      }
      widenedExisting = true;
    }
  }

  // Install the redirect group only if no existing one was widened — prevents
  // duplicate handlers that would double-fire on every Read/Grep/Glob call.
  if (!widenedExisting) {
    upsertHookHandler(settings, 'PreToolUse', REDIRECT_MATCHER, {
      type: 'command',
      command: redirectPath,
      timeout: 3,
    });
  }

  // Native Bash: compress output after it runs (default on), and the opt-in
  // command wrap (no-op unless CAVE_TOOLS_WRAP_BASH=1). Same as hooks.json.
  upsertHookHandler(settings, 'PostToolUse', 'Bash', {
    type: 'command',
    command: `"${nodeBin}" "${path.join(hooksDir, 'cave-tools-bash-filter.js')}"`,
    timeout: 8,
  });
  upsertHookHandler(settings, 'PreToolUse', 'Bash', {
    type: 'command',
    command: `"${nodeBin}" "${path.join(hooksDir, 'cave-tools-bash-wrap.js')}"`,
    timeout: 3,
  });

  // RTK's own hook also rewrites commands run by code-mode scripts. Where the
  // user has it, route it through a shim that leaves those alone.
  for (const group of settings.hooks.PreToolUse) {
    for (const h of Array.isArray(group.hooks) ? group.hooks : []) {
      if (h.command !== 'rtk hook claude') continue;
      h.command = `"${path.join(hooksDir, 'cave-tools-rtk.sh')}"`;
      log('patched: rtk hook claude → cave-tools-rtk.sh (skips code-mode scripts)');
    }
  }

  // Keep a failed or classifier-denied cave-tools call from pushing the model
  // back onto the built-ins: PostToolUseFailure injects the cave-tools retry,
  // PermissionDenied returns retry:true.
  for (const event of ['PostToolUseFailure', 'PermissionDenied']) {
    upsertHookHandler(settings, event, 'mcp__cave-tools__.*', {
      type: 'command',
      command: `"${nodeBin}" "${recoverPath}"`,
      timeout: 5,
    });
  }

  // The MCP server refreshes the statusline badge in-process after each
  // tools/call (debounced, no child process). Remove the legacy PostToolUse
  // matcher that spawned `status --emit-statusline` per call; keep the
  // SessionStart warm-up registered above.
  const removedStatusHook = removePostToolUseStatuslineHook(settings);
  if (removedStatusHook > 0) {
    log(`removed: legacy PostToolUse statusline hook (${removedStatusHook} handler(s)) — refreshed in-process now`);
  }

  const deduped = dedupeCaveToolsHooks(settings);
  if (deduped > 0) {
    log(`deduped: removed ${deduped} duplicate cave-tools hook handler(s) from settings.json`);
  }

  // 3. Statusline — swap caveman-statusline.sh to wrapper if caveman is set;
  //    install wrapper if no statusline; leave alone otherwise.
  const wrapperPath = path.join(hooksDir, 'statusline-wrapper.sh');
  if (!settings.statusLine) {
    settings.statusLine = {
      type: 'command',
      command: `bash "${wrapperPath}"`,
    };
    log(`${DRY_RUN ? 'dry-run: would install' : 'installed'}: statusLine → ${wrapperPath}`);
  } else if (typeof settings.statusLine.command === 'string') {
    const cmd = settings.statusLine.command;
    if (cmd.includes('caveman-statusline.sh') && !cmd.includes('statusline-wrapper.sh')) {
      settings.statusLine.command = `bash "${wrapperPath}"`;
      log(`patched: statusLine swapped caveman script → wrapper`);
    }
  }

  writeJson(settingsPath, settings);
  log(`${DRY_RUN ? 'dry-run: would configure' : 'configured'}: ${settingsPath} hooks + statusLine for cave-tools`);

  // The skill frontmatter registers the same redirect with --from-skill as a
  // fallback for hosts with no settings.json wiring. Claude Code runs a skill's
  // copy of a handler separately from the settings copy, so this marker is what
  // stops it double-firing here.
  const wiredMarker = path.join(claudeDir, '.cave-tools-wired');
  if (DRY_RUN) {
    trackPath(wiredMarker, 'write');
    log(`dry-run: would write ${wiredMarker}`);
  } else {
    fs.writeFileSync(wiredMarker, 'settings\n');
    trackPath(wiredMarker, 'write');
  }
}

try {
  const targets = targetDefinitions();
  const selected = await selectTargets(targets);
  if (selected.length === 0) {
    log('cancelled: no targets selected');
    process.exit(0);
  }
  printSelectedTargets(selected);
  installSelectedTargets(selected);
  await ensureSearchBins();
  printTouchedPaths();
  log(`${DRY_RUN ? 'dry-run done' : 'done'}: cave-tools MCP, hooks, skill, and instruction blocks installed`);
} catch (error) {
  process.stderr.write(`error: ${error.message}\n`);
  process.exit(1);
}
