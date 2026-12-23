//go:build parityblood

package editengine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools"
)

var (
	probeBin    string
	bloodPkgDir string
	safeEnv     []string
	repoRootDir string
)

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	origEnv := append([]string(nil), os.Environ()...)
	userHome, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: UserHomeDir:", err)
		return 1
	}
	bloodTool := os.Getenv("BLOOD_BIN")
	if bloodTool == "" {
		if p, lookErr := exec.LookPath("blood"); lookErr == nil {
			bloodTool = p
		} else {
			bloodTool = filepath.Join(userHome, ".local", "blood", "blood")
		}
	}
	if st, statErr := os.Stat(bloodTool); statErr != nil || st.IsDir() {
		fmt.Fprintf(os.Stderr, "parity setup: blood toolchain not found at %q\n", bloodTool)
		return 1
	}

	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: getwd:", err)
		return 1
	}
	repoRootDir = filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	bloodPkgDir = filepath.Join(repoRootDir, "blood", "cave")
	if _, err := os.Stat(filepath.Join(bloodPkgDir, "package.blood")); err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: blood/cave package missing:", err)
		return 1
	}

	tmp, err := os.MkdirTemp("", "blood-editengine-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity setup: mktemp:", err)
		return 1
	}
	defer os.RemoveAll(tmp)

	homeDir := filepath.Join(tmp, "home")
	dataDir := filepath.Join(tmp, "data")
	claudeDir := filepath.Join(tmp, "claude")
	for _, d := range []string{homeDir, dataDir, claudeDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "parity setup: mkdir:", err)
			return 1
		}
	}
	safeEnv = []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + homeDir,
		"CAVE_TOOLS_DATA_DIR=" + dataDir,
		"CLAUDE_CONFIG_DIR=" + claudeDir,
		"CAVE_TOOLS_DAEMON=0",
	}
	os.Setenv("HOME", homeDir)
	os.Setenv("CAVE_TOOLS_DATA_DIR", dataDir)
	os.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	os.Setenv("CAVE_TOOLS_DAEMON", "0")

	probeBin = filepath.Join(tmp, "edit-engine-probe")
	buildCtx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	cmd := exec.CommandContext(buildCtx, bloodTool, "build", "probes/edit_engine.blood", "-o", probeBin)
	cmd.Dir = bloodPkgDir
	// blood build resolves locked official deps (brotli, bsqlite, regex) via the
	// toolchain's package cache under the real user home; keep HOME for compilation
	// only and run the probe binary itself with temp HOME/data/claude dirs.
	buildEnv := append([]string{}, origEnv...)
	buildEnv = append(buildEnv, "CAVE_TOOLS_DAEMON=0")
	cmd.Env = buildEnv
	out, err := cmd.CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "parity setup: blood build probes/edit_engine.blood failed: %v\n%s\n", err, out)
		return 1
	}
	return m.Run()
}

type probeReq struct {
	Fn     string            `json:"f"`
	Env    map[string]string `json:"env"`
	S1     string            `json:"s1"`
	S2     string            `json:"s2"`
	S3     string            `json:"s3"`
	B1     bool              `json:"b1"`
	I1     int64             `json:"i1"`
	I2     int64             `json:"i2"`
	I3     int64             `json:"i3"`
	Lines1 []string          `json:"lines1"`
	Lines2 []string          `json:"lines2"`
	Ints1  []int64           `json:"ints1"`
	Tags   *bool             `json:"tags,omitempty"`
}

func normalizeReq(r probeReq) probeReq {
	if r.Env == nil {
		r.Env = map[string]string{}
	}
	if r.Lines1 == nil {
		r.Lines1 = []string{}
	}
	if r.Lines2 == nil {
		r.Lines2 = []string{}
	}
	if r.Ints1 == nil {
		r.Ints1 = []int64{}
	}
	return r
}

func toolsCtx(env map[string]string) context.Context {
	return runtime.RunWithContext(context.Background(), &runtime.CallContext{Env: env}, func(ctx context.Context) context.Context {
		return ctx
	})
}

func intsFrom64(xs []int64) []int {
	out := make([]int, len(xs))
	for i, x := range xs {
		out[i] = int(x)
	}
	return out
}

func callGo(req probeReq) any {
	ctx := toolsCtx(req.Env)
	var v any
	switch req.Fn {
	case "normalize_for_match":
		v = tools.NormalizeForMatch(req.S1)
	case "find_occurrences":
		v = tools.FindOccurrences(req.S1, req.S2)
	case "find_line_occurrences":
		v = tools.FindLineOccurrences(req.S1, req.S2)
	case "line_ending":
		v = tools.LineEnding(req.S1, req.S2)
	case "align_lines":
		v = tools.AlignLines(req.Lines1, req.Lines2)
	case "with_region_endings":
		v = tools.WithRegionEndings(req.S1, req.S2, req.S3)
	case "count_before":
		v = tools.CountBefore(intsFrom64(req.Ints1), int(req.I1))
	case "is_endings_only_change":
		v = tools.IsEndingsOnlyChange(req.S1, req.S2)
	case "match_view":
		mv := tools.MatchView(req.S1, req.S2, req.S3)
		replaced := make([]string, len(mv.Matches))
		for i, m := range mv.Matches {
			replaced[i] = mv.Replace(m)
		}
		v = map[string]any{"Matches": mv.Matches, "Replaced": replaced}
	case "compute_edit":
		v = tools.ComputeEdit(req.S1, req.S2, req.S3, req.B1)
	case "detect_eol":
		v = tools.DetectEol(req.S1)
	case "to_lf_lines":
		v = tools.ToLfLines(req.S1)
	case "from_lf_lines":
		v = tools.FromLfLines(req.Lines1, tools.EOL(req.S1))
	case "line_tag":
		v = tools.LineTag(req.S1)
	case "range_checksum":
		v = tools.RangeChecksum(req.Lines1, int(req.I1), int(req.I2))
	case "format_numbered_line":
		if req.Tags != nil {
			v = tools.FormatNumberedLine(int(req.I1), req.S1, *req.Tags)
		} else {
			v = tools.FormatNumberedLine(int(req.I1), req.S1)
		}
	case "format_numbered_window":
		if req.Tags != nil {
			v = tools.FormatNumberedWindow(req.Lines1, int(req.I1), int(req.I2), *req.Tags)
		} else {
			v = tools.FormatNumberedWindow(req.Lines1, int(req.I1), int(req.I2))
		}
	case "apply_range_edit":
		v = tools.ApplyRangeEdit(req.S1, int(req.I1), int(req.I2), req.S2)
	case "apply_move_lines":
		v = tools.ApplyMoveLines(req.S1, int(req.I1), int(req.I2), int(req.I3))
	case "verify_range_checksum":
		v = tools.VerifyRangeChecksum(req.S1, int(req.I1), int(req.I2), req.S2)
	case "active_edit_mode":
		v = tools.ActiveEditMode(ctx)
	case "find_replacement":
		v = tools.FindReplacement(ctx, req.S1, req.S2, req.B1)
	case "compute_edit_result":
		v = tools.ComputeEditResult(ctx, req.S1, req.S2, req.S3, req.B1)
	default:
		panic("unknown probe fn: " + req.Fn)
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("marshal go result for %s: %v", req.Fn, err))
	}
	return decodeJSONUseNumber(b)
}

func decodeJSONUseNumber(b []byte) any {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		panic(fmt.Sprintf("decode json: %v (raw: %.200s)", err, b))
	}
	return out
}

func runBloodChunk(t *testing.T, reqs []probeReq) []any {
	t.Helper()
	var input bytes.Buffer
	for _, r := range reqs {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("marshal probe req: %v", err)
		}
		input.Write(b)
		input.WriteByte('\n')
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probeBin)
	cmd.Dir = bloodPkgDir
	cmd.Env = safeEnv
	cmd.Stdin = &input
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		preview := input.String()
		if len(preview) > 4000 {
			preview = preview[:4000]
		}
		t.Fatalf("blood probe failed: %v (ctx=%v)\nstderr:\n%s\ninput head:\n%s", err, ctx.Err(), stderr.String(), preview)
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(reqs) == 0 {
		if stdout.Len() != 0 {
			t.Fatalf("expected empty output for 0 requests, got %q", stdout.String())
		}
		return nil
	}
	if len(lines) != len(reqs) {
		t.Fatalf("blood probe line count = %d, want %d; stderr=%s", len(lines), len(reqs), stderr.String())
	}
	out := make([]any, len(lines))
	for i, line := range lines {
		var raw map[string]any
		if err := json.Unmarshal([]byte(line), &raw); err == nil {
			if pe, bad := raw["probe_error"]; bad {
				t.Fatalf("blood probe returned probe_error %v for input %+v", pe, reqs[i])
			}
		}
		out[i] = decodeJSONUseNumber([]byte(line))
	}
	return out
}

func runBlood(t *testing.T, reqs []probeReq) []any {
	t.Helper()
	out := make([]any, len(reqs))
	const batchSize = 200
	for start := 0; start < len(reqs); {
		// Keep individual batches modest in byte size too (large strings).
		end := start
		bytesInBatch := 0
		for end < len(reqs) && end-start < batchSize {
			r := reqs[end]
			approx := len(r.S1) + len(r.S2) + len(r.S3)
			for _, l := range r.Lines1 {
				approx += len(l)
			}
			if end > start && bytesInBatch+approx > 8_000_000 {
				break
			}
			bytesInBatch += approx
			end++
		}
		got := runBloodChunk(t, reqs[start:end])
		copy(out[start:end], got)
		start = end
	}
	return out
}

func assertParity(t *testing.T, reqs []probeReq) {
	t.Helper()
	for i := range reqs {
		reqs[i] = normalizeReq(reqs[i])
	}
	gotBlood := runBlood(t, reqs)
	mismatches := 0
	for i, req := range reqs {
		want := callGo(req)
		if !reflect.DeepEqual(want, gotBlood[i]) {
			mismatches++
			s1, s2, s3 := req.S1, req.S2, req.S3
			if len(s1) > 400 {
				s1 = s1[:400] + "..."
			}
			if len(s2) > 400 {
				s2 = s2[:400] + "..."
			}
			if len(s3) > 400 {
				s3 = s3[:400] + "..."
			}
			t.Errorf("MISMATCH case %d fn=%s b1=%v i1=%d i2=%d i3=%d env=%v\n  s1=%q\n  s2=%q\n  s3=%q\n  lines1=%q lines2=%q ints1=%v tags=%v\n  Go:    %s\n  Blood: %s",
				i, req.Fn, req.B1, req.I1, req.I2, req.I3, req.Env, s1, s2, s3, req.Lines1, req.Lines2, req.Ints1, req.Tags,
				jsonString(want), jsonString(gotBlood[i]))
			if mismatches >= 5 {
				t.Fatalf("stopping after %d mismatches", mismatches)
			}
		}
	}
}

func jsonString(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	s := string(b)
	if len(s) > 1200 {
		return s[:1200] + "..."
	}
	return s
}
