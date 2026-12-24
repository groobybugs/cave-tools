#!/usr/bin/env node

import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import readline from 'node:readline/promises';
import { fileURLToPath } from 'node:url';
import {
  CURSOR_DISCIPLINE_MARKER,
  CURSOR_RULES_MARKER,
  isLegacyCursorDisciplineRule,
  isOwnedUnmodifiedCursorRule,
} from './cursor-rule.mjs';

const HOME = os.homedir();

const MARKER_BEGIN = '<!-- cave-tools-begin -->';
const MARKER_END = '<!-- cave-tools-end -->';
const DISCIPLINE_MARKER_BEGIN = '<!-- cave-discipline-begin -->';
const DISCIPLINE_MARKER_END = '<!-- cave-discipline-end -->';
const RTK_CODEMODE_GUARD = 'e?.codemode === true /* cave-tools */ ? undefined : ';
const DRY_RUN = process.argv.includes('--dry-run');
const VERBOSE = process.argv.includes('--verbose');
const WITH_EXTRA_RULES = process.argv.includes('--with-extra-rules');
const touchedPaths = new Map();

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

function backupOnce(filePath) {
  if (DRY_RUN) return;
  if (!fs.existsSync(filePath)) return;
  const bakPath = `${filePath}.bak`;
  if (!fs.existsSync(bakPath)) fs.copyFileSync(filePath, bakPath);
}

function readJson(filePath) {
  if (!fs.existsSync(filePath)) return null;
  try {
    return JSON.parse(fs.readFileSync(filePath, 'utf8'));
  } catch (error) {
    throw new Error(`${filePath} is not valid JSON: ${error.message}`);
  }
}

function readJsonForRemoval(filePath) {
  try {
    return readJson(filePath);
  } catch (error) {
    log(`skip (invalid JSON): ${filePath}`);
    return null;
  }
}

function writeJson(filePath, value) {
  backupOnce(filePath);
  if (DRY_RUN) {
    trackPath(filePath, 'write');
    log(`dry-run: would write ${filePath}`);
    return;
  }
  fs.writeFileSync(filePath, `${JSON.stringify(value, null, 2)}\n`, { mode: 0o644 });
  trackPath(filePath, 'write');
}

function removeFencedBlock(content) {
  return removeFencedBlockGeneric(content, MARKER_BEGIN, MARKER_END);
}

function removeFencedBlockGeneric(content, beginMarker, endMarker) {
  let next = content;
  while (true) {
    const begin = next.indexOf(beginMarker);
    const end = next.indexOf(endMarker);
    if (begin === -1 || end === -1 || end <= begin) return next;
    next = next.slice(0, begin).trimEnd() + '\n\n' + next.slice(end + endMarker.length).trimStart();
  }
}

// Strip only the discipline block (--with-extra-rules). Leaves the cave-tools
// block intact unless the caller is doing a full remove.
function removeDisciplineBlock(filePath) {
  if (!fs.existsSync(filePath)) {
    log(`skip (missing): ${filePath}`);
    return;
  }
  const current = fs.readFileSync(filePath, 'utf8');
  const next = removeFencedBlockGeneric(current, DISCIPLINE_MARKER_BEGIN, DISCIPLINE_MARKER_END).trimEnd() + '\n';
  if (next === current) {
    log(`unchanged: ${filePath}`);
    return;
  }
  backupOnce(filePath);
  if (DRY_RUN) {
    trackPath(filePath, 'update');
    log(`dry-run: would strip discipline block from ${filePath}`);
    return;
  }
  fs.writeFileSync(filePath, next, { mode: 0o644 });
  trackPath(filePath, 'update');
  log(`updated: ${filePath} stripped discipline block`);
}

function removeBlock(filePath) {
  if (!fs.existsSync(filePath)) {
    log(`skip (missing): ${filePath}`);
    return;
  }
  const current = fs.readFileSync(filePath, 'utf8');
  const next = removeFencedBlock(current).trimEnd() + '\n';
  if (next === current) {
    log(`unchanged: ${filePath}`);
    return;
  }
  backupOnce(filePath);
  if (DRY_RUN) {
    trackPath(filePath, 'update');
    log(`dry-run: would update ${filePath} removing cave-tools block`);
    return;
  }
  fs.writeFileSync(filePath, next, { mode: 0o644 });
  trackPath(filePath, 'update');
  log(`updated: ${filePath} removed cave-tools block`);
}

function removeMcpServersTarget(label, configPath) {
  const config = readJsonForRemoval(configPath);
  if (!config) {
    log(`skip (missing): ${label} → ${configPath}`);
    return;
  }
  if (!config.mcpServers || typeof config.mcpServers !== 'object' || Array.isArray(config.mcpServers)) {
    log(`unchanged: ${label} has no mcpServers`);
    return;
  }
  if (!Object.prototype.hasOwnProperty.call(config.mcpServers, 'cave-tools')) {
    log(`unchanged: ${label} has no cave-tools server`);
    return;
  }
  delete config.mcpServers['cave-tools'];
  writeJson(configPath, config);
  log(`${DRY_RUN ? 'dry-run: would update' : 'updated'}: ${configPath} removed mcpServers.cave-tools (${label})`);
}

function removeTomlSection(content, header) {
  const lines = content.split('\n');
  const start = lines.findIndex((line) => line.trim() === `[${header}]`);
  if (start === -1) return content;

  let end = lines.length;
  for (let i = start + 1; i < lines.length; i += 1) {
    const trimmed = lines[i].trim();
    if (trimmed.startsWith('[') && trimmed.endsWith(']')) {
      end = i;
      break;
    }
  }

  lines.splice(start, end - start);
  return lines.join('\n').replace(/\n{3,}/g, '\n\n');
}

function removeGrokTomlMcp() {
  const configPath = path.join(grokConfigDir(), 'config.toml');
  if (!fs.existsSync(configPath)) {
    log(`skip (missing): Grok Build CLI → ${configPath}`);
    return;
  }
  const current = fs.readFileSync(configPath, 'utf8');
  const next = removeTomlSection(current, 'mcp_servers.cave-tools');
  if (next === current) {
    log(`unchanged: ${configPath} has no [mcp_servers.cave-tools]`);
    return;
  }
  backupOnce(configPath);
  if (DRY_RUN) {
    trackPath(configPath, 'update');
    log(`dry-run: would remove [mcp_servers.cave-tools] from ${configPath}`);
    return;
  }
  fs.writeFileSync(configPath, next.endsWith('\n') || next === '' ? next : `${next}\n`, { mode: 0o644 });
  trackPath(configPath, 'update');
  log(`updated: ${configPath} removed [mcp_servers.cave-tools]`);
}

const OPENCODE_PLUGIN_REL = './plugins/cave-tools';

// Antigravity: drop our named PreToolUse group from the shared hooks.json and
// the script it points at, leaving other groups (e.g. orca-status) intact.
function removeAntigravityRedirectHook() {
  const configDir = path.join(HOME, '.gemini', 'config');
  const hooksPath = path.join(configDir, 'hooks.json');
  const hooks = readJsonForRemoval(hooksPath);
  if (hooks && Object.prototype.hasOwnProperty.call(hooks, 'cave-tools')) {
    delete hooks['cave-tools'];
    writeJson(hooksPath, hooks);
    log(`${DRY_RUN ? 'dry-run: would update' : 'updated'}: ${hooksPath} removed cave-tools PreToolUse redirect`);
  }
  removeFileIfExists(path.join(configDir, 'hooks', 'cave-tools-redirect.sh'));
}

function removeAntigravityCliPermissions() {
  const settingsPath = path.join(HOME, '.gemini', 'antigravity-cli', 'settings.json');
  const settings = readJsonForRemoval(settingsPath);
  const allow = settings?.permissions?.allow;
  if (!Array.isArray(allow)) return;
  const next = allow.filter((rule) => !String(rule).startsWith('mcp(cave-tools/'));
  if (next.length === allow.length) return;
  settings.permissions.allow = next;
  writeJson(settingsPath, settings);
  log(`${DRY_RUN ? 'dry-run: would update' : 'updated'}: ${settingsPath} removed cave-tools permissions`);
}

function removeOpencodeMcp() {
  const configDir = opencodeConfigDir();
  const configPath = path.join(configDir, 'opencode.json');
  const config = readJsonForRemoval(configPath);
  if (!config) {
    log(`skip (missing): OpenCode → ${configPath}`);
  } else {
    let changed = false;
    if (config.mcp && typeof config.mcp === 'object' && !Array.isArray(config.mcp)
        && Object.prototype.hasOwnProperty.call(config.mcp, 'cave-tools')) {
      delete config.mcp['cave-tools'];
      changed = true;
    }
    // OpenCode 2 native shape: mcp.servers.cave-tools
    const servers = config.mcp && config.mcp.servers;
    if (servers && typeof servers === 'object' && !Array.isArray(servers)
        && Object.prototype.hasOwnProperty.call(servers, 'cave-tools')) {
      delete servers['cave-tools'];
      changed = true;
    }
    const stripList = (key) => {
      if (!Array.isArray(config[key])) return;
      const next = config[key].filter((entry) => {
        const value = typeof entry === 'string'
          ? entry
          : (entry && typeof entry === 'object' ? (entry.package || '') : '');
        if (!value) return true;
        return value !== OPENCODE_PLUGIN_REL
          && !value.endsWith('/plugins/cave-tools/plugin.js')
          && !value.includes('plugins/cave-tools');
      });
      if (next.length !== config[key].length) {
        config[key] = next;
        changed = true;
      }
    };
    stripList('plugin');
    stripList('plugins');
    if (changed) {
      writeJson(configPath, config);
      log(`${DRY_RUN ? 'dry-run: would update' : 'updated'}: ${configPath} removed mcp.cave-tools + plugin`);
    } else {
      log('unchanged: OpenCode has no cave-tools mcp/plugin entries');
    }
  }

  // Undo the Code Mode guard the installer added to RTK's own plugin.
  const rtkPlugin = path.join(configDir, 'plugins', 'rtk.ts');
  const rtkSource = fs.existsSync(rtkPlugin) ? fs.readFileSync(rtkPlugin, 'utf8') : '';
  if (rtkSource.includes(RTK_CODEMODE_GUARD)) {
    if (!DRY_RUN) fs.writeFileSync(rtkPlugin, rtkSource.replace(RTK_CODEMODE_GUARD, ''));
    trackPath(rtkPlugin, 'write');
    log(`${DRY_RUN ? 'dry-run: would update' : 'updated'}: ${rtkPlugin} removed Code Mode guard`);
  }

  removeBlock(path.join(configDir, 'AGENTS.md'));
  removeDirIfExists(path.join(configDir, 'plugins', 'cave-tools'));
  removeDirIfExists(path.join(HOME, '.config', 'orca', 'opencode-hooks', 'shared', 'plugins', 'cave-tools'));
  removeDirIfExists(path.join(configDir, 'skills', 'cave-tools'));
  removeFileIfExists(path.join(configDir, 'command', 'cave-tools.md'));
  removeFileIfExists(path.join(configDir, 'commands', 'cave-tools.md'));
  removeFileIfExists(path.join(configDir, '.cave-tools-active'));

  // Strip cave-tools fence from agent defs we may have injected.
  for (const dir of [
    path.join(configDir, 'agent'),
    path.join(configDir, 'agents'),
  ]) {
    let entries;
    try { entries = fs.readdirSync(dir); } catch (_) { continue; }
    for (const entry of entries) {
      if (!entry.endsWith('.md')) continue;
      removeBlock(path.join(dir, entry));
    }
  }
}

function claudeConfigDir() {
  const dir = process.env.CLAUDE_CONFIG_DIR;
  if (dir && dir.trim()) return dir.trim();
  return path.join(HOME, '.claude');
}

function claudeMcpJsonPath() {
  const dir = process.env.CLAUDE_CONFIG_DIR;
  if (dir && dir.trim()) return path.join(dir.trim(), '.claude.json');
  return path.join(HOME, '.claude.json');
}

function opencodeConfigDir() {
  // opencode uses ~/.config/opencode on every platform (not %APPDATA%).
  if (process.env.XDG_CONFIG_HOME) return path.join(process.env.XDG_CONFIG_HOME, 'opencode');
  return path.join(HOME, '.config', 'opencode');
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

function removeZcodeMcp() {
  removeMcpServersTarget('ZCode generic .agents import source', genericAgentsMcpPath());
  removeBlock(path.join(zcodeConfigDir(), 'AGENTS.md'));
  removeZcodeGeneratedSkill();
}

function removeFileIfExists(filePath) {
  if (!fs.existsSync(filePath)) {
    log(`skip (missing): ${filePath}`);
    return;
  }
  if (DRY_RUN) {
    trackPath(filePath, 'remove');
    log(`dry-run: would remove ${filePath}`);
    return;
  }
  fs.unlinkSync(filePath);
  trackPath(filePath, 'remove');
  log(`removed: ${filePath}`);
}

function removeLauncherShims() {
  const marker = '# cave-tools launcher shim';
  for (const name of ['cave-tools', 'cave-node']) {
    const target = path.join(HOME, '.local', 'bin', name);
    if (fs.existsSync(target) && !fs.readFileSync(target, 'utf8').includes(marker)) {
      log(`kept: ${target} (not written by cave-tools)`);
      continue;
    }
    removeFileIfExists(target);
  }
}

function removeGrokGeneratedSkill() {
  const skillPath = path.join(grokConfigDir(), 'skills', 'cave-tools', 'SKILL.md');
  if (!fs.existsSync(skillPath)) {
    log(`skip (missing): ${skillPath}`);
    return;
  }
  const current = fs.readFileSync(skillPath, 'utf8');
  if (!current.includes('cave__read') || !current.includes('cave__bash') || !current.includes('cave__apply_patch')) {
    log(`unchanged: ${skillPath}`);
    return;
  }
  backupOnce(skillPath);
  removeFileIfExists(skillPath);
}

function removeGrok() {
  const grokDir = grokConfigDir();
  removeGrokTomlMcp();
  removeBlock(path.join(grokDir, 'AGENTS.md'));
  removeGrokGeneratedSkill();
  for (const filePath of [
    path.join(grokDir, 'hooks', 'cave-tools.json'),
    path.join(grokDir, 'hooks', 'cave-tools-config.js'),
    path.join(grokDir, 'hooks', 'cave-tools-activate.js'),
    path.join(grokDir, 'hooks', 'cave-tools-redirect.sh'),
  ]) {
    removeFileIfExists(filePath);
  }
}

function removeZcodeGeneratedSkill() {
  const skillPath = path.join(zcodeConfigDir(), 'skills', 'cave-tools', 'SKILL.md');
  if (!fs.existsSync(skillPath)) {
    log(`skip (missing): ${skillPath}`);
    return;
  }
  const current = fs.readFileSync(skillPath, 'utf8');
  if (!current.includes(MARKER_BEGIN) || !current.includes(MARKER_END)) {
    log(`unchanged: ${skillPath}`);
    return;
  }
  backupOnce(skillPath);
  if (DRY_RUN) {
    trackPath(skillPath, 'remove');
    log(`dry-run: would remove ${skillPath}`);
    return;
  }
  fs.unlinkSync(skillPath);
  trackPath(skillPath, 'remove');
  log(`removed: ${skillPath}`);
}

function targetDefinitions() {
  return [
    { key: 'claude', label: 'Claude Code', configPath: claudeMcpJsonPath(), detectPath: claudeConfigDir(), special: 'claude' },
    { key: 'codex', label: 'Codex CLI', configPath: path.join(HOME, '.codex', 'config.toml'), detectPath: path.join(HOME, '.codex'), special: 'codex' },
    { key: 'gemini', label: 'Gemini CLI', configPath: path.join(HOME, '.gemini', 'settings.json'), detectPath: path.join(HOME, '.gemini'), shape: 'mcpServers' },
    { key: 'antigravity', label: 'Antigravity IDE', configPath: path.join(HOME, '.gemini', 'antigravity', 'mcp_config.json'), detectPath: path.join(HOME, '.gemini', 'antigravity'), shape: 'mcpServers', cacheDir: path.join(HOME, '.gemini', 'antigravity', 'mcp', 'cave-tools') },
    { key: 'antigravity-cli', label: 'Antigravity CLI', configPath: path.join(HOME, '.gemini', 'antigravity-cli', 'mcp_config.json'), detectPath: path.join(HOME, '.gemini', 'antigravity-cli'), shape: 'mcpServers', cacheDir: path.join(HOME, '.gemini', 'antigravity-cli', 'mcp', 'cave-tools') },
    { key: 'antigravity-ide', label: 'Antigravity IDE (alt)', configPath: path.join(HOME, '.gemini', 'antigravity-ide', 'mcp_config.json'), detectPath: path.join(HOME, '.gemini', 'antigravity-ide'), shape: 'mcpServers', cacheDir: path.join(HOME, '.gemini', 'antigravity-ide', 'mcp', 'cave-tools') },
    { key: 'antigravity-shared', label: 'Antigravity shared', configPath: path.join(HOME, '.gemini', 'config', 'mcp_config.json'), detectPath: path.join(HOME, '.gemini', 'config'), shape: 'mcpServers' },
    { key: 'antigravity-backup', label: 'Antigravity backup', configPath: path.join(HOME, '.gemini', 'antigravity-backup', 'mcp_config.json'), detectPath: path.join(HOME, '.gemini', 'antigravity-backup'), shape: 'mcpServers' },
    { key: 'kiro', label: 'Kiro CLI', configPath: path.join(HOME, '.kiro', 'settings', 'mcp.json'), detectPath: path.join(HOME, '.kiro'), shape: 'mcpServers' },
    { key: 'cursor', label: 'Cursor', configPath: path.join(HOME, '.cursor', 'mcp.json'), detectPath: path.join(HOME, '.cursor'), shape: 'mcpServers' },
    { key: 'opencode', label: 'OpenCode', configPath: path.join(opencodeConfigDir(), 'opencode.json'), detectPath: opencodeConfigDir(), special: 'opencode' },
    { key: 'grok', label: 'Grok Build CLI', configPath: path.join(grokConfigDir(), 'config.toml'), detectPath: grokConfigDir(), special: 'grok' },
    { key: 'zcode', label: 'ZCode', configPath: path.join(zcodeConfigDir(), 'AGENTS.md'), detectPath: zcodeConfigDir(), special: 'zcode' },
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
      log('Usage: pnpm run remove:agents -- [--all|--agent <name>|--with-extra-rules|--list|--dry-run|--verbose]');
      log('Targets: ' + targets.map((target) => target.key).join(', '));
      log('Flags:');
      log('  --with-extra-rules  Also strip the cave-discipline block (default: leave it in place).');
      process.exit(0);
    }
    if (arg === '--dry-run') continue;
    if (arg === '--verbose') continue;
    if (arg === '--with-extra-rules') continue;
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
  const answer = (await rl.question('Remove targets (all, comma numbers/names, cancel) [all]: ')).trim() || 'all';
  rl.close();
  if (answer === 'cancel' || answer === 'none') return [];
  const keys = parseRequestedKeys(answer, detected);
  return targets.filter((target) => keys.includes(target.key));
}

function removeClaudeHooks() {
  const settingsPath = path.join(claudeConfigDir(), 'settings.json');
  const settings = readJsonForRemoval(settingsPath);
  if (!settings) {
    log(`skip (missing): Claude settings → ${settingsPath}`);
    return;
  }

  let changed = false;
  if (settings.mcpServers && typeof settings.mcpServers === 'object' && !Array.isArray(settings.mcpServers)) {
    if (Object.prototype.hasOwnProperty.call(settings.mcpServers, 'cave-tools')) {
      delete settings.mcpServers['cave-tools'];
      changed = true;
    }
  }

  if (settings.hooks && typeof settings.hooks === 'object' && !Array.isArray(settings.hooks)) {
    for (const [event, groups] of Object.entries(settings.hooks)) {
      if (!Array.isArray(groups)) continue;
      const nextGroups = groups
        .map((group) => {
          if (!group || typeof group !== 'object' || !Array.isArray(group.hooks)) return group;
          // The shim replaced the user's own RTK hook: put it back.
          for (const hook of group.hooks) {
            if (!String(hook?.command).includes('cave-tools-rtk.sh')) continue;
            hook.command = 'rtk hook claude';
            changed = true;
          }
          const nextHooks = group.hooks.filter((hook) => {
            const command = typeof hook?.command === 'string' ? hook.command : '';
            return !command.includes('cave-tools') && !command.includes('statusline-wrapper.sh');
          });
          if (nextHooks.length === group.hooks.length) return group;
          changed = true;
          return { ...group, hooks: nextHooks };
        })
        .filter((group) => !group || typeof group !== 'object' || !Array.isArray(group.hooks) || group.hooks.length > 0);
      if (nextGroups.length !== groups.length) changed = true;
      settings.hooks[event] = nextGroups;
    }
  }

  if (settings.statusLine?.command && String(settings.statusLine.command).includes('statusline-wrapper.sh')) {
    delete settings.statusLine;
    changed = true;
  }

  if (!changed) {
    log(`unchanged: ${settingsPath}`);
    return;
  }
  writeJson(settingsPath, settings);
  log(`${DRY_RUN ? 'dry-run: would update' : 'updated'}: ${settingsPath} removed cave-tools MCP/hooks/statusLine`);
}

function removeKnownFiles() {
  const claudeDir = claudeConfigDir();
  for (const filePath of [
    path.join(claudeDir, 'hooks', 'cave-tools-config.js'),
    path.join(claudeDir, 'hooks', 'cave-tools-activate.js'),
    path.join(claudeDir, 'hooks', 'cave-tools-mode-tracker.js'),
    path.join(claudeDir, 'hooks', 'cave-tools-subagent.js'),
    path.join(claudeDir, 'hooks', 'cave-tools-recover.js'),
    path.join(claudeDir, 'hooks', 'cave-tools-bash-filter.js'),
    path.join(claudeDir, 'hooks', 'cave-tools-bash-wrap.js'),
    path.join(claudeDir, 'hooks', 'cave-tools-rtk.sh'),
    path.join(claudeDir, 'hooks', 'cave-tools-statusline.sh'),
    path.join(claudeDir, 'hooks', 'cave-tools-statusline.ps1'),
    path.join(claudeDir, 'hooks', 'statusline-wrapper.sh'),
    path.join(claudeDir, 'hooks', 'cave-tools-redirect.sh'),
    path.join(claudeDir, 'commands', 'cave-tools.md'),
    path.join(claudeDir, 'skills', 'cave-tools', 'SKILL.md'),
    path.join(claudeDir, '.cave-tools-active'),
    // Marker telling the skill-frontmatter redirect that settings.json already
    // wires the same handler — must go, or a leftover install stays inert.
    path.join(claudeDir, '.cave-tools-wired'),
  ]) {
    if (!fs.existsSync(filePath)) continue;
    if (DRY_RUN) {
      trackPath(filePath, 'remove');
      log(`dry-run: would remove ${filePath}`);
      continue;
    }
    fs.unlinkSync(filePath);
    trackPath(filePath, 'remove');
    log(`removed: ${filePath}`);
  }
}

function removeKiroManagedFile(filePath, requiredMarker) {
  if (!fs.existsSync(filePath)) {
    log(`skip (missing): ${filePath}`);
    return;
  }
  const current = fs.readFileSync(filePath, 'utf8');
  if (requiredMarker && !current.includes(requiredMarker)) {
    log(`unchanged: ${filePath}`);
    return;
  }
  if (DRY_RUN) {
    trackPath(filePath, 'remove');
    log(`dry-run: would remove ${filePath}`);
    return;
  }
  fs.unlinkSync(filePath);
  trackPath(filePath, 'remove');
  log(`removed: ${filePath}`);
}

function removeKiroGeneratedRule() {
  const steering = path.join(HOME, '.kiro', 'steering');
  removeKiroManagedFile(path.join(steering, 'cave-tools.md'), MARKER_BEGIN);
  // Compression + edit-safety maps are full managed files from cave-tools install.
  removeKiroManagedFile(path.join(steering, '07-compression-tools.md'), 'Cave Tools MCP');
  removeKiroManagedFile(path.join(steering, '08-edit-safety.md'), 'cave__invalidate');
}

function removeDirIfExists(dirPath) {
  if (!fs.existsSync(dirPath)) return;
  if (DRY_RUN) {
    trackPath(dirPath, 'remove-dir');
    log(`dry-run: would remove ${dirPath}`);
    return;
  }
  fs.rmSync(dirPath, { recursive: true, force: true });
  trackPath(dirPath, 'remove-dir');
  log(`removed: ${dirPath}`);
}

function removeAntigravityOauthToken(target) {
  const tokenPath = path.join(target.detectPath, 'mcp_oauth_tokens.json');
  const tokens = readJsonForRemoval(tokenPath);
  if (!tokens || typeof tokens !== 'object' || Array.isArray(tokens)) return;
  if (!Object.prototype.hasOwnProperty.call(tokens, 'cave-tools')) return;
  delete tokens['cave-tools'];
  writeJson(tokenPath, tokens);
  log(`${DRY_RUN ? 'dry-run: would update' : 'updated'}: ${tokenPath} removed cave-tools OAuth token`);
}

// Codex CLI removal: strip [mcp_servers.cave-tools] TOML section, remove the
// AGENTS.md fenced block, delete hooks.json (only if it contains our marker),
// and flip [features] hooks = true → false ONLY if no other SessionStart hook
// remains (avoid clobbering caveman's hook enablement).
function removeCodex() {
  const codexDir = path.join(HOME, '.codex');
  const configPath = path.join(codexDir, 'config.toml');
  const agentsMd = path.join(codexDir, 'AGENTS.md');
  const hooksPath = path.join(codexDir, 'hooks.json');
  const CODEX_HOOK_MARKER = 'CAVE-TOOLS ACTIVE';
  const CODEX_JOB_HOOK_REF = 'codex-job-notify.mjs';
  const isOwnCodexHook = (handler) => typeof handler?.command === 'string'
    && (handler.command.includes(CODEX_HOOK_MARKER) || handler.command.includes(CODEX_JOB_HOOK_REF));
  const stripOwnCodexHooks = (parsed) => {
    for (const root of [parsed.hooks, parsed]) {
      if (!root || typeof root !== 'object' || Array.isArray(root)) continue;
      for (const event of Object.keys(root)) {
        if (!Array.isArray(root[event])) continue;
        let changed = false;
        const nextGroups = root[event]
          .map((group) => {
            if (!group || !Array.isArray(group.hooks)) return group;
            const nextHooks = group.hooks.filter((handler) => !isOwnCodexHook(handler));
            if (nextHooks.length === group.hooks.length) return group;
            changed = true;
            return { ...group, hooks: nextHooks };
          })
          .filter((group) => !group || !Array.isArray(group.hooks) || group.hooks.length > 0);
        if (!changed) continue;
        if (nextGroups.length === 0) delete root[event];
        else root[event] = nextGroups;
      }
    }
    if (parsed.hooks && typeof parsed.hooks === 'object' && !Array.isArray(parsed.hooks)
      && Object.keys(parsed.hooks).length === 0) {
      delete parsed.hooks;
    }
    return parsed;
  };
  const hasRemainingCodexHooks = (parsed) => [parsed.hooks, parsed].some((root) =>
    root && typeof root === 'object' && !Array.isArray(root)
    && Object.values(root).some((entries) => Array.isArray(entries)
      && entries.some((group) => group && Array.isArray(group.hooks) && group.hooks.length > 0)));

  // 1. Strip [mcp_servers.cave-tools] and its [mcp_servers.cave-tools.tools.*]
  //    approval sub-tables from config.toml. Line-based: a character-class
  //    regex stops at the `[` inside `args = ["mcp"]` and leaves it behind.
  if (fs.existsSync(configPath)) {
    const cfg = fs.readFileSync(configPath, 'utf8');
    const ownHeader = /^\s*\[\s*mcp_servers\.cave-tools(\.[^\]]+)?\s*\]\s*$/;
    const anyHeader = /^\s*\[[^\]]+\]\s*$/;
    let skipping = false;
    const kept = cfg.split('\n').filter((line) => {
      if (anyHeader.test(line)) skipping = ownHeader.test(line);
      return !skipping;
    });
    if (kept.length !== cfg.split('\n').length) {
      const nextCfg = kept.join('\n').replace(/\n{3,}/g, '\n\n').trimEnd() + '\n';
      backupOnce(configPath);
      if (DRY_RUN) {
        trackPath(configPath, 'update');
        log(`dry-run: would strip [mcp_servers.cave-tools] from ${configPath}`);
      } else {
        fs.writeFileSync(configPath, nextCfg, { mode: 0o644 });
        trackPath(configPath, 'update');
        log(`updated: ${configPath} stripped [mcp_servers.cave-tools]`);
      }
    } else {
      log(`unchanged: ${configPath} no [mcp_servers.cave-tools] section`);
    }

    // Flip hooks = true → false only if no hooks remain after removing ours.
    if (fs.existsSync(hooksPath)) {
      const hooks = fs.readFileSync(hooksPath, 'utf8');
      let hooksRemain = true;
      try {
        hooksRemain = hasRemainingCodexHooks(stripOwnCodexHooks(JSON.parse(hooks)));
      } catch (_) {
        // Leave hooks enabled when the file cannot be inspected safely.
      }
      // Re-read: step 1 may have rewritten the file, and flipping the stale
      // copy would restore the stripped cave-tools sections.
      const currentCfg = DRY_RUN ? cfg : fs.readFileSync(configPath, 'utf8');
      const hooksTrueRe = /^([ \t]*)hooks[ \t]*=[ \t]*true[ \t]*$/m;
      const shouldFlip = hooksTrueRe.test(currentCfg) && !hooksRemain;
      if (shouldFlip) {
        const nextCfg = currentCfg.replace(hooksTrueRe, '$1hooks = false');
        backupOnce(configPath);
        if (!DRY_RUN) {
          fs.writeFileSync(configPath, nextCfg, { mode: 0o644 });
          trackPath(configPath, 'update');
          log(`updated: ${configPath} [features] hooks = false (no other hooks remain)`);
        } else {
          trackPath(configPath, 'update');
          log(`dry-run: would flip hooks = true → false in ${configPath}`);
        }
      }
    }
  }

  // 2. Remove AGENTS.md fenced block.
  removeBlock(agentsMd);

  // 3. Remove our hook entry from hooks.json (merge-safe), or delete file if
  //    only ours remains.
  if (fs.existsSync(hooksPath)) {
    const hooks = fs.readFileSync(hooksPath, 'utf8');
    if (hooks.includes(CODEX_HOOK_MARKER) || hooks.includes(CODEX_JOB_HOOK_REF)) {
      try {
        const parsed = JSON.parse(hooks);
        // Codex nests events under a "hooks" wrapper: { hooks: { SessionStart: [...] } }.
        // Strip only our handlers (SessionStart marker + job notify hooks) from
        // every event, keeping unrelated events, groups, and root fields intact.
        // Also clean up stray root-level events from older buggy installs.
        stripOwnCodexHooks(parsed);
        // If no events remain and there are no other root fields, delete the file.
        const hooksEmpty = !parsed.hooks || Object.keys(parsed.hooks).length === 0;
        const rootKeys = Object.keys(parsed).filter((k) => k !== 'hooks');
        if (hooksEmpty && rootKeys.length === 0) {
          // Only our hook was there — delete the file.
          if (DRY_RUN) {
            trackPath(hooksPath, 'remove');
            log(`dry-run: would delete ${hooksPath} (only cave-tools hook present)`);
          } else {
            fs.unlinkSync(hooksPath);
            trackPath(hooksPath, 'remove');
            log(`removed: ${hooksPath} (only cave-tools hook present)`);
          }
        } else {
          const merged = JSON.stringify(parsed, null, 2) + '\n';
          backupOnce(hooksPath);
          if (DRY_RUN) {
            trackPath(hooksPath, 'update');
            log(`dry-run: would strip cave-tools hook from ${hooksPath}`);
          } else {
            fs.writeFileSync(hooksPath, merged, { mode: 0o644 });
            trackPath(hooksPath, 'update');
            log(`updated: ${hooksPath} stripped cave-tools hook`);
          }
        }
      } catch (_) {
        log(`skip (unparseable): ${hooksPath} — remove manually`);
      }
    } else {
      log(`unchanged: ${hooksPath} no cave-tools hook`);
    }
  }
}

function removeCursorHooks() {
  const cursorDir = path.join(HOME, '.cursor');
  const hooksPath = path.join(cursorDir, 'hooks.json');
  const CURSOR_JOB_HOOK_REF = 'cursor-job-notify.mjs';
  if (!fs.existsSync(hooksPath)) {
    log(`skip (missing): ${hooksPath}`);
    return;
  }
  const existing = fs.readFileSync(hooksPath, 'utf8');
  if (!existing.includes(CURSOR_JOB_HOOK_REF)) {
    log(`unchanged: ${hooksPath} no cave-tools Cursor job hook`);
    return;
  }
  let parsed;
  try {
    parsed = JSON.parse(existing);
  } catch (_) {
    log(`skip (unparseable): ${hooksPath} — leaving existing file unchanged`);
    return;
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    log(`skip (invalid structure): ${hooksPath} — leaving existing file unchanged`);
    return;
  }
  if (parsed.hooks !== undefined && (!parsed.hooks || typeof parsed.hooks !== 'object' || Array.isArray(parsed.hooks))) {
    log(`skip (invalid hooks structure): ${hooksPath} — leaving existing file unchanged`);
    return;
  }
  const isOwn = (handler) => typeof handler?.command === 'string'
    && handler.command.includes(CURSOR_JOB_HOOK_REF);
  let removed = 0;
  for (const root of [parsed.hooks, parsed]) {
    if (!root || typeof root !== 'object' || Array.isArray(root)) continue;
    for (const event of Object.keys(root)) {
      if (!Array.isArray(root[event])) continue;
      let changed = false;
      const nextEntries = [];
      for (const entry of root[event]) {
        if (entry && typeof entry === 'object' && Array.isArray(entry.hooks)) {
          const hooks = entry.hooks.filter((handler) => {
            if (!isOwn(handler)) return true;
            removed += 1;
            return false;
          });
          if (hooks.length === entry.hooks.length) nextEntries.push(entry);
          else {
            changed = true;
            if (hooks.length > 0) nextEntries.push({ ...entry, hooks });
          }
        } else if (isOwn(entry)) {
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
  if (removed === 0) {
    log(`unchanged: ${hooksPath} no cave-tools Cursor job hook`);
    return;
  }
  if (parsed.hooks && Object.keys(parsed.hooks).length === 0) delete parsed.hooks;
  const rootKeys = Object.keys(parsed).filter((key) => key !== 'version');
  if (!parsed.hooks && rootKeys.length === 0) {
    if (DRY_RUN) {
      trackPath(hooksPath, 'remove');
      log(`dry-run: would remove ${hooksPath}`);
    } else {
      backupOnce(hooksPath);
      fs.unlinkSync(hooksPath);
      trackPath(hooksPath, 'remove');
      log(`removed: ${hooksPath}`);
    }
    return;
  }
  const next = JSON.stringify(parsed, null, 2) + '\n';
  if (next === existing) {
    log(`unchanged: ${hooksPath} no cave-tools Cursor job hook`);
    return;
  }
  backupOnce(hooksPath);
  if (DRY_RUN) {
    trackPath(hooksPath, 'update');
    log(`dry-run: would remove cave-tools Cursor job hook from ${hooksPath}`);
    return;
  }
  fs.writeFileSync(hooksPath, next, { mode: 0o644 });
  trackPath(hooksPath, 'update');
  log(`updated: ${hooksPath} removed cave-tools Cursor job hook`);
}

function removeCursorRules() {
  const cursorDir = path.join(HOME, '.cursor');
  const cursorRulesDir = path.join(cursorDir, 'rules');
  const lstat = (filePath) => {
    try { return fs.lstatSync(filePath); } catch { return null; }
  };
  const cursorDirStat = lstat(cursorDir);
  if (cursorDirStat && !cursorDirStat.isDirectory()) {
    log(`kept: ${cursorDir} (symlink or non-directory)`);
    return;
  }
  const rulesDirStat = lstat(cursorRulesDir);
  if (rulesDirStat && !rulesDirStat.isDirectory()) {
    log(`kept: ${cursorRulesDir} (symlink or non-directory)`);
    return;
  }
  const removeRule = (filePath, marker, acceptLegacy) => {
    const stat = lstat(filePath);
    if (!stat) {
      log(`skip (missing): ${filePath}`);
      return;
    }
    if (!stat.isFile()) {
      log(`kept: ${filePath} (not a regular file)`);
      return;
    }
    const current = fs.readFileSync(filePath, 'utf8');
    if (!isOwnedUnmodifiedCursorRule(current, marker) && !(acceptLegacy && acceptLegacy(current))) {
      log(`kept: ${filePath} (not an unmodified cave-tools rule)`);
      return;
    }
    backupOnce(filePath);
    if (DRY_RUN) {
      trackPath(filePath, 'remove');
      log(`dry-run: would remove ${filePath}`);
      return;
    }
    fs.unlinkSync(filePath);
    trackPath(filePath, 'remove');
    log(`removed: ${filePath}`);
  };

  removeRule(path.join(cursorRulesDir, 'cave-tools.mdc'), CURSOR_RULES_MARKER);
  if (WITH_EXTRA_RULES) {
    const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
    const shippedBody = fs.readFileSync(path.join(repoRoot, 'rules', 'cave-discipline.md'), 'utf8').trimEnd() + '\n';
    removeRule(
      path.join(cursorRulesDir, 'cave-discipline.mdc'),
      CURSOR_DISCIPLINE_MARKER,
      (current) => isLegacyCursorDisciplineRule(current, DISCIPLINE_MARKER_BEGIN, DISCIPLINE_MARKER_END, shippedBody),
    );
  }
}

function removeSelectedTargets(targets) {
  const keys = new Set(targets.map((target) => target.key));

  if (keys.has('claude')) {
    removeMcpServersTarget('Claude Code', claudeMcpJsonPath());
    removeClaudeHooks();
    removeBlock(path.join(claudeConfigDir(), 'CLAUDE.md'));
    removeBlock(path.join(claudeConfigDir(), 'skills', 'caveman', 'SKILL.md'));
    removeBlock(path.join(HOME, '.agents', 'skills', 'caveman', 'SKILL.md'));
    removeKnownFiles();
    if (WITH_EXTRA_RULES) removeDisciplineBlock(path.join(claudeConfigDir(), 'CLAUDE.md'));
  }

  if (keys.has('codex')) {
    if (WITH_EXTRA_RULES) removeDisciplineBlock(path.join(HOME, '.codex', 'AGENTS.md'));
    removeCodex();
  }
  if (keys.has('opencode')) {
    removeOpencodeMcp();
    if (WITH_EXTRA_RULES) removeDisciplineBlock(path.join(opencodeConfigDir(), 'AGENTS.md'));
  }
  if (keys.has('grok')) {
    removeGrok();
    if (WITH_EXTRA_RULES) removeDisciplineBlock(path.join(grokConfigDir(), 'AGENTS.md'));
  }
  if (keys.has('zcode')) {
    removeZcodeMcp();
    if (WITH_EXTRA_RULES) removeDisciplineBlock(path.join(zcodeConfigDir(), 'AGENTS.md'));
  }

  for (const target of targets) {
    if (target.shape === 'mcpServers') removeMcpServersTarget(target.label, target.configPath);
    if (target.key.startsWith('antigravity')) {
      if (target.cacheDir) removeDirIfExists(target.cacheDir);
      removeAntigravityOauthToken(target);
    }
  }

  if ([...keys].some((key) => key === 'gemini' || key.startsWith('antigravity'))) {
    removeBlock(path.join(HOME, '.gemini', 'GEMINI.md'));
    removeBlock(path.join(HOME, '.gemini', 'AGENTS.md'));
    removeAntigravityRedirectHook();
    removeAntigravityCliPermissions();
    if (WITH_EXTRA_RULES) {
      removeDisciplineBlock(path.join(HOME, '.gemini', 'AGENTS.md'));
      removeDisciplineBlock(path.join(HOME, '.gemini', 'antigravity-cli', 'AGENTS.md'));
      removeDisciplineBlock(path.join(HOME, '.gemini', 'antigravity-ide', 'agents', 'cave-discipline.md'));
    }
  }
  if (keys.has('kiro')) {
    removeKiroGeneratedRule();
    if (WITH_EXTRA_RULES) removeDisciplineBlock(path.join(HOME, '.kiro', 'steering', 'cave-discipline.md'));
  }
  if (keys.has('cursor')) {
    removeCursorHooks();
    removeCursorRules();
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
  removeSelectedTargets(selected);
  // The launcher shims are shared by every agent — only drop them once nothing
  // is left that could spawn them.
  if (selected.length === targets.length) removeLauncherShims();
  printTouchedPaths();
  log(`${DRY_RUN ? 'dry-run done' : 'done'}: cave-tools MCP, hooks, skill, and instruction blocks removed`);
} catch (error) {
  process.stderr.write(`error: ${error.message}\n`);
  process.exit(1);
}
