//go:build parityblood

package mutationparity

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

var probeBin string

func findBlood() (string, error) {
	if v := os.Getenv("BLOOD_BIN"); v != "" {
		return v, nil
	}
	if v, err := exec.LookPath("blood"); err == nil {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(home, ".local", "blood", "blood")
	if _, err := os.Stat(candidate); err != nil {
		return "", fmt.Errorf("blood compiler not found: %w", err)
	}
	return candidate, nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "blood", "cave", "package.blood")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("repository root not found")
		}
		dir = parent
	}
}

func TestMain(m *testing.M) {
	blood, err := findBlood()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tmp, err := os.MkdirTemp("", "mutation-parity-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin := filepath.Join(tmp, "mutation-probe")
	build := exec.Command(blood, "build", "probes/mutation.blood", "-o", bin)
	build.Dir = filepath.Join(root, "blood", "cave")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probe: %v\n%s", err, out)
		_ = os.RemoveAll(tmp)
		os.Exit(1)
	}
	probeBin = bin
	code := m.Run()
	_ = os.RemoveAll(tmp)
	os.Exit(code)
}

type probeProc struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Scanner
	done chan error
}

type probeError string

func (e probeError) Error() string { return string(e) }

func setEnv(environ []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+value)
}

func startProbe(t *testing.T) *probeProc {
	t.Helper()
	home := t.TempDir()
	cfg := t.TempDir()
	data := t.TempDir()
	cmd := exec.Command(probeBin)
	env := os.Environ()
	env = setEnv(env, "HOME", home)
	env = setEnv(env, "CLAUDE_CONFIG_DIR", cfg)
	env = setEnv(env, "CAVE_TOOLS_DATA_DIR", data)
	env = setEnv(env, "CAVE_TOOLS_DAEMON", "0")
	cmd.Env = env
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start probe: %v", err)
	}
	scanner := bufio.NewScanner(outPipe)
	scanner.Buffer(make([]byte, 256*1024), 64*1024*1024)
	p := &probeProc{cmd: cmd, in: in, out: scanner, done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = p.in.Close()
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	})
	return p
}

func (p *probeProc) call(t *testing.T, fn string, args map[string]any) (json.RawMessage, error) {
	t.Helper()
	req := map[string]any{"fn": fn, "args": args}
	line, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal %s: %v", fn, err)
	}
	line = append(line, '\n')
	if _, err := p.in.Write(line); err != nil {
		t.Fatalf("write probe %s: %v", fn, err)
	}
	if !p.out.Scan() {
		t.Fatalf("probe %s produced no line: %v", fn, p.out.Err())
	}
	var env struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := json.Unmarshal(p.out.Bytes(), &env); err != nil {
		t.Fatalf("decode probe %s response %q: %v", fn, p.out.Bytes(), err)
	}
	if !env.OK {
		return nil, probeError(env.Error)
	}
	return env.Result, nil
}

func mustString(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("decode string %s: %v", raw, err)
	}
	return s
}

func mustBool(t *testing.T, raw json.RawMessage) bool {
	t.Helper()
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatalf("decode bool %s: %v", raw, err)
	}
	return b
}

func mustInt64(t *testing.T, raw json.RawMessage) int64 {
	t.Helper()
	var v int64
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode int %s: %v", raw, err)
	}
	return v
}

type targetJSON struct {
	Canonical string `json:"canonical"`
	Existed   bool   `json:"existed"`
}

func mustTarget(t *testing.T, raw json.RawMessage) targetJSON {
	t.Helper()
	var v targetJSON
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode target %s: %v", raw, err)
	}
	return v
}

type snapshotJSON struct {
	Hash    string `json:"hash"`
	Content string `json:"content"`
	Bytes   int64  `json:"bytes"`
}

func mustSnapshot(t *testing.T, raw json.RawMessage) *snapshotJSON {
	t.Helper()
	if string(raw) == "null" {
		return nil
	}
	var v snapshotJSON
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode snapshot %s: %v", raw, err)
	}
	return &v
}

func goCtx(cwd string, env map[string]string) context.Context {
	if env == nil {
		env = map[string]string{}
	}
	call := &runtime.CallContext{SessionID: "parity", Cwd: cwd, Env: env, ClientID: "parity"}
	return runtime.RunWithContext(context.Background(), call, func(c context.Context) context.Context { return c })
}

func ctxArg(cwd string, env map[string]string) map[string]any {
	if env == nil {
		env = map[string]string{}
	}
	return map[string]any{
		"session_id": "parity",
		"cwd":        cwd,
		"env":        env,
		"client_id":  "parity",
		"has_call":   true,
	}
}

func compareErr(t *testing.T, label string, goErr error, probeRes json.RawMessage, probeErr error) {
	t.Helper()
	if goErr != nil {
		if probeErr == nil {
			t.Fatalf("%s: Go error %q, probe succeeded with %s", label, goErr.Error(), probeRes)
		}
		if goErr.Error() != probeErr.Error() {
			t.Fatalf("%s: error mismatch\nGo:    %q\nBlood: %q", label, goErr.Error(), probeErr.Error())
		}
		return
	}
	if probeErr != nil {
		t.Fatalf("%s: Go succeeded, probe error %q", label, probeErr.Error())
	}
}

type treeEntry struct {
	Kind string
	Perm fs.FileMode
	Data string
	Link string
}

func snapshotTree(t *testing.T, root string) map[string]treeEntry {
	t.Helper()
	out := map[string]treeEntry{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		entry := treeEntry{Perm: info.Mode().Perm()}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			entry.Kind = "symlink"
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			entry.Link = link
		case info.IsDir():
			entry.Kind = "dir"
		default:
			entry.Kind = "file"
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			entry.Data = string(data)
		}
		out[rel] = entry
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return out
}

func compareTrees(t *testing.T, label, goRoot, bloodRoot string, normalize func(string) string) {
	t.Helper()
	goTree := snapshotTree(t, goRoot)
	bloodTree := snapshotTree(t, bloodRoot)
	if normalize == nil {
		normalize = func(s string) string { return s }
	}
	norm := func(m map[string]treeEntry) map[string]treeEntry {
		out := map[string]treeEntry{}
		for k, v := range m {
			out[normalize(k)] = v
		}
		return out
	}
	gn := norm(goTree)
	bn := norm(bloodTree)
	if !reflect.DeepEqual(gn, bn) {
		t.Fatalf("%s: file trees differ\nGo:    %#v\nBlood: %#v", label, gn, bn)
	}
}

func inodeOf(t *testing.T, path string) (uint64, bool) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, false
		}
		t.Fatalf("inode lstat %s: %v", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Ino, true
}
