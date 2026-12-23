//go:build parityblood

package cavestorage

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/storage"
)

// sqlBoth executes a statement on both engines and requires success.
func sqlBoth(t *testing.T, g caller, stG *testState, b caller, stB *testState, query string) {
	t.Helper()
	if !pairedCall[bool](t, g, stG, b, stB, "sql_exec", map[string]any{"query": query}) {
		t.Fatalf("sql_exec returned false for %q", query)
	}
}

func optIntSQL(v *int64) string {
	if v == nil {
		return "NULL"
	}
	return fmt.Sprintf("%d", *v)
}

func TestOrderByTieDeterministicParity(t *testing.T) {
	stG, stB := newState(t), newState(t)
	g := startGoClient(t, stG)
	b := startProbe(t)
	// Initialize both DBs/schema before raw SQL fixtures.
	var initG, initB []storage.SessionStatsRow
	if err := g.call("list_session_stats", map[string]any{"includeEnded": true}, &initG); err != nil {
		t.Fatal(err)
	}
	if err := b.call("list_session_stats", stB.baseArgs(), &initB); err != nil {
		t.Fatal(err)
	}

	// sessions: ties on updated_at across both includeEnded queries, including
	// rows updated to a tie, deleted and reinserted under the same pid.
	for _, q := range []string{
		"INSERT INTO sessions (pid, session_start, updated_at, ended_at) VALUES (10, 1, 100, NULL)",
		"INSERT INTO sessions (pid, session_start, updated_at, ended_at) VALUES (20, 1, 100, 50)",
		"INSERT INTO sessions (pid, session_start, updated_at, ended_at) VALUES (30, 1, 100, NULL)",
		"INSERT INTO sessions (pid, session_start, updated_at, ended_at) VALUES (40, 1, 200, 80)",
		"INSERT INTO sessions (pid, session_start, updated_at, ended_at) VALUES (50, 1, 100, NULL)",
		"UPDATE sessions SET updated_at = 100 WHERE pid = 40",
		"UPDATE sessions SET ended_at = NULL WHERE pid = 20",
		"DELETE FROM sessions WHERE pid = 20",
		"INSERT INTO sessions (pid, session_start, updated_at, ended_at) VALUES (20, 99, 100, NULL)",
		"UPDATE sessions SET updated_at = 300 WHERE pid = 30",
	} {
		sqlBoth(t, g, stG, b, stB, q)
	}
	for _, inc := range []bool{true, false} {
		pairedCall[[]storage.SessionStatsRow](t, g, stG, b, stB, "list_session_stats", map[string]any{"includeEnded": inc})
	}

	// archive_meta: tied created_at with rowids deliberately unrelated to id
	// lexical order; update one row, delete and reinsert another.
	for _, q := range []string{
		"INSERT INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES ('arch-z', 'c', 1, 500, '/arch/z')",
		"INSERT INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES ('arch-a', 'c', 1, 500, '/arch/a')",
		"INSERT INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES ('arch-m', 'c', 1, 500, '/arch/m')",
		"INSERT INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES ('arch-b', 'c', 1, 600, '/arch/b')",
		"INSERT INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES ('arch-c', 'c', 1, 500, '/arch/c')",
		"UPDATE archive_meta SET command = 'updated' WHERE id = 'arch-a'",
		"DELETE FROM archive_meta WHERE id = 'arch-m'",
		"INSERT INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES ('arch-m', 'reinserted', 2, 500, '/arch/m2')",
	} {
		sqlBoth(t, g, stG, b, stB, q)
	}
	var ga, ba []storage.ArchiveEntry
	if err := g.call("list_archives", map[string]any{}, &ga); err != nil {
		t.Fatal(err)
	}
	if err := b.call("list_archives", stB.baseArgs(), &ba); err != nil {
		t.Fatal(err)
	}
	assertArchivesMatch(t, ba, ga, stG.data, stB.data)

	// jobs: ties on started_at across all four job queries.
	jobInsert := func(id string, pid int64, sess string, started int64, ended *int64, state string) string {
		return fmt.Sprintf("INSERT INTO jobs (job_id, pid, session_id, command, workdir, started_at, ended_at, exit_code, signal, state, log_path) VALUES ('%s', %d, '%s', 'c', NULL, %d, %s, 0, NULL, '%s', '')",
			id, pid, sess, started, optIntSQL(ended), state)
	}
	ended := int64(1100)
	for _, q := range []string{
		jobInsert("j-z", 1, "s1", 1000, nil, "running"),
		jobInsert("j-a", 2, "s1", 1000, &ended, "exited"),
		jobInsert("j-m", 3, "s2", 1000, nil, "running"),
		jobInsert("j-b", 4, "s1", 1000, &ended, "killed"),
		jobInsert("j-y", 5, "s2", 1000, &ended, "exited"),
		jobInsert("j-c", 6, "s1", 1000, nil, "running"),
		jobInsert("j-new", 7, "s1", 2000, &ended, "exited"),
		"UPDATE jobs SET state = 'exited' WHERE job_id = 'j-c'",
		"UPDATE jobs SET session_id = 's2', state = 'running' WHERE job_id = 'j-c'",
		"DELETE FROM jobs WHERE job_id = 'j-a'",
		jobInsert("j-a", 2, "s1", 1000, &ended, "exited"),
		"DELETE FROM jobs WHERE job_id = 'j-m'",
		jobInsert("j-m", 3, "s2", 1000, nil, "running"),
	} {
		sqlBoth(t, g, stG, b, stB, q)
	}
	for _, sid := range []any{nil, "s1", "s2", "s3"} {
		pairedCall[[]storage.JobRecord](t, g, stG, b, stB, "list_jobs", map[string]any{"sessionId": sid})
	}
	pairedCall[[]storage.JobRecord](t, g, stG, b, stB, "list_running_jobs", nil)
	for _, cutoff := range []int64{1000, 1001, 1500, 2000, 2001} {
		pairedCall[[]storage.JobRecord](t, g, stG, b, stB, "list_jobs_ended_before", map[string]any{"cutoffMs": cutoff})
	}
}

// TestSeededRandomOrderByTablesParity builds 200 seeded random tables with
// equal sort keys and rows updated, deleted and reinserted, then compares every
// public storage query that has an ORDER BY clause.
func TestSeededRandomOrderByTablesParity(t *testing.T) {
	stG, stB := newState(t), newState(t)
	g := startGoClient(t, stG)
	b := startProbe(t)
	var initG, initB []storage.SessionStatsRow
	if err := g.call("list_session_stats", map[string]any{"includeEnded": true}, &initG); err != nil {
		t.Fatal(err)
	}
	if err := b.call("list_session_stats", stB.baseArgs(), &initB); err != nil {
		t.Fatal(err)
	}

	const seeds = 200
	pidPool := []int64{1, 2, 3, 5, 8, 13, 21, 34, 55, 89, 144, 233, 377, 610, 987, 1597}
	timePool := []int64{100, 200, 300}
	startedPool := []int64{100, 200, 300}
	sessionPool := []string{"s1", "s2", "s3"}
	statePool := []string{"running", "exited", "killed", "lost"}

	for seed := int64(1); seed <= seeds; seed++ {
		rng := rand.New(rand.NewSource(seed*7919 + 13))
		t.Run(fmt.Sprintf("seed_%03d", seed), func(t *testing.T) {
			for _, q := range []string{"DELETE FROM sessions", "DELETE FROM archive_meta", "DELETE FROM jobs"} {
				sqlBoth(t, g, stG, b, stB, q)
			}

			// Sessions: 6..12 rows over 3 updated_at values, guaranteed ties;
			// a mix of ended and open rows, plus updates/delete/reinsert.
			nS := 6 + rng.Intn(7)
			permP := rng.Perm(len(pidPool))
			pids := make([]int64, 0, nS)
			for i := 0; i < nS; i++ {
				pid := pidPool[permP[i]]
				pids = append(pids, pid)
				updated := timePool[rng.Intn(len(timePool))]
				endedStr := "NULL"
				switch {
				case i == 0:
					endedStr = "NULL"
				case i == 1:
					endedStr = "77"
				case rng.Intn(2) == 0:
					endedStr = fmt.Sprintf("%d", 10+rng.Intn(90))
				}
				start := 1 + rng.Intn(1000)
				sqlBoth(t, g, stG, b, stB, fmt.Sprintf("INSERT INTO sessions (pid, session_start, updated_at, ended_at) VALUES (%d, %d, %d, %s)", pid, start, updated, endedStr))
			}
			for i := 0; i < 2; i++ {
				pid := pids[rng.Intn(len(pids))]
				sqlBoth(t, g, stG, b, stB, fmt.Sprintf("UPDATE sessions SET updated_at = %d WHERE pid = %d", timePool[rng.Intn(len(timePool))], pid))
			}
			delPid := pids[rng.Intn(len(pids))]
			sqlBoth(t, g, stG, b, stB, fmt.Sprintf("DELETE FROM sessions WHERE pid = %d", delPid))
			endedRe := "NULL"
			if rng.Intn(2) == 0 {
				endedRe = fmt.Sprintf("%d", 100+rng.Intn(100))
			}
			sqlBoth(t, g, stG, b, stB, fmt.Sprintf("INSERT INTO sessions (pid, session_start, updated_at, ended_at) VALUES (%d, %d, %d, %s)",
				delPid, 1+rng.Intn(1000), timePool[rng.Intn(len(timePool))], endedRe))

			// Archive rows: 6..12 rows with 3 created_at values, then update,
			// delete and reinsert (new hidden rowid for the reinserted id).
			nA := 6 + rng.Intn(7)
			archIDs := make([]string, nA)
			for i := 0; i < nA; i++ {
				archIDs[i] = fmt.Sprintf("a-%d-%d", seed, i)
			}
			for _, idx := range rng.Perm(nA) {
				id := archIDs[idx]
				created := timePool[rng.Intn(len(timePool))]
				cmd := fmt.Sprintf("c-%d", rng.Intn(5))
				sqlBoth(t, g, stG, b, stB, fmt.Sprintf("INSERT INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES ('%s', '%s', %d, %d, '/arch/%s')",
					id, cmd, rng.Intn(1000), created, id))
			}
			for i := 0; i < 2; i++ {
				id := archIDs[rng.Intn(nA)]
				sqlBoth(t, g, stG, b, stB, fmt.Sprintf("UPDATE archive_meta SET created_at = %d, command = 'upd-%d' WHERE id = '%s'",
					timePool[rng.Intn(len(timePool))], i, id))
			}
			delArch := archIDs[rng.Intn(nA)]
			sqlBoth(t, g, stG, b, stB, fmt.Sprintf("DELETE FROM archive_meta WHERE id = '%s'", delArch))
			sqlBoth(t, g, stG, b, stB, fmt.Sprintf("INSERT INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES ('%s', 're', %d, %d, '/arch/%s-re')",
				delArch, rng.Intn(1000), timePool[rng.Intn(len(timePool))], delArch))

			// Jobs: 8..14 rows over 3 started_at values across sessions and
			// states, fixed tied running rows plus updates/delete/reinsert.
			nJ := 8 + rng.Intn(7)
			jobIDs := make([]string, nJ)
			for i := 0; i < nJ; i++ {
				jobIDs[i] = fmt.Sprintf("j-%d-%d", seed, i)
			}
			for _, idx := range rng.Perm(nJ) {
				id := jobIDs[idx]
				var started int64
				var sess, state string
				switch idx {
				case 0:
					started, sess, state = 100, "s1", "running"
				case 1:
					started, sess, state = 100, "s2", "running"
				case 2:
					started, sess, state = 200, "s1", "running"
				case 3:
					started, sess, state = 100, "s1", "exited"
				default:
					started = startedPool[rng.Intn(len(startedPool))]
					sess = sessionPool[rng.Intn(len(sessionPool))]
					state = statePool[rng.Intn(len(statePool))]
				}
				endedStr := "NULL"
				if rng.Intn(2) == 0 {
					endedStr = fmt.Sprintf("%d", 400+rng.Intn(500))
				}
				sqlBoth(t, g, stG, b, stB, fmt.Sprintf("INSERT INTO jobs (job_id, pid, session_id, command, workdir, started_at, ended_at, exit_code, signal, state, log_path) VALUES ('%s', %d, '%s', 'c', NULL, %d, %s, 0, NULL, '%s', '')",
					id, int64(1000+rng.Intn(9000)), sess, started, endedStr, state))
			}
			for i := 0; i < 2; i++ {
				id := jobIDs[4+rng.Intn(nJ-4)]
				sqlBoth(t, g, stG, b, stB, fmt.Sprintf("UPDATE jobs SET started_at = %d, session_id = '%s', state = '%s' WHERE job_id = '%s'",
					startedPool[rng.Intn(len(startedPool))], sessionPool[rng.Intn(len(sessionPool))], statePool[rng.Intn(len(statePool))], id))
			}
			delJob := jobIDs[4+rng.Intn(nJ-4)]
			sqlBoth(t, g, stG, b, stB, fmt.Sprintf("DELETE FROM jobs WHERE job_id = '%s'", delJob))
			sqlBoth(t, g, stG, b, stB, fmt.Sprintf("INSERT INTO jobs (job_id, pid, session_id, command, workdir, started_at, ended_at, exit_code, signal, state, log_path) VALUES ('%s', 77, '%s', 'reinserted', NULL, %d, 900, 0, NULL, '%s', '')",
				delJob, sessionPool[rng.Intn(len(sessionPool))], startedPool[rng.Intn(len(startedPool))], statePool[rng.Intn(len(statePool))]))

			// Every ORDER BY in storage/ops.blood:
			pairedCall[[]storage.SessionStatsRow](t, g, stG, b, stB, "list_session_stats", map[string]any{"includeEnded": true})
			pairedCall[[]storage.SessionStatsRow](t, g, stG, b, stB, "list_session_stats", map[string]any{"includeEnded": false})
			var ga, ba []storage.ArchiveEntry
			if err := g.call("list_archives", map[string]any{}, &ga); err != nil {
				t.Fatal(err)
			}
			if err := b.call("list_archives", stB.baseArgs(), &ba); err != nil {
				t.Fatal(err)
			}
			assertArchivesMatch(t, ba, ga, stG.data, stB.data)
			for _, sid := range []any{nil, "s1", "s2", "s3", "missing"} {
				pairedCall[[]storage.JobRecord](t, g, stG, b, stB, "list_jobs", map[string]any{"sessionId": sid})
			}
			pairedCall[[]storage.JobRecord](t, g, stG, b, stB, "list_running_jobs", nil)
			for _, cutoff := range []int64{100, 250, 400} {
				pairedCall[[]storage.JobRecord](t, g, stG, b, stB, "list_jobs_ended_before", map[string]any{"cutoffMs": cutoff})
			}
		})
	}
}
