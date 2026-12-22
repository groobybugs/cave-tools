# blood-process-mcp PROOF

Worktree: `~/orca/workspaces/cave-tools/blood-process-mcp`
Status: **PASS** (both round 2 regressions fixed together; neither required trading one for the other)
Reference: Go code at this worktree's HEAD, built by the parity test `TestMain` into a temporary directory under the OS temp directory (never `go/bin`).
Toolchain: resolved by the parity test as `BLOOD_BIN`, then `blood` on `PATH`, then `<user home>/.local/blood/blood`; 0.0.19 was used and not updated or reinstalled.
Each MCP/process side runs with its own temporary `HOME`, `CAVE_TOOLS_DATA_DIR`, `CLAUDE_CONFIG_DIR`, `CAVE_TOOLS_DAEMON=0`; Blood process children inherit the test's controlled environment (`PATH=/usr/bin:/bin`).
No compared output values were normalized. Volatile values are not compared except PID liveness/absence; each side's temp directory differs by construction. Benchmark timings are inherently timing-dependent and are reported raw. Malformed-JSON fatal stderr wording is not compared (logged and listed as a known gap below). The `.blood/` compiler store is ignored via `blood/host/.gitignore` as Blood's template does.

## 1. Commands, exit codes and raw output

### 1.1 Blood checks and build

Command (run in `blood/host`): `blood check`
```
ok: check
blood check exit=0
```

Command (run in `blood/host`): `blood lint`
```
ok: 0 lint findings
blood lint exit=0
```

Command (run in `blood/host`): `blood test`
```
ok listed=0 picked=7 executed=3 passed=7 failed=0 skipped=0 refused=0 cached=4
blood test exit=0
```

Command (run in `blood/host`): `blood build -o /tmp/opencode/blood-host-proof`
```
ok: built host.main -> /tmp/opencode/blood-host-proof
blood build exit=0
```

### 1.2 Go parity tests, `-v -count=1`

Command (run in `go`): `go test -tags parityblood -v -count=1 ./parityblood/host`

Full -v run (run 1):
```
=== RUN   TestBenchColdStartAndTrueCalls
    bench_test.go:88: cold_start initialize response go n=30 median=2.880ms p90=3.145ms p99=3.373ms all=[3.230,3.090,2.897,2.989,2.766,2.814,2.998,2.696,2.956,3.154,3.024,2.683,2.783,2.863,3.373,2.730,2.763,3.098,2.741,2.667,2.951,3.018,2.784,2.898,2.842,2.702,2.929,3.145,2.753,2.856]
    bench_test.go:89: cold_start initialize response blood n=30 median=0.524ms p90=1.257ms p99=1.477ms all=[0.791,0.734,1.127,0.990,0.831,0.432,0.904,0.474,0.341,0.330,1.477,0.478,0.334,0.436,1.028,0.379,0.344,0.352,0.901,0.406,0.321,0.382,0.887,1.305,1.080,0.363,1.336,0.569,0.284,1.257]
    bench_test.go:100: tools/call cave__bash true go n=30 median=0.538ms p90=0.814ms p99=0.981ms all=[0.844,0.802,0.981,0.477,0.441,0.495,0.637,0.627,0.543,0.646,0.606,0.533,0.420,0.689,0.734,0.444,0.573,0.431,0.931,0.464,0.443,0.686,0.576,0.392,0.421,0.391,0.437,0.814,0.515,0.523]
    bench_test.go:101: tools/call cave__bash true blood n=30 median=0.349ms p90=0.507ms p99=0.878ms all=[0.878,0.621,0.367,0.435,0.455,0.335,0.705,0.346,0.454,0.338,0.325,0.320,0.326,0.507,0.469,0.354,0.408,0.318,0.451,0.339,0.352,0.323,0.342,0.323,0.448,0.326,0.342,0.329,0.329,0.472]
--- PASS: TestBenchColdStartAndTrueCalls (0.18s)
=== RUN   TestMCPInitializePingToolsAndErrors
--- PASS: TestMCPInitializePingToolsAndErrors (0.66s)
=== RUN   TestMCPProtocolVersionNegotiation
=== RUN   TestMCPProtocolVersionNegotiation/2024-11-05
=== RUN   TestMCPProtocolVersionNegotiation/2025-03-26
=== RUN   TestMCPProtocolVersionNegotiation/2025-06-18
=== RUN   TestMCPProtocolVersionNegotiation/2025-11-25
=== RUN   TestMCPProtocolVersionNegotiation/2099-01-01
=== RUN   TestMCPProtocolVersionNegotiation/bogus
--- PASS: TestMCPProtocolVersionNegotiation (0.02s)
    --- PASS: TestMCPProtocolVersionNegotiation/2024-11-05 (0.00s)
    --- PASS: TestMCPProtocolVersionNegotiation/2025-03-26 (0.00s)
    --- PASS: TestMCPProtocolVersionNegotiation/2025-06-18 (0.00s)
    --- PASS: TestMCPProtocolVersionNegotiation/2025-11-25 (0.00s)
    --- PASS: TestMCPProtocolVersionNegotiation/2099-01-01 (0.00s)
    --- PASS: TestMCPProtocolVersionNegotiation/bogus (0.00s)
=== RUN   TestMCPPreInitializeRejections
--- PASS: TestMCPPreInitializeRejections (0.00s)
=== RUN   TestMCPFramingSplitCoalesced
--- PASS: TestMCPFramingSplitCoalesced (0.13s)
=== RUN   TestMCPCoalescedPingsFresh
--- PASS: TestMCPCoalescedPingsFresh (0.00s)
=== RUN   TestMCPLargeMessageUnicode
--- PASS: TestMCPLargeMessageUnicode (0.03s)
=== RUN   TestMCPMalformedJSON
=== RUN   TestMCPMalformedJSON/{bad_json}
    mcp_test.go:412: malformed stderr differ: go="Cave Tools MCP server running on stdio\nFatal error: invalid character 'b' looking for beginning of object key string" blood="Cave Tools MCP server running on stdio\nFatal error: invalid JSON-RPC message"
=== RUN   TestMCPMalformedJSON/not_json
    mcp_test.go:412: malformed stderr differ: go="Cave Tools MCP server running on stdio\nFatal error: invalid character 'o' in literal null (expecting 'u')" blood="Cave Tools MCP server running on stdio\nFatal error: invalid JSON-RPC message"
=== RUN   TestMCPMalformedJSON/{}
    mcp_test.go:412: malformed stderr differ: go="Cave Tools MCP server running on stdio\nFatal error: invalid message version tag \"\"; expected \"2.0\"" blood="Cave Tools MCP server running on stdio\nFatal error: invalid JSON-RPC message"
=== RUN   TestMCPMalformedJSON/[]
    mcp_test.go:412: malformed stderr differ: go="Cave Tools MCP server running on stdio\nFatal error: empty batch" blood="Cave Tools MCP server running on stdio\nFatal error: invalid JSON-RPC message"
=== RUN   TestMCPMalformedJSON/null
    mcp_test.go:412: malformed stderr differ: go="Cave Tools MCP server running on stdio\nFatal error: empty batch" blood="Cave Tools MCP server running on stdio\nFatal error: invalid JSON-RPC message"
--- PASS: TestMCPMalformedJSON (0.02s)
    --- PASS: TestMCPMalformedJSON/{bad_json} (0.00s)
    --- PASS: TestMCPMalformedJSON/not_json (0.00s)
    --- PASS: TestMCPMalformedJSON/{} (0.00s)
    --- PASS: TestMCPMalformedJSON/[] (0.00s)
    --- PASS: TestMCPMalformedJSON/null (0.00s)
=== RUN   TestMCPEOFShutdown
--- PASS: TestMCPEOFShutdown (0.00s)
=== RUN   TestMCPCancelledInFlightCall
--- PASS: TestMCPCancelledInFlightCall (0.82s)
=== RUN   TestMCPConcurrentCalls
--- PASS: TestMCPConcurrentCalls (0.52s)
=== RUN   TestMCPFiftyConcurrentChildrenNoFDLeak
    mcp_test.go:645: fd deltas after 50 concurrent children: go=0 blood=0
--- PASS: TestMCPFiftyConcurrentChildrenNoFDLeak (0.18s)
=== RUN   TestMCPInvalidUTF8RequestLine
--- PASS: TestMCPInvalidUTF8RequestLine (0.01s)
=== RUN   TestMCPEOFWithCallInFlight
    mcp_test.go:745: EOF in-flight behaviour: go exit=0 elapsed=385.808287ms response=false; blood exit=0 elapsed=389.828797ms response=true
--- PASS: TestMCPEOFWithCallInFlight (0.41s)
=== RUN   TestMCPConcurrent120CallsFastCallNotBlocked
    mcp_test.go:896: 120 concurrent calls: fast latency go=1.677831ms blood=1.686196ms
--- PASS: TestMCPConcurrent120CallsFastCallNotBlocked (0.17s)
=== RUN   TestMCPIdleCallsLowCPU
    mcp_test.go:936: CPU seconds during 20 concurrent sleep 1 calls: go=0.020s blood=0.010s
--- PASS: TestMCPIdleCallsLowCPU (2.06s)
=== RUN   TestMCPSequentialCallLatencyTail
    mcp_test.go:965: sequential latency cmd="true" n=300 go p50=0.584ms p90=0.961ms p99=1.411ms max=1.864ms over5=0/300 (0.0%); blood p50=0.423ms p90=0.686ms p99=1.031ms max=1.176ms over5=0/300 (0.0%)
    mcp_test.go:965: sequential latency cmd="echo hi" n=300 go p50=0.575ms p90=0.963ms p99=1.295ms max=1.311ms over5=0/300 (0.0%); blood p50=0.376ms p90=0.589ms p99=0.846ms max=1.010ms over5=0/300 (0.0%)
--- PASS: TestMCPSequentialCallLatencyTail (0.66s)
=== RUN   TestMCPMemoryBound
=== RUN   TestMCPMemoryBound/head_1500000000_bytes
    mcp_test.go:998: VmHWM head 1500000000 bytes: go=31104 kB blood=7404 kB (limit 64 MB = 65536 kB)
=== RUN   TestMCPMemoryBound/yes_timeout_2s
    mcp_test.go:998: VmHWM yes timeout 2s: go=33156 kB blood=26408 kB (limit 64 MB = 65536 kB)
--- PASS: TestMCPMemoryBound (4.99s)
    --- PASS: TestMCPMemoryBound/head_1500000000_bytes (0.97s)
    --- PASS: TestMCPMemoryBound/yes_timeout_2s (4.01s)
=== RUN   TestMCPClosedStreamsChildTimeoutLowCPU
    mcp_test.go:1060: closed-stream timeout: go elapsed=602.719777ms cpu=0.000s; blood elapsed=612.163708ms cpu=0.000s
--- PASS: TestMCPClosedStreamsChildTimeoutLowCPU (1.22s)
=== RUN   TestProcessParityCore
=== RUN   TestProcessParityCore/stdout
=== RUN   TestProcessParityCore/stderr_and_combined
=== RUN   TestProcessParityCore/exit_code
=== RUN   TestProcessParityCore/signal
=== RUN   TestProcessParityCore/missing_binary
=== RUN   TestProcessParityCore/whitespace_command
=== RUN   TestProcessParityCore/cwd
=== RUN   TestProcessParityCore/env
=== RUN   TestProcessParityCore/max_lines
=== RUN   TestProcessParityCore/max_bytes
=== RUN   TestProcessParityCore/max_bytes_multibyte_cap
=== RUN   TestProcessParityCore/invalid_utf8_truncated
=== RUN   TestProcessParityCore/invalid_utf8_stray
=== RUN   TestProcessParityCore/invalid_utf8_lead
=== RUN   TestProcessParityCore/invalid_utf8_overlong
=== RUN   TestProcessParityCore/unicode
=== RUN   TestProcessParityCore/timeout_disabled
=== RUN   TestProcessParityCore/timeout_sends_SIGTERM
--- PASS: TestProcessParityCore (0.34s)
    --- PASS: TestProcessParityCore/stdout (0.00s)
    --- PASS: TestProcessParityCore/stderr_and_combined (0.00s)
    --- PASS: TestProcessParityCore/exit_code (0.00s)
    --- PASS: TestProcessParityCore/signal (0.00s)
    --- PASS: TestProcessParityCore/missing_binary (0.00s)
    --- PASS: TestProcessParityCore/whitespace_command (0.00s)
    --- PASS: TestProcessParityCore/cwd (0.00s)
    --- PASS: TestProcessParityCore/env (0.00s)
    --- PASS: TestProcessParityCore/max_lines (0.00s)
    --- PASS: TestProcessParityCore/max_bytes (0.00s)
    --- PASS: TestProcessParityCore/max_bytes_multibyte_cap (0.00s)
    --- PASS: TestProcessParityCore/invalid_utf8_truncated (0.00s)
    --- PASS: TestProcessParityCore/invalid_utf8_stray (0.00s)
    --- PASS: TestProcessParityCore/invalid_utf8_lead (0.00s)
    --- PASS: TestProcessParityCore/invalid_utf8_overlong (0.00s)
    --- PASS: TestProcessParityCore/unicode (0.00s)
    --- PASS: TestProcessParityCore/timeout_disabled (0.11s)
    --- PASS: TestProcessParityCore/timeout_sends_SIGTERM (0.21s)
=== RUN   TestProcessSpawnErrorsParity
=== RUN   TestProcessSpawnErrorsParity/empty_command
=== RUN   TestProcessSpawnErrorsParity/missing_shell
=== RUN   TestProcessSpawnErrorsParity/non-executable_shell
--- PASS: TestProcessSpawnErrorsParity (0.00s)
    --- PASS: TestProcessSpawnErrorsParity/empty_command (0.00s)
    --- PASS: TestProcessSpawnErrorsParity/missing_shell (0.00s)
    --- PASS: TestProcessSpawnErrorsParity/non-executable_shell (0.00s)
=== RUN   TestProcessStdinParity
--- PASS: TestProcessStdinParity (0.01s)
=== RUN   TestProcessStdinLargePayloadAndNoReaderTimeout
--- PASS: TestProcessStdinLargePayloadAndNoReaderTimeout (0.62s)
=== RUN   TestProcessLargeOutputStreams
--- PASS: TestProcessLargeOutputStreams (0.09s)
=== RUN   TestProcessTimeoutKillsWholeGroup
--- PASS: TestProcessTimeoutKillsWholeGroup (1.01s)
=== RUN   TestProcessCancellationKillsWholeGroup
--- PASS: TestProcessCancellationKillsWholeGroup (0.91s)
=== RUN   TestDetachedChildOutlivesParent
=== RUN   TestDetachedChildOutlivesParent/go_reference
=== RUN   TestDetachedChildOutlivesParent/blood_detach
--- PASS: TestDetachedChildOutlivesParent (1.22s)
    --- PASS: TestDetachedChildOutlivesParent/go_reference (0.61s)
    --- PASS: TestDetachedChildOutlivesParent/blood_detach (0.61s)
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/host	16.842s
exit=0
```

Final result lines of three more runs (runs 2, 3, 4; each command was `go test -tags parityblood -v -count=1 ./parityblood/host`):
```
run 2:
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/host	16.818s
exit=0

run 3:
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/host	16.832s
exit=0

run 4:
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/host	16.922s
exit=0
```

### 1.3 Benchmark report: cold start, `tools/call` true, sequential tail, memory, CPU

Both benchmark medians use n=30; cold start is from spawning the binary through receiving the `initialize` response in a fresh process/state; `tools/call` `true` is median of 30 sequential calls on an initialized server. Raw lines from run 1:

```
    bench_test.go:88: cold_start initialize response go n=30 median=2.880ms p90=3.145ms p99=3.373ms all=[3.230,3.090,2.897,2.989,2.766,2.814,2.998,2.696,2.956,3.154,3.024,2.683,2.783,2.863,3.373,2.730,2.763,3.098,2.741,2.667,2.951,3.018,2.784,2.898,2.842,2.702,2.929,3.145,2.753,2.856]
    bench_test.go:89: cold_start initialize response blood n=30 median=0.524ms p90=1.257ms p99=1.477ms all=[0.791,0.734,1.127,0.990,0.831,0.432,0.904,0.474,0.341,0.330,1.477,0.478,0.334,0.436,1.028,0.379,0.344,0.352,0.901,0.406,0.321,0.382,0.887,1.305,1.080,0.363,1.336,0.569,0.284,1.257]
    bench_test.go:100: tools/call cave__bash true go n=30 median=0.538ms p90=0.814ms p99=0.981ms all=[0.844,0.802,0.981,0.477,0.441,0.495,0.637,0.627,0.543,0.646,0.606,0.533,0.420,0.689,0.734,0.444,0.573,0.431,0.931,0.464,0.443,0.686,0.576,0.392,0.421,0.391,0.437,0.814,0.515,0.523]
    bench_test.go:101: tools/call cave__bash true blood n=30 median=0.349ms p90=0.507ms p99=0.878ms all=[0.878,0.621,0.367,0.435,0.455,0.335,0.705,0.346,0.454,0.338,0.325,0.320,0.326,0.507,0.469,0.354,0.408,0.318,0.451,0.339,0.352,0.323,0.342,0.323,0.448,0.326,0.342,0.329,0.329,0.472]
```

Benchmark table (run 1; p50/median, p90 and p99 shown together):
| Measurement | Go median | Go p90 | Go p99 | Blood median | Blood p90 | Blood p99 |
|---|---:|---:|---:|---:|---:|---:|
| cold start -> initialize response (n=30) | 2.880 ms | 3.145 ms | 3.373 ms | 0.524 ms | 1.257 ms | 1.477 ms |
| tools/call `cave__bash` `true` (n=30) | 0.538 ms | 0.814 ms | 0.981 ms | 0.349 ms | 0.507 ms | 0.878 ms |

**The cold-start comparison is not like for like, because Go also opens SQLite and registers 17 tools.** Blood's cold path opens no SQLite and advertises only `cave__bash`; the tools/call `true` measurement is on an already-initialized server and is closer to like-for-like but still has different tool-list/profile/housekeeping work.

Other raw measurements from run 1 (sequential 300-call latency tail, 120 concurrent calls, 50 concurrent children FD delta, EOF in-flight, idle CPU, closed-stream timeout, VmHWM):
```
    mcp_test.go:645: fd deltas after 50 concurrent children: go=0 blood=0
    mcp_test.go:745: EOF in-flight behaviour: go exit=0 elapsed=385.808287ms response=false; blood exit=0 elapsed=389.828797ms response=true
    mcp_test.go:896: 120 concurrent calls: fast latency go=1.677831ms blood=1.686196ms
    mcp_test.go:936: CPU seconds during 20 concurrent sleep 1 calls: go=0.020s blood=0.010s
    mcp_test.go:965: sequential latency cmd="true" n=300 go p50=0.584ms p90=0.961ms p99=1.411ms max=1.864ms over5=0/300 (0.0%); blood p50=0.423ms p90=0.686ms p99=1.031ms max=1.176ms over5=0/300 (0.0%)
    mcp_test.go:965: sequential latency cmd="echo hi" n=300 go p50=0.575ms p90=0.963ms p99=1.295ms max=1.311ms over5=0/300 (0.0%); blood p50=0.376ms p90=0.589ms p99=0.846ms max=1.010ms over5=0/300 (0.0%)
    mcp_test.go:998: VmHWM head 1500000000 bytes: go=31104 kB blood=7404 kB (limit 64 MB = 65536 kB)
    mcp_test.go:998: VmHWM yes timeout 2s: go=33156 kB blood=26408 kB (limit 64 MB = 65536 kB)
    mcp_test.go:1060: closed-stream timeout: go elapsed=602.719777ms cpu=0.000s; blood elapsed=612.163708ms cpu=0.000s
```

### 1.4 Round 2 regression tests: failing before the fix, passing after

The tests `TestMCPSequentialCallLatencyTail`, `TestMCPMemoryBound` and `TestMCPClosedStreamsChildTimeoutLowCPU` were added while the code was still on the round 1 `wait_within` loop, then the same tests were run after the fix. Command:
`cd go && go test -tags parityblood -run 'TestMCPSequentialCallLatencyTail|TestMCPMemoryBound|TestMCPClosedStreamsChildTimeoutLowCPU' -v -count=1 ./parityblood/host`

Before fix (raw output; latency tail and both VmHWM cases fail):
```
=== RUN   TestMCPSequentialCallLatencyTail
    mcp_test.go:965: sequential latency cmd="true" n=300 go p50=0.923ms p90=1.264ms p99=1.825ms max=2.191ms over5=0/300 (0.0%); blood p50=0.864ms p90=10.715ms p99=10.980ms max=11.193ms over5=133/300 (44.3%)
    mcp_test.go:972: latency tail for "true": blood exceeds 5ms on 44.3% of calls (go 0.0%)
--- FAIL: TestMCPSequentialCallLatencyTail (1.80s)
=== RUN   TestMCPMemoryBound
=== RUN   TestMCPMemoryBound/head_1500000000_bytes
    mcp_test.go:998: VmHWM head 1500000000 bytes: go=30320 kB blood=268220 kB (limit 64 MB = 65536 kB)
    mcp_test.go:1000: blood VmHWM 268220 kB exceeds 64 MB
=== RUN   TestMCPMemoryBound/yes_timeout_2s
    mcp_test.go:998: VmHWM yes timeout 2s: go=37228 kB blood=288364 kB (limit 64 MB = 65536 kB)
    mcp_test.go:1000: blood VmHWM 288364 kB exceeds 64 MB
--- FAIL: TestMCPMemoryBound (5.18s)
    --- FAIL: TestMCPMemoryBound/head_1500000000_bytes (1.06s)
    --- FAIL: TestMCPMemoryBound/yes_timeout_2s (4.12s)
=== RUN   TestMCPClosedStreamsChildTimeoutLowCPU
    mcp_test.go:1060: closed-stream timeout: go elapsed=602.565539ms cpu=0.010s; blood elapsed=611.379419ms cpu=0.000s
--- PASS: TestMCPClosedStreamsChildTimeoutLowCPU (1.22s)
FAIL
FAIL	github.com/groobybugs/cave-tools/go/parityblood/host	8.765s
FAIL
```

After fix (raw output; all pass):
```
=== RUN   TestMCPIdleCallsLowCPU
    mcp_test.go:936: CPU seconds during 20 concurrent sleep 1 calls: go=0.020s blood=0.020s
--- PASS: TestMCPIdleCallsLowCPU (2.08s)
=== RUN   TestMCPSequentialCallLatencyTail
    mcp_test.go:965: sequential latency cmd="true" n=300 go p50=0.596ms p90=1.035ms p99=1.495ms max=2.035ms over5=0/300 (0.0%); blood p50=0.383ms p90=0.754ms p99=1.092ms max=1.547ms over5=0/300 (0.0%)
    mcp_test.go:965: sequential latency cmd="echo hi" n=300 go p50=0.563ms p90=0.888ms p99=1.296ms max=1.345ms over5=0/300 (0.0%); blood p50=0.372ms p90=0.688ms p99=1.142ms max=1.514ms over5=0/300 (0.0%)
--- PASS: TestMCPSequentialCallLatencyTail (0.67s)
=== RUN   TestMCPMemoryBound
=== RUN   TestMCPMemoryBound/head_1500000000_bytes
    mcp_test.go:998: VmHWM head 1500000000 bytes: go=31008 kB blood=7260 kB (limit 64 MB = 65536 kB)
=== RUN   TestMCPMemoryBound/yes_timeout_2s
    mcp_test.go:998: VmHWM yes timeout 2s: go=32988 kB blood=29856 kB (limit 64 MB = 65536 kB)
--- PASS: TestMCPMemoryBound (5.02s)
    --- PASS: TestMCPMemoryBound/head_1500000000_bytes (1.00s)
    --- PASS: TestMCPMemoryBound/yes_timeout_2s (4.02s)
=== RUN   TestMCPClosedStreamsChildTimeoutLowCPU
    mcp_test.go:1060: closed-stream timeout: go elapsed=602.323338ms cpu=0.000s; blood elapsed=611.69141ms cpu=0.000s
--- PASS: TestMCPClosedStreamsChildTimeoutLowCPU (1.22s)
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/host	10.706s
```

The fix replaces `IoChild.wait_within` with bounded nonblocking `read_stdout_within(..., 0)` / `read_stderr_within(..., 0)` polls directly into the 32 KiB-chunked `Capture`, plus `write_some` for stdin, `try_wait` and a 50 us -> 10 ms exponential sleep backoff (`blood/host/process.blood:227`, `:231`, `:250`, `:344`, `:437`, `:473`). Deadlines (timeout, cancel, SIGKILL grace) still cap every wait slice. Both latency and memory pass simultaneously: Blood sequential p90 is 0.686 ms for `true` / 0.589 ms for `echo hi` with 0/300 over 5 ms, and VmHWM is 7,404 kB (1.5 GB output) and 26,408 kB (`yes` 2 s timeout), both under 64 MB. The closed-stream timeout test still times out at ~612 ms with 0.000 s CPU.

## 2. Mutation check

Temporarily changed `compact_output` in `blood/host/process.blood` from `"$stdout\n\nstderr:\n$stderr"` to `"$stdout\n\nSTDERR:\n$stderr"`, ran a targeted parity test, captured the failure, then restored the file from a backup and re-ran `blood check` plus the four parity runs in section 1 (all exit 0).

Command/output captured:
```
cd blood/host && cp process.blood /tmp/opencode/process.blood.r2bak && <edit process.blood>
blood check -> exit 0 (the mutated code was still valid Blood)
cd go && go test -tags parityblood -run 'TestProcessParityCore/stderr_and_combined' -v -count=1 ./parityblood/host
ok: check
check_rc:0
=== RUN   TestProcessParityCore
=== RUN   TestProcessParityCore/stderr_and_combined
    process_test.go:244: stderr and combined output differs: go_len=18 blood_len=18 first_diff=6
    process_test.go:244: stderr and combined mismatch
--- FAIL: TestProcessParityCore (0.00s)
    --- FAIL: TestProcessParityCore/stderr_and_combined (0.00s)
FAIL
FAIL	github.com/groobybugs/cave-tools/go/parityblood/host	0.890s
FAIL
mutate_rc:1
restore: cp /tmp/opencode/process.blood.r2bak blood/host/process.blood && blood check -> ok: check
```

## 3. Capability table

| capability | PASS / GAP / BLOCKED | file:line or test name |
|---|---|---|
| Separate stdout/stderr capture, combined output | PASS | `blood/host/process.blood:47`, `:269`; `TestProcessParityCore` (`stdout`, `stderr_and_combined`) |
| Exit codes and death by signal (Go signal names) | PASS | `blood/host/process.blood:172`, `:269`; `TestProcessParityCore` (`exit_code`, `signal`) |
| Default stdin (`/dev/null` like Go) and stdin-input extension | PASS | `blood/host/process.blood:269`; `TestProcessStdinParity` (Go `RunCommandOptions` has no stdin field; Blood matches EOF default and adds `--stdin`/`--stdin-file`) |
| Interleaved stdin writing with output reads/deadline checks; >1 MB payload through `cat`; non-reading child times out | PASS | `blood/host/process.blood:378` (`write_some`), `:409` (`close_stdin`), `:269`; `TestProcessStdinLargePayloadAndNoReaderTimeout` (1.88 MB file payload compared with Go `cat <file>`; `sleep 5` non-reader times out in ~0.3 s) |
| cwd honored | PASS | `blood/host/process.blood:269`; `TestProcessParityCore/cwd` |
| Environment inherited by children | PASS | `blood/host/process.blood:269`; `TestProcessParityCore/env`, MCP `bash env`; note: no per-call env override (see GAP row) |
| Missing binary / non-executable spawn errors | PASS | `blood/host/process.blood:164`; `TestProcessParityCore/missing_binary`, `TestProcessSpawnErrorsParity` (`empty command`, `missing shell`, `non-executable shell`) |
| Output cap: maxBytes/maxLines, truncated flags, UTF-8 safe tail, Go 32 KiB chunk granularity | PASS | `blood/host/process.blood:124`, `:145`, `:155`, `:77`; `TestProcessParityCore` (`max lines`, `max bytes`, `max bytes multibyte cap`) |
| 50 MB on both streams at once without deadlock, same cap/truncation | PASS | `blood/host/process.blood:145`, `:155`, `:269`; `TestProcessLargeOutputStreams` |
| Peak memory bounded by capture limit, independent of 1.5 GB output and infinite `yes` duration | PASS | `blood/host/process.blood:231`, `:250` (zero-timeout polls directly into bounded `Capture`, no `wait_within` internal buffers); `TestMCPMemoryBound` (VmHWM 7,404 kB for 1.5 GB; 26,408 kB for `yes` 2 s timeout; limit 64 MB) |
| Sequential call latency tail (no coarse 10 ms sleep after EOF); p50/p90/p99 reported | PASS | `blood/host/process.blood:344`, `:437`, `:473` (exponential try_wait backoff 50 us -> 10 ms); `TestMCPSequentialCallLatencyTail` (blood 0/300 >5 ms for `true` and `echo hi`; run 1 p50/p90/p99: 0.423/0.686/1.031 ms true, 0.376/0.589/0.846 ms echo hi) |
| Child closes stdout/stderr and keeps running: timeout correct and low CPU | PASS | `blood/host/process.blood:344`, `:437`, `:473`; `TestMCPClosedStreamsChildTimeoutLowCPU` (5 concurrent closed-stream sleeps time out at ~612 ms with 0.000 s CPU) |
| Invalid UTF-8 replacement (maximal subparts) | PASS | `blood/host/process.blood:73`; `TestProcessParityCore` (`invalid utf8 truncated`, `stray`, `lead`, `overlong`) |
| Timeout: SIGTERM first, SIGKILL after grace, whole process group incl. grandchildren, no surviving/zombie PIDs | PASS | `blood/host/process.blood:211`, `:269`; `TestProcessParityCore/timeout_sends_SIGTERM`, `TestProcessTimeoutKillsWholeGroup` |
| Cancellation kills whole process group with same order/grace | PASS | `blood/host/process.blood:269` (`cancel_after_ms`); `TestProcessCancellationKillsWholeGroup`; note context/token API not ported (GAP row) |
| Detached child outlives parent; marker/log evidence; child reaped by OS | PASS | `blood/host/process.blood:512`, `:519`; `blood/host/main.blood:199`; `TestDetachedChildOutlivesParent` (`go_reference`, `blood_detach`) |
| Wait without busy polling; idle CPU while 20 `sleep 1` calls run | PASS | `blood/host/process.blood:344`, `:437`, `:473`; `TestMCPIdleCallsLowCPU` (run 1: go=0.020 s, blood=0.010 s CPU). `std.sys.Poll` cannot watch `IoChild`'s private pipe fds directly; nonblocking reads plus exponential sleep backoff keep CPU low while honouring deadlines. |
| At least 50 concurrent children, no leaked file descriptors | PASS | `blood/host/mcp.blood:503`, `:582`; `TestMCPFiftyConcurrentChildrenNoFDLeak` (50 barrier children; Blood `/proc/<pid>/fd` delta 0) |
| Per-call tasks, no fixed concurrency cap; at least 120 concurrent calls with a fast call not blocked | PASS | `blood/host/mcp.blood:503`, `:582` (one linear task per `tools/call`, joined at session close); `TestMCPConcurrent120CallsFastCallNotBlocked` (120 blocked calls + fast call; run 1 fast latency go=1.68 ms blood=1.69 ms; all 120 responses verified) |
| Invalid UTF-8 in request line (ping and bash command string) | PASS | `blood/host/mcp.blood:610` (`decode_utf8_replace` on line bytes); `TestMCPInvalidUTF8RequestLine` (Go-compatible replacement, normal ping response, `printf 'A?B'` matches Go) |
| MCP initialize + protocol version negotiation | PASS | `blood/host/mcp.blood:350`; `TestMCPProtocolVersionNegotiation` (supported revisions echoed; unknown -> 2025-11-25 like Go) |
| notifications/initialized, ping (string/number/unicode ids) | PASS | `blood/host/mcp.blood:161`, `:531`; `TestMCPInitializePingToolsAndErrors`, `TestMCPPreInitializeRejections` |
| tools/list with exact `cave__bash` schema | PASS | `blood/host/mcp.blood:7`, `:360`; `TestMCPInitializePingToolsAndErrors` (Blood advertises only `cave__bash`; exact schema matched Go's entry) |
| tools/call basic `cave__bash` execution (command, timeout, exit code, output, allowFailure, workdir) | PASS | `blood/host/mcp.blood:383`, `:479`; `TestMCPInitializePingToolsAndErrors` |
| MCP error codes/shapes: unknown method, unknown tool, invalid/missing arguments, non-object params, pre-initialize rejections | PASS | `blood/host/mcp.blood:161`, `:479`; `TestMCPInitializePingToolsAndErrors`, `TestMCPPreInitializeRejections` |
| Malformed JSON: exit 1, no non-protocol stdout frame | PASS | `blood/host/mcp.blood:582`; `TestMCPMalformedJSON` (known gap: fatal stderr text differs, see GAP rows) |
| Split and coalesced input reads | PASS | `blood/host/mcp.blood:582`; `TestMCPFramingSplitCoalesced`, `TestMCPCoalescedPingsFresh` |
| Messages over 1 MB | PASS | `blood/host/mcp.blood:161`, `:582`; `TestMCPLargeMessageUnicode` |
| Unicode JSON ids/arguments/results | PASS | `blood/host/mcp.blood:161`, `:308`; `TestMCPInitializePingToolsAndErrors`, `TestMCPLargeMessageUnicode` |
| EOF shutdown (exit 0 after draining workers) | PASS | `blood/host/mcp.blood:582`; `TestMCPEOFShutdown` |
| Cancelled in-flight call matches Go (notification ignored, call completes) | PASS | `blood/host/mcp.blood:531`, `:582`; `TestMCPCancelledInFlightCall` |
| Concurrent calls (fast call returns before slow call, 50 concurrent children, 120 concurrent tasks) | PASS | `blood/host/mcp.blood:503`, `:582`; `TestMCPConcurrentCalls`, `TestMCPFiftyConcurrentChildrenNoFDLeak`, `TestMCPConcurrent120CallsFastCallNotBlocked` |
| EOF with a call in flight | GAP (known intentional difference; Blood behaviour unchanged by request) | Go exits without sending the response; Blood completes the call and sends its response before exit. Covered and recorded by `TestMCPEOFWithCallInFlight` (run 1 raw: go exit=0 response=false; blood exit=0 response=true) |
| Parity test environment portability and generated store ignore | PASS | `go/parityblood/host/main_test.go:163` (`TestMain` at `:26`) uses `BLOOD_BIN` -> `PATH` -> `<user home>/.local/blood/blood` and `os.MkdirTemp("", ...)`; no hardcoded machine paths remain. `blood/host/.gitignore` ignores `.blood/` and build artifacts. |
| Other Go MCP tools (16 tools: read/bash_start/bash_status/bash_stop/grep/find/ls/write/invalidate/edit/apply_patch/websearch/webfetch/compress/status/configure) | GAP | Only `cave__bash` ported; `tools/list` returns the supported subset (`blood/host/mcp.blood:7`, `:360`) |
| MCP daemon mode, thin client, call metrics, statusline/database housekeeping, profile filtering, `task/*`/`server/discover`, modern SEP-2575 per-request result metadata | GAP | Not ported in this feasibility gate; server is stdio-only (`blood/host/mcp.blood:582`) |
| `cave__bash` RTK pre-rewrite, secret redaction, output compression/classification/structured extraction/repetition/budget/archive, CLI `__cli` mode | GAP | Not imitated; basic execution only (`blood/host/mcp.blood:383`) |
| `cave__bash_start`, `cave__bash_status`, `cave__bash_stop` and SQLite job persistence/durable worker | GAP | Out of scope per worker spec; only detached OS mechanics ported (`blood/host/process.blood:519`) |
| Bash workdir realpath/canonicalization (symlink resolution; resolved path in not-a-directory error) | GAP | Blood stats the given workdir and passes it to the child; no realpath resolution (`blood/host/mcp.blood:406`) |
| Windows process branches, Win32 quoting/signal/detach, `StartBackgroundCommand` callbacks/`OnClose`, `StartDurableBackgroundCommand`, `__job-worker` dispatch, `IsProcessAlive`, `KillProcessGroup` exported helpers | GAP | Linux-only port; background handle/listener API and durable worker re-exec not ported |
| Per-call `CallContext` env snapshot/override (Go `GetEnv(ctx)`/`WithKillOnCancel(ctx)` context hooks) | GAP | Blood runner/CLI/MCP inherit the process environment (`std.sys.spawn_io` default) and uses explicit `cancel_after_ms`; no context/token propagation API |
| Malformed-JSON fatal stderr wording (Go encoding/json messages, e.g. `invalid character 'b' ...` / `empty batch` / version tag) | GAP | `blood/host/mcp.blood:531`, `:582` emits `Fatal error: invalid JSON-RPC message`; exit code 1 and protocol-only stdout match Go (`TestMCPMalformedJSON` logs both texts) |
| MCP SDK validation details beyond tested subset (e.g. initialize param validation, unsupported method param shapes, null/array request ids) | GAP | Not ported; tested subset matches (`TestMCPInitializePingToolsAndErrors`, `TestMCPPreInitializeRejections`) |
| Detached session semantics | NOTE | Blood `spawn_io` uses `detached=true` (`POSIX_SPAWN_SETSID`, new session); Go `StartBackgroundCommand` uses `Setpgid`; both proven to outlive parent (`TestDetachedChildOutlivesParent`) |

## 4. Blood bugs / missing APIs with minimal reproducers

### 4.1 `std.rt.monotonic_ns` listed by `blood map` but not usable from an external package
Minimal reproducer `/tmp/opencode/repro1/main.blood`:
```blood
namespace repro1

pub fn main() -> u8 {
    let t = std.rt.monotonic_ns()
    let _ = t
    0
}
```
Command `blood check` raw output:
```
[load] rejected unbound_name: std.rt.monotonic_ns (main.blood) at main.blood:4:13
 --> main.blood:4:13
  |
4 |     let t = std.rt.monotonic_ns()
exit=1
```
Workaround used: `std.sys.Clock.now()` (requires `std.sys.Clock`, provided by `std.sys.Host`).

### 4.2 No process-group signal helper on `std.sys.Process` (negative PID rejected)
`std.sys.Process.kill(pid: u64, sig: i32)` documents that pid 0 or above INT_MAX would signal a group, so it fails `EINVAL`; there is no negative-PID/process-group signal operation. Minimal reproducer `/tmp/opencode/repro2/main.blood`:
```blood
namespace repro2

pub fn main() -> u8 {
    provide { std.sys.Host } {
        let rc = try { std.sys.Process.kill(0u64, 15i32)?; "killed" } catch { std.os.Errno { .. } => "EINVAL" }
        std.sys.Stdio.eprintln(rc)
    }
    0
}
```
Raw output (`blood build` + run):
```
ok: check
ok: built repro2.main -> /tmp/opencode/repro2bin
EINVAL
exit=0
```
Workaround used: `std.sys.ProcSys.kill(-pid.to_i32(), sig)` with `ffi: Ffi { symbols: ["kill"] }` in `blood/host/package.blood`, and `std.sys.spawn_io` with `own_group: true`.

### 4.3 Descriptor polling API note (no blocker)
`std.sys.Poll` cannot register `IoChild`'s private captured-stream descriptors; `IoChild.wait_within` waits on them but drains into internal unbounded buffers (the round 2 memory regression). The public `IoChild.read_stdout_within(..., 0)` / `read_stderr_within(..., 0)` / `try_wait` / `write_some` / `Clock.sleep` combination keeps reads bounded, latency low and CPU low; both round 2 fixes pass together (`TestMCPSequentialCallLatencyTail`, `TestMCPMemoryBound`, `TestMCPClosedStreamsChildTimeoutLowCPU`).

## 5. git status --short and git diff --stat

`git status --short`:
```
?? blood/
?? go/parityblood/
```

`git status --short --untracked-files=all` (source files only; generated `.blood/` store is ignored by `blood/host/.gitignore`):
```
?? blood/host/.gitignore
?? blood/host/PROOF.md
?? blood/host/main.blood
?? blood/host/mcp.blood
?? blood/host/package.blood
?? blood/host/process.blood
?? blood/host/process_tests.blood
?? go/parityblood/host/bench_test.go
?? go/parityblood/host/main_test.go
?? go/parityblood/host/mcp_client_test.go
?? go/parityblood/host/mcp_test.go
?? go/parityblood/host/process_test.go
```

`git diff --stat`:
```
(empty; all new files are untracked)
```
