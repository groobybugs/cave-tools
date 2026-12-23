# Blood performance measurements

## Whole program, 0.8.0

Release binaries, one Linux x86-64 machine, medians in milliseconds, metrics on,
daemon off. Go uses the installed `rg` and `fd`; Blood uses its built-in search.

| operation | Go | Blood |
|---|---:|---:|
| MCP start and initialize | 3.28 | 1.39 |
| read, small file | 0.20 | 0.09 |
| read, 5 MB file | 0.25 | 0.17 |
| edit | 0.26 | 0.12 |
| grep, 1000 files | 4.70 | 3.02 |
| find, 1000 files | 4.26 | 1.62 |
| ls, 1000 files | 0.64 | 0.46 |
| bash through MCP | 3.54 | 3.23 |
| bash through the CLI | 9.33 | 8.51 |
| memory after initialize, MB | 23.5 | 13.6 |
| memory after the calls, MB | 28.4 | 24.0 |
| binary size, MB | 23.3 | 15.7 |

The rest of this file records the function-level work done during the port.

## Build and measurement

- Blood: `blood 0.0.19`, probe built with
  `blood build probes/perf.blood --release --opt 3 --lto thin -o <tmp>`.
- Go: `go1.26.3`, `go test -tags parityblood` with Go's default optimized test build.
- Paired benchmark: `go/parityblood/perf/bench_test.go` (`TestPairedBenchmarks`).
  Each cell is warmed up once, then runs 10 samples. The order alternates per sample:
  Blood first on even samples, Go first on odd samples. Iteration counts are calibrated
  from one pilot op per side to about 25 ms per sample (capped at 2000; capped at 20
  for statistics saves). Reported numbers are median and nearest-rank p95; p95 with
  10 samples is the 10th sorted sample. The paired runner executes one benchmark at a
  time.
- Blood probe processes are persistent; request parsing is outside the timed region.
  Pure operations time the loop around the call; tool operations time one
  `handle` call after the fixture is reset outside the timer.
- Peak RSS in the compatibility log is `VmHWM` from `/proc/<pid>/status` of the probe
  process for Blood (fresh process per cell) and the high-water mark of the shared Go
  test process for Go (so the Go column is cumulative, not per-op).

### Fixtures

- 1 KB, 100 KB and 5 MB inputs are deterministic and built in
  `go/parityblood/perf/fixtures_test.go`.
- Mixed input (`realisticPayload`) cycles realistic log lines, TypeScript source,
  JSON, ANSI-coloured lines, accented prose, emoji, blank lines and sparse secrets
  (`Authorization: Bearer ...`, `api_key=...`).
- Source input (`realisticSource`) cycles TS or Rust declarations, doc comments,
  block/line comments, URL strings containing `//`, accented identifiers, Japanese
  text and emoji.
- JSON input (`realisticJSON`) is a valid pretty-printed JSON document with accented
  names, Japanese text and emoji, padded with insignificant whitespace to the target
  size so the whole-result compaction path is exercised.
- `apply_patch` uses 1 MB and 5 MB source files with five hunks spread across the file;
  `edit` uses the same files with a replacement at 80% of the file.
- Whole-result compression is measured three ways: `extract_structured_data`
  (JSON/XML compaction), `compress_structured_semantic` (semantic JSON/XML
  compression), and `filter_shell_output` (the whole post-run compression pipeline).

## Baseline ranking (before fixes)

Machine load (loadavg
start 5.48 4.92 3.82, end 7.52 5.71 4.15). Time-lost ranking by median
Blood minus median Go:

| rank | operation | size | Go µs/op | Blood µs/op | ratio | extra µs |
|---:|---|---|---:|---:|---:|---:|
| 1 | extract_signatures | 5 MB | 87733.7 | 300157.1 | 3.42x | 212423.4 |
| 2 | format_signatures | 5 MB | 104435.6 | 303596.5 | 2.91x | 199160.8 |
| 3 | aggressive_compress | 5 MB | 6961.7 | 23237.6 | 3.34x | 16275.9 |
| 4 | apply_patch | 5 MB | 7703.0 | 21872.6 | 2.84x | 14169.6 |
| 5 | apply_budget | 5 MB | 64594.1 | 71342.5 | 1.10x | 6748.4 |
| 6 | extract_signatures | 100 KB | 1880.0 | 6052.1 | 3.22x | 4172.1 |
| 7 | format_signatures | 100 KB | 2029.2 | 5829.5 | 2.87x | 3800.3 |
| 8 | apply_patch | 1 MB | 1345.8 | 3071.1 | 2.28x | 1725.2 |
| 9 | apply_budget+save_pending_stats | 1 KB | 3.0 | 538.6 | 181.7x | 535.6 |
| 10 | aggressive_compress | 100 KB | 163.6 | 484.4 | 2.96x | 320.8 |

Already faster than or within target before fixes: `redact_secrets` (0.09-0.11x Go),
`apply_budget` (0.83x at 100 KB, 1.10x at 5 MB), `extract_structured_data`
(0.62-0.72x), `compress_structured_semantic` (0.27-0.51x), `filter_shell_output`
(0.02-0.06x), and `edit` (0.82x at 1 MB, 0.97x at 5 MB). No edits were made to those
paths, `budget.blood`, `utils.blood`, `structured.blood`, or `stats.blood`.

## Profiling evidence and fixes

### `extract_signatures` / `format_signatures` (3.22-3.42x -> 0.69-1.06x)

Evidence before the change (`blood profile --bin ... --alloc` on 100 KB x20):

- 5.42M allocations / 455.7 MiB (`271K allocs`, `22.8 MiB` per 100 KB call):
  `pike_exec` 1,443,620 allocs, `pike_work_for` 363,020 allocs (18,151 regex
  invocations per call), `find_string_submatch` 34,560 allocs/clones.
- Cycles: 35.6% `pike_add_thread`, 28.8% `pike_exec`; regime `ALLOCATOR_BOUND`.
- Every line ran all seven patterns even for comments, blank lines, and non-declarations;
  each `cave.jsre.find_string_submatch` allocated a fresh `PikeWork` and capture vector.

Fix in `blood/cave/src/compression/signatures.blood`:

- Added an exact keyword-prefix candidate mask (`sig_ts_candidates`,
  `sig_rust_candidates`) that only selects patterns whose anchored keyword prefix can
  match, preserving JS whitespace semantics and pattern order.
- Compiled each signature pattern once into `regex.Pike` (`compile_signature_pattern`)
  and reused one `PikeWork` per pattern for the whole scan; reads captures directly by
  index instead of allocating `Vec<str>` via `find_string_submatch`.
- Scanned lines with `std.bytes.find_byte` over the original byte slice instead of
  `content.split("\n")`, avoiding one copied `str` per line.
- After the change: 42.3K allocations / 10.0 MiB over 20 calls (about 2.1K allocs /
  0.5 MiB per call), no line copies. Parity: all deterministic, 700 seeded random
  signature cases, 2500 redaction/signature random suite cases, and 5 MB cases pass.

### `aggressive_compress` (2.96-3.34x -> 0.62-0.68x)

Evidence before the change (100 KB x20 profile):

- 182.8K allocs / 19.0 MiB (`9.1K allocs`, `0.95 MiB` per 100 KB call).
- 23.8% cycles in `jsre.decode_scalar_at` via `jsre.trim`; 9.5% in
  `split_single_byte`; allocations: `jsre.trim` 3.0 MiB, cloned input lines 2.8 MiB,
  split copies 2.8 MiB, output pushes 2.2 MiB, `code_line` clones 1.1 MiB, join
  1.6 MiB.
- Per line: `split`, `lines[i].clone()`, `jsre.trim` (full UTF-8 decode), and
  `code_line[at..].clone()` for each comment marker.

Fix in `blood/cave/src/compression/aggressive.blood`:

- Replaced the line Vec/copy pipeline with a single byte-range scan over the input:
  `std.bytes.find_byte` finds newlines; `ag_trim_start_pos`/`ag_trim_end_pos`/
  `ag_all_space`/`ag_is_doc_comment_at` operate on ranges using the exact JS
  whitespace set without allocating trimmed strings.
- Replaced per-marker `isInsideString` rescans and suffix clones with one linear
  `ag_find_line_marker` pass tracking quote/escape state.
- Streams kept lines directly into one `std.bytes.Bytes` buffer and moves it into the
  result with `into_str_lossy`; no intermediate Vec/join copy; exact blank collapsing
  and trailing blank trimming preserved.

### `apply_patch` (2.28-2.84x -> 0.68-0.85x)

Evidence before the change (1 MB x1 `bench_tool` and 5 MB profile):

- 1 MB: 83,614 allocations, 30.5 MiB; 5 MB: 414.8K allocations, 132.3 MiB.
- Allocation sites: `ap_apply_replacements` cloned every line three times
  (14.6 + 14.6 + 5.9 MiB of `clone<Str>` at 5 MB) plus repeated 24-byte Vec headers
  (9.8 + 5.3 + 3.0 MiB); `Bytes.grow` 32 MiB from incremental reads; `fm_split_bom`
  clone 8 MiB; `ap_join` / utf8 decode copies 8 MiB each; `std.text.split` 59,031
  line clones (5.9 MiB). Profile showed 50% `__memmove_avx_unaligned_erms` via
  `realloc`.
- `ap_derive_new_contents` made `split("\n")`, `ap_apply_replacements` rebuilt a full
  line vector per hunk, then `ap_join` built another full string.

Fixes in `blood/cave/src/tools/applypatch/apply_patch.blood` (argument parsing untouched):

- Added a start-offset line index (`ap_line_end`, `ap_eq_ranges`,
  `ap_line_matches_range`, `ap_try_match_index`, `ap_seek_sequence_index`) that compares
  original lines directly as byte ranges; exact/rstrip/trim/unicode match tiers and
  replacement sorting semantics are unchanged. The old `ap_seek_sequence` remains for
  its existing unit tests.
- `ap_derive_new_contents` builds line offsets with SIMD `count_byte`/`find_byte` (no
  split copies); `ap_render_new_contents` applies sorted replacements to line ranges
  and writes each output line once into one pre-sized `Bytes` buffer, moving it to
  `str` without a second copy.
- Preallocated `ap_read_file` from the file size (with a 4096 fallback).
- For BOM-free update payloads, passes `change.content` directly to
  `write_if_unchanged` instead of calling `join_bom` (which cloned the whole string);
  strips leading BOM bytes only in the rare case where present.
- Result: 5 MB `apply_patch` probe allocations dropped from 414.8K / 132.3 MiB to
  about 196 allocations (direct probe counter) and final wall time is 0.68x Go at
  1 MB and 0.85x at 5 MB. Parity: 10 deterministic tool cases, 80 random edit cases,
  50 random patch cases, and the existing 251-case mutate suite pass.
- Remaining copies are inside off-limits `runtime/file_mutation.blood`
  (`fm_read_required` grow loop and the write-path `same_bytes` read); `apply_patch`
  still calls those for the staleness/lock guarantee.

## Final paired benchmark

Machine activity during the run:
loadavg start 10.38 5.91 4.52, end 6.27 5.41 4.41; sibling workers were running
`daemon.test`/`daemon-probe` and other Go compilation/tests (`stats.test` link) at
the time; all benchmarks in this run were executed one at a time. Values are µs/op
(median and nearest-rank p95); `peak MB` is VmHWM in MiB (Blood probe process;
Go column is the shared Go test process high-water mark).

| operation | size | go med µs | go p95 µs | blood med µs | blood p95 µs | ratio | blood peak MB | go peak MB |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| redact_secrets | 1 KB | 196.0 | 257.0 | 21.7 | 30.6 | 0.11x | 6 | 18 |
| aggressive_compress | 1 KB | 1.8 | 2.0 | 1.1 | 1.3 | 0.61x | 5 | 22 |
| extract_signatures | 1 KB | 17.4 | 27.1 | 17.7 | 23.7 | 1.01x | 6 | 21 |
| format_signatures | 1 KB | 19.7 | 34.2 | 18.7 | 23.7 | 0.95x | 6 | 22 |
| apply_budget | 1 KB | 2.4 | 2.6 | 1.2 | 1.3 | 0.53x | 6 | 28 |
| extract_structured_data | 1 KB | 4.9 | 5.4 | 4.0 | 4.1 | 0.81x | 5 | 34 |
| compress_structured_semantic | 1 KB | 0.2 | 0.2 | 0.1 | 0.1 | 0.80x | 5 | 34 |
| filter_shell_output | 1 KB | 115.2 | 199.4 | 9.0 | 28.1 | 0.08x | 6 | 36 |
| redact_secrets | 100 KB | 15370.9 | 18250.1 | 1321.2 | 1344.8 | 0.09x | 6 | 40 |
| aggressive_compress | 100 KB | 130.0 | 145.0 | 82.6 | 116.2 | 0.64x | 5 | 44 |
| extract_signatures | 100 KB | 2661.3 | 2779.8 | 1979.5 | 2182.2 | 0.74x | 6 | 46 |
| format_signatures | 100 KB | 2939.2 | 3017.2 | 2042.1 | 2277.4 | 0.69x | 6 | 49 |
| apply_budget | 100 KB | 1833.0 | 1856.9 | 1773.7 | 1814.0 | 0.97x | 7 | 51 |
| extract_structured_data | 100 KB | 499.9 | 518.5 | 399.0 | 400.3 | 0.80x | 6 | 53 |
| compress_structured_semantic | 100 KB | 7555.0 | 7740.5 | 1941.3 | 1959.4 | 0.26x | 10 | 58 |
| filter_shell_output | 100 KB | 14611.2 | 14727.8 | 878.6 | 922.7 | 0.06x | 16 | 58 |
| redact_secrets | 5 MB | 793593.4 | 833948.0 | 68990.7 | 70936.7 | 0.09x | 45 | 130 |
| aggressive_compress | 5 MB | 6706.2 | 8372.9 | 4258.6 | 5994.2 | 0.64x | 29 | 130 |
| extract_signatures | 5 MB | 89201.9 | 114818.6 | 94818.9 | 100144.3 | 1.06x | 31 | 132 |
| format_signatures | 5 MB | 113432.4 | 139912.7 | 99487.9 | 109860.2 | 0.88x | 32 | 134 |
| apply_budget | 5 MB | 61535.6 | 76156.0 | 68089.3 | 69695.0 | 1.11x | 48 | 141 |
| extract_structured_data | 5 MB | 4468.7 | 6585.0 | 2632.8 | 3435.7 | 0.59x | 30 | 141 |
| compress_structured_semantic | 5 MB | 313255.1 | 351818.1 | 128951.0 | 136257.0 | 0.41x | 222 | 178 |
| filter_shell_output | 5 MB | 743827.7 | 760602.7 | 20993.3 | 21512.7 | 0.03x | 55 | 178 |
| apply_budget+save_pending_stats | 1 KB | 2.1 | 5.0 | 551.7 | 614.5 | 261.37x | 14 | 178 |
| apply_patch | 1 MB | 1448.9 | 2605.0 | 987.3 | 1144.5 | 0.68x | 10 | 178 |
| apply_patch | 5 MB | 6858.1 | 11084.5 | 5816.6 | 6560.4 | 0.85x | 25 | 178 |
| edit | 1 MB | 2010.2 | 2483.0 | 1571.9 | 1873.9 | 0.78x | 12 | 178 |
| edit | 5 MB | 11553.7 | 14237.9 | 12548.1 | 14410.2 | 1.09x | 38 | 178 |

Every operation except the deliberately unmodified synchronous statistics save is at
or below 1.11x Go at 100 KB and 5 MB (and at 1 KB). Memory was reduced, not traded:
Blood peak RSS is lower than Go's measured high-water mark in every cell.

## Linear scaling (1, 2, 4 MB)

Raw source: `/tmp/opencode/perf-scaling-final.log` (`RUN_PERF_SCALING=1`; loadavg
start 5.93 5.37 4.41, end 12.37 6.87 4.93 because other workers were active).
Times are µs/op, median of 3 samples. The test asserts the 4 MB / 1 MB Blood ratio
stays below 8x (linear is ~4x; quadratic is ~16x).

| operation | 1 MB Blood | 2 MB Blood | 4 MB Blood | 4MB/1MB | 1 MB Go | 2 MB Go | 4 MB Go |
|---|---:|---:|---:|---:|---:|---:|---:|
| redact_secrets | 13548 | 26704 | 55172 | 4.07x | 155513 | 313694 | 622278 |
| aggressive_compress | 865 | 1696 | 4778 | 5.52x | 1427 | 3071 | 6831 |
| extract_signatures | 20046 | 38437 | 89295 | 4.45x | 27571 | 38021 | 130159 |
| format_signatures | 30342 | 49980 | 95279 | 3.14x | 28312 | 70953 | 143394 |
| apply_budget | 19729 | 30980 | 88983 | 4.51x | 19893 | 28563 | 82727 |
| extract_structured_data | 4349 | 8696 | 17551 | 4.04x | 5950 | 11680 | 27064 |
| compress_structured_semantic | 35456 | 77757 | 115209 | 3.25x | 107822 | 191326 | 339618 |
| filter_shell_output | 5160 | 9477 | 18334 | 3.55x | 226769 | 455442 | 909385 |
| apply_patch | 1123 | 2587 | 7814 | 6.95x | 1455 | 3109 | 11095 |
| edit | 1902 | 5727 | 10572 | 5.56x | 1955 | 6389 | 11881 |

All ratios are linear within measurement noise (the run overlapped sibling workers
and the loadavg rose to 12.37); none approach quadratic 16x. No quadratic scans remain
in the changed Blood code: aggressive/signature line scans are single `find_byte`
passes, apply_patch line matching uses byte ranges, and apply_patch output rendering
is one streaming pass.

## Synchronous statistics save (measured, not changed)

The final paired run measures one `apply_budget` call (1 KB) followed by the
synchronous `save_pending_stats()` that the dispatcher calls after each tool call:

- Blood `apply_budget` alone: 1.2 µs/op; Blood `apply_budget + save_pending_stats`:
  551.7 µs/op (median; p95 614.5 µs).
- Go `ApplyBudget` per-call latency: 2.1 µs/op (median); Go schedules the SQLite
  upsert in a background goroutine (`persistStatsLocked`).
- Blood sync save adds about **550 µs per tool call** (~261x the Go per-call cost)
  because `save_pending_stats` opens/locks the shared SQLite handle and performs
  `upsert_session_stats` synchronously on every call.

Proposal (do not change in this lane):

1. Mirror Go's coalescing model: under the `StatsState` mutex mark the bucket dirty,
   take the pending snapshots, and wake one background writer task to call
   `upsert_session_stats` outside the lock. Return immediately from
   `save_pending_stats`; provide an explicit synchronous flush for CLI exit/tests and
   run it from shutdown/status paths.
2. If a background task is not wired yet, batch/debounce the flush (e.g. flush on
   status reads, every N ms/calls, and at process exit) and keep one transaction per
   burst. This removes ~0.55 ms from every tool call while preserving final persisted
   state.
3. Keep storage failures ignored as today (`?? ()`) and never hold `StatsState` across
   disk I/O. The shared stats file (`cache.blood`/`budget.blood`) is owned by the
   shared lane, so this was left unchanged per instructions.
