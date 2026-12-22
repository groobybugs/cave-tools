// Single-source standard-profile guidance for installer instruction blocks.
// Standard exposes 14 visible tools (see src/profile.ts); hidden helpers are CLI-only.

const MARKER_BEGIN = '<!-- cave-tools-begin -->';
const MARKER_END = '<!-- cave-tools-end -->';

const PROFILES = {
  generic: {
    shell: 'unfiltered native; interactive/streaming; built-ins fallback',
    jobs: 'MCP piggyback next `cave__*` (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`), opt-in Orca wake (`CAVE_TOOLS_ORCA_NOTIFY=1`); `cave-tools jobs`',
  },
  codex: {
    shell: 'native output unfiltered',
    jobs: 'PostToolUse <=9m + next prompt, redacted; piggyback next `cave__*` (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`); no idle wake; `cave-tools jobs`',
  },
  claude: {
    shell: 'native Bash default (PostToolUse CLI filter); RTK/failure: `cave__bash`',
    jobs: 'Claude Tasks only Go server Tasks + `CAVE_TOOLS_TASKS!=0`; piggyback next `cave__*` (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`)',
  },
  opencode: {
    shell: 'native shell default filtered; RTK/failure: `cave__bash`',
    jobs: 'plugin next-context (wait 0), V2 idle wake `session.synthetic`, redacted; piggyback next `cave__*` (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`)',
  },
  cursor: {
    shell: 'native output unfiltered',
    jobs: 'postToolUse/sessionStart/beforeSubmitPrompt drain redacted; piggyback next `cave__*` (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`); no idle wake; `cave-tools jobs`',
  },
  repo: {
    shell: 'native Bash/shell default on Claude Code/opencode (CLI-filtered; never prefix `cave-tools`/`rtk`); elsewhere `cave__bash`; sequential waits use `cave__bash` (`timeout<=600s`) instead of polling; parallel/durable jobs `cave__bash_start`; on hosts with reactive native background shell run `cave-tools bash -- \'<cmd>\'` in native background (native idle wake + compressed output); native interactive/streaming; MCP down: `cave-tools bash -- \'<cmd>\'`',
    jobs: 'notifications: MCP piggyback on next `cave__*` tool call (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`) for hosts without native hooks (Antigravity, Gemini CLI, Grok, Codex >9m, Cursor, etc.), opt-in Orca idle-wake bridge (`CAVE_TOOLS_ORCA_NOTIFY=1`), Claude Code Tasks (Go server with Tasks + `CAVE_TOOLS_TASKS!=0`), Codex PostToolUse <=9m + next prompt, OpenCode next context + V2 idle wake (`session.synthetic`), Cursor CLI postToolUse/sessionStart/beforeSubmitPrompt; bounded redacted output tails; `CAVE_TOOLS_JOB_NOTIFY=off|failures` for Codex/OpenCode/Cursor, `CAVE_TOOLS_JOB_NOTIFY_OUTPUT=off|failures` (default all); `cave-tools jobs` fallback',
  },
};

export function renderGuidance(host) {
  if (!Object.hasOwn(PROFILES, host)) throw new Error(`unknown guidance host: ${host}`);
  const profile = PROFILES[host];
  const shellLine = host === 'repo'
    ? profile.shell
    : `${profile.shell}; seq \`cave__bash\` timeout<=600s; parallel \`cave__bash_start\`; native-bg (wake+compressed) \`cave-tools bash -- '<cmd>'\`; MCP down same`;
  const body = [
    '# Cave Tools MCP',
    '',
    'Use `cave__read`/`cave__grep`/`cave__find`/`cave__ls`/`cave__websearch`/`cave__webfetch` over built-ins.',
    'Read before edit; `cave__edit` edits, `cave__apply_patch` multi-file (`cave__read` line_numbers=true); `cave__invalidate` after outside edits. CLI: `cave-tools status`.',
    'Never double-wrap rtk in `cave__bash`.',
    `- Shell: ${shellLine}.`,
    `- \`cave__bash_start\` long runs; ${profile.jobs}; poll \`cave__bash_status\` (wait<=300s, MCP \`notifications/progress\` keepalive) only if blocked/unnotified; stop \`cave__bash_stop\`; no sleep-poll`,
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
  const lines = [
    'Prefer Cave:',
    '- Read/Grep/Glob/ls/Web→cave__read/cave__grep/cave__find/cave__ls/cave__websearch/cave__webfetch',
    '- Claude: native Bash default (PostToolUse filter); unfiltered: `cave__bash`; MCP down: `cave-tools bash -- \'<cmd>\'`; never prefix `cave-tools`/`rtk`',
    '- seq `cave__bash` timeout<=600s or `cave__bash_start`; Claude Tasks Go server + `CAVE_TOOLS_TASKS!=0`; piggyback next `cave__*` (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`); `cave__bash_status` wait<=300s if blocked/unnotified; `cave__bash_stop`; no sleep-poll',
    '- `[cave: full output … at <path>]`: `cave__read`/`cave__grep` it',
    '- `cave__edit` old_string/new_string or `cave__read` line_numbers=true + expected_hash/expected_range_checksum; `cave__write`; `cave__apply_patch`',
    '- `cave__invalidate` after outside edits; read first, no parallel; no Plan Mode writes',
  ];
  if (mode === undefined) return [...lines, ...CLAUDE_COMPACT_ROWS].join('\n');
  if (mode === 'off') return lines.join('\n');
  return [...lines, CLAUDE_COMPACT_ROWS.find((row) => row.startsWith(`| **${mode}** |`))].join('\n');
}
