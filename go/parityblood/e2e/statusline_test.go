//go:build parityblood

// Statusline differential: legacy session JSON shapes, `status --emit-statusline`
// badge bytes and the MCP in-process badge refresh.
package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var legacySavingsShapes = []struct {
	name    string
	savings string
}{
	{name: "absent", savings: `"totalCalls":4,"rawChars":1000,"compressedChars":500,"dedupSavedChars":0,"savedChars":500`},
	{name: "explicit-zero", savings: `"totalCalls":4,"rawChars":1000,"compressedChars":500,"compressionSavedChars":0,"dedupSavedChars":0,"savedChars":500`},
	{name: "explicit-value", savings: `"totalCalls":4,"rawChars":1000,"compressedChars":600,"compressionSavedChars":400,"dedupSavedChars":0,"savedChars":500`},
	{name: "explicit-null", savings: `"totalCalls":4,"rawChars":1000,"compressedChars":500,"compressionSavedChars":null,"dedupSavedChars":0,"savedChars":500`},
}

func legacySessionFile(pid, now int64, savings string) string {
	return fmt.Sprintf(`{
  "pid": %d,
  "sessionStart": %d,
  "updatedAt": %d,
  "cache": { "hits": 3, "misses": 1, "total": 4, "hitRate": 0.75, "filesTracked": 2 },
  "savings": { %s, "estimatedTokensSaved": 125, "byTool": { "bash": { "calls": 4, "rawChars": 1000, "compressedChars": 500, "savedChars": 500 } } },
  "rtk": { "rewrites": 0, "alreadyWrapped": 0, "passthrough": 0 },
  "budgets": {},
  "bounces": { "totalBounces": 0, "totalWastedChars": 0, "byExtension": {} }
}
`, pid, now, now, savings)
}

func writeLegacySession(t *testing.T, s *side, pid int64, body string) {
	t.Helper()
	dir := filepath.Join(s.data, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir sessions: %v", err)
	}
	path := filepath.Join(dir, fmt.Sprintf("%d.json", pid))
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func badgePath(s *side) string {
	return filepath.Join(s.claude, ".cave-tools-statusline-suffix")
}

func readBadge(t *testing.T, s *side) string {
	t.Helper()
	content, err := os.ReadFile(badgePath(s))
	if err != nil {
		t.Fatalf("%s badge: %v", s.label, err)
	}
	return string(content)
}

func normalizeStatusOut(s *side, text string) string {
	return normalizeStatusClock(s.normalize(text))
}

// TestStatuslineLegacyStatsDifferential drives every status surface from the
// same legacy session file on both implementations.
func TestStatuslineLegacyStatsDifferential(t *testing.T) {
	for _, shape := range legacySavingsShapes {
		shape := shape
		runCase(t, groupPrefix("statusline", "legacy."+shape.name), func(t *testing.T) {
			ref := newSide(t, "go", goBin, nil, baseFixture())
			cand := newSide(t, "blood", bloodBin, nil, baseFixture())
			pid := int64(os.Getpid())
			now := time.Now().UnixMilli()
			body := legacySessionFile(pid, now, shape.savings)
			writeLegacySession(t, ref, pid, body)
			writeLegacySession(t, cand, pid, body)

			env := map[string]string{"CAVE_TOOLS_ASCII": "1"}
			for _, args := range [][]string{
				{"status"},
				{"status", "--verbose"},
				{"status", "--emit-statusline"},
			} {
				want := ref.run(t, args, "", env)
				got := cand.run(t, args, "", env)
				wantOut := normalizeStatusOut(ref, want.stdout)
				gotOut := normalizeStatusOut(cand, got.stdout)
				if len(args) == 1 || (len(args) == 2 && args[1] == "--verbose") {
					gotOut = acceptBuiltinStatusLine(t, gotOut)
				}
				if gotOut != wantOut ||
					normalizeStatusOut(cand, got.stderr) != normalizeStatusOut(ref, want.stderr) ||
					got.code != want.code {
					t.Fatalf("%v differs\n go: %+v\n blood: %+v", args, want, got)
				}
			}
			refBadge, candBadge := readBadge(t, ref), readBadge(t, cand)
			if refBadge != candBadge {
				t.Fatalf("emit-statusline badge = %q, want %q", candBadge, refBadge)
			}
			if strings.TrimSpace(refBadge) == "" {
				t.Fatal("legacy statusline badge is empty on both sides")
			}

			if err := os.Remove(badgePath(ref)); err != nil {
				t.Fatalf("remove go badge: %v", err)
			}
			if err := os.Remove(badgePath(cand)); err != nil {
				t.Fatalf("remove blood badge: %v", err)
			}
			mcpEnv := func(s *side) map[string]string {
				merged := map[string]string{"CAVE_TOOLS_PROFILE": "full"}
				for key, value := range env {
					merged[key] = value
				}
				return s.baseEnv(merged)
			}
			pair := &mcpPair{
				ref:      startMCP(t, goBin, nil, ref.root, mcpEnv(ref)),
				cand:     startMCP(t, bloodBin, nil, cand.root, mcpEnv(cand)),
				refSide:  ref,
				candSide: cand,
			}
			handshake(t, pair)
			call := callFrame(2, "cave__status", map[string]any{}, nil)
			exchangeBothWithCand(t, pair, call, normalizeStatusClock, func(text string) string {
				return acceptBuiltinStatusLine(t, text)
			})
			if err := pair.ref.stop(t, 5*time.Second); err != nil {
				t.Fatalf("stop go MCP: %v", err)
			}
			if err := pair.cand.stop(t, 5*time.Second); err != nil {
				t.Fatalf("stop blood MCP: %v", err)
			}
			refBadge = readBadge(t, ref)
			candBadge = readBadge(t, cand)
			if candBadge != refBadge {
				t.Fatalf("MCP badge = %q, want %q", candBadge, refBadge)
			}
			if strings.TrimSpace(refBadge) == "" {
				t.Fatal("MCP refreshed badge is empty on both sides")
			}
		})
	}
}

// TestStatuslineSymlinkRefusal keeps a planted symlink untouched on both sides.
func TestStatuslineSymlinkRefusal(t *testing.T) {
	fixture := fixtureWith(map[string]fixtureFile{
		"target.txt": {Content: "keep me\n"},
	})
	runCase(t, "statusline/refuses-symlink-target", func(t *testing.T) {
		runCLICase(t, cliCase{
			name:    "statusline-symlink",
			fixture: fixture,
			steps: []cliStep{{
				setup: func(t *testing.T, s *side) {
					if err := os.MkdirAll(s.claude, 0o700); err != nil {
						t.Fatalf("mkdir claude: %v", err)
					}
					link := filepath.Join(s.claude, ".cave-tools-statusline-suffix")
					_ = os.Remove(link)
					if err := os.Symlink(filepath.Join("..", "root", "target.txt"), link); err != nil {
						t.Fatalf("symlink badge: %v", err)
					}
				},
				args: []string{"status", "--emit-statusline"},
				env:  map[string]string{"CAVE_TOOLS_ASCII": "1"},
			}, {
				args: []string{"status"},
				env:  map[string]string{"CAVE_TOOLS_ASCII": "1"},
			}},
			normalize:        normalizeStatusClock,
			acceptSearchLine: true,
		})
	})
}
