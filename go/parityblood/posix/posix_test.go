//go:build parityblood

package posixparity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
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
		return "", fmt.Errorf("no BLOOD_BIN, no blood in PATH, and %s: %w", candidate, err)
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
			return "", fmt.Errorf("repository root not found")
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
	tmp, err := os.MkdirTemp("", "posix-parity-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin := filepath.Join(tmp, "posix-probe")
	build := exec.Command(blood, "build", "probes/posix.blood", "-o", bin)
	build.Dir = filepath.Join(root, "blood", "cave")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "blood build probe: %v\n%s\n", err, out)
		_ = os.RemoveAll(tmp)
		os.Exit(1)
	}
	probeBin = bin
	code := m.Run()
	_ = os.RemoveAll(tmp)
	os.Exit(code)
}

type probeReply struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func replyRequest(fn string, args map[string]any) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	return map[string]any{"fn": fn, "args": args}
}

func runProbe(t *testing.T, reqs []map[string]any) []probeReply {
	t.Helper()
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	enc.SetEscapeHTML(false)
	for _, r := range reqs {
		if err := enc.Encode(r); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	cmd := exec.Command(probeBin)
	cmd.Stdin = bytes.NewReader(in.Bytes())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run probe: %v\nstderr:\n%s", err, stderr.String())
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != len(reqs) {
		t.Fatalf("probe returned %d lines, want %d\nstdout:\n%s\nstderr:\n%s", len(lines), len(reqs), stdout.String(), stderr.String())
	}
	replies := make([]probeReply, 0, len(reqs))
	for _, line := range lines {
		var r probeReply
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("decode probe reply %q: %v", line, err)
		}
		if !r.OK {
			t.Fatalf("probe call failed: %s", r.Error)
		}
		replies = append(replies, r)
	}
	return replies
}

func runProbeOne(t *testing.T, fn string, args map[string]any) json.RawMessage {
	t.Helper()
	return runProbe(t, []map[string]any{replyRequest(fn, args)})[0].Result
}

func decodeValue(t *testing.T, raw json.RawMessage, into any) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}

func optText(v *uint32) string {
	if v == nil {
		return "nil"
	}
	return fmt.Sprintf("%d", *v)
}

func ownerOf(t *testing.T, path string) (uint32, bool) {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, false
	}
	return st.Uid, true
}

func lownerOf(t *testing.T, path string) (uint32, bool) {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return 0, false
	}
	return st.Uid, true
}

func TestUidParity(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	odd := filepath.Join(dir, "héllo 😀\uFEFF\r\n")
	if err := os.WriteFile(plain, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(odd, []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "dirlink")
	if err := os.Symlink("/", link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	dangling := filepath.Join(dir, "dangling")
	if err := os.Symlink(filepath.Join(dir, "gone"), dangling); err != nil {
		t.Skipf("symlink: %v", err)
	}

	paths := []string{plain, odd, "/", "/tmp", link, dangling, filepath.Join(dir, "missing")}
	reqs := []map[string]any{replyRequest("current_uid", nil)}
	for _, p := range paths {
		reqs = append(reqs, replyRequest("owner_uid", map[string]any{"path": p}))
		reqs = append(reqs, replyRequest("owner_uid_nofollow", map[string]any{"path": p}))
		reqs = append(reqs, replyRequest("fd_owner_uid", map[string]any{"path": p}))
	}
	replies := runProbe(t, reqs)
	var uid uint32
	decodeValue(t, replies[0].Result, &uid)
	if uid != uint32(os.Getuid()) {
		t.Fatalf("current_uid = %d, want %d", uid, os.Getuid())
	}
	for i, p := range paths {
		var follow *uint32
		var nofollow *uint32
		var fd *uint32
		decodeValue(t, replies[1+i*3].Result, &follow)
		decodeValue(t, replies[2+i*3].Result, &nofollow)
		decodeValue(t, replies[3+i*3].Result, &fd)

		wantFollow, okFollow := ownerOf(t, p)
		if okFollow != (follow != nil) || (okFollow && wantFollow != *follow) {
			t.Fatalf("owner_uid(%q) = %s, want %v (ok=%v)", p, optText(follow), wantFollow, okFollow)
		}
		wantNoFollow, okNoFollow := lownerOf(t, p)
		if okNoFollow != (nofollow != nil) || (okNoFollow && wantNoFollow != *nofollow) {
			t.Fatalf("owner_uid_nofollow(%q) = %s, want %v (ok=%v)", p, optText(nofollow), wantNoFollow, okNoFollow)
		}
		// fd_owner_uid only succeeds when the path opens read-only.
		file, err := os.Open(p)
		if err == nil {
			wantFd, _ := ownerOf(t, p)
			file.Close()
			if fd == nil || *fd != wantFd {
				t.Fatalf("fd_owner_uid(%q) = %s, want %v", p, optText(fd), wantFd)
			}
		} else if fd != nil {
			t.Fatalf("fd_owner_uid(%q) = %s, want nil (open failed)", p, optText(fd))
		}
	}
}

func TestAccessParity(t *testing.T) {
	dir := t.TempDir()
	readable := filepath.Join(dir, "readable")
	executable := filepath.Join(dir, "executable")
	for _, f := range []string{readable, executable} {
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(readable, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(executable, 0o755); err != nil {
		t.Fatal(err)
	}
	type ac struct {
		path string
		mode int
	}
	cases := []ac{
		{readable, 0}, {readable, 1}, {readable, 2}, {readable, 4}, {readable, 5},
		{executable, 1}, {executable, 5}, {dir, 1}, {dir, 2},
		{filepath.Join(dir, "missing"), 0}, {"/", 1}, {"/", 2},
	}
	reqs := make([]map[string]any, 0, len(cases))
	for _, c := range cases {
		reqs = append(reqs, replyRequest("access", map[string]any{"path": c.path, "mode": c.mode}))
	}
	replies := runProbe(t, reqs)
	for i, c := range cases {
		var got bool
		decodeValue(t, replies[i].Result, &got)
		want := syscall.Access(c.path, uint32(c.mode)) == nil
		if got != want {
			t.Fatalf("access(%q, %d) = %v, want %v", c.path, c.mode, got, want)
		}
	}
}

func modeOf(t *testing.T, path string) uint32 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return uint32(info.Mode().Perm())
}

func TestMkdirAllModeParity(t *testing.T) {
	root := t.TempDir()
	for _, mode := range []uint32{0o700, 0o755, 0o777, 0o750} {
		base := filepath.Join(root, fmt.Sprintf("m%o", mode))
		goPath := filepath.Join(base, "go", "a", "b")
		bloodPath := filepath.Join(base, "blood", "a", "b")
		if err := os.MkdirAll(goPath, os.FileMode(mode)); err != nil {
			t.Fatal(err)
		}
		var got bool
		decodeValue(t, runProbeOne(t, "mkdir_all", map[string]any{"path": bloodPath, "mode": mode}), &got)
		if !got {
			t.Fatalf("mkdir_all(%q, %o) failed", bloodPath, mode)
		}
		goBase := filepath.Join(base, "go")
		bloodBase := filepath.Join(base, "blood")
		for _, rel := range []string{"a", "a/b"} {
			want := modeOf(t, filepath.Join(goBase, rel))
			gotMode := modeOf(t, filepath.Join(bloodBase, rel))
			if gotMode != want {
				t.Fatalf("mode %o: %s = %o, want %o", mode, rel, gotMode, want)
			}
		}
		// Existing directory: success and mode untouched.
		var again bool
		decodeValue(t, runProbeOne(t, "mkdir_all", map[string]any{"path": bloodPath, "mode": 0o700}), &again)
		if !again || modeOf(t, bloodPath) != modeOf(t, goPath) {
			t.Fatalf("existing dir mode changed: %o vs %o", modeOf(t, bloodPath), modeOf(t, goPath))
		}
	}
	// A file in the way fails, like os.MkdirAll.
	blocked := filepath.Join(root, "blocked")
	if err := os.WriteFile(blocked, []byte("f"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got bool
	decodeValue(t, runProbeOne(t, "mkdir_all", map[string]any{"path": filepath.Join(blocked, "sub"), "mode": 0o700}), &got)
	if got {
		t.Fatalf("mkdir_all through a file unexpectedly succeeded")
	}
}
