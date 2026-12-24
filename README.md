# Cave Tools

> A caveman needs their tools.

Cave Tools is a standalone MCP server extracted from [Caveman Code](https://github.com/JuliusBrussee/caveman-code). It gives any MCP-capable agent its token-saving file and shell tools — no TUI or agent runtime required.

Keep your favorite agent. Give it better tools.

## What This Is

Cave Tools implements the portable token-optimization tool layer from Caveman Code. The MCP tools are optimized drop-in replacements for the built-ins — same results, fewer tokens. Internally that uses these layers:

| Layer         | What it does                                                                                                                 |
| ------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| RTK           | Optional Rust command rewriter. `cave__bash` tries `rtk rewrite <command>` when `rtk` is available, with fail-open fallback. |
| Stone Tablet  | Compresses large JSON/XML output while preserving useful structure.                                                          |
| Flint Chipper | Strips ANSI, collapses blank lines, and applies per-tool line budgets.                                                       |
| Read Dedup    | Fingerprints files per session. Re-reading unchanged files returns a stub instead of full content.                           |

## Install

Cave Tools is installed from a checkout; it is not published to npm. Build one native binary, then run the installer:

```bash
git clone https://github.com/groobybugs/cave-tools && cd cave-tools
pnpm install                 # packages for the config audit, usage reports and tests
scripts/build-blood.sh       # Blood runtime (default), needs the Blood compiler
(cd go && go build -o bin/cave-tools-go ./cmd/cave-tools-go)   # Go runtime (fallback)
./install.sh --all
```

One of the two binaries is enough. The installer writes the `cave-tools` launcher to `~/.local/bin`. Run the MCP server by hand with:

```bash
cave-tools mcp
```

## MCP Config

Use this command/args pair in MCP clients:

```json
{
  "mcpServers": {
    "cave-tools": {
      "command": "cave-tools",
      "args": ["mcp"]
    }
  }
}
```

Install/remove global agent wiring from this checkout:

```bash
pnpm run install:agents
pnpm run remove:agents
pnpm run install:agents -- --list
pnpm run install:agents -- --dry-run --verbose --all
pnpm run install:agents -- --agent claude,codex,gemini,grok,zcode
pnpm run install:agents -- --all --with-extra-rules
pnpm run remove:agents -- --dry-run --verbose --agent antigravity,antigravity-backup
pnpm run remove:agents -- --all
pnpm run remove:agents -- --all --with-extra-rules
./install.sh --agent grok --dry-run --verbose
```

Installer/remover detect installed clients and prompt when run in an interactive terminal. Use `--all` for all detected targets, `--agent <name>` for one or more targets, `--dry-run` to print planned writes/removals without changing files, and `--verbose` to print the modified/planned file paths summary. Missing clients are skipped unless explicitly selected, then their installer still respects the target detect path.

**Runtime.** `--impl blood|go` selects the native binary that the `cave-tools` launcher and every MCP entry run. Without the flag the installer picks Blood when `blood/bin/cave-tools-blood` works, otherwise Go (`go/bin/cave-tools-go`, see `docs/go-port.md`). It stops before writing anything when neither is built.

`./install.sh --all --impl go` goes back to Go; restart the agents afterwards. `CAVE_TOOLS_IMPL=blood|go` overrides the launcher for one command. If that variable is exported in a shell profile, it also overrides the installer's choice. Blood is not supported on Windows and is untested on macOS; see `docs/blood-port.md`.

Node.js is still needed for the installer, the agent hooks and plugins, and `cave-tools doctor`.

**`--with-extra-rules`** (opt-in) also writes a second fenced block — `<!-- cave-discipline-begin -->` — into every selected target's rules file, bundling five rules: (1) prefer cave-tools MCP, (2) prefer native shell on filtered hosts and `cave__bash` elsewhere, (3) use codebase-memory-mcp and `index_repository` at init, (4) wait for MCP init before proceeding, (5) subagents must follow these rules too. Off by default — personal/team extras layered on top of the standard cave-tools block. Pass the same flag to `remove:agents` to strip only the discipline block (leaves the cave-tools block intact).

Supported targets: `claude`, `codex`, `gemini`, `antigravity`, `antigravity-cli`, `antigravity-ide`, `antigravity-shared`, `antigravity-backup`, `kiro`, `cursor`, `opencode`, `grok`, `zcode`, `hermes`. Run `pnpm run install:agents -- --list` to see which are detected on this machine.

Some clients use a different wrapper key:

| Client      | Global config path                                            | Shape                                          |
| ----------- | ------------------------------------------------------------- | ---------------------------------------------- |
| Claude Code | `~/.claude.json` for user/local scope, or project `.mcp.json` | `mcpServers`                                   |
| Gemini CLI  | `~/.gemini/settings.json`                                     | `mcpServers`                                   |
| Antigravity | `~/.gemini/antigravity/mcp_config.json`                       | `mcpServers`                                   |
| Antigravity CLI | `~/.gemini/antigravity-cli/mcp_config.json`              | `mcpServers`                                   |
| Antigravity IDE alt | `~/.gemini/antigravity-ide/mcp_config.json`          | `mcpServers`                                   |
| Antigravity shared | `~/.gemini/config/mcp_config.json`                    | `mcpServers`                                   |
| Antigravity backup | `~/.gemini/antigravity-backup/mcp_config.json`        | `mcpServers`                                   |
| Kiro CLI    | `~/.kiro/settings/mcp.json`                                   | `mcpServers`                                   |
| Kimi Code CLI | `~/.kimi-code/mcp.json` (user), `.kimi-code/mcp.json` (project) | `mcpServers`                                 |
| Cursor      | `~/.cursor/mcp.json`                                          | `mcpServers`                                   |
| opencode    | `~/.config/opencode/opencode.json` + `plugins/cave-tools/`    | `mcp` + native plugin (per-turn reinforce + tool block) |
| Grok Build CLI | `~/.grok/config.toml`, `~/.grok/hooks/cave-tools.json`     | TOML `[mcp_servers.cave-tools]` + native hooks |
| ZCode       | `~/.agents/mcp.json` import source, plus `~/.zcode/AGENTS.md` | `mcpServers`                                   |
| Hermes Agent | `~/.hermes/config.yaml` + `plugins/cave-tools/`               | YAML `mcp_servers` + native plugin (`pre_tool_call` block) |

opencode example (installer writes MCP + plugin entry; OpenCode 2 shape, see the opencode section below for why `codemode: false`):

```json
{
  "mcp": {
    "servers": {
      "cave-tools": {
        "type": "local",
        "command": ["cave-tools", "mcp"],
        "disabled": false,
        "codemode": false
      }
    }
  },
  "plugin": ["/home/you/.config/opencode/plugins/cave-tools"]
}
```

## Tools

All tool names use the MCP names exported by the server.

| Tool              | Purpose                                                                                   | Caveman Code parity                                                 |
| ----------------- | ----------------------------------------------------------------------------------------- | ------------------------------------------------------------------- |
| `cave__read`      | Optimized drop-in replacement for Read (dedup + line budgets). Reads images (`.png/.jpg/.jpeg/.gif/.webp/.bmp/.svg`) as MCP image content (base64, up to 5 MB). | Based on `read`, plus standalone dedup cache + image support.       |
| `cave__bash`      | Optimized drop-in replacement for the shell tool (RTK rewrite + structured extraction + line budgets). Supports opt-in soft failures via `allowFailure`. Max timeout 10min (`timeout<=600s`); sequential waits without parallel work should stay in one `cave__bash` call instead of polling. | Based on `bash` output behavior, not permission/TUI handling.  |
| `cave__bash_start` | Start a long command detached; returns a jobId immediately. Uses durable log/result sidecars plus a Linux-only identity sidecar under the data dir; jobs survive server restarts. | Cave Tools-specific background jobs. |
| `cave__bash_status` | Poll a background job: state, exit code, duration, log tail. `wait` (up to 300s, with MCP `notifications/progress` keepalive while waiting) returns the moment the job exits. No jobId lists the session's jobs. | Cave Tools-specific background jobs. |
| `cave__bash_stop` | Stop a background job's process group (SIGTERM, SIGKILL after 3s). | Cave Tools-specific background jobs. |
| `cave__grep`      | Search file contents with `rg --json`, match limits, context lines, long-line truncation. | Based on `grep`.                                                    |
| `cave__find`      | Find files by glob (`fd` if present, else `rg --files`, else Node). Relative paths, result limit. | Based on `glob` / search.                                           |
| `cave__ls`        | List directory entries, directories first, sorted, directories suffixed with `/`, paginated. | Based on directory read/list behavior.                              |
| `cave__edit`      | String replace (`exact: true` for literal-only, legacy fuzzy otherwise), line-range (`start_line`/`end_line`/`content`), `delete`, or `insert_before` move. Optional `expected_hash` / `expected_range_checksum`. Multi-file `edits[]`. Auto-invalidates dedup cache. | Cave Tools-specific edit tool.                                      |
| `cave__write`     | Write a single file (`create_only: true` refuses existing paths; otherwise create/overwrite or `truncate` to empty). Auto-invalidates dedup cache. | Cave Tools-specific write tool.                                     |
| `cave__apply_patch` | Apply add/update/delete/move patches with verification before any disk write; preserves UTF-8 BOM and invalidates the read dedup cache for changed paths. Write-time failures after verification may leave partial state. | Based on `apply_patch`, with Cave cache integration. |
| `cave__websearch` | Search current web via Exa/Parallel MCP backends, then redact/budget-compress output (trimmed output archived). | Based on `websearch`, with Cave compression.                         |
| `cave__webfetch`  | Fetch a URL and return markdown/text/html (or a base64 image block); output is redacted, archived when trimmed, and budget-compressed. | Based on `webfetch`, with Cave compression.                          |
| `cave__invalidate`| Manual recovery only. Reads check external changes automatically.              | Cave Tools-specific cache tool.                                    |
| `cave__compress`  | Optimize arbitrary text down to fewer tokens (structured extraction + line budgets).     | Cave Tools-specific helper.                                         |
| `cave__status`    | Show RTK availability, cache stats, and budgets.                                          | Cave Tools-specific helper.                                         |
| `cave__configure` | Change line budgets for the current MCP session.                                          | Cave Tools-specific helper.                                         |

### Direct edits and read freshness

When the exact text is known, no preliminary `cave__read` is needed unless the host or project requires one:

```json
{"file_path":"config.ts","old_string":"timeout: 5000","new_string":"timeout: 6000","exact":true}
```

- `exact: true` disables fuzzy matching, Unicode substitutions and line-ending normalization. Ambiguous matches fail unless you explicitly request `replace_all`. A miss returns a file hash and, when available, a short line hint. Check the hint before retrying with `expected_hash`; it is never applied automatically.
- Batch independent replacements with `edits[]`. Top-level `exact: true` applies to every string edit; individual items can also opt in. Use numbered reads and a hash or range checksum for line edits. Review destructive changes first. Strict native-tool read guards are unchanged.
- For a new file use `cave__write` with `create_only: true`. Creation is exclusive, including against dangling symlinks. Ordinary `write` can overwrite existing data. Check that your installed tool schema advertises these flags before relying on them.
- Reads revalidate the session and requested view against file identity, size and timestamps. Uncertain metadata falls back to a content hash. If the filesystem conceals changes or you need the full body instead of a stub or diff, pass `force: true`. No background watcher is required.

### Fewer round trips

- **Search, then edit:** `cave__grep` with `edit_refs: true` prints `src/a.ts:42 [98c41f77]: code`. Pass that line as `start_line`/`end_line` and the bracketed value as `expected_range_checksum` to `cave__edit`; no read in between. A match has no tag when its line was clipped or the file is not plain UTF-8.
- **Read several files:** `cave__read` with `file_paths` (up to 20). It starts no more files after `max_chars` (default 40000) and lists the ones it skipped.
- **Unknown file size:** `cave__read` with `mode: "auto"` returns the full file when it fits one page, else TS/JS/Rust signatures.
- **Preview and rollback:** `cave__edit` with `dry_run: true` validates the whole call and returns the diff without writing. If a multi-file batch fails while writing, files already written are restored, unless something else changed them in the meantime.
- **Errors that need no extra read:** a missing file suggests files with the same name in the project, an ambiguous `old_string` lists its lines, a stale hash on a line edit returns the current lines with a new checksum, and `create_only` reports the size and hash of the existing file.
- **Failed commands:** when `cave__bash` output is trimmed and the command failed, compiler and test errors from the trimmed part are listed first.

Run `node scripts/test-agent-io.mjs <built-binary>` to check these in any engine.

Run `node scripts/test-smart-io.mjs <built-binary>` for native MCP checks. Append `--bench` to measure 500 warm reads of a 16 KB fixture instead.

### Tool profile

`CAVE_TOOLS_PROFILE` controls which tools the server advertises in `tools/list`
(fewer schemas = fewer tokens every session):

- `standard` (default): hides `cave__configure`, `cave__compress`, and `cave__status`. They still work when called by name.
- `full`: lists all 17 tools.

Run `pnpm run measure` to print the per-tool schema size and the hook ruleset/reminder sizes.

### CLI

Every tool also runs straight from the shell, without MCP:

```bash
cave-tools read package.json --limit 20
cave-tools grep TODO src --glob '*.ts'
cave-tools bash git status            # several args: each is quoted, boundaries kept
cave-tools bash "ls | wc -l"          # one arg: run verbatim, so pipes/; work
cat patch.txt | cave-tools apply_patch -   # `-` reads that param from stdin
cave-tools help grep                  # params generated from the tool schema
```

- Positionals fill required params, then optional ones, in schema order. Flags accept `--line_numbers` or `--line-numbers`; booleans take `--flag`, `--flag=false`; arrays/objects take JSON.
- Output goes to stdout. Tool errors go to stderr with exit 1; usage errors exit 2.
- Each call gets a fresh session (no dedup stubs or diffs). `--session <id>` reuses read state across separate CLI calls only with the daemon on (`CAVE_TOOLS_DAEMON=1`); without it each process starts empty.
- `cave-tools status` stays the savings report; the `cave__status` tool runs as `cave-tools tool status`. `cave-tools tool <name> ...` works for every tool.
- `cave-tools bash` mirrors the child: it exits with the real exit code (124 on timeout, 128+n on signal) and writes the child's stderr (redacted, budgeted) to fd 2. `--` ends flags: `cave-tools bash --session s1 -- 'cmd'`.

Normal agents on Claude Code / opencode do **not** need to spell out `cave-tools bash`: their native shell already uses the CLI post-filter below. Explicit CLI is most useful for scripts, hosts without MCP, or MCP fallback. Each invocation pays CLI startup; persistent MCP does not.

### Doctor

```bash
cave-tools doctor          # human-readable static audit
cave-tools doctor --json   # machine-readable report
cave-tools doctor --performance --days 7   # local latency, error and cache report
cave-tools doctor --help
```

Read-only static audit of installed Claude Code, Codex, OpenCode (v1/v2), and Cursor config: MCP registration, host-specific managed guidance, job hooks/plugin files, and stale hidden-helper recommendations in managed blocks. Each host reports `healthy`, `missing`, `stale`, `unsupported`, `unreadable`, or `not-installed`; Claude's job-notify check reports `skipped` because Claude Tasks cannot be verified statically. Exit `0` clean, `1` findings, `2` usage error. Static only: no network, no config execution, no writes, no `--fix`.

`doctor --performance [--days 1..30] [--json]` reports measured local data instead: calls, errors and p50/p95 per tool, missing-file and repeated failures, manual invalidations and the read-cache hit rate. It reads the local metrics and SQLite files, never writes, and prints `n/a` for data that does not exist.

### Usage analysis

```bash
pnpm run usage -- --source claude --project cave-tools
pnpm run usage -- --source opencode --project cave-tools
# Optional fixture/alternate DB:
pnpm run usage -- --source opencode --db /path/to/opencode.db --json
```

Reports classify shell calls as `native-shell`, `mcp-bash`, `cli-bash`, or `cli-filter`, with calls, errors, results, and returned characters. `native-shell` includes calls whether their output was automatically post-filtered or not; the hook is not a separate model call. OpenCode reads its SQLite DB read-only and reports tool/route usage only, not synthetic LLM token totals.

### Local metrics report

```bash
node scripts/metrics.mjs               # text report, last 7 UTC days (today included)
node scripts/metrics.mjs --days 30     # 1..30 UTC days
node scripts/metrics.mjs --days 1 --json
node scripts/test-metrics.mjs          # tests (synthetic temp dirs only)
```

The report is read-only and local (recording/writing is handled by the runtimes, not this script). It aggregates counts by day, version, host, runtime, tool, event, and combined version/tool (`byVersionTool`, keys `version:tool`); successes and errors; p50/p95/p99 wall durations (`ms`) and notify lag (`lagMs`); and successful `bash_status` polls per successful `bash_start` (both bare `bash_status`/`bash_start` and `cave__`-prefixed names count; failed starts and failed polls are excluded, and the ratio is `n/a` when there are no successful starts). Per-tool counts/latency, the starts/polls counts, and `byVersionTool` consider only `event=call` records — `register`/`notify`/`drain` records carrying a tool name still count in the overall and by-day/version/host/runtime/event totals, but not per-tool. Within `byVersionTool`, durations (p50/p95/p99, also exposed as `successDurations`) are computed from successful call records only, for per-version/tool comparisons; all other totals are unchanged. A produced notify summary does not erase polls that happened — a host proxy/plugin path that still polls is counted, so the ratio is observed behavior, not proof a poll was avoidable. `notify` means a summary was produced, not that delivery was confirmed. Percentiles use the nearest-rank method. Files are selected by their `YYYY-MM-DD.jsonl` filename in the UTC window; records are bucketed by the UTC date of their own `ts`. Missing files, malformed lines, invalid records, blank lines, oversized lines (>8192 chars), and symlinked files are tolerated, skipped, and counted — never fatal (exit `2` is usage error only).

Data lives in `$CAVE_TOOLS_METRICS_DIR`, `$CAVE_TOOLS_DATA_DIR/metrics`, or `~/.cache/cave-tools/metrics` (first configured path wins) as daily UTC JSONL files. The immutable record schema is:

```json
{ "ts": 0, "version": "0.8.0", "host": "codex", "runtime": "ts", "event": "call", "ok": true, "ms": 12, "tool": "cave__bash", "lagMs": 5 }
```

`ts` is epoch milliseconds; `version` is the true package version when known; `host` is one of `codex|opencode|cursor|claude|unknown`; `runtime` is `ts|go|blood|hook`; `event` is `call|register|drain|notify`; `ok` is boolean; `ms` is a nonnegative wall duration; optional `tool` is a bare safe identifier (`read`, `bash_status`, `cave__grep`, … — no paths, arguments, or free-form content); optional `lagMs` is a nonnegative notify lag (completion to summary produced, not confirmed delivery) when the writer knows it. Records with unknown keys or out-of-allowlist values are invalid and skipped. No identifiers, arguments, user paths, or content are recorded.

Opt out of recording with `CAVE_TOOLS_METRICS=off` (runtimes that write these files then record nothing; this read-only report still reads existing files — delete the metrics directory to erase them).

Limitations: reporting covers only local files written under the schema above (other runtimes must implement the same contract); notify lag is present only when a writer recorded it and measures to summary produced, not confirmed delivery; percentiles are exact up to 8192 duration samples per bucket and reservoir-sampled beyond that (logs are streamed, with capped line length, lines per file, and distinct dimension keys, so a hostile or corrupt log cannot blow up memory); clock skew moves records between day buckets; and counts reflect recorded events only, not unrecorded native/host-side calls.

### Native shell integration

Agents keep their own shell tool (background jobs, permission UI); cave-tools compresses what it prints. Native shell is the default for ordinary commands on hooked hosts; use `cave__bash` for RTK pre-rewrite or guaranteed failure compression.

- **Default: post-process.** A Claude Code `PostToolUse` hook (`claude/hooks/cave-tools-bash-filter.js`) and the opencode plugin (`tool.execute.after`) pipe native Bash output through `cave-tools filter --json`, which runs the `cave__bash` pipeline (redact, structured extraction, repetition collapse, budget, archive) without executing anything. The command is never changed, so permission allow/deny rules keep matching. Skipped for background launches, interrupted or image results, output under 2 KB, `cave-tools`/`rtk proxy`/`CAVE_RAW` commands, calls made from inside a code-mode script (see below), mode `off`, and whenever the filter fails or takes over ~5 s (the original output is kept). True execution failures cannot be replaced: Claude uses `PostToolUseFailure`, and OpenCode error events expose only `error`, not a mutable shell result. Completed nonzero shell results can still be filtered. `CAVE_TOOLS_FILTER_BASH=0` turns it off.
- **Code Mode:** a script parses tool output as data, so shell output it receives is neither filtered nor wrapped, and `cave__read` defaults to `force: true` instead of returning the "unchanged since read" stub. Script calls are recognized by Claude Code's `tool_use_id` prefix (`toolu_cc_` or `repl_`; observed, not documented) and by `codemode: true` on OpenCode 2 tool events. Secret redaction is part of the filter, so it is skipped too. RTK is kept out as well: the installer routes an existing `rtk hook claude` handler through `cave-tools-rtk.sh` and adds a `codemode` guard to OpenCode's `plugins/rtk.ts` (re-run the installer after RTK updates either; uninstall restores both). `cave__bash` still uses RTK and compresses inside scripts; use the native shell there when the full output matters.
- **Health:** the OpenCode plugin tracks process-local filter attempts, compressed results, no-op results, and fallbacks. While the latest attempt is a fallback, context guidance shows those counts and recommends `cave__bash` for large/failing commands; original output is always preserved.
- **Opt-in: wrap.** `CAVE_TOOLS_WRAP_BASH=1` rewrites native commands before they run to `cave-tools bash --session <id> -- '<cmd>'` (also rtk-rewrites them). Tradeoffs: permission rules are matched against the rewritten command, so allow rules like `Bash(git status:*)` stop matching and, worse, deny rules like `Bash(rm:*)` no longer catch `cave-tools bash -- 'rm …'`; a `cd` inside the command doesn't persist to the next call. Interactive (vim, less, ssh, `docker run -it`, `git add -p`, heredocs…) and background commands are never wrapped.
- **Raw.** `cave-tools raw <command...>` runs a command with no rewrite or compression, inherited stdio and the real exit code (the `rtk proxy` equivalent). `CAVE_RAW=1 cave-tools bash ...` does the same.

### Background job notifications

`cave__bash_start` keeps using the existing durable job sidecars (`<jobId>.log`, `<jobId>.result.json`, plus Linux-only `<jobId>.identity.json` for worker PID ownership). A finished job is reported through whichever delivery surfaces exist: native host hooks/plugin (Codex, OpenCode, Cursor CLI), MCP piggyback on the next `cave__*` tool call for hosts without native hooks (Antigravity, Gemini CLI, Grok, Codex >9m, Cursor, etc.), or the opt-in Orca idle-wake bridge; apart from OpenCode V2's watcher and the opt-in Orca bridge there is no idle wake or background push while no request is running. Each notification includes a bounded, secret-redacted log output tail so the model can usually avoid a follow-up `cave__bash_status` call; pending per-session notification records live under `<data dir>/job-notify/` (hashed filenames, `0600`, stale entries cleaned). Delivery is best-effort and not exactly-once: a summary may be dropped on hook failure or repeated across surfaces.

- **Shell job routing:** sequential waits without parallel work should use `cave__bash` (`timeout<=600s`) instead of polling; use `cave__bash_start` for parallel or durable jobs that should survive the call/server. On hosts with reactive native background shell, run `cave-tools bash -- '<cmd>'` in native background to keep native idle wake/completion while still compressing output. Poll `cave__bash_status` (`wait` up to 300s, with MCP `notifications/progress` keepalive while blocked) only if blocked/unnotified; never `sleep`-poll.
- **MCP piggyback:** on hosts without native hooks (Antigravity, Gemini CLI, Grok, Codex >9m, Cursor, etc.), completed `cave__bash_start` jobs piggyback their bounded redacted summary on the next `cave__*` tool call. `CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0` controls it: `auto` (default) enables piggyback where the host has no native hook, `1` always enables it, `0` disables it. Piggyback is next-call delivery, not an idle wake.
- **Orca idle wake (opt-in):** set `CAVE_TOOLS_ORCA_NOTIFY=1` to bridge completed-job notifications to Orca's idle wake. Off by default; delivery remains best-effort.

- **OpenCode:** the native plugin records started jobs from `tool.execute.after` (V1) / `tool.hook("execute.after")` (V2) and injects completed summaries on the next request via `experimental.chat.system.transform` (V1) or `session.hook("context")` (V2). V2 also registers an active idle-wake watcher that drains completed jobs and wakes the session through `session.synthetic`, so completions can arrive while the session is idle; V1 remains next-context drain only. Summaries are session-scoped, include the bounded redacted output tail, and are delivered once per drain.
- **Codex:** the installer adds an async `PostToolUse` hook for `cave__bash_start` (registers the job and waits up to 9 min, within a 600 s hook timeout) plus a `UserPromptSubmit` recovery hook that drains pending completions on the next prompt. Both notifications include the bounded redacted log output tail.
- **Cursor CLI:** `~/.cursor/hooks.json` `postToolUse` registers `MCP:cave__bash_start` and drains completed jobs after successful tools; `beforeSubmitPrompt` recovers completed jobs before a prompt is submitted; `sessionStart` recovers pending completions for the same conversation. Notifications include the bounded redacted log output tail. No idle wake or background push.
- **Claude Code:** use `cave__bash_start` with the Go server's MCP Tasks extension for task-backed durable jobs (see below).
- `CAVE_TOOLS_JOB_NOTIFY=off|failures` disables Codex/OpenCode/Cursor CLI job notifications or limits them to failed jobs (default: all completions). `CAVE_TOOLS_JOB_NOTIFY_OUTPUT=off|failures` controls the bounded, secret-redacted log output tail in each notification: `off` omits output, `failures` includes output only for failed jobs, and the default `all` includes output for every notification.

### Error diagnostics (`cave-tools errors`)

Tool calls that return `isError` or throw are recorded in a local,
best-effort error log at the shared dispatch layer. Successful calls are
never recorded, logging never changes tool results or throws, and there is
no guarantee every failure is durably recorded (a busy or unwritable store
only drops records). This covers calls reaching Cave's dispatch, not native
OpenCode tools, plugin denials, or host-side argument validation. Error counts
are not failure rates: successful calls and model identity are not recorded.

```bash
cave-tools errors              # recent errors + counts by code and tool
cave-tools errors --limit 50   # up to 50 recent records (max 500)
```

- Location: `tool_errors` table in `<data dir>/cave-tools.db` (data dir
  `0700`, db file pre-created `0600`, existing files tightened without
  following symlinks; symlinked or non-regular db paths refuse logging.
  `<data dir>` defaults to `~/.cache/cave-tools`, override with
  `CAVE_TOOLS_DATA_DIR`).
- Stored per event: timestamp, event id, tool name (fixed allowlist —
  anything else stores as `unknown_tool`), outcome (`soft` for a returned
  `isError`, `thrown` for a handler throw), a stable finite reason code
  (`invalid_args`, `not_found`, `unreadable`, `stale_hash`, `stale_range`,
  `stale_write`, `not_unique`, `overlap`, `conflict`, `exec_failed`,
  `upstream`, `internal`, `unknown`), `elapsedMs`, mode (finite
  `off|hint|enforce|strict`, else `default` — never guessed), operation
  shape, batch index (parsed from anchored `edits[N]` prefixes only),
  hashed session/file correlation (truncated SHA-256, not reversible),
  allowlisted argument keys plus their JS types/counts only, and the
  allowlisted thrown error kind.
- Never stored: raw error messages, stacks, prompts, tool result bodies,
  file contents (`old_string`/`new_string`/`content`/`patchText`),
  commands, env values, full paths, arbitrary unknown argument key
  strings, or raw caller-supplied tool/mode strings. Reason codes are
  classified transiently from anchored fixed prefixes first (so content
  windows embedded later in a message cannot change the code); anything
  else is `unknown`. Agent attribution is never guessed: `unknown` unless
  the supported coarse subagent signal fires.
- Retention: 7 days and 5000 rows max, enforced on successful flush. The
  in-memory queue is bounded (256, oldest dropped first) with one batch
  (≤50 rows) per `setImmediate` turn, no timers, no retry spin, and zero
  lock wait. Only bounded in-memory work runs on the call path; SQLite
  I/O happens on later event-loop turns, so expect a small best-effort
  delay (and possible loss under lock or shutdown), never a stall. The
  CLI exit funnel flushes explicitly, so short-lived `cave-tools` calls
  still persist their last failure.
- Disable policy (OR): a call is dropped when the caller env disables
  logging (per-client override, so a daemon client's
  `CAVE_TOOLS_ERROR_LOG=0` always wins for that client) or when the
  process env disables it at flush time. A record gated-in at event time
  may still be dropped if the process disables before flush; a disabled
  call is never recorded.

### Daemon (opt-in)

Set `CAVE_TOOLS_DAEMON=1` (in the MCP server's env and/or your shell) to run every tool call in one shared background process instead of in each MCP server or CLI process. Unset or `0` keeps today's in-process behavior.

- The first call spawns `cave-tools daemon start` detached; later calls reuse it. If it can't be reached before a call is sent, the call runs in-process instead. If the connection drops after a call was sent, the call returns `daemon connection lost; command may or may not have run` and is never re-run.
- Socket: `$XDG_RUNTIME_DIR/cave-tools/daemon-<key>.sock` (else `<data dir>/run/`, or a private `/tmp/cave-tools-<uid>/` when the path would be too long), directory `0700`, socket `0600`; a named pipe on Windows. `<key>` covers the build and the data/config dirs, so a rebuild or another `CAVE_TOOLS_DATA_DIR` gets its own daemon.
- The daemon exits after `CAVE_TOOLS_DAEMON_IDLE_MS` (default 10 min) with no clients and no running calls, and removes its socket. Log: `<data dir>/daemon.log`.
- Per client: each call runs with the caller's cwd and environment (PATH, tokens, `CAVE_TOOLS_MODE`, …); relative paths resolve against the caller's cwd; read stubs, re-read diffs and job listings are namespaced per connection; stats get one row per client process.
- `cave-tools daemon status` / `cave-tools daemon stop`.

### MCP Tasks (Go server)

The Go MCP server supports the MCP Tasks extension (`io.modelcontextprotocol/tasks`, protocol 2026-07-28). A Tasks-declared `cave__bash_start` call returns a task handle immediately for the durable job with a distinct HMAC-signed capability `taskId` derived from the jobId and owning session (raw jobIds are never taskIds); the tool result and handle keep `jobId` for manual recovery with `cave__bash_status`. `tasks/get` derives status from the job row using the task capability and returns the bounded compressed `cave__bash_status` view on completion, and `tasks/cancel` stops the job. Lookups and cancellation are scoped to the owning session. Because the job row is durable, the task remains recoverable after a server restart. A Tasks-declared `cave__bash` call still running after 10 s also becomes a task (in-process); Claude Code 2.1.304+ declares Tasks in interactive sessions, so long `cave__bash` calls move to `/tasks` and arrive as task notifications — use `cave__bash_start` to opt into durable job tasks.

- Clients that don't declare Tasks (opencode, Codex, legacy `initialize` handshakes) always get a plain result. The extension is advertised only in `server/discover`.
- `tasks/cancel` (stopping the task in `/tasks`) kills the command's process group for in-process `cave__bash` tasks; job-backed `cave__bash_start` tasks stop the durable job. With `CAVE_TOOLS_DAEMON=1`, `tasks/cancel` propagates cancellation to the daemon process group.
- In-process `cave__bash` tasks stay answerable for 1 h and are lost if the MCP server exits; `cave__bash_start` task/job rows are durable (subject to job pruning). Task notification delivery is best-effort, with no exactly-once guarantee.
- `CAVE_TOOLS_TASKS=0` turns it off. `CAVE_TOOLS_TASK_AFTER_MS` changes the 10 s threshold for in-process `cave__bash` tasks.

## Usage Guidance For Agents

Guidance is generated from `scripts/guidance-profiles.mjs`; edit the profile there and run `pnpm run docs:guidance` after profile changes.

<!-- cave-tools-docs:readme-begin -->
```md
# Cave Tools MCP

Use `cave__read`/`cave__grep`/`cave__find`/`cave__ls`/`cave__websearch`/`cave__webfetch` over built-ins.
`cave__edit` exact=true (edits[]); `cave__write` create_only=true; `cave__apply_patch` multi-file; `cave__read` line_numbers=true. CLI: `cave-tools status`.
Never double-wrap rtk in `cave__bash`.
- Shell: native Bash/shell default on Claude Code/opencode (CLI-filtered; never prefix `cave-tools`/`rtk`); elsewhere `cave__bash`; sequential waits use `cave__bash` (`timeout<=600s`) instead of polling; parallel/durable jobs `cave__bash_start`; on hosts with reactive native background shell run `cave-tools bash -- '<cmd>'` in native background (native idle wake + compressed output); native interactive/streaming; MCP down: `cave-tools bash -- '<cmd>'`.
- `cave__bash_start` long runs; notifications: MCP piggyback on next `cave__*` tool call (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`) for hosts without native hooks (Antigravity, Gemini CLI, Grok, Codex >9m, Cursor, etc.), opt-in Orca idle-wake bridge (`CAVE_TOOLS_ORCA_NOTIFY=1`), Claude Code Tasks (Go server with Tasks + `CAVE_TOOLS_TASKS!=0`), Codex PostToolUse <=9m + next prompt, OpenCode next context + V2 idle wake (`session.synthetic`), Cursor CLI postToolUse/sessionStart/beforeSubmitPrompt; bounded redacted output tails; `CAVE_TOOLS_JOB_NOTIFY=off|failures` for Codex/OpenCode/Cursor, `CAVE_TOOLS_JOB_NOTIFY_OUTPUT=off|failures` (default all); `cave-tools jobs` fallback; poll `cave__bash_status` (wait<=300s, MCP `notifications/progress` keepalive) only if blocked/unnotified; stop `cave__bash_stop`; no sleep-poll
```
<!-- cave-tools-docs:readme-end -->

## Enforcing Cave Tools (Hooks / Permissions)

Instruction blocks are advisory — agents may still reach for the built-in `Read`, `Grep`, `Glob`, or `Bash` tools out of habit. To make Cave Tools the only viable path, use the host's hook / permission system to block the built-ins. Output flows back through `cave__*` automatically because the agent has nowhere else to go.

### Claude Code (`~/.claude/settings.json`)

Claude Code supports a `PreToolUse` hook that can deny a tool call by exiting with status `2` and emitting a message to stderr. The installer wires a single mode-aware redirect group; this section documents the equivalent manual setup.

1. Register the hooks in `~/.claude/settings.json` (`pnpm run install:agents` does this). Plugin installs load the same events from `claude/hooks/hooks.json` via `claude/.claude-plugin/plugin.json` (`"hooks": "./hooks/hooks.json"`); that file's event map must stay wrapped in a top-level `hooks` key, or the plugin registers nothing. Claude Code does support an `args` array (exec form, recommended for `${CLAUDE_PLUGIN_ROOT}` paths), but both wirings emit a single `command` string so every Node hook runs through the `cave-node` launcher shim, which resolves a node >= 20 instead of whatever is first on `PATH`: the installer points at the shim's absolute path, and `hooks.json` guards on `command -v cave-node` and falls back to a bare `node` where the shim is absent. The SessionStart statusline warm-up in `hooks.json` is guarded the same way (`command -v cave-tools`), so a plugin install without the npm bin on `PATH` is a no-op instead of a per-session hook error.

   ```json
   {
     "hooks": {
       "SessionStart": [
         {
           "hooks": [
             { "type": "command", "command": "node \"/home/you/.claude/hooks/cave-tools-activate.js\"", "timeout": 5 },
             { "type": "command", "command": "cave-tools status --emit-statusline", "timeout": 3, "async": true }
           ]
         }
       ],
       "SubagentStart": [
         {
           "hooks": [
             { "type": "command", "command": "node \"/home/you/.claude/hooks/cave-tools-subagent.js\"", "timeout": 5 }
           ]
         }
       ],
       "UserPromptSubmit": [
         {
           "hooks": [
             { "type": "command", "command": "node \"/home/you/.claude/hooks/cave-tools-mode-tracker.js\"", "timeout": 5 }
           ]
         }
       ],
       "PreToolUse": [
         {
           "matcher": "Read|Grep|Glob|Edit|Write|WebFetch|WebSearch|Bash",
           "hooks": [
             {
               "type": "command",
               "command": "/home/you/.claude/hooks/cave-tools-redirect.sh",
               "timeout": 3
             }
           ]
         }
       ],
       "PostToolUse": [
         {
           "matcher": "Bash",
           "hooks": [
             { "type": "command", "command": "node \"/home/you/.claude/hooks/cave-tools-bash-filter.js\"", "timeout": 8 }
           ]
         }
       ],
       "PostToolUseFailure": [
         {
           "matcher": "mcp__cave-tools__.*",
           "hooks": [
             { "type": "command", "command": "node \"/home/you/.claude/hooks/cave-tools-recover.js\"", "timeout": 5 }
           ]
         }
       ],
       "PermissionDenied": [
         {
           "matcher": "mcp__cave-tools__.*",
           "hooks": [
             { "type": "command", "command": "node \"/home/you/.claude/hooks/cave-tools-recover.js\"", "timeout": 5 }
           ]
         }
       ]
     }
   }
   ```

   The single `PreToolUse` matcher `Read|Grep|Glob|Edit|Write|WebFetch|WebSearch|Bash` covers every built-in Cave Tools replaces. It is letters plus `|` only, which keeps Claude Code on its exact-match path rather than evaluating it as a regex. `Bash` is only blocked in `strict` mode — at `enforce` the built-in stays usable because `rtk hook claude` already rewrites it — and even in `strict` these still pass through:

   - `run_in_background: true` (use `cave__bash_start` for long jobs instead)
   - stream monitors: `tail -f`, `watch `, `journalctl -f`, `--watch`
   - `CAVE_TOOLS_ALLOW_BASH=1` in the environment

   SessionStart / SubagentStart emit `hookSpecificOutput.additionalContext` JSON so Claude injects the compact ruleset (the block between the `cave-tools-compact` markers in `SKILL.md`); UserPromptSubmit adds a short per-turn reminder in `hint` mode only (enforce/strict already block built-ins via PreToolUse). `PostToolUseFailure` and `PermissionDenied` run `cave-tools-recover.js`, which explains the cave-tools retry after a failed `cave__*` call and returns `retry: true` after a classifier denial — otherwise the model tends to fall back to the built-ins it was just blocked from.

   The statusline savings badge is written by the MCP server itself after each `cave__*` call: it re-reads the same SQLite stats `cave-tools status --emit-statusline` uses and rewrites `~/.claude/.cave-tools-statusline-suffix` atomically, trailing-edge debounced (~300 ms) and flushed on shutdown. The SessionStart hook only warms the badge for the first render, so there is no per-call `status --emit-statusline` process. `CAVE_TOOLS_STATUSLINE_SAVINGS=0` disables both the badge text and the in-process refresh.

   The `/cave-tools` skill also declares the same `PreToolUse` group in its frontmatter with `--from-skill`, so enforcement still applies on hosts where nothing wired `settings.json` (cloud sessions, fresh machines). That copy exits 0 as soon as `~/.claude/.cave-tools-wired` exists, so it never double-fires next to the settings copy.

2. Copy the hook scripts into place and make them executable:

   ```bash
   cp claude/hooks/cave-tools-redirect.sh ~/.claude/hooks/cave-tools-redirect.sh
   cp claude/hooks/cave-tools-recover.js ~/.claude/hooks/cave-tools-recover.js
   chmod +x ~/.claude/hooks/cave-tools-redirect.sh ~/.claude/hooks/cave-tools-recover.js
   touch ~/.claude/.cave-tools-wired
   ```

   The `.cave-tools-wired` marker is what keeps the skill-frontmatter copy of the redirect from
   double-firing; `pnpm run install:agents` writes it for you.

   The script reads `$CLAUDE_CONFIG_DIR/.cave-tools-active` (defaulting to `~/.claude/.cave-tools-active`) to pick a mode:

   | Mode       | Behavior                                                                                  |
   | ---------- | ---------------------------------------------------------------------------------------- |
   | `off`      | exits 0, no blocking (skill dormant)                                                    |
   | `hint`     | exits 0, no blocking (rules injected only; model self-corrects)                         |
   | `enforce`  | blocks `Read`/`Grep`/`Glob`/`WebFetch`/`WebSearch` and points the agent at the `cave__*` equivalent (default) |
   | `strict`   | above + blocks `Edit`/`Write` on a path that was not previously read via `cave__read`. Native `Bash` stays allowed on Claude Code (output filtered after it runs); hosts without that filter (Grok, Gemini, Antigravity) block it except background jobs and stream monitors |

   When the flag file is missing the script defaults to `enforce`, preserving the original blocker behavior. `Read` calls for image/PDF/SVG extensions pass through because `cave__read` returns those as MCP `image`/`resource` blocks and some clients handle the built-in path more directly.

3. Restart Claude Code. Built-in `Read`, `Grep`, `Glob`, `WebFetch`, `WebSearch`, and (in `strict` mode) `Edit`/`Write` now exit with a helpful error pointing the agent at the `cave__*` equivalent. The harness retries with the suggested tool automatically.

### Kimi Code CLI (`~/.kimi-code/mcp.json` + `~/.kimi-code/config.toml`)

Kimi Code CLI supports `[[hooks]]` in `config.toml` with the same blocking contract as Claude Code (exit status `2` + stderr reason), and its hook stdin payload uses the same `tool_name` / `tool_input` fields — so the Claude redirect script works unmodified. There is no installer target yet; wire it manually:

1. Add the MCP server to `~/.kimi-code/mcp.json` (user level, or `.kimi-code/mcp.json` in a project):

   ```json
   {
     "mcpServers": {
       "cave-tools": {
         "command": "cave-tools",
         "args": ["mcp"]
       }
     }
   }
   ```

2. Register the redirect hook in `~/.kimi-code/config.toml`:

   ```toml
   [[hooks]]
   event = "PreToolUse"
   matcher = "Read|Grep|Glob|Edit|Write|WebFetch|WebSearch|Bash|ReadFile|WriteFile|read_file|write_file|search_replace|MultiEdit|list_dir|ListDir|web_fetch|web_search|run_terminal_cmd"
   command = "/home/you/.claude/hooks/cave-tools-redirect.sh"
   timeout = 3
   ```

   The mode flag is the same file as Claude Code (`$CLAUDE_CONFIG_DIR/.cave-tools-active`, default `~/.claude/.cave-tools-active`; missing = `enforce`).

3. Kimi Code CLI auto-loads generic user skills from `~/.agents/skills/` (shared across tools), kimi-specific skills from `~/.kimi-code/skills/`, and global instructions from `~/.kimi-code/AGENTS.md`. Drop the Cave Tools usage block into that `AGENTS.md` for always-on guidance.

### Grok Build CLI (`~/.grok/config.toml` + `~/.grok/hooks/`)

Grok supports native MCP, skills, project rules, and blocking `PreToolUse` hooks. Install the Grok target from this checkout:

```bash
pnpm run install:agents -- --agent grok --dry-run --verbose
pnpm run install:agents -- --agent grok
```

The installer writes:

- `[mcp_servers.cave-tools]` in `~/.grok/config.toml`
- `~/.grok/AGENTS.md` with the Cave Tools guidance block
- `~/.grok/skills/cave-tools/SKILL.md`
- `~/.grok/hooks/cave-tools.json` plus the small hook scripts it references

Grok ignores `SessionStart` stdout, so always-on guidance lives in `AGENTS.md` and the skill. The Grok hook only uses `SessionStart` for the side effect of writing the cave-tools mode flag, then uses `PreToolUse` to deny built-in `read_file`, `grep`, `list_dir`, `web_fetch`, and `web_search` with a JSON `deny` reason that points the model to the matching `cave__*` tool. In `strict` mode it also blocks `run_terminal_cmd` (background jobs and stream monitors excepted) and the built-in edit/write aliases until the target has been read via `cave__read`.

Verify after install:

```bash
grok mcp list
grok mcp doctor cave-tools
grok inspect
```

### opencode (`~/.config/opencode/`)

opencode has no Claude-style `hooks.json`, but it **does** have a native plugin system ([V2 docs](https://opencode.ai/v2/docs/build/plugins)). cave-tools installs the same shape as caveman:

| Piece | Path | Role |
|-------|------|------|
| MCP server | `opencode.json` → `mcp.servers.cave-tools` (V2, `codemode: false`) or `mcp.cave-tools` (V1) | Tools (`cave__read`, …) |
| Native plugin | `plugins/cave-tools/index.js` → `plugin.js` | Mode flag, per-turn reinforce, built-in redirect. V2 resolves a plugin directory only via `<dir>/server` or `<dir>/index` (ignores `package.json` `main`/`exports`), so `index.js` is required |
| Always-on rules | `AGENTS.md` (fenced block) | Base ruleset every session |
| Skill | `skills/cave-tools/SKILL.md` | Discoverable skill text |
| Slash command | `command/cave-tools.md` (and `commands/` if present) | `/cave-tools off\|hint\|enforce\|strict` |
| Mode flag | `.cave-tools-active` | Written by plugin on `session.created` |

Plugin hooks (OpenCode 2; V1 `server()` hooks still exported):

- `setup` / `session.created` → write mode flag (default `enforce`, overridable via `CAVE_TOOLS_MODE` or `~/.config/cave-tools/config.json`)
- `session.hook("prompt")` → parse `/cave-tools …` and natural-language on/off
- `session.hook("context")` and `tool.transform` → in V2 `enforce`/`strict`, hide native `read`/`edit`/`write`/`patch` before generation only when the corresponding Cave tool is registered. A native read is not blocked until that request actually offers `cave__read`, so an early turn before MCP connects is not a hard error. Image/PDF/SVG passthrough stays while native `read` is visible. Native fallback stays visible if its replacement is absent; `hint`/`off` do not filter tools.
- `session.hook("compaction")` → keep rules across compaction
- `tool.hook("execute.before")` → block built-in `read`/`grep`/`glob`/`list` in `enforce`/`strict` (throw with `cave__*` redirect); `strict` also requires an explicit target and prior `cave__read` before native edits. `bash` stays an escape hatch. V1 retains execution-time guards, not V2's pre-request filtering.
- `tool.hook("execute.after")` → shorten recognized V2 argument-validation errors without reflecting replacement code or argument values; preserve error status/type and unrelated failures.

Every single-file edit must include its target, even immediately after a read:

```json
{"file_path":"/absolute/project/file.ts","old_string":"before","new_string":"after"}
```

These are `cave__edit` arguments, not native `edit`'s `path`/`oldString`/`newString`.
The schema checks per-mode requirements and non-empty batches. A batch may omit
top-level `file_path` when every item supplies its own target; empty replacement
strings remain valid deletions. Batch operation fields belong inside `edits[]`,
not alongside it (`file_path` and `expected_hash` may be top-level defaults).
Targets are never inferred from conversation.

The installer writes an **absolute** plugin path. Relative `./plugins/cave-tools/plugin.js` fails when Orca remaps `OPENCODE_CONFIG_DIR` to `~/.config/orca/opencode-hooks/shared`.

Install:

```bash
pnpm run install:agents -- --agent opencode
```

What the installer writes into `~/.config/opencode/opencode.json` on OpenCode 2 (detected via `opencode --version` or an existing `mcp.servers`):

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "cave-tools": {
        "type": "local",
        "command": ["/path/to/cave-tools/blood/bin/cave-tools-blood", "mcp"],
        "disabled": false,
        "codemode": false
      }
    }
  },
  "plugin": ["/home/you/.config/opencode/plugins/cave-tools"]
}
```

`codemode: false` matters. OpenCode 2 defaults every MCP server to Code Mode, which hides its tools behind the `execute` JavaScript dispatcher (`tools["cave-tools"].cave__read(...)`) instead of the native tool list, so agents see built-in `read`/`grep`/`glob` first. `codemode` is ignored inside a V1-shaped `mcp.<name>` entry, hence the native `mcp.servers` shape. On OpenCode 1 the installer keeps the V1 shape (`mcp.cave-tools` with `enabled: true`).

Optional extra hard-deny via opencode `permission` (plugin already blocks in enforce/strict; this is belt-and-suspenders):

```json
"permission": {
  "read": "deny",
  "grep": "deny",
  "glob": "deny",
  "bash": "ask"
}
```

OpenCode 2's built-in `explore` subagent denies every tool except `read`/`glob`/`grep`/`webfetch`/`websearch`, so it can never reach cave-tools. Append allows for the read-only tools (agent rules append; last match wins):

```json
"agents": {
  "explore": {
    "permissions": [
      { "action": "cave-tools_cave__read", "resource": "*", "effect": "allow" },
      { "action": "cave-tools_cave__grep", "resource": "*", "effect": "allow" },
      { "action": "cave-tools_cave__find", "resource": "*", "effect": "allow" },
      { "action": "cave-tools_cave__ls", "resource": "*", "effect": "allow" }
    ]
  }
}
```

Uninstall strips MCP + plugin entry, plugin dir, skill, command, AGENTS fence, and the mode flag:

```bash
pnpm run remove:agents -- --agent opencode
```

Restart opencode after install so the plugin loads (V2 also auto-reloads on config changes). Verify: `plugin` array contains the absolute `.../plugins/cave-tools` directory, `index.js` + `plugin.js` exist inside it, `opencode.log` shows `loading plugin id=.../plugins/cave-tools entrypoint=.../index.js`, and a new session writes `~/.config/opencode/.cave-tools-active`.

### Edit invocation benchmark (opt-in)

```bash
pnpm run bench:edit-invocation --help
pnpm run bench:edit-invocation
# Smaller pilot:
pnpm run bench:edit-invocation --models opencode-go/mimo-v2.6-pro --profiles native-only,cave-only
```

This Linux live-model pilot runs MiMo 2.6 Pro, DeepSeek 4.1 Flash, and Muse 1.3
Contributor against native-only, mixed, and Cave-only tool profiles (nine trials
by default). It makes real model requests using normal OpenCode authentication
and creates labeled benchmark sessions in ordinary history. Fixtures, config,
and Cave state live in temporary directories; cleanup stops only processes the
benchmark starts. It never extracts credentials or directly accesses the live DB.
`--db` can select a separately authenticated benchmark DB through OpenCode itself.

JSONL output records correct-file completion, unexpected-change counts, edit
attempts/errors, first-edit success, observed argument validity, tokens, and
latency. Unknown values remain `null`; a matcher error is not called a schema
rejection. Pilot results are not proof of a general reliability or speed gain.
`pnpm test` runs deterministic parser/ownership tests, never these model calls.

### Antigravity 2.0 / Gemini CLI

Antigravity 2.0 (IDE and CLI) runs `PreToolUse` hooks from `~/.gemini/config/hooks.json`, a map of named groups. The installer adds a `cave-tools` group that runs the shared redirect script (copied to `~/.gemini/config/hooks/cave-tools-redirect.sh`) on `view_file`, `grep_search`, `find_by_name`, `list_dir`, `search_web`, `read_url_content`, plus `run_command` and the edit tools for `strict`. The script reads Antigravity's `toolCall {name, args}` input and answers with the flat `{"decision":"deny","reason":...}`. The mode comes from the Claude flag file (`~/.claude/.cave-tools-active`, default `enforce`). Other groups (e.g. `orca-status`) are left alone.

Antigravity CLI defaults every MCP tool to Ask, and a subagent may not be able to answer. The installer adds `mcp(cave-tools/<tool>)` to `permissions.allow` in `~/.gemini/antigravity-cli/settings.json` for the read-only tools only (read, grep, find, ls, status, compress, invalidate, bash_status, webfetch, websearch); the CLI syncs permissions to the IDE. Antigravity calls MCP tools through a generic `call_mcp_tool` dispatcher rather than as native tools.

- Add global rules at `~/.gemini/GEMINI.md` (Antigravity's native global rules — three-dot menu in the Agent chat → **+ Global** creates it) and/or the cross-tool `~/.gemini/AGENTS.md`.
- These files do **not** support `@file` imports — inline the rules directly. A bare `@RTK.md` line is silently ignored, so paste the actual content.
- Optionally disable the built-in `Read`/`Grep`/`Glob`/`Bash` in the IDE tool toggles so the model falls back to `cave__*`.
- Antigravity caches MCP tool schemas under `~/.gemini/antigravity*/mcp/cave-tools/*.json`. Installer does not write those cache files; Antigravity recreates them after it connects to the configured MCP server. Remover deletes the cache dirs so stale tools disappear after uninstall.

### ZCode

ZCode reads user-level instructions from `~/.zcode/AGENTS.md` and user-level skills from `~/.zcode/skills/<skill-name>/SKILL.md`. It can import MCP servers from the generic external-agent config at `~/.agents/mcp.json`.

The installer target `zcode` writes:

- `~/.agents/mcp.json` with `mcpServers.cave-tools`
- `~/.zcode/AGENTS.md` with the Cave Tools guidance block
- `~/.zcode/skills/cave-tools/SKILL.md` with a ZCode-compatible Cave Tools skill

After running `pnpm run install:agents -- --agent zcode`, open ZCode and import the MCP server once:

1. Open **Settings -> MCP Servers**.
2. Click **Import**.
3. Choose **Generic `.agents`**.
4. Select `cave-tools` and import it into the user or workspace scope.

ZCode stores imported servers in `~/.zcode/cli/config.json`. The installer updates the command there only when `cave-tools` is already imported; it never adds the first entry.

### Other MCP clients

Cursor and Kiro expose tool toggles in their UI rather than a deny config — disable the built-in `Read`/`Grep`/`Glob`/`Bash` there and rely on the instruction block to point the model at `cave__*`.


## Tool Examples

Read a file:

```json
{ "file_path": "/absolute/path/to/file.ts", "offset": 1, "limit": 200 }
```

Search file contents:

```json
{ "pattern": "createServer", "path": "/repo", "glob": "*.ts", "limit": 50 }
```

Find files:

```json
{ "pattern": "**/*.test.ts", "path": "/repo", "limit": 100 }
```

List a directory:

```json
{ "path": "/repo/src", "limit": 100 }
```

Run a shell command:

```json
{
  "command": "git diff --stat",
  "description": "Show git diff stats",
  "timeout": 120000
}
```

Allow a command to fail without returning an MCP tool error:

```json
{
  "command": "test -f build.gradle && sed -n '1,80p' build.gradle",
  "description": "Read Gradle file if present",
  "allowFailure": true
}
```

When `allowFailure` is omitted or `false`, non-zero exits still return `isError: true`. Failure output includes original command, executed command, exit code, stderr, and stdout when available.

Invalidate cache after edits:

```json
{ "file_paths": ["/absolute/path/to/file.ts"] }
```

## Testing

```bash
pnpm test                  # test.mjs + all dedicated regression scripts
pnpm test:reliability      # only the dedicated regression scripts
node scripts/run-tests.mjs --bin /path/to/binary   # test another build
node scripts/run-tests.mjs --list
```

Neither command builds anything. Suites that drive the tools run once for each built binary (`blood/bin`, `go/bin`), so rebuild first or name a build with `--bin`. The installer suites always use the binaries in the checkout and need the Go one. The Go and Blood unit tests are separate: `go test ./...` in `go/` and `blood test` in `blood/cave`. `scripts/run-tests.mjs` runs children sequentially and gives every child its own `CAVE_TOOLS_DATA_DIR` and `CLAUDE_CONFIG_DIR` inside one private `mkdtemp` root (`/tmp/opencode` on Linux, system temp elsewhere). It also sets `CAVE_TOOLS_DAEMON=0` and removes only that root on exit, so tests never write to a live cache, logs, jobs, or `~/.claude` read registry. A missing listed script or any child failure stops the run and propagates the exit code.

## Requirements

- Node.js 20+
- `pnpm` for development
- The Blood runtime searches with its own built-in `bgrep` and `bfd` and needs no `rg` or `fd`. `CAVE_TOOLS_SEARCH=external` makes it use the CLIs below, as Go does.
- Search CLIs resolve in order: user `PATH` (`rg`, `fd` / Debian `fdfind`) → downloaded cache (`~/.local/share/cave-tools/bin`) → Node walker for `cave__find`. `cave__grep` needs `rg`.
- Optional: `rtk` for command rewriting in `cave__bash`
- `cave-tools bins` (or `pnpm run install:agents`) downloads pinned `rg` 15.1.0 and `fd` 10.3.0 when PATH misses them

## Relationship To Caveman Code

Cave Tools is a fork/extraction of the tool layer from [Caveman Code](https://github.com/JuliusBrussee/caveman-code). It does not implement subagents, memory, editing, planning, or the TUI — only MCP tools other agents can call.

Use Caveman Code if you want the full coding agent. Use Cave Tools if you want the optimized drop-in replacement tools inside Claude Code, Gemini CLI, Antigravity, Kiro CLI, Cursor, opencode, Codex, Grok, or another MCP client.

## License

MIT © groobybugs <groobybugs299@hotmail.com>. Forked from [caveman-code](https://github.com/JuliusBrussee/caveman-code).
