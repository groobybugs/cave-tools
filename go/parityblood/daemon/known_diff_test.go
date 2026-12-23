//go:build parityblood

package daemonparity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func unmarshalProbeString(t *testing.T, r probeResp) string {
	t.Helper()
	if !r.OK {
		t.Fatalf("probe failed: %s", r.Error)
	}
	var s string
	if err := json.Unmarshal(r.Result, &s); err != nil {
		t.Fatalf("unmarshal string %s: %v", string(r.Result), err)
	}
	return s
}

func TestKnownDifferencesDocumentedEvidence(t *testing.T) {
	// 1. package.json with 1e400 in unrelated field: verified identical in both (not a difference).
	{
		e := newIsolatedEnv(t, "diff-1e400")
		writeFileT(t, filepath.Join(e.Proj, "package.json"), `{"version":"1.2.3","extra":1e400}`)
		gp := newGoOpsInDir(t, e.Env, e.Work)
		bp := newBloodProbeInDir(t, e.Env, e.Work)
		g := unmarshalProbeString(t, gp.call("build_id", map[string]any{}))
		b := unmarshalProbeString(t, bp.call("build_id", map[string]any{}))
		gp.close()
		bp.close()
		if g != b {
			t.Fatalf("1e400 build_id expected identical, go=%s blood=%s", g, b)
		}
		t.Logf("EVIDENCE 1e400-package-json build_id: go=%s blood=%s (identical)", g, b)
	}

	// 2. Non-UTF-8 .js filename inside dist: Go ReadDir includes raw bytes; Blood std.os.list_dir skips non-UTF-8 names.
	{
		e := newIsolatedEnv(t, "diff-nonutf8")
		badName := []byte{'b', 'a', 'd', 0xff, '.', 'j', 's'}
		p := filepath.Join(e.Dist, string(badName))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		gp := newGoOpsInDir(t, e.Env, e.Work)
		bp := newBloodProbeInDir(t, e.Env, e.Work)
		g := unmarshalProbeString(t, gp.call("build_id", map[string]any{}))
		b := unmarshalProbeString(t, bp.call("build_id", map[string]any{}))
		gp.close()
		bp.close()
		if g == b {
			t.Fatalf("expected non-UTF-8 filename build_id divergence (or remove documented difference), both=%s", g)
		}
		t.Logf("EVIDENCE non-utf8-js build_id: go=%s blood=%s", g, b)
	}

	// 3. Logical PWD symlink path vs physical getcwd in ts_dist_dir cwd walk-up.
	{
		e := newIsolatedEnv(t, "diff-pwd")
		realProj := filepath.Join(e.Root, "realdir", "proj")
		os.MkdirAll(filepath.Join(realProj, "dist"), 0o700)
		writeFileT(t, filepath.Join(realProj, "package.json"), `{"version":"9.9.9"}`)
		writeFileT(t, filepath.Join(realProj, "dist", "x.js"), "x\n")
		symDir := filepath.Join(e.Root, "sym-parent")
		os.MkdirAll(symDir, 0o700)
		linkPath := filepath.Join(symDir, "linkproj")
		if err := os.Symlink(realProj, linkPath); err != nil {
			t.Fatal(err)
		}
		env := e.With(map[string]string{"CAVE_TOOLS_GO_DIST_DIR": "\x00unset", "PWD": linkPath})
		gp := newGoOpsInDir(t, env, linkPath)
		bp := newBloodProbeInDir(t, env, linkPath)
		g := unmarshalProbeString(t, gp.call("ts_dist_dir", map[string]any{}))
		b := unmarshalProbeString(t, bp.call("ts_dist_dir", map[string]any{}))
		gp.close()
		bp.close()
		if g == b {
			t.Fatalf("expected logical PWD ts_dist_dir divergence, both=%s", g)
		}
		t.Logf("EVIDENCE logical-PWD ts_dist_dir: PWD=%s physicalCwd=%s go=%s blood=%s", linkPath, realProj, g, b)
	}
}
