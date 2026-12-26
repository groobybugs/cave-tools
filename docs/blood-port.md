# Blood port contract

`blood/cave` is the Blood port of the Go implementation in `go/`. The Go code is the
reference: same argv, stdin, env, database and files must give the same stdout,
stderr, exit code, JSON-RPC messages and side effects. Go stays in the tree as the
fallback, so a behaviour change must be made in both.

## Status

Complete since 0.8.0: CLI, MCP server, daemon, background jobs, statistics, hooks'
commands and all tools. `doctor` is a Node script
(`scripts/doctor.mjs`) that the launcher runs for both binaries. Linux x86-64 is the
tested platform; macOS code paths exist but are untested, and Windows stays on Go.

## Build, install, go back

Needs the Blood 0.0.23 compiler (https://github.com/anomalyco/blood) in `BLOOD_BIN`,
on `PATH` or at `~/.local/blood/blood`. HTTPS requests need `curl` at run time.

    scripts/build-blood.sh              # writes blood/bin/cave-tools-blood
    ./install.sh --all                  # Blood when that binary works
    ./install.sh --all --impl go        # back to Go

Restart the agents after either install. The build replaces the binary by rename, so
running servers keep working on the old file until they restart. If the compiler says
"cannot read safe package tree", run `blood pkg fetch` in `blood/cave`. Its build
cache, `~/.cache/blood/objs`, can grow to several GB and is safe to delete.

The version is in `package.json`, `blood/cave/src/main.blood`,
`go/cmd/cave-tools-go/main.go` and the metric fallbacks (`src/plugins/opencode/job-notify.mjs` and `call_metrics` in Go and Blood).

## Accepted differences from Go

- `cave__grep` and `cave__find` use `bgrep` and `bfd`, copied from the Blood
  repository into `blood/cave/src/search` (MIT; changes in its `NOTICE.md`).
  `CAVE_TOOLS_SEARCH=external` uses the installed `rg` and `fd` instead.
  - Results from several files can come in another order.
  - The regex `(?!a)` is accepted, and the error text for `(?` differs.
- `status` prints one more line, naming the search in use.
- `--version` prints `cave-tools-blood`, and call metrics have `runtime: "blood"`.
- `NO_PROXY` host names with Unicode compatibility characters are not normalized.

## Layout

One package, `cave`. Namespaces and folders mirror `go/internal`:
`go/internal/<pkg>/<file>.go` becomes `blood/cave/src/<pkg>/<file>.blood` in
`namespace cave.<pkg>` (`go/internal/tools/<tool>` becomes `cave.tools.<tool>`).
`src/main.blood` is the entry point (`cave.main`).

- Exported Go names become `pub` snake_case functions and PascalCase types with the
  same words: `compression.TruncateLines` is `cave.compression.truncate_lines`.
  Keep parameter order. Callers in other lanes rely on this rule.
- Go `context.Context` parameters become `ctx: cave.runtime.CallContext` when the
  function reads cwd, env, session or cancellation. Drop the parameter otherwise.
- Go `map[string]any` tool arguments and other dynamic JSON are `std.json.Value`.
- Go `(T, error)` becomes `fails`. Error text is part of the contract.
- Strings that Go counts in UTF-16 units, runes or bytes must be counted the same way.

## Rules

- Only the `Dep`s already in `package.blood` (bsqlite, regex, brotli) and `std`.
- No Blood TLS or `std.crypto` for network traffic: Blood documents its TLS as
  unaudited. HTTPS goes through the system `curl` executable, with secrets passed
  on stdin (`--config -`), never in argv.
- Linux and macOS code paths. Windows stays on Go.
- No stubs that pretend to work. A gap is written down in the lane's report.
- Never read or write the developer's real data directory or `~/.claude` in tests:
  set `HOME`, `CAVE_TOOLS_DATA_DIR`, `CLAUDE_CONFIG_DIR` to temp dirs and
  `CAVE_TOOLS_DAEMON=0`.

## Shared state

Blood has no mutable globals. State that Go keeps in package variables lives in a
`pub shareable service` in the same package, whose `Live` layer owns one
`Shared<Mutex<T>>`. `main` provides every layer once; functions that touch the state
declare it in `needs`. The service must be `shareable` or it cannot be used from
`fork` and `par_for`. This compiles on 0.0.19 and counts correctly from 8 parallel tasks:

    pub shareable service State { fn bump(key: str) -> i64 }

    pub layer State.Live(): State {
        let cell: std.sync.Shared<std.sync.Mutex<Counters>> = std.sync.Shared.new_mutex<Counters>(Counters {});
        fn bump(key: str) -> i64 {
            std.sync.Shared.with_mutex<Counters, i64>(cell, |mut c: Counters| { c.total += 1; c.total })
        }
    }

A `fork` result is linear: consume it with `std.tasks.Task.join` or `join_ok`.

Compiled regexes are shared state too. `cave.jsre.compile` costs about 170 us per
pattern (Go: 5 us) while matching is fast, so never compile inside a function that
runs per call: compile each pattern once, on first use, inside the package's service.

A probe file may hold only `main`; put the probe's other code in
`src/<pkg>/<name>_probe.blood`.

## Tool modules

Each tool lives in `src/tools/<tool>/`, namespace `cave.tools.<tool>`, with `<tool>`
spelled as its Go package directory. It exposes exactly two entry points, which the
server, daemon and CLI call through a `match` on the tool name:

    pub fn definition() -> cave.types.ToolDefinition
    pub fn handle(ctx: cave.runtime.CallContext, args: std.json.Value) -> cave.types.ToolResult
        needs { ... } fails { cave.runtime.RuntimeError }

`handle` fails where the Go handler returns an error, and returns a result with
`is_error` where Go does. `definition` holds the same name, description, annotations
and schema JSON as Go. Shared result types are in `src/types`.

Servers that run tools in workers provide `std.sys.Env.Snapshot` at the root; workers
use `fork` (never `par_map`) to inherit `std.sys.Env`. `std.sys.SystemEnv` is not
shareable into forked workers, and `par_map` closures cannot capture `std.sys.Env`.

Never start a child task that takes a file lock while its parent holds one: held locks
are tracked per task, so the child would wait for the parent forever.

## Proving parity

Each lane has a probe, `blood/cave/probes/<lane>.blood`: a small program that reads
JSON lines `{"fn": ..., "args": ...}` on stdin and writes one JSON result per line.
`go/parityblood/<lane>/` (build tag `parityblood`) builds it with
`blood build probes/<lane>.blood -o <tmp>`, calls the real Go function with the same
input and compares the results exactly. Cover the cases in the existing Go tests of
the package, plus edge cases and at least 2,000 seeded random inputs for pure
functions. Never edit the Go reference or weaken a comparison to get a pass.

    cd blood/cave && blood check && blood lint && blood test
    cd go && go test -count=1 -tags parityblood ./parityblood/<lane>

Before a merge, run every suite one package at a time (about 13 minutes):

    cd go && go test -count=1 -tags parityblood -p 1 ./parityblood/...

Use `-count=1`: the statistics suite shares state inside the process and fails when
repeated. `blood/host` and `blood/storage` are the small feasibility programs that
came first; the product does not use them, but their suites still run.
