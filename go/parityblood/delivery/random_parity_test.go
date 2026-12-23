//go:build parityblood

package delivery

import (
	"encoding/hex"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeededRandomPythonParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0xDE11)) // deterministic seed
	pool := []rune{
		'a', 'Z', '0', ' ', '\t', '\n', '\r', 0x00, 0x1f, 0x7f,
		0x80, 0x85, 0xa0, 0x100, 0x3a3, 0x2028, 0x2029, 0x3000, 0xfeff,
		0x1f600, 0x1f4a9, 0x10ffff, 0x0301,
	}
	randomText := func(maxLen int) string {
		n := rng.Intn(maxLen)
		b := strings.Builder{}
		for i := 0; i < n; i++ {
			b.WriteRune(pool[rng.Intn(len(pool))])
		}
		return b.String()
	}
	tasks := 0
	for iter := 0; iter < 2500; iter++ {
		text := randomText(50)
		compareExact(t, fmt.Sprintf("random/piggy_utf16/%d", iter), sharedGo, sharedBlood, "piggy_utf16", map[string]any{"text": text})
		compareExact(t, fmt.Sprintf("random/go_trim_space/%d", iter), sharedGo, sharedBlood, "go_trim_space", map[string]any{"text": text})
		compareExact(t, fmt.Sprintf("random/job_header_line/%d", iter), sharedGo, sharedBlood, "job_header_line", map[string]any{"line": text})
		tasks += 3

		// Random environment switch spelling from a mixed alphabet.
		envAlphabet := []rune{
			'o', 'O', 'f', 'F', 'n', 'N', 't', 'T', 'r', 'R', 'u', 'U', 'e', 'E', 'a', 'A', 'l', 'L', 's', 'S',
			'0', '1', ' ', '\t', '\n', '\r', 0x85, 0xa0, 0xfeff, 0x3000, '-', '+', 'x', 'İ', 'K', '😀',
		}
		envStr := func(maxLen int) string {
			n := rng.Intn(maxLen)
			b := strings.Builder{}
			for i := 0; i < n; i++ {
				b.WriteRune(envAlphabet[rng.Intn(len(envAlphabet))])
			}
			return b.String()
		}
		env := map[string]any{}
		if rng.Intn(2) == 0 {
			env["CAVE_TOOLS_JOB_PIGGYBACK"] = envStr(12)
		}
		if rng.Intn(4) == 0 {
			env["CAVE_TOOLS_JOB_NOTIFY"] = envStr(12)
		}
		if rng.Intn(4) == 0 {
			env["CAVE_TOOLS_JOB_NOTIFY_MODE"] = envStr(12)
		}
		if rng.Intn(4) == 0 {
			env["CAVE_TOOLS_JOB_NOTIFY_OUTPUT"] = envStr(12)
		}
		hosts := []string{"unknown", "opencode", "codex", "cursor", "claude", "", "OpenCode"}
		host := hosts[rng.Intn(len(hosts))]
		compareExact(t, fmt.Sprintf("random/enabled/%d", iter), sharedGo, sharedBlood, "job_piggyback_enabled", map[string]any{"host": host, "env": env})
		compareExact(t, fmt.Sprintf("random/notify_off/%d", iter), sharedGo, sharedBlood, "job_piggyback_notify_off", map[string]any{"env": env})
		compareExact(t, fmt.Sprintf("random/failures_only/%d", iter), sharedGo, sharedBlood, "job_notify_failures_only", map[string]any{"env": env})
		compareExact(t, fmt.Sprintf("random/output_mode/%d", iter), sharedGo, sharedBlood, "job_notify_output_mode", map[string]any{"env": env})
		tasks += 4

		// Random env for tasks switches and timing.
		tenv := map[string]any{}
		if rng.Intn(2) == 0 {
			tenv["CAVE_TOOLS_TASKS"] = envStr(8)
		}
		if rng.Intn(2) == 0 {
			switch rng.Intn(8) {
			case 0:
				tenv["CAVE_TOOLS_TASK_AFTER_MS"] = envStr(20)
			case 1:
				tenv["CAVE_TOOLS_TASK_AFTER_MS"] = fmt.Sprintf("%d", rng.Int63n(100000))
			case 2:
				tenv["CAVE_TOOLS_TASK_AFTER_MS"] = fmt.Sprintf("%d", -rng.Int63n(100))
			case 3:
				tenv["CAVE_TOOLS_TASK_AFTER_MS"] = "+" + fmt.Sprintf("%d", rng.Intn(1000))
			case 4:
				tenv["CAVE_TOOLS_TASK_AFTER_MS"] = "0"
			case 5:
				tenv["CAVE_TOOLS_TASK_AFTER_MS"] = "9223372036854775807"
			case 6:
				tenv["CAVE_TOOLS_TASK_AFTER_MS"] = "9223372036854775808"
			default:
				tenv["CAVE_TOOLS_TASK_AFTER_MS"] = ""
			}
		}
		compareExact(t, fmt.Sprintf("random/tasks_enabled/%d", iter), sharedGo, sharedBlood, "tasks_enabled", map[string]any{"env": tenv})
		compareExact(t, fmt.Sprintf("random/task_after/%d", iter), sharedGo, sharedBlood, "task_after", map[string]any{"env": tenv})
		tasks += 2

		// Random UTF-16 unit arrays (including lone surrogates).
		unitsLen := rng.Intn(12)
		units := make([]int, unitsLen)
		for i := range units {
			switch rng.Intn(4) {
			case 0:
				units[i] = 0xd800 + rng.Intn(0x400)
			case 1:
				units[i] = 0xdc00 + rng.Intn(0x400)
			default:
				units[i] = rng.Intn(0x10000)
			}
		}
		compareExact(t, fmt.Sprintf("random/from_utf16/%d", iter), sharedGo, sharedBlood, "piggy_from_utf16", map[string]any{"units": units})
		tasks++

		// Random invalid UTF-8 byte strings for the Go-compatible decoder.
		byteLen := rng.Intn(12)
		raw := make([]byte, byteLen)
		for i := range raw {
			raw[i] = byte(rng.Intn(256))
		}
		compareExact(t, fmt.Sprintf("random/decode_utf8/%d", iter), sharedGo, sharedBlood, "go_decode_utf8_hex", map[string]any{"hex": hex.EncodeToString(raw)})
		tasks++

		// Random meta shapes for requestDeclaresTasks.
		metaVariants := []map[string]any{
			nil,
			{},
			{"io.modelcontextprotocol/clientCapabilities": nil},
			{"io.modelcontextprotocol/clientCapabilities": map[string]any{}},
			{"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": nil}},
			{"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{}}},
			{"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{"io.modelcontextprotocol/tasks": nil}}},
			{"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{"io.modelcontextprotocol/tasks": map[string]any{"x": float64(1)}}}},
			{"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{"other": float64(2)}}},
			{"io.modelcontextprotocol/clientCapabilities": "nope"},
			{"extra": text},
		}
		meta := metaVariants[rng.Intn(len(metaVariants))]
		compareExact(t, fmt.Sprintf("random/request_declares/%d", iter), sharedGo, sharedBlood, "request_declares_tasks", map[string]any{"meta": meta})
		tasks++
	}
	if tasks < 2000 {
		t.Fatalf("only %d random cases", tasks)
	}
}

func TestSeededRandomJobShapes(t *testing.T) {
	rng := rand.New(rand.NewSource(0x10B5))
	states := []string{"running", "exited", "killed", "lost", "weird", ""}
	for i := 0; i < 400; i++ {
		state := states[rng.Intn(len(states))]
		var exit any
		if rng.Intn(3) != 0 {
			exit = int64(rng.Intn(600) - 300)
		}
		var sig any
		if rng.Intn(4) == 0 {
			sigs := []any{"", "SIGTERM", "SIGKILL", "é"}
			sig = sigs[rng.Intn(len(sigs))]
		}
		job := map[string]any{"jobId": fmt.Sprintf("j-%d", i), "state": state, "exitCode": exit, "signal": sig, "logPath": ""}
		compareExact(t, fmt.Sprintf("random/job_failed/%d", i), sharedGo, sharedBlood, "job_failed", map[string]any{"job": job})
		compareExact(t, fmt.Sprintf("random/job_summary/%d", i), sharedGo, sharedBlood, "format_job_summary", map[string]any{
			"env": sharedReqEnv(map[string]any{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": "all"}),
			"job": job,
		})
	}
}

func TestSeededRandomLogTailParity(t *testing.T) {
	rng := rand.New(rand.NewSource(0x106A11))
	dir := filepath.Join(baseRootDir, "randlogs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pieces := [][]byte{
		[]byte("# cave-job r\n"), []byte("# command: echo hi\n"), []byte("# started: now\n"),
		[]byte("hello\n"), []byte("héllo 😀\n"), []byte("\xef\xbb\xbfbom\n"), []byte("a\r\nb\r\n"),
		[]byte("Authorization: Bearer sk-random-secret-0123456789abcdef\n"),
		[]byte("token=0123456789abcdef0123456789abcdef\n"),
		[]byte("\xff\xfe\xe2\x82\x28\xc3\x28\n"), []byte("\u0085\u00a0\u3000\n"),
		[]byte(strings.Repeat("z", 260) + "\n"), []byte("\n"), []byte("\t \r\n"),
	}
	for n := 0; n < 300; n++ {
		body := strings.Builder{}
		parts := rng.Intn(60)
		for i := 0; i < parts; i++ {
			p := pieces[rng.Intn(len(pieces))]
			body.Write(p)
		}
		// Sometimes make the log larger than the 16 KiB tail window.
		if rng.Intn(5) == 0 {
			for i := 0; i < 800; i++ {
				body.WriteString(fmt.Sprintf("chunk-%04d %s\n", i, strings.Repeat("q", 20)))
			}
		}
		logPath := filepath.Join(dir, "rand.log")
		if err := os.WriteFile(logPath, []byte(body.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		state := "exited"
		if rng.Intn(4) == 0 {
			state = "lost"
		}
		job := map[string]any{
			"jobId": fmt.Sprintf("r-%d", n), "pid": 5, "sessionId": "rs", "command": "echo hi",
			"startedAt": int64(1000), "endedAt": int64(2000), "exitCode": int64(rng.Intn(3)),
			"state": state, "logPath": logPath,
		}
		if rng.Intn(3) == 0 {
			job["signal"] = "SIGTERM"
		}
		if rng.Intn(5) == 0 {
			job["logPath"] = filepath.Join(dir, "missing.log")
		}
		modes := []string{"all", "off", "failures"}
		mode := modes[rng.Intn(len(modes))]
		env := sharedReqEnv(map[string]any{"CAVE_TOOLS_JOB_NOTIFY_OUTPUT": mode})
		compareExact(t, fmt.Sprintf("random/logtail/%d", n), sharedGo, sharedBlood, "bounded_job_tail", map[string]any{"env": env, "job": job})
		compareExact(t, fmt.Sprintf("random/logsumm/%d", n), sharedGo, sharedBlood, "format_job_summary", map[string]any{"env": env, "job": job})
	}
}
