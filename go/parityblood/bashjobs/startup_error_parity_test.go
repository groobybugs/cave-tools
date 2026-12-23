//go:build parityblood

package bashjobsparity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type startErrCase struct {
	name  string
	setup func(t *testing.T, base string) string
	want  string
}

func TestStartMkdirErrorParity(t *testing.T) {
	cases := []startErrCase{
		{
			name: "parent-file",
			setup: func(t *testing.T, base string) string {
				t.Helper()
				blocker := filepath.Join(base, "blocker")
				if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(blocker, "data")
			},
			want: "Failed to start background job: mkdir <SIDE>/blocker: not a directory",
		},
		{
			name: "deep-parent-file",
			setup: func(t *testing.T, base string) string {
				t.Helper()
				dir := filepath.Join(base, "deep")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				blocker := filepath.Join(dir, "blocker")
				if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(blocker, "x", "y", "data")
			},
			want: "Failed to start background job: mkdir <SIDE>/deep/blocker: not a directory",
		},
		{
			name: "data-file",
			setup: func(t *testing.T, base string) string {
				t.Helper()
				data := filepath.Join(base, "data")
				if err := os.RemoveAll(data); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(data, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				return data
			},
			want: "Failed to start background job: mkdir <SIDE>/data: not a directory",
		},
		{
			name: "jobs-file",
			setup: func(t *testing.T, base string) string {
				t.Helper()
				data := filepath.Join(base, "data")
				if err := os.MkdirAll(data, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(data, "jobs"), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				return data
			},
			want: "Failed to start background job: mkdir <SIDE>/data/jobs: not a directory",
		},
		{
			name: "perm-denied-parent",
			setup: func(t *testing.T, base string) string {
				t.Helper()
				perm := filepath.Join(base, "perm")
				if err := os.MkdirAll(perm, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(perm, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(perm, 0o700) })
				return filepath.Join(perm, "data")
			},
			want: "Failed to start background job: mkdir <SIDE>/perm/data: permission denied",
		},
		{
			name: "perm-denied-data-dir",
			setup: func(t *testing.T, base string) string {
				t.Helper()
				data := filepath.Join(base, "data")
				if err := os.MkdirAll(data, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(data, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(data, 0o700) })
				return data
			},
			want: "Failed to start background job: mkdir <SIDE>/data/jobs: permission denied",
		},
		{
			name: "dangling-symlink-data",
			setup: func(t *testing.T, base string) string {
				t.Helper()
				link := filepath.Join(base, "data")
				if err := os.RemoveAll(link); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(base, "missing-target"), link); err != nil {
					t.Fatal(err)
				}
				return link
			},
			want: "Failed to start background job: mkdir <SIDE>/data: file exists",
		},
		{
			name: "dangling-symlink-jobs",
			setup: func(t *testing.T, base string) string {
				t.Helper()
				data := filepath.Join(base, "data")
				if err := os.MkdirAll(data, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(base, "missing-target"), filepath.Join(data, "jobs")); err != nil {
					t.Fatal(err)
				}
				return data
			},
			want: "Failed to start background job: mkdir <SIDE>/data/jobs: file exists",
		},
		{
			name: "symlink-to-file",
			setup: func(t *testing.T, base string) string {
				t.Helper()
				target := filepath.Join(base, "target")
				if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				link := filepath.Join(base, "link")
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(link, "data")
			},
			want: "Failed to start background job: mkdir <SIDE>/link: not a directory",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newSideDirs(t, "startup-err-"+tc.name)
			goBase := filepath.Dir(d.home)
			bloodBase := filepath.Dir(d.bloodHome)
			d.data = tc.setup(t, goBase)
			d.bloodData = tc.setup(t, bloodBase)
			reqs := []map[string]any{req("handle_start", map[string]any{"command": "true", "description": "d"})}
			goResps, bloodResps := runBoth(t, d, reqs)
			if len(goResps) != 1 || len(bloodResps) != 1 {
				t.Fatalf("unexpected response counts go=%d blood=%d", len(goResps), len(bloodResps))
			}
			if !goResps[0].Ok || !bloodResps[0].Ok {
				t.Fatalf("probe error go=%q blood=%q", goResps[0].Error, bloodResps[0].Error)
			}
			goText := resultText(t, goResps[0].Result)
			bloodText := resultText(t, bloodResps[0].Result)
			goText = strings.ReplaceAll(goText, goBase, "<SIDE>")
			bloodText = strings.ReplaceAll(bloodText, bloodBase, "<SIDE>")
			if !resultIsError(t, goResps[0].Result) || !resultIsError(t, bloodResps[0].Result) {
				t.Fatalf("mkdir failure must be error result: go=%q blood=%q", goText, bloodText)
			}
			if goText != bloodText {
				t.Fatalf("mkdir error mismatch:\n go:   %q\n blood: %q", goText, bloodText)
			}
			if goText != tc.want {
				t.Fatalf("mkdir error = %q, want %q", goText, tc.want)
			}
			// Compare the full JSON envelopes after side-base normalization.
			goRaw := strings.ReplaceAll(string(goResps[0].Result), goBase, "<SIDE>")
			bloodRaw := strings.ReplaceAll(string(bloodResps[0].Result), bloodBase, "<SIDE>")
			if canonical(t, []byte(goRaw)) != canonical(t, []byte(bloodRaw)) {
				t.Fatalf("full result JSON mismatch:\n go:   %s\n blood: %s", goRaw, bloodRaw)
			}
		})
	}
}
