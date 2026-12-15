# Integration guidance profiles (P1 design)

Status: audit **verified** 2026-12-15 against `ab12542`. The single-source design, migration, compact example, and acceptance tests below are **proposed**; no renderer exists yet.

## Verified guidance drift (current repo)

| Drift | Evidence (file:line) |
|---|---|
| Hidden MCP helpers advertised as routine use | Default `standard` hides `cave__configure`/`cave__compress`/`cave__status` (`README.md:152-158`, `src/profile.ts:1-5`), yet guidance tells agents to call them (`README.md:302-303`, `AGENTS.md:18-20`, `claude/skills/cave-tools/SKILL.md:49-50`, `scripts/install-agent-instructions.mjs:45-46,76-77`) without a CLI fallback. |
| Claude native-filter failure wording conflicts | `README.md:198` says completed nonzero results can be filtered; `SKILL.md:33` and `src/cli.ts:32` say "successful commands only". Verified: hook accepts completed nonzero output and only skips interrupted/image/background (`claude/hooks/cave-tools-bash-filter.js:41-50`), and skip reasons are env/mode/wrapped/size (`claude/hooks/cave-tools-config.js:338-346`); OpenCode comment confirms nonzero filtering (`src/plugins/opencode/plugin.js:516`). |
| Other-host shell route differs by surface | `SKILL.md:34` and installer generic block (`scripts/install-agent-instructions.mjs:37`) say use `cave__bash` with CLI fallback; `AGENTS.md:11` also recommends `cave__bash` on unfiltered hosts; `CLAUDE.md:6` says prefix `rtk` on other hosts; extra-rules summary (`README.md:87`) omits the host condition in `rules/cave-discipline.md:6`. |
| Cursor CLI gets no base guidance | `README.md:639` says Cursor relies on the instruction block, but installer only adds MCP + job hooks (`scripts/install-agent-instructions.mjs:1408-1411`); Cursor rules are written only for optional discipline under `--with-extra-rules` (`:1776-1801`), never the base block (`:29-49`). |
| Jobs guidance disagrees on capability and controls | `src/cli.ts:33` omits host notifications; `README.md:297`, `AGENTS.md:12`, `CLAUDE.md:152`, `SKILL.md:35-40` vary in detail. Claude Tasks exist only in the Go server (`docs/mcp-extensions-plan.md:3,7`, `go/internal/server/tasks.go:30,49-51`), but TS is default (`docs/go-port.md:32-34`, `src/impl-switch.ts:5-6,64-65`), TS MCP advertises only tools (`src/index.ts:25-29`), and the installer launcher pins `mcp` to TS (`scripts/install-agent-instructions.mjs:895-910,979-983`). |
| Same prose is hand-copied in many places | `README.md:290-313`, `AGENTS.md:11-20`, `CLAUDE.md:151-164`, `SKILL.md:29-52`, installer blocks (`scripts/install-agent-instructions.mjs:29-80,168-208`), `src/cli.ts:23-49`, `src/plugins/opencode/plugin.js:99-116`, `rules/cave-tools-kiro.md:26-29`, `rules/cave-tools-hermes.md:19-25`. Tests only sync Claude compact/fallback (`test.mjs:2823-2848`) and regex-ban stale phrases (`test.mjs:4097-4115`). |

## Proposed P1: one source, five host profiles

**Proposed** source `src/guidance/profiles.ts` (or JSON + typed loader) owns typed records `{host, shell, jobs, notifications, capabilities, fallbacks, compact}` and one `render(host, mode)` consumed by installer blocks/pointers, `SKILL.md` compact/fallback, OpenCode reinforcement, `cave-tools init`, and README snippets. Hand-copied blocks become pointers or generated output.

| Profile | Shell route | Jobs / notifications | Capability fallback |
|---|---|---|---|
| Codex | `cave__bash` (native output unfiltered); CLI `cave-tools bash -- '<cmd>'` if MCP down | `cave__bash_start`; async PostToolUse drains <=9m (`scripts/codex-job-notify.mjs:14-15`), UserPromptSubmit recovery (`:151-158`), no idle wake (`scripts/install-agent-instructions.mjs:486-518`) | Notification off/absent or wait ends -> poll `cave__bash_status {wait:60}`; `CAVE_TOOLS_JOB_NOTIFY=off` / `=failures`; `cave-tools jobs` if MCP down; hidden helpers via CLI |
| Claude Code | Native Bash default filtered PostToolUse (`claude/hooks/hooks.json:66-77`); `cave__bash` for RTK/failure guarantee; CLI fallback if MCP down | Tasks only on Go server with Tasks declared and `CAVE_TOOLS_TASKS!=0`; default TS path has no Tasks -> durable `cave__bash_start` + poll; stop `cave__bash_stop`; native background only for streams | No Tasks/notification -> poll status `wait<=60`; `CAVE_TOOLS_TASKS=0`; in-process task 1h/server-exit limit (`SKILL.md:36`); hidden helpers via `cave-tools status` |
| OpenCode | Native shell default filtered after completion (`src/plugins/opencode/plugin.js:667,746`); `cave__bash` for RTK/failure; CLI fallback if MCP down | Plugin records `cave__bash_start` and injects summaries next request/context (`plugin.js:638,714`; wait 0 at `:605`), no blocking wait | Plugin missing/off -> poll status; `CAVE_TOOLS_JOB_NOTIFY=off` / failures; early request before MCP connects keeps native fallback (`README.md:501-503`); hidden helpers via CLI |
| Cursor CLI | `cave__bash` (native output unfiltered); CLI `cave-tools bash -- '<cmd>'` if MCP down | Hooks register `MCP:cave__bash_start` and drain on postToolUse/sessionStart with wait 0 (`scripts/cursor-job-notify.mjs:129-158`; installer `scripts/install-agent-instructions.mjs:1653-1662`) | Hooks absent/disabled -> poll status; no idle wake; P1 adds base rules file; `cave-tools jobs` fallback; hidden helpers via CLI |
| Generic | `cave__bash`; CLI fallback if MCP down; native only for interactive/streaming; built-ins if Cave unavailable | No host notification by default -> poll status `wait<=60`, stop; `cave-tools jobs` | No Tasks assumption; hidden helpers via CLI (`cave-tools status`, `cave-tools tool status`) or `CAVE_TOOLS_PROFILE=full`; wait for MCP init then fallback |

### Compact example (proposed)

Template (host fields interpolated; cap at 900 bytes, matching the current Claude budget test):

```
Prefer cave__* over built-ins. Shell: {shell}; if MCP is down use {cli}. Long jobs: cave__bash_start;
{jobs}; poll cave__bash_status(wait<=60s) if blocked/unnotified; stop cave__bash_stop; never sleep-poll.
For savings/budgets use cave-tools status; never assume unlisted MCP helpers. Read before edit; line-range
after cave__read line_numbers=true; cave__invalidate after outside edits.
```

Rendered `cursor-cli` sample:

```
Prefer cave__* over built-ins. Shell: cave__bash (native output unfiltered); if MCP is down use cave-tools bash -- '<cmd>'. Long jobs: cave__bash_start;
postToolUse/sessionStart notify on next turn/context, no idle wake; poll cave__bash_status(wait<=60s) if blocked/unnotified;
stop cave__bash_stop; never sleep-poll. For savings/budgets use cave-tools status; never assume unlisted MCP helpers.
Read before edit; line-range after cave__read line_numbers=true; cave__invalidate after outside edits.
```

## Migration (proposed)

1. Add source + renderer + golden snapshots for the five profiles and modes.
2. Replace installer blocks/pointers (`scripts/install-agent-instructions.mjs:29-80,168-208`), rules files, `src/cli.ts:23-49`, `src/plugins/opencode/plugin.js:99-116`, and `claude/skills/cave-tools/SKILL.md` with rendered output.
3. Install a Cursor base rules file (for example `~/.cursor/rules/cave-tools.mdc`, alwaysApply) independently of `--with-extra-rules`; keep job hooks separate.
4. Remove hidden-helper instructions from base guidance; route to `cave-tools status`/`cave-tools tool status` or state `CAVE_TOOLS_PROFILE=full` is required. Label Claude Tasks Go-server-only; keep poll fallback.
5. Replace README/AGENTS/CLAUDE examples with generated pointers or alignment-tested snippets; delete the hand-maintained `fallbackRuleset` copy.

## Acceptance tests (proposed; none run for the unimplemented P1 renderer)

- `test-guidance-matrix` (`scripts/test-guidance-profiles.mjs`): asserts each host's shell route, jobs/notify route, and capability fallback; asserts `cave__compress`/`cave__status`/`cave__configure` never appear in standard guidance.
- `test-guidance-compact-sync`: renders every host×mode block; byte length <=900; matches Claude `buildRuleset` and installer/plugin snapshots; rejects stale phrases.
- `test-guidance-install-fixtures`: extend isolated-HOME installer tests (`scripts/test-cursor-job-install.mjs`, `scripts/test-codex-job-notify.mjs`, `scripts/test-opencode-jobs.mjs`) to assert Cursor gets base rules, idempotent install, owned-only uninstall, and no live config touched.
- `test-guidance-claims`: verifies cited behavior (filter skip path, Codex 9m/600s, Cursor wait 0, TS `mcp` route keeps Tasks off, hidden profile set) against code.
