# Cave Tools — token-optimized MCP

Cave Tools provides optimized drop-in replacements for shell + file ops (RTK
rewriting, structured JSON/XML extraction, per-tool line budgets). They return the
same results for fewer tokens. Prefer file/web/edit replacements over built-ins;
use the shell routing below.

## Tools
- `cave__read` instead of Read — optimized drop-in replacement (dedup cache + line budgets).
- `cave__grep`, `cave__find`, `cave__ls` instead of shell/Glob/Grep.
- Native Bash/shell is the default on Claude Code and opencode: output is auto-compressed through the CLI filter. Never prefix `cave-tools`/`rtk` yourself. Use `cave__bash` for RTK pre-rewrite or guaranteed failure compression; on hosts without the filter use it for every command (max timeout 10min).
- Native background shells/Monitor for servers and watchers (output not compressed). `cave__bash_start` when a long job's final output matters (builds, test suites, installs): runs detached, returns a jobId, output goes to a log file. With notifications enabled (Claude Code Tasks, Codex 9 min hook + next prompt, opencode next request/context, Cursor CLI postToolUse/sessionStart), continue other work; poll `cave__bash_status` (`wait` up to 60s, returns the moment the job exits) only if blocked or notifications are unavailable. Stop with `cave__bash_stop`. Jobs survive server restarts; `cave-tools jobs` lists/kills them from a terminal. A job whose shell fails to start reports exit 127 (never 0); a job found dead without a result is `lost` and keeps any exit code already recorded.
- `[cave: full output … at <path>]` lines point at the archived full output: `cave__read` offset/limit or `cave__grep` it instead of re-running. `cave-tools raw <cmd>` / `CAVE_RAW=1` for unfiltered output; `CAVE_TOOLS_FILTER_BASH=0` disables the native filter; `CAVE_TOOLS_WRAP_BASH=1` opts into command rewriting (changes which permission/deny rules match).
- `cave__write` to create/overwrite a single file; `cave__edit` for str-replace **or** line-range (`start_line`/`end_line`/`content` after numbered read; optional `expected_hash`/`expected_range_checksum`; `delete`/`insert_before` move; multi-file `edits[]`).
- `cave__apply_patch` for multi-file add/update/delete/move patches.
- `cave__websearch` to search the web (Exa/Parallel) for current information.
- `cave__webfetch` to fetch a specific URL and return markdown/text/html (or an image block).
- `cave__compress` to optimize large pasted or tool-produced text down to fewer tokens.
- `cave__status` to inspect savings, cache hit rate, reduction % + budgets.
- `cave__configure` to set per-tool budgets, reset the dedup cache, or reset statistics.
- After editing a file outside Cave Tools, call `cave__invalidate` with the changed path(s) to refresh the read dedup cache.

## Rules
- Do not double-wrap: never run `rtk <cmd>` inside `cave__bash` (it already prepends rtk).
- Pass raw file paths / patterns / commands — do not wrap tools in extra scripts.
- Never `sleep`-poll long tasks: continue other work when notifications are enabled; use `cave__bash_start` + `cave__bash_status { wait: 60 }` only if blocked or notifications are unavailable.
- Interactive commands, stream monitors, and hook-sensitive stdin: native shell.
- OpenCode: native plugin at `src/plugins/opencode/` (installed to `~/.config/opencode/plugins/cave-tools/`) provides per-turn reinforce + built-in redirect. Prefer that over rules-only installs.
- Cursor CLI: `~/.cursor/hooks.json` `postToolUse` registers `MCP:cave__bash_start` and drains completed jobs after successful tools; `sessionStart` recovers completions for the same conversation. No idle wake.
- Job notifications: `CAVE_TOOLS_JOB_NOTIFY=off` disables Codex/OpenCode/Cursor CLI notifications; `CAVE_TOOLS_JOB_NOTIFY_MODE=failures` notifies only failed jobs.

## Edit Safety
- In Plan Mode / read-only phase, never call write-capable tools: `Update`, `Edit`, `apply_patch`, `cave__edit`, `cave__write`, or shell commands that modify files.
- Before any file edit outside Plan Mode, read the exact target path first.
- Built-in `Update` / `Edit` requires the same file path to be read earlier in the session; otherwise it fails with `File must be read first`.
- Do not batch read and edit calls in parallel. Read must complete before edit.
- Prefer `cave__read` for inspection, then `cave__edit` or `cave__apply_patch` for edits.
- `cave__write` always writes to disk (`content`, or `truncate: true` for an empty file). For cache-only invalidation after external edits, use `cave__invalidate`.

## Savings
Run `cave-tools status` (CLI) or `cave__status` (MCP) for reduction % and an
rtk-gain-style efficiency meter aggregated across live sessions.
