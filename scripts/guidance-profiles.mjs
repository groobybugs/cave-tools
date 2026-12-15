// Single-source standard-profile guidance for installer instruction blocks.
// Standard exposes 14 visible tools (see src/profile.ts); hidden helpers are CLI-only.

const MARKER_BEGIN = '<!-- cave-tools-begin -->';
const MARKER_END = '<!-- cave-tools-end -->';

const PROFILES = {
  generic: {
    shell: 'this host does not compress native shell output; `cave__bash`; MCP down: `cave-tools bash -- \'<cmd>\'`; native interactive/streaming; built-ins fallback',
    jobs: 'no host notifications; `cave-tools jobs` fallback if MCP down',
  },
  codex: {
    shell: '`cave__bash` (native output unfiltered); MCP down: `cave-tools bash -- \'<cmd>\'`',
    jobs: 'PostToolUse <=9m, UserPromptSubmit recovers next prompt, no idle wake; `cave-tools jobs` fallback; `CAVE_TOOLS_JOB_NOTIFY=off|failures`',
  },
  claude: {
    shell: 'native Bash default (PostToolUse CLI filter); `cave__bash` for RTK/guaranteed failure compression; MCP down: `cave-tools bash -- \'<cmd>\'`',
    jobs: 'Claude Tasks only Go server with Tasks + `CAVE_TOOLS_TASKS!=0`; no idle wake',
  },
  opencode: {
    shell: 'native shell is the default (filtered); `cave__bash` for RTK/guaranteed failure compression; MCP down: `cave-tools bash -- \'<cmd>\'`',
    jobs: 'plugin injects summaries next context (wait 0); `CAVE_TOOLS_JOB_NOTIFY=off|failures`',
  },
  cursor: {
    shell: '`cave__bash` (native output unfiltered); MCP down: `cave-tools bash -- \'<cmd>\'`',
    jobs: 'postToolUse/sessionStart notify MCP:cave__bash_start next turn/context, no idle wake; `cave-tools jobs` fallback',
  },
  repo: {
    shell: 'native Bash/shell is the default on Claude Code and opencode (auto-compressed through the CLI filter; never prefix `cave-tools`/`rtk`); elsewhere use `cave__bash`; native interactive/streaming; MCP down: `cave-tools bash -- \'<cmd>\'`',
    jobs: 'notifications: Claude Code Tasks (Go server with Tasks + `CAVE_TOOLS_TASKS!=0`), Codex PostToolUse <=9m + next prompt, opencode next context (wait 0), Cursor CLI postToolUse/sessionStart, no idle wake; `CAVE_TOOLS_JOB_NOTIFY=off|failures` for Codex/OpenCode/Cursor; `cave-tools jobs` fallback',
  },
};

export function renderGuidance(host) {
  if (!Object.hasOwn(PROFILES, host)) throw new Error(`unknown guidance host: ${host}`);
  const profile = PROFILES[host];
  const body = [
    '# Cave Tools MCP',
    '',
    'Prefer `cave__read` over built-in read; `cave__grep`/`cave__find`/`cave__ls` over shell search/list.',
    'Read before edit; `cave__edit` edits (range after `cave__read` line_numbers=true), `cave__apply_patch` multi-file; `cave__invalidate` after outside edits.',
    'Web: `cave__websearch`/`cave__webfetch`. CLI: `cave-tools status`; standard visible tools only; never assume unlisted helpers.',
    'Never double-wrap rtk in `cave__bash`.',
    `- Shell: ${profile.shell}.`,
    `- Jobs: explicitly start long runs via \`cave__bash_start\`; ${profile.jobs}; continue until blocked; poll \`cave__bash_status\` (wait<=60s) if blocked/unnotified; stop \`cave__bash_stop\`; no sleep-poll.`,
  ].join('\n');
  return `${MARKER_BEGIN}\n${body}\n${MARKER_END}\n`;
}

// Body between the installer markers, for docs blocks with their own wrappers.
export function renderGuidanceBody(host) {
  const block = renderGuidance(host);
  return block.slice(MARKER_BEGIN.length + 1, block.length - MARKER_END.length - 2);
}

const CLAUDE_COMPACT_MODES = ['off', 'hint', 'enforce', 'strict'];
const CLAUDE_COMPACT_ROWS = [
  '| **hint** | Advisory; built-ins allowed. |',
  '| **enforce** | Built-in Read/Grep/Glob/WebFetch/WebSearch are blocked. |',
  '| **strict** | Above + Edit/Write need prior cave__read; range/move need hash. |',
];

// Compact ruleset for Claude hooks/SKILL.md. No mode returns all rows (for
// SKILL.md); passing a mode filters to that row for hook injection.
export function renderClaudeCompact(mode) {
  if (mode !== undefined && !CLAUDE_COMPACT_MODES.includes(mode)) {
    throw new Error(`unknown compact mode: ${mode}`);
  }
  const profile = PROFILES.claude;
  const lines = [
    'Prefer Cave:',
    '- Read/Grep/Glob/ls/Web→`cave__read`/`cave__grep`/`cave__find`/`cave__ls`/`cave__websearch`/`cave__webfetch`',
    `- Claude: ${profile.shell}; unfiltered: \`cave__bash\`; never prefix \`cave-tools\`/\`rtk\``,
    `- \`cave__bash_start\`; ${profile.jobs}; \`cave__bash_status\` wait<=60s if blocked/unnotified; \`cave__bash_stop\`; no sleep-poll`,
    '- `[cave: full output … at <path>]`: `cave__read`/`cave__grep` it',
    '- `cave__edit` old_string/new_string or `cave__read` line_numbers=true + expected_hash/expected_range_checksum; `cave__write`; `cave__apply_patch`',
    '- `cave__invalidate` after outside edits; read first, no parallel; no Plan Mode writes',
  ];
  if (mode === undefined) return [...lines, ...CLAUDE_COMPACT_ROWS].join('\n');
  if (mode === 'off') return lines.join('\n');
  return [...lines, CLAUDE_COMPACT_ROWS.find((row) => row.startsWith(`| **${mode}** |`))].join('\n');
}