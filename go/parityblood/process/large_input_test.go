//go:build parityblood

package processparity

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func readVmHWMKb(pid int) int64 {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(l, "VmHWM:") {
			f := strings.Fields(l)
			if len(f) >= 2 {
				v, _ := strconv.ParseInt(f[1], 10, 64)
				return v
			}
		}
	}
	return 0
}

func runGoYesHelper() bool {
	if os.Getenv("PARITY_YES_HELPER") != "1" {
		return false
	}
	env := envMapFromSlice(os.Environ())
	env["PATH"] = "/usr/bin:/bin"
	ctx := newGoCtx("/tmp", env)
	res, err := runtime.RunCommand(ctx, "yes", runtime.RunCommandOptions{Timeout: 900})
	ok := err == nil && res.TimedOut && len(res.Stdout) <= 102400 && len(res.Stderr) <= 102400
	b, _ := json.Marshal(map[string]any{"ok": ok, "stdout_len": len(res.Stdout)})
	os.Stdout.Write(b)
	os.Stdout.Write([]byte("\n"))
	os.Exit(0)
	return false
}

func TestMemoryBoundYesGoAndBlood(t *testing.T) {
	procEnv := processEnvForTest(t, nil)

	// Go helper process running real Go RunCommand("yes")
	goCmd := exec.Command(os.Args[0], "-test.run=^$")
	goCmd.Env = append(envMapToSlice(procEnv), "PARITY_YES_HELPER=1")
	gOut, err := goCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := goCmd.Start(); err != nil {
		t.Fatal(err)
	}
	goMaxHWM := int64(0)
	goMaxHWM = readVmHWMKb(goCmd.Process.Pid)
	for i := 0; i < 25; i++ {
		v := readVmHWMKb(goCmd.Process.Pid)
		if v > goMaxHWM {
			goMaxHWM = v
		}
		time.Sleep(20 * time.Millisecond)
	}
	goOutBytes := make([]byte, 1024)
	n, _ := gOut.Read(goOutBytes)
	goCmd.Wait()
	var goSummary struct {
		OK        bool `json:"ok"`
		StdoutLen int  `json:"stdout_len"`
	}
	json.Unmarshal(goOutBytes[:n], &goSummary)

	// Blood probe process running same run_command("yes")
	blCmd := exec.Command(bloodBin)
	blCmd.Env = envMapToSlice(procEnv)
	bIn, _ := blCmd.StdinPipe()
	bOut, _ := blCmd.StdoutPipe()
	if err := blCmd.Start(); err != nil {
		t.Fatal(err)
	}
	line := `{"fn":"run_command","args":{"ctx":{"cwd":"/tmp","env":{"PATH":"/usr/bin:/bin"}},"command":"yes","options":{"timeout":900}}}` + "\n"
	io.WriteString(bIn, line)
	blMaxHWM := int64(0)
	for i := 0; i < 25; i++ {
		v := readVmHWMKb(blCmd.Process.Pid)
		if v > blMaxHWM {
			blMaxHWM = v
		}
		time.Sleep(20 * time.Millisecond)
	}
	bline := make([]byte, 0, 1024)
	tmp := make([]byte, 256)
	for !strings.HasSuffix(string(bline), "\n") {
		m, err := bOut.Read(tmp)
		if err != nil {
			break
		}
		bline = append(bline, tmp[:m]...)
	}
	bIn.Close()
	blCmd.Wait()
	var blPr probeResp
	json.Unmarshal(bline, &blPr)

	t.Logf("yes 900ms memory: go VmHWM=%d kB blood VmHWM=%d kB (limit 65536 kB)", goMaxHWM, blMaxHWM)
	if !goSummary.OK || !blPr.OK {
		t.Fatalf("yes run failed: go=%+v blood=%+v", goSummary, blPr)
	}
	if blMaxHWM >= 65536 || goMaxHWM >= 65536 {
		t.Fatalf("memory bound exceeded: go=%d blood=%d kB", goMaxHWM, blMaxHWM)
	}
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func TestLargePureInputScaling5MB(t *testing.T) {
	pc := newProbeClient(t, processEnvForTest(t, nil), "", nil...)
	// warm up
	pc.callBatch([]map[string]any{req("to_posix_path", map[string]any{"value": "warm"})})

	sizes := []int{1250000, 2500000, 5000000}
	r := seededRand(601)

	// build inputs per fn
	mkUTF8Bytes := func(n int) []byte {
		b := make([]byte, 0, n)
		pat := []byte("abcé€😀\n\x80\xff\xe2\x82\xc0")
		for len(b) < n {
			b = append(b, pat[r.Intn(len(pat))])
		}
		return b
	}
	mkPathsText := func(n int) string {
		var sb strings.Builder
		for sb.Len() < n {
			sb.WriteString("./dir/file_abc123.txt\n../other/x.txt\n")
		}
		return sb.String()[:n]
	}

	for _, fn := range []string{"decode_utf8_replace", "parse_path_lines", "tail_utf8_safe", "to_posix_path", "contains_path"} {
		goTimes := make([]time.Duration, len(sizes))
		blTimes := make([]time.Duration, len(sizes))
		for si, sz := range sizes {
			var goDur time.Duration
			var blDur time.Duration
			switch fn {
			case "decode_utf8_replace":
				inp := mkUTF8Bytes(sz)
				goDur = bestOf3(func() {
					_ = runtime.DecodeUTF8Replace(inp)
				})
				blDur = bestOf3(func() {
					pr := pc.callBatch([]map[string]any{req(fn, map[string]any{"bytes_hex": hexOf(inp)})})[0]
					_ = mustResultStr(t, pr)
				})
				// exact check once per size
				want := runtime.DecodeUTF8Replace(inp)
				got := mustResultStr(t, pc.callBatch([]map[string]any{req(fn, map[string]any{"bytes_hex": hexOf(inp)})})[0])
				if got != want {
					t.Fatalf("%s size %d mismatch", fn, sz)
				}
			case "parse_path_lines":
				inp := mkPathsText(sz)
				goDur = bestOf3(func() { _ = refParsePathLines(inp, 100000) })
				blDur = bestOf3(func() {
					_ = mustStrSlice(t, pc.callBatch([]map[string]any{req(fn, map[string]any{"stdout": inp, "limit": 100000.0})})[0])
				})
				want := refParsePathLines(inp, 100000)
				got := mustStrSlice(t, pc.callBatch([]map[string]any{req(fn, map[string]any{"stdout": inp, "limit": 100000.0})})[0])
				if strings.Join(got, "|") != strings.Join(want, "|") || len(got) != len(want) {
					t.Fatalf("%s size %d mismatch", fn, sz)
				}
			case "tail_utf8_safe":
				inp := strings.Repeat("héllo world line\n", sz/17+1)[:sz]
				goDur = bestOf3(func() { _ = refTailUTF8Safe(inp, 2000, 100000) })
				blDur = bestOf3(func() {
					_ = mustResultStr(t, pc.callBatch([]map[string]any{req(fn, map[string]any{"raw": inp, "max_lines": 2000, "max_bytes": 100000})})[0])
				})
				want := refTailUTF8Safe(inp, 2000, 100000)
				got := mustResultStr(t, pc.callBatch([]map[string]any{req(fn, map[string]any{"raw": inp, "max_lines": 2000, "max_bytes": 100000})})[0])
				if got != want {
					t.Fatalf("%s size %d mismatch", fn, sz)
				}
			case "to_posix_path":
				inp := strings.Repeat(`ab\cd/ef`, sz/8+1)[:sz]
				goDur = bestOf3(func() { _ = runtime.ToPosixPath(inp) })
				blDur = bestOf3(func() {
					_ = mustResultStr(t, pc.callBatch([]map[string]any{req(fn, map[string]any{"value": inp})})[0])
				})
				want := runtime.ToPosixPath(inp)
				got := mustResultStr(t, pc.callBatch([]map[string]any{req(fn, map[string]any{"value": inp})})[0])
				if got != want {
					t.Fatalf("%s size %d mismatch", fn, sz)
				}
			case "contains_path":
				inp := "/tmp/root/" + strings.Repeat("seg/", sz/4) + "end"
				goDur = bestOf3(func() { _ = runtime.ContainsPath("/tmp/root", inp) })
				blDur = bestOf3(func() {
					_ = mustBool(t, pc.callBatch([]map[string]any{req(fn, map[string]any{"parent": "/tmp/root", "child": inp})})[0])
				})
				want := runtime.ContainsPath("/tmp/root", inp)
				got := mustBool(t, pc.callBatch([]map[string]any{req(fn, map[string]any{"parent": "/tmp/root", "child": inp})})[0])
				if got != want {
					t.Fatalf("%s size %d mismatch", fn, sz)
				}
			}
			goTimes[si] = goDur
			blTimes[si] = blDur
		}
		t.Logf("%s times (best of 3, incl. JSON roundtrip for Blood): size=%d go=%v blood=%v; size=%d go=%v blood=%v; size=%d go=%v blood=%v",
			fn, sizes[0], goTimes[0], blTimes[0], sizes[1], goTimes[1], blTimes[1], sizes[2], goTimes[2], blTimes[2])
		// 4x size increase must not blow up quadratically (allow generous < 6x scaling headroom for noise)
		if blTimes[0] > 50*time.Millisecond && blTimes[2] > blTimes[0]*6 {
			t.Errorf("%s scaling suspicious (possible quadratic): t(1.25MB)=%v t(5MB)=%v", fn, blTimes[0], blTimes[2])
		}
	}
}

func bestOf3(f func()) time.Duration {
	best := time.Duration(1 << 62)
	for i := 0; i < 3; i++ {
		s := time.Now()
		f()
		d := time.Since(s)
		best = minDuration(best, d)
	}
	return best
}
