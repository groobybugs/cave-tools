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
| Codex | `cave__bash` (native output unfiltered); CLI `cave-tools bash -- '<cmd>'` if MCP down | `cave__bash_start`; async PostToolUse drains <=9m (`scripts/codex-job-notify.mjs:14-15`), UserPromptSubmit recovery (`:151-158`), no idle wake (`scripts/install-agent-instructions.mjs:486-518`) | Notification off/absent or wait ends -> poll `cave__bash_status {wait:60}`; `CAVE_TOOLS_JOB_NOTIFY=off` / `=failures`; `cave-tools jobs` if MCP down; hidden helpers via CLI |
| Claude Code | Native Bash default filtered PostToolUse (`claude/hooks/hooks.json:66-77`); `cave__bash` for RTK/failure guarantee; CLI fallback if MCP down | Tasks only on Go server with Tasks declared and `CAVE_TOOLS_TASKS!=0`; default TS path has no Tasks -> durable `cave__bash_start` + poll; stop `cave__bash_stop`; native background only for streams | No Tasks/notification -> poll status `wait<=60`; `CAVE_TOOLS_TASKS=0`; in-process task 1h/server-exit limit (`SKILL.md:36`); hidden helpers via `cave-tools status` |
| OpenCode | Native shell default filtered after completion (`src/plugins/opencode/plugin.js:667,746`); `cave__bash` for RTK/failure; CLI fallback if MCP down | Plugin records `cave__bash_start` and injects summaries next request/context (`plugin.js:638,714`; wait 0 at `:605`), no blocking wait | Plugin missing/off -> poll status; `CAVE_TOOLS_JOB_NOTIFY=off` / failures; early request before MCP connects keeps native fallback (`README.md:501-503`); hidden helpers via CLI |
| Cursor CLI | `cave__bash` (native output unfiltered); CLI `cave-tools bash -- '<cmd>'` if MCP down | Hooks register `MCP:cave__bash_start` and drain on postToolUse/sessionStart with wait 0 (`scripts/cursor-job-notify.mjs:129-158`; installer `scripts/install-agent-instructions.mjs:1653-1662`) | Hooks absent/disabled -> poll status; no idle wake; base rules file installed by `installCursorRules`; `cave-tools jobs` fallback; hidden helpers via CLI |
| Generic | `cave__bash`; CLI fallback if MCP down; native only for interactive/streaming; built-ins if Cave unavailable | No host notification by default -> poll status `wait<=60`, stop; `cave-tools jobs` | No Tasks assumption; hidden helpers via CLI (`cave-tools status`, `cave-tools tool status`) or `CAVE_TOOLS_PROFILE=full`; wait for MCP init then fallback |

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

## Acceptance tests (implemented)

- `scripts/test-guidance-profiles.mjs`: host profile matrix (shell route, jobs/notify route, capability fallback, hidden-helper ban), installer wiring assertions, Claude compact/fallback parity with `claude/hooks/cave-tools-config.js`, docs generated-region drift (`sync-guidance-docs.mjs --check`), and hidden-helper scan of the agent-facing docs/rules text.
- `scripts/test-doctor.mjs`: isolated-HOME doctor fixture tests, including stale hidden-helper references reported only from managed blocks, unreadable/unsupported state handling, installer -> doctor healthy roundtrip across hosts, read-only snapshots, and rejection of `--fix`.
- `scripts/test-cursor-job-install.mjs`: Cursor base rule fresh install/frontmatter/idempotence, optional discipline, dry-run upgrade of an owned unmodified rule, owned-only uninstall, legacy discipline handling, and preservation of unrelated/user-modified/symlink paths.
- `scripts/test-opencode-jobs.mjs`: OpenCode profile shell/jobs/CLI routing matches the plugin shell/jobs/CLI policy.
