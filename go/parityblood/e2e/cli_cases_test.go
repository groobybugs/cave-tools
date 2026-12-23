//go:build parityblood

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// allToolNames is the tools/list order shared by both implementations.
var allToolNames = []string{
	"cave__read",
	"cave__bash",
	"cave__bash_start",
	"cave__bash_status",
	"cave__bash_stop",
	"cave__grep",
	"cave__find",
	"cave__ls",
	"cave__write",
	"cave__invalidate",
	"cave__edit",
	"cave__apply_patch",
	"cave__websearch",
	"cave__webfetch",
	"cave__compress",
	"cave__status",
	"cave__configure",
}

func shortToolName(name string) string {
	return strings.TrimPrefix(name, "cave__")
}

func numberLines(start, end int) string {
	var builder strings.Builder
	for value := start; value <= end; value++ {
		fmt.Fprintf(&builder, "%d\n", value)
	}
	return builder.String()
}

// fakeRtkFixture installs a POSIX fake rtk that implements --version, rewrite
// and gain -f json. No node is used.
func fakeRtkFixture() fixtureSpec {
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then printf 'rtk-fake 0\n'; exit 0; fi
if [ "$1" = "rewrite" ]; then
  shift
  case "$*" in
    "echo rewrite-me") printf 'echo rewritten-by-rtk\n'; exit 0 ;;
    "echo same") printf 'echo same\n'; exit 0 ;;
    *) exit 1 ;;
  esac
fi
if [ "$1" = "gain" ]; then
  printf '{"summary":{"total_commands":10,"total_input":100,"total_output":40,"total_saved":60,"avg_savings_pct":60,"total_time_ms":900,"avg_time_ms":90}}\n'
  exit 0
fi
exit 1
`
	return fixtureWith(map[string]fixtureFile{
		"bin/rtk": {Content: script, Mode: 0o755},
	})
}

// cliCases is the durable CLI acceptance table, ported from go/parity plus
// commands go/parity missed.
func cliCases(t *testing.T) []cliCase {
	distDir := fakeDistDir
	fakeRtk := fakeRtkFixture()
	fakeBins := fixtureWith(map[string]fixtureFile{
		"bin/rg": {Content: "#!/bin/sh\nexit 0\n", Mode: 0o755},
		"bin/fd": {Content: "#!/bin/sh\nexit 0\n", Mode: 0o755},
	})
	withExistingClaude := fixtureWith(map[string]fixtureFile{
		"CLAUDE.md": {Content: "keep me\n"},
		"AGENTS.md": {Content: "keep agents\n"},
	})
	rtkPath := "bin" + string(os.PathListSeparator) + os.Getenv("PATH")
	return []cliCase{
		// top-level dispatch, including commands go/parity did not pin.
		{name: "cli.version", steps: []cliStep{{args: []string{"--version"}}}},
		{name: "cli.help", steps: []cliStep{{args: []string{"help"}}}},
		{name: "cli.dash-help", steps: []cliStep{{args: []string{"--help"}}}},
		{name: "cli.h", steps: []cliStep{{args: []string{"-h"}}}},
		{name: "cli.help-read", steps: []cliStep{{args: []string{"help", "read"}}}},
		{name: "cli.help-bash", steps: []cliStep{{args: []string{"help", "bash"}}}},
		{name: "cli.help-unknown", steps: []cliStep{{args: []string{"help", "bogus"}}}},
		{name: "cli.bench", steps: []cliStep{{args: []string{"bench"}}}},
		{name: "cli.doctor", steps: []cliStep{{args: []string{"doctor"}}}},
		{name: "cli.doctor-json", steps: []cliStep{{args: []string{"doctor", "--json"}}}},
		{name: "cli.bogus", steps: []cliStep{{args: []string{"bogus"}}}},
		{name: "cli.tool-no-name", steps: []cliStep{{args: []string{"tool"}}}},
		{name: "cli.tool-unknown", steps: []cliStep{{args: []string{"tool", "bogus"}}}},
		{name: "cli.unknown-flag", steps: []cliStep{{args: []string{"read", "note.txt", "--bogus"}}}},

		// status / statusline
		{name: "status.empty", acceptSearchLine: true, steps: []cliStep{{args: []string{"status"}, env: map[string]string{"CAVE_TOOLS_ASCII": "1"}}}},
		{name: "status.verbose", acceptSearchLine: true, normalize: normalizeStatusClock, steps: []cliStep{{args: []string{"status", "--verbose"}, env: map[string]string{"CAVE_TOOLS_ASCII": "1"}}}},
		{name: "status.short-v", acceptSearchLine: true, normalize: normalizeStatusClock, steps: []cliStep{{args: []string{"status", "-v"}, env: map[string]string{"CAVE_TOOLS_ASCII": "1"}}}},
		{name: "status.utf8", acceptSearchLine: true, normalize: normalizeStatusClock, steps: []cliStep{{args: []string{"status"}}}},
		{name: "status.emit-statusline", steps: []cliStep{{args: []string{"status", "--emit-statusline"}, env: map[string]string{"CAVE_TOOLS_ASCII": "1"}}}},
		{name: "status.tool-command", acceptSearchLine: true, normalize: normalizeStatusClock, steps: []cliStep{{args: []string{"tool", "status"}}}},
		{name: "status.seeded-verbose", acceptSearchLine: true, normalize: normalizeStatusClock, steps: []cliStep{{setup: seedSession, args: []string{"status", "--verbose"}, env: map[string]string{"CAVE_TOOLS_ASCII": "1"}}}},
		{name: "status.seeded-plain", acceptSearchLine: true, normalize: normalizeStatusClock, steps: []cliStep{{setup: seedSession, args: []string{"status"}, env: map[string]string{"CAVE_TOOLS_ASCII": "1"}}}},
		{name: "status.fake-rtk", acceptSearchLine: true, fixture: fakeRtk, steps: []cliStep{{args: []string{"status"}, env: map[string]string{"CAVE_TOOLS_ASCII": "1", "CAVE_TOOLS_STATUS_RTK": "1", "PATH": rtkPath}}}},
		{name: "configure.set-budget-then-status", normalize: normalizeStatusClock, acceptSearchLine: true, steps: []cliStep{
			{args: []string{"configure", "--action", "set_budget", "--tool_name", "read", "--max_lines", "17.5", "--max_chars", "0b11"}},
			{args: []string{"status", "--verbose"}, env: map[string]string{"CAVE_TOOLS_ASCII": "1"}},
		}},
		{name: "configure.set-budget-all-flags", steps: []cliStep{
			{args: []string{"configure", "--action", "set_budget", "--tool_name", "bash", "--max_lines", "20", "--head_lines", "7", "--tail_lines", "8", "--max_chars", "99"}},
		}},
		{name: "configure.reset-cache", steps: []cliStep{{args: []string{"configure", "--action", "reset_cache"}}}},
		{name: "configure.reset-stats", steps: []cliStep{{args: []string{"configure", "--action", "reset_stats"}}}},
		{name: "configure.bad-action", steps: []cliStep{{args: []string{"configure", "--action", "nope"}}}},
		{name: "configure.missing-action", steps: []cliStep{{args: []string{"configure"}}}},
		{name: "configure.tool-command", steps: []cliStep{{args: []string{"tool", "configure", "--action", "reset_cache"}}}},

		// init / install-agent / bins
		{name: "init.fresh", steps: []cliStep{{args: []string{"init"}}}},
		{name: "init.existing", fixture: withExistingClaude, steps: []cliStep{{args: []string{"init"}}}},
		{name: "install-agent.fresh", steps: []cliStep{{args: []string{"install-agent"}}}},
		{name: "install-agent.existing", fixture: withExistingClaude, steps: []cliStep{{args: []string{"install-agent"}}}},
		{
			name:         "bins.fake-binaries",
			fixture:      fakeBins,
			candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"},
			steps: []cliStep{{
				args: []string{"bins"},
				env:  map[string]string{"PATH": "bin" + string(os.PathListSeparator) + os.Getenv("PATH")},
			}},
		},
		{name: "cli.daemon-status-not-running", normalize: normalizeDaemonKey, steps: []cliStep{{args: []string{"daemon", "status"}, env: map[string]string{"CAVE_TOOLS_GO_DIST_DIR": distDir}}}},
		{name: "cli.daemon-default-status", normalize: normalizeDaemonKey, steps: []cliStep{{args: []string{"daemon"}, env: map[string]string{"CAVE_TOOLS_GO_DIST_DIR": distDir}}}},
		{name: "cli.daemon-stop-not-running", normalize: normalizeDaemonKey, steps: []cliStep{{args: []string{"daemon", "stop"}, env: map[string]string{"CAVE_TOOLS_GO_DIST_DIR": distDir}}}},
		{name: "cli.daemon-usage", steps: []cliStep{{args: []string{"daemon", "bogus"}}}},

		// jobs (seeded deterministic rows)
		{name: "jobs.empty", steps: []cliStep{{args: []string{"jobs"}}}},
		{name: "jobs.seeded", steps: []cliStep{{setup: seedTwoJobs, args: []string{"jobs"}}}},
		{name: "jobs.log", steps: []cliStep{{setup: seedTwoJobs, args: []string{"jobs", "log", "jobfixed", "2"}}}},
		{name: "jobs.log-default", steps: []cliStep{{setup: seedTwoJobs, args: []string{"jobs", "log", "jobfixed"}}}},
		{name: "jobs.log-invalid-number", steps: []cliStep{{setup: seedTwoJobs, args: []string{"jobs", "log", "jobfixed", "abc"}}}},
		{name: "jobs.log-usage", steps: []cliStep{{args: []string{"jobs", "log"}}}},
		{name: "jobs.log-unknown", steps: []cliStep{{args: []string{"jobs", "log", "nope"}}}},
		{name: "jobs.kill-finished", steps: []cliStep{{setup: seedJob, args: []string{"jobs", "kill", "jobfixed"}}}},
		{name: "jobs.kill-finished-signal", steps: []cliStep{{setup: seedJob, args: []string{"jobs", "kill", "jobfixed", "SIGKILL"}}}},
		{name: "jobs.kill-usage", steps: []cliStep{{args: []string{"jobs", "kill"}}}},
		{name: "jobs.kill-unknown", steps: []cliStep{{args: []string{"jobs", "kill", "nope"}}}},

		// errors (seeded + live)
		{
			name:   "errors.seeded-aggregate",
			verify: verifyToolErrorCount(3),
			steps: []cliStep{{setup: func(t *testing.T, s *side) {
				seedToolErrors(t, s, fixedToolErrorRows())
			}, args: []string{"errors"}}},
		},
		{
			name:   "errors.seeded-limit",
			verify: verifyToolErrorCount(3),
			steps: []cliStep{{setup: func(t *testing.T, s *side) {
				seedToolErrors(t, s, fixedToolErrorRows())
			}, args: []string{"errors", "--limit", "1"}}},
		},
		{name: "errors.empty", steps: []cliStep{{args: []string{"errors"}}}},
		{name: "errors.bad-limit", steps: []cliStep{{args: []string{"errors", "--limit", "0"}}}},
		{name: "errors.float-limit", steps: []cliStep{{args: []string{"errors", "--limit", "1.5"}}}},
		{name: "errors.unknown-flag", steps: []cliStep{{args: []string{"errors", "--bogus"}}}},

		// read
		{name: "read.text", steps: []cliStep{{args: []string{"read", "note.txt", "--limit", "2"}}}},
		{name: "read.offset-numbered", steps: []cliStep{{args: []string{"read", "lines.txt", "--offset", "2", "--limit", "2", "--line_numbers"}}}},
		{name: "read.signatures", steps: []cliStep{{args: []string{"read", "code.ts", "--mode", "signatures"}}}},
		{name: "read.aggressive", steps: []cliStep{{args: []string{"read", "code.ts", "--mode", "aggressive"}}}},
		{name: "read.directory", steps: []cliStep{{args: []string{"read", "sub", "--limit", "2"}}}},
		{name: "read.empty-file", steps: []cliStep{{args: []string{"read", "empty.txt"}}}},
		{name: "read.crlf", steps: []cliStep{{args: []string{"read", "crlf.txt"}}}},
		{name: "read.nonl", steps: []cliStep{{args: []string{"read", "nonl.txt"}}}},
		{name: "read.unicode", steps: []cliStep{{args: []string{"read", "unicode.txt"}}}},
		{name: "read.missing-empty-dir", steps: []cliStep{{args: []string{"read", "emptydir/nope.txt"}}}},
		{name: "read.missing-single-suggestion", steps: []cliStep{{args: []string{"read", "nope-note.txt"}}}},
		{name: "read.missing-multi-suggestion-order", steps: []cliStep{{args: []string{"read", ".txt"}}}},
		{name: "read.image", steps: []cliStep{{args: []string{"read", "img.png"}}}},
		{name: "read.pdf", steps: []cliStep{{args: []string{"read", "doc.pdf"}}}},
		{name: "read.binary", steps: []cliStep{{args: []string{"read", "binary.bin"}}}},
		{name: "read.stdin-path", steps: []cliStep{{args: []string{"read", "-", "--limit", "1"}, stdin: "note.txt"}}},
		{name: "read.only-one-stdin-value", steps: []cliStep{{args: []string{"read", "-", "--offset", "-"}, stdin: "note.txt"}}},
		{name: "read.dashdash", steps: []cliStep{{args: []string{"read", "--", "note.txt"}}}},
		{name: "read.bad-number", steps: []cliStep{{args: []string{"read", "note.txt", "--limit", "abc"}}}},
		{name: "read.hex-number", steps: []cliStep{{args: []string{"read", "note.txt", "--limit", "0x2"}}}},
		{name: "read.exponent-number", steps: []cliStep{{args: []string{"read", "note.txt", "--limit", "1e1"}}}},
		{name: "read.infinity-number", steps: []cliStep{{args: []string{"read", "note.txt", "--limit", "Infinity"}}}},
		{name: "read.empty-number", steps: []cliStep{{args: []string{"read", "note.txt", "--limit", ""}}}},
		{name: "read.force-eq", steps: []cliStep{{args: []string{"read", "note.txt", "--force=true"}}}},
		{name: "read.force-space-false", steps: []cliStep{{args: []string{"read", "note.txt", "--force", "false"}}}},
		{name: "read.session-flag", steps: []cliStep{{args: []string{"read", "note.txt", "--limit", "2", "--session", "abc"}}}},
		{name: "read.help-flag", steps: []cliStep{{args: []string{"read", "--help"}}}},
		{name: "read.missing-value", steps: []cliStep{{args: []string{"read", "note.txt", "--limit"}}}},
		{name: "read.usage-error", steps: []cliStep{{args: []string{"read"}}}},

		// bash + fake rtk rewriting
		{name: "bash.basic", steps: []cliStep{{args: []string{"bash", "echo hi"}}}},
		{name: "bash.exit-meta", steps: []cliStep{{args: []string{"bash", "printf out; printf err >&2; exit 3"}}}},
		{name: "bash.allow-failure", steps: []cliStep{{args: []string{"bash", "printf out; exit 3", "--allowFailure"}}}},
		{name: "bash.workdir", steps: []cliStep{{args: []string{"bash", "pwd", "--workdir", "sub"}}}},
		{name: "bash.workdir-missing", steps: []cliStep{{args: []string{"bash", "pwd", "--workdir", "nope"}}}},
		{name: "bash.redaction", steps: []cliStep{{args: []string{"bash", "echo token=ghp_abcdefghijklmnopqrstuvwxyz0123456789"}}}},
		{name: "bash.no-redaction", steps: []cliStep{{args: []string{"bash", "echo token=ghp_abcdefghijklmnopqrstuvwxyz0123456789", "--redact_secrets=false"}}}},
		{name: "bash.large-archive", steps: []cliStep{{args: []string{"bash", "seq 1 300"}}}},
		{name: "bash.signal", steps: []cliStep{{args: []string{"bash", "kill -TERM $$"}}}},
		{name: "bash.timeout", steps: []cliStep{{args: []string{"bash", "sleep 0.2; echo late", "--timeout", "50"}}}},
		{name: "bash.multi-args", steps: []cliStep{{args: []string{"bash", "echo", "a'b", "c d", "e$f"}}}},
		{name: "bash.empty-command", steps: []cliStep{{args: []string{"bash", ""}}}},
		{name: "bash.raw-env", steps: []cliStep{{args: []string{"bash", "seq 1 50"}, env: map[string]string{"CAVE_RAW": "1"}}}},
		{name: "bash.description-flag", steps: []cliStep{{args: []string{"bash", "echo desc", "--description", "five word summary"}}}},
		{name: "bash.bad-timeout", steps: []cliStep{{args: []string{"bash", "echo x", "--timeout", "abc"}}}},
		{name: "bash.rtk-rewrite", fixture: fakeRtk, steps: []cliStep{{args: []string{"bash", "echo rewrite-me"}, env: map[string]string{"PATH": rtkPath}}}},
		{name: "bash.rtk-already-wrapped", fixture: fakeRtk, steps: []cliStep{{args: []string{"bash", "rtk echo same"}, env: map[string]string{"PATH": rtkPath}}}},
		{name: "bash.rtk-passthrough", fixture: fakeRtk, steps: []cliStep{{args: []string{"bash", "echo unreachable"}, env: map[string]string{"PATH": rtkPath}}}},
		{name: "bash.rtk-double-wrap", fixture: fakeRtk, steps: []cliStep{{args: []string{"bash", "rtk echo CAVE_RTK_DOUBLEWRAP"}, env: map[string]string{"PATH": rtkPath}}}},
		{name: "bash.rtk-then-status", fixture: fakeRtk, acceptSearchLine: true, steps: []cliStep{
			{args: []string{"bash", "echo rewrite-me"}, env: map[string]string{"PATH": rtkPath}},
			{args: []string{"status", "--verbose"}, env: map[string]string{"PATH": rtkPath, "CAVE_TOOLS_ASCII": "1", "CAVE_TOOLS_STATUS_RTK": "1"}},
		}, normalize: normalizeStatusClock},
		{name: "bash.tool-command", steps: []cliStep{{args: []string{"tool", "bash", "echo explicit"}}}},

		// grep / find / ls
		{name: "grep.single-file", candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"}, steps: []cliStep{{args: []string{"grep", "needle", "sub/a.txt", "--limit", "3"}}}},
		{name: "grep.glob", candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"}, steps: []cliStep{{args: []string{"grep", "needle", ".", "--glob", "*.md"}}}},
		{name: "grep.ignore-case", candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"}, steps: []cliStep{{args: []string{"grep", "NEEDLE", "note.txt", "--ignoreCase"}}}},
		{name: "grep.literal", candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"}, steps: []cliStep{{args: []string{"grep", "beta token", "note.txt", "--literal"}}}},
		{name: "grep.context", candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"}, steps: []cliStep{{args: []string{"grep", "needle", "sub/a.txt", "--context", "1"}}}},
		{name: "grep.bad-regex", candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"}, steps: []cliStep{{args: []string{"grep", "[", "note.txt"}}}},
		{name: "grep.missing-path", candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"}, steps: []cliStep{{args: []string{"grep", "x", "nope"}}}},
		{name: "find.single", candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"}, steps: []cliStep{{args: []string{"find", "*.md", "sub"}}}},
		{name: "find.missing-dir", candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"}, steps: []cliStep{{args: []string{"find", "*.txt", "nope"}}}},
		{name: "find.hidden", candidateEnv: map[string]string{"CAVE_TOOLS_SEARCH": "external"}, steps: []cliStep{{args: []string{"find", ".*", "--hidden", "false"}}}},
		{name: "ls.dir", steps: []cliStep{{args: []string{"ls", "sub"}}}},
		{name: "ls.offset", steps: []cliStep{{args: []string{"ls", ".", "--offset", "2", "--limit", "2"}}}},
		{name: "ls.file", steps: []cliStep{{args: []string{"ls", "note.txt"}}}},
		{name: "ls.missing", steps: []cliStep{{args: []string{"ls", "nope"}}}},

		// write / invalidate
		{name: "write.new", steps: []cliStep{{args: []string{"write", "new.txt", "--content", "hello\nworld"}}}},
		{name: "write.unicode", steps: []cliStep{{args: []string{"write", "unicodé-新.txt", "--content", "café 日本"}}}},
		{name: "write.truncate", steps: []cliStep{{args: []string{"write", "note.txt", "--truncate"}}}},
		{name: "write.missing-content", steps: []cliStep{{args: []string{"write", "new.txt"}}}},
		{name: "write.nested", steps: []cliStep{{args: []string{"write", "sub/deep/new.txt", "--content", "x"}}}},
		{name: "write.tool-command", steps: []cliStep{{args: []string{"tool", "write", "explicit.txt", "--content", "x"}}}},
		{name: "invalidate.array", steps: []cliStep{{args: []string{"invalidate", `["note.txt","sub/a.txt","missing.txt"]`}}}},
		{name: "invalidate.string", steps: []cliStep{{args: []string{"invalidate", "note.txt"}}}},
		{name: "invalidate.mixed-array", steps: []cliStep{{args: []string{"invalidate", `["note.txt",2,null]`}}}},
		{name: "invalidate.bad-json", steps: []cliStep{{args: []string{"invalidate", "{}"}}}},
		{name: "invalidate.tool-command", steps: []cliStep{{args: []string{"tool", "invalidate", `["note.txt"]`}}}},

		// edit / apply_patch
		{name: "edit.replace", steps: []cliStep{{args: []string{"edit", "note.txt", "--old_string", "beta", "--new_string", "BETA"}}}},
		{name: "edit.replace-all", steps: []cliStep{{args: []string{"edit", "sub/a.txt", "--old_string", "needle", "--new_string", "NEEDLE", "--replace_all"}}}},
		{name: "edit.range", steps: []cliStep{{args: []string{"edit", "lines.txt", "--start_line", "2", "--end_line", "2", "--content", "line two"}}}},
		{name: "edit.delete", steps: []cliStep{{args: []string{"edit", "lines.txt", "--start_line", "2", "--end_line", "3", "--delete"}}}},
		{name: "edit.move", steps: []cliStep{{args: []string{"edit", "lines.txt", "--start_line", "1", "--end_line", "2", "--insert_before", "5"}}}},
		{name: "edit.batch", steps: []cliStep{{args: []string{"edit", "--edits", `[{"file_path":"note.txt","old_string":"alpha","new_string":"ALPHA"},{"file_path":"sub/a.txt","old_string":"needle","new_string":"NEEDLE","replace_all":true}]`}}}},
		{name: "edit.hash-fail", steps: []cliStep{{args: []string{"edit", "note.txt", "--old_string", "beta", "--new_string", "B", "--expected_hash", "deadbeefdeadbeef"}}}},
		{name: "edit.null-line", steps: []cliStep{{args: []string{"edit", "note.txt", "--start_line", "null", "--end_line", "1", "--content", "x"}}}},
		{name: "edit.empty-old", steps: []cliStep{{args: []string{"edit", "note.txt", "--old_string", "", "--new_string", "x"}}}},
		{name: "edit.batch-object", steps: []cliStep{{args: []string{"edit", "--edits", "{}"}}}},
		{name: "edit.help-flag", steps: []cliStep{{args: []string{"edit", "--help"}}}},
		{name: "edit.tool-command", steps: []cliStep{{args: []string{"tool", "edit", "note.txt", "--old_string", "alpha", "--new_string", "A"}}}},
		{name: "patch.add", steps: []cliStep{{args: []string{"apply_patch", "--patchText", "*** Begin Patch\n*** Add File: added.txt\n+hello\n*** End Patch"}}}},
		{name: "patch.update-delete", steps: []cliStep{{args: []string{"apply_patch", "--patchText", "*** Begin Patch\n*** Update File: note.txt\n@@\n-alpha\n+ALPHA\n*** Delete File: sub/b.md\n*** End Patch"}}}},
		{name: "patch.move", steps: []cliStep{{args: []string{"apply_patch", "--patchText", "*** Begin Patch\n*** Update File: note.txt\n*** Move to: moved.txt\n@@\n-alpha\n+ALPHA\n*** End Patch"}}}},
		{name: "patch.invalid", steps: []cliStep{{args: []string{"apply_patch", "--patchText", "not a patch"}}}},
		{name: "patch.help-flag", steps: []cliStep{{args: []string{"apply_patch", "--help"}}}},

		// compress
		{name: "compress.text", steps: []cliStep{{args: []string{"compress", "a a a a b b c", "--tool_name", "bash"}}}},
		{name: "compress.json", steps: []cliStep{{args: []string{"compress", `{"a":1,"b":[1,2,3]}`, "--structured"}}}},
		{name: "compress.xml", steps: []cliStep{{args: []string{"compress", "<root><a>1</a></root>", "--structured"}}}},
		{name: "compress.budget-read", steps: []cliStep{{args: []string{"compress", numberLines(1, 120), "--tool_name", "read"}}}},
		{name: "compress.empty", steps: []cliStep{
			{args: []string{"compress", ""}},
			{args: []string{"compress", "a a a a b"}},
		}},
		{name: "compress.bool-inline", steps: []cliStep{{args: []string{"compress", `{"a":1}`, "--structured=false"}}}},
		{name: "compress.expand-missing", steps: []cliStep{{args: []string{"compress", "x", "--action", "expand", "--archive_id", "deadbeef"}}}},
		{name: "compress.expand-seeded", steps: []cliStep{{setup: func(t *testing.T, s *side) {
			seedArchive(t, s, "archfixed", "printf archived", "line1\nline2\nline3\n")
		}, args: []string{"compress", "x", "--action", "expand", "--archive_id", "archfixed"}}}},
		{name: "compress.tool-command", steps: []cliStep{{args: []string{"tool", "compress", "a a b"}}}},

		// tool command wrappers / seeded job tool commands
		{name: "bash-status.seeded", steps: []cliStep{{setup: seedJob, args: []string{"bash_status", "jobfixed", "--tail_lines", "2"}}}},
		{name: "bash-status.empty", steps: []cliStep{{args: []string{"bash_status"}}}},
		{name: "bash-status.unknown", steps: []cliStep{{args: []string{"bash_status", "nope"}}}},
		{name: "bash-stop.finished", steps: []cliStep{{setup: seedJob, args: []string{"bash_stop", "jobfixed"}}}},
		{name: "bash-stop.unknown", steps: []cliStep{{args: []string{"bash_stop", "nope"}}}},
		{name: "bash-stop.bad-signal", steps: []cliStep{{args: []string{"bash_stop", "jobfixed", "--signal", "SIGBOGUS"}}}},

		// raw / filter
		{name: "raw.exit", steps: []cliStep{{args: []string{"raw", "printf out; printf err >&2; exit 7"}}}},
		{name: "raw.signal", steps: []cliStep{{args: []string{"raw", "kill -TERM $$"}}}},
		{name: "raw.stdin", steps: []cliStep{{args: []string{"raw", "cat"}, stdin: "piped\n"}}},
		{name: "raw.multi-args", steps: []cliStep{{args: []string{"raw", "echo", "a b"}}}},
		{name: "raw.dashdash", steps: []cliStep{{args: []string{"raw", "--", "echo", "hi"}}}},
		{name: "raw.usage", steps: []cliStep{{args: []string{"raw"}}}},
		{name: "filter.ok", steps: []cliStep{{args: []string{"filter", "--json"}, stdin: `{"command":"make","stdout":"ok\n","stderr":"token=ghp_abcdefghijklmnopqrstuvwxyz0123456789","exitCode":0}`}}},
		{name: "filter.invalid-json", steps: []cliStep{{args: []string{"filter", "--json"}, stdin: "not json"}}},
		{name: "filter.missing-fields", steps: []cliStep{{args: []string{"filter", "--json"}, stdin: `{"stdout":"x"}`}}},
		{name: "filter.no-json", steps: []cliStep{{args: []string{"filter"}, stdin: `{}`}}},
		{name: "filter.extra-arg", steps: []cliStep{{args: []string{"filter", "--json", "extra"}, stdin: `{}`}}},
		{name: "filter.session-flag", steps: []cliStep{{args: []string{"filter", "--json", "--session", "s1"}, stdin: `{"command":"make","stdout":"a\n","stderr":"","exitCode":0}`}}},
		{name: "filter.big-output", steps: []cliStep{{args: []string{"filter", "--json"}, stdin: `{"command":"seq","stdout":"` + strings.ReplaceAll(numberLines(1, 250), "\n", `\n`) + `","stderr":"","exitCode":0}`}}},

		// web validation / no-network paths
		{name: "websearch.missing-query", steps: []cliStep{{args: []string{"websearch"}}}},
		{name: "webfetch.missing-url", steps: []cliStep{{args: []string{"webfetch"}}}},
		{name: "webfetch.reject-file-scheme", steps: []cliStep{{args: []string{"webfetch", "file:///etc/hostname"}}}},
		{name: "webfetch.reject-ftp-scheme", steps: []cliStep{{args: []string{"webfetch", "ftp://127.0.0.1/x"}}}},
	}
}

// verifyToolErrorCount returns a verify hook asserting both sides persisted
// exactly want tool_errors rows.
func verifyToolErrorCount(want int64) func(t *testing.T, ref, cand *side) {
	return func(t *testing.T, ref, cand *side) {
		t.Helper()
		for label, s := range map[string]*side{"go": ref, "blood": cand} {
			if got := countToolErrorRows(t, s.data); got != want {
				t.Fatalf("%s persisted %d tool error rows, want %d", label, got, want)
			}
		}
	}
}

// TestCLICases runs the full CLI table against Go and Blood.
func TestCLICases(t *testing.T) {
	for _, testCase := range cliCases(t) {
		testCase := testCase
		runCase(t, groupPrefix("cli", testCase.name), func(t *testing.T) {
			runCLICase(t, testCase)
		})
	}
	// All 17 tools: `help <tool>` and explicit `tool <tool> --help`.
	for _, name := range allToolNames {
		name := name
		short := shortToolName(name)
		runCase(t, groupPrefix("cli", "help.tool."+short), func(t *testing.T) {
			runCLICase(t, cliCase{
				name:  "help-" + name,
				steps: []cliStep{{args: []string{"help", short}}},
			})
		})
		runCase(t, groupPrefix("cli", "help.explicit."+short), func(t *testing.T) {
			runCLICase(t, cliCase{
				name:  "explicit-help-" + name,
				steps: []cliStep{{args: []string{"tool", short, "--help"}}},
			})
		})
	}
}

// TestRawAndFilterNoCompression proves raw passthrough neither rewrites nor
// compresses and filter never executes the command it is given on both sides.
func TestRawAndFilterNoCompression(t *testing.T) {
	runCase(t, "cli/raw-filter-no-compression", func(t *testing.T) {
		fixture := baseFixture()
		ref := newSide(t, "go", goBin, nil, fixture)
		cand := newSide(t, "blood", bloodBin, nil, fixture)
		large := numberLines(1, 300)
		for _, entry := range []struct {
			label string
			side  *side
		}{{"go", ref}, {"blood", cand}} {
			raw := runCommandOutcome(t, entry.side.binary, entry.side.prefix, entry.side.root, entry.side.baseEnv(nil), "", "raw", "seq 1 300")
			if raw.code != 0 || raw.stdout != large || raw.stderr != "" {
				t.Errorf("%s raw output = code %d stdout %q stderr %q", entry.label, raw.code, raw.stdout, raw.stderr)
			}
			if strings.Contains(raw.stdout, "[cave:") {
				t.Errorf("%s raw output was compressed: %q", entry.label, raw.stdout)
			}
			direct := runCommandOutcome(t, entry.side.binary, entry.side.prefix, entry.side.root, entry.side.baseEnv(map[string]string{"CAVE_RAW": "1"}), "", "bash", "seq 1 300")
			if direct.code != 0 || direct.stdout != large || direct.stderr != "" {
				t.Errorf("%s CAVE_RAW bash = code %d stdout %q stderr %q", entry.label, direct.code, direct.stdout, direct.stderr)
			}
			filter := runCommandOutcome(t, entry.side.binary, entry.side.prefix, entry.side.root, entry.side.baseEnv(nil), `{"command":"touch filter-created.txt","stdout":"original\n","stderr":"","exitCode":0}`, "filter", "--json")
			if filter.code != 0 || filter.stdout != `{"stdout":"original\n","stderr":""}`+"\n" {
				t.Errorf("%s filter = code %d stdout %q stderr %q", entry.label, filter.code, filter.stdout, filter.stderr)
			}
			if _, err := os.Stat(filepath.Join(entry.side.root, "filter-created.txt")); !os.IsNotExist(err) {
				t.Errorf("%s filter executed the command (stat err %v)", entry.label, err)
			}
			failure := runCommandOutcome(t, entry.side.binary, entry.side.prefix, entry.side.root, entry.side.baseEnv(nil), "not json", "filter", "--json")
			if failure.code != 1 || failure.stdout != "" || failure.stderr == "" {
				t.Errorf("%s filter failure = code %d stdout %q stderr %q", entry.label, failure.code, failure.stdout, failure.stderr)
			}
		}
	})
}

// TestCLILiveToolError covers a live failed tool call persisted to the shared
// error log. The Go reference's best-effort flush has a rare process-exit race
// (scheduled flush vs synchronous finish drain), so each side retries the
// identical failing read until the row is durably visible; the failing read
// itself is asserted byte-for-byte and the final `errors` report is compared.
func TestCLILiveToolError(t *testing.T) {
	runCase(t, "cli/errors.live-single", func(t *testing.T) {
		ref := newSide(t, "go", goBin, nil, baseFixture())
		cand := newSide(t, "blood", bloodBin, nil, baseFixture())
		seedLiveError := func(t *testing.T, s *side) {
			t.Helper()
			wantStderr := "File not found: " + filepath.Join(s.root, "nope.txt") + "\n"
			deadline := time.Now().Add(10 * time.Second)
			for attempt := 0; attempt < 50; attempt++ {
				out := s.run(t, []string{"read", "nope.txt", "--session", "fixed"}, "", nil)
				if out.code != 1 || out.stdout != "" || out.stderr != wantStderr {
					t.Fatalf("%s live failing read = code %d stdout %q stderr %q", s.label, out.code, out.stdout, out.stderr)
				}
				count := countToolErrorRows(t, s.data)
				if count == 1 {
					return
				}
				if count > 1 {
					t.Fatalf("%s live tool error rows = %d, want 1", s.label, count)
				}
				if time.Now().After(deadline) {
					break
				}
			}
			t.Fatalf("%s live tool error was never flushed durably", s.label)
		}
		seedLiveError(t, ref)
		seedLiveError(t, cand)
		goErrors := ref.run(t, []string{"errors"}, "", nil)
		bloodErrors := cand.run(t, []string{"errors"}, "", nil)
		goText := normalizeToolErrorFields(ref.normalize(goErrors.stdout + "\x00" + goErrors.stderr))
		bloodText := normalizeToolErrorFields(cand.normalize(bloodErrors.stdout + "\x00" + bloodErrors.stderr))
		if goErrors.code != bloodErrors.code || goText != bloodText {
			t.Fatalf("live error report differs (code go=%d blood=%d)\n--- go ---\n%s\n--- blood ---\n%s",
				goErrors.code, bloodErrors.code, goText, bloodText)
		}
	})
}
