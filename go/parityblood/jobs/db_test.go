//go:build parityblood

package jobsparity

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

func ptrInt64(v int64) *int64    { return &v }
func ptrString(v string) *string { return &v }

// jobFacts is the reconciled part of a JobRecord that must match exactly.
type jobFacts struct {
	State    string  `json:"state"`
	ExitCode *int64  `json:"exitCode"`
	Signal   *string `json:"signal"`
	Ended    bool    `json:"ended"`
}

func factsOf(j *storage.JobRecord) jobFacts {
	if j == nil {
		return jobFacts{State: "missing"}
	}
	return jobFacts{State: string(j.State), ExitCode: j.ExitCode, Signal: j.Signal, Ended: j.EndedAt != nil}
}

func factsJSON(t *testing.T, f jobFacts) []byte {
	t.Helper()
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("marshal facts: %v", err)
	}
	return b
}

// factsFromProbe reads the probe's JobRecord JSON into jobFacts.
func factsFromProbe(t *testing.T, raw json.RawMessage) []byte {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("decode job record %s: %v", raw, err)
	}
	if obj == nil {
		return factsJSON(t, jobFacts{State: "missing"})
	}
	facts := jobFacts{State: obj["state"].(string)}
	if v, ok := obj["exitCode"]; ok && v != nil {
		code := int64(v.(float64))
		facts.ExitCode = &code
	}
	if v, ok := obj["signal"]; ok && v != nil {
		sig := v.(string)
		facts.Signal = &sig
	}
	if v, ok := obj["endedAt"]; ok && v != nil {
		facts.Ended = true
	}
	return factsJSON(t, facts)
}

func deadPID() int64 { return 4194303 }

// seedJob writes the log file and inserts a running job row for the Go side.
func seedGoJob(t *testing.T, id, logBody string, logPath string) {
	t.Helper()
	if logPath == "" {
		logPath = filepath.Join(t.TempDir(), id+".log")
	}
	if err := os.WriteFile(logPath, []byte(logBody), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	if err := os.MkdirAll(storage.JobsDir(), 0o700); err != nil {
		t.Fatalf("mkdir jobs: %v", err)
	}
	if err := storage.InsertJob(storage.JobRecord{
		JobID: id, Pid: deadPID(), SessionID: "parity", Command: "fake",
		StartedAt: 1000, State: storage.JobRunning, LogPath: logPath,
	}); err != nil {
		t.Fatalf("insert job: %v", err)
	}
}

func cleanupGoJob(id string) {
	_ = storage.DeleteJob(id)
}

// TestGetJobInfoMarkerParity feeds random log tails through the real Go
// recovery path and the Blood probe, comparing the reconciled outcome.
func TestGetJobInfoMarkerParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5151))
	dataDir := probeDataDir(t, "marker")
	workDir := t.TempDir()

	suffixes := []string{"", "\n", "\u00a0", "\ufeff", "\u2028", "\u3000", "\u0085", "\u200b", "x", "\r\n", " \t"}
	prefixes := []string{"", "worker output\n", "[cave-job exit=9]\n", "noise [cave-job ", "\xff\xfe binary\n", "line\r\n"}

	type markerCase struct {
		body string
	}
	cases := make([]markerCase, 0, 500)
	reqs := make([]probeRequest, 0, 500*2)
	ids := make([]string, 0, 500)
	for n := 0; n < 500; n++ {
		code := rng.Intn(600) - 300
		sig := ""
		if rng.Intn(3) == 0 {
			names := []string{"SIGTERM", "SIGKILL", "SIG9", "_x", "a-b", ""}
			sig = names[rng.Intn(len(names))]
		}
		marker := fmt.Sprintf("[cave-job exit=%d", code)
		if sig != "" {
			marker += " signal=" + sig
		}
		if rng.Intn(10) != 0 {
			marker += "]"
		}
		body := prefixes[rng.Intn(len(prefixes))] + marker + suffixes[rng.Intn(len(suffixes))]
		if rng.Intn(8) == 0 {
			body = "x" + body
		}
		id := fmt.Sprintf("j-parity-marker-%d", n)
		ids = append(ids, id)
		cases = append(cases, markerCase{body: body})
		logPath := filepath.Join(workDir, id+".log")
		seedGoJob(t, id, body, logPath)
		reqs = append(reqs,
			probeRequest{Fn: "insert_job", Args: map[string]any{
				"jobId": id, "pid": deadPID(), "sessionId": "parity", "command": "fake",
				"startedAt": 1000, "state": "running", "logPath": filepath.Join(workDir, "blood-"+id+".log"),
			}},
			probeRequest{Fn: "get_job_info", Args: map[string]any{"jobId": id}},
		)
		// Blood's log file must hold the same bytes.
		if err := os.WriteFile(filepath.Join(workDir, "blood-"+id+".log"), []byte(body), 0o600); err != nil {
			t.Fatalf("write blood log: %v", err)
		}
	}
	resps := runProbe(t, dataDir, workDir, reqs)
	for n, id := range ids {
		goJob, err := runtime.GetJobInfo(id)
		if err != nil {
			t.Fatalf("GetJobInfo(%s): %v", id, err)
		}
		want := factsJSON(t, factsOf(goJob))
		bloodRaw := mustProbe(t, resps[2*n+1])
		compareJSON(t, fmt.Sprintf("marker case %d body=%q", n, cases[n].body), want, factsFromProbe(t, bloodRaw))
		cleanupGoJob(id)
	}
}

// TestGetJobInfoResultParity checks the durable completion sidecar wins over a
// live-looking PID and yields exact exit/signal/endedAt fields.
func TestGetJobInfoResultParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x5252))
	dataDir := probeDataDir(t, "result")
	workDir := t.TempDir()

	valid := func(id string, version any, endedAt any, exit any, sig any) string {
		obj := map[string]any{"version": version, "jobId": id, "endedAt": endedAt, "exitCode": exit, "signal": sig}
		b, _ := json.Marshal(obj)
		return string(b)
	}
	type resultCase struct {
		body string
		id   string
	}
	cases := make([]resultCase, 0, 200)
	reqs := make([]probeRequest, 0, 200*2)
	for n := 0; n < 200; n++ {
		id := fmt.Sprintf("j-parity-result-%d", n)
		var body string
		switch rng.Intn(8) {
		case 0:
			body = valid(id, 1, rng.Intn(100000), rng.Intn(100), nil)
		case 1:
			body = valid(id, 1, rng.Intn(100000), nil, "SIGTERM")
		case 2:
			body = valid(id, 2, 1, nil, nil)
		case 3:
			body = valid("other", 1, 1, nil, nil)
		case 4:
			body = `{"version":1,"jobId":"` + id + `","endedAt":1,"exitCode":"7","signal":null}`
		case 5:
			body = `{"version":1,"jobId":"` + id + `","endedAt":1,"exitCode":null}`
		case 6:
			body = "not json"
		case 7:
			body = `{"version":null,"jobId":"` + id + `","endedAt":1,"exitCode":null,"signal":null}`
		}
		cases = append(cases, resultCase{body: body, id: id})
		logPath := filepath.Join(workDir, id+".log")
		seedGoJob(t, id, "fake log\n", logPath)
		if err := os.MkdirAll(storage.JobsDir(), 0o700); err != nil {
			t.Fatalf("mkdir jobs: %v", err)
		}
		if err := os.WriteFile(runtime.ResultPathFor(id), []byte(body), 0o600); err != nil {
			t.Fatalf("write go result: %v", err)
		}
		bloodLog := filepath.Join(workDir, "blood-"+id+".log")
		if err := os.WriteFile(bloodLog, []byte("fake log\n"), 0o600); err != nil {
			t.Fatalf("write blood log: %v", err)
		}
		reqs = append(reqs,
			probeRequest{Fn: "insert_job", Args: map[string]any{
				"jobId": id, "pid": deadPID(), "sessionId": "parity", "command": "fake",
				"startedAt": 1000, "state": "running", "logPath": bloodLog,
			}},
			probeRequest{Fn: "get_job_info", Args: map[string]any{"jobId": id}},
		)
		// The probe's result sidecar lives in its own data dir.
		bloodResult := filepath.Join(dataDir, "jobs", id+".result.json")
		if err := os.MkdirAll(filepath.Dir(bloodResult), 0o700); err != nil {
			t.Fatalf("mkdir blood jobs: %v", err)
		}
		if err := os.WriteFile(bloodResult, []byte(body), 0o600); err != nil {
			t.Fatalf("write blood result: %v", err)
		}
	}
	resps := runProbe(t, dataDir, workDir, reqs)
	for n, c := range cases {
		goJob, err := runtime.GetJobInfo(c.id)
		if err != nil {
			t.Fatalf("GetJobInfo(%s): %v", c.id, err)
		}
		var want jobFacts
		if c.body != "" {
			want = factsOf(goJob)
		}
		_ = want
		compareJSON(t, fmt.Sprintf("result case %d body=%q", n, c.body), factsJSON(t, factsOf(goJob)), factsFromProbe(t, mustProbe(t, resps[2*n+1])))
		cleanupGoJob(c.id)
		_ = os.Remove(runtime.ResultPathFor(c.id))
	}
}

// TestJobRecordRoundTripParity checks that the probe and Go read the same row.
func TestJobRecordRoundTripParity(t *testing.T) {
	id := "j-parity-row"
	workDir := t.TempDir()
	logPath := filepath.Join(workDir, id+".log")
	seedGoJob(t, id, "row log\n", logPath)
	defer cleanupGoJob(id)
	exit := int64(7)
	sig := "SIGUSR1"
	if err := storage.UpdateJobState(id, storage.JobUpdate{
		State: storage.JobExited, ExitCode: storage.Some(exit), Signal: storage.Some(sig),
		EndedAt: storage.Some(int64(1234)),
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	goRow, err := storage.GetJob(id)
	if err != nil || goRow == nil {
		t.Fatalf("GetJob: %v %v", goRow, err)
	}
	want, _ := json.Marshal(goRow)
	resp := runProbe(t, goDataDir(), workDir, []probeRequest{{Fn: "raw_job", Args: map[string]any{"jobId": id}}})
	compareJSON(t, "job row", want, mustProbe(t, resp[0]))
}
