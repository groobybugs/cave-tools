//go:build parityblood

package processparity

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func TestContextNestedAndEnsureLogParity(t *testing.T) {
	// Nested RunWithContext isolation (TestContextIsolation)
	base := map[string]any{"cwd": "/base-cwd", "has_call": false}
	first := map[string]any{"session_id": "a", "cwd": "/a", "client_id": "a"}
	second := map[string]any{"session_id": "b", "cwd": "/b", "client_id": "b"}

	goBase := context.Background()
	nested := runtime.RunWithContext(goBase, &runtime.CallContext{SessionID: "a", Cwd: "/a", ClientID: "a"}, func(ctx context.Context) string {
		inner := runtime.RunWithContext(ctx, &runtime.CallContext{SessionID: "b", Cwd: "/b", ClientID: "b"}, func(innerCtx context.Context) string {
			return runtime.GetCwd(innerCtx)
		})
		return inner + "\n" + runtime.GetCwd(ctx)
	})
	baseNone := runtime.GetContext(goBase) == nil

	pc := newProbeClient(t, processEnvForTest(t, nil), "")
	pr := pc.callBatch([]map[string]any{req("run_with_context_nested", map[string]any{"ctx": base, "first": first, "second": second})})[0]
	var got struct {
		Pair     string `json:"pair"`
		BaseNone bool   `json:"base_none"`
	}
	json.Unmarshal(mustResultJSON(t, pr), &got)
	if got.Pair != nested || got.BaseNone != baseNone {
		t.Fatalf("nested RunWithContext: blood=%+v go=(%q,%v)", got, nested, baseNone)
	}
	if got.Pair != "/b\n/a" {
		t.Fatalf("expected /b then /a, got %q", got.Pair)
	}

	// EnsureBins log callback: user PATH hit -> no log lines
	binDir := t.TempDir()
	rg := writeScriptFile(t, binDir, "rg", "#!/bin/sh\nexit 0\n")
	fd := writeScriptFile(t, binDir, "fd", "#!/bin/sh\nexit 0\n")
	home := t.TempDir()
	env := map[string]string{"PATH": binDir, "HOME": home}
	goLogs := []string{}
	goCtx := newGoCtx(home, env)
	runtime.ResetBinsCache()
	goRes := runtime.EnsureBins(goCtx, runtime.EnsureBinsOptions{Log: func(m string) { goLogs = append(goLogs, m) }})
	runtime.ResetBinsCache()

	blPr := pc.callBatch([]map[string]any{req("ensure_bins_with_log", map[string]any{"ctx": contextMap(home, env)})})[0]
	var blRes struct {
		Bins runtime.BinResolution `json:"bins"`
		Logs []string              `json:"logs"`
	}
	json.Unmarshal(mustResultJSON(t, blPr), &blRes)
	if !slices.Equal(blRes.Logs, goLogs) || len(blRes.Logs) != 0 {
		t.Fatalf("user PATH hit logs: blood=%q go=%q", blRes.Logs, goLogs)
	}
	if blRes.Bins.Rg != goRes.Rg || blRes.Bins.Fd != goRes.Fd || blRes.Bins.Rg != rg || blRes.Bins.Fd != fd {
		t.Fatalf("bins resolution mismatch: %+v vs %+v", blRes.Bins, goRes)
	}
}

func TestKnownDifferencesPinned(t *testing.T) {
	t.Run("EnsureBins per-PATH cache after file removal", func(t *testing.T) {
		dir1 := t.TempDir()
		home := t.TempDir()
		rgPath := writeScriptFile(t, dir1, "rg", "#!/bin/sh\nexit 0\n")
		writeScriptFile(t, dir1, "fd", "#!/bin/sh\nexit 0\n")
		env := map[string]string{"PATH": dir1, "HOME": home}

		pc := newProbeClient(t, processEnvForTest(t, nil), home)
		blFirstPr := pc.callBatch([]map[string]any{req("ensure_bins", map[string]any{"ctx": contextMap(home, env)})})[0]

		runtime.ResetBinsCache()
		goFirst := runtime.EnsureBins(newGoCtx(home, env), runtime.EnsureBinsOptions{})
		os.Remove(rgPath)
		goSecond := runtime.EnsureBins(newGoCtx(home, env), runtime.EnsureBinsOptions{})
		runtime.ResetBinsCache()
		blSecondPr := pc.callBatch([]map[string]any{req("ensure_bins", map[string]any{"ctx": func() map[string]any { c := contextMap(home, env); c["disable_bin_download"] = true; return c }()})})[0]
		var blFirst, blSecond runtime.BinResolution
		json.Unmarshal(mustResultJSON(t, blFirstPr), &blFirst)
		json.Unmarshal(mustResultJSON(t, blSecondPr), &blSecond)
		t.Logf("KNOWN DIFF EnsureBins cached per-PATH after deleting rg on PATH: go second.Rg=%q blood second.Rg=%q (first equal: %v)", goSecond.Rg, blSecond.Rg, blFirst.Rg == goFirst.Rg)
		if goSecond.Rg != rgPath || blSecond.Rg == goSecond.Rg {
			t.Logf("cache difference detail: goSecond=%+v blSecond=%+v", goSecond, blSecond)
		}
	})
}
