# MCP extensions plan: Tasks and Skills over MCP

Status (updated 2026-12-14): Tasks shipped in the Go server, including job-backed tasks for `cave__bash_start` and host job notifications for Codex, OpenCode and Cursor CLI. Skills over MCP deferred. Written 2026-11-24.

## Outcome (updated 2026-12-14)

- Tasks: implemented in `go/internal/server/tasks.go` and `go/internal/server/job_tasks.go`, on by default, `CAVE_TOOLS_TASKS=0` disables. Advertised only in `server/discover`; the legacy `initialize` reply is unchanged (TS parity tests pass). A Tasks-declared `cave__bash` call still running after 10 s (`CAVE_TOOLS_TASK_AFTER_MS`) becomes an in-process task. A Tasks-declared `cave__bash_start` returns a durable job-backed task handle immediately with an HMAC-signed capability `taskId` derived from `jobId` and owning session; the result and handle keep `jobId` for manual `cave__bash_status` recovery. `tasks/get` derives status from the job row and returns the bounded compressed status view on completion. `tasks/cancel` kills the process group for in-process tasks through `runtime.WithKillOnCancel` and stops the durable job for job-backed tasks. Lookups and cancellation are session-scoped.
- Verified 2026-11-26 against real Claude Code 2.1.332 (stream-json, `CLAUDE_AUTO_BACKGROUND_TASKS=1`): `server/discover`, `tools/call` declaring Tasks, task handle, 4 `tasks/get` polls, completed result delivered as a task notification.
- Job notifications: when enabled, agents continue other work and finished `cave__bash_start` jobs are reported on the next request/context; poll `cave__bash_status` (`wait` up to 60s) only if blocked or notifications are unavailable; never `sleep`-poll. Codex adds an async `PostToolUse` hook for `cave__bash_start` (waits up to 9 min within a 600 s hook timeout) plus a `UserPromptSubmit` recovery hook draining completions on the next prompt. OpenCode's native plugin records started jobs from `tool.execute.after` (V1) / `tool.hook("execute.after")` (V2) and injects completed summaries on the next request/context via `experimental.chat.system.transform` (V1) / `session.hook("context")` (V2), with no blocking wait. Cursor CLI uses `~/.cursor/hooks.json` `postToolUse` to register `MCP:cave__bash_start` and drain completed jobs after successful tools, plus `sessionStart` recovery for the same conversation, with no idle wake. Pending records live under `<data dir>/job-notify/` (hashed names, `0600`, stale entries cleaned).
- Decisions taken: Go only (TS is the v1 reference); 10 s threshold for in-process `cave__bash` tasks; durable job-backed tasks for `cave__bash_start`; SessionStart hook unchanged.
- Skills over MCP deferred. On Claude Code the skill already ships with the plugin, and the SessionStart hook injects only the compact ruleset, so serving it over MCP would only add a duplicate `cave-tools:cave-tools` skill. The plugin skill's `hooks:` frontmatter is also Claude Code-only. Revisit when opencode or Codex support the Skills extension, where it would replace the installer's copy.
- Controls/limits: `CAVE_TOOLS_JOB_NOTIFY=off` disables Codex/OpenCode/Cursor CLI job notifications; `CAVE_TOOLS_JOB_NOTIFY_MODE=failures` limits them to failed jobs. There is no idle wake or background push while no request is running, and delivery is best-effort (not exactly-once). In-process `cave__bash` tasks stay answerable for 1 h and are lost if the MCP server exits; job-backed task/job rows survive restarts subject to pruning. With `CAVE_TOOLS_DAEMON=1` cancelling an in-process task does not reach the daemon's process.

## Background

On 2026-11-24 Anthropic announced in Claude and Claude Code:

- Skills over MCP (public beta). A server ships skills alongside its tools.
- Tasks (`io.modelcontextprotocol/tasks`), generally available. A long tool call returns a task handle and the client polls for the result.
- Elicitation, generally available. Not needed by cave-tools.
- File Uploads, coming soon. Not needed by cave-tools.

Claude Code needs v2.1.331 or later. Local install is 2.1.332.

Source: https://claude.com/resources/articles/skills-over-mcp-tasks-and-more
Claude Code docs: https://code.claude.com/docs/en/mcp (sections "MCP tasks for server authors" and "Use skills from MCP servers").

## Client support (checked 2026-11-24)

| Client | Tasks | Skills over MCP | Elicitation |
|---|---|---|---|
| Claude Code 2.1.332 | Yes | Yes (beta) | Yes |
| opencode | Unknown (canimcp lists it Unknown) | Not found (loads skills from local files) | Yes |
| Codex CLI | No (built-in Rust client does not accept task results) | Not found (loads skills from `~/.agents/skills`, `.agents/skills`) | Yes, via `approval_policy.granular.mcp_elicitations` |

Both extensions are opt-in per request. A server returns a task handle only to a client that declares the Tasks extension in that request; any other client gets a normal result. A client that does not support Skills never asks for them. Adding both is therefore safe for opencode and Codex, and Tasks starts working for them automatically once they support it.

Skills needs one manual step per host when that host adds support: stop the installer copying the local `SKILL.md` for that host, otherwise the rules load twice.

## SDK support (checked 2026-11-24)

| | Go `go-sdk v1.8.0` (deployed) | TS `@modelcontextprotocol/sdk 1.29.0` |
|---|---|---|
| 2026-07-28 protocol | Yes, including the per-request `extensions` capability map | No. Stops at 2025-11-25. Latest v1 (1.32.2) is the same |
| Skills extension | No | No. Only in v2 (`@modelcontextprotocol/server` 2.4.0, experimental) |
| Tasks extension | No. Roadmap lists only the older core Tasks proposal (SEP-1686, issue #626). `v1.9.0-pre.1` has neither | No. `@modelcontextprotocol/ext-tasks` 0.2.3 is client-side only, with no 2026-07-28 server helper |

Conclusion: implement both by hand in Go. TS stays as it is unless we migrate it to SDK v2.

## Plan

### Phase 0: capture what each client sends

- Log, through Go server debug output, what each client sends at connect time (`initialize` / `server/discover`) and with each request.
- Do this for Claude Code 2.1.332, opencode and Codex.
- Confirm Claude Code declares `io.modelcontextprotocol/tasks` and the Skills extension, and record what opencode and Codex declare.

### Phase 1: Skills over MCP (Go)

- Embed `claude/skills/cave-tools/SKILL.md` in the binary.
- Advertise the Skills extension; serve the skill list and the file with the digest the spec requires (SEP-2640).
- Installer: skip copying the local skill for Claude Code 2.1.331 or later; keep copying it for opencode and Codex.
- SessionStart hook: shrink the rules injection for Claude Code so the same text does not load twice.
- Behind flag `CAVE_TOOLS_SKILLS=1`.

### Phase 2: Tasks for `cave__bash` (Go)

- When a request declares Tasks and the command runs past a threshold, return a task handle (`resultType: "task"`) and keep the job running. Build on the existing `bash_start` job store.
- Implement `tasks/get`, `tasks/update`, `tasks/cancel`, with `ttlMs`, `pollIntervalMs` and status messages.
- Kill the job on cancel. Claude Code does not send cancel on exit, so clean up leftover jobs when the server shuts down.
- Requests that do not declare Tasks keep today's behavior exactly. `cave__bash_start` / `_status` / `_stop` stay as the fallback.
- Behind flag `CAVE_TOOLS_TASKS=1`.

### Phase 3: tests

- Fake client with and without each extension.
- Golden test: a client that declares nothing (opencode, Codex) gets byte-identical results to today.
- Lifecycle tests: cancel, TTL expiry, unknown task ID (`-32602`).

### Phase 4: rollout

- Benchmark Tasks against `bash_start` on Claude Code.
- Run the flags in the field for about a week, then turn them on by default.
- Update the installer per host as opencode and Codex add support.

## Open decisions

1. TS parity: skip (recommended) or migrate TS to SDK v2.
2. When a `cave__bash` call becomes a task: after a fixed threshold (about 10 s suggested) or only when the model asks.
3. SessionStart hook on Claude Code: shrink to a one-line pointer, or remove.

## Risks

- Skills is public beta and the extensions spec is still settling. Flags contain the blast radius.
- Hand-written protocol code must track spec changes until the SDKs catch up. Re-check SDK support before starting.
