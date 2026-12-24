# Cave Tools MCP

Prefer Cave Tools MCP over Hermes built-ins. Same results, fewer tokens. Always on — not optional, not gated on caveman mode.

The `cave-tools` plugin blocks `read_file` and `search_files` at `enforce`, so reach for `cave__*` first.

## Tool map (Hermes)

| Instead of | Use | Why |
|---|---|---|
| `read_file` | `cave__read` | read dedup cache + line budgets |
| `search_files` | `cave__grep` / `cave__find` / `cave__ls` | ripgrep-backed, grouped, budgeted |
| `terminal` | `cave__bash` | structured JSON/XML extraction + line budgets (max 10min) |
| `write_file`, `patch` | `cave__write`, `cave__edit`, `cave__apply_patch` | keeps the dedup cache coherent |
| web lookups | `cave__websearch`, `cave__webfetch` | redacted, archived when trimmed, budget-compressed |

## Rules

- Hermes does not compress `terminal` output: run commands through `cave__bash`; if MCP is down, `cave-tools bash -- '<cmd>'` in `terminal`.
- Long jobs: `cave__bash_start` (returns a jobId), poll `cave__bash_status` (`wait` up to 60s), stop `cave__bash_stop`; `terminal` background only for servers/watchers that must stream. Never `sleep`-poll.
- `[cave: full output … at <path>]`: `cave__read` offset/limit or `cave__grep` that path; do not re-run. Unfiltered: `cave-tools raw <cmd>`.
- Do not double-wrap: never run `rtk <cmd>` inside `cave__bash`. The `rtk-rewrite` plugin already rewrites `terminal` commands, and `cave__bash` prepends `rtk` itself.
- Known unique text: `cave__edit` with `exact:true` (batch `edits[]`). New file: `cave__write` with `create_only:true`. Read for context, before destructive changes, or when host rules require it.
- Reads check external changes automatically. Use `force:true` for full text or `cave__invalidate` only for cache recovery.
- Hidden helpers in the standard profile are CLI-only: `cave-tools status` or `cave-tools tool <name>` (or `CAVE_TOOLS_PROFILE=full`).
- `terminal` stays available as the escape hatch — it is not blocked.
