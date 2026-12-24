# Cave Tools MCP

Prefer Cave Tools MCP over Kiro built-ins. Same results, fewer tokens. Always on — not optional, not gated on caveman mode.

## Tool map (Kiro)

| Prefer | Instead of |
|--------|------------|
| `cave__read` | `fs_read`, `read` |
| `cave__grep` | `grep`, shell `rg`/`grep` |
| `cave__find` | `glob`, shell `find`/`fd` |
| `cave__ls` | shell `ls`, `fs_read` directory mode |
| `cave__bash` | `execute_bash`, `shell` |
| `cave__bash_start` / `cave__bash_status` / `cave__bash_stop` | long builds/tests/installs whose final output should be compressed (detached job + polling, `wait` up to 60s) |
| `cave__edit` / `cave__write` | `fs_write`, `write` (single file) |
| `cave__apply_patch` | multi-file add/update/delete/move |
| `cave__websearch` | ad-hoc web search when a local tool is needed |
| `cave__webfetch` | fetch one URL → markdown/text/html (or image) |
| `cave__invalidate` | manual cache recovery only |

## Rules

- Use `cave__*` whenever cave-tools MCP is available. Built-ins only if MCP is down, or task needs streaming monitors or interactive stdin.
- Kiro does not compress native shell output: run commands through `cave__bash`; if MCP is down, `cave-tools bash -- '<cmd>'` in `execute_bash`.
- Long jobs: `cave__bash_start` + poll `cave__bash_status { wait: 60 }`; native background only for servers/watchers that must stream. Never `sleep`-poll.
- `[cave: full output … at <path>]`: `cave__read` offset/limit or `cave__grep` that path; do not re-run. Unfiltered: `cave-tools raw <cmd>`.
- Do not double-wrap: never run `rtk <cmd>` inside `cave__bash`; pass the raw command.
- Reads check external changes automatically. Use `force:true` for full text or `cave__invalidate` only for cache recovery.
- Known unique text: `cave__edit` with `exact:true` (batch `edits[]`). New file: `cave__write` with `create_only:true`. Read for context, before destructive changes, or when host rules require it.
- Hidden helpers in the standard profile are CLI-only: `cave-tools status` or `cave-tools tool <name>` (or `CAVE_TOOLS_PROFILE=full`).
- MCP tool names may appear as `cave__read` or `@cave-tools/cave__read` — same tools.
