//go:build parityblood

package delivery

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

type raceJobRow struct {
	found     bool
	state     string
	exitValid bool
	exitCode  int64
	signal    sql.NullString
	ended     bool
	pid       int64
}

func openRaceDB(root string) (*sql.DB, error) {
	dbPath := filepath.Join(root, "data", "cave-tools.db")
	return sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_pragma=busy_timeout(5000)")
}

func readRaceJobRows(t *testing.T, root string, jobIDs []string) map[string]raceJobRow {
	t.Helper()
	out := make(map[string]raceJobRow, len(jobIDs))
	db, err := openRaceDB(root)
	if err != nil {
		return out
	}
	defer db.Close()
	for _, id := range jobIDs {
		var row raceJobRow
		var exitCode sql.NullInt64
		var ended int
		err := db.QueryRow(
			"SELECT state, exit_code, signal, CASE WHEN ended_at IS NULL THEN 0 ELSE 1 END, pid FROM jobs WHERE job_id = ?",
			id,
		).Scan(&row.state, &exitCode, &row.signal, &ended, &row.pid)
		if err == nil {
			row.found = true
			row.exitValid = exitCode.Valid
			if exitCode.Valid {
				row.exitCode = exitCode.Int64
			}
			row.ended = ended != 0
		}
		out[id] = row
	}
	return out
}

func raceGroupAlive(pgid int64) bool {
	if pgid <= 0 {
		return false
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		text := string(raw)
		closeParen := strings.LastIndex(text, ")")
		if closeParen < 0 || closeParen+2 >= len(text) {
			continue
		}
		fields := strings.Fields(text[closeParen+2:])
		if len(fields) < 3 {
			continue
		}
		state := fields[0]
		pgrp, err := strconv.Atoi(fields[2])
		if err != nil || int64(pgrp) != pgid {
			continue
		}
		if state != "Z" && state != "X" && state != "x" {
			return true
		}
	}
	return false
}

func raceZombieChildren(pid int) []string {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		text := string(raw)
		closeParen := strings.LastIndex(text, ")")
		if closeParen < 0 || closeParen+2 >= len(text) {
			continue
		}
		fields := strings.Fields(text[closeParen+2:])
		if len(fields) < 2 {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil || ppid != pid || fields[0] != "Z" {
			continue
		}
		out = append(out, entry.Name()+":Z")
	}
	return out
}

func waitRaceJobsSettled(t *testing.T, root string, jobIDs []string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var pids []int64
	t.Cleanup(func() {
		for _, pid := range pids {
			if raceGroupAlive(pid) {
				_ = syscall.Kill(-int(pid), syscall.SIGKILL)
			}
		}
	})
	for {
		rows := readRaceJobRows(t, root, jobIDs)
		allDone := true
		var pending []string
		pids = pids[:0]
		for _, id := range jobIDs {
			row := rows[id]
			if row.pid > 0 {
				pids = append(pids, row.pid)
			}
			identityPath := filepath.Join(root, "data", "jobs", id+".identity.json")
			_, identityErr := os.Stat(identityPath)
			identityLeft := identityErr == nil
			groupAlive := raceGroupAlive(row.pid)
			ok := row.found && row.state == "exited" && row.exitValid && row.exitCode == 0 &&
				!row.signal.Valid && row.ended && !identityLeft && !groupAlive
			if !ok {
				allDone = false
				pending = append(pending, fmt.Sprintf("%s row=%+v identity=%v groupAlive=%v", id, row, identityLeft, groupAlive))
			}
		}
		if allDone {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("jobs did not all settle (%d/%d pending):\n%s", len(pending), len(jobIDs), strings.Join(pending, "\n"))
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func raceExtra() map[string]string {
	return map[string]string{
		"DELIVERY_PROBE_PIGGYBACK": "0",
		"CAVE_TOOLS_TASKS":         "0",
	}
}

func startRaceJob(t *testing.T, c *mcpClient, id, session string) string {
	t.Helper()
	resp := c.callTool(t, id, "cave__bash_start", map[string]any{
		"command":     "true",
		"description": "race true job",
	}, map[string]any{"sessionID": session})
	res := resultOf(t, resp)
	texts := contentTexts(t, res)
	if len(texts) < 1 {
		t.Fatalf("bash_start result has no text: %v", res)
	}
	jobID, _ := parseJobLines(t, texts[0])
	return jobID
}

func startRaceResponseID(t *testing.T, resp map[string]any) string {
	t.Helper()
	res := resultOf(t, resp)
	texts := contentTexts(t, res)
	if len(texts) < 1 {
		t.Fatalf("bash_start result has no text: %v", res)
	}
	jobID, _ := parseJobLines(t, texts[0])
	return jobID
}

func assertNoRaceZombies(t *testing.T, label string, pid int) {
	t.Helper()
	if zombies := raceZombieChildren(pid); len(zombies) != 0 {
		t.Fatalf("%s server has zombie children: %v", label, zombies)
	}
}

func TestBackgroundJobStartupRace(t *testing.T) {
	t.Run("many_servers_sequence_fresh_data", func(t *testing.T) {
		const iterations = 24
		for i := 0; i < iterations; i++ {
			root := tempSandbox(t)
			c := startMCPClient(t, root, raceExtra())
			c.initLegacy(t)
			jobID := startRaceJob(t, c, fmt.Sprintf("seq-%d", i), "race-seq")
			waitRaceJobsSettled(t, root, []string{jobID})
			assertNoRaceZombies(t, fmt.Sprintf("seq-%d", i), c.proc.cmd.Process.Pid)
			c.close()
		}
	})

	t.Run("parallel_starts_one_server_fresh_data", func(t *testing.T) {
		const rounds = 3
		const n = 12
		for round := 0; round < rounds; round++ {
			root := tempSandbox(t)
			c := startMCPClient(t, root, raceExtra())
			c.initLegacy(t)
			responses := c.callToolParallel(t, fmt.Sprintf("par-%d", round), "cave__bash_start", n,
				func(i int) map[string]any { return map[string]any{"sessionID": fmt.Sprintf("sess-%d", i)} },
				func(i int) map[string]any {
					return map[string]any{"command": "true", "description": "parallel race true"}
				})
			ids := make([]string, 0, n)
			for _, resp := range responses {
				ids = append(ids, startRaceResponseID(t, resp))
			}
			if len(ids) != n {
				t.Fatalf("round %d got %d job ids, want %d", round, len(ids), n)
			}
			waitRaceJobsSettled(t, root, ids)
			assertNoRaceZombies(t, fmt.Sprintf("parallel-%d", round), c.proc.cmd.Process.Pid)
			c.close()
		}
	})

	t.Run("two_servers_shared_data_dir_parallel_starts", func(t *testing.T) {
		const rounds = 3
		const n = 8
		for round := 0; round < rounds; round++ {
			root := tempSandbox(t)
			c1 := startMCPClient(t, root, raceExtra())
			c1.initLegacy(t)
			c2 := startMCPClient(t, root, raceExtra())
			c2.initLegacy(t)
			for i := 0; i < n; i++ {
				c1.sendJSON(t, map[string]any{
					"jsonrpc": "2.0",
					"id":      fmt.Sprintf("a-%d-%d", round, i),
					"method":  "tools/call",
					"params": toolParams("cave__bash_start", map[string]any{
						"command": "true", "description": "shared race a",
					}, map[string]any{"sessionID": fmt.Sprintf("shared-a-%d", i)}),
				})
				c2.sendJSON(t, map[string]any{
					"jsonrpc": "2.0",
					"id":      fmt.Sprintf("b-%d-%d", round, i),
					"method":  "tools/call",
					"params": toolParams("cave__bash_start", map[string]any{
						"command": "true", "description": "shared race b",
					}, map[string]any{"sessionID": fmt.Sprintf("shared-b-%d", i)}),
				})
			}
			ids := make([]string, 0, 2*n)
			for i := 0; i < n; i++ {
				resp := c1.readJSON(t)
				if _, isNotif := resp["method"]; isNotif {
					i--
					continue
				}
				ids = append(ids, startRaceResponseID(t, resp))
			}
			for i := 0; i < n; i++ {
				resp := c2.readJSON(t)
				if _, isNotif := resp["method"]; isNotif {
					i--
					continue
				}
				ids = append(ids, startRaceResponseID(t, resp))
			}
			waitRaceJobsSettled(t, root, ids)
			assertNoRaceZombies(t, fmt.Sprintf("shared-a-%d", round), c1.proc.cmd.Process.Pid)
			assertNoRaceZombies(t, fmt.Sprintf("shared-b-%d", round), c2.proc.cmd.Process.Pid)
			c1.close()
			c2.close()
		}
	})
}
