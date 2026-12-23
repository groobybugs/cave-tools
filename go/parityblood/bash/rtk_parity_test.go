//go:build parityblood

package bashparity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
)

const fakeRTKScript = `#!/bin/sh
if [ "$1" = "--version" ]; then
  printf 'rtk-fake 0\n'
  exit 0
fi
if [ "$1" = "rewrite" ]; then
  shift
  cmd="$*"
  if [ -n "$FAKE_RTK_SLEEP_MS" ]; then
    sleep 4
  fi
  if [ "$FAKE_RTK_EMPTY" = "1" ]; then
    exit 1
  fi
  if [ "$FAKE_RTK_IDENTICAL" = "1" ]; then
    printf '%s' "$cmd"
    exit 0
  fi
  case "$cmd" in
    "echo hi") printf 'echo rewritten-hi' ;;
    "echo double") printf 'echo rewritten-double' ;;
    "weirdcmd --flag") printf 'echo rewritten-weird' ;;
    *) printf 'echo rewritten-default' ;;
  esac
  exit 0
fi
exit 1
`

func TestRtkRewriteParity(t *testing.T) {
	dir := t.TempDir()
	fakeDir := t.TempDir()
	fakePath := filepath.Join(fakeDir, "rtk")
	if err := os.WriteFile(fakePath, []byte(fakeRTKScript), 0o755); err != nil {
		t.Fatal(err)
	}
	pathEnv := fakeDir + string(os.PathListSeparator) + os.Getenv("PATH")
	baseEnv := processEnv()
	baseEnv["PATH"] = pathEnv
	baseEnv["FAKE_RTK_IDENTICAL"] = ""
	baseEnv["FAKE_RTK_EMPTY"] = ""
	baseEnv["FAKE_RTK_SLEEP_MS"] = ""

	p := startProbe(t, "PATH="+pathEnv)
	t.Setenv("PATH", pathEnv)
	compression.ResetRTKAvailabilityCache()
	t.Cleanup(compression.ResetRTKAvailabilityCache)

	ctxSpec := ctxJSON(dir, baseEnv, nil)
	// Start both sides from clean rtk accounting for this session.
	resetReq := map[string]any{"fn": "reset_stats", "ctx": ctxSpec}
	if reply := p.call(t, resetReq); !reply.OK {
		t.Fatalf("reset_stats: %s", reply.Error)
	}
	call := &rt.CallContext{SessionID: "parity", Cwd: dir, Env: baseEnv, ClientID: "local"}
	rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
		compression.ResetStats(ctx)
		return struct{}{}
	})

	cases := []struct {
		name   string
		envMod map[string]string
		args   map[string]any
	}{
		{"rewrite-plain", nil, map[string]any{"command": "echo hi", "description": "d"}},
		{"double-wrap", nil, map[string]any{"command": "rtk echo double", "description": "d"}},
		{"rewrite-wrapped", nil, map[string]any{"command": "rtk echo hi", "description": "d"}},
		{"identical", map[string]string{"FAKE_RTK_IDENTICAL": "1"}, map[string]any{"command": "echo same", "description": "d"}},
		{"empty-stdout", map[string]string{"FAKE_RTK_EMPTY": "1"}, map[string]any{"command": "weirdcmd --flag", "description": "d"}},
		{"env-prefix", nil, map[string]any{"command": "FOO=1 rtk echo hi", "description": "d"}},
		{"quoted-rtk", nil, map[string]any{"command": "\"rtk echo hi\"", "description": "d"}},
		{"cli-mode-rewrite", nil, map[string]any{"command": "echo hi", "description": "d", "__cli": true}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			env := processEnv()
			env["PATH"] = pathEnv
			env["FAKE_RTK_IDENTICAL"] = ""
			env["FAKE_RTK_EMPTY"] = ""
			env["FAKE_RTK_SLEEP_MS"] = ""
			for key, value := range baseEnv {
				if key != "PATH" && key != "FAKE_RTK_IDENTICAL" && key != "FAKE_RTK_EMPTY" && key != "FAKE_RTK_SLEEP_MS" {
					env[key] = value
				}
			}
			t.Setenv("FAKE_RTK_IDENTICAL", "")
			t.Setenv("FAKE_RTK_EMPTY", "")
			t.Setenv("FAKE_RTK_SLEEP_MS", "")
			for k, v := range testCase.envMod {
				env[k] = v
				t.Setenv(k, v)
			}
			spec := ctxJSON(dir, env, nil)
			checkHandle(t, p, dir, env, testCase.args)
			_ = spec
		})
	}

	// Rtk stats must agree after the workload.
	gotReply := p.call(t, map[string]any{"fn": "rtk_stats", "ctx": ctxSpec})
	if !gotReply.OK {
		t.Fatalf("rtk_stats: %s", gotReply.Error)
	}
	var got, want any
	if err := json.Unmarshal(gotReply.Result, &got); err != nil {
		t.Fatal(err)
	}
	var wantRaw []byte
	rt.RunWithContext(context.Background(), call, func(ctx context.Context) struct{} {
		raw, err := json.Marshal(compression.GetRtkStats(ctx))
		if err != nil {
			t.Fatal(err)
		}
		wantRaw = raw
		return struct{}{}
	})
	if err := json.Unmarshal(wantRaw, &want); err != nil {
		t.Fatal(err)
	}
	compareJSON(t, want, got)
}

func TestRtkDoubleWrapWithoutFakeBinary(t *testing.T) {
	dir := t.TempDir()
	p := startProbe(t)
	env := processEnv()
	// Keep PATH without an rtk executable if the developer has one installed.
	clean := t.TempDir()
	env["PATH"] = clean
	checkHandle(t, p, dir, env, map[string]any{"command": "rtk echo CAVE_RTK_DOUBLEWRAP", "description": "d"})
	checkHandle(t, p, dir, env, map[string]any{"command": "rtk", "description": "d"})
	checkHandle(t, p, dir, env, map[string]any{"command": "FOO=1 rtk echo env-prefix", "description": "d"})
	checkHandle(t, p, dir, env, map[string]any{"command": "rtk.exe ls", "description": "d"})
}

func TestRtkTimeoutFallbackParity(t *testing.T) {
	if testing.Short() {
		t.Skip("fake rtk sleeps past the 3s rewrite timeout")
	}
	dir := t.TempDir()
	fakeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(fakeDir, "rtk"), []byte(fakeRTKScript), 0o755); err != nil {
		t.Fatal(err)
	}
	pathEnv := fakeDir + string(os.PathListSeparator) + os.Getenv("PATH")
	p := startProbe(t, "PATH="+pathEnv)
	t.Setenv("PATH", pathEnv)
	compression.ResetRTKAvailabilityCache()
	t.Cleanup(compression.ResetRTKAvailabilityCache)

	env := processEnv()
	env["PATH"] = pathEnv
	env["FAKE_RTK_SLEEP_MS"] = "1"
	t.Setenv("FAKE_RTK_SLEEP_MS", "1")
	// The fallback command runs the peeled command unchanged.
	checkHandle(t, p, dir, env, map[string]any{"command": "echo timeout-fallback", "description": "d"})
	_ = strings.TrimSpace("")
}
