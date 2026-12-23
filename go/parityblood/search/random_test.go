//go:build parityblood

package searchparity

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

// randomJSONValue builds a JSON-shaped argument value: null, booleans,
// numbers, strings, and shallow arrays/objects.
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
	switch rng.Intn(12) {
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
		return -2.5
	case 9:
		return float64(rng.Intn(1000))
	default:
		return rng.Float64()*1000 - 500
	}
}

// randomPathString never contains '/' so a fuzz case cannot escape the
// fixture's parent, and keeps the weird characters that matter.
func randomPathString(rng *rand.Rand) string {
	const charset = "aA0 .-_\t\u00e9\u00fc\"'\\:;[]{}()$^|?*+"
	n := rng.Intn(13)
	var b strings.Builder
	for i := 0; i < n; i++ {
		index := rng.Intn(len(charset))
		b.WriteByte(charset[index])
	}
	return b.String()
}

func randomString(rng *rand.Rand) string {
	if rng.Intn(3) == 0 {
		return randomPathString(rng)
	}
	words := []string{"", " ", "ALPHA", "alpha", "a.ts", "sub", ".", "..", "*.ts", "**/*.md", "null", "true", "0", "1e3", "é", "ü", "sp ace"}
	return words[rng.Intn(len(words))]
}

// TestRandomGrepPathArguments feeds 2000 seeded random JSON values as the
// grep path argument. The handler's resolved-path error text exposes
// js_string and js_truthy for every value shape.
func TestRandomGrepPathArguments(t *testing.T) {
	dir := fixture(t)
	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	rng := rand.New(rand.NewSource(20261223))
	for i := 0; i < 2000; i++ {
		value := randomJSONValue(rng, 0)
		if s, ok := value.(string); ok {
			value = strings.ReplaceAll(s, "/", "")
		}
		args := map[string]any{"pattern": "ALPHA", "path": value}
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			checkHandleOpts(t, p, dir, "grep", args, true)
		})
	}
}

// TestRandomLsPagination feeds seeded random offset/limit values.
func TestRandomLsPagination(t *testing.T) {
	dir := lsFixture(t)
	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	rng := rand.New(rand.NewSource(5150))
	for i := 0; i < 1000; i++ {
		args := map[string]any{"path": ".", "offset": randomJSONValue(rng, 0), "limit": randomJSONValue(rng, 0)}
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			checkHandle(t, p, dir, "ls", args)
		})
	}
}

// TestRandomGrepLimitContext feeds seeded random limit/context values against
// a single file, where ripgrep order is deterministic.
func TestRandomGrepLimitContext(t *testing.T) {
	dir := fixture(t)
	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	rng := rand.New(rand.NewSource(424242))
	for i := 0; i < 300; i++ {
		args := map[string]any{"pattern": "HIT_TOKEN", "path": "many.ts", "limit": randomJSONValue(rng, 0)}
		t.Run("limit/"+strconv.Itoa(i), func(t *testing.T) {
			checkHandleOpts(t, p, dir, "grep", args, true)
		})
	}
	for i := 0; i < 300; i++ {
		args := map[string]any{"pattern": "three", "path": "ctx.txt", "context": randomJSONValue(rng, 0), "limit": randomJSONValue(rng, 0)}
		t.Run("context/"+strconv.Itoa(i), func(t *testing.T) {
			checkHandleOpts(t, p, dir, "grep", args, true)
		})
	}
}

// TestRandomFindLimit feeds seeded random limit values against a one-file
// directory, where ripgrep order is deterministic.
func TestRandomFindLimit(t *testing.T) {
	dir := fixture(t)
	writeFixture(t, dir, "one/only.txt", "only\n")
	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	rng := rand.New(rand.NewSource(777))
	for i := 0; i < 200; i++ {
		args := map[string]any{"pattern": "*", "path": "one", "limit": randomJSONValue(rng, 0)}
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			checkHandleOpts(t, p, dir, "find", args, true)
		})
	}
}
