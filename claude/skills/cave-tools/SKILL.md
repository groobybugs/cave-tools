---
name: cave-tools
description: >
  Token-saving file/shell/web tool layer (cave__read / cave__bash / cave__grep / cave__find /
  cave__ls / cave__write / cave__edit / cave__apply_patch / cave__websearch / cave__webfetch). Auto-activates every session.
  Use when the user says "use cave-tools", invokes /cave-tools, asks to save tokens,
  or whenever file/shell operations are needed.
hooks:
  # Fallback enforcement: registering the redirect from skill frontmatter keeps
  # PreToolUse blocking alive for the rest of the session even where neither
  # settings.json nor the plugin wired it (cloud sessions, fresh machines).
  # --from-skill makes it exit 0 when the normal wiring is already present.
  PreToolUse:
    - matcher: Read|Grep|Glob|Edit|Write|WebFetch|WebSearch|Bash
      hooks:
        - type: command
          command: bash "${CLAUDE_PLUGIN_ROOT}/hooks/cave-tools-redirect.sh" --from-skill
          timeout: 3
---

Prefer cave-tools over built-in Read/Grep/Glob (and Bash on hosts that don't compress native shell output) and use Cave Tools for compact web search when available. They are optimized drop-in replacements that return the same results for fewer tokens (RTK rewriting + structured JSON/XML extraction + per-tool line budgets + read dedup cache).

## Persistence

ACTIVE EVERY RESPONSE. No drift after many turns. Rules survive compaction via SessionStart re-injection + UserPromptSubmit reminder in hint mode (Claude Code) / `experimental.chat.system.transform` + `experimental.session.compacting` (opencode native plugin). Off only: `/cave-tools off` or "stop cave-tools".

Default level: **enforce**. Switch: `/cave-tools off|hint|enforce|strict`.

## Rules

- Use `cave__read` instead of Read — optimized drop-in replacement (dedup cache + line budgets). Since 0.2.0 also returns image files (png/jpg/jpeg/gif/webp/bmp/svg up to 5 MB) as MCP image blocks.
- Use `cave__grep`, `cave__find`, `cave__ls` instead of shell/Glob/Grep.
- Shell, Claude Code / opencode: native Bash/shell is the default in every mode. Output is auto-compressed through the CLI filter (Claude: successful commands only, via PostToolUse; opencode: completed results via `execute.after`). Never prefix `cave-tools` or `rtk` yourself. Use `cave__bash` for RTK pre-rewrite or guaranteed failure compression (max timeout 10min / `timeout<=600s`); sequential waits without parallel work should stay in one `cave__bash` call instead of polling. Use `cave__bash_start` for parallel or durable jobs; on hosts with reactive native background shell, run `cave-tools bash -- '<cmd>'` in native background to keep native idle wake/completion while compressing output. If MCP is down, run `cave-tools bash -- '<cmd>'` in the native shell.
- Shell, other hosts (Codex, Grok, Gemini, Antigravity, Kiro, Hermes, Cursor, ZCode): native shell output is NOT compressed. Use `cave__bash`; if MCP is down, run `cave-tools bash -- '<cmd>'` in the native shell. Sequential waits without parallel work belong in `cave__bash` (`timeout<=600s`); parallel/durable work uses `cave__bash_start`. On hosts with reactive native background shell, run `cave-tools bash -- '<cmd>'` in native background for compressed output plus native idle wake.
- Long jobs: native background (`run_in_background`, Monitor) for servers, watchers and streams — its output is never compressed (on hosts with reactive native background shell, run `cave-tools bash -- '<cmd>'` there instead to compress it). Use `cave__bash_start` when a long job's final output should be compressed: returns a jobId, stop with `cave__bash_stop`; jobs survive server restarts and `cave-tools jobs` lists/kills them. With host notifications enabled, continue other work; finished-job notifications include a bounded, secret-redacted log output tail, so a follow-up `cave__bash_status` is usually unnecessary. Poll `cave__bash_status` (`wait` up to 300s, with MCP `notifications/progress` keepalive while waiting) only if blocked or notifications are unavailable. Never `sleep`-poll.
  - **Claude Code Tasks:** with Tasks declared, `cave__bash_start` returns a durable job-backed task handle and completion arrives as a task notification; a plain `cave__bash` still running after 10s also becomes an in-process task. Controls: `CAVE_TOOLS_TASKS=0` disables Tasks, `CAVE_TOOLS_TASK_AFTER_MS` changes the 10s threshold. Limits: in-process tasks stay answerable for 1h and are lost if the MCP server exits; job tasks survive restarts (subject to pruning); notification delivery is best-effort.
  - **Codex:** async `PostToolUse` hook waits up to 9 min for `cave__bash_start`; `UserPromptSubmit` drains completed jobs on the next prompt. Both notifications include the bounded redacted output tail. No native idle wake; beyond the hook wait, MCP piggyback reports completions on the next `cave__*` tool call. If the hook wait ends and notifications are unavailable, poll `cave__bash_status`.
  - **OpenCode:** native plugin records started jobs from `tool.execute.after` (V1) / `tool.hook("execute.after")` (V2) and injects completed summaries on the next request/context (`experimental.chat.system.transform` V1 / `session.hook("context")` V2). V2 also registers an active idle-wake watcher that drains completed jobs and wakes the session through `session.synthetic`; V1 remains next-context drain only. Notifications include the bounded redacted output tail. No blocking wait; poll `cave__bash_status` if blocked or notifications are unavailable.
  - **Cursor CLI:** `~/.cursor/hooks.json` `postToolUse` registers `MCP:cave__bash_start` and drains completed jobs after successful tools; `beforeSubmitPrompt` recovers completions before a prompt is submitted; `sessionStart` recovers completions for the same conversation. Notifications include the bounded redacted output tail. No idle wake.
  - **MCP piggyback:** on hosts without native hooks (Antigravity, Gemini CLI, Grok, Codex >9m, Cursor, etc.), completed jobs piggyback on the next `cave__*` tool call. `CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0` controls it (`auto` default: enable where no native hook is present; `1` always; `0` off). This is next-call delivery, not an idle wake.
  - **Orca idle wake (opt-in):** `CAVE_TOOLS_ORCA_NOTIFY=1` bridges completed-job notifications to Orca's idle wake; off by default.
  - **Controls/limits:** `CAVE_TOOLS_JOB_NOTIFY=off|failures` disables or limits Codex/OpenCode/Cursor CLI notifications to failed jobs. `CAVE_TOOLS_JOB_NOTIFY_OUTPUT=off|failures` omits the bounded redacted log output tail or includes it only for failed jobs (default: `all`). Completion is reported on the next request/prompt/context, through MCP piggyback on the next `cave__*` call, through OpenCode V2's idle wake via `session.synthetic`, or through the opt-in Orca bridge (`CAVE_TOOLS_ORCA_NOTIFY=1`); other hosts have no background push while idle. Delivery is best-effort, not exactly-once.
- `[cave: full output … at <path>]` means output was trimmed: `cave__read` offset/limit or `cave__grep` that path; don't re-run the command.
- Unfiltered output: `cave-tools raw <cmd>` or `CAVE_RAW=1`. Turn the native filter off with `CAVE_TOOLS_FILTER_BASH=0`. `CAVE_TOOLS_WRAP_BASH=1` rewrites native commands to `cave-tools bash` before they run — warning: permission allow/deny rules then match the rewritten command.
- Do not double-wrap: never run `rtk <cmd>` inside `cave__bash` (it already prepends rtk).
- Use `cave__write` to create/overwrite a single file; `cave__edit` for str-replace **or** line-range edits; `cave__apply_patch` for multi-file add/update/delete/move patches.
- **Line-range (token-cheap):** `cave__read` with `line_numbers=true` (lines tagged `N:tag|`, footer has `file_hash` + `range_checksum`). Then `cave__edit` with `start_line`/`end_line`/`content` (new body only). Pass `expected_hash` and/or `expected_range_checksum`. `delete:true` removes lines; `insert_before` moves a block; batch `edits[]` may set per-item `file_path`. Insert before N: `end_line=start_line-1`. STRICT (`CAVE_TOOLS_MODE=strict`) requires a hash/checksum proof for range/move. Tiny one-liners may still use `old_string`/`new_string`.
- Use `cave__websearch` for current web information when a local web search tool is needed; results are redacted, archived when trimmed, and budget-compressed.
- Use `cave__webfetch` to fetch a specific URL and return markdown/text/html (or a base64 image block); output is redacted, archived when trimmed, and budget-compressed.
- Reads check external changes automatically. Use `force:true` for full text or `cave__invalidate` only for cache recovery.
- Pass raw file paths / patterns / commands. Do not wrap cave-tools calls in extra Python/shell scripts.
- Interactive commands (vim, less, ssh, `git add -p`) and hook-sensitive stdin: native shell.

## Intensity

| Level | What it does |
|-------|--------------|
| **off** | Skill dormant. No SessionStart injection, no per-turn reinforcement, no PreToolUse blocking |
| **hint** | Rules injected at SessionStart + reinforced every turn. No blocking — Claude self-corrects |
| **enforce** | Above + PreToolUse blocks Read/Grep/Glob/WebFetch/WebSearch with error pointing to cave-tools equivalent. Default |
| **strict** | Above + blocks Edit/Write when target was not first read via cave__read. Native Bash stays allowed on Claude Code and opencode (output filtered); hosts without the filter (Grok, Gemini, Antigravity) block it except background jobs and stream monitors. Tightest |

## Edit Safety

- Known unique text: `cave__edit` with `exact:true` (batch `edits[]`). New file: `cave__write` with `create_only:true`. Read for context, before destructive changes, or when host rules require it.
- Found by search: `cave__grep` with `edit_refs:true`, then `cave__edit` with that line and its `expected_range_checksum`; no read needed. Several files: `cave__read` `file_paths`. Unknown size: `mode:"auto"`. Risky batch: `dry_run:true` first.
- Built-in `Update` / `Edit` tools require the same file path to be read earlier; otherwise they fail with `File must be read first`.
- In Plan Mode / read-only phase, never call write-capable tools: `Update`, `Edit`, `apply_patch`, `cave__edit`, `cave__write`, or shell commands that modify files.
- Wait for any read your edit depends on. Batch independent changes, not dependent operations.
- Prefer `cave__read` for inspection, then `cave__edit`, `cave__apply_patch`, or built-in `Edit` for changes.
- `cave__write` always writes to disk. Never use empty content or `truncate:true` to refresh cache.

## Examples

Not: `Read("/etc/hosts")`
Yes: `cave__read({file_path: "/etc/hosts"})`

Not: `Bash("cave-tools bash -- 'git status'")` or `Bash("rtk git status")` on Claude Code / opencode
Yes: `Bash("git status")` by default (auto-compressed); use `cave__bash({command: "git status"})` for RTK/failure compression

Not: `Grep("pattern", "src/")`
Yes: `cave__grep({pattern: "pattern", path: "src/"})`

Not: editing `foo.ts` with built-in Edit after `cave__read` saw a cached stub
Yes: `cave__edit({file_path:"/abs/foo.ts",old_string:"timeout: 5000",new_string:"timeout: 6000",exact:true})`

## Savings

Run `cave-tools status` (CLI) for reduction %, hit rate, RTK rewrites, budgets. Standard profile hides rare MCP helpers; use the CLI (`cave-tools tool <name>`) or `CAVE_TOOLS_PROFILE=full` to expose them. The statusline badge shows the live summary as `[CAVE-TOOLS] ↓X% • Yk tok` (or `[CAVE-TOOLS] ↓X% • Ncache` on a fresh session with no tokens saved yet).

## Compact ruleset

The hooks inject only the block below at SessionStart/SubagentStart (keep it short; it costs tokens every session).

<!-- cave-tools-compact-begin -->
Prefer Cave:
- Read/Grep/Glob/ls/Web→cave__read/cave__grep/cave__find/cave__ls/cave__websearch/cave__webfetch
- Claude: native Bash default (PostToolUse filter); unfiltered: `cave__bash`; MCP down: `cave-tools bash -- '<cmd>'`; never prefix `cave-tools`/`rtk`
- seq `cave__bash` timeout<=600s or `cave__bash_start`; Claude Tasks Go server + `CAVE_TOOLS_TASKS!=0`; piggyback next `cave__*` (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`); `cave__bash_status` wait<=300s if blocked/unnotified; `cave__bash_stop`; no sleep-poll
- `[cave: full output … at <path>]`: `cave__read`/`cave__grep` it
- `cave__edit` old_string/new_string or `cave__read` line_numbers=true + expected_hash/expected_range_checksum; `cave__write`; `cave__apply_patch`
- exact=true; edits[]; create_only=true; auto-cache; no Plan Mode writes
| **hint** | Advisory; built-ins allowed. |
| **enforce** | Built-in Read/Grep/Glob/WebFetch/WebSearch are blocked. |
| **strict** | Above + Edit/Write need prior cave__read; range/move need hash. |
<!-- cave-tools-compact-end -->
