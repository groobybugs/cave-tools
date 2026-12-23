//go:build parityblood

package searchparity

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools/grep"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

// TestGrepCancelledContext pins that an already-cancelled call context does
// not abort the search: Go's spawnBin runs exec.Command without the context,
// and the Blood probe takes the same path. Results must still match exactly
// (modulo ripgrep's cross-file order).
func TestGrepCancelledContext(t *testing.T) {
	dir := fixture(t)
	p := startProbe(t)
	resetStates(t, p, dir, processEnv())
	args := map[string]any{"pattern": "ALPHA", "path": "."}
	env := processEnv()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var goResult types.ToolResult
	var goErr error
	rt.RunWithContext(ctx, &rt.CallContext{Cwd: dir, Env: env}, func(c context.Context) struct{} {
		goResult, goErr = grep.Tool.Handler(c, args)
		return struct{}{}
	})
	if goErr != nil {
		t.Fatalf("go handler: %v", goErr)
	}

	reply := p.call(t, map[string]any{
		"fn":   "handle",
		"tool": "grep",
		"args": args,
		"ctx":  map[string]any{"cwd": dir, "env": env, "cancelled": true, "kill_on_cancel": true},
	})
	if !reply.OK {
		t.Fatalf("blood probe: %s", reply.Error)
	}

	goJSON, err := json.Marshal(goResult)
	if err != nil {
		t.Fatal(err)
	}
	var goValue, bloodValue any
	if err := json.Unmarshal(goJSON, &goValue); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(reply.Result, &bloodValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalizeLineOrder(goValue), normalizeLineOrder(bloodValue)) {
		t.Fatalf("result differs\ngo:    %#v\nblood: %#v", goValue, bloodValue)
	}
	checkStateParity(t, p, dir, env)
}
