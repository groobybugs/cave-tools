//go:build parityblood

package codecsparity

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"golang.org/x/text/collate"
)

func compareLocalePairs(t *testing.T, pairs [][3]string) {
	t.Helper()
	requests := make([]probeRequest, len(pairs))
	for i, pair := range pairs {
		requests[i] = probeRequest{
			Fn: "locale_compare_in",
			Args: map[string]any{
				"tag": pair[0],
				"a":   pair[1],
				"b":   pair[2],
			},
		}
	}
	responses := runProbe(t, nil, requests)
	for i, pair := range pairs {
		want := int64(runtime.LocaleCompareIn(pair[0], pair[1], pair[2]))
		got := probeInt(t, responses[i])
		if got != want {
			t.Fatalf("LocaleCompareIn(%q, %q, %q) = %d (blood), want %d (go)", pair[0], pair[1], pair[2], got, want)
		}
	}
}

func TestLocaleCompareInCorpus(t *testing.T) {
	corpus := loadCorpusFixture(t, "collate_corpus.json")
	realistic := loadCorpusFixture(t, "realistic_corpus.json")
	pairs := [][3]string{}
	// Every sampled pairwise sign shipped with the Node corpus.
	for _, locale := range corpus.Locales {
		tag := ""
		if locale.Locale != "default" {
			tag = locale.Locale
		}
		if tag == "" {
			continue
		}
		for _, entry := range corpus.Pairs[locale.EnvValue] {
			pairs = append(pairs, [3]string{tag, corpus.Names[entry[0]], corpus.Names[entry[1]]})
		}
	}
	// All adjacent names of the realistic filename corpus in each fixture locale.
	for _, locale := range realistic.Locales {
		for i := 0; i+1 < len(realistic.Names); i++ {
			pairs = append(pairs, [3]string{resolveFixtureTag(t, locale.EnvValue), realistic.Names[i], realistic.Names[i+1]})
		}
	}
	// Explicit tags that exercise tailorings, scripts, fallbacks and options.
	for _, tag := range []string{"und", "en", "en-US", "es-ES", "sv-SE", "tr-TR", "de-DE", "ja-JP", "ko-KR", "zh-CN", "zh-TW", "de-u-co-phonebk", "en-US-u-va-posix", "fi-u-co-standard", "sv-u-co-standard", "ln-u-co-phonetic", "zh-u-co-stroke", "zh-Hant-u-co-pinyin", "sr-Latn-RS", "pt-BR", "bogus-XX", "invalid", "en-US-x-lvariant-euro"} {
		for i := 0; i+7 < len(realistic.Names); i += 11 {
			pairs = append(pairs, [3]string{tag, realistic.Names[i], realistic.Names[i+5]})
		}
	}
	// Every collation table x/text supports, with a few pairs each.
	for _, tag := range collate.Supported() {
		tagStr := tag.String()
		for i := 0; i+17 < len(realistic.Names); i += 37 {
			pairs = append(pairs, [3]string{tagStr, realistic.Names[i], realistic.Names[i+3]})
		}
	}
	// Pairs that distinguish tailored tables from the root table.
	for _, pair := range [][3]string{
		{"de-u-co-phonebk", "ä", "ae"},
		{"sv-SE", "ä", "z"},
		{"tr-TR", "ı", "i"},
		{"zh", "中村", "中文"},
		{"zh-Hant", "中村", "中文"},
		{"en-US-u-va-posix", "A.txt", "a.txt"},
		{"cs", "ch", "ci"},
	} {
		pairs = append(pairs, pair)
	}
	compareLocalePairs(t, pairs)
}

func TestLocaleCompareInRandom(t *testing.T) {
	corpus := loadCorpusFixture(t, "collate_corpus.json")
	chars := map[rune]bool{}
	for _, name := range corpus.Names {
		for _, r := range name {
			chars[r] = true
		}
	}
	alphabet := make([]rune, 0, len(chars))
	for r := range chars {
		alphabet = append(alphabet, r)
	}
	if len(alphabet) < 100 {
		t.Fatalf("corpus alphabet too small: %d", len(alphabet))
	}
	rng := rand.New(rand.NewSource(0xC0DEC5))
	tags := []string{"und", "en", "en-US", "es-ES", "sv-SE", "tr-TR", "de-DE", "ja-JP", "ko-KR", "zh-CN", "zh-TW", "de-u-co-phonebk", "en-US-u-va-posix", "pt-BR", "bogus-XX", "en-US-x-lvariant-euro", "fi-u-co-standard", "sv-u-co-standard", "sr-Latn-RS", "ar", "th", "bs-Cyrl"}
	randomString := func() string {
		length := rng.Intn(12)
		runes := make([]rune, length)
		for i := range runes {
			runes[i] = alphabet[rng.Intn(len(alphabet))]
		}
		return string(runes)
	}
	pairs := make([][3]string, 0, 2600)
	for i := 0; i < 2600; i++ {
		tag := tags[rng.Intn(len(tags))]
		var a, b string
		if rng.Intn(1) == 0 {
			a = randomString()
			b = randomString()
		}
		// Mix in corpus filenames and deliberate near-identical / combining pairs.
		if i%3 == 0 {
			a = corpus.Names[rng.Intn(len(corpus.Names))]
			b = corpus.Names[rng.Intn(len(corpus.Names))]
		} else if i%3 == 1 {
			a = randomString()
			b = a + randomString()
		}
		pairs = append(pairs, [3]string{tag, a, b})
	}
	// Known tricky combining/emoji/CJK/case/digit pairs across tags.
	extra := [][2]string{
		{"A.txt", "a.txt"}, {"éclair", "eclair"}, {"e", "é"}, {"a\u00ad", "a"},
		{"a\u0301\u0323", "a\u0323\u0301"}, {"中村", "中文"}, {" Straße", "strasse"},
		{"ı", "i"}, {"İ", "I"}, {"10", "2"}, {"a-b", "a_b"}, {"😀", "😁"},
		{"ｆｕｌｌ", "full"}, {"Ţ\u0303", "\u0162\u0303"}, {"c\u030c", "ch"},
		{"a\u0301", "á"}, {"e\u0301", "é"}, {"i\u0307", "İ"}, {"", "a"},
	}
	for _, tag := range tags {
		for _, pair := range extra {
			pairs = append(pairs, [3]string{tag, pair[0], pair[1]})
		}
	}
	compareLocalePairs(t, pairs)
}

func resolveFixtureTag(t *testing.T, envValue string) string {
	t.Helper()
	fixture := loadLocaleEnvFixture(t)
	for _, scenario := range fixture.Scenarios {
		if scenario.Env["LANG"] == envValue && len(scenario.Env) == 1 {
			return scenario.Resolved
		}
	}
	t.Fatalf("no fixture scenario for LANG=%s", envValue)
	return ""
}

func TestLocaleTagScenarios(t *testing.T) {
	fixture := loadLocaleEnvFixture(t)
	scenarios := append([]localeScenario{}, fixture.Scenarios...)
	scenarios = append(scenarios,
		localeScenario{Name: "LC_ALL beats LANG", Env: map[string]string{"LC_ALL": "sv_SE.UTF-8", "LANG": "tr_TR.UTF-8"}},
		localeScenario{Name: "LC_MESSAGES beats LANG", Env: map[string]string{"LC_MESSAGES": "es_ES.UTF-8", "LANG": "sv_SE.UTF-8"}},
		localeScenario{Name: "empty LC_ALL wins", Env: map[string]string{"LC_ALL": "", "LC_MESSAGES": "sv_SE.UTF-8", "LANG": "tr_TR.UTF-8"}},
		localeScenario{Name: "LC_COLLATE ignored", Env: map[string]string{"LC_COLLATE": "tr_TR.UTF-8", "LANG": "en_US.UTF-8"}},
		localeScenario{Name: "POSIX with codeset", Env: map[string]string{"LANG": "POSIX.UTF-8"}},
	)
	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			probeRequests := []probeRequest{
				{Fn: "locale_tag", Args: map[string]any{}},
				{Fn: "locale_compare", Args: map[string]any{"a": "éclair", "b": "eclair"}},
				{Fn: "sort_strings_locale", Args: map[string]any{"items": fixture.Probe}},
				{Fn: "sort_stable_by_locale", Args: map[string]any{"names": fixture.Probe}},
			}
			responses := runProbe(t, envSlice(scenario.Env), probeRequests)
			helperRequests := []map[string]any{
				{"fn": "locale_tag"},
				{"fn": "locale_compare", "a": "éclair", "b": "eclair"},
				{"fn": "sort_strings_locale", "items": fixture.Probe},
				{"fn": "sort_stable_by_locale", "names": fixture.Probe},
			}
			helpers := runLocaleHelper(t, scenario.Env, helperRequests)
			bloodTag := probeString(t, responses[0])
			var goTag string
			if err := json.Unmarshal(helpers[0].Value, &goTag); err != nil {
				t.Fatalf("helper tag: %v", err)
			}
			if bloodTag != goTag {
				t.Fatalf("LocaleTag = %q (blood), want %q (go)", bloodTag, goTag)
			}
			bloodCompare := probeInt(t, responses[1])
			var goCompare int
			if err := json.Unmarshal(helpers[1].Value, &goCompare); err != nil {
				t.Fatalf("helper compare: %v", err)
			}
			if bloodCompare != int64(goCompare) {
				t.Fatalf("LocaleCompare = %d (blood), want %d (go)", bloodCompare, goCompare)
			}
			bloodSorted := probeStrings(t, responses[2])
			var goSorted []string
			if err := json.Unmarshal(helpers[2].Value, &goSorted); err != nil {
				t.Fatalf("helper sort: %v", err)
			}
			if !equalStrings(bloodSorted, goSorted) {
				t.Fatalf("sort_strings_locale = %q (blood), want %q (go)", bloodSorted, goSorted)
			}
			bloodStable := probeStrings(t, responses[3])
			var goStable []string
			if err := json.Unmarshal(helpers[3].Value, &goStable); err != nil {
				t.Fatalf("helper stable sort: %v", err)
			}
			if !equalStrings(bloodStable, goStable) {
				t.Fatalf("sort_stable_by_locale = %q (blood), want %q (go)", bloodStable, goStable)
			}
			if scenario.Resolved != "" {
				if bloodTag != scenario.Resolved {
					t.Fatalf("LocaleTag = %q (blood), fixture resolved %q", bloodTag, scenario.Resolved)
				}
				if scenario.Order != nil {
					want := make([]string, len(scenario.Order))
					for pos, index := range scenario.Order {
						want[pos] = fixture.Probe[index]
					}
					if !equalStrings(bloodSorted, want) {
						t.Fatalf("probe order for %s differs\n got: %q\nwant: %q", scenario.Name, bloodSorted, want)
					}
				}
			}
		})
	}
}

func TestLocaleSortCorpus(t *testing.T) {
	corpus := loadCorpusFixture(t, "collate_corpus.json")
	realistic := loadCorpusFixture(t, "realistic_corpus.json")
	for _, envValue := range []string{"en_US.UTF-8", "C", "es_ES.UTF-8", "sv_SE.UTF-8", "tr_TR.UTF-8"} {
		t.Run(envValue, func(t *testing.T) {
			env := map[string]string{"LANG": envValue}
			corpusResponses := runProbe(t, envSlice(env), []probeRequest{
				{Fn: "sort_strings_locale", Args: map[string]any{"items": corpus.Names}},
			})
			helpers := runLocaleHelper(t, env, []map[string]any{
				{"fn": "sort_strings_locale", "items": corpus.Names},
				{"fn": "sort_stable_by_locale", "names": realistic.Names},
			})
			var goSorted []string
			if err := json.Unmarshal(helpers[0].Value, &goSorted); err != nil {
				t.Fatalf("helper sort: %v", err)
			}
			bloodSorted := probeStrings(t, corpusResponses[0])
			if !equalStrings(bloodSorted, goSorted) {
				t.Fatalf("27k corpus sort differs under %s", envValue)
			}
			stableResponses := runProbe(t, envSlice(env), []probeRequest{
				{Fn: "sort_stable_by_locale", Args: map[string]any{"names": realistic.Names}},
			})
			bloodStable := probeStrings(t, stableResponses[0])
			var goStable []string
			if err := json.Unmarshal(helpers[1].Value, &goStable); err != nil {
				t.Fatalf("helper stable: %v", err)
			}
			if !equalStrings(bloodStable, goStable) {
				t.Fatalf("realistic stable sort differs under %s", envValue)
			}
		})
	}
}

func TestSortStableByLocaleEqualKeys(t *testing.T) {
	names := []string{"a\u00ad", "a", "A\u00ad", "A", "a\u00adb"}
	env := map[string]string{"LANG": "en_US.UTF-8"}
	responses := runProbe(t, envSlice(env), []probeRequest{
		{Fn: "sort_stable_by_locale", Args: map[string]any{"names": names}},
	})
	bloodStable := probeStrings(t, responses[0])
	helpers := runLocaleHelper(t, env, []map[string]any{
		{"fn": "sort_stable_by_locale", "names": names},
	})
	var goStable []string
	if err := json.Unmarshal(helpers[0].Value, &goStable); err != nil {
		t.Fatalf("helper stable: %v", err)
	}
	if !equalStrings(bloodStable, goStable) {
		t.Fatalf("equal-key stable order: blood %q, go %q", bloodStable, goStable)
	}
	want := []string{"0:a\u00ad", "1:a", "2:A\u00ad", "3:A", "4:a\u00adb"}
	if !equalStrings(bloodStable, want) {
		t.Fatalf("equal-key stable order: blood %q, want %q", bloodStable, want)
	}
}

func TestAsciiCollationParity(t *testing.T) {
	pairs := [][3]string{}
	for tagIndex, tag := range []string{"en-US", "und", "sv-SE"} {
		for left := byte(0x20); left <= 0x7e; left++ {
			for right := byte(0x20); right <= 0x7e; right++ {
				if tagIndex == 2 && (int(left)+int(right))%3 != 0 {
					continue
				}
				pairs = append(pairs, [3]string{tag, string([]byte{left}), string([]byte{right})})
			}
		}
	}
	compareLocalePairs(t, pairs)
}

func TestFiveMegabyteLocaleCompare(t *testing.T) {
	size := 5 * 1024 * 1024
	a := strings.Repeat("a", size-1) + "b"
	b := strings.Repeat("a", size-1) + "c"
	for _, tag := range []string{"en-US", "sv-SE", "tr-TR"} {
		responses := runProbe(t, nil, []probeRequest{
			{Fn: "locale_compare_in", Args: map[string]any{"tag": tag, "a": a, "b": b}},
		})
		got := probeInt(t, responses[0])
		want := int64(runtime.LocaleCompareIn(tag, a, b))
		if got != want {
			t.Fatalf("5 MB LocaleCompareIn(%q) = %d (blood), want %d (go)", tag, got, want)
		}
	}
}
