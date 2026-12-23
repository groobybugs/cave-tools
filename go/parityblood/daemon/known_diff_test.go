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

func TestBuildIDAndTsDistDirEdgeParity(t *testing.T) {
	// 1. package.json with 1e400 in unrelated field (both reject non-finite number -> skip version).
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
			t.Fatalf("1e400 build_id mismatch: go=%s blood=%s", g, b)
		}
		t.Logf("EDGE_PARITY 1e400-package-json build_id: %s (identical)", g)
	}

	// 2. Non-UTF-8 .js filenames in dist root and dist/sub: lossless listing keeps raw bytes -> identical build_id.
	{
		e := newIsolatedEnv(t, "diff-nonutf8")
		p1 := filepath.Join(e.Dist, string([]byte{'b', 'a', 'd', 0xff, '.', 'j', 's'}))
		p2 := filepath.Join(e.Dist, "sub", string([]byte{'b', 'a', 'd', 0xfe, '.', 'j', 's'}))
		for _, full := range []string{p1, p2} {
			if err := os.WriteFile(full, []byte("x"), 0o600); err != nil {
				t.Fatalf("write %q: %v", full, err)
			}
		}
		gp := newGoOpsInDir(t, e.Env, e.Work)
		bp := newBloodProbeInDir(t, e.Env, e.Work)
		g := unmarshalProbeString(t, gp.call("build_id", map[string]any{}))
		b := unmarshalProbeString(t, bp.call("build_id", map[string]any{}))
		gp.close()
		bp.close()
		if g != b {
			t.Fatalf("non-UTF-8 js filename build_id mismatch after lossless fix: go=%s blood=%s", g, b)
		}
		t.Logf("EDGE_PARITY non-utf8-js build_id: %s (identical)", g)
	}

	// 3. Logical PWD symlink path vs physical getcwd: Go os.Getwd PWD rule -> identical ts_dist_dir.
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
		if g != b || g != filepath.Join(linkPath, "dist") {
			t.Fatalf("logical PWD ts_dist_dir mismatch: PWD=%s go=%s blood=%s", linkPath, g, b)
		}
		t.Logf("EDGE_PARITY logical-PWD ts_dist_dir: %s (identical, PWD=%s)", g, linkPath)
	}
}
