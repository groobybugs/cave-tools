//go:build parityblood

package server

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type startedJob struct {
	side *side
	id   string
	pid  int
}

func jobFromStartResponse(t *testing.T, s *side, line string) startedJob {
	t.Helper()
	var msg map[string]any
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("parse start response %q: %v", line, err)
	}
	if errVal, ok := msg["error"]; ok && errVal != nil {
		t.Fatalf("start response error = %v (line %s)", errVal, line)
	}
	result, ok := msg["result"].(map[string]any)
	if !ok {
		t.Fatalf("start response missing result: %s", line)
	}
	if isErr, _ := result["isError"].(bool); isErr {
		t.Fatalf("start response isError: %s", line)
	}
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("start response missing content: %s", line)
	}
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	jobID, pid := parseStartedJob(t, text)
	return startedJob{side: s, id: jobID, pid: pid}
}

func readStartResponses(t *testing.T, p *serverProc, s *side, expected int) []startedJob {
	t.Helper()
	jobs := make([]startedJob, 0, expected)
	seen := make(map[string]bool)
	for i := 0; i < expected; i++ {
		line := p.recvLine(t, 15*time.Second)
		job := jobFromStartResponse(t, s, line)
		if seen[job.id] {
			t.Fatalf("duplicate job id %s", job.id)
		}
		seen[job.id] = true
		jobs = append(jobs, job)
	}
	return jobs
}

func sendParallelStarts(t *testing.T, p *serverProc, sessionPrefix string, n, baseID int) {
	t.Helper()
	var buf strings.Builder
	for i := 0; i < n; i++ {
		req := toolCallReq(baseID+i, fmt.Sprintf("%s-%d", sessionPrefix, i), "cave__bash_start", map[string]any{
			"command":     "true",
			"description": "race true job",
		})
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal start request: %v", err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if err := p.writeRaw([]byte(buf.String())); err != nil {
		t.Fatalf("write parallel starts: %v", err)
	}
}

func waitJobsSettled(t *testing.T, jobs []startedJob, timeout time.Duration) {
	t.Helper()
	t.Cleanup(func() {
		for _, job := range jobs {
			if processGroupAlive(job.pid) {
				_ = syscall.Kill(-job.pid, syscall.SIGKILL)
			}
		}
	})
	want := "state=exited exit=0 signal=null ended=1"
	deadline := time.Now().Add(timeout)
	for {
		allDone := true
		var pending []string
		for _, job := range jobs {
			row, err, ok := queryJobSettlementRow(t, job.side, job.id)
			identityPath := filepath.Join(job.side.data, "jobs", job.id+".identity.json")
			identityLeft := fileExists(identityPath)
			groupAlive := processGroupAlive(job.pid)
			if !ok || row != want || identityLeft || groupAlive {
				allDone = false
				pending = append(pending, fmt.Sprintf("%s row=%q err=%v ok=%v identity=%v groupAlive=%v pid=%d",
					job.id, row, err, ok, identityLeft, groupAlive, job.pid))
			}
		}
		if allDone {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("jobs did not all settle (pending %d/%d):\n%s", len(pending), len(jobs), strings.Join(pending, "\n"))
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func assertNoZombieChildren(t *testing.T, label string, p *serverProc) {
	t.Helper()
	var zombies []string
	for _, child := range zombieChildrenOf(p.cmd.Process.Pid) {
		if strings.HasSuffix(child, ":Z") {
			zombies = append(zombies, child)
		}
	}
	if len(zombies) != 0 {
		t.Fatalf("%s server has zombie children: %v", label, zombies)
	}
}

func closeServerClean(t *testing.T, p *serverProc, label string) {
	t.Helper()
	if err := p.closeStdin(); err != nil {
		t.Fatalf("%s close stdin: %v", label, err)
	}
	status := p.waitExit(t, 10*time.Second)
	if status.ExitCode != 0 || status.Signaled {
		t.Fatalf("%s server status = %s stderr=%q", label, status, p.stderr())
	}
}

func TestBackgroundJobStartupRaceParity(t *testing.T) {
	t.Run("many_servers_sequence_fresh_data", func(t *testing.T) {
		const iterations = 16
		for _, pair := range []struct {
			label  string
			binary string
		}{{"go", goBin}, {"blood", bloodBin}} {
			for i := 0; i < iterations; i++ {
				label := fmt.Sprintf("%s-fresh-%02d", pair.label, i)
				s := newSide(t, pair.label, pair.binary)
				p := startServer(t, s, []string{"mcp"}, nil)
				if initLine := p.initialize(t); !strings.Contains(initLine, `"serverInfo"`) {
					t.Fatalf("%s initialize failed: %s", label, initLine)
				}
				p.sendJSON(t, toolCallReq(1, "sess-sequence", "cave__bash_start", map[string]any{
					"command":     "true",
					"description": "fresh data true",
				}))
				jobs := readStartResponses(t, p, s, 1)
				waitJobsSettled(t, jobs, 15*time.Second)
				assertNoZombieChildren(t, label, p)
				closeServerClean(t, p, label)
			}
		}
	})

	t.Run("parallel_starts_one_server_fresh_data", func(t *testing.T) {
		for _, pair := range []struct {
			label  string
			binary string
		}{{"go", goBin}, {"blood", bloodBin}} {
			t.Run(pair.label, func(t *testing.T) {
				s := newSide(t, pair.label, pair.binary)
				p := startServer(t, s, []string{"mcp"}, nil)
				if initLine := p.initialize(t); !strings.Contains(initLine, `"serverInfo"`) {
					t.Fatalf("initialize failed: %s", initLine)
				}
				const n = 12
				sendParallelStarts(t, p, "sess-parallel-start", n, 100)
				jobs := readStartResponses(t, p, s, n)
				waitJobsSettled(t, jobs, 15*time.Second)
				assertNoZombieChildren(t, pair.label, p)
				closeServerClean(t, p, pair.label)
			})
		}
	})

	t.Run("two_servers_shared_data_dir_parallel_starts", func(t *testing.T) {
		for _, pair := range []struct {
			label  string
			binary string
		}{{"go", goBin}, {"blood", bloodBin}} {
			t.Run(pair.label, func(t *testing.T) {
				s := newSide(t, pair.label, pair.binary)
				p1 := startServer(t, s, []string{"mcp"}, nil)
				if initLine := p1.initialize(t); !strings.Contains(initLine, `"serverInfo"`) {
					t.Fatalf("first initialize failed: %s", initLine)
				}
				p2 := startServer(t, s, []string{"mcp"}, nil)
				if initLine := p2.initialize(t); !strings.Contains(initLine, `"serverInfo"`) {
					t.Fatalf("second initialize failed: %s", initLine)
				}
				const n = 8
				sendParallelStarts(t, p1, "sess-server-a", n, 200)
				sendParallelStarts(t, p2, "sess-server-b", n, 300)
				jobsA := readStartResponses(t, p1, s, n)
				jobsB := readStartResponses(t, p2, s, n)
				all := append(jobsA, jobsB...)
				waitJobsSettled(t, all, 15*time.Second)
				assertNoZombieChildren(t, pair.label+"-a", p1)
				assertNoZombieChildren(t, pair.label+"-b", p2)
				closeServerClean(t, p1, pair.label+"-a")
				closeServerClean(t, p2, pair.label+"-b")
			})
		}
	})
}
