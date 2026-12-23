//go:build parityblood

package statuslineparity

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/statusline"
	"github.com/groobybugs/cave-tools/go/internal/storage"
)

func f64Arg(v float64) any {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "Infinity"
	case math.IsInf(v, -1):
		return "-Infinity"
	default:
		return v
	}
}

func randomF64(rng *rand.Rand) float64 {
	switch rng.Intn(8) {
	case 0:
		return math.Float64frombits(rng.Uint64())
	case 1:
		return float64(rng.Intn(4000)-2000) / 100.0
	case 2:
		return float64(rng.Intn(1000)) * 1000.0
	case 3:
		return math.Copysign(rng.Float64()*1e21, rng.Float64()-0.5)
	case 4:
		return math.SmallestNonzeroFloat64 * float64(rng.Intn(1000)+1)
	case 5:
		return math.Copysign(rng.Float64()*9e18, rng.Float64()-0.5)
	case 6:
		return float64(rng.Intn(200)) - 100.5
	default:
		return rng.Float64()
	}
}

func TestJsToFixedParity(t *testing.T) {
	pe := newProbeEnv(t)
	type tc struct {
		x      float64
		digits int64
	}
	cases := []tc{
		{14.5, 0}, {2.5, 0}, {0.5, 0}, {1.25, 1}, {1.45, 1}, {1.005, 2},
		{-0.4, 0}, {0, 1}, {48.2, 0}, {87.9, 1}, {12.5, 1}, {12.5, 0},
		{0.15, 1}, {87.525, 1}, {100, 1}, {math.NaN(), 3}, {math.Inf(1), 2},
		{math.Inf(-1), 2}, {1e21, 0}, {-1.5e21, 3}, {math.Copysign(0, -1), 0},
		{math.SmallestNonzeroFloat64, 6}, {math.MaxFloat64, 0}, {-1, 4},
	}
	rng := rand.New(rand.NewSource(0x51a7e))
	for i := 0; i < 2500; i++ {
		cases = append(cases, tc{randomF64(rng), int64(rng.Intn(16)) - 3})
	}
	reqs := make([]map[string]any, 0, len(cases))
	for _, c := range cases {
		reqs = append(reqs, replyRequest("js_to_fixed", map[string]any{"x": f64Arg(c.x), "digits": c.digits}))
	}
	replies := runProbe(t, pe.env, reqs)
	for i, c := range cases {
		var got string
		decodeValue(t, replies[i].Result, &got)
		want := statusline.JsToFixed(c.x, int(c.digits))
		if got != want {
			t.Fatalf("js_to_fixed(%v, %d) = %q, want %q", c.x, c.digits, got, want)
		}
	}
}

func TestJsMathRoundParity(t *testing.T) {
	pe := newProbeEnv(t)
	values := []float64{2.5, 2.4, -2.5, -2.6, 0, math.NaN(), math.Inf(1), math.Inf(-1), -0.0, 0.5, -0.5}
	rng := rand.New(rand.NewSource(0x51a7f))
	for i := 0; i < 2500; i++ {
		v := randomF64(rng)
		if math.IsNaN(v) || math.IsInf(v, 0) {
			v = 0
		}
		// Go's float-to-int64 conversion outside the int64 range is
		// implementation-defined; Blood saturates. The range is documented as a
		// known difference and excluded here.
		if v > 9e18 {
			v = 9e18
		}
		if v < -9e18 {
			v = -9e18
		}
		values = append(values, v)
	}
	reqs := make([]map[string]any, 0, len(values))
	for _, v := range values {
		reqs = append(reqs, replyRequest("js_math_round", map[string]any{"x": f64Arg(v)}))
	}
	replies := runProbe(t, pe.env, reqs)
	for i, v := range values {
		var got int64
		decodeValue(t, replies[i].Result, &got)
		want := statusline.JsMathRound(v)
		if got != want {
			t.Fatalf("js_math_round(%v) = %d, want %d", v, got, want)
		}
	}
}

func randomSummary(rng *rand.Rand) statusline.Summary {
	return statusline.Summary{
		HasData:      rng.Intn(4) != 0,
		ReductionPct: randomF64(rng),
		TokensSaved: func() int64 {
			switch rng.Intn(6) {
			case 0:
				return int64(rng.Intn(1000))
			case 1:
				return 1000 + int64(rng.Intn(999000))
			case 2:
				return 1000000 + int64(rng.Intn(9000000))
			case 3:
				return math.MinInt64
			case 4:
				return math.MaxInt64
			default:
				return -int64(rng.Intn(1000))
			}
		}(),
		CacheHits: int64(rng.Intn(100000)),
	}
}

func TestFormatParity(t *testing.T) {
	pe := newProbeEnv(t)
	cases := []statusline.Summary{
		{},
		{HasData: true, ReductionPct: 38.4, TokensSaved: 1_100_000, CacheHits: 5},
		{HasData: true, ReductionPct: 48, TokensSaved: 1500},
		{HasData: true, ReductionPct: 12, TokensSaved: 999},
		{HasData: true, ReductionPct: 5, CacheHits: 18},
		{HasData: true, ReductionPct: 38, TokensSaved: 1_100_000},
		{HasData: true, ReductionPct: math.NaN(), TokensSaved: 1},
		{HasData: true, ReductionPct: math.Inf(1), TokensSaved: 1},
		{HasData: true, ReductionPct: -0.0, TokensSaved: 0, CacheHits: -3},
		{HasData: true, ReductionPct: 1e21, TokensSaved: math.MinInt64},
	}
	rng := rand.New(rand.NewSource(0x51a80))
	for i := 0; i < 800; i++ {
		cases = append(cases, randomSummary(rng))
	}
	for _, ascii := range []bool{false, true} {
		reqs := make([]map[string]any, 0, len(cases))
		for _, c := range cases {
			reqs = append(reqs, replyRequest("format", map[string]any{
				"summary": map[string]any{
					"has_data":      c.HasData,
					"reduction_pct": f64Arg(c.ReductionPct),
					"tokens_saved":  c.TokensSaved,
					"cache_hits":    c.CacheHits,
				},
				"ascii": ascii,
			}))
		}
		replies := runProbe(t, pe.env, reqs)
		if ascii {
			t.Setenv("CAVE_TOOLS_ASCII", "1")
		} else {
			t.Setenv("CAVE_TOOLS_ASCII", "")
		}
		for i, c := range cases {
			var got string
			decodeValue(t, replies[i].Result, &got)
			want := statusline.Format(c)
			if got != want {
				t.Fatalf("format(%+v, ascii=%v) = %q, want %q", c, ascii, got, want)
			}
		}
	}
}

func f64JSON(v float64) string {
	switch {
	case math.IsNaN(v):
		return `"NaN"`
	case math.IsInf(v, 1):
		return `"Infinity"`
	case math.IsInf(v, -1):
		return `"-Infinity"`
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

func randomBudget(rng *rand.Rand) storage.BudgetConfig {
	return storage.BudgetConfig{
		MaxLines:  randomF64(rng),
		HeadLines: randomF64(rng),
		TailLines: randomF64(rng),
		MaxChars:  nil,
	}
}

func TestBudgetEntriesParity(t *testing.T) {
	pe := newProbeEnv(t)
	known := []string{"bash", "read", "grep", "web", "find", "ls", "custom", "", "工具", "a/b", "😀\ufeff\r\n", "é"}
	maps := []map[string]storage.BudgetConfig{
		{},
		{"read": {MaxLines: 2000, HeadLines: 800, TailLines: 800}},
		{"ls": {}, "bash": {}, "aaa": {}},
	}
	rng := rand.New(rand.NewSource(0x51a81))
	for i := 0; i < 300; i++ {
		m := map[string]storage.BudgetConfig{}
		for j := 0; j < rng.Intn(10); j++ {
			m[known[rng.Intn(len(known))]] = randomBudget(rng)
		}
		maps = append(maps, m)
	}
	reqs := make([]map[string]any, 0, len(maps))
	for _, m := range maps {
		// Build the JSON object by hand in a shuffled key order: json.Marshal
		// would sort a Go map's keys and hide insertion-order mistakes.
		type kv struct {
			name string
			cfg  storage.BudgetConfig
		}
		pairs := make([]kv, 0, len(m))
		for name, cfg := range m {
			pairs = append(pairs, kv{name, cfg})
		}
		rng.Shuffle(len(pairs), func(i, j int) { pairs[i], pairs[j] = pairs[j], pairs[i] })
		var obj strings.Builder
		obj.WriteString("{")
		for i, p := range pairs {
			if i > 0 {
				obj.WriteString(",")
			}
			nameJSON, _ := json.Marshal(p.name)
			fmt.Fprintf(&obj, "%s:{\"maxLines\":%s,\"headLines\":%s,\"tailLines\":%s}", nameJSON,
				f64JSON(p.cfg.MaxLines), f64JSON(p.cfg.HeadLines), f64JSON(p.cfg.TailLines))
		}
		obj.WriteString("}")
		reqs = append(reqs, replyRequest("budget_entries", map[string]any{"budgets": json.RawMessage(obj.String())}))
	}
	replies := runProbe(t, pe.env, reqs)
	for i, m := range maps {
		var got string
		decodeValue(t, replies[i].Result, &got)
		want := budgetEntriesText(statusline.BudgetEntries(m))
		if got != want {
			t.Fatalf("budget_entries(%v) = %q, want %q", m, got, want)
		}
	}
}

func TestSuffixPathParity(t *testing.T) {
	pe := newProbeEnv(t)
	homes := []string{"", "/h", "/h/", "rel", "a/../b", "/", ".", "..", "/h//x/", "héllo"}
	claudes := []string{"", "cfg", "/cfg//x/../y", ".", "/", "rel/../d", "工具"}
	reqs := make([]map[string]any, 0, len(homes)*len(claudes))
	type tc struct{ home, claude string }
	cases := make([]tc, 0, len(homes)*len(claudes))
	for _, h := range homes {
		for _, c := range claudes {
			cases = append(cases, tc{h, c})
			reqs = append(reqs, replyRequest("suffix_path", map[string]any{"home": h, "claudeDir": c}))
		}
	}
	replies := runProbe(t, pe.env, reqs)
	for i, c := range cases {
		var got string
		decodeValue(t, replies[i].Result, &got)
		t.Setenv("HOME", c.home)
		t.Setenv("CLAUDE_CONFIG_DIR", c.claude)
		want := statusline.SuffixPath()
		if got != want {
			t.Fatalf("suffix_path(home=%q, claude=%q) = %q, want %q", c.home, c.claude, got, want)
		}
	}
}

func TestEmitDisabledParity(t *testing.T) {
	pe := newProbeEnv(t)
	values := []string{"", "0", "1", "false", "00"}
	for _, v := range values {
		var got bool
		decodeValue(t, runProbeOne(t, pe.env, "emit_disabled", map[string]any{"savingsDisabled": v == "0"}), &got)
		t.Setenv("CAVE_TOOLS_STATUSLINE_SAVINGS", v)
		want := statusline.EmitDisabled()
		if got != want {
			t.Fatalf("emit_disabled(%q) = %v, want %v", v, got, want)
		}
	}
}
