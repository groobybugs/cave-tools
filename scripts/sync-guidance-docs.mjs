#!/usr/bin/env node
// Rewrite only the marked guidance regions in repo docs from guidance-profiles.mjs.
// Usage: node scripts/sync-guidance-docs.mjs [--check]

import { readFileSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { renderGuidanceBody } from './guidance-profiles.mjs';

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const README_BEGIN = '<!-- cave-tools-docs:readme-begin -->';
const README_END = '<!-- cave-tools-docs:readme-end -->';
const AGENTS_BEGIN = '<!-- cave-tools-docs:agents-begin -->';
const AGENTS_END = '<!-- cave-tools-docs:agents-end -->';
const CLAUDE_BEGIN = '<!-- cave-tools-instructions -->';
const CLAUDE_END = '<!-- /cave-tools-instructions -->';

export const DOC_TARGETS = [
  {
    file: 'README.md',
    begin: README_BEGIN,
    end: README_END,
    render: () => ['```md', renderGuidanceBody('repo'), '```'].join('\n'),
  },
  {
    file: 'AGENTS.md',
    begin: AGENTS_BEGIN,
    end: AGENTS_END,
    render: () => renderGuidanceBody('repo'),
  },
  {
    file: 'CLAUDE.md',
    begin: CLAUDE_BEGIN,
    end: CLAUDE_END,
    render: () => renderGuidanceBody('claude'),
  },
];

function escapeRegExp(text) {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

export function replaceRegion(text, target) {
  const pattern = new RegExp(`(${escapeRegExp(target.begin)}\\n)([\\s\\S]*?)(\\n${escapeRegExp(target.end)})`);
  if (!pattern.test(text)) throw new Error(`${target.file}: markers ${target.begin} / ${target.end} not found`);
  return text.replace(pattern, (_all, before, _old, after) => `${before}${target.render()}${after}`);
}

export function checkGuidanceDocs(root = ROOT) {
  const drift = [];
  for (const target of DOC_TARGETS) {
    const path = resolve(root, target.file);
    const current = readFileSync(path, 'utf8');
    const expected = replaceRegion(current, target);
    if (expected !== current) drift.push(target.file);
  }
  return drift;
}

export function syncGuidanceDocs(root = ROOT) {
  const changed = [];
  for (const target of DOC_TARGETS) {
    const path = resolve(root, target.file);
    const current = readFileSync(path, 'utf8');
    const expected = replaceRegion(current, target);
    if (expected !== current) {
      writeFileSync(path, expected, 'utf8');
      changed.push(target.file);
    }
  }
  return changed;
}

const isMain = process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url);
if (isMain) {
  const args = process.argv.slice(2);
  if (args.length > 1 || (args.length === 1 && args[0] !== '--check')) {
    console.error('Usage: node scripts/sync-guidance-docs.mjs [--check]');
    process.exit(2);
  }
  if (args[0] === '--check') {
    const drift = checkGuidanceDocs();
    if (drift.length) {
      console.error(`guidance docs drift: ${drift.join(', ')} (run pnpm run docs:guidance)`);
      process.exit(1);
    }
    console.log('guidance docs in sync');
    process.exit(0);
  }
  const changed = syncGuidanceDocs();
  console.log(changed.length ? `updated: ${changed.join(', ')}` : 'guidance docs already in sync');
}
