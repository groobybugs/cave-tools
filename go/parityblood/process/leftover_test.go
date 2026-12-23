//go:build parityblood

package processparity

import (
	"encoding/json"
	"errors"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func TestLookPathParity(t *testing.T) {
	dir := t.TempDir()
	writeMode := func(name string, mode os.FileMode, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	writeMode("exec0755", 0o755, "#!/bin/sh\n")
	writeMode("plain0644", 0o644, "x")
	writeMode("owner0100", 0o100, "x")
	writeMode("group0010", 0o010, "x")
	writeMode("other0001", 0o001, "x")
	writeMode("any0111", 0o111, "x")
	writeMode("none0000", 0o000, "x")
	if err := os.MkdirAll(filepath.Join(dir, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "exec0755"), filepath.Join(dir, "symlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing-target"), filepath.Join(dir, "dangling")); err != nil {
		t.Fatal(err)
	}

	abs := func(name string) string { return filepath.Join(dir, name) }
	cases := []struct {
		name     string
		pathEnv  string
		godebug  string
		lookName string
	}{
		{"path exec", dir, "", "exec0755"},
		{"path plain", dir, "", "plain0644"},
		{"path owner x", dir, "", "owner0100"},
		{"path group x self-owned", dir, "", "group0010"},
		{"path other x self-owned", dir, "", "other0001"},
		{"path any x self-owned", dir, "", "any0111"},
		{"path no x", dir, "", "none0000"},
		{"path dir", dir, "", "adir"},
		{"path symlink", dir, "", "symlink"},
		{"path dangling", dir, "", "dangling"},
		{"path missing", dir, "", "missing"},
		{"path empty name", dir, "", ""},
		{"abs exec", "", "", abs("exec0755")},
		{"abs group x", "", "", abs("group0010")},
		{"abs dir", "", "", abs("adir")},
		{"empty PATH", "", "", "exec0755"},
		{"missing PATH", filepath.Join(dir, "nope"), "", "exec0755"},
		{"falls through PATH", filepath.Join(dir, "nope") + ":" + dir, "", "symlink"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.pathEnv)
			t.Setenv("GODEBUG", tc.godebug)
			want := ""
			got, err := exec.LookPath(tc.lookName)
			if err == nil {
				want = got
			}
			pc := newProbeClient(t, processEnvForTest(t, map[string]string{
				"PATH": tc.pathEnv, "GODEBUG": tc.godebug,
			}), "")
			pr := pc.callBatch([]map[string]any{req("look_path", map[string]any{"name": tc.lookName})})[0]
			var blood *string
			if err := json.Unmarshal(mustResultJSON(t, pr), &blood); err != nil {
				t.Fatalf("decode look_path result: %v raw=%s", err, pr.Result)
			}
			bloodPath := ""
			if blood != nil {
				bloodPath = *blood
			}
			if bloodPath != want {
				t.Fatalf("look_path(%q) PATH=%q: blood=%q go=%q (go err=%v)", tc.lookName, tc.pathEnv, bloodPath, want, err)
			}
		})
	}

	t.Run("relative PATH ErrDot", func(t *testing.T) {
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(wd, dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", rel)
		t.Setenv("GODEBUG", "")
		_, goErr := exec.LookPath("exec0755")
		if !errors.Is(goErr, exec.ErrDot) {
			t.Fatalf("Go LookPath error = %v, want ErrDot", goErr)
		}
		pc := newProbeClient(t, processEnvForTest(t, map[string]string{"PATH": rel, "GODEBUG": ""}), "")
		pr := pc.callBatch([]map[string]any{req("look_path", map[string]any{"name": "exec0755"})})[0]
		var blood *string
		if err := json.Unmarshal(mustResultJSON(t, pr), &blood); err != nil {
			t.Fatalf("decode look_path result: %v", err)
		}
		if blood != nil {
			t.Fatalf("look_path relative ErrDot = %q, want null", *blood)
		}
	})
}

func TestLocaleCompareAndSortParity(t *testing.T) {
	tags := []string{
		"und", "en-US", "es-ES", "sv-SE", "tr-TR", "de-u-co-phonebk",
		"en-US-u-va-posix", "zh", "zh-Hant", "ja", "ko", "pt-BR",
		"fr-FR", "ru-RU", "pl-PL", "vi-VN", "ar", "he", "th",
	}
	pieces := []string{
		"", "a", "A", "b", "z", "0", "9", "10", "2", " ", "_", "-", ".", "!",
		"a\u00AD", "a\u0301", "a\u0323", "é", "e", "E", "ä", "å", "ö", "ü",
		"Ä", "Å", "Ö", "Ü", "ß", "ss", "ı", "i", "İ", "I", "č", "c",
		"中", "文", "中村", "😀", "😁", "ｆ", "full", "Straße", "strasse",
		"a.ts", "B.ts", "b.ts", "é.ts", "emoji😀.ts",
	}
	rng := rand.New(rand.NewSource(0x1ac0de))
	randStr := func() string {
		n := rng.Intn(4)
		if n == 0 {
			return pieces[rng.Intn(len(pieces))]
		}
		out := ""
		for i := 0; i < n; i++ {
			out += pieces[rng.Intn(len(pieces))]
		}
		return out
	}

	var reqs []map[string]any
	type pairCase struct {
		tag, a, b string
	}
	var pairs []pairCase
	for _, tag := range tags {
		for i := 0; i < 120; i++ {
			a, b := randStr(), randStr()
			pairs = append(pairs, pairCase{tag, a, b})
			reqs = append(reqs, req("locale_compare_in", map[string]any{"tag": tag, "a": a, "b": b}))
		}
	}
	pc := newProbeClient(t, processEnvForTest(t, nil), "")
	resps := pc.callBatch(reqs)
	for i, pair := range pairs {
		want := runtime.LocaleCompareIn(pair.tag, pair.a, pair.b)
		wantSign := signOf(want)
		var got int64
		if err := json.Unmarshal(mustResultJSON(t, resps[i]), &got); err != nil {
			t.Fatalf("decode compare result: %v", err)
		}
		if signOf(int(got)) != wantSign {
			t.Fatalf("LocaleCompareIn(%q, %q, %q): blood=%d go=%d", pair.tag, pair.a, pair.b, got, want)
		}
	}

	var sortReqs []map[string]any
	type sortCase struct {
		tag   string
		items []string
	}
	var sorts []sortCase
	for _, tag := range tags {
		for i := 0; i < 12; i++ {
			items := make([]string, 16)
			for j := range items {
				items[j] = randStr()
			}
			sorts = append(sorts, sortCase{tag, items})
			sortReqs = append(sortReqs, req("locale_sort_in", map[string]any{"tag": tag, "items": items}))
		}
	}
	sortResps := pc.callBatch(sortReqs)
	for i, sc := range sorts {
		want := slices.Clone(sc.items)
		sort.SliceStable(want, func(x, y int) bool {
			return runtime.LocaleCompareIn(sc.tag, want[x], want[y]) < 0
		})
		var got []string
		if err := json.Unmarshal(mustResultJSON(t, sortResps[i]), &got); err != nil {
			t.Fatalf("decode sort result: %v", err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("locale sort tag=%q\n got=%q\nwant=%q", sc.tag, got, want)
		}
	}
}

func signOf(v int) int {
	if v < 0 {
		return -1
	}
	if v > 0 {
		return 1
	}
	return 0
}

func TestLocaleEnvResolutionParity(t *testing.T) {
	fixtureBytes, err := os.ReadFile(filepath.Join("..", "..", "..", "go", "internal", "runtime", "testdata", "locale_env.json"))
	if err != nil {
		t.Fatalf("read locale fixture: %v", err)
	}
	var fixture struct {
		Probe     []string
		Scenarios []struct {
			Name     string
			Env      map[string]string
			Resolved string
			Order    []int
		}
	}
	if err := json.Unmarshal(fixtureBytes, &fixture); err != nil {
		t.Fatalf("parse locale fixture: %v", err)
	}
	base := envMapFromSlice(defaultProcEnv)
	for key := range map[string]bool{"LC_ALL": true, "LC_MESSAGES": true, "LC_COLLATE": true, "LANG": true} {
		delete(base, key)
	}
	for _, sc := range fixture.Scenarios {
		t.Run(sc.Name, func(t *testing.T) {
			env := make(map[string]string, len(base)+len(sc.Env)+4)
			for k, v := range base {
				env[k] = v
			}
			for k, v := range sc.Env {
				env[k] = v
			}
			pc := newProbeClient(t, env, "")
			resps := pc.callBatch([]map[string]any{
				req("locale_tag", nil),
				req("locale_sort_env", map[string]any{"items": fixture.Probe}),
			})
			if got := mustResultStr(t, resps[0]); got != sc.Resolved {
				t.Fatalf("locale_tag env=%v: blood=%q want=%q", sc.Env, got, sc.Resolved)
			}
			var gotOrder []string
			if err := json.Unmarshal(mustResultJSON(t, resps[1]), &gotOrder); err != nil {
				t.Fatalf("decode sorted probe: %v", err)
			}
			want := make([]string, len(sc.Order))
			for i, idx := range sc.Order {
				want[i] = fixture.Probe[idx]
			}
			if !slices.Equal(gotOrder, want) {
				t.Fatalf("locale sort env=%v: blood=%q want=%q", sc.Env, gotOrder, want)
			}
		})
	}
}

func TestEnsureBinsCacheParity(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	rg := writeScriptFile(t, dir, "rg", "#!/bin/sh\nexit 0\n")
	fd := writeScriptFile(t, dir, "fd", "#!/bin/sh\nexit 0\n")
	env := map[string]string{"PATH": dir, "HOME": home}
	pc := newProbeClient(t, processEnvForTest(t, nil), home)

	runtime.ResetBinsCache()
	goFirst := runtime.EnsureBins(newGoCtx(home, env), runtime.EnsureBinsOptions{})
	blFirstPr := pc.callBatch([]map[string]any{req("ensure_bins", map[string]any{
		"ctx": map[string]any{
			"session_id": "parity", "cwd": home, "env": env, "client_id": "parity",
			"has_call": true, "cancel_after_ms": -1, "disable_bin_download": true,
		},
	})})[0]
	var blFirst runtime.BinResolution
	if err := json.Unmarshal(mustResultJSON(t, blFirstPr), &blFirst); err != nil {
		t.Fatalf("decode ensure_bins: %v", err)
	}
	if blFirst != goFirst || goFirst.Rg != rg || goFirst.Fd != fd {
		t.Fatalf("first EnsureBins: blood=%+v go=%+v want=%s/%s", blFirst, goFirst, rg, fd)
	}

	if err := os.Remove(rg); err != nil {
		t.Fatal(err)
	}
	goCached := runtime.EnsureBins(newGoCtx(home, env), runtime.EnsureBinsOptions{})
	blCachedPr := pc.callBatch([]map[string]any{req("ensure_bins", map[string]any{
		"ctx": map[string]any{
			"session_id": "parity", "cwd": home, "env": env, "client_id": "parity",
			"has_call": true, "cancel_after_ms": -1, "disable_bin_download": true,
		},
	})})[0]
	var blCached runtime.BinResolution
	if err := json.Unmarshal(mustResultJSON(t, blCachedPr), &blCached); err != nil {
		t.Fatalf("decode cached ensure_bins: %v", err)
	}
	if blCached != goCached || goCached.Rg != rg {
		t.Fatalf("cached EnsureBins after deleting rg: blood=%+v go=%+v want rg=%s", blCached, goCached, rg)
	}

	// Reset clears the cache; with a cached bin under HOME both sides resolve it
	// without attempting a download.
	binDir := filepath.Dir(runtime.CachedBinPath(newGoCtx(home, env), runtime.BinRg))
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeScriptFile(t, binDir, "rg", "#!/bin/sh\nexit 0\n")
	writeScriptFile(t, binDir, "fd", "#!/bin/sh\nexit 0\n")
	runtime.ResetBinsCache()
	blResetPr := pc.callBatch([]map[string]any{req("reset_bins_cache", nil)})[0]
	mustResultJSON(t, blResetPr)
	goAfterReset := runtime.EnsureBins(newGoCtx(home, env), runtime.EnsureBinsOptions{})
	blAfterResetPr := pc.callBatch([]map[string]any{req("ensure_bins", map[string]any{
		"ctx": map[string]any{
			"session_id": "parity", "cwd": home, "env": env, "client_id": "parity",
			"has_call": true, "cancel_after_ms": -1, "disable_bin_download": true,
		},
	})})[0]
	var blAfterReset runtime.BinResolution
	if err := json.Unmarshal(mustResultJSON(t, blAfterResetPr), &blAfterReset); err != nil {
		t.Fatalf("decode reset ensure_bins: %v", err)
	}
	if blAfterReset != goAfterReset || goAfterReset.Rg != runtime.CachedBinPath(newGoCtx(home, env), runtime.BinRg) {
		t.Fatalf("EnsureBins after reset: blood=%+v go=%+v", blAfterReset, goAfterReset)
	}
}
