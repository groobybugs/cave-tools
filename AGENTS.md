<!-- cave-tools-docs:agents-begin -->
# Cave Tools MCP

Use `cave__read`/`cave__grep`/`cave__find`/`cave__ls`/`cave__websearch`/`cave__webfetch` over built-ins.
Read before edit; `cave__edit` edits, `cave__apply_patch` multi-file (`cave__read` line_numbers=true); `cave__invalidate` after outside edits. CLI: `cave-tools status`.
Never double-wrap rtk in `cave__bash`.
- Shell: native Bash/shell default on Claude Code/opencode (CLI-filtered; never prefix `cave-tools`/`rtk`); elsewhere `cave__bash`; sequential waits use `cave__bash` (`timeout<=600s`) instead of polling; parallel/durable jobs `cave__bash_start`; on hosts with reactive native background shell run `cave-tools bash -- '<cmd>'` in native background (native idle wake + compressed output); native interactive/streaming; MCP down: `cave-tools bash -- '<cmd>'`.
- `cave__bash_start` long runs; notifications: MCP piggyback on next `cave__*` tool call (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`) for hosts without native hooks (Antigravity, Gemini CLI, Grok, Codex >9m, Cursor, etc.), opt-in Orca idle-wake bridge (`CAVE_TOOLS_ORCA_NOTIFY=1`), Claude Code Tasks (Go server with Tasks + `CAVE_TOOLS_TASKS!=0`), Codex PostToolUse <=9m + next prompt, OpenCode next context + V2 idle wake (`session.synthetic`), Cursor CLI postToolUse/sessionStart/beforeSubmitPrompt; bounded redacted output tails; `CAVE_TOOLS_JOB_NOTIFY=off|failures` for Codex/OpenCode/Cursor, `CAVE_TOOLS_JOB_NOTIFY_OUTPUT=off|failures` (default all); `cave-tools jobs` fallback; poll `cave__bash_status` (wait<=300s, MCP `notifications/progress` keepalive) only if blocked/unnotified; stop `cave__bash_stop`; no sleep-poll
<!-- cave-tools-docs:agents-end -->

## Project notes

- OpenCode: native plugin at `src/plugins/opencode/` (installed to `~/.config/opencode/plugins/cave-tools/`) provides per-turn reinforce + built-in redirect. Prefer that over rules-only installs.
- Savings: run `cave-tools status` for reduction % and an rtk-gain-style efficiency meter aggregated across live sessions.
