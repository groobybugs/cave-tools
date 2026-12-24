#!/usr/bin/env node
// Matrix tests for standard-profile guidance blocks and installer wiring.
// Pure local checks; no config, env, or processes touched.

import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { renderClaudeCompact, renderGuidance, renderGuidanceBody } from './guidance-profiles.mjs';

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const HIDDEN_HELPERS = /\bcave__(?:compress|status|configure)\b/;

const VISIBLE = [
  'cave__read', 'cave__grep', 'cave__find', 'cave__ls',
  'cave__write', 'cave__edit', 'cave__apply_patch',
  'cave__websearch', 'cave__webfetch', 'cave__invalidate',
  'cave__bash', 'cave__bash_start', 'cave__bash_stop', 'cave__bash_status',
];

const ROUTING = [
  'Use `cave__read`/`cave__grep`/`cave__find`/`cave__ls`/`cave__websearch`/`cave__webfetch` over built-ins',
  '`cave__edit` exact=true', '`cave__write` create_only=true', '`cave__read` line_numbers=true',
  '`cave__apply_patch` multi-file', 'edits[]',
  'CLI: `cave-tools status`',
  'Never double-wrap rtk in `cave__bash`', '`cave__bash_start` long runs',
  'seq `cave__bash` timeout<=600s', 'parallel `cave__bash_start`',
  "native-bg (wake+compressed) `cave-tools bash -- '<cmd>'`",
  '`cave__bash_status` (wait<=300s, MCP `notifications/progress` keepalive)',
  'only if blocked/unnotified',
  'stop `cave__bash_stop`', 'no sleep-poll',
];

const MATRIX = {
  generic: {
    shell: ['unfiltered native', 'interactive/streaming', 'built-ins fallback'],
    jobs: ['MCP piggyback next `cave__*`', '`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`', '`CAVE_TOOLS_ORCA_NOTIFY=1`', '`cave-tools jobs`'],
  },
  codex: {
    shell: ['native output unfiltered'],
    jobs: ['PostToolUse <=9m + next prompt', 'redacted', 'piggyback next `cave__*`', '`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`', 'no idle wake', '`cave-tools jobs`'],
  },
  claude: {
    shell: ['native Bash default (PostToolUse CLI filter)', 'RTK/failure: `cave__bash`'],
    jobs: ['Claude Tasks only Go server Tasks', '`CAVE_TOOLS_TASKS!=0`', 'piggyback next `cave__*`', '`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`'],
  },
  opencode: {
    shell: ['native shell default filtered', 'RTK/failure: `cave__bash`'],
    jobs: ['plugin next-context (wait 0)', 'V2 idle wake `session.synthetic`', 'redacted', 'piggyback next `cave__*`', '`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`'],
  },
  cursor: {
    shell: ['native output unfiltered'],
    jobs: ['postToolUse/sessionStart/beforeSubmitPrompt drain redacted', 'piggyback next `cave__*`', '`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`', 'no idle wake', '`cave-tools jobs`'],
  },
};

for (const [host, expected] of Object.entries(MATRIX)) {
  const block = renderGuidance(host);
  assert.ok(block.startsWith('<!-- cave-tools-begin -->\n'), `${host}: marker begin`);
  assert.ok(block.endsWith('<!-- cave-tools-end -->\n'), `${host}: marker end + final newline`);
  assert.match(block, /# Cave Tools MCP/, `${host}: heading`);
  const body = block.slice(block.indexOf('\n') + 1, block.lastIndexOf('<!-- cave-tools-end -->')).trim();
  assert.ok(Buffer.byteLength(block) <= 900, `${host}: block <= 900 bytes (${Buffer.byteLength(block)})`);
  assert.ok(Buffer.byteLength(body) <= 900, `${host}: body <= 900 bytes (${Buffer.byteLength(body)})`);
  assert.match(block, /cave-tools status/, `${host}: CLI status`);
  assert.doesNotMatch(block, /cave__compress|cave__configure|cave__status/, `${host}: no hidden helpers`);
  assert.doesNotMatch(block, /CAVE_TOOLS_WRAP_BASH/, `${host}: no confusing wrap suggestion`);
  assert.doesNotMatch(block, /read before edit|invalidate.*after (outside|external) edits/i);
  const used = new Set(block.match(/\bcave__[a-z_]+/g));
  assert.ok(used.size > 0, `${host}: references tools`);
  assert.deepEqual([...used].filter((name) => !VISIBLE.includes(name)), [], `${host}: only visible tools`);
  for (const phrase of ROUTING) assert.ok(block.includes(phrase), `${host}: missing ${phrase}`);
  for (const phrase of [...expected.shell, ...expected.jobs]) {
    assert.ok(block.includes(phrase), `${host}: missing ${phrase}`);
  }
}

for (const host of ['unknown', 'toString', '__proto__', 'constructor']) {
  assert.throws(() => renderGuidance(host), /unknown guidance host/, `rejects ${host}`);
}
const installer = readFileSync(new URL('./install-agent-instructions.mjs', import.meta.url), 'utf8');
for (const host of ['generic', 'codex', 'claude', 'opencode']) {
  assert.match(installer, new RegExp(`renderGuidance\\('${host}'\\)`), `installer wires ${host}`);
}
assert.ok(installer.includes('const CURSOR_CAVE_TOOLS_BLOCK = renderGuidance("cursor");'), 'Cursor block exported for consumer');
assert.match(installer, /upsertFencedBlock\(agentsMd, CODEX_CAVE_TOOLS_BLOCK/, 'Codex AGENTS.md uses codex profile');
assert.match(installer, /upsertFencedBlock\(path\.join\(claudeDir, 'CLAUDE\.md'\), CLAUDE_CAVE_TOOLS_BLOCK\)/, 'Claude CLAUDE.md uses claude profile');
assert.match(installer, /upsertFencedBlock\(path\.join\(claudeDir, 'skills', 'caveman', 'SKILL\.md'\), CAVE_TOOLS_POINTER_BLOCK\)/, 'Claude skill pointer preserved');
assert.match(installer, /upsertFencedBlock\(path\.join\(HOME, '\.agents', 'skills', 'caveman', 'SKILL\.md'\), CAVE_TOOLS_POINTER_BLOCK\)/, 'shared neutral pointer preserved');

const skill = readFileSync(new URL('../claude/skills/cave-tools/SKILL.md', import.meta.url), 'utf8');
const hookSource = readFileSync(new URL('../claude/hooks/cave-tools-config.js', import.meta.url), 'utf8');
const config = createRequire(import.meta.url)('../claude/hooks/cave-tools-config.js');

const compactBegin = '<!-- cave-tools-compact-begin -->';
const compactEnd = '<!-- cave-tools-compact-end -->';
const compactStart = skill.indexOf(compactBegin);
const compactStop = skill.indexOf(compactEnd, compactStart + compactBegin.length);
assert.ok(compactStart !== -1 && compactStop !== -1, 'SKILL.md has compact markers');
assert.equal(
  skill.slice(compactStart + compactBegin.length, compactStop).trim(),
  renderClaudeCompact(),
  'SKILL.md compact block matches renderer',
);
assert.doesNotMatch(skill, /cave__compress|cave__configure|cave__status/, 'skill does not recommend standard hidden helpers');
assert.match(skill, /Shell, Claude Code \/ opencode: native Bash\/shell is the default/, 'skill scopes native default to filtered hosts');
assert.match(skill, /Shell, other hosts .* native shell output is NOT compressed\. Use `cave__bash`/, 'skill routes unfiltered hosts to cave__bash');
assert.doesNotMatch(hookSource, /guidance-profiles|require\((['\"])\.{1,2}\//, 'hook standalone: no repo runtime imports');

for (const mode of ['hint', 'enforce', 'strict', 'off']) {
  const rendered = renderClaudeCompact(mode);
  const extracted = config.extractCompactRuleset(skill, mode);
  assert.ok(extracted, `${mode}: compact block extracted`);
  assert.equal(extracted, rendered, `${mode}: SKILL.md extraction matches renderer`);
  assert.equal(config.fallbackRuleset(mode), rendered, `${mode}: hook fallback matches renderer`);
  assert.equal(config.buildRuleset(mode), rendered, `${mode}: hook buildRuleset matches renderer`);
  assert.ok(Buffer.byteLength(rendered) <= 900, `${mode}: compact <= 900 bytes (${Buffer.byteLength(rendered)})`);
  assert.match(rendered, /never prefix `cave-tools`\/`rtk`/, `${mode}: shell no-prefix rule`);
  assert.match(rendered, /\[cave: full output/, `${mode}: archive pointer rule`);
  assert.match(rendered, /expected_hash\/expected_range_checksum/, `${mode}: hash proof rule`);
  assert.match(rendered, /no Plan Mode writes/, `${mode}: plan-mode protection`);
  assert.match(rendered, /^- Claude:.*unfiltered: `cave__bash`/m, `${mode}: unfiltered hosts use cave__bash`);
  assert.match(rendered, /seq `cave__bash` timeout<=600s or `cave__bash_start`/, `${mode}: sequential vs background routing`);
  assert.match(rendered, /`CAVE_TOOLS_JOB_PIGGYBACK=auto\|1\|0`/, `${mode}: piggyback control`);
  assert.match(rendered, /`cave__bash_status` wait<=300s/, `${mode}: wait<=300s`);
  assert.doesNotMatch(rendered, /cave__compress|cave__configure|cave__status/, `${mode}: no hidden helpers`);
  for (const other of ['hint', 'enforce', 'strict']) {
    if (other === mode) assert.match(rendered, new RegExp(`\\*\\*${other}\\*\\*`), `${mode}: keeps active row`);
    else assert.doesNotMatch(rendered, new RegExp(`\\*\\*${other}\\*\\*`), `${mode}: drops ${other} row`);
  }
  assert.doesNotMatch(rendered, /cave-tools-compact-(begin|end)/, `${mode}: markers stripped`);
}
for (const mode of ['unknown', 'toString', '__proto__', 'constructor']) {
  assert.throws(() => renderClaudeCompact(mode), /unknown compact mode/, `compact rejects ${mode}`);
}

const repoBlock = renderGuidance('repo');
assert.ok(repoBlock.startsWith('<!-- cave-tools-begin -->\n'), 'repo: marker begin');
assert.ok(repoBlock.endsWith('<!-- cave-tools-end -->\n'), 'repo: marker end');
assert.doesNotMatch(repoBlock, HIDDEN_HELPERS, 'repo: no hidden helpers');
for (const phrase of [
  'OpenCode next context + V2 idle wake (`session.synthetic`)',
  'Cursor CLI postToolUse/sessionStart/beforeSubmitPrompt',
  '`CAVE_TOOLS_JOB_NOTIFY_OUTPUT=off|failures` (default all)',
  '`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`',
  '`CAVE_TOOLS_ORCA_NOTIFY=1`',
  '`notifications/progress` keepalive',
  'sequential waits use `cave__bash` (`timeout<=600s`)',
  "in native background (native idle wake + compressed output)",
]) assert.ok(repoBlock.includes(phrase), `repo: missing ${phrase}`);
assert.equal(renderGuidanceBody('claude'), renderGuidance('claude').replace('<!-- cave-tools-begin -->\n', '').replace('<!-- cave-tools-end -->\n', '').trimEnd(), 'guidance body strips outer markers');

function extractRegion(text, begin, end, label) {
  const start = text.indexOf(begin);
  const stop = text.indexOf(end, start + begin.length);
  assert.ok(start !== -1 && stop !== -1, `${label}: markers present`);
  return text.slice(start + begin.length, stop).replace(/^\n/, '').replace(/\n$/, '');
}

const readme = readFileSync(resolve(ROOT, 'README.md'), 'utf8');
const agents = readFileSync(resolve(ROOT, 'AGENTS.md'), 'utf8');
const claude = readFileSync(resolve(ROOT, 'CLAUDE.md'), 'utf8');
const readmeGuidance = extractRegion(readme, '<!-- cave-tools-docs:readme-begin -->', '<!-- cave-tools-docs:readme-end -->', 'README.md');
const agentsGuidance = extractRegion(agents, '<!-- cave-tools-docs:agents-begin -->', '<!-- cave-tools-docs:agents-end -->', 'AGENTS.md');
const claudeBlock = extractRegion(claude, '<!-- cave-tools-instructions -->', '<!-- /cave-tools-instructions -->', 'CLAUDE.md');

const syncCheck = spawnSync(process.execPath, [resolve(ROOT, 'scripts/sync-guidance-docs.mjs'), '--check'], {
  cwd: ROOT,
  encoding: 'utf8',
});
assert.equal(syncCheck.status, 0, `docs generated regions drift (run pnpm run docs:guidance):\n${syncCheck.stderr}${syncCheck.stdout}`);
assert.equal(readmeGuidance, ['```md', renderGuidanceBody('repo'), '```'].join('\n'), 'README.md guidance block matches renderer');
assert.equal(agentsGuidance, renderGuidanceBody('repo'), 'AGENTS.md guidance block matches renderer');
assert.equal(claudeBlock, renderGuidanceBody('claude'), 'CLAUDE.md cave-tools block matches renderer');

assert.doesNotMatch(readmeGuidance, HIDDEN_HELPERS, 'README.md agent-guidance block: no hidden helpers');
assert.doesNotMatch(agents, HIDDEN_HELPERS, 'AGENTS.md: no hidden helpers');
assert.doesNotMatch(claudeBlock, HIDDEN_HELPERS, 'CLAUDE.md cave-tools block: no hidden helpers');
for (const file of ['rules/cave-tools-kiro.md', 'rules/cave-tools-hermes.md']) {
  const text = readFileSync(resolve(ROOT, file), 'utf8');
  assert.doesNotMatch(text, HIDDEN_HELPERS, `${file}: no hidden helpers`);
  assert.match(text, /cave-tools tool <name>/, `${file}: CLI fallback line`);
}
console.log('guidance profile matrix and docs drift tests passed');
