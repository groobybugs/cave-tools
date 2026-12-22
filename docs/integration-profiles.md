# Integration guidance profiles

Status: **implemented** for the P1 renderer, installer integration, Cursor base rules, doctor audit, and docs sync (verified 2026-12-15 against the current tree, base main `599e614` plus this docs-sync change). The audit table below is the historical **pre-v2 baseline** verified against `ab12542`; it is kept as a record and is not the current state.

## Pre-v2 baseline audit (historical)

| Drift | Evidence (file:line) |
|---|---|
| Hidden MCP helpers advertised as routine use | Default `standard` hides `cave__configure`/`cave__compress`/`cave__status` (`README.md:152-158`, `src/profile.ts:1-5`), yet guidance tells agents to call them (`README.md:302-303`, `AGENTS.md:18-20`, `claude/skills/cave-tools/SKILL.md:49-50`, `scripts/install-agent-instructions.mjs:45-46,76-77`) without a CLI fallback. |
| Claude native-filter failure wording conflicts | `README.md:198` says completed nonzero results can be filtered; `SKILL.md:33` and `src/cli.ts:32` say "successful commands only". Verified: hook accepts completed nonzero output and only skips interrupted/image/background (`claude/hooks/cave-tools-bash-filter.js:41-50`), and skip reasons are env/mode/wrapped/size (`claude/hooks/cave-tools-config.js:338-346`); OpenCode comment confirms nonzero filtering (`src/plugins/opencode/plugin.js:516`). |
| Other-host shell route differs by surface | `SKILL.md:34` and installer generic block (`scripts/install-agent-instructions.mjs:37`) say use `cave__bash` with CLI fallback; `AGENTS.md:11` also recommends `cave__bash` on unfiltered hosts; `CLAUDE.md:6` says prefix `rtk` on other hosts; extra-rules summary (`README.md:87`) omits the host condition in `rules/cave-discipline.md:6`. |
| Cursor CLI gets no base guidance | `README.md:639` says Cursor relies on the instruction block, but installer only adds MCP + job hooks (`scripts/install-agent-instructions.mjs:1408-1411`); Cursor rules are written only for optional discipline under `--with-extra-rules` (`:1776-1801`), never the base block (`:29-49`). |
| Jobs guidance disagrees on capability and controls | `src/cli.ts:33` omits host notifications; `README.md:297`, `AGENTS.md:12`, `CLAUDE.md:152`, `SKILL.md:35-40` vary in detail. Claude Tasks exist only in the Go server (`docs/mcp-extensions-plan.md:3,7`, `go/internal/server/tasks.go:30,49-51`), but TS is default (`docs/go-port.md:32-34`, `src/impl-switch.ts:5-6,64-65`), TS MCP advertises only tools (`src/index.ts:25-29`), and the installer launcher pins `mcp` to TS (`scripts/install-agent-instructions.mjs:895-910,979-983`). |
| Same prose is hand-copied in many places | `README.md:290-313`, `AGENTS.md:11-20`, `CLAUDE.md:151-164`, `SKILL.md:29-52`, installer blocks (`scripts/install-agent-instructions.mjs:29-80,168-208`), `src/cli.ts:23-49`, `src/plugins/opencode/plugin.js:99-116`, `rules/cave-tools-kiro.md:26-29`, `rules/cave-tools-hermes.md:19-25`. Tests only sync Claude compact/fallback (`test.mjs:2823-2848`) and regex-ban stale phrases (`test.mjs:4097-4115`). |

## Implemented P1: one source, host profiles

`scripts/guidance-profiles.mjs` is the single source for installer guidance. It exports:

- `renderGuidance(host)` for `generic`, `codex`, `claude`, `opencode`, `cursor` installer hosts, plus the `repo` profile used for the repository docs. Each returns the `<!-- cave-tools-begin -->` / `<!-- cave-tools-end -->` block consumed by the installer and doctor.
- `renderGuidanceBody(host)` for docs blocks that supply their own outer markers.
- `renderClaudeCompact(mode)` for `off`, `hint`, `enforce`, and `strict`.

The typed `src/guidance/profiles.ts` loader (or JSON+typed-record source) from the original P1 proposal is **not implemented**; the source is the runtime `.mjs` profile map above.

| Profile | Shell route | Jobs / notifications | Capability fallback |
|---|---|---|---|
| Codex | `cave__bash` (native output unfiltered) for sequential waits (`timeout<=600s`); `cave__bash_start` for parallel/durable jobs; native background running `cave-tools bash -- '<cmd>'` when host has reactive idle wake; CLI fallback if MCP down | `cave__bash_start`; async PostToolUse drains <=9m, UserPromptSubmit recovery on next prompt, MCP piggyback on next `cave__*` call for >9m/misses, bounded redacted output tails, no idle wake by default | Notification off/absent or wait ends -> poll `cave__bash_status` (`wait<=300s`, MCP `notifications/progress` keepalive); `CAVE_TOOLS_JOB_NOTIFY=off|failures`; `CAVE_TOOLS_JOB_NOTIFY_OUTPUT=off|failures` (default all); `CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`; opt-in Orca wake `CAVE_TOOLS_ORCA_NOTIFY=1`; `cave-tools jobs` if MCP down; hidden helpers via CLI |
| Claude Code | Native Bash default filtered PostToolUse (`claude/hooks/hooks.json:66-77`); `cave__bash` for RTK/failure guarantee and sequential waits (`timeout<=600s`); `cave__bash_start` for parallel/durable jobs; native background + `cave-tools bash -- '<cmd>'` for reactive idle wake + compressed output; CLI fallback if MCP down | Tasks only on Go server with Tasks declared and `CAVE_TOOLS_TASKS!=0`; default TS path has no Tasks -> durable `cave__bash_start`; piggyback next `cave__*` (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`); stop `cave__bash_stop` | No Tasks/notification -> poll status `wait<=300s` + MCP `notifications/progress` keepalive; `CAVE_TOOLS_TASKS=0`; in-process task 1h/server-exit limit (`SKILL.md:36`); opt-in Orca wake `CAVE_TOOLS_ORCA_NOTIFY=1`; hidden helpers via `cave-tools status` |
| OpenCode | Native shell default filtered after completion; `cave__bash` for RTK/failure and sequential waits (`timeout<=600s`); `cave__bash_start` for parallel/durable jobs; native background running `cave-tools bash -- '<cmd>'`; CLI fallback if MCP down | Plugin records `cave__bash_start`; V1 injects summaries next request/context (`wait 0`), V2 adds active idle wake via `session.synthetic`; piggyback next `cave__*` (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`); bounded redacted output tails; no blocking wait | Plugin missing/off -> poll status `wait<=300s` + MCP `notifications/progress` keepalive; `CAVE_TOOLS_JOB_NOTIFY=off|failures`, `CAVE_TOOLS_JOB_NOTIFY_OUTPUT=off|failures` (default all); early request before MCP connects keeps native fallback; hidden helpers via CLI |
| Cursor CLI | `cave__bash` (native output unfiltered) for sequential waits (`timeout<=600s`); `cave__bash_start` for parallel/durable jobs; native background running `cave-tools bash -- '<cmd>'` when host has reactive idle wake; CLI fallback if MCP down | Hooks register `MCP:cave__bash_start` and drain on postToolUse/beforeSubmitPrompt/sessionStart with wait 0; piggyback next `cave__*` (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`); bounded redacted output tails; no idle wake by default | Hooks absent/disabled -> poll status `wait<=300s` + MCP `notifications/progress` keepalive; no idle wake; `CAVE_TOOLS_JOB_NOTIFY=off|failures`, `CAVE_TOOLS_JOB_NOTIFY_OUTPUT=off|failures` (default all); opt-in Orca wake `CAVE_TOOLS_ORCA_NOTIFY=1`; base rules file installed by `installCursorRules`; `cave-tools jobs` fallback; hidden helpers via CLI |
| Generic | `cave__bash` for sequential waits (`timeout<=600s`); `cave__bash_start` for parallel/durable jobs; reactive native background shell running `cave-tools bash -- '<cmd>'` (native idle wake + compressed output); CLI fallback if MCP down; native only for interactive/streaming; built-ins if Cave unavailable | No host hooks; MCP piggyback completions on next `cave__*` call (`CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0`); opt-in Orca idle-wake bridge `CAVE_TOOLS_ORCA_NOTIFY=1`; poll status `wait<=300s` + MCP `notifications/progress` keepalive; stop `cave__bash_stop`; `cave-tools jobs` | No Tasks assumption; hidden helpers via CLI (`cave-tools status`, `cave-tools tool status`) or `CAVE_TOOLS_PROFILE=full`; wait for MCP init then fallback |

Installer and surrounding wiring:

- `scripts/install-agent-instructions.mjs` imports `renderGuidance` and renders the blocks for generic/Gemini, Codex, Claude, OpenCode, and Cursor (`CAVE_TOOLS_BLOCK`, `CODEX_CAVE_TOOLS_BLOCK`, `CLAUDE_CAVE_TOOLS_BLOCK`, `OPENCODE_CAVE_TOOLS_BLOCK`, `CURSOR_CAVE_TOOLS_BLOCK`). Cursor job hooks remain installed separately by `installCursorHooks`.
- `scripts/cursor-rule.mjs` provides `buildManagedCursorRule`, `isOwnedUnmodifiedCursorRule`, and `isLegacyCursorDisciplineRule`. `installCursorRules` always installs `~/.cursor/rules/cave-tools.mdc` (`alwaysApply: true`) with the rendered Cursor block; `--with-extra-rules` adds the separate discipline rule.
- `scripts/sync-guidance-docs.mjs` rewrites only the marked regions in `README.md`, `AGENTS.md`, and `CLAUDE.md` from `renderGuidanceBody`, with `--check` for drift detection. `pnpm run docs:guidance` runs it.
- `scripts/doctor.mjs` imports `renderGuidance` and stays read-only. `checkGuidance` compares installed managed blocks with the rendered host block; `checkHidden` scans managed blocks for hidden helpers (`HIDDEN_RE`). `--fix` is **not implemented** and is explicitly rejected by the doctor CLI.
- Kiro and Hermes rules (`rules/cave-tools-kiro.md`, `rules/cave-tools-hermes.md`) remain hand-maintained files read by `installKiroRules` and `installHermes`; their hidden-helper rows were removed and they carry one CLI-only fallback line. They are **not generated** from `renderGuidance`.
- `claude/skills/cave-tools/SKILL.md` compact block is checked against `renderClaudeCompact`, and the standalone hook's `fallbackRuleset` is checked against the renderer by tests; the hook's fallback string has **not** been deleted (it remains standalone with no repo imports). `src/cli.ts` `CAVE_INSTRUCTIONS` and `src/plugins/opencode/plugin.js` reinforcement strings remain hand-maintained and were **not** migrated to the renderer in this change.

## Migration status

Implemented:

1. Host profile renderer and compact renderer in `scripts/guidance-profiles.mjs`, with matrix assertions in `scripts/test-guidance-profiles.mjs` (no separate golden snapshot files).
2. Installer blocks for generic/Codex/Claude/OpenCode and Cursor use the renderer; Cursor base rules installed independently of `--with-extra-rules`.
3. Hidden-helper instructions removed from rendered profiles, `README.md` agent guidance, `AGENTS.md`, the `CLAUDE.md` cave-tools block, `rules/cave-tools-kiro.md`, and `rules/cave-tools-hermes.md`; CLI-only fallback guidance retained.
4. `README.md`, `AGENTS.md`, and `CLAUDE.md` guidance regions are generated/checked by `scripts/sync-guidance-docs.mjs` and the drift test in `scripts/test-guidance-profiles.mjs`.
5. `scripts/doctor.mjs` audits guidance freshness and hidden helpers in managed blocks without writes.

Not implemented:

- Typed `src/guidance/profiles.ts` loader and typed profile records.
- `doctor --fix`.
- Renderer generation for Kiro/Hermes rule files, `src/cli.ts` `CAVE_INSTRUCTIONS`, OpenCode plugin reinforcement strings, installer pointer blocks, and deletion of the standalone hook's `fallbackRuleset` copy.
- Later phases `P4-P6`: no implementation exists in this tree.

## Job notification details

- Shell job routing: sequential waits without parallel work use `cave__bash` (`timeout<=600s`) instead of polling; parallel or durable jobs use `cave__bash_start`; on hosts with reactive native background shell, `cave-tools bash -- '<cmd>'` in native background gives native idle wake/completion plus compressed output. Poll `cave__bash_status` with `wait<=300s`; the server sends MCP `notifications/progress` keepalives during the wait.
- Notification summaries include a bounded, secret-redacted log output tail so agents usually avoid a follow-up `cave__bash_status` call. `CAVE_TOOLS_JOB_NOTIFY_OUTPUT=off|failures` controls the tail (`off` omits it, `failures` includes it only for failed jobs; default `all`).
- MCP piggyback reports completed jobs on the next `cave__*` tool call for hosts without native hooks (Antigravity, Gemini CLI, Grok, Codex >9m, Cursor, etc.). `CAVE_TOOLS_JOB_PIGGYBACK=auto|1|0` controls it (`auto` default: enable where no native hook is present; `1` always; `0` off). It is next-call delivery, not an idle wake.
- Opt-in Orca idle wake: `CAVE_TOOLS_ORCA_NOTIFY=1` bridges completed-job notifications to Orca's idle wake. Off by default; delivery remains best-effort.
- OpenCode V2 registers an active idle-wake watcher that drains completed jobs and wakes the session through `session.synthetic`; V1 remains next-context drain via `experimental.chat.system.transform`.
- Cursor CLI uses `postToolUse`, `beforeSubmitPrompt`, and `sessionStart` hooks to register or recover completions; there is no idle wake.
- With `CAVE_TOOLS_DAEMON=1`, `tasks/cancel` propagates cancellation to the daemon process group.

## Acceptance tests (implemented)

- `scripts/test-guidance-profiles.mjs`: host profile matrix (shell route, jobs/notify route, capability fallback, hidden-helper ban), installer wiring assertions, Claude compact/fallback parity with `claude/hooks/cave-tools-config.js`, docs generated-region drift (`sync-guidance-docs.mjs --check`), and hidden-helper scan of the agent-facing docs/rules text.
- `scripts/test-doctor.mjs`: isolated-HOME doctor fixture tests, including stale hidden-helper references reported only from managed blocks, unreadable/unsupported state handling, installer -> doctor healthy roundtrip across hosts, read-only snapshots, and rejection of `--fix`.
- `scripts/test-cursor-job-install.mjs`: Cursor base rule fresh install/frontmatter/idempotence, optional discipline, dry-run upgrade of an owned unmodified rule, owned-only uninstall, legacy discipline handling, and preservation of unrelated/user-modified/symlink paths.
- `scripts/test-opencode-jobs.mjs`: OpenCode profile shell/jobs/CLI routing matches the plugin shell/jobs/CLI policy, including `wait<=300s`, sequential `cave__bash` vs `cave__bash_start`, MCP piggyback, and the 900-byte healthy guidance budget.
