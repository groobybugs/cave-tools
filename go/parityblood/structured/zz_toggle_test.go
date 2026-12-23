//go:build parityblood

package structuredparity

import (
	"encoding/json"
	"math/rand"
	"os"
	"os/exec"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

type expectedReply struct {
	kind    string
	value   string
	hit     bool
	enabled bool
}

func TestToggleOverrideAndEnv(t *testing.T) {
	if os.Getenv("STRUCTURED_TOGGLE_CHILD") == "1" {
		t.Skip("child runs in TestToggleOverrideChild")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestToggleOverrideChild$", "-test.v")
	cmd.Env = append(os.Environ(), "STRUCTURED_TOGGLE_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("toggle child failed: %v\n%s", err, out)
	}
}

func TestToggleOverrideChild(t *testing.T) {
	if os.Getenv("STRUCTURED_TOGGLE_CHILD") != "1" {
		t.Skip("helper child for TestToggleOverrideAndEnv")
	}
	wrapped := structuredJSONFixture()
	envOn := map[string]string{"CAVE_TOOLS_STRUCTURED_COMPRESSION": "on"}
	envOff := map[string]string{"CAVE_TOOLS_STRUCTURED_COMPRESSION": "off"}
	envUnset := map[string]string{}

	var reqs []probeRequest
	var expected []expectedReply

	addEnabled := func(env map[string]string) {
		reqs = append(reqs, probeRequest{Fn: "is_enabled", Args: map[string]any{"env": env}})
		expected = append(expected, expectedReply{kind: "enabled", enabled: refEnabled(env)})
	}
	addCompress := func(env map[string]string) {
		reqs = append(reqs, compressRequest(wrapped, "kubectl get pods", env))
		v, hit := refCompress(wrapped, "kubectl get pods", env)
		expected = append(expected, expectedReply{kind: "compress", value: v, hit: hit})
	}
	addSet := func(enabled bool) {
		reqs = append(reqs, probeRequest{Fn: "set_override", Args: map[string]any{"enabled": enabled}})
		compression.SetStructuredCompression(enabled)
		expected = append(expected, expectedReply{kind: "set"})
	}

	// Env behavior before any override is set.
	addEnabled(envOff)
	addEnabled(envUnset)
	addCompress(envOff)
	addCompress(envUnset)
	// Explicit override false wins over env on.
	addSet(false)
	addEnabled(envOn)
	addCompress(envOn)
	// Explicit override true wins over env off.
	addSet(true)
	addEnabled(envOff)
	addCompress(envOff)
	addSet(false)
	addEnabled(envUnset)
	addSet(true)
	addEnabled(envOn)

	// Seeded random toggle/interleave sequence.
	r := rand.New(rand.NewSource(0x70a61e))
	envs := []map[string]string{envOn, envOff, envUnset}
	for i := 0; i < 300; i++ {
		switch r.Intn(4) {
		case 0:
			addSet(r.Intn(2) == 0)
		case 1:
			addEnabled(envs[r.Intn(len(envs))])
		case 2:
			addCompress(envs[r.Intn(len(envs))])
		default:
			addCompress(envs[r.Intn(len(envs))])
		}
	}

	replies := runProbeLines(t, reqs)
	for i := range expected {
		exp := expected[i]
		got := replies[i]
		switch exp.kind {
		case "enabled":
			gotVal := probeBoolReply(t, got)
			if gotVal != exp.enabled {
				t.Fatalf("step %d enabled: Go=%v Blood=%v", i, exp.enabled, gotVal)
			}
		case "compress":
			gotVal, gotHit := probeCompressReply(t, got)
			if gotHit != exp.hit || gotVal != exp.value {
				t.Fatalf("step %d compress: Go hit=%v len=%d Blood hit=%v len=%d", i, exp.hit, len(exp.value), gotHit, len(gotVal))
			}
		case "set":
			var v any
			if err := json.Unmarshal(got.Value, &v); err != nil {
				t.Fatalf("step %d set reply decode: %v", i, err)
			}
		default:
			t.Fatalf("unknown expected kind %q", exp.kind)
		}
	}
}
