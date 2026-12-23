//go:build parityblood

package server

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type jobSettlementResult struct {
	side         *side
	status       procStatus
	stderr       string
	transcript   []string
	row          string
	identityLeft bool
	jobPID       int
	zombies      []string
}

func parseStartedJob(t *testing.T, text string) (string, int) {
	t.Helper()
	jobID := ""
	pid := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "jobId: ") {
			jobID = strings.TrimSpace(strings.TrimPrefix(line, "jobId: "))
		}
		if strings.HasPrefix(line, "pid: ") {
			pid, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "pid: ")))
		}
	}
	if jobID == "" || pid <= 0 {
		t.Fatalf("bash_start response missing job/pid: %q", text)
	}
	return jobID, pid
}

func queryJobSettlementRow(t *testing.T, s *side, jobID string) (string, error, bool) {
	t.Helper()
	db, err := openSQLite(filepath.Join(s.data, "cave-tools.db"))
	if err != nil {
		return "", err, false
	}
	defer db.Close()
	var state string
	var exitCode sql.NullInt64
	var signal sql.NullString
	var ended int
	err = db.QueryRow(
		"SELECT state, exit_code, signal, CASE WHEN ended_at IS NULL THEN 0 ELSE 1 END FROM jobs WHERE job_id = ?",
		jobID,
	).Scan(&state, &exitCode, &signal, &ended)
	if err != nil {
		return "", err, false
	}
	exitText := "null"
	if exitCode.Valid {
		exitText = strconv.FormatInt(exitCode.Int64, 10)
	}
	signalText := "null"
	if signal.Valid {
		signalText = signal.String
	}
	return fmt.Sprintf("state=%s exit=%s signal=%s ended=%d", state, exitText, signalText, ended), nil, true
}

func zombieChildrenOf(pid int) []string {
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
		if err != nil || ppid != pid {
			continue
		}
		out = append(out, fmt.Sprintf("%s:%s", entry.Name(), fields[0]))
	}
	return out
}

func runJobSettlementSide(t *testing.T, label, binary string, kill bool) jobSettlementResult {
	t.Helper()
	s := newSide(t, label, binary)
	p := startServer(t, s, []string{"mcp"}, nil)
	initLine := p.initialize(t)
	if !strings.Contains(initLine, `"serverInfo"`) {
		t.Fatalf("%s initialize failed: %s", label, initLine)
	}
	transcript := []string{normalizeObserved(s, initLine)}
	command := "printf 'settled-job\\n'; exit 7"
	if kill {
		command = "sleep 30"
	}
	startLine := p.requestJSON(t, toolCallReq(2, "job-session", "cave__bash_start", map[string]any{
		"command":     command,
		"description": "settlement parity job",
	}), 10*time.Second)
	transcript = append(transcript, normalizeObserved(s, startLine))
	startText := resultText(t, startLine)
	jobID, jobPID := parseStartedJob(t, startText)

	wantState := "exited"
	if kill {
		stopLine := p.requestJSON(t, toolCallReq(3, "job-session", "cave__bash_stop", map[string]any{"jobId": jobID}), 10*time.Second)
		transcript = append(transcript, normalizeObserved(s, stopLine))
		if !strings.Contains(resultText(t, stopLine), "killed") {
			t.Fatalf("%s bash_stop = %q", label, resultText(t, stopLine))
		}
		wantState = "killed"
	}

	// From here on the test only observes the database/filesystem/process table:
	// it never sends another tool call, so a row still waiting for a tool read
	// would fail this test.
	identityPath := filepath.Join(s.data, "jobs", jobID+".identity.json")
	deadline := time.Now().Add(5 * time.Second)
	row := ""
	for {
		gotRow, err, ok := queryJobSettlementRow(t, s, jobID)
		if ok && strings.HasPrefix(gotRow, "state="+wantState+" ") {
			_, statErr := os.Stat(identityPath)
			if os.IsNotExist(statErr) && !processGroupAlive(jobPID) {
				// Re-read once after cleanup so a late worker write is observed.
				time.Sleep(50 * time.Millisecond)
				gotRow, err, ok = queryJobSettlementRow(t, s, jobID)
				if ok && strings.HasPrefix(gotRow, "state="+wantState+" ") {
					row = gotRow
					break
				}
			}
			_ = err
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s job %s did not settle without a tool read: row=%q err=%v state=%s identityExists=%v processGroupAlive=%v",
				label, jobID, gotRow, err, wantState, fileExists(identityPath), processGroupAlive(jobPID))
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !kill {
		wantRow := "state=exited exit=7 signal=null ended=1"
		if row != wantRow {
			t.Fatalf("%s normal job row = %q, want %q", label, row, wantRow)
		}
	} else {
		wantRow := "state=killed exit=null signal=SIGTERM ended=1"
		if row != wantRow {
			t.Fatalf("%s killed job row = %q, want %q", label, row, wantRow)
		}
	}
	identityLeft := fileExists(identityPath)
	if identityLeft {
		t.Fatalf("%s identity file still exists for settled job", label)
	}
	zombies := zombieChildrenOf(p.cmd.Process.Pid)
	var zombieStates []string
	for _, child := range zombies {
		if strings.HasSuffix(child, ":Z") {
			zombieStates = append(zombieStates, child)
		}
	}
	if len(zombieStates) != 0 {
		t.Fatalf("%s server has zombie children: %v", label, zombies)
	}
	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	return jobSettlementResult{
		side:         s,
		status:       status,
		stderr:       p.stderr(),
		transcript:   transcript,
		row:          row,
		identityLeft: identityLeft,
		jobPID:       jobPID,
		zombies:      zombies,
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestBackgroundJobSettlementParity(t *testing.T) {
	t.Run("normal_settle_without_tool_call", func(t *testing.T) {
		goRes := runJobSettlementSide(t, "go", goBin, false)
		bloodRes := runJobSettlementSide(t, "blood", bloodBin, false)
		compareStatus(t, "status", goRes.status, bloodRes.status)
		compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
		compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.transcript, bloodRes.transcript)
		if goRes.row != bloodRes.row {
			t.Fatalf("job row differs: go=%q blood=%q", goRes.row, bloodRes.row)
		}
	})
	t.Run("killed_job_stays_killed", func(t *testing.T) {
		goRes := runJobSettlementSide(t, "go", goBin, true)
		bloodRes := runJobSettlementSide(t, "blood", bloodBin, true)
		compareStatus(t, "status", goRes.status, bloodRes.status)
		compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
		compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.transcript, bloodRes.transcript)
		if goRes.row != bloodRes.row {
			t.Fatalf("killed job row differs: go=%q blood=%q", goRes.row, bloodRes.row)
		}
	})
}
