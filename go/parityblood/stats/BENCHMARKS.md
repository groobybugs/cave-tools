# Benchmarks

Command (from the worktree root):

```
cd go && STATS_BENCH=1 go test -count=1 -tags parityblood -run TestBenchmarkComparison -v ./parityblood/stats
```

Exit code: `0`

Raw output:

```
=== RUN   TestBenchmarkComparison
BENCH op=strip_ansi               size=1024    iters=2000 blood_ns=33377362     go_ns=23686711     blood_ns_per_op=16688.7      go_ns_per_op=11843.4      ratio=1.41
BENCH op=collapse_blank_lines     size=1024    iters=2000 blood_ns=3028189      go_ns=3636667      blood_ns_per_op=1514.1       go_ns_per_op=1818.3       ratio=0.83
BENCH op=collapse_repeated_lines  size=1024    iters=2000 blood_ns=22627435     go_ns=81220978     blood_ns_per_op=11313.7      go_ns_per_op=40610.5      ratio=0.28
BENCH op=truncate_lines           size=1024    iters=2000 blood_ns=604803       go_ns=560994       blood_ns_per_op=302.4        go_ns_per_op=280.5        ratio=1.08
BENCH op=truncate_long_output     size=1024    iters=2000 blood_ns=433165       go_ns=343535       blood_ns_per_op=216.6        go_ns_per_op=171.8        ratio=1.26
BENCH op=truncate_chars           size=1024    iters=2000 blood_ns=624063       go_ns=313650       blood_ns_per_op=312.0        go_ns_per_op=156.8        ratio=1.99
BENCH op=compact_json             size=1024    iters=2000 blood_ns=6426876      go_ns=6781055      blood_ns_per_op=3213.4       go_ns_per_op=3390.5       ratio=0.95
BENCH op=compact_jsonl            size=1024    iters=2000 blood_ns=24772197     go_ns=14728563     blood_ns_per_op=12386.1      go_ns_per_op=7364.3       ratio=1.68
BENCH op=extract_structured_data  size=1024    iters=2000 blood_ns=71881213     go_ns=34870117     blood_ns_per_op=35940.6      go_ns_per_op=17435.1      ratio=2.06
BENCH op=fits_budget              size=1024    iters=2000 blood_ns=1234177      go_ns=1110865      blood_ns_per_op=617.1        go_ns_per_op=555.4        ratio=1.11
BENCH op=budgeted_text            size=1024    iters=2000 blood_ns=1262057      go_ns=1408179      blood_ns_per_op=631.0        go_ns_per_op=704.1        ratio=0.90
BENCH op=apply_budget             size=1024    iters=200  blood_ns=268502       go_ns=327509       blood_ns_per_op=1342.5       go_ns_per_op=1637.5       ratio=0.82
BENCH op=hash_content             size=1024    iters=2000 blood_ns=686668       go_ns=1191783      blood_ns_per_op=343.3        go_ns_per_op=595.9        ratio=0.58
BENCH op=strip_leading_rtk        size=1024    iters=2000 blood_ns=253276       go_ns=239686       blood_ns_per_op=126.6        go_ns_per_op=119.8        ratio=1.06
BENCH op=get_file_hash            size=1024    iters=200  blood_ns=252020       go_ns=524125       blood_ns_per_op=1260.1       go_ns_per_op=2620.6       ratio=0.48
BENCH op=update_file_cache        size=1024    iters=200  blood_ns=309027       go_ns=3338369      blood_ns_per_op=1545.1       go_ns_per_op=16691.8      ratio=0.09
BENCH op=strip_ansi               size=102400  iters=100  blood_ns=117828285    go_ns=158563487    blood_ns_per_op=1178282.9    go_ns_per_op=1585634.9    ratio=0.74
BENCH op=collapse_blank_lines     size=102400  iters=100  blood_ns=14981241     go_ns=17330587     blood_ns_per_op=149812.4     go_ns_per_op=173305.9     ratio=0.86
BENCH op=collapse_repeated_lines  size=102400  iters=100  blood_ns=111381284    go_ns=308236627    blood_ns_per_op=1113812.8    go_ns_per_op=3082366.3    ratio=0.36
BENCH op=truncate_lines           size=102400  iters=100  blood_ns=6751558      go_ns=6463462      blood_ns_per_op=67515.6      go_ns_per_op=64634.6      ratio=1.04
BENCH op=truncate_long_output     size=102400  iters=100  blood_ns=6948675      go_ns=7432104      blood_ns_per_op=69486.8      go_ns_per_op=74321.0      ratio=0.93
BENCH op=truncate_chars           size=102400  iters=100  blood_ns=8592479      go_ns=5195935      blood_ns_per_op=85924.8      go_ns_per_op=51959.3      ratio=1.65
BENCH op=compact_json             size=102400  iters=100  blood_ns=40948834     go_ns=50061163     blood_ns_per_op=409488.3     go_ns_per_op=500611.6     ratio=0.82
BENCH op=compact_jsonl            size=102400  iters=100  blood_ns=69931861     go_ns=111518300    blood_ns_per_op=699318.6     go_ns_per_op=1115183.0    ratio=0.63
BENCH op=extract_structured_data  size=102400  iters=100  blood_ns=253346708    go_ns=337942660    blood_ns_per_op=2533467.1    go_ns_per_op=3379426.6    ratio=0.75
BENCH op=fits_budget              size=102400  iters=100  blood_ns=834          go_ns=1314         blood_ns_per_op=8.3          go_ns_per_op=13.1         ratio=0.63
BENCH op=budgeted_text            size=102400  iters=100  blood_ns=127857817    go_ns=269998715    blood_ns_per_op=1278578.2    go_ns_per_op=2699987.1    ratio=0.47
BENCH op=apply_budget             size=102400  iters=20   blood_ns=36623514     go_ns=60965439     blood_ns_per_op=1831175.7    go_ns_per_op=3048272.0    ratio=0.60
BENCH op=hash_content             size=102400  iters=100  blood_ns=5123395      go_ns=8313288      blood_ns_per_op=51233.9      go_ns_per_op=83132.9      ratio=0.62
BENCH op=strip_leading_rtk        size=102400  iters=100  blood_ns=1219538      go_ns=15578        blood_ns_per_op=12195.4      go_ns_per_op=155.8        ratio=78.29
BENCH op=get_file_hash            size=102400  iters=20   blood_ns=1291051      go_ns=2100974      blood_ns_per_op=64552.6      go_ns_per_op=105048.7     ratio=0.61
BENCH op=update_file_cache        size=102400  iters=20   blood_ns=54226479     go_ns=69739161     blood_ns_per_op=2711324.0    go_ns_per_op=3486958.0    ratio=0.78
BENCH op=strip_ansi               size=5242880 iters=3    blood_ns=198664798    go_ns=197440086    blood_ns_per_op=66221599.3   go_ns_per_op=65813362.0   ratio=1.01
BENCH op=collapse_blank_lines     size=5242880 iters=3    blood_ns=28792178     go_ns=30452898     blood_ns_per_op=9597392.7    go_ns_per_op=10150966.0   ratio=0.95
BENCH op=collapse_repeated_lines  size=5242880 iters=3    blood_ns=183056039    go_ns=333325268    blood_ns_per_op=61018679.7   go_ns_per_op=111108422.7  ratio=0.55
BENCH op=truncate_lines           size=5242880 iters=3    blood_ns=7028167      go_ns=4894460      blood_ns_per_op=2342722.3    go_ns_per_op=1631486.7    ratio=1.44
BENCH op=truncate_long_output     size=5242880 iters=3    blood_ns=10218790     go_ns=4121368      blood_ns_per_op=3406263.3    go_ns_per_op=1373789.3    ratio=2.48
BENCH op=truncate_chars           size=5242880 iters=3    blood_ns=13549012     go_ns=6929872      blood_ns_per_op=4516337.3    go_ns_per_op=2309957.3    ratio=1.96
BENCH op=compact_json             size=5242880 iters=3    blood_ns=5582279      go_ns=3615451      blood_ns_per_op=1860759.7    go_ns_per_op=1205150.3    ratio=1.54
BENCH op=compact_jsonl            size=5242880 iters=3    blood_ns=3371677      go_ns=3709408      blood_ns_per_op=1123892.3    go_ns_per_op=1236469.3    ratio=0.91
BENCH op=extract_structured_data  size=5242880 iters=3    blood_ns=345767386    go_ns=374619444    blood_ns_per_op=115255795.3  go_ns_per_op=124873148.0  ratio=0.92
BENCH op=fits_budget              size=5242880 iters=3    blood_ns=868          go_ns=1100         blood_ns_per_op=289.3        go_ns_per_op=366.7        ratio=0.79
BENCH op=budgeted_text            size=5242880 iters=3    blood_ns=182789804    go_ns=167484652    blood_ns_per_op=60929934.7   go_ns_per_op=55828217.3   ratio=1.09
BENCH op=apply_budget             size=5242880 iters=3    blood_ns=180438957    go_ns=191335454    blood_ns_per_op=60146319.0   go_ns_per_op=63778484.7   ratio=0.94
BENCH op=hash_content             size=5242880 iters=3    blood_ns=5392962      go_ns=6461547      blood_ns_per_op=1797654.0    go_ns_per_op=2153849.0    ratio=0.83
BENCH op=strip_leading_rtk        size=5242880 iters=3    blood_ns=7117834      go_ns=23988        blood_ns_per_op=2372611.3    go_ns_per_op=7996.0       ratio=296.72
BENCH op=get_file_hash            size=5242880 iters=3    blood_ns=5083738      go_ns=6608914      blood_ns_per_op=1694579.3    go_ns_per_op=2202971.3    ratio=0.77
BENCH op=update_file_cache        size=5242880 iters=3    blood_ns=193418745    go_ns=217072413    blood_ns_per_op=64472915.0   go_ns_per_op=72357471.0   ratio=0.89
--- PASS: TestBenchmarkComparison (6.85s)
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/stats	7.688s
```

Notes:

- Sizes are input byte lengths: 1 KB = 1024, 100 KB = 102400, 5 MB = 5242880.
- General text inputs are deterministic log-like lines with digits and blank line runs.
  `compact_json`/`compact_jsonl` use pretty JSON / JSONL; `extract_structured_data` uses XML;
  `get_file_hash` reads a temp file of that size; `update_file_cache` hashes and budget-parses content of that size.
- `compact_json` and `compact_jsonl` on 5 MB hit the `maxStructuredInputBytes` (4 MiB) early return,
  which is Go's behavior too; 1 KB and 100 KB exercise the scanner and compaction.
- `fits_budget` on 100 KB / 5 MB exits at Go's `BudgetFastPathMaxBytes` (50 KiB) check; 1 KB exercises the
  budget lookup and line count.
- Benchmarked text/byte APIs (16): `strip_ansi`, `collapse_blank_lines`, `collapse_repeated_lines`,
  `truncate_lines`, `truncate_long_output`, `truncate_chars`, `compact_json`, `compact_jsonl`,
  `extract_structured_data`, `fits_budget`, `budgeted_text`, `apply_budget`, `hash_content`,
  `strip_leading_rtk`, `get_file_hash`, `update_file_cache`.
- Public functions without a text/byte input are state/constant-time APIs covered by the stateful
  parity tests and Blood unit tests: `get_budget`, `set_budget`, `get_all_budgets`,
  `get_all_budget_entries`, `build_stats`, `flush_stats`, `get_lifetime_stats`, `list_session_stats`,
  `prune_dead_sessions`, `release_client_stats`, `suppress_subagent_env_log`,
  `reset_subagent_context_cache`, `reset_cache`, `reset_stats`, `record_read`, `record_edit`,
  `record_range_echo_saved`, `record_dedup_diagnostic`, `get_range_edit_stats`,
  `get_dedup_diagnostics`, `should_force_full`, `get_bounce_stats`, `get_bounce_stats_view`,
  `get_cache_stats`, `get_savings_stats`, `get_rtk_stats`, `get_rtk_top_passthrough`,
  `has_cache_entry`, `has_delivered_since_last_edit`, `mark_full_delivered`, `read_stub_for`,
  `invalidate_file_cache`, `is_file_unchanged`, `is_rtk_available`,
  `reset_rtk_availability_cache`, `rewrite_command_with_rtk`, `is_subagent_context`,
  `reduction_percent`, `efficiency_meter`.
