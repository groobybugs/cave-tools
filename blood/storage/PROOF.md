# blood-sqlite feasibility gate — PROOF (review round 1 fixes)

**Status: PASS**

Toolchain:

- `~/.local/blood/blood --version` → `blood 0.0.19 (#5e13f0cd, store vintage #c0ae8ad1)`
- `go version` → `go version go1.26.3 linux/amd64`
- `blood/storage/package.lock` pins first-party `bsqlite` to `ref: "refs/tags/v0.0.19"` (`commit 2d107f137191b2c89b36998034017627a48fbf34`).

Scope only: `blood/storage/**` and `go/parityblood/storage/**`. No commits. No off-limits files changed.

Round-1 fixes included in this proof:

1. Removed the `cmd.Env = cmd.Env` self-assignment (and unused `runCommand`) so `go vet -tags parityblood ./parityblood/storage/` is clean.
2. `TestConcurrentWriters` now starts 2 Go + 2 Blood processes, waits for each to open the DB and print `READY`, releases all with a stdin line, writes 3000 rows per writer, and fails unless the SQLite rowid commit order has at least 20 Go/Blood class transitions (observed 594–738 transitions).
3. Added `TestCrashSafetyRandomSoak`: 6 rounds, random kill delays, Blood commit loop with automatic checkpoints (`PRAGMA wal_autocheckpoint=100`), concurrent Go writer, random seed logged, checks integrity_check=ok, contiguous prefix/no gaps for killed Blood writer, and all 12000 Go rows retained. Original 20× deterministic mid-transaction kill test remains.
4. Blood now tightens new/existing data dirs to 0700 and DB/WAL/SHM sidecars to 0600 under umask 0002 and 0022; `TestFileModesParity` compares full mode trees on both sides for new and pre-existing loose paths.
5. Tests no longer contain hardcoded `/tmp/opencode` or `~` paths; temp roots use `os.MkdirTemp("", ...)`, and Blood binary lookup is `BLOOD_BIN` → `PATH` → `$HOME/.local/blood/blood`.
6. `TestJobUpdateDeleteParity` compares Go reference `UpdateJobState`/`DeleteJob` behaviour with Blood, including unset versus explicit NULL optional fields.

## 1. Commands, exit codes and raw output

### 1.1 `blood check`

```text
$ cd blood/storage && ~/.local/blood/blood check
exit=0
ok: check
```

### 1.2 `blood lint`

Exit code is `0`. The bsqlite dependency lint text is trimmed to counts: `35` total lines, all first-party `bsqlite` dependency advice (`own_lines=0`, no `blood/storage` findings).

```text
$ cd blood/storage && ~/.local/blood/blood lint
exit=0
lint_lines=35
own_lines=0
```

### 1.3 `blood test`

```text
$ cd blood/storage && ~/.local/blood/blood test
exit=0
ok listed=0 picked=2 executed=2 passed=2 failed=0 skipped=0 refused=0
```

### 1.4 `blood build`

```text
$ cd blood/storage && ~/.local/blood/blood build storage.main -o /tmp/blood-storage-proof
exit=0
ok: built storage.main -> /tmp/blood-storage-proof
```

### 1.5 `go vet`

```text
$ cd go && go vet -tags parityblood ./parityblood/storage/
exit=0
(no output; vet_bytes=0)
```

### 1.6 Go parity tests with `-v -count=1`

```text
$ cd go && go test -tags parityblood ./parityblood/storage -v -count=1
exit=0
=== RUN   TestSchemaAndPragmas
--- PASS: TestSchemaAndPragmas (0.01s)
=== RUN   TestFillRoundTripAndCrossReads
--- PASS: TestFillRoundTripAndCrossReads (0.07s)
=== RUN   TestLegacyMigrationParity
--- PASS: TestLegacyMigrationParity (0.02s)
=== RUN   TestWALInterop
=== RUN   TestWALInterop/GoHoldsWALBloodReads
=== RUN   TestWALInterop/BloodHoldsWALGoReads
--- PASS: TestWALInterop (0.01s)
    --- PASS: TestWALInterop/GoHoldsWALBloodReads (0.00s)
    --- PASS: TestWALInterop/BloodHoldsWALGoReads (0.01s)
=== RUN   TestConcurrentWriters
    parity_test.go:691: concurrent writers rows=12000 transitions=662 go=6000 blood=6000
--- PASS: TestConcurrentWriters (7.07s)
=== RUN   TestCrashSafety
--- PASS: TestCrashSafety (0.12s)
=== RUN   TestCrashSafetyRandomSoak
    parity_test.go:729: random seed=1797977043227690213
    parity_test.go:748: round=0 tag=soak-r00 kill_delay_ms=23
    parity_test.go:855: round=0 blood_committed=938 integrity=ok go_rows=12000 db_bytes=1253376 wal_bytes=0
    parity_test.go:748: round=1 tag=soak-r01 kill_delay_ms=46
    parity_test.go:855: round=1 blood_committed=2994 integrity=ok go_rows=12000 db_bytes=2789376 wal_bytes=0
    parity_test.go:748: round=2 tag=soak-r02 kill_delay_ms=21
    parity_test.go:855: round=2 blood_committed=1977 integrity=ok go_rows=12000 db_bytes=4206592 wal_bytes=0
    parity_test.go:748: round=3 tag=soak-r03 kill_delay_ms=6
    parity_test.go:855: round=3 blood_committed=2029 integrity=ok go_rows=12000 db_bytes=5623808 wal_bytes=0
    parity_test.go:748: round=4 tag=soak-r04 kill_delay_ms=12
    parity_test.go:855: round=4 blood_committed=2634 integrity=ok go_rows=12000 db_bytes=7184384 wal_bytes=0
    parity_test.go:748: round=5 tag=soak-r05 kill_delay_ms=9
    parity_test.go:855: round=5 blood_committed=2637 integrity=ok go_rows=12000 db_bytes=8708096 wal_bytes=0
--- PASS: TestCrashSafetyRandomSoak (1.77s)
=== RUN   TestFileModesParity
=== RUN   TestFileModesParity/new_umask_0002
=== RUN   TestFileModesParity/existing_umask_0002
=== RUN   TestFileModesParity/new_umask_0022
=== RUN   TestFileModesParity/existing_umask_0022
--- PASS: TestFileModesParity (0.03s)
    --- PASS: TestFileModesParity/new_umask_0002 (0.01s)
    --- PASS: TestFileModesParity/existing_umask_0002 (0.01s)
    --- PASS: TestFileModesParity/new_umask_0022 (0.01s)
    --- PASS: TestFileModesParity/existing_umask_0022 (0.01s)
=== RUN   TestJobUpdateDeleteParity
--- PASS: TestJobUpdateDeleteParity (0.01s)
=== RUN   TestTimings
    parity_test.go:1103: timings samples=31 blood_open_read_median_ns=115862 go_open_read_median_ns=149239 blood_write_tx_median_ns=24012 go_write_tx_median_ns=17996
--- PASS: TestTimings (0.03s)
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/storage	9.733s
```

### 1.7 Same parity tests three more times in a row

```text
$ cd go && for i in 1 2 3; do echo "=== parity run $i ==="; go test -tags parityblood ./parityblood/storage -v -count=1; echo "exit=$?"; done
=== parity run 1 ===
=== RUN   TestSchemaAndPragmas
--- PASS: TestSchemaAndPragmas (0.01s)
=== RUN   TestFillRoundTripAndCrossReads
--- PASS: TestFillRoundTripAndCrossReads (0.07s)
=== RUN   TestLegacyMigrationParity
--- PASS: TestLegacyMigrationParity (0.02s)
=== RUN   TestWALInterop
=== RUN   TestWALInterop/GoHoldsWALBloodReads
=== RUN   TestWALInterop/BloodHoldsWALGoReads
--- PASS: TestWALInterop (0.01s)
    --- PASS: TestWALInterop/GoHoldsWALBloodReads (0.00s)
    --- PASS: TestWALInterop/BloodHoldsWALGoReads (0.01s)
=== RUN   TestConcurrentWriters
    parity_test.go:691: concurrent writers rows=12000 transitions=693 go=6000 blood=6000
--- PASS: TestConcurrentWriters (7.40s)
=== RUN   TestCrashSafety
--- PASS: TestCrashSafety (0.12s)
=== RUN   TestCrashSafetyRandomSoak
    parity_test.go:729: random seed=1797977053422456143
    parity_test.go:748: round=0 tag=soak-r00 kill_delay_ms=37
    parity_test.go:855: round=0 blood_committed=1697 integrity=ok go_rows=12000 db_bytes=1380352 wal_bytes=0
    parity_test.go:748: round=1 tag=soak-r01 kill_delay_ms=37
    parity_test.go:855: round=1 blood_committed=2473 integrity=ok go_rows=12000 db_bytes=2834432 wal_bytes=0
    parity_test.go:748: round=2 tag=soak-r02 kill_delay_ms=46
    parity_test.go:855: round=2 blood_committed=1972 integrity=ok go_rows=12000 db_bytes=4251648 wal_bytes=0
    parity_test.go:748: round=3 tag=soak-r03 kill_delay_ms=45
    parity_test.go:855: round=3 blood_committed=3991 integrity=ok go_rows=12000 db_bytes=6021120 wal_bytes=0
    parity_test.go:748: round=4 tag=soak-r04 kill_delay_ms=49
    parity_test.go:855: round=4 blood_committed=4599 integrity=ok go_rows=12000 db_bytes=7933952 wal_bytes=0
    parity_test.go:748: round=5 tag=soak-r05 kill_delay_ms=45
    parity_test.go:855: round=5 blood_committed=4888 integrity=ok go_rows=12000 db_bytes=9895936 wal_bytes=0
--- PASS: TestCrashSafetyRandomSoak (2.05s)
=== RUN   TestFileModesParity
=== RUN   TestFileModesParity/new_umask_0002
=== RUN   TestFileModesParity/existing_umask_0002
=== RUN   TestFileModesParity/new_umask_0022
=== RUN   TestFileModesParity/existing_umask_0022
--- PASS: TestFileModesParity (0.03s)
    --- PASS: TestFileModesParity/new_umask_0002 (0.01s)
    --- PASS: TestFileModesParity/existing_umask_0002 (0.01s)
    --- PASS: TestFileModesParity/new_umask_0022 (0.01s)
    --- PASS: TestFileModesParity/existing_umask_0022 (0.01s)
=== RUN   TestJobUpdateDeleteParity
--- PASS: TestJobUpdateDeleteParity (0.01s)
=== RUN   TestTimings
    parity_test.go:1103: timings samples=31 blood_open_read_median_ns=115570 go_open_read_median_ns=103082 blood_write_tx_median_ns=24351 go_write_tx_median_ns=13110
--- PASS: TestTimings (0.03s)
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/storage	10.309s
exit=0
=== parity run 2 ===
=== RUN   TestSchemaAndPragmas
--- PASS: TestSchemaAndPragmas (0.01s)
=== RUN   TestFillRoundTripAndCrossReads
--- PASS: TestFillRoundTripAndCrossReads (0.08s)
=== RUN   TestLegacyMigrationParity
--- PASS: TestLegacyMigrationParity (0.03s)
=== RUN   TestWALInterop
=== RUN   TestWALInterop/GoHoldsWALBloodReads
=== RUN   TestWALInterop/BloodHoldsWALGoReads
--- PASS: TestWALInterop (0.02s)
    --- PASS: TestWALInterop/GoHoldsWALBloodReads (0.01s)
    --- PASS: TestWALInterop/BloodHoldsWALGoReads (0.01s)
=== RUN   TestConcurrentWriters
    parity_test.go:691: concurrent writers rows=12000 transitions=738 go=6000 blood=6000
--- PASS: TestConcurrentWriters (7.38s)
=== RUN   TestCrashSafety
--- PASS: TestCrashSafety (0.12s)
=== RUN   TestCrashSafetyRandomSoak
    parity_test.go:729: random seed=1797977063951773929
    parity_test.go:748: round=0 tag=soak-r00 kill_delay_ms=24
    parity_test.go:855: round=0 blood_committed=1122 integrity=ok go_rows=12000 db_bytes=1286144 wal_bytes=0
    parity_test.go:748: round=1 tag=soak-r01 kill_delay_ms=24
    parity_test.go:855: round=1 blood_committed=1525 integrity=ok go_rows=12000 db_bytes=2572288 wal_bytes=0
    parity_test.go:748: round=2 tag=soak-r02 kill_delay_ms=40
    parity_test.go:855: round=2 blood_committed=3165 integrity=ok go_rows=12000 db_bytes=4202496 wal_bytes=0
    parity_test.go:748: round=3 tag=soak-r03 kill_delay_ms=15
    parity_test.go:855: round=3 blood_committed=2325 integrity=ok go_rows=12000 db_bytes=5668864 wal_bytes=0
    parity_test.go:748: round=4 tag=soak-r04 kill_delay_ms=30
    parity_test.go:855: round=4 blood_committed=3737 integrity=ok go_rows=12000 db_bytes=7430144 wal_bytes=0
    parity_test.go:748: round=5 tag=soak-r05 kill_delay_ms=25
    parity_test.go:855: round=5 blood_committed=3869 integrity=ok go_rows=12000 db_bytes=9125888 wal_bytes=0
--- PASS: TestCrashSafetyRandomSoak (1.86s)
=== RUN   TestFileModesParity
=== RUN   TestFileModesParity/new_umask_0002
=== RUN   TestFileModesParity/existing_umask_0002
=== RUN   TestFileModesParity/new_umask_0022
=== RUN   TestFileModesParity/existing_umask_0022
--- PASS: TestFileModesParity (0.03s)
    --- PASS: TestFileModesParity/new_umask_0002 (0.01s)
    --- PASS: TestFileModesParity/existing_umask_0002 (0.01s)
    --- PASS: TestFileModesParity/new_umask_0022 (0.01s)
    --- PASS: TestFileModesParity/existing_umask_0022 (0.01s)
=== RUN   TestJobUpdateDeleteParity
--- PASS: TestJobUpdateDeleteParity (0.01s)
=== RUN   TestTimings
    parity_test.go:1103: timings samples=31 blood_open_read_median_ns=114881 go_open_read_median_ns=150006 blood_write_tx_median_ns=24313 go_write_tx_median_ns=18126
--- PASS: TestTimings (0.03s)
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/storage	10.154s
exit=0
=== parity run 3 ===
=== RUN   TestSchemaAndPragmas
--- PASS: TestSchemaAndPragmas (0.01s)
=== RUN   TestFillRoundTripAndCrossReads
--- PASS: TestFillRoundTripAndCrossReads (0.07s)
=== RUN   TestLegacyMigrationParity
--- PASS: TestLegacyMigrationParity (0.02s)
=== RUN   TestWALInterop
=== RUN   TestWALInterop/GoHoldsWALBloodReads
=== RUN   TestWALInterop/BloodHoldsWALGoReads
--- PASS: TestWALInterop (0.01s)
    --- PASS: TestWALInterop/GoHoldsWALBloodReads (0.00s)
    --- PASS: TestWALInterop/BloodHoldsWALGoReads (0.01s)
=== RUN   TestConcurrentWriters
    parity_test.go:691: concurrent writers rows=12000 transitions=594 go=6000 blood=6000
--- PASS: TestConcurrentWriters (7.40s)
=== RUN   TestCrashSafety
--- PASS: TestCrashSafety (0.12s)
=== RUN   TestCrashSafetyRandomSoak
    parity_test.go:729: random seed=1797977074264450044
    parity_test.go:748: round=0 tag=soak-r00 kill_delay_ms=36
    parity_test.go:855: round=0 blood_committed=1639 integrity=ok go_rows=12000 db_bytes=1372160 wal_bytes=0
    parity_test.go:748: round=1 tag=soak-r01 kill_delay_ms=34
    parity_test.go:855: round=1 blood_committed=2319 integrity=ok go_rows=12000 db_bytes=2793472 wal_bytes=0
    parity_test.go:748: round=2 tag=soak-r02 kill_delay_ms=45
    parity_test.go:855: round=2 blood_committed=3453 integrity=ok go_rows=12000 db_bytes=4472832 wal_bytes=0
    parity_test.go:748: round=3 tag=soak-r03 kill_delay_ms=24
    parity_test.go:855: round=3 blood_committed=2727 integrity=ok go_rows=12000 db_bytes=5996544 wal_bytes=0
    parity_test.go:748: round=4 tag=soak-r04 kill_delay_ms=39
    parity_test.go:855: round=4 blood_committed=3932 integrity=ok go_rows=12000 db_bytes=7835648 wal_bytes=0
    parity_test.go:748: round=5 tag=soak-r05 kill_delay_ms=11
    parity_test.go:855: round=5 blood_committed=3057 integrity=ok go_rows=12000 db_bytes=9408512 wal_bytes=0
--- PASS: TestCrashSafetyRandomSoak (1.88s)
=== RUN   TestFileModesParity
=== RUN   TestFileModesParity/new_umask_0002
=== RUN   TestFileModesParity/existing_umask_0002
=== RUN   TestFileModesParity/new_umask_0022
=== RUN   TestFileModesParity/existing_umask_0022
--- PASS: TestFileModesParity (0.03s)
    --- PASS: TestFileModesParity/new_umask_0002 (0.01s)
    --- PASS: TestFileModesParity/existing_umask_0002 (0.01s)
    --- PASS: TestFileModesParity/new_umask_0022 (0.01s)
    --- PASS: TestFileModesParity/existing_umask_0022 (0.01s)
=== RUN   TestJobUpdateDeleteParity
--- PASS: TestJobUpdateDeleteParity (0.01s)
=== RUN   TestTimings
    parity_test.go:1103: timings samples=31 blood_open_read_median_ns=115344 go_open_read_median_ns=104025 blood_write_tx_median_ns=24428 go_write_tx_median_ns=12687
--- PASS: TestTimings (0.03s)
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/storage	10.165s
exit=0
```

## 2. Timings (requirement 7)

Fresh single-run medians (31 samples per side; raw test log above):

| Side | open + one read median | one write transaction median |
| --- | ---: | ---: |
| Go (modernc.org/sqlite, same DSN/schema) | 149239 ns (~0.149 ms) | 17996 ns (~0.018 ms) |
| Blood (`bsqlite`, same schema) | 115862 ns (~0.116 ms) | 24012 ns (~0.024 ms) |

Three consecutive runs: blood open/read `115570`, `114881`, `115344` ns; Go open/read `103082`, `150006`, `104025` ns; blood write-tx `24351`, `24313`, `24428` ns; Go write-tx `13110`, `18126`, `12687` ns.

Method unchanged: Go opens fresh `database/sql` connection with reference DSN pragmas, pings, runs `SELECT pid FROM sessions ORDER BY pid LIMIT 1`, closes; Blood `bench-open-read` opens fresh read-only `bsqlite.Database.open`, runs same SELECT, closes. Go write-tx loops `Begin` / parameterized job INSERT / `Commit`; Blood loops `Database.transaction` / `insert_job`. Median of 31 sorted samples.

## 3. Mutation check

Temporary mutation in `blood/storage/ops.blood`: `list_session_stats` estimated-token expression changed from `/ 4.0` to `/ 5.0`; `blood check` still returned `ok`; parity failed:

```text
$ cd go && go test -tags parityblood ./parityblood/storage -run '^TestFillRoundTripAndCrossReads$' -v -count=1
exit=1
=== RUN   TestFillRoundTripAndCrossReads
    parity_test.go:255: Blood summary of Go DB differs from Go reference
        --- Go ---
        session	9007199254740993	I1700000000400	9223372036854775000	1700000000300	4000000001	7	4000000008	0.99999999825	3000000000	9000000000	50000000000	40000000000	10000000000	20000000000	1234567890123	308641972531	5000000000	4000000001	3000000002	4000000003	5000000004
        session	101	N	1700000000100	1700000000200	3	1	4	0.75	2	9	900	400	300	200	500	125	2	1	3	1	25
        tool	101		0	0	0	0
        tool	101	636176655f5f67726570	4	400	200	200
        tool	101	636176655f5f72656164	5	500	200	300
        tool	101	e5b7a5e585b7	1	2	3	4
        budget	101		0	0	0	N
        budget	101	636176655f5f72656164	2000	800	800	4000
        budget	101	6e6f4d6178	100	40	40	N
        budget	101	e5b7a5e585b7	12.7	2.5	1.25	-5.5
        bounce	101		0	0	0
        bounce	101	2e7473	2	1	25
        bounce	101	2ee697a5e69cac	1	2	3
        live	101
        lifetime	3	9000000010	50000000100	40000000040	10000000005	20000000007	1234567890183	4000000006	8	5000000003	4000000005	3000000004	1700000000300	4000000004	5000000029
        archive	617263682d6c61726765	1048609	1234567890123	1700000000020	2f666978747572652f61726368697665732f617263682d6c617267652e747874
        archive	617263682d756e69636f64652de5b0be	23	5000000000	1700000000015	2f666978747572652f61726368697665732f617263682d756e69636f64652e747874
        archive	617263682d656d707479	0	0	1700000000010	
        atot	3	1239567890123
        job	6a6f622d6e756c6c	77	7331		N	9223372036854775001	N	N	N	72756e6e696e67	
        job	6a6f622d656d7074792d776f726b646972	79	7331		S	1700000000510	N	N	N	6b696c6c6564	
        job	6a6f622d756e69636f64652de5b0be	78	7332	6563686f202768c3a96c6c6f20e4b896e7958c2720262620736c6565702031	S2f746d702f776f726b2fe697a5e69cace8aa9e	1700000000500	I1700000000600	I137	S5349474b494c4c	657869746564	2f746d702f6a6f622de5b0be2e6c6f67
        running	6a6f622d6e756c6c
        sessjob	6a6f622d6e756c6c
        sessjob	6a6f622d656d7074792d776f726b646972
        endedbefore	6a6f622d656d7074792d776f726b646972
        endedbefore	6a6f622d756e69636f64652de5b0be
        getjob	job-null	found
        getjob	missing	missing
        
        --- Blood ---
        session	9007199254740993	I1700000000400	9223372036854775000	1700000000300	4000000001	7	4000000008	0.99999999825	3000000000	9000000000	50000000000	40000000000	10000000000	20000000000	1234567890123	246913578025	5000000000	4000000001	3000000002	4000000003	5000000004
        session	101	N	1700000000100	1700000000200	3	1	4	0.75	2	9	900	400	300	200	500	100	2	1	3	1	25
        tool	101		0	0	0	0
        tool	101	636176655f5f67726570	4	400	200	200
        tool	101	636176655f5f72656164	5	500	200	300
        tool	101	e5b7a5e585b7	1	2	3	4
        budget	101		0	0	0	N
        budget	101	636176655f5f72656164	2000	800	800	4000
        budget	101	6e6f4d6178	100	40	40	N
        budget	101	e5b7a5e585b7	12.7	2.5	1.25	-5.5
        bounce	101		0	0	0
        bounce	101	2e7473	2	1	25
        bounce	101	2ee697a5e69cac	1	2	3
        live	101
        lifetime	3	9000000010	50000000100	40000000040	10000000005	20000000007	1234567890183	4000000006	8	5000000003	4000000005	3000000004	1700000000300	4000000004	5000000029
        archive	617263682d6c61726765	1048609	1234567890123	1700000000020	2f666978747572652f61726368697665732f617263682d6c617267652e747874
        archive	617263682d756e69636f64652de5b0be	23	5000000000	1700000000015	2f666978747572652f61726368697665732f617263682d756e69636f64652e747874
        archive	617263682d656d707479	0	0	1700000000010	
        atot	3	1239567890123
        job	6a6f622d6e756c6c	77	7331		N	9223372036854775001	N	N	N	72756e6e696e67	
        job	6a6f622d656d7074792d776f726b646972	79	7331		S	1700000000510	N	N	N	6b696c6c6564	
        job	6a6f622d756e69636f64652de5b0be	78	7332	6563686f202768c3a96c6c6f20e4b896e7958c2720262620736c6565702031	S2f746d702f776f726b2fe697a5e69cace8aa9e	1700000000500	I1700000000600	I137	S5349474b494c4c	657869746564	2f746d702f6a6f622de5b0be2e6c6f67
        running	6a6f622d6e756c6c
        sessjob	6a6f622d6e756c6c
        sessjob	6a6f622d656d7074792d776f726b646972
        endedbefore	6a6f622d656d7074792d776f726b646972
        endedbefore	6a6f622d756e69636f64652de5b0be
        getjob	job-null	found
        getjob	missing	missing
--- FAIL: TestFillRoundTripAndCrossReads (0.07s)
FAIL
FAIL	github.com/groobybugs/cave-tools/go/parityblood/storage	1.120s
FAIL
```

Restored exact line; `blood check` returned `ok: check`; parity passed:

```text
$ cd go && go test -tags parityblood ./parityblood/storage -run '^TestFillRoundTripAndCrossReads$' -v -count=1
exit=0
=== RUN   TestFillRoundTripAndCrossReads
--- PASS: TestFillRoundTripAndCrossReads (0.07s)
PASS
ok  	github.com/groobybugs/cave-tools/go/parityblood/storage	1.110s
```

## 4. Capability table

Normalized volatile values only (unchanged):

- `read_registry.last_read_at`: timestamps normalized to `TS` in Go-vs-Blood dump comparisons; `path` and `hash` compared exactly.
- Temporary data-dir prefix in migrated `archive_meta.content_path`: normalized to `<DATA>`; archive ID/command/size/created_at compared exactly.

All schema text, pragmas, rows, API summaries and job-op outputs are compared byte-for-byte.

| Capability | Status | Evidence / file:line or test name |
| --- | --- | --- |
| SQLite schema/indexes byte-identical in `sqlite_schema` | PASS | `TestSchemaAndPragmas`; `blood/storage/storage.blood:3` (`SCHEMA_SQL`) |
| Pragmas `journal_mode=wal`, `synchronous=1`, `busy_timeout=5000`, `user_version=0` | PASS | `TestSchemaAndPragmas`; `blood/storage/storage.blood:465`, `:510` |
| Legacy migration marker + lifetime/sessions/read_registry/archives migration from older partial DB | PASS | `TestLegacyMigrationParity`; `blood/storage/migrate.blood:105`, `:235`, `:275`, `:294`, `:341`, `:377` |
| Go creates/fills → Blood reads; Blood creates/fills → Go reads (NULLs, empty, Unicode, >1 MiB, 64-bit) | PASS | `TestFillRoundTripAndCrossReads`; `blood/storage/cli.blood:74`, `:497`; edge checks in test |
| Session stats upsert/list/mark-ended/lifetime + tool/bounce/budget rows | PASS | `TestFillRoundTripAndCrossReads`; `blood/storage/ops.blood:144`, `:215`, `:224`, `:317`, `:322` |
| Archives record/list/stats/delete | PASS | `TestFillRoundTripAndCrossReads`; `blood/storage/ops.blood:390`, `:397`, `:412`, `:418` |
| Job insert/get/list/running/ended-before + **update optional fields + delete** | PASS | `TestFillRoundTripAndCrossReads`; `TestJobUpdateDeleteParity`; `blood/storage/cli.blood:568` (`job-ops`), `:420` (`job_line`); Go helper `go-job-ops` (`helpers_test.go:115`) |
| Read registry register | PASS | `TestFillRoundTripAndCrossReads`; `blood/storage/ops.blood:372`, `:379` |
| WAL interop both directions (live uncheckpointed WAL, committed rows only) | PASS | `TestWALInterop/GoHoldsWALBloodReads`, `TestWALInterop/BloodHoldsWALGoReads`; `blood/storage/cli.blood:258` |
| Concurrency: barrier-synchronized 4 processes (2 Go + 2 Blood), 3000 writes each, commit-order interleaving asserted, no Busy/loss/duplicates, `integrity_check=ok` | PASS | `TestConcurrentWriters` (`parity_test.go:590`); Blood `write-many` `cli.blood:290`; Go helper `case "go-writer"` `helpers_test.go:544`; file:line gate |
| Crash safety deterministic: kill -9 Blood mid-transaction ×20 | PASS | `TestCrashSafety` (`parity_test.go:694`); `cli.blood:342` |
| Crash safety random soak: random-delay kill of committing Blood loop ×6 rounds while Go writes concurrently, auto checkpoints enabled, integrity/no gaps/no lost Go rows, seed logged | PASS | `TestCrashSafetyRandomSoak` (`parity_test.go:719`); `cli.blood:529` sets `PRAGMA wal_autocheckpoint=100`; raw output includes seed, delays, committed counts, db_bytes/wal_bytes |
| File/dir modes match Go: 0700 data/jobs/archives, 0600 db/wal/shm under umask 0002 and 0022, new and existing paths | PASS | `TestFileModesParity` (`parity_test.go:955`); `blood/storage/storage.blood:415`, `:434`, `:459`, `:465`, `:510` |
| No hardcoded machine paths in tests | PASS | `helpers_test.go:38` (`findBlood`: `BLOOD_BIN` → `PATH` → `$HOME/.local/blood/blood`); `parity_test.go` uses `os.MkdirTemp("", ...)`; grep for `/tmp/opencode` and `~` in `go/parityblood` and `blood/storage` found no matches |
| Open + one read / one write transaction timings median of 31 | PASS | `TestTimings` (`parity_test.go:1031`); raw medians in Section 2 |
| Package-global cached `*sql.DB` singleton / `SetMaxOpenConns(1)` | GAP | `go/internal/storage/db.go:313`, `:345`; Blood opens linear `bsqlite.Database` per open/CLI invocation (`storage.blood:465`, `:510`) |
| `MarkSessionEnded` current-time default variadic wrapper | GAP | `go/internal/storage/db.go:1104`; Blood exposes explicit timestamp `mark_session_ended_at(db, pid, ts)` (`ops.blood:317`) |
| Typed `JobState` enum and generic Go `Optional[T]` | GAP (type shape) | `go/internal/storage/db.go:195`, `:224`; Blood uses `str` state and `OptionalI64`/`OptionalStr` (`storage.blood:228-254`); runtime parity now covered by `TestJobUpdateDeleteParity` |
| Standalone `BudgetConfig.MarshalJSON` / non-finite JSON edge | GAP (API shape) | `go/internal/storage/db.go:59`; Blood internal `marshal_budgets`/`push_json_number` (`ops.blood:12`, `:34`); JSON bytes/field order/fractions parity through DB, no public derive and NaN/Inf not cross-parity tested |
| Go error type/text parity | GAP | Go wrapped `error` / `sql.ErrNoRows` vs Blood `bsqlite.Error` (`Sql`, `Busy`, `Io`, …); tests compare results, not error prose |
| Legacy migration edge strictness: sessions-dir ENOTDIR, symlink archive prefix, invalid UTF-8 legacy files, JS `Trim` vs Blood `.trim()` | GAP | Go `db.go:616`, `:763`, `:786`; Blood `migrate.blood:16`, `:275`, `:294`, `:341`; valid legacy fixtures match exactly |

WAL/locking feasibility: `bsqlite` shares SQLite files safely with Go in both directions, including live WAL + `-shm`, cross-process writers, random kill -9 with active checkpoints, and `integrity_check=ok`. No C `libsqlite3` fallback used.

## 5. Blood findings, bugs / missing APIs and minimal reproducers

### 5.1 `Database.query_params` rejects read PRAGMA statements

Minimal reproducer:

```blood
let db = bsqlite.Database.open_rw("/tmp/repro.db")?
defer bsqlite.Database.close(move db)
let _ = db.exec("PRAGMA journal_mode=WAL")?
let rows = db.query_params("PRAGMA journal_mode", [])? // observed: Err(Error.Sql { at: 0 })
```

Observed raw probe output:

```text
err=Error.Sql { at: 0 }
```

Workaround: `prepare` + `step` + `finish` in `pragma_text`/`pragma_i64` (`blood/storage/storage.blood:374`, `:397`).

### 5.2 `Database.open_rw` can return `Error.Busy` immediately under concurrent writers

`set_busy_timeout` is after open, and no timeout parameter exists on `open_rw`/`open_writer`. Two-process reproducer:

```blood
// process A: open_rw, BEGIN IMMEDIATE, INSERT ..., sleep(10s)
// process B concurrently:
let b = bsqlite.Database.open_rw(dbPath)? // observed failure mode: Error.Busy
```

Observed raw failure before workaround:

```text
writer b2 failed: exit status 1
blood failure: Busy
```

Workaround: retry `open_rw`, setup, and open_db migration on `Error.Busy` with short sleep (`storage.blood:465`, `:510`). All concurrency and soak tests now pass.

### 5.3 Missing path-based chmod API / sidecar creation modes

`std.sys.Fs` has no path-based chmod; only fd-based `std.sys.set_file_mode`. bsqlite creates WAL/SHM with default umask modes (observed 0644 under 0022 / 0664 under 0002) and creates `jobs`/`archives` dirs was removed to match Go (`open_db` now only creates data dir and tightens existing jobs/archives). Not BLOCKED: `std.sys.set_file_mode(fd, mode)` works on an `open(.Read)` descriptor for files and directories. Blood precreates empty WAL and zeroed 32 KiB `-shm` at 0600 and re-tightens existing db/wal/shm on open (`storage.blood:415`, `:434`, `:459`); `TestFileModesParity` proves exact Go parity under both umasks for new and existing paths.

## 6. git status and diff stat

```text
$ git status --short
?? blood/
?? go/parityblood/

$ git diff --stat
(no output: all added files are untracked new files)
```

Supplementary `git status --short --untracked-files=all`:

```text
?? blood/storage/.gitignore
?? blood/storage/PROOF.md
?? blood/storage/cli.blood
?? blood/storage/migrate.blood
?? blood/storage/ops.blood
?? blood/storage/package.blood
?? blood/storage/package.lock
?? blood/storage/storage.blood
?? blood/storage/storage_tests.blood
?? go/parityblood/storage/helpers_test.go
?? go/parityblood/storage/parity_test.go
```
