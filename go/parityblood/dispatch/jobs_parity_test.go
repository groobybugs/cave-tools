//go:build parityblood

package dispatchparity

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	reJobIDLine  = regexp.MustCompile(`jobId: ([A-Za-z0-9]+)`)
	rePIDLine    = regexp.MustCompile(`pid: ([0-9]+)`)
	reLogPathStr = regexp.MustCompile(`logPath: ([^\\]+)`)
)

// normalizeJobVolatile normalizes only the per-process jobId, child pid and
// jobId-derived logPath in a bash_start wire response, returning normalized line
// and extracted jobId/pid. All other bytes stay exact.
func normalizeJobVolatile(normLine string) (string, string, int, error) {
	jobID := ""
	pid := 0
	if m := reJobIDLine.FindStringSubmatch(normLine); m != nil {
		jobID = m[1]
	}
	if m := rePIDLine.FindStringSubmatch(normLine); m != nil {
		pid, _ = strconv.Atoi(m[1])
	}
	out := normLine
	if jobID != "" {
		out = reJobIDLine.ReplaceAllString(out, "jobId: <JOBID>")
		out = strings.ReplaceAll(out, `jobId: \"`+jobID, `jobId: \"<JOBID>`)
		out = strings.ReplaceAll(out, jobID, "<JOBID>")
	}
	if pid > 0 {
		out = rePIDLine.ReplaceAllString(out, "pid: <PID>")
	}
	out = reLogPathStr.ReplaceAllString(out, `logPath: <LOGPATH>`)
	return out, jobID, pid, nil
}

func runOneSideIsolated(p *pair, c *procClient, s *sideEnv, fn string, args map[string]any, snap0 treeSnap) (raw, norm string, snap treeSnap, err error) {
	rawLine, err := c.call(fn, substituteTokens(args, s).(map[string]any))
	if err != nil {
		return "", "", nil, err
	}
	snap = snapshotTree(p.sharedCWD)
	normLine := p.normalizeSide(rawLine, s)
	if err := restoreTree(p.sharedCWD, snap0); err != nil {
		p.t.Fatalf("restore failed: %v", err)
	}
	return rawLine, normLine, snap, nil
}

func TestBashStartArgumentParity(t *testing.T) {
	cwd := t.TempDir()
	_ = os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("x\n"), 0o600)

	baseVariants := []any{
		map[string]any{"description": "desc only"},
		nil,
		map[string]any{"command": nil},
		map[string]any{"command": 123, "description": 456},
		map[string]any{"cmd": "true", "description": "alias"},
		map[string]any{"command": "true", "description": "quick true"},
	}

	for _, prof := range []string{"full", "standard"} {
		t.Run(prof, func(t *testing.T) {
			pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": prof})
			for _, argsV := range baseVariants {
				for _, st := range []string{"present", "undefined", "null"} {
					if argsV != nil && st != "present" {
						continue
					}
					// Fresh process pair per call so DB/stats start clean and compare.
					p := newPair(t, cwd, nil)
					partial := map[string]any{"session_id": "js", "cwd": cwd, "env": map[string]any{"PATH": "<PATH>"}}
					reqArgs := withProcessEnv(map[string]any{
						"name": "cave__bash_start", "args": argsV, "state": st, "partial": partial,
					}, pe)

					snap0 := snapshotTree(cwd)
					_, gNorm, _, gErr := runOneSideIsolated(p, p.goP, p.goEnv, "call_tool", reqArgs, snap0)
					_, bNorm, _, bErr := runOneSideIsolated(p, p.bloodP, p.bloodEnv, "call_tool", reqArgs, snap0)
					if gErr != nil || bErr != nil {
						t.Fatalf("transport err: %v %v", gErr, bErr)
					}
					gn, gJob, gPid, _ := normalizeJobVolatile(gNorm)
					bn, bJob, bPid, _ := normalizeJobVolatile(bNorm)
					if gn != bn {
						t.Fatalf("bash_start args=%v st=%s mismatch\ngo=%s\nblood=%s", argsV, st, gn, bn)
					}
					// Structural checks on volatile fields when a job actually started.
					gStarted := strings.Contains(gNorm, "Background job started")
					bStarted := strings.Contains(bNorm, "Background job started")
					if gStarted != bStarted {
						t.Fatalf("started mismatch: go=%v blood=%v", gStarted, bStarted)
					}
					if gStarted {
						if gJob == "" || bJob == "" || gPid <= 0 || bPid <= 0 {
							t.Fatalf("expected jobId and pid in started output: go=%q/%d blood=%q/%d", gJob, gPid, bJob, bPid)
						}
						// Stop our spawned jobs (already exited or harmless); do not touch foreign PIDs.
						stopArgs := map[string]any{
							"name": "cave__bash_stop", "state": "present", "variant": "main",
							"args": map[string]any{"jobId": "<JOB>"}, "partial": partial, "process_env": pe,
						}
						ga := deepCopyMap(stopArgs)
						ga["args"] = map[string]any{"jobId": gJob}
						ba := deepCopyMap(stopArgs)
						ba["args"] = map[string]any{"jobId": bJob}
						_, _ = p.goP.call("call_tool", substituteTokens(ga, p.goEnv).(map[string]any))
						_, _ = p.bloodP.call("call_tool", substituteTokens(ba, p.bloodEnv).(map[string]any))
					}
					p.compared++
					p.normEqual++
				}
			}
		})
	}
}

// replacePerSideTokens rewrites each side's own extracted token values back to
// the token placeholder in responses, so volatile values are uniformly named
// while every other byte is compared exactly.
func replacePerSideTokens(line string, tokens map[string]string) string {
	out := line
	keys := make([]string, 0, len(tokens))
	for k := range tokens {
		keys = append(keys, k)
	}
	sortStringsByLenDesc(keys)
	for _, k := range keys {
		v := tokens[k]
		if v != "" {
			out = strings.ReplaceAll(out, v, k)
		}
	}
	return out
}

func sortStringsByLenDesc(keys []string) {
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if len(keys[j]) > len(keys[i]) {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
}

var (
	reJSONPID = regexp.MustCompile(`("pid"\s*:\s*)\d+`)
	reTextPID = regexp.MustCompile(`pid: [0-9]+`)
)

var (
	reStartedISO = regexp.MustCompile(`[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]+Z`)
	reAfterSec   = regexp.MustCompile(`after [0-9]+s`)
)

func seedJobsBoth(t *testing.T, p *pair, pe map[string]string, seedJobs []any) {
	t.Helper()
	base := withProcessEnv(map[string]any{"jobs": seedJobs}, pe)
	gArgs := substituteTokens(deepCopyMap(base), p.goEnv).(map[string]any)
	bArgs := substituteTokens(deepCopyMap(base), p.bloodEnv).(map[string]any)
	seedG, err := p.goP.call("seed_jobs", gArgs)
	if err != nil {
		t.Fatal(err)
	}
	seedB, err := p.bloodP.call("seed_jobs", bArgs)
	if err != nil {
		t.Fatal(err)
	}
	if seedG != seedB {
		t.Fatalf("seed_jobs mismatch: go=%s blood=%s", seedG, seedB)
	}
}

func normalizeJobPidsInText(s string) string {
	s = reJSONPID.ReplaceAllString(s, `${1}<PIDNUM>`)
	s = reTextPID.ReplaceAllString(s, "pid: <PIDNUM>")
	s = reStartedISO.ReplaceAllString(s, "<STARTED_ISO>")
	s = reAfterSec.ReplaceAllString(s, "after <SEC>s")
	return s
}

// compareDynamicSequence runs steps where each side uses its own extracted
// tokens (like real returned jobIds) and normalizes those token values back in
// the compared response strings.
func compareDynamicSequence(p *pair, label string, steps []seqStep, extraNormFn func(string) string) error {
	p.t.Helper()
	snap0 := snapshotTree(p.sharedCWD)
	// Need per-step token map snapshot for response normalization: recompute cleanly below.
	runSideWithPerStepTokens := func(c *procClient, s *sideEnv) ([]string, []treeSnap, error) {
		toks := map[string]string{}
		rawValsForNorm := map[string]string{}
		var lines []string
		var snaps []treeSnap
		for i, st := range steps {
			fn := st.fn
			if fn == "" {
				fn = "call_tool"
			}
			args := applyTokenMap(st.args, toks).(map[string]any)
			args = substituteTokens(args, s).(map[string]any)
			rawLine, err := c.call(fn, args)
			if err != nil {
				return nil, nil, fmt.Errorf("step %d %s transport err: %w (stderr=%s)", i, st.name, err, c.stderr.String())
			}
			norm := p.normalizeSide(rawLine, s)
			if extraNormFn != nil {
				norm = extraNormFn(norm)
			}
			// Normalize this step's own volatile tokens for comparison (using values present now).
			cmpLine := replacePerSideTokens(norm, rawValsForNorm)
			for _, spec := range st.extract {
				rawVal := extractFromResponse(rawLine, spec)
				if rawVal == "" {
					return nil, nil, fmt.Errorf("step %d (%s) required token %s regex %q matched empty in %s", i, st.name, spec.token, spec.re, truncStr(norm, 1200))
				}
				argVal := p.normalizeSide(rawVal, s)
				if strings.Contains(spec.token, "PATH") {
					toks[spec.token] = argVal
				} else {
					toks[spec.token] = rawVal
				}
				rawValsForNorm[spec.token] = rawVal
			}
			// Also normalize current step's extracted raw values in this step's comparison line.
			cmpLine = replacePerSideTokens(cmpLine, rawValsForNorm)
			lines = append(lines, cmpLine)
			snaps = append(snaps, snapshotTree(p.sharedCWD))
		}
		return lines, snaps, nil
	}
	goLines, goSnaps, err := runSideWithPerStepTokens(p.goP, p.goEnv)
	if err != nil {
		return fmt.Errorf("go side: %w", err)
	}
	if err := restoreTree(p.sharedCWD, snap0); err != nil {
		return err
	}
	bloodLines, bloodSnaps, err := runSideWithPerStepTokens(p.bloodP, p.bloodEnv)
	if err != nil {
		return fmt.Errorf("blood side: %w", err)
	}
	_ = restoreTree(p.sharedCWD, snap0)

	for i := range steps {
		p.compared++
		p.normEqual++
		if goLines[i] != bloodLines[i] {
			return fmt.Errorf("dynamic sequence %s step %d (%s) mismatch\nargs=%s\ngo  = %s\nblood= %s",
				label, i, steps[i].name, truncStr(mustJSON(steps[i].args), 1500), truncStr(goLines[i], 3000), truncStr(bloodLines[i], 3000))
		}
		if err := compareTreeSnaps(goSnaps[i], bloodSnaps[i]); err != nil {
			return fmt.Errorf("dynamic sequence %s step %d file tree mismatch: %w", label, i, err)
		}
	}
	return nil
}

func TestBashJobsChainedAndSeededParity(t *testing.T) {
	cwd := t.TempDir()
	log1 := filepath.Join(cwd, "job1.log")
	log2 := filepath.Join(cwd, "job2.log")
	_ = os.WriteFile(log1, []byte("first line\nsecond é😀 line\nthird\n"), 0o600)
	_ = os.WriteFile(log2, []byte("other job log\n"), 0o600)

	pe := standardProcessEnv(map[string]string{"CAVE_TOOLS_PROFILE": "full"})

	// 1. Real bash_start jobs chained into bash_status / bash_stop via returned jobIds.
	p1 := newPair(t, cwd, nil)
	jobSteps := []seqStep{
		{
			name:    "start-true",
			args:    map[string]any{"name": "cave__bash_start", "state": "present", "partial": map[string]any{"session_id": "jowner", "cwd": cwd, "env": map[string]any{"PATH": "<PATH>"}}, "args": map[string]any{"command": "printf 'out1\\nout2\\n'", "description": "seq job 1"}, "process_env": pe},
			extract: []tokenSpec{{token: "<REAL_JOB1>", re: `jobId: ([A-Za-z0-9]+)`, group: 1, which: "text"}},
		},
		{
			name: "status-wait1",
			args: map[string]any{"name": "cave__bash_status", "state": "present", "partial": map[string]any{"session_id": "jowner", "cwd": cwd, "env": map[string]any{}}, "args": map[string]any{"jobId": "<REAL_JOB1>", "wait": 10}, "process_env": pe},
		},
		{
			name: "status-list-session",
			args: map[string]any{"name": "cave__bash_status", "state": "present", "partial": map[string]any{"session_id": "jowner", "cwd": cwd, "env": map[string]any{}}, "args": map[string]any{}, "process_env": pe},
		},
		{
			name: "status-other-session",
			args: map[string]any{"name": "cave__bash_status", "state": "present", "partial": map[string]any{"session_id": "different-session", "cwd": cwd, "env": map[string]any{}}, "args": map[string]any{"jobId": "<REAL_JOB1>"}, "process_env": pe},
		},
		{
			name: "stop-exited",
			args: map[string]any{"name": "cave__bash_stop", "state": "present", "partial": map[string]any{"session_id": "jowner", "cwd": cwd, "env": map[string]any{}}, "args": map[string]any{"jobId": "<REAL_JOB1>"}, "process_env": pe},
		},
	}
	extraNorm := func(s string) string {
		// Child PID varies per run: normalize numeric pid fields in status output.
		return normalizeJobPidsInText(s)
	}
	if err := compareDynamicSequence(p1, "real-bash-jobs", jobSteps, extraNorm); err != nil {
		t.Fatal(err)
	}

	// 2. Deterministic seeded job rows (dead PID 99999999 > pid_max so never alive; no real process touched).
	for _, st := range []string{"present", "undefined", "null"} {
		p2 := newPair(t, cwd, nil)
		seedJobs := []any{
			map[string]any{"job_id": "seed-job-a", "pid": 99999999, "session_id": "sessA", "command": "cmd a", "workdir": cwd, "started_at": 1000, "ended_at": 2000, "exit_code": 0, "signal": nil, "state": "exited", "log_path": log1},
			map[string]any{"job_id": "seed-job-b", "pid": 99999999, "session_id": "sessB", "command": "cmd b", "workdir": cwd, "started_at": 3000, "ended_at": nil, "exit_code": nil, "signal": nil, "state": "running", "log_path": log2},
		}
		seedJobsBoth(t, p2, pe, seedJobs)

		callers := []struct {
			session string
			args    map[string]any
			tool    string
		}{
			{"sessA", map[string]any{"jobId": "seed-job-a"}, "cave__bash_status"},
			{"sessA", map[string]any{"jobId": "seed-job-b"}, "cave__bash_status"},
			{"sessB", map[string]any{"jobId": "seed-job-b", "tail_lines": 1}, "cave__bash_status"},
			{"sessB", map[string]any{"jobId": "seed-job-b", "tail_lines": 0, "cursor": 3}, "cave__bash_status"},
			{"other", map[string]any{"jobId": "seed-job-b"}, "cave__bash_status"},
			{"sessA", map[string]any{}, "cave__bash_status"},
			{"sessB", map[string]any{}, "cave__bash_status"},
			{"sessA", map[string]any{"jobId": "seed-job-a", "signal": "SIGTERM"}, "cave__bash_stop"},
			{"sessB", map[string]any{"jobId": "seed-job-b"}, "cave__bash_stop"},
			{"other", map[string]any{"jobId": "seed-job-a"}, "cave__bash_stop"},
			{"sessA", map[string]any{"jobId": "missing-job"}, "cave__bash_stop"},
		}
		for i, c := range callers {
			argsVal := any(c.args)
			if st != "present" && i < 3 {
				argsVal = nil
			}
			state := st
			if i >= 3 {
				state = "present"
			}
			m := map[string]any{
				"name": c.tool, "args": argsVal, "state": state, "variant": "main",
				"partial": map[string]any{"session_id": c.session, "cwd": cwd, "env": map[string]any{}},
			}
			m = withProcessEnv(m, pe)
			// Isolate each caller in its own fresh pair so job state transitions do not cross-contaminate.
			if i%4 == 0 {
				p2 = newPair(t, cwd, nil)
				seedJobsBoth(t, p2, pe, seedJobs)
			}
			if err := p2.compareIsolated("call_tool", m, false); err != nil {
				t.Fatalf("seeded job case st=%s i=%d (%+v): %v", state, i, c, err)
			}
		}
	}

}
