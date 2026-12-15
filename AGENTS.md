<!-- cave-tools-docs:agents-begin -->
# Cave Tools MCP

Prefer `cave__read` over built-in read; `cave__grep`/`cave__find`/`cave__ls` over shell search/list.
Read before edit; `cave__edit` edits (range after `cave__read` line_numbers=true), `cave__apply_patch` multi-file; `cave__invalidate` after outside edits.
Web: `cave__websearch`/`cave__webfetch`. CLI: `cave-tools status`; standard visible tools only; never assume unlisted helpers.
Never double-wrap rtk in `cave__bash`.
- Shell: native Bash/shell is the default on Claude Code and opencode (auto-compressed through the CLI filter; never prefix `cave-tools`/`rtk`); elsewhere use `cave__bash`; native interactive/streaming; MCP down: `cave-tools bash -- '<cmd>'`.
- Jobs: explicitly start long runs via `cave__bash_start`; notifications: Claude Code Tasks (Go server with Tasks + `CAVE_TOOLS_TASKS!=0`), Codex PostToolUse <=9m + next prompt, opencode next context (wait 0), Cursor CLI postToolUse/sessionStart, no idle wake; `CAVE_TOOLS_JOB_NOTIFY=off|failures` for Codex/OpenCode/Cursor; `cave-tools jobs` fallback; continue until blocked; poll `cave__bash_status` (wait<=60s) if blocked/unnotified; stop `cave__bash_stop`; no sleep-poll.
<!-- cave-tools-docs:agents-end -->

## Project notes

- OpenCode: native plugin at `src/plugins/opencode/` (installed to `~/.config/opencode/plugins/cave-tools/`) provides per-turn reinforce + built-in redirect. Prefer that over rules-only installs.
- Savings: run `cave-tools status` for reduction % and an rtk-gain-style efficiency meter aggregated across live sessions.
