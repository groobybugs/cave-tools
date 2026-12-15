import { createHash } from 'node:crypto';

const DIGEST_PREFIX = '<!-- cave-tools-digest: sha256:';
const DIGEST_SUFFIX = ' -->\n';
const DIGEST_LINE = /^<!-- cave-tools-digest: sha256:[0-9a-f]{64} -->\n/gm;

export const CURSOR_RULES_MARKER = '<!-- cave-tools-managed: cursor-rules -->';
export const CURSOR_DISCIPLINE_MARKER = '<!-- cave-tools-managed: cursor-discipline -->';
export const CURSOR_DISCIPLINE_LEGACY_FRONTMATTER = '---\ndescription: Cave discipline rules — cave-tools MCP, RTK, codebase-memory-mcp, MCP init, subagent propagation.\nglobs: *\nalwaysApply: true\n---\n\n';

function sha256(text) {
  return createHash('sha256').update(text).digest('hex');
}

export function buildManagedCursorRule(frontmatter, marker, block) {
  const base = `${frontmatter}${marker}\n${block}`;
  return `${frontmatter}${marker}\n${DIGEST_PREFIX}${sha256(base)}${DIGEST_SUFFIX}${block}`;
}

export function isOwnedUnmodifiedCursorRule(content, marker) {
  if (!content.includes(`${marker}\n`)) return false;
  const lines = content.match(DIGEST_LINE) || [];
  if (lines.length !== 1) return false;
  const base = content.replace(lines[0], '');
  const digest = lines[0].slice(DIGEST_PREFIX.length, -DIGEST_SUFFIX.length);
  return sha256(base) === digest;
}

export function isLegacyCursorDisciplineRule(content, beginMarker, endMarker, shippedBody) {
  const expected = `${CURSOR_DISCIPLINE_LEGACY_FRONTMATTER}${beginMarker}\n${shippedBody}${endMarker}\n`;
  // Also recognize the exact pre-profile rules file, never a user-edited copy.
  return content === expected || sha256(content) === 'aebf1ee87e45b1d52e4576a0b7ee41a18bc2dfc332c0d5a6a7f68e524656bdf1';
}
