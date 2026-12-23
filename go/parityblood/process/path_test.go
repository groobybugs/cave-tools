//go:build parityblood

package processparity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func mustWriteFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestPathRealPathSafeParity(t *testing.T) {
	dir := t.TempDir()
	cwd := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	mustWriteFile(t, target, "x", 0o644)
	mustSymlink(t, target, filepath.Join(cwd, "link.txt"))
	mustSymlink(t, target, filepath.Join(cwd, "rel-link.txt"))         // link to abs target
	mustSymlink(t, "../target.txt", filepath.Join(cwd, "missing-rel")) // broken relative link

	realDir := filepath.Join(cwd, "realdir")
	if err := os.MkdirAll(filepath.Join(realDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(realDir, "f.txt"), "y", 0o644)
	mustSymlink(t, filepath.Join(realDir, "sub"), filepath.Join(cwd, "alias-sub"))
	mustSymlink(t, "realdir", filepath.Join(cwd, "alias-realdir"))
	mustSymlink(t, "alias-b", filepath.Join(cwd, "alias-a"))
	mustSymlink(t, "alias-a", filepath.Join(cwd, "alias-b"))
	mustSymlink(t, ".", filepath.Join(cwd, "self-loop"))

	// process-only file test: create file in process cwd, use another ctx cwd
	procOnlyDir := t.TempDir()
	mustWriteFile(t, filepath.Join(procOnlyDir, "process-only.txt"), "x", 0o644)
	otherCwd := t.TempDir()

	ctxEnv := map[string]string{}
	cases := []string{
		filepath.Join(cwd, "link.txt"),
		"missing.txt",
		"link.txt",
		"",
		".",
		"..",
		"realdir/sub/../f.txt",
		"alias-sub/../f.txt",
		"alias-realdir/f.txt",
		"alias-sub",
		"alias-sub/",
		"alias-a",
		"self-loop",
		"self-loop/f.txt",
		filepath.Join(dir, "target.txt"),
		filepath.Join(cwd, "target.txt"),
		filepath.Join(dir, "target.txt", "child"),
		filepath.Join(cwd, "link.txt/"),
		"./alias-sub/./.././f.txt",
	}
	ctxCwd := cwd
	t.Run("main-cwd", func(t *testing.T) {
		pc := newProbeClient(t, processEnvForTest(t, nil), cwd)
		for _, value := range cases {
			goVal, goErr := runtimeRealPathSafe(t, ctxCwd, value)
			pr := pc.callBatch([]map[string]any{req("real_path_safe", map[string]any{"ctx": contextMap(ctxCwd, ctxEnv), "value": value})})[0]
			if goErr != "" {
				if pr.OK || pr.Error != goErr {
					t.Fatalf("RealPathSafe(%q) error mismatch: goErr=%q blood(ok=%v,err=%q)", value, goErr, pr.OK, pr.Error)
				}
			} else {
				got := mustResultStr(t, pr)
				if got != goVal {
					t.Fatalf("RealPathSafe(%q) = %q want %q", value, got, goVal)
				}
			}
		}
	})

	t.Run("other-cwd", func(t *testing.T) {
		t.Chdir(procOnlyDir)
		pc := newProbeClient(t, processEnvForTest(t, nil), procOnlyDir)
		goVal, goErr := runtimeRealPathSafe(t, otherCwd, "process-only.txt")
		if goErr != "" {
			t.Fatal(goErr)
		}
		pr := pc.callBatch([]map[string]any{req("real_path_safe", map[string]any{"ctx": contextMap(otherCwd, ctxEnv), "value": "process-only.txt"})})[0]
		if got := mustResultStr(t, pr); got != goVal || got != filepath.Join(otherCwd, "process-only.txt") {
			t.Fatalf("RealPathSafe server-only relative leak: blood=%q go=%q", got, goVal)
		}
	})
}

func runtimeRealPathSafe(t *testing.T, cwd, value string) (string, string) {
	t.Helper()
	ctx := newGoCtx(cwd, map[string]string{})
	v, err := runtime.RealPathSafe(ctx, value)
	if err != nil {
		return "", err.Error()
	}
	return v, ""
}

func TestPathResolveExistingDirectoryParity(t *testing.T) {
	cwd := t.TempDir()
	realDir := filepath.Join(cwd, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, realDir, filepath.Join(cwd, "link"))
	mustWriteFile(t, filepath.Join(cwd, "file.txt"), "x", 0o644)
	mustSymlink(t, filepath.Join(cwd, "missing-target"), filepath.Join(cwd, "broken-link"))

	values := []string{"", "link", "real", "real/", ".", "..", "file.txt", "file.txt/", "missing", "missing/child", "file.txt/child", "broken-link", filepath.Join(cwd, "link", ".")}
	pc := newProbeClient(t, processEnvForTest(t, nil), cwd)
	for _, v := range values {
		wantV, wantErr := "", ""
		gotV, err := runtime.ResolveExistingDirectory(newGoCtx(cwd, nil), v)
		if err != nil {
			wantErr = err.Error()
		} else {
			wantV = gotV
		}
		pr := pc.callBatch([]map[string]any{req("resolve_existing_directory", map[string]any{"ctx": contextMap(cwd, nil), "value": v})})[0]
		if wantErr != "" {
			if pr.OK || pr.Error != wantErr {
				t.Fatalf("ResolveExistingDirectory(%q) err: go=%q blood(ok=%v, err=%q)", v, wantErr, pr.OK, pr.Error)
			}
		} else {
			if !pr.OK || mustResultStr(t, pr) != wantV {
				t.Fatalf("ResolveExistingDirectory(%q): blood=%v/%q want %q", v, pr.OK, pr.Result, wantV)
			}
		}
	}
}

func TestPathEnsureParentDirectoryParity(t *testing.T) {
	// success on separate dirs -> compare relative created tree
	baseGo := t.TempDir()
	baseBl := t.TempDir()
	pc := newProbeClient(t, processEnvForTest(t, nil), baseBl)
	for _, rel := range []string{"a/b/c/file.txt", "d/./e/../f/g.txt", "x/y/", "plain.txt"} {
		goPath := filepath.Join(baseGo, rel)
		blPath := filepath.Join(baseBl, rel)
		goErr := runtime.EnsureParentDirectory(goPath)
		pr := pc.callBatch([]map[string]any{req("ensure_parent_directory", map[string]any{"file_path": blPath})})[0]
		if goErr != nil {
			t.Fatalf("go EnsureParentDirectory(%q): %v", goPath, goErr)
		}
		if !pr.OK {
			t.Fatalf("blood ensure_parent_directory(%q): %s", blPath, pr.Error)
		}
	}
	// Verify directories exist on Blood side matching Go side structure
	for _, dir := range []string{"a/b/c", "d/f", "x"} {
		if fi, err := os.Stat(filepath.Join(baseBl, dir)); err != nil || !fi.IsDir() {
			t.Fatalf("blood parent dir %s missing: %v", dir, err)
		}
	}

	// error cases on shared blocking tree
	shared := t.TempDir()
	blocker := filepath.Join(shared, "blocker")
	mustWriteFile(t, blocker, "regular", 0o644)
	subBlocker := filepath.Join(blocker, "sub")
	errPaths := []string{
		filepath.Join(blocker, "a", "b", "f.txt"),
		filepath.Join(blocker, "f.txt"),
		subBlocker + "/f.txt",
	}
	for _, ep := range errPaths {
		goErr := runtime.EnsureParentDirectory(ep)
		goMsg := ""
		if goErr != nil {
			goMsg = goErr.Error()
		}
		pr := pc.callBatch([]map[string]any{req("ensure_parent_directory", map[string]any{"file_path": ep})})[0]
		if goMsg == "" {
			if !pr.OK {
				t.Fatalf("EnsureParentDirectory(%q) blood failed %q but go succeeded", ep, pr.Error)
			}
		} else {
			t.Logf("EnsureParentDirectory(%q) go err=%q blood ok=%v err=%q", ep, goMsg, pr.OK, pr.Error)
			if pr.OK || pr.Error != goMsg {
				t.Errorf("EnsureParentDirectory(%q) error text mismatch: go=%q blood=%q", ep, goMsg, pr.Error)
			}
		}
	}
}

func TestPathResolveMutationTargetParity(t *testing.T) {
	cwd := t.TempDir()
	realDir := filepath.Join(cwd, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(realDir, "file.txt"), "x", 0o644)
	mustSymlink(t, realDir, filepath.Join(cwd, "alias"))
	mustSymlink(t, "loop2", filepath.Join(cwd, "loop1"))
	mustSymlink(t, "loop1", filepath.Join(cwd, "loop2"))

	pc := newProbeClient(t, processEnvForTest(t, nil), cwd)
	values := []string{
		filepath.Join("alias", "file.txt"),
		filepath.Join("alias", "new.txt"),
		filepath.Join("missing", "deep", "new.txt"),
		"alias",
		"",
		".",
		"../",
		"loop1/new.txt",
		"loop1/sub/new.txt",
		"real/file.txt/child",
	}
	for _, v := range values {
		ctx := newGoCtx(cwd, nil)
		goM, err := runtime.ResolveMutationTarget(ctx, v)
		pr := pc.callBatch([]map[string]any{req("resolve_mutation_target", map[string]any{"ctx": contextMap(cwd, nil), "file_path": v})})[0]
		if err != nil {
			if pr.OK || pr.Error != err.Error() {
				t.Fatalf("ResolveMutationTarget(%q) error: go=%q blood(ok=%v,err=%q)", v, err.Error(), pr.OK, pr.Error)
			}
		} else {
			var gotM runtime.MutationTarget
			if err := json.Unmarshal(mustResultJSON(t, pr), &gotM); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotM, goM) {
				t.Fatalf("ResolveMutationTarget(%q): got=%+v want=%+v", v, gotM, goM)
			}
		}
	}

	// random lexical path stress in fixture (200 cases)
	r := seededRand(201)
	names := []string{"alias", "real", "missing", "..", ".", "file.txt", "link.txt", "deep", "sub", ""}
	vals := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		parts := make([]string, 0, 5)
		for j := 0; j < 1+r.Intn(4); j++ {
			parts = append(parts, names[r.Intn(len(names))])
		}
		v := strings.Join(parts, "/")
		if r.Intn(5) == 0 {
			v = "/" + v
		}
		vals = append(vals, v)
	}
	reqs := make([]map[string]any, len(vals))
	for i, v := range vals {
		reqs[i] = req("resolve_mutation_target", map[string]any{"ctx": contextMap(cwd, nil), "file_path": v})
	}
	resps := pc.callBatch(reqs)
	for i, v := range vals {
		goM, err := runtime.ResolveMutationTarget(newGoCtx(cwd, nil), v)
		pr := resps[i]
		if err != nil {
			if pr.OK || pr.Error != err.Error() {
				t.Fatalf("random case %d ResolveMutationTarget(%q) err: go=%q blood=%q", i, v, err.Error(), pr.Error)
			}
		} else {
			var gotM runtime.MutationTarget
			json.Unmarshal(mustResultJSON(t, pr), &gotM)
			if !reflect.DeepEqual(gotM, goM) {
				t.Fatalf("random case %d ResolveMutationTarget(%q): got=%+v want=%+v", i, v, gotM, goM)
			}
		}
	}
}
