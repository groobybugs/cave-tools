//go:build parityblood

package cavestorage

import (
	"encoding/json"
	"math"
	"math/rand"
	"path/filepath"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/jsre"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

type budgetWire struct {
	MaxLines  any `json:"maxLines"`
	HeadLines any `json:"headLines"`
	TailLines any `json:"tailLines"`
	MaxChars  any `json:"maxChars,omitempty"`
}

func budgetArgFromFloat(v float64, include *bool) any {
	if math.IsNaN(v) {
		return "NaN"
	}
	if math.IsInf(v, 1) {
		return "Inf"
	}
	if math.IsInf(v, -1) {
		return "-Inf"
	}
	return v
}

func budgetJSONArgs(b storage.BudgetConfig) map[string]any {
	m := map[string]any{
		"maxLines":  budgetArgFromFloat(b.MaxLines, nil),
		"headLines": budgetArgFromFloat(b.HeadLines, nil),
		"tailLines": budgetArgFromFloat(b.TailLines, nil),
	}
	if b.MaxChars != nil {
		m["maxChars"] = budgetArgFromFloat(*b.MaxChars, nil)
	}
	return m
}

func TestBudgetConfigMarshalJSONParity(t *testing.T) {
	maxChars := -5.5
	infPos := math.Inf(1)
	cases := []struct {
		name string
		cfg  storage.BudgetConfig
	}{
		{"fractions", storage.BudgetConfig{MaxLines: 12.7, HeadLines: 2.5, TailLines: 1.25, MaxChars: &maxChars}},
		{"nonfinite lines", storage.BudgetConfig{MaxLines: math.Inf(1), HeadLines: math.NaN(), TailLines: math.Inf(-1)}},
		{"nonfinite maxChars", storage.BudgetConfig{MaxLines: 10, HeadLines: 5, TailLines: 5, MaxChars: &infPos}},
		{"zero negative zero", storage.BudgetConfig{MaxLines: 0, HeadLines: math.Copysign(0, -1), TailLines: -0.0, MaxChars: &[]float64{math.Copysign(0, -1)}[0]}},
		{"small fixed boundary", storage.BudgetConfig{MaxLines: 1e-6, HeadLines: 1.5e-6, TailLines: 1e-7, MaxChars: &[]float64{1e20}[0]}},
		{"one e21", storage.BudgetConfig{MaxLines: 1e21, HeadLines: 1e20, TailLines: 1e-5, MaxChars: nil}},
	}
	for _, tc := range cases {
		raw, err := json.Marshal(tc.cfg)
		if err != nil {
			t.Fatalf("%s: Go json.Marshal: %v", tc.name, err)
		}
		var got string
		mustProbe(t, sharedPureProbe(t), "budget_config_json", budgetJSONArgs(tc.cfg), &got)
		if got != string(raw) {
			t.Errorf("%s: budget_config_json mismatch\nGo:    %s\nBlood: %s", tc.name, string(raw), got)
		}
		var gotMethod string
		mustProbe(t, sharedPureProbe(t), "budget_marshal_method", budgetJSONArgs(tc.cfg), &gotMethod)
		if gotMethod != string(raw) {
			t.Errorf("%s: BudgetConfig.marshal_json mismatch\nGo:    %s\nBlood: %s", tc.name, string(raw), gotMethod)
		}
	}

	rng := rand.New(rand.NewSource(0xC0FFEE12345))
	const trials = 3000
	for i := 0; i < trials; i++ {
		randF := func() float64 {
			switch rng.Intn(8) {
			case 0:
				return 0
			case 1:
				return math.Copysign(0, -1)
			case 2:
				return math.NaN()
			case 3:
				return math.Inf(1)
			case 4:
				return math.Inf(-1)
			case 5:
				return float64(rng.Intn(20001)-10000) / 4.0
			default:
				return math.Float64frombits(rng.Uint64())
			}
		}
		cfg := storage.BudgetConfig{MaxLines: randF(), HeadLines: randF(), TailLines: randF()}
		if rng.Intn(3) != 0 {
			mc := randF()
			cfg.MaxChars = &mc
		}
		want, err := json.Marshal(cfg)
		if err != nil {
			t.Fatalf("random %d: Go json.Marshal error: %v", i, err)
		}
		var got string
		if err := sharedPureProbe(t).call("budget_config_json", budgetJSONArgs(cfg), &got); err != nil {
			t.Fatalf("random %d: probe error: %v", i, err)
		}
		if got != string(want) {
			t.Fatalf("random %d budget mismatch (cfg=%+v)\nGo:    %s\nBlood: %s", i, cfg, string(want), got)
		}
	}
	t.Logf("BudgetConfig JSON parity passed %d fixed + %d seeded random cases", len(cases), trials)
}

var pureProbe *probeClient

func sharedPureProbe(t *testing.T) *probeClient {
	t.Helper()
	if pureProbe == nil {
		pureProbe = startProbe(t)
		t.Cleanup(func() { pureProbe = nil })
	}
	return pureProbe
}

func TestGoJSONFloatParity(t *testing.T) {
	pc := startProbe(t)
	rng := rand.New(rand.NewSource(987654321))
	const trials = 20000
	for i := 0; i < trials; i++ {
		var f float64
		switch i % 10 {
		case 0:
			f = float64(rng.Intn(2000)-1000) * 1e-7
		case 1:
			f = math.Pow10(rng.Intn(700) - 350)
		default:
			f = math.Float64frombits(rng.Uint64())
		}
		var want string
		if math.IsNaN(f) || math.IsInf(f, 0) {
			want = "null"
		} else {
			raw, err := json.Marshal(f)
			if err != nil {
				t.Fatalf("marshal f: %v", err)
			}
			want = string(raw)
		}
		var got string
		mustProbe(t, pc, "go_json_float", map[string]any{"v": budgetArgFromFloat(f, nil)}, &got)
		if got != want {
			t.Fatalf("go_json_float mismatch at trial %d (float=%g bits=%x): Go=%s Blood=%s", i, f, math.Float64bits(f), want, got)
		}
	}
	t.Logf("go_json_float parity passed %d seeded random floats", trials)
}

type derivedPaths struct {
	DataDir      string `json:"dataDir"`
	DB           string `json:"db"`
	Sessions     string `json:"sessions"`
	Lifetime     string `json:"lifetime"`
	Archives     string `json:"archives"`
	Jobs         string `json:"jobs"`
	ReadRegistry string `json:"readRegistry"`
}

func goDerivedPaths() derivedPaths {
	return derivedPaths{
		DataDir:      storage.CaveToolsDataDir(),
		DB:           storage.DBPath(),
		Sessions:     storage.SessionsDir(),
		Lifetime:     storage.LifetimeFile(),
		Archives:     storage.ArchiveDir(),
		Jobs:         storage.JobsDir(),
		ReadRegistry: storage.ReadRegistryFile(),
	}
}

func TestDataDirResolutionAndDerivedPathsParity(t *testing.T) {
	home := filepath.Join(string(filepath.Separator), "home", "caveman")
	cases := []struct {
		override, home, claude string
	}{
		{override: "", home: home},
		{override: "/var/tmp/cave-data", home: home},
		{override: "  /var/tmp/cave-data  ", home: home},
		{override: "   ", home: home},
		{override: "\ufeff\u00a0/var/tmp/cave-data\u00a0\ufeff", home: home},
		{override: "\u0085/var/tmp/cave-data", home: home},
		{override: "data", home: home},
		{override: "\u2000\u200b\u3000dir\u2028", home: home, claude: "  /cfg/claude  "},
		{override: "rel/a//b/../c", home: "/", claude: ""},
		{override: "", home: "", claude: "/claude/dir/"},
		{override: "", home: "/h/", claude: "/claude/"},
	}
	for i, tc := range cases {
		st := &testState{home: tc.home, data: tc.override, claude: tc.claude}
		t.Setenv("HOME", tc.home)
		t.Setenv("CAVE_TOOLS_DATA_DIR", tc.override)
		t.Setenv("CLAUDE_CONFIG_DIR", tc.claude)
		want := goDerivedPaths()
		_ = st
		var got derivedPaths
		mustProbe(t, sharedPureProbe(t), "derived_paths", map[string]any{
			"home": tc.home, "dataDir": tc.override, "claudeDir": tc.claude,
		}, &got)
		if got != want {
			t.Fatalf("case %d derived paths mismatch\nGo:    %+v\nBlood: %+v", i, want, got)
		}
	}
	t.Logf("derived path parity passed %d fixed edge cases", len(cases))
}

func TestPathsTrimJoinSeededRandomParity(t *testing.T) {
	pc := startProbe(t)
	rng := rand.New(rand.NewSource(42424242))
	pieces := []string{
		"", " ", "\t", "\n", "\v", "\f", "\r", "\u00a0", "\u1680", "\u2000", "\u2001", "\u2002",
		"\u2003", "\u2004", "\u2005", "\u2006", "\u2007", "\u2008", "\u2009", "\u200a", "\u2028",
		"\u2029", "\u202f", "\u205f", "\u3000", "\ufeff", "\u0085", "\u200b", "a", "Z", "/", ".", "..",
		"//", "dir", "世界", "尾", "é", "🚀", "cave-tools", "\\", "~",
	}
	randStr := func(maxParts int) string {
		n := rng.Intn(maxParts + 1)
		s := ""
		for i := 0; i < n; i++ {
			s += pieces[rng.Intn(len(pieces))]
		}
		return s
	}
	const trials = 2500
	for i := 0; i < trials; i++ {
		home := randStr(4)
		override := randStr(4)
		claude := randStr(4)
		t.Setenv("HOME", home)
		t.Setenv("CAVE_TOOLS_DATA_DIR", override)
		t.Setenv("CLAUDE_CONFIG_DIR", claude)
		want := goDerivedPaths()
		var got derivedPaths
		mustProbe(t, pc, "derived_paths", map[string]any{
			"home": home, "dataDir": override, "claudeDir": claude,
		}, &got)
		if got != want {
			t.Fatalf("random paths %d mismatch\nhome=%q override=%q claude=%q\nGo:    %+v\nBlood: %+v", i, home, override, claude, want, got)
		}

		js := randStr(8)
		var gotTrim string
		mustProbe(t, pc, "js_trim", map[string]any{"s": js}, &gotTrim)
		if wantTrim := jsre.Trim(js); gotTrim != wantTrim {
			t.Fatalf("js_trim %d mismatch input=%q: want %q got %q", i, js, wantTrim, gotTrim)
		}

		a, b := randStr(5), randStr(5)
		var gotJoin string
		mustProbe(t, pc, "filepath_join", map[string]any{"a": a, "b": b}, &gotJoin)
		if wantJoin := filepath.Join(a, b); gotJoin != wantJoin {
			t.Fatalf("filepath_join %d mismatch a=%q b=%q: Go=%q Blood=%q", i, a, b, wantJoin, gotJoin)
		}
	}
	t.Logf("seeded random path/trim/join parity passed %d cases each", trials)
}
