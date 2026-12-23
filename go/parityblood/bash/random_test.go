//go:build parityblood

package bashparity

import (
	"context"
	"encoding/json"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/bash"
)

func randomJSONValue(rng *rand.Rand, depth int) any {
	switch rng.Intn(10) {
	case 0:
		return nil
	case 1:
		return true
	case 2:
		return false
	case 3, 4:
		return randomNumber(rng)
	case 5, 6, 7:
		return randomString(rng)
	case 8:
		if depth < 2 {
			n := rng.Intn(4)
			items := make([]any, n)
			for i := range items {
				items[i] = randomJSONValue(rng, depth+1)
			}
			return items
		}
		return randomString(rng)
	default:
		if depth < 2 {
			return map[string]any{"k": randomJSONValue(rng, depth+1)}
		}
		return randomString(rng)
	}
}

func randomNumber(rng *rand.Rand) float64 {
	switch rng.Intn(16) {
	case 0:
		return 0
	case 1:
		return 1
	case 2:
		return -1
	case 3:
		return 1.5
	case 4:
		return 0.5
	case 5:
		return 1e21
	case 6:
		return 1e-7
	case 7:
		return 1e300
	case 8:
		return 600000
	case 9:
		return 600001
	case 10:
		return 120000
	case 11:
		return -2.5
	case 12:
		return float64(rng.Intn(1000))
	default:
		return rng.Float64()*1000 - 500
	}
}

func randomString(rng *rand.Rand) string {
	words := []string{
		"", " ", "echo", "hi", "0", "1", "1.5", "1e3", "0x10", "0b101", "0o17",
		"Infinity", "-Infinity", "+Infinity", "NaN", "inf", "nan", " 12 ",
		"12px", "+0x10", "1_000", ".5", "5.", "1e309", "1e-400", "0x",
		"0xffffffffffffffff", "0x10000000000000000", "-0", "true", "false",
		"null", "hello world", "a/b", "a//b", "..", ".", "é", "🙂", "世界",
		"line\r\nnext", "\ufeffbom", "same line", "token=abcdef0123456789abcdef0123456789",
		"api_key=AKIAIOSFODNN7EXAMPLE", "Authorization: Bearer sk-live-abc123xyz789secret",
	}
	return words[rng.Intn(len(words))]
}

func TestRandomShellExitCodeParity(t *testing.T) {
	p := startProbe(t)
	rng := rand.New(rand.NewSource(20261223))
	for i := 0; i < 2000; i++ {
		req := map[string]any{
			"fn":        "shell_exit_code",
			"timed_out": rng.Intn(3) == 0,
		}
		result := rt.RunCommandResult{TimedOut: req["timed_out"].(bool)}
		if rng.Intn(2) == 0 {
			code := rng.Intn(256) - 1
			req["exit_code"] = code
			result.ExitCode = &code
		}
		signals := []string{"SIGTERM", "SIGKILL", "SIGHUP", "SIGUSR1", "SIGSYS", "SIGBOGUS", ""}
		if rng.Intn(2) == 0 {
			name := signals[rng.Intn(len(signals))]
			req["signal"] = name
			result.Signal = &name
		}
		reply := p.call(t, req)
		if !reply.OK {
			t.Fatalf("case %d: probe failed: %s", i, reply.Error)
		}
		var got int
		if err := json.Unmarshal(reply.Result, &got); err != nil {
			t.Fatal(err)
		}
		want := bash.ShellExitCode(result)
		if got != want {
			t.Fatalf("case %d: ShellExitCode = %d, want %d (req=%v)", i, got, want, req)
		}
	}
}

func TestRandomTimeoutArgumentsParity(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	rng := rand.New(rand.NewSource(0xba5e))
	for i := 0; i < 2000; i++ {
		value := randomJSONValue(rng, 0)
		args := map[string]any{
			"command":     "",
			"description": "random timeout",
			"timeout":     value,
		}
		if rng.Intn(4) == 0 {
			args["redact_secrets"] = randomJSONValue(rng, 0)
		}
		if rng.Intn(4) == 0 {
			args["allowFailure"] = randomJSONValue(rng, 0)
		}
		ctxSpec := ctxJSON(dir, env, nil)
		result, err := callGo(t, ctxSpec, args)
		want := renderGoResult(t, result, err)
		got := probeHandleReply(t, p, ctxSpec, args)
		if !jsonEqual(want, got) {
			t.Fatalf("case %d args=%v\ngo:\n%v\nblood:\n%v", i, args, want, got)
		}
	}
}

func TestRandomWorkdirAndCommandArgumentsParity(t *testing.T) {
	root := t.TempDir()
	missingCwd := filepath.Join(root, "missing-cwd")
	p := startProbe(t)
	env := processEnv()
	rng := rand.New(rand.NewSource(0x5eed))
	for i := 0; i < 1500; i++ {
		workdir := randomJSONValue(rng, 0)
		if s, ok := workdir.(string); ok {
			workdir = strings.ReplaceAll(strings.ReplaceAll(s, "/", "_"), "\x00", "")
		}
		command := randomJSONValue(rng, 0)
		args := map[string]any{
			"description": "random workdir",
		}
		if rng.Intn(5) != 0 {
			args["command"] = command
		}
		if rng.Intn(5) != 0 {
			args["workdir"] = workdir
		}
		if rng.Intn(3) == 0 {
			args["redact_secrets"] = randomJSONValue(rng, 0)
		}
		if rng.Intn(3) == 0 {
			args["allowFailure"] = randomJSONValue(rng, 0)
		}
		ctxSpec := ctxJSON(missingCwd, env, nil)
		result, err := callGo(t, ctxSpec, args)
		want := renderGoResult(t, result, err)
		got := probeHandleReply(t, p, ctxSpec, args)
		if !jsonEqual(want, got) {
			t.Fatalf("case %d args=%v\ngo:\n%v\nblood:\n%v", i, args, want, got)
		}
	}
}

func TestRandomFilterParity(t *testing.T) {
	p := startProbe(t)
	env := processEnv()
	ctxSpec := ctxJSON("/", env, nil)
	rng := rand.New(rand.NewSource(0xf117e2))
	commands := []string{"echo x", "git commit -m msg", "cat file", "jq .", "curl http://x", ""}
	tokens := []string{
		"", "line", "same line", "héllo", "🙂 世界", "row\r", "\ufeffbom",
		"\x1b[31mred\x1b[0m", "api_key=AKIAIOSFODNN7EXAMPLE", "token=abcdef0123456789abcdef0123456789",
		"a   ", "\t", "x", "123", "   ", "{", "}",
	}
	for i := 0; i < 1000; i++ {
		command := commands[rng.Intn(len(commands))]
		var stdoutLines []string
		n := rng.Intn(16)
		for j := 0; j < n; j++ {
			stdoutLines = append(stdoutLines, tokens[rng.Intn(len(tokens))])
		}
		stdout := strings.Join(stdoutLines, "\n")
		if rng.Intn(3) == 0 {
			stdout += "\n"
		}
		stderr := ""
		if rng.Intn(3) == 0 {
			stderr = strings.Join(stdoutLines[:rng.Intn(len(stdoutLines)+1)], "\n")
		}
		req := map[string]any{
			"fn":      "filter",
			"ctx":     ctxSpec,
			"command": command,
			"stdout":  stdout,
			"stderr":  stderr,
		}
		input := bash.ShellOutput{Command: command, Stdout: stdout, Stderr: stderr}
		if rng.Intn(2) == 0 {
			redact := rng.Intn(2) == 0
			req["redact"] = redact
			input.Redact = &redact
		}
		if rng.Intn(5) == 0 {
			rewritten := commands[rng.Intn(len(commands))]
			req["rewritten_command"] = rewritten
			input.RewrittenCommand = &rewritten
		}
		reply := p.call(t, req)
		if !reply.OK {
			t.Fatalf("case %d: probe failed: %s", i, reply.Error)
		}
		var got struct {
			Stdout string `json:"stdout"`
			Stderr string `json:"stderr"`
		}
		if err := json.Unmarshal(reply.Result, &got); err != nil {
			t.Fatal(err)
		}
		call := &rt.CallContext{SessionID: "parity", Cwd: "/", Env: env, ClientID: "local"}
		var want bash.FilteredShellOutput
		rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
			want = bash.FilterShellOutput(ctx, input)
			return struct{}{}
		})
		if got.Stdout != want.Stdout || got.Stderr != want.Stderr {
			t.Fatalf("case %d input=%+v\ngo stdout=%q stderr=%q\nblood stdout=%q stderr=%q", i, input, want.Stdout, want.Stderr, got.Stdout, got.Stderr)
		}
	}
}

func jsonEqual(a, b any) bool {
	ra, err := json.Marshal(a)
	if err != nil {
		panic(err)
	}
	rb, err := json.Marshal(b)
	if err != nil {
		panic(err)
	}
	return string(ra) == string(rb)
}
