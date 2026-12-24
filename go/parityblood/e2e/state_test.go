//go:build parityblood

// Cross-implementation persistence: jobs, archives, session stats and budgets
// produced by one implementation and consumed by the other through the shared
// SQLite schema, plus deterministic seeded rows consumed from one shared DB.
package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type sharedStateHarness struct {
	root   string
	data   string
	run    string
	home   string
	claude string
	work   string
}

func newSharedStateHarness(t *testing.T) *sharedStateHarness {
	t.Helper()
	base := t.TempDir()
	h := &sharedStateHarness{
		root:   repoRootDir,
		data:   filepath.Join(base, "data"),
		run:    filepath.Join(base, "run"),
		home:   filepath.Join(base, "home"),
		claude: filepath.Join(base, "claude"),
		work:   filepath.Join(base, "work"),
	}
	for _, dir := range []string{h.data, h.run, h.home, h.claude, h.work} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	return h
}

func (h *sharedStateHarness) side() *side {
	return &side{
		label:  "shared",
		binary: goBin,
		root:   h.work,
		data:   h.data,
		home:   h.home,
		runDir: h.run,
		claude: h.claude,
	}
}

func (h *sharedStateHarness) env(extra map[string]string) map[string]string {
	env := map[string]string{
		"CAVE_TOOLS_DATA_DIR":          h.data,
		"CLAUDE_CONFIG_DIR":            h.claude,
		"XDG_RUNTIME_DIR":              h.run,
		"HOME":                         h.home,
		"CAVE_TOOLS_DAEMON":            "0",
		"CAVE_TOOLS_DAEMON_BUILD_FILE": fakeBuildFile,
		"CAVE_TOOLS_STATUS_RTK":        "0",
	}
	for key, value := range extra {
		env[key] = value
	}
	return env
}

func (h *sharedStateHarness) goCLI(t *testing.T, extra map[string]string, args ...string) outcome {
	t.Helper()
	return runCommandOutcome(t, goBin, nil, h.work, h.env(extra), "", args...)
}

func (h *sharedStateHarness) bloodCLI(t *testing.T, extra map[string]string, args ...string) outcome {
	t.Helper()
	return runCommandOutcome(t, bloodBin, nil, h.work, h.env(extra), "", args...)
}

func (h *sharedStateHarness) writeFile(t *testing.T, name, content string) {
	t.Helper()
	path := filepath.Join(h.work, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func waitJob(t *testing.T, dataDir, jobID string) jobDBRow {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var found *jobDBRow
		for _, job := range readJobsDB(t, dataDir) {
			if job.JobID == jobID {
				copy := job
				found = &copy
				break
			}
		}
		if found != nil && found.State != "running" {
			return *found
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s did not finish: %+v", jobID, found)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func readResultSidecar(t *testing.T, dataDir, jobID string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(resultSidecarPath(dataDir, jobID))
	if err != nil {
		t.Fatalf("read result sidecar: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode result sidecar %q: %v", raw, err)
	}
	return decoded
}

// TestJobGoProducerBloodConsumer starts a durable job with Go and adopts it
// through Blood (list/log/status/kill + result sidecar).
func TestJobGoProducerBloodConsumer(t *testing.T) {
	runCase(t, "state/job-go-producer-blood-consumer", func(t *testing.T) {
		h := newSharedStateHarness(t)
		started := h.goCLI(t, nil, "bash_start", "printf 'job-out\\n'; printf 'job-err\\n' >&2; exit 7")
		if started.code != 0 {
			t.Fatalf("Go bash_start = code %d stdout %q stderr %q", started.code, started.stdout, started.stderr)
		}
		jobID := jobIDFromStart(t, started)
		waited := h.bloodCLI(t, nil, "bash_status", jobID, "--wait", "60", "--tail_lines", "0")
		if !strings.Contains(waited.stdout+waited.stderr, jobID) {
			t.Fatalf("Blood bash_status while adopting Go job = code %d stdout %q stderr %q", waited.code, waited.stdout, waited.stderr)
		}
		job := waitJob(t, h.data, jobID)
		if job.State != "exited" || job.ExitCode == nil || *job.ExitCode != 7 {
			t.Fatalf("persisted job after Go start = %+v", job)
		}
		list := h.bloodCLI(t, nil, "jobs")
		if list.code != 0 || !strings.Contains(list.stdout, jobID) || !strings.Contains(list.stdout, "exited(7)") {
			t.Fatalf("Blood jobs list = code %d stdout %q stderr %q", list.code, list.stdout, list.stderr)
		}
		log := h.bloodCLI(t, nil, "jobs", "log", jobID, "20")
		if log.code != 0 || !strings.Contains(log.stdout, "job-out") || !strings.Contains(log.stdout, "job-err") || !strings.Contains(log.stdout, "[cave-job exit=7]") {
			t.Fatalf("Blood jobs log = code %d stdout %q stderr %q", log.code, log.stdout, log.stderr)
		}
		goStatus := h.goCLI(t, nil, "bash_status", jobID, "--tail_lines", "5")
		bloodStatus := h.bloodCLI(t, nil, "bash_status", jobID, "--tail_lines", "5")
		if goStatus != bloodStatus {
			t.Fatalf("bash_status differs across implementations\n go: %#v\n blood: %#v", goStatus, bloodStatus)
		}
		if bloodStatus.code != 1 || !strings.Contains(bloodStatus.stderr, "exited (code 7)") || !strings.Contains(bloodStatus.stderr, "job-out") {
			t.Fatalf("Blood bash_status = code %d stdout %q stderr %q", bloodStatus.code, bloodStatus.stdout, bloodStatus.stderr)
		}
		sidecar := readResultSidecar(t, h.data, jobID)
		if sidecar["jobId"] != jobID || sidecar["exitCode"] != float64(7) {
			t.Fatalf("result sidecar = %#v", sidecar)
		}
		killed := h.bloodCLI(t, nil, "jobs", "kill", jobID)
		if killed.code != 0 || !strings.Contains(killed.stdout, "already finished (state: exited).") {
			t.Fatalf("Blood jobs kill = code %d stdout %q stderr %q", killed.code, killed.stdout, killed.stderr)
		}
	})
}

// TestJobBloodProducerGoConsumer starts a durable job with Blood and adopts
// it through Go.
func TestJobBloodProducerGoConsumer(t *testing.T) {
	runCase(t, "state/job-blood-producer-go-consumer", func(t *testing.T) {
		h := newSharedStateHarness(t)
		started := h.bloodCLI(t, nil, "bash_start", "printf 'blood-job-out\\n'; printf 'blood-job-err\\n' >&2; exit 5")
		if started.code != 0 {
			t.Fatalf("Blood bash_start = code %d stdout %q stderr %q", started.code, started.stdout, started.stderr)
		}
		jobID := jobIDFromStart(t, started)
		waited := h.goCLI(t, nil, "bash_status", jobID, "--wait", "60", "--tail_lines", "0")
		if !strings.Contains(waited.stdout+waited.stderr, jobID) {
			t.Fatalf("Go bash_status while adopting Blood job = code %d stdout %q stderr %q", waited.code, waited.stdout, waited.stderr)
		}
		job := waitJob(t, h.data, jobID)
		if job.State != "exited" || job.ExitCode == nil || *job.ExitCode != 5 {
			t.Fatalf("persisted job after Blood start = %+v", job)
		}
		list := h.goCLI(t, nil, "jobs")
		if list.code != 0 || !strings.Contains(list.stdout, jobID) || !strings.Contains(list.stdout, "exited(5)") {
			t.Fatalf("Go jobs list = code %d stdout %q stderr %q", list.code, list.stdout, list.stderr)
		}
		log := h.goCLI(t, nil, "jobs", "log", jobID, "20")
		if log.code != 0 || !strings.Contains(log.stdout, "blood-job-out") || !strings.Contains(log.stdout, "blood-job-err") || !strings.Contains(log.stdout, "[cave-job exit=5]") {
			t.Fatalf("Go jobs log = code %d stdout %q stderr %q", log.code, log.stdout, log.stderr)
		}
		bloodStatus := h.bloodCLI(t, nil, "bash_status", jobID, "--tail_lines", "5")
		goStatus := h.goCLI(t, nil, "bash_status", jobID, "--tail_lines", "5")
		if bloodStatus != goStatus {
			t.Fatalf("bash_status differs across implementations\n blood: %#v\n go: %#v", bloodStatus, goStatus)
		}
		sidecar := readResultSidecar(t, h.data, jobID)
		if sidecar["jobId"] != jobID || sidecar["exitCode"] != float64(5) {
			t.Fatalf("result sidecar = %#v", sidecar)
		}
		killed := h.bloodCLI(t, nil, "jobs", "kill", jobID)
		if killed.code != 0 || !strings.Contains(killed.stdout, "already finished (state: exited).") {
			t.Fatalf("Blood jobs kill = code %d stdout %q stderr %q", killed.code, killed.stdout, killed.stderr)
		}
	})
}

// TestArchiveCrossImplementation archives through one implementation and
// expands through the other, using the shared archive DB/file store.
func TestArchiveCrossImplementation(t *testing.T) {
	runCase(t, "state/archive-cross", func(t *testing.T) {
		h := newSharedStateHarness(t)
		if result := h.goCLI(t, nil, "bash", "seq 1 200"); result.code != 0 {
			t.Fatalf("Go bash archive = %#v", result)
		}
		first := readArchiveRowsDB(t, h.data)
		if len(first) != 1 {
			t.Fatalf("Go archive rows = %+v", first)
		}
		goArchive := first[0]
		if goArchive.ID == "" || !strings.Contains(goArchive.Command, "seq 1 200") {
			t.Fatalf("Go archive row = %+v", goArchive)
		}
		if info, err := os.Stat(goArchive.ContentPath); err != nil || info.Size() == 0 {
			t.Fatalf("Go archive content file %s: %v", goArchive.ContentPath, err)
		}
		expanded := h.bloodCLI(t, nil, "compress", "x", "--action", "expand", "--archive_id", goArchive.ID)
		if expanded.code != 0 || expanded.stdout != numberLines(1, 200) {
			t.Fatalf("Blood expand of Go archive = code %d stdout %q stderr %q", expanded.code, expanded.stdout, expanded.stderr)
		}

		bloodResult := h.bloodCLI(t, nil, "bash", "seq 1000 1200")
		if bloodResult.code != 0 || bloodResult.stdout == "" {
			t.Fatalf("Blood bash archive = %#v", bloodResult)
		}
		var bloodArchive storageArchive
		for _, entry := range readArchiveRowsDB(t, h.data) {
			if entry.ID != goArchive.ID {
				bloodArchive = storageArchive{ID: entry.ID, Command: entry.Command, ContentPath: entry.ContentPath}
			}
		}
		if bloodArchive.ID == "" || !strings.Contains(bloodArchive.Command, "seq 1000 1200") {
			t.Fatalf("Blood archive row = %+v", bloodArchive)
		}
		expandedTS := h.goCLI(t, nil, "compress", "x", "--action", "expand", "--archive_id", bloodArchive.ID)
		if expandedTS.code != 0 || expandedTS.stdout != numberLines(1000, 1200) {
			t.Fatalf("Go expand of Blood archive = code %d stdout %q stderr %q", expandedTS.code, expandedTS.stdout, expandedTS.stderr)
		}
	})
}

// storageArchive mirrors the archive columns needed by cross tests.
type storageArchive struct {
	ID          string
	Command     string
	ContentPath string
}

// TestStatsAndBudgetsCrossImplementation proves both implementations persist
// and read the same session stats and budgets.
func TestStatsAndBudgetsCrossImplementation(t *testing.T) {
	runCase(t, "state/stats-budgets-cross", func(t *testing.T) {
		h := newSharedStateHarness(t)
		h.writeFile(t, "note.txt", "stats content\n")
		if result := h.goCLI(t, nil, "bash", "echo go-stats"); result.code != 0 {
			t.Fatalf("Go bash = %#v", result)
		}
		if result := h.goCLI(t, nil, "read", "note.txt"); result.code != 0 || !strings.HasPrefix(result.stdout, "stats content") {
			t.Fatalf("Go read = %#v", result)
		}
		bloodBash := h.bloodCLI(t, nil, "bash", "echo blood-stats")
		if bloodBash.code != 0 || bloodBash.stdout != "blood-stats\n" {
			t.Fatalf("Blood bash = %#v", bloodBash)
		}
		bloodRead := h.bloodCLI(t, nil, "read", "note.txt")
		if bloodRead.code != 0 || !strings.HasPrefix(bloodRead.stdout, "stats content") {
			t.Fatalf("Blood read = %#v", bloodRead)
		}
		state := readSessionsDB(t, h.data)
		var bashCalls, readMisses int64
		for _, row := range state {
			bashCalls += row.ByTool["bash"].Calls
			readMisses += row.CacheMisses
		}
		if bashCalls < 2 {
			t.Fatalf("shared DB accounted %d bash calls, want >=2: %+v", bashCalls, state)
		}
		if readMisses < 1 {
			t.Fatalf("shared DB lost the read cache event: %+v", state)
		}
		goStatus := h.goCLI(t, map[string]string{"CAVE_TOOLS_ASCII": "1"}, "status", "--verbose")
		bloodStatus := h.bloodCLI(t, map[string]string{"CAVE_TOOLS_ASCII": "1"}, "status", "--verbose")
		if goStatus.code != 0 || bloodStatus.code != 0 {
			t.Fatalf("status codes go=%d blood=%d", goStatus.code, bloodStatus.code)
		}
		if normalizeStatusClock(goStatus.stdout) != normalizeStatusClock(acceptBuiltinStatusLine(t, bloodStatus.stdout)) {
			t.Fatalf("status output differs across implementations\n--- go ---\n%s\n--- blood ---\n%s", goStatus.stdout, bloodStatus.stdout)
		}
		if goConfigure := h.goCLI(t, nil, "configure", "--action", "set_budget", "--tool_name", "read", "--max_lines", "33", "--max_chars", "77"); goConfigure.code != 0 {
			t.Fatalf("Go configure = %#v", goConfigure)
		}
		if state := readSessionsDB(t, h.data); !hasBudget(state, "read", 33, 77) {
			t.Fatalf("Go budget was not persisted: %+v", state)
		}
		bloodConfigure := h.bloodCLI(t, nil, "configure", "--action", "set_budget", "--tool_name", "bash", "--max_lines", "44", "--max_chars", "88")
		if bloodConfigure.code != 0 || bloodConfigure.stdout == "" {
			t.Fatalf("Blood configure = %#v", bloodConfigure)
		}
		if state := readSessionsDB(t, h.data); !hasBudget(state, "bash", 44, 88) {
			t.Fatalf("Blood budget was not persisted: %+v", state)
		}
	})
}

// TestSharedSeededDatabase consumes deterministic jobs, archives, tool errors
// and session stats seeded in one shared SQLite database by both binaries.
func TestSharedSeededDatabase(t *testing.T) {
	h := newSharedStateHarness(t)
	h.writeFile(t, "note.txt", "seeded content\n")
	seedSharedState(t, h.side())
	if got := countToolErrorRows(t, h.data); got != 3 {
		t.Fatalf("seeded tool error row count = %d, want 3", got)
	}

	cases := []struct {
		name             string
		args             []string
		env              map[string]string
		norm             func(string) string
		acceptSearchLine bool
	}{
		{name: "jobs", args: []string{"jobs"}},
		{name: "jobs-log", args: []string{"jobs", "log", "jobfixed", "2"}},
		{name: "jobs-kill-finished", args: []string{"jobs", "kill", "jobfixed"}},
		{name: "bash-status-seeded", args: []string{"bash_status", "jobfixed", "--tail_lines", "2"}},
		{name: "bash-stop-finished", args: []string{"bash_stop", "jobfixed"}},
		{name: "errors", args: []string{"errors"}},
		{name: "errors-limit", args: []string{"errors", "--limit", "1"}},
		{name: "status", args: []string{"status", "--verbose"}, env: map[string]string{"CAVE_TOOLS_ASCII": "1"}, norm: normalizeStatusClock, acceptSearchLine: true},
		{name: "status-plain", args: []string{"status"}, env: map[string]string{"CAVE_TOOLS_ASCII": "1"}, norm: normalizeStatusClock, acceptSearchLine: true},
		{name: "compress-expand", args: []string{"compress", "x", "--action", "expand", "--archive_id", "archfixed"}},
	}
	for _, command := range cases {
		command := command
		runCase(t, groupPrefix("shared-db", command.name), func(t *testing.T) {
			goOut := h.goCLI(t, command.env, command.args...)
			bloodOut := h.bloodCLI(t, command.env, command.args...)
			goText := goOut.stdout + "\x00" + goOut.stderr
			bloodText := bloodOut.stdout + "\x00" + bloodOut.stderr
			if command.norm != nil {
				goText = command.norm(goText)
				bloodText = command.norm(bloodText)
			}
			if command.acceptSearchLine {
				bloodText = acceptBuiltinStatusLine(t, bloodText)
			}
			if goOut.code != bloodOut.code || goText != bloodText {
				t.Fatalf("shared seeded state differs for %v\n--- go (code %d) ---\n%s\n--- blood (code %d) ---\n%s",
					command.args, goOut.code, goText, bloodOut.code, bloodText)
			}
			if command.name == "compress-expand" {
				if got := len(readJobsDB(t, h.data)); got != 2 {
					t.Fatalf("jobs row count after read-only commands = %d, want 2", got)
				}
				if got := len(readArchiveRowsDB(t, h.data)); got != 1 {
					t.Fatalf("archive row count after read-only commands = %d, want 1", got)
				}
			}
		})
	}
}
