//go:build parityblood

package jsvalparity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

// runGoRef runs a generated Go test file injected into pkgRel with
// `go test -overlay`. The injected test reads the same JSON request lines as
// the Blood probe, calls the real (unexported) Go helper functions, and writes
// reply lines in the probe's format.
func runGoRef(t *testing.T, pkgRel, pkgName, dispatch string, requestLines [][]byte) [][]byte {
	t.Helper()
	dir := t.TempDir()
	source := refTestSource(pkgName, dispatch)
	sourcePath := filepath.Join(dir, "zz_jsval_ref_test.go")
	if err := os.WriteFile(sourcePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(repoRoot, "go", "internal", pkgRel, "zz_jsval_ref_test.go")
	overlayJSON, err := json.Marshal(map[string]any{
		"Replace": map[string]string{target: sourcePath},
	})
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlayPath, overlayJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	inputPath := filepath.Join(dir, "requests.jsonl")
	outputPath := filepath.Join(dir, "responses.jsonl")
	var in bytes.Buffer
	for _, line := range requestLines {
		in.Write(line)
		in.WriteByte('\n')
	}
	if err := os.WriteFile(inputPath, in.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-overlay="+overlayPath, "-count=1", "-run=^TestJsvalRef$", "./internal/"+pkgRel)
	cmd.Dir = filepath.Join(repoRoot, "go")
	cmd.Env = append(os.Environ(),
		"JSVAL_REF_IN="+inputPath,
		"JSVAL_REF_OUT="+outputPath,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Go reference overlay failed for %s: %v\n%s", pkgRel, err, out)
	}
	raw, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("read Go reference output for %s: %v\n%s", pkgRel, err, out)
	}
	trimmed := bytes.TrimSuffix(raw, []byte("\n"))
	if len(bytes.TrimSpace(trimmed)) == 0 {
		if len(requestLines) == 0 {
			return nil
		}
		t.Fatalf("Go reference produced empty output for %d cases in %s", len(requestLines), pkgRel)
	}
	lines := bytes.Split(trimmed, []byte("\n"))
	if len(lines) != len(requestLines) {
		t.Fatalf("Go reference produced %d lines for %d cases in %s", len(lines), len(requestLines), pkgRel)
	}
	return lines
}

func refTestSource(pkgName, dispatch string) string {
	head := `package ` + pkgName + `

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/jsjson"
)

func jsvalRefStr(s string) string {
	b, _ := json.Marshal(s)
	return "{\"ok\":true,\"value\":" + string(b) + "}"
}

func jsvalRefBits(f float64) string {
	return "{\"ok\":true,\"value\":\"" + strconv.FormatUint(math.Float64bits(f), 10) + "\"}"
}

func jsvalRefBool(b bool) string {
	if b {
		return "{\"ok\":true,\"value\":true}"
	}
	return "{\"ok\":true,\"value\":false}"
}

func jsvalRefOptU64(v uint64, ok bool) string {
	if !ok {
		return "{\"ok\":true,\"value\":\"None\"}"
	}
	return "{\"ok\":true,\"value\":\"Some:" + strconv.FormatUint(v, 10) + "\"}"
}

func jsvalRefErr(s string) string {
	b, _ := json.Marshal(s)
	return "{\"ok\":false,\"error\":" + string(b) + "}"
}

func jsvalRefBytes(text string) []byte {
	b, _ := hex.DecodeString(text)
	return b
}

func jsvalRefValue(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	v, err := jsjson.Parse(string(raw))
	if err != nil {
		return nil
	}
	return v
}

func jsvalRefDispatch(fn string, text string, v any, bits uint64, radix uint64, raw []byte) string {
` + dispatch + `
	return jsvalRefErr("unknown fn: " + fn)
}

func TestJsvalRef(t *testing.T) {
	inPath := os.Getenv("JSVAL_REF_IN")
	outPath := os.Getenv("JSVAL_REF_OUT")
	in, err := os.Open(inPath)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriter(out)
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			t.Fatal(err)
		}
		var fn string
		_ = json.Unmarshal(req["fn"], &fn)
		var args map[string]json.RawMessage
		_ = json.Unmarshal(req["args"], &args)
		var text string
		_ = json.Unmarshal(args["text"], &text)
		var bitsStr string
		_ = json.Unmarshal(args["bits"], &bitsStr)
		bits, _ := strconv.ParseUint(bitsStr, 10, 64)
		var radixStr string
		_ = json.Unmarshal(args["radix"], &radixStr)
		radix, _ := strconv.ParseUint(radixStr, 10, 64)
		var hexStr string
		_ = json.Unmarshal(args["hex"], &hexStr)
		v := jsvalRefValue(args["value"])
		raw := jsvalRefBytes(hexStr)
		reply := jsvalRefDispatch(fn, text, v, bits, radix, raw)
		if _, err := w.WriteString(reply); err != nil {
			t.Fatal(err)
		}
		if err := w.WriteByte('\n'); err != nil {
			t.Fatal(err)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
`
	return head
}

func compareReplies(t *testing.T, label string, requests [][]byte, want, got []probeReply) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("%s: reply counts differ: want %d got %d", label, len(want), len(got))
	}
	for i := range want {
		if want[i].OK != got[i].OK || want[i].Error != got[i].Error {
			t.Fatalf("%s[%d] request=%s\nGo:   ok=%v error=%q\nBlood: ok=%v error=%q",
				label, i, string(requests[i]), want[i].OK, want[i].Error, got[i].OK, got[i].Error)
		}
		var wantVal, gotVal any
		if err := json.Unmarshal(want[i].Value, &wantVal); err != nil {
			t.Fatalf("%s[%d]: decode Go value %s: %v", label, i, string(want[i].Value), err)
		}
		if err := json.Unmarshal(got[i].Value, &gotVal); err != nil {
			t.Fatalf("%s[%d]: decode Blood value %s: %v", label, i, string(got[i].Value), err)
		}
		if wantText, ok := wantVal.(string); ok {
			if gotText, ok2 := gotVal.(string); ok2 {
				wantBits, wantErr := strconv.ParseUint(wantText, 10, 64)
				gotBits, gotErr := strconv.ParseUint(gotText, 10, 64)
				if wantErr == nil && gotErr == nil {
					// NaN payload bits are not observable through the JS helpers.
					if math.IsNaN(math.Float64frombits(wantBits)) && math.IsNaN(math.Float64frombits(gotBits)) {
						continue
					}
					if wantBits != gotBits {
						t.Fatalf("%s[%d] request=%s\nGo:    %s\nBlood: %s",
							label, i, string(requests[i]), string(want[i].Value), string(got[i].Value))
					}
					continue
				}
			}
		}
		if !reflect.DeepEqual(wantVal, gotVal) {
			t.Fatalf("%s[%d] request=%s\nGo:    %s\nBlood: %s",
				label, i, string(requests[i]), string(want[i].Value), string(got[i].Value))
		}
	}
}

func comparePkg(t *testing.T, label, pkgRel, pkgName, dispatch string, requests [][]byte) {
	t.Helper()
	wantLines := runGoRef(t, pkgRel, pkgName, dispatch, requests)
	want := make([]probeReply, len(wantLines))
	for i, raw := range wantLines {
		if err := json.Unmarshal(raw, &want[i]); err != nil {
			t.Fatalf("%s: decode Go reply %s: %v", label, string(raw), err)
		}
	}
	got := runProbeRaw(t, requests)
	compareReplies(t, label, requests, want, got)
}

func mustJSONLine(t *testing.T, fn string, args map[string]any) []byte {
	t.Helper()
	return encodeRequest(t, fn, args)
}

func formatReq(i int, line []byte) string {
	return fmt.Sprintf("case %d: %s", i, string(line))
}
